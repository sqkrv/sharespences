package e2e_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sqkrv/sharespences/internal/db"
	"github.com/sqkrv/sharespences/internal/mail"
	"github.com/sqkrv/sharespences/internal/server"
)

// mailbox keeps the letters instead of sending them.
type mailbox struct {
	mu   sync.Mutex
	sent []mail.Message
	down bool
}

// inbox receives the letters of every test server in this package.
var inbox = &mailbox{}

func (b *mailbox) Send(_ context.Context, m mail.Message) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.down {
		return errors.New("the mail server is down")
	}
	b.sent = append(b.sent, m)
	return nil
}

func (b *mailbox) setDown(down bool) { b.mu.Lock(); b.down = down; b.mu.Unlock() }

func (b *mailbox) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.sent)
}

var codeRe = regexp.MustCompile(`^\d{6}`)

// code is the one in the newest letter to an address.
func (b *mailbox) code(t *testing.T, to string) string {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.sent) - 1; i >= 0; i-- {
		if b.sent[i].To == to {
			return codeRe.FindString(b.sent[i].Text)
		}
	}
	t.Fatalf("no letter to %s", to)
	return ""
}

type stepJSON struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

func (s stepJSON) with(t *testing.T) map[string]any {
	t.Helper()
	return map[string]any{"id": s.ID, "code": inbox.code(t, s.Email)}
}

// register goes through the whole registration and stays signed in.
func (c *client) register(body map[string]any, out any) {
	c.t.Helper()
	var step stepJSON
	c.must("POST", "/api/v1/auth/register", body, &step, http.StatusAccepted)
	c.must("POST", "/api/v1/auth/register/confirm", step.with(c.t), out, http.StatusCreated)
}

