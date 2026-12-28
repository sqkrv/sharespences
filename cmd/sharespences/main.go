// Command sharespences is the single-binary app (ADR-0001/0002):
//
//	sharespences migrate   apply embedded goose migrations
//	sharespences seed      load reference data (banks, КБ programs, categories)
//	sharespences serve     run the HTTP API + embedded SPA (default)
//	sharespences openapi   print the OpenAPI 3.1 doc (frontend type codegen)
//	sharespences import-pos <csv>   load the merchant base (mcc-codes.ru scrape)
//	sharespences import-chains <chains.json>   replace the chains, their
//	    spellings and codes with the file's
//	sharespences mcc-import <snapshot.json> [--dry-run]   apply an ADR-0004
//	    category→MCC / exclusions snapshot (diff + journal; --dry-run prints
//	    the diff and writes nothing)
//	sharespences perk-tariffs-import <file.json> [--dry-run]   replace the perk
//	    limits of the banks in the file (internal/perks/tariff.go)
//
// Config via env: DATABASE_URL (required), LISTEN_ADDR (default :8080),
// ATTACHMENTS_DIR (default ./attachments), COOKIE_SECURE (default true —
// set false only for local development over plain http), DOCS (default
// false — the huma API reference loads scripts from unpkg.com, so it is a
// development aid; GET /openapi.json is served regardless).
//
// The build identifies itself through `version`, stamped at link time
// (ADR-0006 CalVer) and served at GET /api/v1/version:
//
//	go build -ldflags "-X main.version=$(git describe --tags --always --dirty)" ./cmd/sharespences
//
// Screenshot recognizer (off unless configured):
//
//	VISION_BACKEND     ollama | anthropic (empty = feature off)
//	VISION_MODEL       model name (default qwen3-vl:4b / claude-opus-5)
//	OLLAMA_HOST        Ollama base URL (default http://localhost:11434)
//	ANTHROPIC_API_KEY  required for the anthropic backend
//
// Codes by email (without SMTP_ADDR they go to the log):
//
//	SMTP_ADDR             host:port of a mail server with STARTTLS
//	SMTP_USER, SMTP_PASSWORD   empty = no sign-in, for a local mail catcher
//	MAIL_FROM             sender, «Name <address>» or a bare address
//	MAIL_DAILY_LIMIT      letters a day for the whole service (default 30, 0 = no limit)
//	CLIENT_IP_HEADER      header in which the reverse proxy passes the client's
//	                      address; empty = no limit on requests per address
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	netmail "net/mail"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sqkrv/sharespences/internal/auth"
	"github.com/sqkrv/sharespences/internal/db"
	"github.com/sqkrv/sharespences/internal/mail"
	"github.com/sqkrv/sharespences/internal/mcc"
	"github.com/sqkrv/sharespences/internal/migrations"
	"github.com/sqkrv/sharespences/internal/perks"
	"github.com/sqkrv/sharespences/internal/seed"
	"github.com/sqkrv/sharespences/internal/server"
	"github.com/sqkrv/sharespences/internal/vision"
)

// version is set at link time (-X main.version=…); an unstamped build says
// "dev". ADR-0006: CalVer `vYYYY.M.N`, unpadded month.
var version string

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// envBool reads a boolean env var, falling back to def when unset or unparsable.
func envBool(key string, def bool) bool {
	v, err := strconv.ParseBool(os.Getenv(key))
	if err != nil {
		return def
	}
	return v
}

// visionBackend builds the screenshot-recognizer backend from env.
// Misconfiguration fails startup loudly rather than surfacing as 503s
// later; an empty VISION_BACKEND just turns the feature off.
func visionBackend() (vision.Backend, error) {
	switch kind := os.Getenv("VISION_BACKEND"); kind {
	case "":
		return nil, nil
	case "ollama":
		return vision.NewOllama(envOr("OLLAMA_HOST", "http://localhost:11434"), envOr("VISION_MODEL", "qwen3-vl:4b")), nil
	case "anthropic":
		key := os.Getenv("ANTHROPIC_API_KEY")
		if key == "" {
			return nil, errors.New("VISION_BACKEND=anthropic needs ANTHROPIC_API_KEY")
		}
		return vision.NewAnthropic(key, os.Getenv("VISION_MODEL")), nil
	default:
		return nil, fmt.Errorf("unknown VISION_BACKEND %q (want ollama|anthropic or empty)", kind)
	}
}

