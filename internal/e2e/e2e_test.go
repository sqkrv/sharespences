// Package e2e_test runs the cashback spec's acceptance script (its
// «E2E proof» section, steps 1–7) against a real PostGIS container through
// the HTTP API, plus the DoD checks folded in: migrations apply on a fresh
// PostGIS, seed loads, invariant 4 and unique-selection at the API level,
// incremental (S2-style) later additions, and user scoping.
package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/sqkrv/sharespences/internal/db"
	"github.com/sqkrv/sharespences/internal/mcc"
	"github.com/sqkrv/sharespences/internal/migrations"
	"github.com/sqkrv/sharespences/internal/seed"
	"github.com/sqkrv/sharespences/internal/server"
	"github.com/sqkrv/sharespences/internal/vision"
)

type client struct {
	t    *testing.T
	base string
	http *http.Client
}

func newClient(t *testing.T, base string) *client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &client{t: t, base: base, http: &http.Client{Jar: jar}}
}

// bankCatalogRow answers with the bank's catalog row for a title, creating a
// private one when neither the seed nor an earlier call has it — what the
// picker does, and what every menu row needs since 00039.
func bankCatalogRow(t *testing.T, c *client, bankID int32, title string) int64 {
	t.Helper()
	if bankID == 0 {
		t.Fatalf("no bank recorded for the period carrying %q", title)
	}
	var rows []struct {
		ID    int64  `json:"id"`
		Title string `json:"title"`
	}
	c.must("GET", fmt.Sprintf("/api/v1/cashback/banks/%d/categories", bankID), nil, &rows, http.StatusOK)
	want := strings.ToLower(strings.TrimSpace(title))
	for _, r := range rows {
		if strings.ToLower(strings.TrimSpace(r.Title)) == want {
			return r.ID
		}
	}
	var created struct {
		ID int64 `json:"id"`
	}
	c.must("POST", "/api/v1/cashback/bank-categories", map[string]any{
		"bank_id": bankID, "title": title,
	}, &created, http.StatusCreated)
	return created.ID
}

// do sends JSON and decodes JSON, returning the status code.
func (c *client) do(method, path string, body any, out any) int {
	c.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rdr)
	if err != nil {
		c.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	if out != nil && len(data) > 0 && resp.StatusCode < 300 {
		if err := json.Unmarshal(data, out); err != nil {
			c.t.Fatalf("%s %s: decode %q: %v", method, path, data, err)
		}
	}
	return resp.StatusCode
}

func (c *client) must(method, path string, body any, out any, wantStatus int) {
	c.t.Helper()
	if got := c.do(method, path, body, out); got != wantStatus {
		c.t.Fatalf("%s %s: status %d, want %d", method, path, got, wantStatus)
	}
}

