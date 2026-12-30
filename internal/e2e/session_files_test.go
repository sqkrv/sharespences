// TestSessionAndFilesE2E covers the session cookie and what happens to an
// uploaded file: how it is served, and that deleting it empties the disk.
package e2e_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sqkrv/sharespences/internal/server"
)

func TestSessionAndFilesE2E(t *testing.T) {
	dir := t.TempDir()
	pool, base := startApp(t, func(c *server.Config) { c.InsecureCookie = false })

	// The cookie is Secure and the test server speaks plain http, so a cookie
	// jar would not send it back: these requests carry it by hand.
	send := func(method, path, token, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.AddCookie(&http.Cookie{Name: "session", Value: token})
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	session := func(resp *http.Response, want int) *http.Cookie {
		t.Helper()
		if resp.StatusCode != want {
			t.Fatalf("status %d, want %d", resp.StatusCode, want)
		}
		for _, c := range resp.Cookies() {
			if c.Name == "session" {
				return c
			}
		}
		t.Fatal("no session cookie")
		return nil
	}

	var step stepJSON
	newClient(t, base).must("POST", "/api/v1/auth/register", map[string]any{
		"username": "cookie", "display_name": "cookie", "email": "cookie@example.com", "password": "secret-123",
	}, &step, http.StatusAccepted)
	first := session(send("POST", "/api/v1/auth/register/confirm", "",
		fmt.Sprintf(`{"id":%q,"code":%q}`, step.ID, inbox.code(t, step.Email))), http.StatusCreated)
	if !first.Secure || !first.HttpOnly || first.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie = %s, want Secure, HttpOnly and SameSite=Lax", first.Raw)
	}
	if left := time.Until(first.Expires); left < 29*24*time.Hour || left > 31*24*time.Hour {
		t.Errorf("session ends in %v, want 30 days", left)
	}

	// Signing in replaces the session id, so one known beforehand is worthless.
	second := session(send("POST", "/api/v1/auth/login", first.Value,
		`{"email":"cookie@example.com","password":"secret-123"}`), http.StatusOK)
	if second.Value == first.Value {
		t.Error("signing in kept the session id")
	}
	if got := send("GET", "/api/v1/auth/me", first.Value, "").StatusCode; got != http.StatusUnauthorized {
		t.Errorf("the id from before signing in answers %d, want 401", got)
	}
	if got := send("GET", "/api/v1/auth/me", second.Value, "").StatusCode; got != http.StatusOK {
		t.Errorf("the new id answers %d, want 200", got)
	}

	// The file half goes through the usual client, over its own http cookie.
	plain := httptest.NewServer(server.New(server.Config{Pool: pool, AttachmentsDir: dir, Mail: inbox, InsecureCookie: true}))
	defer plain.Close()
	w := newWallet(t, plain.URL, "files")
	for mediaType, want := range map[string]string{
		"image/png": "inline", "image/jpeg": "inline", "image/webp": "inline", "image/heic": "inline",
		"application/pdf": "attachment",
	} {
		id := w.upload("file", mediaType, pngShot(t, 20, 20))
		resp, err := w.http.Get(plain.URL + "/api/v1/attachments/" + id + "/content")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if got := resp.Header.Get("Content-Disposition"); got != want || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s is served %q (%v), want %s and nosniff", mediaType, got, resp.Header, want)
		}
	}

	period := w.month("Альфа-Банк")
	path := fmt.Sprintf("/api/v1/cashback/offer-periods/%d", period)
	attach := func(size int) string {
		t.Helper()
		id := w.upload("menu.png", "image/png", pngShot(t, size, size))
		w.must("POST", path+"/attachments", map[string]any{"attachment_id": id}, nil, http.StatusNoContent)
		return id
	}
	onDisk := func(id string) bool {
		_, err := os.Stat(filepath.Join(dir, id+".bin"))
		return err == nil
	}
	detached, deleted := attach(30), attach(31)
	if !onDisk(detached) || !onDisk(deleted) {
		t.Fatal("the uploads are not on the disk")
	}
	w.must("DELETE", path+"/attachments/"+detached, nil, nil, http.StatusNoContent)
	if onDisk(detached) || !onDisk(deleted) {
		t.Errorf("after detaching one screenshot: it is on the disk %v (want false), the other %v (want true)", onDisk(detached), onDisk(deleted))
	}
	w.must("DELETE", path, nil, nil, http.StatusNoContent)
	if onDisk(deleted) {
		t.Error("a deleted month's screenshot stayed on the disk")
	}
}