// mailSender builds the letter sender from env; nil means the log.
func mailSender() (mail.Sender, error) {
	addr := os.Getenv("SMTP_ADDR")
	if addr == "" {
		log.Println("WARNING: SMTP_ADDR is not set, codes for registration and passwords go to this log and not by email")
		return nil, nil
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return nil, fmt.Errorf("SMTP_ADDR: %w", err)
	}
	from, err := netmail.ParseAddress(os.Getenv("MAIL_FROM"))
	if err != nil {
		return nil, fmt.Errorf("MAIL_FROM: %w", err)
	}
	return mail.SMTP{Addr: addr, User: os.Getenv("SMTP_USER"), Password: os.Getenv("SMTP_PASSWORD"), From: *from}, nil
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		if cmd != "openapi" {
			return errors.New("DATABASE_URL is required")
		}
		// openapi only describes the API — no DB is touched; the pool is lazy.
		dsn = "postgres://openapi@localhost:5432/openapi"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.NewPool(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()

	switch cmd {
	case "migrate":
		if err := migrations.Up(ctx, pool); err != nil {
			return err
		}
		log.Println("migrations applied")
		return nil
	case "seed":
		if err := seed.Run(ctx, pool); err != nil {
			return err
		}
		log.Println("seed data loaded")
		return nil
	case "import-pos":
		if len(os.Args) < 3 {
			return errors.New("usage: sharespences import-pos <points_of_sale.csv>")
		}
		f, err := os.Open(os.Args[2])
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		stats, err := mcc.ImportPointsOfSale(ctx, pool, f, log.Printf)
		if err != nil {
			return err
		}
		log.Printf("points of sale: %d upserted, %d bad rows skipped", stats.Upserted, stats.BadRows)
		if stats.UnknownMCCRows > 0 {
			log.Printf("skipped %d rows with MCCs missing from the dictionary: %v", stats.UnknownMCCRows, stats.UnknownMCCCodes)
		}
		return nil
	case "import-chains":
		if len(os.Args) != 3 {
			return errors.New("usage: sharespences import-chains <chains.json>")
		}
		data, err := os.ReadFile(os.Args[2])
		if err != nil {
			return err
		}
		return mcc.ImportChains(ctx, pool, data, log.Printf)
	case "mcc-import", "perk-tariffs-import":
		var path string
		dryRun := false
		for _, arg := range os.Args[2:] {
			if arg == "--dry-run" || arg == "-n" {
				dryRun = true
				continue
			}
			// A mistyped --dry-run must not turn into a real import.
			if strings.HasPrefix(arg, "-") || path != "" {
				return fmt.Errorf("%[1]s: unexpected argument %[2]q; usage: sharespences %[1]s <file.json> [--dry-run]", cmd, arg)
			}
			path = arg
		}
		if path == "" {
			return fmt.Errorf("usage: sharespences %s <file.json> [--dry-run]", cmd)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if cmd == "perk-tariffs-import" {
			return perks.ImportTariffs(ctx, pool, data, dryRun, log.Printf)
		}
		return mcc.ImportSnapshot(ctx, pool, data, dryRun, log.Printf)
	case "openapi":
		spec, err := server.OpenAPI(server.Config{Pool: pool, AttachmentsDir: "attachments"})
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(spec)
		return err
	case "serve":
		backend, err := visionBackend()
		if err != nil {
			return err
		}
		sender, err := mailSender()
		if err != nil {
			return err
		}
		dailyLetters, err := strconv.Atoi(envOr("MAIL_DAILY_LIMIT", "30"))
		if err != nil {
			return fmt.Errorf("MAIL_DAILY_LIMIT: %w", err)
		}
		clientIPHeader := os.Getenv("CLIENT_IP_HEADER")
		if clientIPHeader == "" {
			log.Println("CLIENT_IP_HEADER is not set, requests for codes are not limited per address")
		}
		go auth.CleanUpCodes(ctx, db.New(pool))
		handler := server.New(server.Config{
			Pool:           pool,
			AttachmentsDir: envOr("ATTACHMENTS_DIR", "attachments"),
			Vision:         backend,
			Mail:           sender,
			DailyLetters:   dailyLetters,
			ClientIPHeader: clientIPHeader,
			Version:        version,
			// Secure by default: production is HTTPS and the session cookie
			// must never ride a plaintext request. Opt out only for local
			// development over http.
			InsecureCookie: !envBool("COOKIE_SECURE", true),
			// The API reference is a development aid: it pulls Stoplight
			// Elements from unpkg.com, which production must not do.
			Docs: envBool("DOCS", false),
		})
		srv := &http.Server{
			Addr:    envOr("LISTEN_ADDR", ":8080"),
			Handler: handler,
			// A public listener needs all four: without them one slow or stuck
			// client holds a connection indefinitely. Read/Write are generous
			// because an attachment upload is up to 10 MiB over a phone
			// connection — they bound the pathological case, not the slow one.
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       2 * time.Minute,
			WriteTimeout:      2 * time.Minute,
			IdleTimeout:       2 * time.Minute,
		}
		go func() {
			<-ctx.Done()
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutdownCtx)
		}()
		log.Printf("sharespences %s listening on %s", cmp.Or(version, "dev"), srv.Addr)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	default:
		return fmt.Errorf("unknown command %q (want migrate|seed|serve|openapi|import-pos|import-chains|mcc-import)", cmd)
	}
}