// refusal sends a request that must fail and returns the status with the
// message the user would read.
func (c *client) refusal(method, path string, body any) (int, string) {
	c.t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		c.t.Fatal(err)
	}
	req, err := http.NewRequest(method, c.base+path, bytes.NewReader(b))
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		Detail string `json:"detail"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		c.t.Fatalf("%s %s: decode: %v", method, path, err)
	}
	return resp.StatusCode, out.Detail
}

// upload posts a file through the multipart attachments endpoint.
// uploadStatus posts one file and returns the response status — the raw form
// behind upload(), so the MIME allowlist can be tested from both sides.
// mediaType goes on the part, which is what the allowlist reads;
// CreateFormFile would hard-code application/octet-stream.
func (c *client) uploadStatus(filename, mediaType string, content []byte) (int, string) {
	c.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition",
		fmt.Sprintf(`form-data; name="file"; filename=%q`, filename))
	h.Set("Content-Type", mediaType)
	fw, err := mw.CreatePart(h)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := fw.Write(content); err != nil {
		c.t.Fatal(err)
	}
	_ = mw.Close()
	req, err := http.NewRequest("POST", c.base+"/api/v1/attachments", &buf)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func (c *client) upload(filename, mediaType string, content []byte) string {
	c.t.Helper()
	status, body := c.uploadStatus(filename, mediaType, content)
	if status != http.StatusCreated {
		c.t.Fatalf("upload: status %d: %s", status, body)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(strings.NewReader(body)).Decode(&out); err != nil {
		c.t.Fatal(err)
	}
	return out.ID
}

// pngShot builds a fake screenshot; distinct dimensions let fakeVision
// tell the uploads apart after the recognizer re-encodes them.
func pngShot(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeVision doubles the model at the Backend seam (recognizer plan
// contract C1) — the real ladder, prompts, JSON extractor and merge all
// run; only the completion is scripted. The menu image's first row call
// returns prose so the ladder must climb a rung, and the answer then
// arrives in the thinking channel so the extractor must dig it out. No
// vision.Stub ships in production code — this fake lives here.
type fakeVision struct {
	mu       sync.Mutex
	menuRows int
}

func (f *fakeVision) Name() string { return "e2e-fake" }

func (f *fakeVision) Complete(_ context.Context, req vision.Request) (vision.Response, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(req.ImageJPEG))
	if err != nil {
		return vision.Response{}, fmt.Errorf("backend got a non-JPEG image: %w", err)
	}
	if strings.Contains(req.Prompt, "How many categories") { // the slot pass
		return vision.Response{Content: `{"source_text":"Выберите ещё 3 категории","slot_count":3}`}, nil
	}
	if !strings.Contains(req.Prompt, "Кафе и рестораны") {
		return vision.Response{}, fmt.Errorf("row prompt lacks the bank's catalog vocabulary")
	}
	if cfg.Width == 310 { // the барабан upload
		return vision.Response{Content: `{"screen_type":"wheel_result","bank":"Альфа-Банк","rows":[{"percent":"10","title":"Такси","state":"unknown"}]}`}, nil
	}
	f.mu.Lock()
	f.menuRows++
	n := f.menuRows
	f.mu.Unlock()
	if n == 1 {
		return vision.Response{Content: "Дай подумать о категориях…", DoneReason: "stop"}, nil
	}
	const menu = `{"screen_type":"menu","bank":"Альфа Банк","period_text":"на октябрь","has_header":true,` +
		`"rows":[{"percent":"7","title":"Кафе и рестораны","state":"checked","catalog_match":"Кафе и рестораны"},` +
		`{"percent":"1,5","title":"Тестовая категория Икс","cap":"2 000 ₽","state":"unchecked"}]}`
	return vision.Response{Thinking: "Читаю строки… " + menu}, nil
}

type programJSON struct {
	ID       int64  `json:"id"`
	BankID   int32  `json:"bank_id"`
	BankName string `json:"bank_name"`
}

type tierJSON struct {
	ID            int64   `json:"id"`
	Name          string  `json:"name"`
	CapValue      *string `json:"cap_value"`
	MaxCategories *int32  `json:"max_categories"`
}

type clientJSON struct {
	ID int64 `json:"id"`
}

type cardJSON struct {
	ID int32 `json:"id"`
}

type periodJSON struct {
	ID int64 `json:"id"`
}

type offerJSON struct {
	ID int64 `json:"id"`
}

type suggestionJSON struct {
	Suggestion *struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
	} `json:"suggestion"`
}

type helperJSON struct {
	SlotsUsed     int    `json:"slots_used"`
	MaxCategories *int32 `json:"max_categories"`
	Rows          []struct {
		CategoryOfferID int64  `json:"category_offer_id"`
		RawTitle        string `json:"raw_title"`
		Selected        bool   `json:"selected"`
		Collisions      []struct {
			BankName string `json:"bank_name"`
			Message  string `json:"message"`
		} `json:"collisions"`
		Comparisons []struct {
			BankName string  `json:"bank_name"`
			Percent  *string `json:"percent"`
		} `json:"comparisons"`
	} `json:"rows"`
}

type lookupJSON struct {
	Ranked []struct {
		BankName       string  `json:"bank_name"`
		HolderLabel    string  `json:"holder_label"`
		Percent        *string `json:"percent"`
		CurrencyKind   string  `json:"currency_kind"`
		CapValue       *string `json:"cap_value"`
		OfferCapValue  *string `json:"offer_cap_value"`
		MinAmount      *string `json:"min_amount"`
		StackedRegular *string `json:"stacked_regular"`
		StackedSuper   *string `json:"stacked_super"`
	} `json:"ranked"`
	Fallback []struct {
		BankName string  `json:"bank_name"`
		Percent  *string `json:"percent"`
	} `json:"fallback"`
	Available []availableJSON `json:"available"`
	Blocked   []availableJSON `json:"blocked"`
	Message   string          `json:"message"`
}

type availableJSON struct {
	BankName string  `json:"bank_name"`
	RawTitle string  `json:"raw_title"`
	Percent  *string `json:"percent"`
	Verdict  string  `json:"verdict"`
}

func TestCashbackE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("e2e needs Docker")
	}
	ctx := context.Background()

	pg, err := postgres.Run(ctx, "postgis/postgis:18-3.6",
		postgres.WithDatabase("sharespences"),
		postgres.WithUsername("sharespences"),
		postgres.WithPassword("sharespences"),
		postgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Skipf("cannot start PostGIS container (Docker unavailable?): %v", err)
	}
	defer func() { _ = testcontainers.TerminateContainer(pg) }()

	dsn, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}

	pool, err := db.NewPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	// DoD: migrations apply on a fresh PostGIS; seed loads; both idempotent.
	if err := migrations.Up(ctx, pool); err != nil {
		t.Fatalf("migrations: %v", err)
	}
	if err := seed.Run(ctx, pool); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := seed.Run(ctx, pool); err != nil {
		t.Fatalf("seed rerun (idempotency): %v", err)
	}

	// InsecureCookie: httptest serves plain http and Go's cookiejar refuses to
	// send a Secure cookie over it — every authenticated request would 401.
	// Production keeps the flag on; this is the same opt-out local dev uses.
	srv := httptest.NewServer(server.New(server.Config{Pool: pool, AttachmentsDir: t.TempDir(), Mail: inbox, Vision: &fakeVision{}, InsecureCookie: true}))
	defer srv.Close()

	owner := newClient(t, srv.URL)
	other := newClient(t, srv.URL)

	// Two users; registration signs in (cookie jar per client).
	var me struct {
		ID string `json:"id"`
	}
	owner.register(map[string]any{
		"username": "owner", "display_name": "Owner", "email": "owner@example.com", "password": "correct horse",
	}, &me)
	other.register(map[string]any{
		"username": "other", "display_name": "Other", "email": "other@example.com", "password": "correct horse",
	}, nil)

	// --- E2E step 1: seeded programs/tiers (Альфа-Смарт M: 4 slots 7000₽ —
	// the S level buys other привилегии and leaves cashback on base terms;
	// Озон Стандартный: 4 slots, 1500/cat + 3000 total) ---
	var programs []programJSON
	owner.must("GET", "/api/v1/cashback/programs", nil, &programs, http.StatusOK)
	// Tier A, as of 2026-08-31: the eight wallet-and-adjacent banks (Альфа-Банк,
	// ВТБ, Ozon Банк, Яндекс Пэй, Газпромбанк, МКБ, СберБанк, Т-Банк) plus the
	// six promoted on 2026-08-26 (Совкомбанк, ОТП Банк, МТС Деньги, УБРиР,
	// Примсоцбанк, Банк Синара).
	// …and Яндекс Про, which is its own bank row rather than a second programme
	// under Яндекс Пэй — a different card, in a different app, with a separate
	// cashback pool. WB Банк makes sixteen (2026-12-28).
	if len(programs) != 16 {
		t.Fatalf("seeded programs = %d, want 16", len(programs))
	}
	findProgram := func(bank string) programJSON {
		for _, p := range programs {
			if p.BankName == bank {
				return p
			}
		}
		t.Fatalf("no seeded program for %s", bank)
		return programJSON{}
	}
	alfa := findProgram("Альфа-Банк")
	ozon := findProgram("Ozon Банк")

	findTier := func(programID int64, name string) tierJSON {
		var tiers []tierJSON
		owner.must("GET", fmt.Sprintf("/api/v1/cashback/programs/%d/tiers", programID), nil, &tiers, http.StatusOK)
		for _, tr := range tiers {
			if tr.Name == name {
				return tr
			}
		}
		t.Fatalf("tier %q not found in program %d", name, programID)
		return tierJSON{}
	}
	alfaSmart := findTier(alfa.ID, "Альфа-Смарт M")
	ozonStd := findTier(ozon.ID, "Стандартный")
	if alfaSmart.CapValue == nil || *alfaSmart.CapValue != "7000" || alfaSmart.MaxCategories == nil || *alfaSmart.MaxCategories != 4 {
		t.Fatalf("Альфа-Смарт M seed wrong: %+v", alfaSmart)
	}

	// Bank clients (person × bank) own держатель + tier; cards hang off them.
	var alfaClient, ozonClient clientJSON
	owner.must("POST", "/api/v1/bank-clients", map[string]any{
		"bank_id": alfa.BankID, "label": "Мама", "program_tier_id": alfaSmart.ID,
	}, &alfaClient, http.StatusCreated)
	owner.must("POST", "/api/v1/bank-clients", map[string]any{
		"bank_id": ozon.BankID, "program_tier_id": ozonStd.ID,
	}, &ozonClient, http.StatusCreated)

	// One self-relationship per (user, bank): a second unlabeled Озон client
	// is rejected (unique nulls not distinct).
	if got := owner.do("POST", "/api/v1/bank-clients", map[string]any{
		"bank_id": ozon.BankID,
	}, nil); got != http.StatusConflict {
		t.Fatalf("duplicate unlabeled bank client: status %d, want 409", got)
	}

	// Мама's plastic at Альфа-Банк, and TWO plastics of the account owner's own Озон
	// client — they will share one period/selection set (the re-keying's point).
	owner.must("POST", "/api/v1/cards", map[string]any{
		"bank_client_id": alfaClient.ID, "last_4_digits": 1234, "payment_system": "mir",
	}, nil, http.StatusCreated)
	owner.must("POST", "/api/v1/cards", map[string]any{
		"bank_client_id": ozonClient.ID, "last_4_digits": 5678, "payment_system": "mir",
	}, nil, http.StatusCreated)
	owner.must("POST", "/api/v1/cards", map[string]any{
		"bank_client_id": ozonClient.ID, "last_4_digits": 9012, "payment_system": "mir",
	}, nil, http.StatusCreated)

	// A card cannot be attached to another user's client (scoping → 404).
	if got := other.do("POST", "/api/v1/cards", map[string]any{
		"bank_client_id": alfaClient.ID, "last_4_digits": 1111, "payment_system": "mir",
	}, nil); got != http.StatusNotFound {
		t.Fatalf("card on a foreign bank client: status %d, want 404", got)
	}

	// --- E2E step 2: July periods + menus, alias Продукты→supermarkets ---
	var alfaPeriod, ozonPeriod periodJSON
	owner.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
		"bank_client_id": alfaClient.ID, "period_start": "2026-07-01", "period_end": "2026-07-31",
	}, &alfaPeriod, http.StatusCreated)
	owner.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
		"bank_client_id": ozonClient.ID, "period_start": "2026-07-01", "period_end": "2026-07-31",
	}, &ozonPeriod, http.StatusCreated)

	// Invariant 4 at the API: overlapping period on the same CLIENT → 409,
	// even though the client has a second card — two plastics of one client
	// share one period/selection set, never two.
	if got := owner.do("POST", "/api/v1/cashback/offer-periods", map[string]any{
		"bank_client_id": ozonClient.ID, "period_start": "2026-07-15", "period_end": "2026-08-15",
	}, nil); got != http.StatusConflict {
		t.Fatalf("overlapping period: status %d, want 409", got)
	}

	// Regression (bug report 2026-07-22): a freshly created period has
	// no menu rows yet — the overview must still show it on the client card
	// (it used to derive periods from the offers join, so an empty period
	// was invisible while re-creation 409'd on overlap).
	var freshOverview struct {
		Clients []struct {
			BankName string `json:"bank_name"`
			PeriodID *int64 `json:"period_id"`
		} `json:"clients"`
	}
	owner.must("GET", "/api/v1/cashback/overview?date=2026-07-15", nil, &freshOverview, http.StatusOK)
	for _, c := range freshOverview.Clients {
		if (c.BankName == "Альфа-Банк" || c.BankName == "Ozon Банк") && c.PeriodID == nil {
			t.Fatalf("empty (offer-less) period invisible on overview for %s", c.BankName)
		}
	}

	// The seeded alias table pre-suggests canonical categories (S1).
	suggest := func(periodID int64, raw string) int64 {
		var s suggestionJSON
		owner.must("GET", "/api/v1/cashback/alias-suggestion?offer_period_id="+
			fmt.Sprint(periodID)+"&raw_title="+url.QueryEscape(raw), nil, &s, http.StatusOK)
		if s.Suggestion == nil {
			t.Fatalf("no alias suggestion for %q", raw)
		}
		return s.Suggestion.ID
	}
	supermarketsID := suggest(ozonPeriod.ID, "Продукты") // Озон «Продукты» → supermarkets
	if altID := suggest(alfaPeriod.ID, "Супермаркеты"); altID != supermarketsID {
		t.Fatalf("Супермаркеты (Альфа-Банк) → %d, Продукты (Озон) → %d: want same canonical", altID, supermarketsID)
	}

	// Every menu row cites a catalog row since 00039, so the helper resolves
	// one the way the picker does: the bank's row for that title, or a
	// private row created on the spot.
	bankOfPeriod := map[int64]int32{
		alfaPeriod.ID: alfa.BankID,
		ozonPeriod.ID: ozon.BankID,
	}
	addOffer := func(periodID int64, raw, percent string, canonical *int64) offerJSON {
		body := map[string]any{
			"offer_period_id":  periodID,
			"raw_title":        raw,
			"percent":          percent,
			"bank_category_id": bankCatalogRow(t, owner, bankOfPeriod[periodID], raw),
		}
		if canonical != nil {
			body["canonical_category_id"] = *canonical
		}
		var o offerJSON
		owner.must("POST", "/api/v1/cashback/category-offers", body, &o, http.StatusCreated)
		return o
	}
	gasID := suggest(alfaPeriod.ID, "АЗС")
	restID := suggest(alfaPeriod.ID, "Рестораны")
	pharmID := suggest(ozonPeriod.ID, "Аптеки")

	alfaSuper := addOffer(alfaPeriod.ID, "Супермаркеты", "5", &supermarketsID)
	addOffer(alfaPeriod.ID, "Рестораны", "5", &restID)
	alfaGas := addOffer(alfaPeriod.ID, "АЗС", "5", &gasID)

	ozonProducts := addOffer(ozonPeriod.ID, "Продукты", "5", &supermarketsID)
	ozonPharm := addOffer(ozonPeriod.ID, "Аптеки", "3", &pharmID)
	ozonFast := addOffer(ozonPeriod.ID, "Фастфуд", "5", nil)
	ozonCafe := addOffer(ozonPeriod.ID, "Кафе и Рестораны", "5", nil)
	ozonClothes := addOffer(ozonPeriod.ID, "Одежда", "2", nil)

	sel := func(offerID int64, at string) int {
		return owner.do("POST", "/api/v1/cashback/selections",
			map[string]any{"category_offer_id": offerID, "selected_at": at}, nil)
	}
	const july10 = "2026-07-10T12:00:00Z"

	// --- E2E step 3: Супермаркеты on Альфа-Банк, then Продукты on Озон:
	// warning in helper-context, both selections persist ---
	if got := sel(alfaSuper.ID, july10); got != http.StatusCreated {
		t.Fatalf("select Супермаркеты (Альфа-Банк): %d", got)
	}
	if got := sel(alfaGas.ID, july10); got != http.StatusCreated {
		t.Fatalf("select АЗС (Альфа-Банк): %d", got)
	}
	if got := sel(ozonProducts.ID, july10); got != http.StatusCreated {
		t.Fatalf("select Продукты (Озон): warning must not block, got %d", got)
	}

	var helper helperJSON
	owner.must("GET", fmt.Sprintf("/api/v1/cashback/helper-context?offer_period_id=%d", ozonPeriod.ID), nil, &helper, http.StatusOK)
	var productsRow *struct {
		CategoryOfferID int64  `json:"category_offer_id"`
		RawTitle        string `json:"raw_title"`
		Selected        bool   `json:"selected"`
		Collisions      []struct {
			BankName string `json:"bank_name"`
			Message  string `json:"message"`
		} `json:"collisions"`
		Comparisons []struct {
			BankName string  `json:"bank_name"`
			Percent  *string `json:"percent"`
		} `json:"comparisons"`
	}
	for i := range helper.Rows {
		if helper.Rows[i].CategoryOfferID == ozonProducts.ID {
			productsRow = &helper.Rows[i]
		}
	}
	if productsRow == nil {
		t.Fatal("helper-context misses the Продукты row")
	}
	if len(productsRow.Collisions) != 1 || productsRow.Collisions[0].BankName != "Альфа-Банк" {
		t.Fatalf("Продукты collisions = %+v, want exactly one naming Альфа-Банк", productsRow.Collisions)
	}
	t.Logf("collision warning: %s", productsRow.Collisions[0].Message)
	if !productsRow.Selected {
		t.Fatal("Продукты must stay selected — warning, never a block (invariant 3)")
	}
	if helper.MaxCategories == nil || *helper.MaxCategories != 4 || helper.SlotsUsed != 1 {
		t.Fatalf("slots = %d/%v, want 1/4", helper.SlotsUsed, helper.MaxCategories)
	}

	// Unique selection per offer (schema UNIQUE + domain check).
	if got := sel(alfaSuper.ID, july10); got != http.StatusConflict {
		t.Fatalf("re-selecting the same offer: %d, want 409", got)
	}

	// S2-style incremental addition: a row entered later into an existing
	// period, selected with its own (later) date.
	// «Альфа-Тревел» rather than a mapped title: since 00039 every row cites
	// a catalog row and inherits its canonical, so a row that is to stay out
	// of the cross-bank list has to cite a canonical-less catalog row — the
	// bank's own service categories are exactly those.
	travel := addOffer(alfaPeriod.ID, "Альфа-Тревел", "7", nil)
	if got := sel(travel.ID, "2026-07-20T09:00:00Z"); got != http.StatusCreated {
		t.Fatalf("incremental late selection: %d", got)
	}

	// --- E2E step 4: 5th regular selection on Озон (4 slots) → hard reject ---
	if got := sel(ozonPharm.ID, july10); got != http.StatusCreated {
		t.Fatalf("Озон 2nd selection: %d", got)
	}
	if got := sel(ozonFast.ID, july10); got != http.StatusCreated {
		t.Fatalf("Озон 3rd selection: %d", got)
	}
	if got := sel(ozonCafe.ID, july10); got != http.StatusCreated {
		t.Fatalf("Озон 4th selection: %d", got)
	}
	if got := sel(ozonClothes.ID, july10); got != http.StatusConflict {
		t.Fatalf("Озон 5th selection: %d, want 409 (invariant 1 hard reject)", got)
	}

	// Feedback 2026-07-04: slot counts vary per period — the override
	// raises the effective limit and the 5th selection then goes through.
	owner.must("PUT", fmt.Sprintf("/api/v1/cashback/offer-periods/%d/max-categories", ozonPeriod.ID),
		map[string]any{"value": 5}, nil, http.StatusOK)
	if got := sel(ozonClothes.ID, july10); got != http.StatusCreated {
		t.Fatalf("Озон 5th selection with override=5: %d, want 201", got)
	}
	var ozonHelper helperJSON
	owner.must("GET", fmt.Sprintf("/api/v1/cashback/helper-context?offer_period_id=%d", ozonPeriod.ID), nil, &ozonHelper, http.StatusOK)
	if ozonHelper.MaxCategories == nil || *ozonHelper.MaxCategories != 5 || ozonHelper.SlotsUsed != 5 {
		t.Fatalf("helper after override: %d/%v, want 5/5", ozonHelper.SlotsUsed, ozonHelper.MaxCategories)
	}

	// Feedback 2026-07-04: entered rows must be deletable (with their
	// selection); the slot frees up.
	owner.must("DELETE", fmt.Sprintf("/api/v1/cashback/category-offers/%d", ozonClothes.ID), nil, nil, http.StatusNoContent)
	owner.must("GET", fmt.Sprintf("/api/v1/cashback/helper-context?offer_period_id=%d", ozonPeriod.ID), nil, &ozonHelper, http.StatusOK)
	if ozonHelper.SlotsUsed != 4 {
		t.Fatalf("slots after deleting a selected row = %d, want 4", ozonHelper.SlotsUsed)
	}

	// Invariant 2: selection dated outside the period → 422.
	augustOffer := addOffer(alfaPeriod.ID, "Цветы", "5", nil)
	if got := sel(augustOffer.ID, "2026-08-05T10:00:00Z"); got != http.StatusUnprocessableEntity {
		t.Fatalf("out-of-period selection: %d, want 422", got)
	}

	// Regression (report 2026-07-04, «Какой картой?» came back empty):
	// a row entered WITHOUT a canonical mapping is invisible to lookup;
	// editing the row to map it (+ selecting) makes it appear.
	var lookup lookupJSON
	owner.must("GET", "/api/v1/cashback/lookup?category=flowers&date=2026-07-15", nil, &lookup, http.StatusOK)
	if len(lookup.Ranked) != 0 {
		t.Fatalf("unmapped+unselected Цветы must not rank, got %+v", lookup.Ranked)
	}
	var cats []struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
	}
	owner.must("GET", "/api/v1/cashback/canonical-categories", nil, &cats, http.StatusOK)
	var flowersID int64
	for _, c := range cats {
		if c.Slug == "flowers" {
			flowersID = c.ID
		}
	}
	owner.must("PUT", fmt.Sprintf("/api/v1/cashback/category-offers/%d", augustOffer.ID),
		map[string]any{
			"raw_title": "Цветы", "percent": "5", "canonical_category_id": flowersID, "kind": "regular",
			"bank_category_id": bankCatalogRow(t, owner, alfa.BankID, "Цветы"),
		},
		nil, http.StatusOK)
	if got := sel(augustOffer.ID, july10); got != http.StatusCreated {
		t.Fatalf("selecting the corrected Цветы row: %d, want 201", got)
	}
	owner.must("GET", "/api/v1/cashback/lookup?category=flowers&date=2026-07-15", nil, &lookup, http.StatusOK)
	if len(lookup.Ranked) != 1 || lookup.Ranked[0].BankName != "Альфа-Банк" {
		t.Fatalf("flowers after mapping+selecting = %+v, want Альфа-Банк ranked", lookup.Ranked)
	}

	// Overview (design screens 01/02): both cuts in one response.
	var banks []struct {
		ID   int32  `json:"id"`
		Name string `json:"name"`
	}
	owner.must("GET", "/api/v1/banks", nil, &banks, http.StatusOK)
	var vtbID int32
	for _, b := range banks {
		if b.Name == "ВТБ" {
			vtbID = b.ID
		}
	}
	var vtbClient clientJSON
	owner.must("POST", "/api/v1/bank-clients", map[string]any{
		"bank_id": vtbID,
	}, &vtbClient, http.StatusCreated)
	owner.must("POST", "/api/v1/cards", map[string]any{
		"bank_client_id": vtbClient.ID, "last_4_digits": 9013, "payment_system": "mir",
	}, nil, http.StatusCreated)

	var overview struct {
		Categories []struct {
			Slug        string `json:"slug"`
			OthersCount int    `json:"others_count"`
			Best        *struct {
				BankName string `json:"bank_name"`
			} `json:"best"`
			Available *struct {
				BankName string `json:"bank_name"`
				Verdict  string `json:"verdict"`
			} `json:"available"`
		} `json:"categories"`
		Clients []struct {
			BankName          string  `json:"bank_name"`
			HolderLabel       *string `json:"holder_label"`
			PeriodID          *int64  `json:"period_id"`
			SlotsUsed         int     `json:"slots_used"`
			MaxCategories     *int32  `json:"max_categories"`
			TierName          *string `json:"tier_name"`
			SelectionOpensDay *int32  `json:"selection_opens_day"`
			PendingFrom       *string `json:"pending_from"`
			Cards             []struct {
				Last4Digits int32 `json:"last_4_digits"`
			} `json:"cards"`
		} `json:"clients"`
		Base *struct {
			Best struct {
				BankName string  `json:"bank_name"`
				Percent  *string `json:"percent"`
			} `json:"best"`
		} `json:"base"`
		SingleBank []struct {
			Title    string `json:"title"`
			BankName string `json:"bank_name"`
			Ranked   []struct {
				Percent *string `json:"percent"`
			} `json:"ranked"`
		} `json:"bank_rows"`
		SelectionOpensDay *int32 `json:"selection_opens_day"`
	}
	owner.must("GET", "/api/v1/cashback/overview?date=2026-07-15", nil, &overview, http.StatusOK)
	// Транспорт is selected but unmapped → invisible here, like in lookup
	// (it reappears in bank_rows once selected canonical-less rows exist —
	// covered below). «Рестораны» (Альфа-Банк) was entered but never
	// selected — and with Альфа-Банк 4/4 it can no longer be picked (no bank
	// lets a pick be removed mid-period), so it is not served at all
	// (2026-08-07; earlier redesign cut showed it dashed with slots_full).
	// Five since 00039: the selected Озон row that used to carry no canonical
	// now inherits its catalog row's, so it joins the cross-bank list instead
	// of the bank's-own tail. «Рестораны» (Альфа-Банк) was entered but never
	// selected, and with the client 4/4 it can no longer be picked, so it is
	// still not served here.
	if len(overview.Categories) != 5 {
		t.Fatalf("overview categories = %d, want 5 selected (unpickable Рестораны dropped)", len(overview.Categories))
	}
	// The lookup does NOT drop it (2026-08-28): the same row the feed hides
	// is served under `blocked`, because «у Альфы эта категория есть» is the
	// answer the screen looked broken without. It stays out of `available` —
	// nothing here can be picked before the period ends.
	var restaurants lookupJSON
	owner.must("GET", "/api/v1/cashback/lookup?category=restaurants&date=2026-07-15", nil, &restaurants, http.StatusOK)
	if len(restaurants.Available) != 0 {
		t.Fatalf("restaurants available = %+v, want none (Альфа-Банк is 4/4)", restaurants.Available)
	}
	if len(restaurants.Blocked) != 1 || restaurants.Blocked[0].BankName != "Альфа-Банк" ||
		restaurants.Blocked[0].RawTitle != "Рестораны" || restaurants.Blocked[0].Verdict != "slots_full" {
		t.Fatalf("restaurants blocked = %+v, want the Альфа-Банк Рестораны row with slots_full", restaurants.Blocked)
	}
	withBest, withAvail := 0, 0
	type catRow = struct {
		Slug        string `json:"slug"`
		OthersCount int    `json:"others_count"`
		Best        *struct {
			BankName string `json:"bank_name"`
		} `json:"best"`
		Available *struct {
			BankName string `json:"bank_name"`
			Verdict  string `json:"verdict"`
		} `json:"available"`
	}
	var superRow *catRow
	for i := range overview.Categories {
		g := &overview.Categories[i]
		if g.Best != nil {
			withBest++
		}
		if g.Available != nil {
			withAvail++
		}
		if g.Slug == "supermarkets" {
			superRow = g
		}
	}
	if withBest != 5 || withAvail != 0 {
		t.Fatalf("overview categories: %d with best, %d with available — want 5 and 0", withBest, withAvail)
	}
	// Both offers are 5%, so the winner is decided by the name tie-break —
	// and Latin «O» sorts before Cyrillic «А» (Russian collation agrees),
	// so «Ozon Банк» leads since the 2026-07-28 rename. The assertion that
	// matters is «one best + one other», not which of the tied two shows.
	if superRow == nil || superRow.Best == nil || superRow.Best.BankName != "Ozon Банк" || superRow.OthersCount != 1 {
		t.Fatalf("overview supermarkets = %+v, want best Ozon Банк with 1 other (5%% tie → bank-name order)", superRow)
	}
	// Selected-but-unmapped rows land in the «Только в одном банке» tail
	// instead of being dropped from the feed (redesign 2026-08-06): Транспорт
	// (Альфа-Банк, 7%) plus Ozon's Фастфуд and Кафе и Рестораны (5% each);
	// the ranking puts the 7% row first.
	// Two rows in the bank's-own tail, both there for the right reason:
	// «Альфа-Тревел» is a service category the taxonomy has no canonical
	// for, and Озон's «Кафе и Рестораны» is a title its seeded catalog does
	// not carry — the helper created it as a private row, and a row nobody
	// has mapped stays out of the cross-bank list. 7% before 5%, both ₽.
	if len(overview.SingleBank) != 2 || overview.SingleBank[0].Title != "Альфа-Тревел" ||
		overview.SingleBank[0].BankName != "Альфа-Банк" || len(overview.SingleBank[0].Ranked) != 1 ||
		overview.SingleBank[1].BankName != "Ozon Банк" {
		t.Fatalf("overview bank_rows = %+v, want Альфа-Тревел then the Озон row", overview.SingleBank)
	}
	if len(overview.Clients) != 3 {
		t.Fatalf("overview clients = %d, want 3", len(overview.Clients))
	}
	for _, c := range overview.Clients {
		switch c.BankName {
		case "Альфа-Банк":
			if c.PeriodID == nil || c.SlotsUsed != 4 || c.MaxCategories == nil || *c.MaxCategories != 4 {
				t.Fatalf("overview Альфа-Банк = %+v, want active period 4/4", c)
			}
			if c.HolderLabel == nil || *c.HolderLabel != "Мама" {
				t.Fatalf("overview Альфа-Банк holder = %v, want Мама", c.HolderLabel)
			}
		case "Ozon Банк":
			if c.SlotsUsed != 4 || c.MaxCategories == nil || *c.MaxCategories != 5 {
				t.Fatalf("overview Озон = %+v, want 4/5 (override)", c)
			}
			// Both plastics of the client hang off ONE row sharing ONE
			// period/slot count — the re-keying's core claim.
			if len(c.Cards) != 2 {
				t.Fatalf("overview Озон cards = %d, want 2 plastics on one client", len(c.Cards))
			}
		case "ВТБ":
			if c.PeriodID != nil || c.TierName != nil {
				t.Fatalf("overview ВТБ = %+v, want no period, no tier", c)
			}
		}
	}
	if overview.SelectionOpensDay == nil || *overview.SelectionOpensDay != 25 {
		t.Fatalf("selection_opens_day = %v, want 25", overview.SelectionOpensDay)
	}
	// CB-09.b (2026-08-27): the ритуал date is per bank, not only aggregated —
	// and it comes from the bank's program, so the ВТБ client answers with 26
	// even though it has no tier. The mark itself is computed from *today*,
	// not from the requested month: the July fixture leaves the current
	// period unfilled, so every client has one pending.
	thisMonth := time.Now().In(time.FixedZone("MSK", 3*60*60)).Format("2006-01") + "-01"
	seenAlfa, seenVTB := false, false
	for _, c := range overview.Clients {
		if c.PendingFrom == nil || *c.PendingFrom != thisMonth {
			t.Fatalf("overview %s pending_from = %v, want %s (current period unfilled)", c.BankName, c.PendingFrom, thisMonth)
		}
		switch c.BankName {
		case "Альфа-Банк":
			seenAlfa = true
			if c.SelectionOpensDay == nil || *c.SelectionOpensDay != 25 {
				t.Fatalf("Альфа-Банк selection_opens_day = %v, want 25", c.SelectionOpensDay)
			}
		case "ВТБ":
			seenVTB = true
			if c.SelectionOpensDay == nil || *c.SelectionOpensDay != 26 {
				t.Fatalf("ВТБ selection_opens_day = %v, want 26 (bank program, not the client tier)", c.SelectionOpensDay)
			}
		}
	}
	if !seenAlfa || !seenVTB {
		t.Fatalf("overview clients missing Альфа-Банк/ВТБ rows: %+v", overview.Clients)
	}

	// Screenshots are editable after creation (2026-07-09): upload →
	// attach to an existing period → visible → detach → gone (row and file).
	// Upload guards: the allowlist rejects a non-image part, and the byte cap
	// rejects an over-sized one before it reaches disk. Both bound this route
	// specifically — huma's MaxBodyBytes never applies on the multipart path.
	if status, body := owner.uploadStatus("notes.txt", "text/plain", []byte("nope")); status != http.StatusUnprocessableEntity {
		t.Fatalf("text/plain upload = %d (%s), want 422", status, body)
	}
	if status, _ := owner.uploadStatus("huge.png", "image/png", make([]byte, 11<<20)); status < 400 {
		t.Fatalf("11 MiB upload = %d, want a 4xx", status)
	}

	// Parsing spills a part over a few KB to the temp directory; accepted or
	// refused, nothing may stay there once the request is answered.
	spill := t.TempDir()
	t.Setenv("TMPDIR", spill)
	owner.upload("big.png", "image/png", make([]byte, 64<<10))
	if status, _ := owner.uploadStatus("big.txt", "text/plain", make([]byte, 64<<10)); status != http.StatusUnprocessableEntity {
		t.Fatalf("text/plain upload = %d, want 422", status)
	}
	if left, err := os.ReadDir(spill); err != nil || len(left) != 0 {
		t.Fatalf("uploads left %d file(s) in the temp directory (%v)", len(left), err)
	}

	attID := owner.upload("menu.png", "image/png", []byte("fake-png-bytes"))
	owner.must("POST", fmt.Sprintf("/api/v1/cashback/offer-periods/%d/attachments", alfaPeriod.ID),
		map[string]any{"attachment_id": attID}, nil, http.StatusNoContent)
	var periodDetail struct {
		AttachmentIDs []string `json:"attachment_ids"`
	}
	owner.must("GET", fmt.Sprintf("/api/v1/cashback/offer-periods/%d", alfaPeriod.ID), nil, &periodDetail, http.StatusOK)
	if len(periodDetail.AttachmentIDs) != 1 || periodDetail.AttachmentIDs[0] != attID {
		t.Fatalf("period attachments = %v, want [%s]", periodDetail.AttachmentIDs, attID)
	}
	owner.must("DELETE", fmt.Sprintf("/api/v1/cashback/offer-periods/%d/attachments/%s", alfaPeriod.ID, attID), nil, nil, http.StatusNoContent)
	owner.must("GET", fmt.Sprintf("/api/v1/cashback/offer-periods/%d", alfaPeriod.ID), nil, &periodDetail, http.StatusOK)
	if len(periodDetail.AttachmentIDs) != 0 {
		t.Fatalf("period attachments after detach = %v, want empty", periodDetail.AttachmentIDs)
	}
	// Orphaned attachment row is gone: raw content endpoint 404s.
	if got := owner.do("GET", "/api/v1/attachments/"+attID+"/content", nil, nil); got != http.StatusNotFound {
		t.Fatalf("orphaned attachment content: status %d, want 404", got)
	}

	// «За все покупки» (corrected 2026-07-09): an ORDINARY selectable
	// category — it consumes a slot like any other; its only quirk is that it
	// pays when no other selected category matches, which the lookup shows as
	// the fallback section and the overview as «Остальное».
	var allPurchasesID int64
	for _, c := range cats {
		if c.Slug == "all-purchases" {
			allPurchasesID = c.ID
		}
	}
	baseOffer := struct {
		ID int64 `json:"id"`
	}{}
	owner.must("POST", "/api/v1/cashback/category-offers", map[string]any{
		"offer_period_id": alfaPeriod.ID, "raw_title": "За все покупки", "percent": "1",
		"canonical_category_id": allPurchasesID, "kind": "regular",
		"bank_category_id": bankCatalogRow(t, owner, alfa.BankID, "За все покупки"),
	}, &baseOffer, http.StatusCreated)
	if got := sel(baseOffer.ID, july10); got != http.StatusConflict {
		t.Fatalf("«За все покупки» at full slots: %d, want 409 — it takes a slot like any category", got)
	}
	// Free a slot (drop the unmapped Транспорт row with its selection)…
	owner.must("DELETE", fmt.Sprintf("/api/v1/cashback/category-offers/%d", travel.ID), nil, nil, http.StatusNoContent)
	// …now it selects fine.
	if got := sel(baseOffer.ID, july10); got != http.StatusCreated {
		t.Fatalf("«За все покупки» after freeing a slot: %d, want 201", got)
	}
	owner.must("GET", "/api/v1/cashback/lookup?category=taxi&date=2026-07-15", nil, &lookup, http.StatusOK)
	if len(lookup.Ranked) != 0 || lookup.Message != "нет активных выборов" {
		t.Fatalf("taxi after base row: ranked=%d msg=%q, want empty + message", len(lookup.Ranked), lookup.Message)
	}
	if len(lookup.Fallback) != 1 || lookup.Fallback[0].BankName != "Альфа-Банк" || *lookup.Fallback[0].Percent != "1" {
		t.Fatalf("taxi fallback = %+v, want Альфа-Банк 1%% base", lookup.Fallback)
	}
	owner.must("GET", "/api/v1/cashback/overview?date=2026-07-15", nil, &overview, http.StatusOK)
	if overview.Base == nil || overview.Base.Best.BankName != "Альфа-Банк" || *overview.Base.Best.Percent != "1" {
		t.Fatalf("overview base = %+v, want Альфа-Банк 1%%", overview.Base)
	}
	// The same 5 selected rows as above; the still-unselected Рестораны stays
	// hidden (slots full again → unpickable); «За все покупки» must route to
	// base, never here.
	if len(overview.Categories) != 5 {
		t.Fatalf("base row must not appear among categories, got %d, want 5", len(overview.Categories))
	}
	for _, g := range overview.Categories {
		if g.Slug == "all-purchases" {
			t.Fatalf("base row leaked into categories: %+v", g)
		}
	}

	// Держатель is editable on the client (PUT /bank-clients/{id}).
	owner.must("PUT", fmt.Sprintf("/api/v1/bank-clients/%d", ozonClient.ID),
		map[string]any{"label": "Стас", "program_tier_id": ozonStd.ID}, nil, http.StatusOK)
	owner.must("GET", "/api/v1/cashback/overview?date=2026-07-15", nil, &overview, http.StatusOK)
	for _, c := range overview.Clients {
		if c.BankName == "Ozon Банк" && (c.HolderLabel == nil || *c.HolderLabel != "Стас") {
			t.Fatalf("Озон holder after PUT = %v, want Стас", c.HolderLabel)
		}
	}

	// A whole mistaken period can be deleted with everything under it.
	var scratch periodJSON
	owner.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
		"bank_client_id": alfaClient.ID, "period_start": "2026-08-01", "period_end": "2026-08-31",
	}, &scratch, http.StatusCreated)
	bankOfPeriod[scratch.ID] = alfa.BankID
	scratchOffer := addOffer(scratch.ID, "Книги", "3", nil)
	if got := sel(scratchOffer.ID, "2026-08-10T10:00:00Z"); got != http.StatusCreated {
		t.Fatalf("scratch selection: %d", got)
	}
	scratchShot := owner.upload("scratch.png", "image/png", []byte("fake-png-bytes"))
	owner.must("POST", fmt.Sprintf("/api/v1/cashback/offer-periods/%d/attachments", scratch.ID),
		map[string]any{"attachment_id": scratchShot}, nil, http.StatusNoContent)
	owner.must("DELETE", fmt.Sprintf("/api/v1/cashback/offer-periods/%d", scratch.ID), nil, nil, http.StatusNoContent)
	if got := owner.do("GET", fmt.Sprintf("/api/v1/cashback/offer-periods/%d", scratch.ID), nil, nil); got != http.StatusNotFound {
		t.Fatalf("deleted period still readable: %d, want 404", got)
	}
	// The screenshot goes with the record it hung off, rather than
	// staying on disk with no link left that could ever reach it.
	if got := owner.do("GET", "/api/v1/attachments/"+scratchShot+"/content", nil, nil); got != http.StatusNotFound {
		t.Fatalf("attachment after period delete: %d, want 404", got)
	}

	// --- E2E step 5: lookup supermarkets on July 15 → both cards ranked
	// (same currency), Альфа-Банк with its static 7000₽ cap ---
	owner.must("GET", "/api/v1/cashback/lookup?category=supermarkets&date=2026-07-15", nil, &lookup, http.StatusOK)
	if len(lookup.Ranked) != 2 {
		t.Fatalf("supermarkets ranked = %d entries, want 2 (got %+v)", len(lookup.Ranked), lookup.Ranked)
	}
	names := map[string]bool{}
	for _, e := range lookup.Ranked {
		names[e.BankName] = true
		if e.CurrencyKind != "rub" {
			t.Fatalf("ranked entry %s currency %s, want rub", e.BankName, e.CurrencyKind)
		}
		if e.BankName == "Альфа-Банк" && (e.CapValue == nil || *e.CapValue != "7000") {
			t.Fatalf("Альфа-Банк cap = %v, want static 7000", e.CapValue)
		}
		if e.BankName == "Альфа-Банк" && e.HolderLabel != "Мама" {
			t.Fatalf("Альфа-Банк holder = %q, want Мама (whose plastic to pull out)", e.HolderLabel)
		}
	}
	if !names["Альфа-Банк"] || !names["Ozon Банк"] {
		t.Fatalf("ranked banks = %v, want Альфа-Банк + Ozon Банк", names)
	}

	// --- E2E step 6: АЗС → only Альфа-Банк; Такси → «нет активных выборов» ---
	owner.must("GET", "/api/v1/cashback/lookup?category=gas-stations&date=2026-07-15", nil, &lookup, http.StatusOK)
	if len(lookup.Ranked) != 1 || lookup.Ranked[0].BankName != "Альфа-Банк" {
		t.Fatalf("gas-stations ranked = %+v, want only Альфа-Банк", lookup.Ranked)
	}
	owner.must("GET", "/api/v1/cashback/lookup?category=taxi&date=2026-07-15", nil, &lookup, http.StatusOK)
	if len(lookup.Ranked) != 0 || lookup.Message != "нет активных выборов" {
		t.Fatalf("taxi lookup = %+v %q, want empty + «нет активных выборов»", lookup.Ranked, lookup.Message)
	}

	// --- E2E step 7: the same lookup as another user → empty (scoping) ---
	var otherLookup lookupJSON
	other.must("GET", "/api/v1/cashback/lookup?category=supermarkets&date=2026-07-15", nil, &otherLookup, http.StatusOK)
	if len(otherLookup.Ranked) != 0 {
		t.Fatalf("user B sees %d ranked entries, want 0 (auth scoping)", len(otherLookup.Ranked))
	}
	// …and user B cannot read user A's period at all.
	if got := other.do("GET", fmt.Sprintf("/api/v1/cashback/helper-context?offer_period_id=%d", ozonPeriod.ID), nil, nil); got != http.StatusNotFound {
		t.Fatalf("user B reading user A's helper-context: %d, want 404", got)
	}
	// Unauthenticated requests are rejected outright.
	anon := newClient(t, srv.URL)
	if got := anon.do("GET", "/api/v1/cashback/lookup?category=supermarkets", nil, nil); got != http.StatusUnauthorized {
		t.Fatalf("anonymous lookup: %d, want 401", got)
	}

	// --- Picker catalogs (redesign 2026-07-16): seeded bank_category rows
	// with resolved emoji, custom rows, the offer↔catalog FK, brand colors ---

	// Brand colors are seeded and exposed on bank-list.
	var banksWithColor []struct {
		ID       int32   `json:"id"`
		Name     string  `json:"name"`
		ColorHex *string `json:"color_hex"`
	}
	owner.must("GET", "/api/v1/banks", nil, &banksWithColor, http.StatusOK)
	for _, b := range banksWithColor {
		if b.Name == "Альфа-Банк" && (b.ColorHex == nil || *b.ColorHex != "#EF3124") {
			t.Fatalf("Альфа-Банк color_hex = %v, want #EF3124", b.ColorHex)
		}
	}

	// Canonical categories carry the seeded emoji.
	var catsWithEmoji []struct {
		Slug  string  `json:"slug"`
		Emoji *string `json:"emoji"`
	}
	owner.must("GET", "/api/v1/cashback/canonical-categories", nil, &catsWithEmoji, http.StatusOK)
	for _, c := range catsWithEmoji {
		if c.Slug == "supermarkets" && (c.Emoji == nil || *c.Emoji != "🛒") {
			t.Fatalf("supermarkets emoji = %v, want 🛒", c.Emoji)
		}
	}

	// The period detail exposes its bank (the SPA fetches that bank's catalog).
	var periodBank struct {
		BankID int32 `json:"bank_id"`
	}
	owner.must("GET", fmt.Sprintf("/api/v1/cashback/offer-periods/%d", alfaPeriod.ID), nil, &periodBank, http.StatusOK)
	if periodBank.BankID != alfa.BankID {
		t.Fatalf("period bank_id = %d, want %d", periodBank.BankID, alfa.BankID)
	}

	type bankCategoryJSON struct {
		ID                  int64   `json:"id"`
		Title               string  `json:"title"`
		CanonicalCategoryID *int64  `json:"canonical_category_id"`
		CanonicalTitleRu    *string `json:"canonical_title_ru"`
		Kind                string  `json:"kind"`
		Emoji               *string `json:"emoji"`
		IsCustom            bool    `json:"is_custom"`
	}
	var alfaCatalog []bankCategoryJSON
	owner.must("GET", fmt.Sprintf("/api/v1/cashback/banks/%d/categories", alfa.BankID), nil, &alfaCatalog, http.StatusOK)
	findCatalogRow := func(title string) bankCategoryJSON {
		for _, r := range alfaCatalog {
			if r.Title == title {
				return r
			}
		}
		t.Fatalf("Альфа-Банк catalog misses %q (%d rows)", title, len(alfaCatalog))
		return bankCategoryJSON{}
	}
	// A regular row inherits the canonical's emoji and carries the mapping.
	cafe := findCatalogRow("Кафе и рестораны")
	if cafe.CanonicalCategoryID == nil || cafe.CanonicalTitleRu == nil || cafe.Emoji == nil || *cafe.Emoji != "🍽️" || cafe.Kind != "regular" {
		t.Fatalf("catalog «Кафе и рестораны» = %+v, want mapped regular with inherited 🍽️", cafe)
	}
	// A service row has no canonical and its own emoji override — but it is
	// an ORDINARY regular category (corrected 2026-07-21: special is
	// reserved for granted bonus mechanics, never catalog rows). This is the
	// whole reason bank_category exists next to bank_category_alias.
	trevel := findCatalogRow("Альфа-Тревел")
	if trevel.CanonicalCategoryID != nil || trevel.Kind != "regular" || trevel.Emoji == nil || *trevel.Emoji != "🧳" {
		t.Fatalf("catalog «Альфа-Тревел» = %+v, want canonical-less REGULAR with 🧳", trevel)
	}

	// Custom escape hatch: a new bank category, unmapped; duplicate → 409.
	var custom bankCategoryJSON
	owner.must("POST", "/api/v1/cashback/bank-categories", map[string]any{
		"bank_id": alfa.BankID, "title": "Кофейни", "emoji": "☕",
	}, &custom, http.StatusCreated)
	if !custom.IsCustom || custom.Emoji == nil || *custom.Emoji != "☕" {
		t.Fatalf("custom row = %+v, want is_custom with ☕", custom)
	}
	if got := owner.do("POST", "/api/v1/cashback/bank-categories", map[string]any{
		"bank_id": alfa.BankID, "title": "Кофейни",
	}, nil); got != http.StatusConflict {
		t.Fatalf("duplicate custom bank category: %d, want 409", got)
	}

	// 00019: a custom row belongs to its author alone. Another account's
	// catalog is the seeded one, and the same title is free for them to take
	// — under the old unique (bank_id, title) one account squatted it for
	// everyone, and the seed's is_custom guard then kept the name
	// un-refreshable forever.
	var otherCatalog []bankCategoryJSON
	other.must("GET", fmt.Sprintf("/api/v1/cashback/banks/%d/categories", alfa.BankID), nil, &otherCatalog, http.StatusOK)
	for _, r := range otherCatalog {
		if r.ID == custom.ID || r.Title == "Кофейни" {
			t.Fatalf("another account sees the private catalog row %+v", r)
		}
	}
	var otherCustom bankCategoryJSON
	other.must("POST", "/api/v1/cashback/bank-categories", map[string]any{
		"bank_id": alfa.BankID, "title": "Кофейни", "emoji": "🥐",
	}, &otherCustom, http.StatusCreated)
	if otherCustom.ID == custom.ID {
		t.Fatal("the same title returned the other account's row instead of a new one")
	}

	var otherClient struct {
		ID int64 `json:"id"`
	}
	other.must("POST", "/api/v1/bank-clients", map[string]any{
		"bank_id": alfa.BankID,
	}, &otherClient, http.StatusCreated)
	var otherPeriod struct {
		ID int64 `json:"id"`
	}
	other.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
		"bank_client_id": otherClient.ID, "period_start": "2026-07-01", "period_end": "2026-07-31",
	}, &otherPeriod, http.StatusCreated)
	// Invisible reads as «not found», so the id cannot probe for existence
	// either — a private row is unattachable, not merely unlisted.
	if got := other.do("POST", "/api/v1/cashback/category-offers", map[string]any{
		"offer_period_id": otherPeriod.ID, "raw_title": "Кофейни", "bank_category_id": custom.ID,
	}, nil); got != http.StatusNotFound {
		t.Fatalf("offer citing another account's private catalog row: %d, want 404", got)
	}

	// The alias an entry writes is the author's too. Before 00019 this upsert
	// replaced the mapping every other account got suggested for the same
	// (bank, raw title), silently and with no UI action behind it.
	other.must("POST", "/api/v1/cashback/category-offers", map[string]any{
		"offer_period_id": otherPeriod.ID, "raw_title": "Барбершопы",
		"canonical_category_id": *cafe.CanonicalCategoryID, "percent": "5",
		"bank_category_id": bankCatalogRow(t, other, alfa.BankID, "Барбершопы"),
	}, nil, http.StatusCreated)
	var authorSuggestion suggestionJSON
	other.must("GET", "/api/v1/cashback/alias-suggestion?offer_period_id="+
		fmt.Sprint(otherPeriod.ID)+"&raw_title="+url.QueryEscape("Барбершопы"), nil, &authorSuggestion, http.StatusOK)
	if authorSuggestion.Suggestion == nil {
		t.Fatal("the author's own alias is not suggested back to them")
	}
	var strangerSuggestion suggestionJSON
	owner.must("GET", "/api/v1/cashback/alias-suggestion?offer_period_id="+
		fmt.Sprint(alfaPeriod.ID)+"&raw_title="+url.QueryEscape("Барбершопы"), nil, &strangerSuggestion, http.StatusOK)
	if strangerSuggestion.Suggestion != nil {
		t.Fatalf("another account inherited the private alias: %+v", strangerSuggestion.Suggestion)
	}

	// An offer picked from the catalog carries the traceability FK…
	var pickedOffer struct {
		ID             int64  `json:"id"`
		RawTitle       string `json:"raw_title"`
		BankCategoryID *int64 `json:"bank_category_id"`
	}
	owner.must("POST", "/api/v1/cashback/category-offers", map[string]any{
		"offer_period_id": alfaPeriod.ID, "raw_title": custom.Title, "bank_category_id": custom.ID, "percent": "7",
	}, &pickedOffer, http.StatusCreated)
	if pickedOffer.BankCategoryID == nil || *pickedOffer.BankCategoryID != custom.ID {
		t.Fatalf("offer bank_category_id = %v, want %d", pickedOffer.BankCategoryID, custom.ID)
	}
	// …but another bank's catalog row is rejected (integrity, 422).
	var ozonCatalog []bankCategoryJSON
	owner.must("GET", fmt.Sprintf("/api/v1/cashback/banks/%d/categories", ozon.BankID), nil, &ozonCatalog, http.StatusOK)
	if len(ozonCatalog) == 0 {
		t.Fatal("Ozon Банк catalog is empty — seed missing")
	}
	if got := owner.do("POST", "/api/v1/cashback/category-offers", map[string]any{
		"offer_period_id": alfaPeriod.ID, "raw_title": "чужая", "bank_category_id": ozonCatalog[0].ID,
	}, nil); got != http.StatusUnprocessableEntity {
		t.Fatalf("offer with another bank's catalog row: %d, want 422", got)
	}

	// A catalog row a recorded menu cites cannot be deleted: since 00039 the
	// FK is ON DELETE RESTRICT, so history keeps pointing at the row it was
	// entered with. The API refuses in Russian before Postgres has to.
	if got := owner.do("DELETE", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", custom.ID), nil, nil); got != http.StatusConflict {
		t.Fatalf("deleting a cited catalog row: %d, want 409", got)
	}
	var periodAfter struct {
		Offers []struct {
			ID             int64  `json:"id"`
			RawTitle       string `json:"raw_title"`
			BankCategoryID int64  `json:"bank_category_id"`
		} `json:"offers"`
	}
	owner.must("GET", fmt.Sprintf("/api/v1/cashback/offer-periods/%d", alfaPeriod.ID), nil, &periodAfter, http.StatusOK)
	found := false
	for _, o := range periodAfter.Offers {
		if o.ID == pickedOffer.ID {
			found = true
			if o.BankCategoryID != custom.ID || o.RawTitle != "Кофейни" {
				t.Fatalf("offer after the refused delete = %+v, want it still citing the row", o)
			}
		}
	}
	if !found {
		t.Fatal("picked offer vanished")
	}

	// NFC + homoglyph normalization: the REAL Альфа spelling with a Latin
	// «p» inside «pестораны» still resolves through the alias table.
	var homoglyphSuggestion suggestionJSON
	owner.must("GET", "/api/v1/cashback/alias-suggestion?offer_period_id="+
		fmt.Sprint(alfaPeriod.ID)+"&raw_title="+url.QueryEscape("Кафе и pестораны"), nil, &homoglyphSuggestion, http.StatusOK)
	if homoglyphSuggestion.Suggestion == nil || homoglyphSuggestion.Suggestion.Slug != "restaurants" {
		t.Fatalf("homoglyph title suggestion = %+v, want restaurants", homoglyphSuggestion.Suggestion)
	}

	// --- MCC module: embedded dictionary seed + snapshot import (membership
	// left the seed with ADR-0004 — a deployment runs `mcc-import` per bank),
	// search, per-bank resolve, change journal ---

	for _, imp := range []struct{ bank, title string }{
		{"Альфа-Банк", "Продукты"},
		{"ВТБ", "Супермаркеты"},
		{"Ozon Банк", "Супермаркеты"},
	} {
		snap := fmt.Sprintf(`{
			"schema_version": 2, "bank": %q, "captured_at": "2026-09-01",
			"source": {"id": "e2e-doc", "file": "e2e.json", "sha256": "e2e0000000000000"},
			"categories": [{"title": %q, "mcc": ["5411"]}]}`, imp.bank, imp.title)
		if err := mcc.ImportSnapshot(ctx, pool, []byte(snap), false, nil); err != nil {
			t.Fatalf("mcc-import %s: %v", imp.bank, err)
		}
	}

	if got := anon.do("GET", "/api/v1/mcc/resolve?code=5411", nil, nil); got != http.StatusUnauthorized {
		t.Fatalf("anonymous mcc resolve: %d, want 401", got)
	}

	type mccCodeJSON struct {
		Code string `json:"code"`
		Name string `json:"name"`
	}
	var codes []mccCodeJSON
	owner.must("GET", "/api/v1/mcc/codes?query=5411", nil, &codes, http.StatusOK)
	found5411 := false
	for _, c := range codes {
		if c.Code == "5411" {
			found5411 = true
			if c.Name == "" {
				t.Fatal("5411 dictionary row has empty name")
			}
		}
	}
	if !found5411 {
		t.Fatalf("codes?query=5411 = %+v, want a 5411 row", codes)
	}
	// Leading-zero code path (742 stored as smallint, padded in the API).
	owner.must("GET", "/api/v1/mcc/codes?query=0742", nil, &codes, http.StatusOK)
	if len(codes) == 0 || codes[0].Code != "0742" {
		t.Fatalf("codes?query=0742 = %+v, want 0742 first", codes)
	}
	// Name-substring search in Cyrillic.
	owner.must("GET", "/api/v1/mcc/codes?query="+url.QueryEscape("аптек"), nil, &codes, http.StatusOK)
	if len(codes) == 0 {
		t.Fatal("codes?query=аптек returned nothing")
	}

	var resolved struct {
		Code  mccCodeJSON `json:"code"`
		Banks []struct {
			BankName      string  `json:"bank_name"`
			Title         string  `json:"title"`
			Kind          string  `json:"kind"`
			Emoji         *string `json:"emoji"`
			CanonicalSlug *string `json:"canonical_slug"`
		} `json:"banks"`
		Canonicals []struct {
			Slug string `json:"slug"`
		} `json:"canonicals"`
	}
	owner.must("GET", "/api/v1/mcc/resolve?code=5411", nil, &resolved, http.StatusOK)
	gotBanks := map[string]string{}
	for _, b := range resolved.Banks {
		gotBanks[b.BankName] = b.Title
		if b.BankName == "Альфа-Банк" && (b.Emoji == nil || *b.Emoji != "🛒") {
			t.Fatalf("5411 Альфа-Банк emoji = %v, want inherited 🛒", b.Emoji)
		}
	}
	// Альфа's live menu says «Продукты» (verified 2026-07-22).
	for bank, want := range map[string]string{"Альфа-Банк": "Продукты", "ВТБ": "Супермаркеты", "Ozon Банк": "Супермаркеты"} {
		if gotBanks[bank] != want {
			t.Fatalf("5411 at %s = %q, want %s (all: %v)", bank, gotBanks[bank], want, gotBanks)
		}
	}
	// CB-11's board for the same code: what the точка screen offers to pay
	// with. The fixture's menu rows were entered by title with a canonical
	// mapping and no bank_category_id — the shape the board used to drop
	// entirely, which is why «for every PoS it showed no cards»
	// (report 2026-08-28). A bank counts a code through its own catalog row;
	// a selected row matching that row's canonical is the same answer.
	var board struct {
		Ranked []struct {
			BankName string  `json:"bank_name"`
			RawTitle string  `json:"raw_title"`
			Percent  *string `json:"percent"`
		} `json:"ranked"`
		Base []struct {
			BankName string `json:"bank_name"`
		} `json:"base"`
	}
	owner.must("GET", "/api/v1/cashback/mcc-board?code=5411&date=2026-07-15", nil, &board, http.StatusOK)
	rankedBanks := map[string]string{}
	for _, r := range board.Ranked {
		rankedBanks[r.BankName] = r.RawTitle
	}
	if len(board.Ranked) == 0 {
		t.Fatalf("mcc-board 5411: nothing ranked — the fixture has selected supermarket rows at Альфа-Банк and Ozon Банк")
	}
	if _, ok := rankedBanks["Альфа-Банк"]; !ok {
		t.Fatalf("mcc-board 5411 ranked %v, want Альфа-Банк among them", rankedBanks)
	}
	// A code no bank counts falls through to «Кешбэк на всё» rather than
	// ranking a category that does not cover it.
	var boardOther struct {
		Ranked []struct {
			BankName string `json:"bank_name"`
		} `json:"ranked"`
	}
	owner.must("GET", "/api/v1/cashback/mcc-board?code=7995&date=2026-07-15", nil, &boardOther, http.StatusOK)
	for _, r := range boardOther.Ranked {
		t.Fatalf("mcc-board 7995 ranked %s — no seeded catalog row holds that code", r.BankName)
	}

	haveSupermarkets := false
	for _, c := range resolved.Canonicals {
		if c.Slug == "supermarkets" {
			haveSupermarkets = true
		}
	}
	if !haveSupermarkets {
		t.Fatalf("5411 canonicals = %+v, want supermarkets", resolved.Canonicals)
	}
	// Unknown code → 404 (dictionary is the gate).
	if got := owner.do("GET", "/api/v1/mcc/resolve?code=0001", nil, nil); got != http.StatusNotFound {
		t.Fatalf("resolve unknown code: %d, want 404", got)
	}

	// The snapshot imports above were each category's first load: journal is
	// non-empty, all `imported` (per-category baseline), never «added» noise.
	var changes []struct {
		Action string `json:"action"`
		Source string `json:"source"`
	}
	owner.must("GET", "/api/v1/mcc/changes?limit=500", nil, &changes, http.StatusOK)
	if len(changes) == 0 {
		t.Fatal("mcc change journal empty after seed")
	}
	for _, c := range changes {
		if c.Action != "imported" {
			t.Fatalf("baseline journal action = %q (%s), want imported", c.Action, c.Source)
		}
	}
	// Idempotency of the journal itself: a third seed run writes nothing new
	// (the double run at the top already proved membership idempotency).
	var journalCount int
	if err := pool.QueryRow(ctx, "select count(*) from mcc_change").Scan(&journalCount); err != nil {
		t.Fatal(err)
	}
	if err := seed.Run(ctx, pool); err != nil {
		t.Fatalf("third seed run: %v", err)
	}
	var journalAfter int
	if err := pool.QueryRow(ctx, "select count(*) from mcc_change").Scan(&journalAfter); err != nil {
		t.Fatal(err)
	}
	if journalAfter != journalCount {
		t.Fatalf("journal grew on a no-change seed re-run: %d → %d", journalCount, journalAfter)
	}

	// --- Merchant base (2026-07-29): import-pos loads the mcc-codes.ru
	// scrape into point_of_sale (upsert by the site's row UUID, unknown-MCC
	// and malformed rows skipped, absent rows kept), merchant search rides
	// the 00013 trigram indexes. ---

	posFixture := "id;title;merchant_title;mcc;type;address;confirmations;created_at;actual_at\n" +
		"9e0e3ba5-0001-4000-8000-000000000001;Тестовый Магазин;TESTOVY MAGAZIN;5411;offline;Москва, ул. Ленина 1;5;2024-05-01;2026-06-15\n" +
		"9e0e3ba5-0002-4000-8000-000000000002;Ветклиника Кот;;742;online;;0;2023-11-10;\n" +
		"9e0e3ba5-0003-4000-8000-000000000003;\"Кафе \"\"Уют\"\"\";CAFE UYUT;5814;;Казань;2;2024-01-20;2025-12-01\n" +
		"9e0e3ba5-0004-4000-8000-000000000004;Кафе Ночь;CAFE NOCH;5814;app;Пермь;7;2024-02-02;2026-01-01\n" +
		"9e0e3ba5-0005-4000-8000-000000000005;Неизвестный Код;;123;offline;;1;2024-03-03;\n" +
		"not-a-uuid;Битая Строка;;5411;offline;;0;2024-04-04;\n"
	posStats, err := mcc.ImportPointsOfSale(ctx, pool, strings.NewReader(posFixture), nil)
	if err != nil {
		t.Fatalf("import-pos: %v", err)
	}
	if posStats.Upserted != 4 || posStats.BadRows != 1 || posStats.UnknownMCCRows != 1 {
		t.Fatalf("import-pos stats = %+v, want 4 upserted / 1 bad / 1 unknown-mcc", posStats)
	}
	var posCount int
	if err := pool.QueryRow(ctx, "select count(*) from point_of_sale").Scan(&posCount); err != nil {
		t.Fatal(err)
	}
	if posCount != 4 {
		t.Fatalf("point_of_sale count = %d, want 4 (unknown-MCC and malformed rows skipped)", posCount)
	}
	// Idempotent re-import: same counts, nothing duplicated.
	if _, err := mcc.ImportPointsOfSale(ctx, pool, strings.NewReader(posFixture), nil); err != nil {
		t.Fatalf("import-pos re-run: %v", err)
	}
	if err := pool.QueryRow(ctx, "select count(*) from point_of_sale").Scan(&posCount); err != nil {
		t.Fatal(err)
	}
	if posCount != 4 {
		t.Fatalf("point_of_sale count after re-import = %d, want 4", posCount)
	}
	// A changed row re-lands via the upsert (confirmations 7 → 9).
	bumped := strings.Replace(posFixture, ";Пермь;7;", ";Пермь;9;", 1)
	if _, err := mcc.ImportPointsOfSale(ctx, pool, strings.NewReader(bumped), nil); err != nil {
		t.Fatalf("import-pos bumped run: %v", err)
	}
	var nochConfirmations int64
	if err := pool.QueryRow(ctx,
		"select confirmations from point_of_sale where id = '9e0e3ba5-0004-4000-8000-000000000004'").Scan(&nochConfirmations); err != nil {
		t.Fatal(err)
	}
	if nochConfirmations != 9 {
		t.Fatalf("re-imported confirmations = %d, want 9", nochConfirmations)
	}

	if got := anon.do("GET", "/api/v1/mcc/merchants?query="+url.QueryEscape("кафе"), nil, nil); got != http.StatusUnauthorized {
		t.Fatalf("anonymous merchant search: %d, want 401", got)
	}
	type merchantJSON struct {
		ID            string  `json:"id"`
		Name          string  `json:"name"`
		MerchantTitle *string `json:"merchant_title"`
		MCC           string  `json:"mcc"`
		Type          *string `json:"type"`
		Confirmations int64   `json:"confirmations"`
	}
	type merchantPageJSON struct {
		Items []merchantJSON `json:"items"`
		Total int64          `json:"total"`
	}
	// Case-insensitive Cyrillic substring, ranked by confirmations.
	var merchants merchantPageJSON
	owner.must("GET", "/api/v1/mcc/merchants?query="+url.QueryEscape("кафе"), nil, &merchants, http.StatusOK)
	if len(merchants.Items) != 2 || merchants.Total != 2 {
		t.Fatalf("merchants?query=кафе = %+v, want 2 rows and total 2", merchants)
	}
	if merchants.Items[0].Name != "Кафе Ночь" || merchants.Items[0].Confirmations != 9 {
		t.Fatalf("merchant ranking = %+v, want Кафе Ночь (9 confirmations) first", merchants.Items)
	}
	if merchants.Items[1].Name != `Кафе "Уют"` {
		t.Fatalf("quoted-title row = %+v, want Кафе \"Уют\"", merchants.Items[1])
	}
	// Words match in any order and across the two searched fields: «ночь
	// кафе» is the same question as «кафе ночь», and «кафе noch» spans name +
	// merchant_title (report 2026-08-24 — a row findable only by typing its
	// words in the stored order is a row the user cannot find).
	for _, q := range []string{"ночь кафе", "кафе noch", "  НОЧЬ   кафе  "} {
		owner.must("GET", "/api/v1/mcc/merchants?query="+url.QueryEscape(q), nil, &merchants, http.StatusOK)
		if len(merchants.Items) != 1 || merchants.Items[0].Name != "Кафе Ночь" {
			t.Fatalf("merchants?query=%q = %+v, want only Кафе Ночь", q, merchants.Items)
		}
	}
	// Paging: the page carries the total of the whole match set, so the list
	// knows there is more to load; offset walks past the first row without
	// repeating it.
	owner.must("GET", "/api/v1/mcc/merchants?limit=1&query="+url.QueryEscape("кафе"), nil, &merchants, http.StatusOK)
	if len(merchants.Items) != 1 || merchants.Total != 2 || merchants.Items[0].Name != "Кафе Ночь" {
		t.Fatalf("first page = %+v, want 1 of 2 rows starting at Кафе Ночь", merchants)
	}
	owner.must("GET", "/api/v1/mcc/merchants?limit=1&offset=1&query="+url.QueryEscape("кафе"), nil, &merchants, http.StatusOK)
	if len(merchants.Items) != 1 || merchants.Total != 2 || merchants.Items[0].Name != `Кафе "Уют"` {
		t.Fatalf("second page = %+v, want the second row and the same total", merchants)
	}
	owner.must("GET", "/api/v1/mcc/merchants?offset=99&query="+url.QueryEscape("кафе"), nil, &merchants, http.StatusOK)
	if len(merchants.Items) != 0 {
		t.Fatalf("past the last page = %+v, want no rows", merchants.Items)
	}
	// Type filter: the fixture has one app row (Кафе Ночь), one online
	// (Ветклиника Кот) and two offline; an empty type still means «any».
	owner.must("GET", "/api/v1/mcc/merchants?type=app&query="+url.QueryEscape("кафе"), nil, &merchants, http.StatusOK)
	if len(merchants.Items) != 1 || merchants.Items[0].Name != "Кафе Ночь" || merchants.Total != 1 {
		t.Fatalf("type=app = %+v, want only Кафе Ночь and a total of 1 (the count follows the filter)", merchants)
	}
	owner.must("GET", "/api/v1/mcc/merchants?type=offline&query="+url.QueryEscape("кафе"), nil, &merchants, http.StatusOK)
	if len(merchants.Items) != 0 {
		t.Fatalf("type=offline&кафе = %+v, want no rows (the quoted café has no type)", merchants.Items)
	}
	owner.must("GET", "/api/v1/mcc/merchants?type=&query="+url.QueryEscape("кафе"), nil, &merchants, http.StatusOK)
	if len(merchants.Items) != 2 {
		t.Fatalf("empty type = %+v, want both café rows", merchants.Items)
	}
	if got := owner.do("GET", "/api/v1/mcc/merchants?type=shop&query="+url.QueryEscape("кафе"), nil, nil); got != http.StatusUnprocessableEntity {
		t.Fatalf("unknown type: %d, want 422", got)
	}

	// A LIKE wildcard typed by the user is a literal, not a pattern.
	owner.must("GET", "/api/v1/mcc/merchants?query="+url.QueryEscape("ка%е"), nil, &merchants, http.StatusOK)
	if len(merchants.Items) != 0 {
		t.Fatalf("merchants?query=ка%%е = %+v, want no rows (%% is literal)", merchants.Items)
	}
	// Sub-4-digit MCC comes back zero-padded; empty type maps to null.
	owner.must("GET", "/api/v1/mcc/merchants?query="+url.QueryEscape("ветклиника"), nil, &merchants, http.StatusOK)
	if len(merchants.Items) != 1 || merchants.Items[0].MCC != "0742" {
		t.Fatalf("merchants?query=ветклиника = %+v, want one 0742 row", merchants)
	}
	// merchant_title (Latin) is searched too.
	owner.must("GET", "/api/v1/mcc/merchants?query=testovy", nil, &merchants, http.StatusOK)
	if len(merchants.Items) != 1 || merchants.Items[0].Name != "Тестовый Магазин" {
		t.Fatalf("merchants?query=testovy = %+v, want Тестовый Магазин", merchants)
	}
	// minLength guard.
	if got := owner.do("GET", "/api/v1/mcc/merchants?query="+url.QueryEscape("к"), nil, nil); got != http.StatusUnprocessableEntity {
		t.Fatalf("1-char merchant query: %d, want 422", got)
	}

	// --- Bank-first flow (2026-07-23): DELETE for cards and bank clients.
	// Card delete is plain but scoped; client delete takes its cards with it
	// and is refused (409) while КБ history exists — offer_period /
	// partner_offer keep plain FKs to bank_client, so history physically
	// blocks the delete. ---

	// A scratch card on the account owner's Озон client: invisible to the other
	// user (404), gone for its owner (204).
	var scratchCard cardJSON
	owner.must("POST", "/api/v1/cards", map[string]any{
		"bank_client_id": ozonClient.ID, "last_4_digits": 4444, "payment_system": "mir",
	}, &scratchCard, http.StatusCreated)
	if got := other.do("DELETE", fmt.Sprintf("/api/v1/cards/%d", scratchCard.ID), nil, nil); got != http.StatusNotFound {
		t.Fatalf("foreign card delete: %d, want 404", got)
	}
	owner.must("DELETE", fmt.Sprintf("/api/v1/cards/%d", scratchCard.ID), nil, nil, http.StatusNoContent)
	var cardsLeft []cardJSON
	owner.must("GET", "/api/v1/cards", nil, &cardsLeft, http.StatusOK)
	for _, c := range cardsLeft {
		if c.ID == scratchCard.ID {
			t.Fatal("deleted card still listed")
		}
	}

	// The Альфа-Банк client owns July periods → its delete is blocked.
	if got := owner.do("DELETE", fmt.Sprintf("/api/v1/bank-clients/%d", alfaClient.ID), nil, nil); got != http.StatusConflict {
		t.Fatalf("delete client with periods: %d, want 409", got)
	}

	// A partner offer alone is history too.
	var partnerClient clientJSON
	owner.must("POST", "/api/v1/bank-clients", map[string]any{
		"bank_id": vtbID, "label": "Партнёрский",
	}, &partnerClient, http.StatusCreated)
	var partnerOffer struct {
		ID            int64    `json:"id"`
		MerchantTitle string   `json:"merchant_title"`
		MinAmount     *string  `json:"min_amount"`
		Percent       *string  `json:"percent"`
		AttachmentIDs []string `json:"attachment_ids"`
	}
	owner.must("POST", "/api/v1/cashback/partner-offers", map[string]any{
		"bank_id": vtbID, "bank_client_id": partnerClient.ID, "merchant_title": "Кофейня у дома",
		"percent": "10", "min_amount": "1500",
	}, &partnerOffer, http.StatusCreated)
	if partnerOffer.MinAmount == nil || *partnerOffer.MinAmount != "1500" {
		t.Fatalf("min_amount = %v, want 1500", partnerOffer.MinAmount)
	}

	// A recorded offer is correctable, and correcting it does not disturb
	// the screenshots hanging off it.
	shotID := owner.upload("promo.png", "image/png", []byte("fake-png-bytes"))
	owner.must("POST", fmt.Sprintf("/api/v1/cashback/partner-offers/%d/attachments", partnerOffer.ID),
		map[string]any{"attachment_id": shotID}, nil, http.StatusNoContent)
	owner.must("PUT", fmt.Sprintf("/api/v1/cashback/partner-offers/%d", partnerOffer.ID), map[string]any{
		"bank_id": vtbID, "bank_client_id": partnerClient.ID, "merchant_title": "25% в Авито",
		"percent": "25", "min_amount": "3000",
	}, nil, http.StatusOK)
	owner.must("GET", fmt.Sprintf("/api/v1/cashback/partner-offers/%d", partnerOffer.ID), nil, &partnerOffer, http.StatusOK)
	if partnerOffer.MerchantTitle != "25% в Авито" || partnerOffer.MinAmount == nil || *partnerOffer.MinAmount != "3000" {
		t.Fatalf("after update = %+v, want «25%% в Авито» at min 3000", partnerOffer)
	}
	if len(partnerOffer.AttachmentIDs) != 1 || partnerOffer.AttachmentIDs[0] != shotID {
		t.Fatalf("attachments = %v, want [%s] to survive the update", partnerOffer.AttachmentIDs, shotID)
	}
	// Scoping holds on every new op, as everywhere else.
	if got := other.do("PUT", fmt.Sprintf("/api/v1/cashback/partner-offers/%d", partnerOffer.ID), map[string]any{
		"bank_id": vtbID, "merchant_title": "чужое",
	}, nil); got != http.StatusNotFound {
		t.Fatalf("foreign partner-offer update: %d, want 404", got)
	}
	if got := other.do("GET", fmt.Sprintf("/api/v1/cashback/partner-offers/%d", partnerOffer.ID), nil, nil); got != http.StatusNotFound {
		t.Fatalf("foreign partner-offer get: %d, want 404", got)
	}
	// An offer `other` legitimately owns — the subject of the update probe below.
	var foreignProbe struct {
		ID int64 `json:"id"`
	}
	other.must("POST", "/api/v1/cashback/partner-offers", map[string]any{
		"bank_id": vtbID, "merchant_title": "своё",
	}, &foreignProbe, http.StatusCreated)
	// The offer's OWN id is scoped, but bank_client_id arrives in the body:
	// pointing it at someone else's client would file an invisible row against
	// that account and leave them unable to delete their own client (the FK
	// answers 409 for history they cannot see).
	if got := other.do("POST", "/api/v1/cashback/partner-offers", map[string]any{
		"bank_id": vtbID, "bank_client_id": partnerClient.ID, "merchant_title": "захват",
	}, nil); got != http.StatusNotFound {
		t.Fatalf("partner-offer create on a foreign bank client: %d, want 404", got)
	}
	if got := other.do("PUT", fmt.Sprintf("/api/v1/cashback/partner-offers/%d", foreignProbe.ID), map[string]any{
		"bank_id": vtbID, "bank_client_id": partnerClient.ID, "merchant_title": "захват",
	}, nil); got != http.StatusNotFound {
		t.Fatalf("partner-offer update onto a foreign bank client: %d, want 404", got)
	}
	owner.must("DELETE", fmt.Sprintf("/api/v1/cashback/partner-offers/%d/attachments/%s", partnerOffer.ID, shotID),
		nil, nil, http.StatusNoContent)
	// Detaching from a partner offer reclaims the attachment the same way
	// detaching from a period does.
	if got := owner.do("GET", "/api/v1/attachments/"+shotID+"/content", nil, nil); got != http.StatusNotFound {
		t.Fatalf("attachment after partner detach: %d, want 404", got)
	}

	// Deleting an offer that STILL has a screenshot has to work: the link row
	// carries a plain foreign key, so removing the offer under it raised 23503
	// and surfaced as a 500.
	var shotOffer struct {
		ID int64 `json:"id"`
	}
	owner.must("POST", "/api/v1/cashback/partner-offers", map[string]any{
		"bank_id": vtbID, "merchant_title": "С неотцепленным скрином",
	}, &shotOffer, http.StatusCreated)
	stuckShot := owner.upload("stuck.png", "image/png", []byte("fake-png-bytes"))
	owner.must("POST", fmt.Sprintf("/api/v1/cashback/partner-offers/%d/attachments", shotOffer.ID),
		map[string]any{"attachment_id": stuckShot}, nil, http.StatusNoContent)
	owner.must("DELETE", fmt.Sprintf("/api/v1/cashback/partner-offers/%d", shotOffer.ID), nil, nil, http.StatusNoContent)
	if got := owner.do("GET", "/api/v1/attachments/"+stuckShot+"/content", nil, nil); got != http.StatusNotFound {
		t.Fatalf("attachment after partner-offer delete: %d, want 404", got)
	}

	// --- Партнёрки v2 (2026-08-06): a canonical hint ranks the offer in
	// that category's lookup as kind=partner; a category scope without a
	// canonical is rejected; «Завершить» is an undoable event. ---
	owner.must("PUT", fmt.Sprintf("/api/v1/cashback/partner-offers/%d", partnerOffer.ID), map[string]any{
		"bank_id": vtbID, "bank_client_id": partnerClient.ID, "merchant_title": "25% в Авито",
		"percent": "25", "min_amount": "3000",
		"canonical_category_id": flowersID, "currency_kind": "rub", "requires_activation": true,
	}, nil, http.StatusOK)
	var pv2 struct {
		ScopeKind    string  `json:"scope_kind"`
		CurrencyKind *string `json:"currency_kind"`
		Status       string  `json:"status"`
	}
	owner.must("GET", fmt.Sprintf("/api/v1/cashback/partner-offers/%d", partnerOffer.ID), nil, &pv2, http.StatusOK)
	if pv2.ScopeKind != "merchant" || pv2.CurrencyKind == nil || *pv2.CurrencyKind != "rub" || pv2.Status != "active" {
		t.Fatalf("partner v2 row = %+v, want merchant/rub/active", pv2)
	}
	if got := owner.do("POST", "/api/v1/cashback/partner-offers", map[string]any{
		"bank_id": vtbID, "merchant_title": "категорийная без канона", "scope_kind": "category",
	}, nil); got != http.StatusUnprocessableEntity {
		t.Fatalf("category scope without canonical: %d, want 422", got)
	}
	// Flowers already has the 5% regular pick; the 25% rub партнёрка ranks
	// above it (same currency group, percent desc) carrying its facts.
	var pLookup struct {
		Ranked []struct {
			Kind            string `json:"kind"`
			PartnerID       int64  `json:"partner_id"`
			PartnerScope    string `json:"partner_scope"`
			NeedsActivation bool   `json:"needs_activation"`
		} `json:"ranked"`
	}
	owner.must("GET", "/api/v1/cashback/lookup?category=flowers&date=2026-07-15", nil, &pLookup, http.StatusOK)
	if len(pLookup.Ranked) != 2 || pLookup.Ranked[0].Kind != "partner" || pLookup.Ranked[0].PartnerID != partnerOffer.ID ||
		pLookup.Ranked[0].PartnerScope != "merchant" || !pLookup.Ranked[0].NeedsActivation || pLookup.Ranked[1].Kind != "regular" {
		t.Fatalf("flowers lookup ranked = %+v, want the merchant партнёрка (needing activation) above the 5%% pick", pLookup.Ranked)
	}
	// The точка продаж match is name-based, both directions normalized.
	var pMatch struct {
		Matches []struct {
			PartnerID int64  `json:"partner_id"`
			MinAmount string `json:"min_amount"`
		} `json:"matches"`
	}
	owner.must("GET", "/api/v1/cashback/partner-offers/match?query="+url.QueryEscape("Авито"), nil, &pMatch, http.StatusOK)
	if len(pMatch.Matches) != 1 || pMatch.Matches[0].PartnerID != partnerOffer.ID || pMatch.Matches[0].MinAmount != "3000" {
		t.Fatalf("partner match = %+v, want the Авито offer from 3000", pMatch.Matches)
	}
	// End: out of every ranking, status ended; reopen restores it.
	owner.must("POST", fmt.Sprintf("/api/v1/cashback/partner-offers/%d/end", partnerOffer.ID), nil, nil, http.StatusNoContent)
	owner.must("GET", "/api/v1/cashback/lookup?category=flowers&date=2026-07-15", nil, &pLookup, http.StatusOK)
	if len(pLookup.Ranked) != 1 || pLookup.Ranked[0].Kind != "regular" {
		t.Fatalf("ended партнёрка still ranks: %+v", pLookup.Ranked)
	}
	owner.must("GET", fmt.Sprintf("/api/v1/cashback/partner-offers/%d", partnerOffer.ID), nil, &pv2, http.StatusOK)
	if pv2.Status != "ended" {
		t.Fatalf("status after end = %q, want ended", pv2.Status)
	}
	owner.must("POST", fmt.Sprintf("/api/v1/cashback/partner-offers/%d/reopen", partnerOffer.ID), nil, nil, http.StatusNoContent)
	owner.must("GET", "/api/v1/cashback/lookup?category=flowers&date=2026-07-15", nil, &pLookup, http.StatusOK)
	if len(pLookup.Ranked) != 2 {
		t.Fatalf("reopened партнёрка does not rank again: %+v", pLookup.Ranked)
	}

	if got := owner.do("DELETE", fmt.Sprintf("/api/v1/bank-clients/%d", partnerClient.ID), nil, nil); got != http.StatusConflict {
		t.Fatalf("delete client with partner offer: %d, want 409", got)
	}
	// Foreign client delete is invisible, like every other scoped op.
	if got := other.do("DELETE", fmt.Sprintf("/api/v1/bank-clients/%d", partnerClient.ID), nil, nil); got != http.StatusNotFound {
		t.Fatalf("foreign client delete: %d, want 404", got)
	}

	// A clean client goes away in one shot, cards and all.
	var scratchClient clientJSON
	owner.must("POST", "/api/v1/bank-clients", map[string]any{
		"bank_id": vtbID, "label": "Скретч",
	}, &scratchClient, http.StatusCreated)
	var scratchClientCard cardJSON
	owner.must("POST", "/api/v1/cards", map[string]any{
		"bank_client_id": scratchClient.ID, "last_4_digits": 7777, "payment_system": "mir",
	}, &scratchClientCard, http.StatusCreated)
	owner.must("DELETE", fmt.Sprintf("/api/v1/bank-clients/%d", scratchClient.ID), nil, nil, http.StatusNoContent)
	var clientsLeft []clientJSON
	owner.must("GET", "/api/v1/bank-clients", nil, &clientsLeft, http.StatusOK)
	for _, c := range clientsLeft {
		if c.ID == scratchClient.ID {
			t.Fatal("deleted bank client still listed")
		}
	}
	owner.must("GET", "/api/v1/cards", nil, &cardsLeft, http.StatusOK)
	for _, c := range cardsLeft {
		if c.ID == scratchClientCard.ID {
			t.Fatal("deleted client's card still listed")
		}
	}

	// --- Per-offer cap + comma decimals (2026-07-24, ВТБ
	// menu): «Театры и кино — кешбэк до 5 000 ₽» while the program cap keeps
	// burning, and the RU-keyboard «1,5» percent. Static display only;
	// lookup surfaces the offer cap over the tier cap. ---
	var capPeriod periodJSON
	owner.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
		"bank_client_id": partnerClient.ID, "period_start": "2026-09-01", "period_end": "2026-09-30",
	}, &capPeriod, http.StatusCreated)
	bankOfPeriod[capPeriod.ID] = vtbID
	cinemaID := suggest(capPeriod.ID, "Театры и кино")
	var capOffer struct {
		ID        int64   `json:"id"`
		Percent   *string `json:"percent"`
		CapValue  *string `json:"cap_value"`
		MinAmount *string `json:"min_amount"`
	}
	zeroMin := map[string]any{
		"offer_period_id": capPeriod.ID, "raw_title": "Театры и кино", "percent": "1,5", "min_amount": "0",
		"bank_category_id": bankCatalogRow(t, owner, vtbID, "Театры и кино"),
	}
	owner.must("POST", "/api/v1/cashback/category-offers", zeroMin, nil, http.StatusUnprocessableEntity)
	owner.must("POST", "/api/v1/cashback/category-offers", map[string]any{
		"offer_period_id": capPeriod.ID, "raw_title": "Театры и кино",
		"canonical_category_id": cinemaID, "percent": "1,5", "cap_value": "5000", "min_amount": "1000",
		"bank_category_id": bankCatalogRow(t, owner, vtbID, "Театры и кино"),
	}, &capOffer, http.StatusCreated)
	if capOffer.Percent == nil || *capOffer.Percent != "1.5" {
		t.Fatalf("comma percent = %v, want 1.5", capOffer.Percent)
	}
	if capOffer.CapValue == nil || *capOffer.CapValue != "5000" {
		t.Fatalf("offer cap = %v, want 5000", capOffer.CapValue)
	}
	if capOffer.MinAmount == nil || *capOffer.MinAmount != "1000" {
		t.Fatalf("offer minimum = %v, want 1000", capOffer.MinAmount)
	}
	if got := sel(capOffer.ID, "2026-09-10T10:00:00Z"); got != http.StatusCreated {
		t.Fatalf("select capped offer: %d", got)
	}
	owner.must("GET", "/api/v1/cashback/lookup?category=cinema&date=2026-09-15", nil, &lookup, http.StatusOK)
	if len(lookup.Ranked) != 1 || lookup.Ranked[0].BankName != "ВТБ" {
		t.Fatalf("cinema ranked = %+v, want ВТБ", lookup.Ranked)
	}
	if got := lookup.Ranked[0]; got.Percent == nil || *got.Percent != "1.5" ||
		got.OfferCapValue == nil || *got.OfferCapValue != "5000" {
		t.Fatalf("cinema entry = %+v, want percent 1.5 + offer cap 5000", got)
	}
	if got := lookup.Ranked[0].MinAmount; got == nil || *got != "1000" {
		t.Fatalf("cinema entry minimum = %v, want 1000", got)
	}
	// An edit replaces the row, so leaving the minimum out clears it.
	var edited struct {
		MinAmount *string `json:"min_amount"`
	}
	owner.must("PUT", fmt.Sprintf("/api/v1/cashback/category-offers/%d", capOffer.ID), map[string]any{
		"raw_title": "Театры и кино", "canonical_category_id": cinemaID, "percent": "1.5", "cap_value": "5000",
		"bank_category_id": bankCatalogRow(t, owner, vtbID, "Театры и кино"),
	}, &edited, http.StatusOK)
	if edited.MinAmount != nil {
		t.Fatalf("minimum after an edit without it = %v, want none", *edited.MinAmount)
	}

	// --- Screenshot recognizer (docs/specs/cashback-recognizer.md):
	// upload → 202 job → poll → prefill draft → the USER picks → commit
	// through the four existing endpoints → the period matches a
	// hand-entered control. The fake sits at the vision.Backend seam, so
	// the real ladder, prompts, extractor and merge all run. ---
	type recogRowJSON struct {
		RawTitle            string   `json:"raw_title"`
		Percent             *string  `json:"percent"`
		CapValue            *string  `json:"cap_value"`
		Kind                string   `json:"kind"`
		BankCategoryID      *int64   `json:"bank_category_id"`
		CanonicalCategoryID *int64   `json:"canonical_category_id"`
		Checked             bool     `json:"checked"`
		NeedsReview         bool     `json:"needs_review"`
		SourceImages        []int    `json:"source_images"`
		ReviewNotes         []string `json:"review_notes"`
	}
	type recogJobJSON struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Done   int    `json:"done"`
		Total  int    `json:"total"`
		Error  string `json:"error"`
		Draft  *struct {
			Rows        []recogRowJSON `json:"rows"`
			SlotCount   *int           `json:"slot_count"`
			PeriodTexts []string       `json:"period_texts"`
			Notes       []string       `json:"notes"`
			Images      []struct {
				AttachmentID string `json:"attachment_id"`
				ScreenType   string `json:"screen_type"`
				Skipped      bool   `json:"skipped"`
			} `json:"images"`
		} `json:"draft"`
	}

	var recogClient clientJSON
	owner.must("POST", "/api/v1/bank-clients", map[string]any{
		"bank_id": alfa.BankID, "label": "Распознавание", "program_tier_id": alfaSmart.ID,
	}, &recogClient, http.StatusCreated)

	var aliasesBefore int
	if err := pool.QueryRow(ctx, "select count(*) from bank_category_alias where bank_id = $1", alfa.BankID).Scan(&aliasesBefore); err != nil {
		t.Fatal(err)
	}

	menuAtt := owner.upload("menu.png", "image/png", pngShot(t, 300, 200))
	wheelAtt := owner.upload("wheel.png", "image/png", pngShot(t, 310, 210))

	var recogJob recogJobJSON
	owner.must("POST", "/api/v1/cashback/recognitions", map[string]any{
		"bank_client_id": recogClient.ID, "attachment_ids": []string{menuAtt, wheelAtt},
	}, &recogJob, http.StatusAccepted)
	if recogJob.Status != "running" || recogJob.Total != 2 {
		t.Fatalf("job = %+v, want running/2", recogJob)
	}

	// A foreign user's poll must read as absent.
	if got := other.do("GET", "/api/v1/cashback/recognitions/"+recogJob.ID, nil, nil); got != http.StatusNotFound {
		t.Fatalf("foreign job poll = %d, want 404", got)
	}
	if got := other.do("POST", "/api/v1/cashback/recognitions/"+recogJob.ID+"/cancel", nil, nil); got != http.StatusNotFound {
		t.Fatalf("foreign job cancel = %d, want 404", got)
	}

	pollDeadline := time.Now().Add(15 * time.Second)
	for recogJob.Status == "running" {
		if time.Now().After(pollDeadline) {
			t.Fatalf("recognition never finished: %+v", recogJob)
		}
		time.Sleep(25 * time.Millisecond)
		owner.must("GET", "/api/v1/cashback/recognitions/"+recogJob.ID, nil, &recogJob, http.StatusOK)
	}
	if recogJob.Status != "done" || recogJob.Draft == nil {
		t.Fatalf("job = %+v (error %q), want done with draft", recogJob, recogJob.Error)
	}
	// Stopping a finished job answers with it, draft included.
	recogID := recogJob.ID
	recogJob = recogJobJSON{}
	owner.must("POST", "/api/v1/cashback/recognitions/"+recogID+"/cancel", nil, &recogJob, http.StatusOK)
	if recogJob.Status != "done" || recogJob.Draft == nil {
		t.Fatalf("cancel after the end = %+v, want the finished job", recogJob)
	}
	draft := recogJob.Draft

	// The draft: menu rows merged with the барабан, values normalized,
	// catalog match resolved, slot grammar «ещё 3» + 1 checked = 4.
	if len(draft.Rows) != 3 {
		t.Fatalf("draft rows = %+v, want 3", draft.Rows)
	}
	recogCafe, recogTest, recogSuper := draft.Rows[0], draft.Rows[1], draft.Rows[2]
	cafeCatalog := findCatalogRow("Кафе и рестораны")
	if recogCafe.RawTitle != "Кафе и рестораны" || recogCafe.Percent == nil || *recogCafe.Percent != "7" ||
		!recogCafe.Checked || recogCafe.BankCategoryID == nil || *recogCafe.BankCategoryID != cafeCatalog.ID {
		t.Fatalf("cafe row = %+v, want checked 7%% mapped to catalog row %d", recogCafe, cafeCatalog.ID)
	}
	if recogCafe.CanonicalCategoryID != nil {
		t.Fatalf("cafe row = %+v — catalog matches carry bank_category_id ALONE (no alias write on commit)", recogCafe)
	}
	if recogTest.RawTitle != "Тестовая категория Икс" || recogTest.Percent == nil || *recogTest.Percent != "1.5" ||
		recogTest.CapValue == nil || *recogTest.CapValue != "2000" || recogTest.BankCategoryID != nil {
		t.Fatalf("test row = %+v, want unmapped 1.5%% / cap 2000", recogTest)
	}
	if recogSuper.Kind != "super" || !recogSuper.Checked || recogSuper.Percent == nil || *recogSuper.Percent != "10" {
		t.Fatalf("super row = %+v, want pre-ticked барабан 10%%", recogSuper)
	}
	if draft.SlotCount == nil || *draft.SlotCount != 4 {
		t.Fatalf("slot count = %v, want «ещё 3» + 1 checked = 4", draft.SlotCount)
	}
	if len(draft.PeriodTexts) != 1 || draft.PeriodTexts[0] != "на октябрь" {
		t.Fatalf("period texts = %v", draft.PeriodTexts)
	}
	if len(draft.Images) != 2 || draft.Images[0].ScreenType != "menu" || draft.Images[1].ScreenType != "wheel_result" {
		t.Fatalf("images = %+v", draft.Images)
	}

	// Invariant 1: nothing reached the database that the user did not
	// pick — recognition alone created no period, no offers, no aliases.
	var recogPeriods int
	if err := pool.QueryRow(ctx, "select count(*) from offer_period where bank_client_id = $1", recogClient.ID).Scan(&recogPeriods); err != nil {
		t.Fatal(err)
	}
	if recogPeriods != 0 {
		t.Fatalf("recognition wrote %d periods before the user committed", recogPeriods)
	}

	// Commit: the user picks the cafe row and the барабан, SKIPS the
	// test row, and replays the four existing endpoints verbatim.
	var recogPeriod periodJSON
	owner.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
		"bank_client_id": recogClient.ID, "period_start": "2026-10-01", "period_end": "2026-10-31",
		"attachment_ids": []string{menuAtt, wheelAtt},
	}, &recogPeriod, http.StatusCreated)
	bankOfPeriod[recogPeriod.ID] = alfa.BankID
	owner.must("PUT", fmt.Sprintf("/api/v1/cashback/offer-periods/%d/max-categories", recogPeriod.ID),
		map[string]any{"value": *draft.SlotCount}, nil, http.StatusOK)
	var committedCafe, committedSuper offerJSON
	owner.must("POST", "/api/v1/cashback/category-offers", map[string]any{
		"offer_period_id": recogPeriod.ID, "raw_title": recogCafe.RawTitle,
		"bank_category_id": *recogCafe.BankCategoryID, "percent": *recogCafe.Percent,
	}, &committedCafe, http.StatusCreated)
	// The барабан row matched no catalog row, and since 00039 a menu row
	// cannot be recorded without one: the review screen's «добавить в
	// каталог» step is what the commit replays here.
	owner.must("POST", "/api/v1/cashback/category-offers", map[string]any{
		"offer_period_id": recogPeriod.ID, "raw_title": recogSuper.RawTitle,
		"percent": *recogSuper.Percent, "kind": "super",
		"bank_category_id": bankCatalogRow(t, owner, alfa.BankID, recogSuper.RawTitle),
	}, &committedSuper, http.StatusCreated)
	if got := sel(committedCafe.ID, "2026-10-05T10:00:00Z"); got != http.StatusCreated {
		t.Fatalf("select cafe offer: %d", got)
	}
	// The барабан is granted, not chosen — its pre-tick becomes a
	// selection only through the same explicit commit (invariant 5a).
	if got := sel(committedSuper.ID, "2026-10-05T10:00:00Z"); got != http.StatusCreated {
		t.Fatalf("select super offer: %d", got)
	}

	// Control: the committed period reads back exactly as hand-entered —
	// two offers (the skipped row is absent), both screenshots attached.
	var control struct {
		Offers      []offerJSON `json:"offers"`
		Attachments []string    `json:"attachment_ids"`
	}
	owner.must("GET", fmt.Sprintf("/api/v1/cashback/offer-periods/%d", recogPeriod.ID), nil, &control, http.StatusOK)
	if len(control.Offers) != 2 {
		t.Fatalf("committed offers = %+v, want exactly the 2 picked", control.Offers)
	}
	if len(control.Attachments) != 2 {
		t.Fatalf("attachments = %v, want both screenshots as evidence", control.Attachments)
	}
	var aliasesAfter int
	if err := pool.QueryRow(ctx, "select count(*) from bank_category_alias where bank_id = $1", alfa.BankID).Scan(&aliasesAfter); err != nil {
		t.Fatal(err)
	}
	if aliasesAfter != aliasesBefore {
		t.Fatalf("aliases %d → %d: committing a recognized draft must never write an alias", aliasesBefore, aliasesAfter)
	}
	// Regression (report 2026-07-30): a row picked from the catalog carries
	// bank_category_id ALONE, so the offer must inherit the catalog row's
	// canonical mapping — otherwise a committed, selected row is invisible
	// to «Какой картой?» and to the overview's «Категории» cut, with no
	// warning anywhere (the catalog pick suppresses the unmapped badge).
	var catalogLookup lookupJSON
	owner.must("GET", "/api/v1/cashback/lookup?category=restaurants&date=2026-10-05", nil, &catalogLookup, http.StatusOK)
	if len(catalogLookup.Ranked) != 1 || catalogLookup.Ranked[0].Percent == nil || *catalogLookup.Ranked[0].Percent != "7" {
		t.Fatalf("lookup restaurants = %+v, want the committed catalog row at 7%%", catalogLookup.Ranked)
	}
	var catalogOverview struct {
		Categories []struct {
			Slug string `json:"slug"`
		} `json:"categories"`
	}
	owner.must("GET", "/api/v1/cashback/overview?date=2026-10-05", nil, &catalogOverview, http.StatusOK)
	if !slices.ContainsFunc(catalogOverview.Categories, func(c struct {
		Slug string `json:"slug"`
	}) bool {
		return c.Slug == "restaurants"
	}) {
		t.Fatalf("overview categories = %+v, want the committed catalog row under restaurants", catalogOverview.Categories)
	}

	// Report 2026-07-31: a барабан pays on top of that same client's own pick
	// of the category, so the two must answer as one card at their sum —
	// ranking the барабан by its own percent had the highest-value screen
	// recommending the worse card. Grant one on the already-committed
	// «Кафе и рестораны» pick (7%) and both screens must read 12%.
	var stackedSuper offerJSON
	owner.must("POST", "/api/v1/cashback/category-offers", map[string]any{
		"offer_period_id": recogPeriod.ID, "raw_title": "Кафе и рестораны",
		"bank_category_id": *recogCafe.BankCategoryID, "percent": "5", "kind": "super",
	}, &stackedSuper, http.StatusCreated)
	if got := sel(stackedSuper.ID, "2026-10-05T10:00:00Z"); got != http.StatusCreated {
		t.Fatalf("select the барабан: %d", got)
	}
	owner.must("GET", "/api/v1/cashback/lookup?category=restaurants&date=2026-10-05", nil, &catalogLookup, http.StatusOK)
	if len(catalogLookup.Ranked) != 1 {
		t.Fatalf("lookup restaurants = %+v, want ONE stacked answer, not the pick and the барабан racing", catalogLookup.Ranked)
	}
	if stacked := catalogLookup.Ranked[0]; stacked.Percent == nil || *stacked.Percent != "12" ||
		stacked.StackedRegular == nil || *stacked.StackedRegular != "7" ||
		stacked.StackedSuper == nil || *stacked.StackedSuper != "5" {
		t.Fatalf("stacked entry = %+v, want 12%% shown as 7 + 5", stacked)
	}
	var stackedOverview struct {
		Categories []struct {
			Slug string `json:"slug"`
			Best struct {
				Percent        *string `json:"percent"`
				StackedRegular *string `json:"stacked_regular"`
				StackedSuper   *string `json:"stacked_super"`
			} `json:"best"`
			OthersCount int `json:"others_count"`
		} `json:"categories"`
	}
	owner.must("GET", "/api/v1/cashback/overview?date=2026-10-05", nil, &stackedOverview, http.StatusOK)
	for _, c := range stackedOverview.Categories {
		if c.Slug != "restaurants" {
			continue
		}
		if c.Best.Percent == nil || *c.Best.Percent != "12" || c.OthersCount != 0 ||
			c.Best.StackedRegular == nil || c.Best.StackedSuper == nil {
			t.Fatalf("overview restaurants = %+v, want one 12%% row carrying its 7 + 5 parts (no «+1»)", c)
		}
	}

	// Degradation: a server with no vision backend answers 503 with a
	// message — and manual entry (everything above) still works.
	srvOff := httptest.NewServer(server.New(server.Config{Pool: pool, AttachmentsDir: t.TempDir(), Mail: inbox, InsecureCookie: true}))
	defer srvOff.Close()
	offline := newClient(t, srvOff.URL)
	offline.register(map[string]any{
		"username": "novision", "display_name": "No Vision", "email": "novision@example.com", "password": "correct horse",
	}, nil)
	var offClient clientJSON
	offline.must("POST", "/api/v1/bank-clients", map[string]any{
		"bank_id": alfa.BankID, "program_tier_id": alfaSmart.ID,
	}, &offClient, http.StatusCreated)
	offAtt := offline.upload("menu.png", "image/png", pngShot(t, 300, 200))
	if got := offline.do("POST", "/api/v1/cashback/recognitions", map[string]any{
		"bank_client_id": offClient.ID, "attachment_ids": []string{offAtt},
	}, nil); got != http.StatusServiceUnavailable {
		t.Fatalf("recognition without a backend = %d, want 503", got)
	}
}