func wrongCode(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func TestEmailCodesE2E(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	// Noon in Moscow, so that a few hours forward stay within the day.
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	pass := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	var cfg server.Config
	pool, base := startApp(t, func(c *server.Config) { c.Now = clock; cfg = *c })

	accounts := func(email string) (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `select count(*) from "user" where email = $1`, email).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	form := func(username, email string) map[string]any {
		return map[string]any{"username": username, "display_name": username, "email": email, "password": "secret-123"}
	}
	refused := func(t *testing.T, c *client, path string, body map[string]any, wantStatus int, wantText string) {
		t.Helper()
		if status, text := c.refusal("POST", path, body); status != wantStatus || text != wantText {
			t.Fatalf("%s: %d %q, want %d %q", path, status, text, wantStatus, wantText)
		}
	}
	signsIn := func(email, password string) bool {
		return newClient(t, base).do("POST", "/api/v1/auth/login", map[string]any{"email": email, "password": password}, nil) == http.StatusOK
	}

	const (
		wrong    = "Код не подошёл, проверь цифры"
		attempts = "Слишком много попыток. Запроси новый код."
		expired  = "Код устарел. Запроси новый."
		closed   = "Этот код уже не действует. Начни заново."
	)

	t.Run("an account appears only with the right code", func(t *testing.T) {
		c := newClient(t, base)
		var step stepJSON
		c.must("POST", "/api/v1/auth/register", form("vera", "Vera@Example.com"), &step, http.StatusAccepted)
		if step.Email != "vera@example.com" {
			t.Fatalf("the letter went to %q", step.Email)
		}
		if n := accounts("vera@example.com"); n != 0 {
			t.Fatalf("%d accounts before the code", n)
		}
		c.must("GET", "/api/v1/auth/me", nil, nil, http.StatusUnauthorized)
		right := step.with(t)
		refused(t, c, "/api/v1/auth/register/confirm", map[string]any{"id": step.ID, "code": wrongCode(right["code"].(string))}, 422, wrong)
		// The id of one kind of step is worth nothing in another.
		refused(t, c, "/api/v1/auth/password/reset", map[string]any{"id": step.ID, "code": right["code"], "new_password": "stolen-123"}, 404, closed)
		var stored string
		if err := pool.QueryRow(ctx, `select row_to_json(e)::text from email_code e where id = $1`, step.ID).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(stored, right["code"].(string)) || strings.Contains(stored, "secret-123") {
			t.Fatalf("a secret is stored as it is: %s", stored)
		}
		var me struct {
			Username string `json:"username"`
		}
		c.must("POST", "/api/v1/auth/register/confirm", right, &me, http.StatusCreated)
		c.must("GET", "/api/v1/auth/me", nil, &me, http.StatusOK)
		if me.Username != "vera" || !signsIn("vera@example.com", "secret-123") {
			t.Fatalf("signed in as %q", me.Username)
		}
		refused(t, c, "/api/v1/auth/register/confirm", right, 404, closed)
		refused(t, c, "/api/v1/auth/code/resend", map[string]any{"id": step.ID}, 404, closed)
		var kept bool
		if err := pool.QueryRow(ctx, `select num_nonnulls(username, display_name, password_hash) > 0 from email_code where id = $1`, step.ID).Scan(&kept); err != nil || kept {
			t.Fatalf("registration fields left behind: %v, %v", kept, err)
		}
	})

	t.Run("taken and unknown addresses are said at once, without a letter", func(t *testing.T) {
		before := inbox.count()
		c := newClient(t, base)
		refused(t, c, "/api/v1/auth/register", form("vera", "other@example.com"), 409, "Этот логин уже занят")
		refused(t, c, "/api/v1/auth/register", form("vera2", "vera@example.com"), 409, "Аккаунт с такой почтой уже есть")
		refused(t, c, "/api/v1/auth/password/forgot", map[string]any{"email": "nobody@example.com"}, 404, "Аккаунта с такой почтой нет")
		refused(t, c, "/api/v1/auth/register", form("named", "Вера <named@example.com>"), 422, "Проверь адрес почты")
		if n := inbox.count() - before; n != 0 {
			t.Fatalf("%d letters sent", n)
		}
	})

	t.Run("a login taken while the code was on its way", func(t *testing.T) {
		first, second := newClient(t, base), newClient(t, base)
		var a, b stepJSON
		first.must("POST", "/api/v1/auth/register", form("race", "race1@example.com"), &a, http.StatusAccepted)
		second.must("POST", "/api/v1/auth/register", form("race", "race2@example.com"), &b, http.StatusAccepted)
		first.must("POST", "/api/v1/auth/register/confirm", a.with(t), nil, http.StatusCreated)
		refused(t, second, "/api/v1/auth/register/confirm", b.with(t), 409, "Этот логин уже занят")
	})

	t.Run("attempts, expiry and a new code", func(t *testing.T) {
		c := newClient(t, base)
		var step stepJSON
		c.must("POST", "/api/v1/auth/register", form("fedor", "fedor@example.com"), &step, http.StatusAccepted)
		old := step.with(t)
		bad := map[string]any{"id": step.ID, "code": wrongCode(old["code"].(string))}
		for range 4 {
			refused(t, c, "/api/v1/auth/register/confirm", bad, 422, wrong)
		}
		refused(t, c, "/api/v1/auth/register/confirm", bad, 422, attempts)
		refused(t, c, "/api/v1/auth/register/confirm", old, 422, attempts)

		refused(t, c, "/api/v1/auth/code/resend", map[string]any{"id": step.ID}, 429, "Новый код можно запросить через 1 минуту.")
		pass(time.Minute)
		c.must("POST", "/api/v1/auth/code/resend", map[string]any{"id": step.ID}, &step, http.StatusAccepted)
		if fresh := step.with(t); fresh["code"] != old["code"] {
			refused(t, c, "/api/v1/auth/register/confirm", old, 422, wrong)
		}
		pass(15 * time.Minute)
		refused(t, c, "/api/v1/auth/register/confirm", step.with(t), 422, expired)

		inbox.setDown(true)
		refused(t, c, "/api/v1/auth/code/resend", map[string]any{"id": step.ID}, 503, "Не получилось отправить письмо. Попробуй ещё раз.")
		inbox.setDown(false)
		// The failed letter doesn't count, so there is no minute to wait.
		c.must("POST", "/api/v1/auth/code/resend", map[string]any{"id": step.ID}, nil, http.StatusAccepted)
		c.must("POST", "/api/v1/auth/register/confirm", step.with(t), nil, http.StatusCreated)
	})

	t.Run("parallel guesses share the five attempts", func(t *testing.T) {
		var step stepJSON
		newClient(t, base).must("POST", "/api/v1/auth/register", form("guess", "guess@example.com"), &step, http.StatusAccepted)
		bad := map[string]any{"id": step.ID, "code": wrongCode(inbox.code(t, step.Email))}
		var wg sync.WaitGroup
		for range 12 {
			wg.Go(func() { newClient(t, base).do("POST", "/api/v1/auth/register/confirm", bad, nil) })
		}
		wg.Wait()
		refused(t, newClient(t, base), "/api/v1/auth/register/confirm", step.with(t), 422, attempts)
	})

	t.Run("a reset ends the account's other sign-ins and nobody else's", func(t *testing.T) {
		phone, laptop, stranger := newClient(t, base), newClient(t, base), newClient(t, base)
		phone.register(form("gleb", "gleb@example.com"), nil)
		stranger.register(form("zoya", "zoya@example.com"), nil)
		pass(time.Minute)
		var step stepJSON
		laptop.must("POST", "/api/v1/auth/password/forgot", map[string]any{"email": " Gleb@example.com "}, &step, http.StatusAccepted)
		body := step.with(t)
		body["new_password"] = "short"
		if got := laptop.do("POST", "/api/v1/auth/password/reset", body, nil); got != 422 {
			t.Fatalf("a short password: %d, want 422", got)
		}
		body["new_password"] = "brand-new-456"
		laptop.must("POST", "/api/v1/auth/password/reset", body, nil, http.StatusOK)
		laptop.must("GET", "/api/v1/auth/me", nil, nil, http.StatusOK)
		phone.must("GET", "/api/v1/auth/me", nil, nil, http.StatusUnauthorized)
		stranger.must("GET", "/api/v1/auth/me", nil, nil, http.StatusOK)
		if signsIn("gleb@example.com", "secret-123") || !signsIn("gleb@example.com", "brand-new-456") {
			t.Fatal("the old password works, or the new one doesn't")
		}
	})

	t.Run("a new address needs the password and the code", func(t *testing.T) {
		c, stranger := newClient(t, base), newClient(t, base)
		c.register(form("ira", "ira@example.com"), nil)
		stranger.register(form("oleg", "oleg@example.com"), nil)
		pass(time.Minute)
		const path = "/api/v1/auth/me/email"
		refused(t, c, path, map[string]any{"email": "new@example.com", "current_password": "wrong-one"}, 422, "Пароль не подошёл")
		refused(t, c, path, map[string]any{"email": "oleg@example.com", "current_password": "secret-123"}, 409, "Аккаунт с такой почтой уже есть")
		refused(t, c, path, map[string]any{"email": "Ira@example.com", "current_password": "secret-123"}, 422, "Это и есть твоя почта")

		var reset, step stepJSON
		newClient(t, base).must("POST", "/api/v1/auth/password/forgot", map[string]any{"email": "ira@example.com"}, &reset, http.StatusAccepted)
		resetBody := reset.with(t)
		resetBody["new_password"] = "from-old-mailbox"

		c.must("POST", path, map[string]any{"email": "New@Example.com", "current_password": "secret-123"}, &step, http.StatusAccepted)
		if accounts("ira@example.com") != 1 || accounts("new@example.com") != 0 {
			t.Fatal("the address changed before the code")
		}
		refused(t, stranger, path+"/confirm", step.with(t), 404, closed)
		var me struct {
			Email string `json:"email"`
		}
		c.must("POST", path+"/confirm", step.with(t), &me, http.StatusOK)
		if me.Email != "new@example.com" || !signsIn("new@example.com", "secret-123") || signsIn("ira@example.com", "secret-123") {
			t.Fatalf("after the change: %+v", me)
		}
		refused(t, newClient(t, base), "/api/v1/auth/password/reset", resetBody, 404, closed)
	})

	t.Run("five letters an hour, ten a day", func(t *testing.T) {
		c := newClient(t, base)
		var step stepJSON
		c.must("POST", "/api/v1/auth/register", form("limit", "limit@example.com"), &step, http.StatusAccepted)
		again := map[string]any{"id": step.ID}
		for range 4 {
			pass(5 * time.Minute)
			c.must("POST", "/api/v1/auth/code/resend", again, nil, http.StatusAccepted)
		}
		pass(5 * time.Minute)
		refused(t, c, "/api/v1/auth/code/resend", again, 429, "Новый код можно запросить через 35 минут.")
		pass(35 * time.Minute)
		for range 5 {
			c.must("POST", "/api/v1/auth/code/resend", again, nil, http.StatusAccepted)
			pass(time.Hour)
		}
		refused(t, c, "/api/v1/auth/code/resend", again, 429, "Слишком много кодов за день. Попробуй завтра.")
		// The next calendar day in Moscow, though not 24 hours later.
		pass(6 * time.Hour)
		c.must("POST", "/api/v1/auth/code/resend", again, nil, http.StatusAccepted)
		pass(24 * time.Hour)
	})

	t.Run("limits for one client and for the whole service", func(t *testing.T) {
		limited := cfg
		limited.ClientIPHeader, limited.DailyLetters = "X-Forwarded-For", 2
		srv := httptest.NewServer(server.New(limited))
		defer srv.Close()
		from := func(ip string) *client {
			c := newClient(t, srv.URL)
			c.http.Transport = forwarded(ip)
			return c
		}
		// The first value is the client's own claim and must not matter.
		for i := range 10 {
			from("198.51.100."+itoa(int64(i))+", 203.0.113.7").must("POST", "/api/v1/auth/password/forgot",
				map[string]any{"email": "nobody@example.com"}, nil, http.StatusNotFound)
		}
		refused(t, from("203.0.113.7"), "/api/v1/auth/password/forgot", map[string]any{"email": "nobody@example.com"},
			429, "Слишком много запросов. Попробуй позже.")

		other := from("203.0.113.8")
		other.must("POST", "/api/v1/auth/register", form("svc1", "svc1@example.com"), nil, http.StatusAccepted)
		other.must("POST", "/api/v1/auth/register", form("svc2", "svc2@example.com"), nil, http.StatusAccepted)
		refused(t, other, "/api/v1/auth/register", form("svc3", "svc3@example.com"),
			429, "Сейчас не можем отправить письмо. Попробуй завтра.")
	})

	t.Run("old steps are deleted", func(t *testing.T) {
		q := db.New(pool)
		if err := q.DeleteOldEmailCodes(ctx, clock().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := pool.QueryRow(ctx, `select count(*) from email_code`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%d steps left, %v", n, err)
		}
	})
}

// forwarded adds the header a reverse proxy would.
type forwarded string

func (f forwarded) RoundTrip(req *http.Request) (*http.Response, error) {
	req.Header.Set("X-Forwarded-For", string(f))
	return http.DefaultTransport.RoundTrip(req)
}
