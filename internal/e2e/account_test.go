// TestAccountE2E covers what an account holder may change about themselves
// without a code by email: the display name, and the password behind its
// current one. The username stays put on purpose — friend search
// matches it exactly and the sidecar addresses roles by it.
package e2e_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/sqkrv/sharespences/internal/db"
	"github.com/sqkrv/sharespences/internal/migrations"
	"github.com/sqkrv/sharespences/internal/server"
)

func TestAccountE2E(t *testing.T) {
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
	if err := migrations.Up(ctx, pool); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(server.Config{Pool: pool, AttachmentsDir: t.TempDir(), Mail: inbox, InsecureCookie: true}))
	defer srv.Close()

	t.Run("a failed lookup of the signed-in user is not a sign-out", func(t *testing.T) {
		c := newClient(t, srv.URL)
		c.register(map[string]any{
			"username": "lookup", "display_name": "L", "email": "lookup@example.com", "password": "correct horse",
		}, nil)
		if _, err := pool.Exec(ctx, `alter table "user" rename to user_away`); err != nil {
			t.Fatal(err)
		}
		got := c.do("GET", "/api/v1/auth/me", nil, nil)
		if _, err := pool.Exec(ctx, `alter table user_away rename to "user"`); err != nil {
			t.Fatal(err)
		}
		if got != http.StatusInternalServerError {
			t.Fatalf("me without the user table: %d, want 500", got)
		}
	})

	type userJSON struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
	}
	me := newClient(t, srv.URL)
	other := newClient(t, srv.URL)
	var registered userJSON
	me.register(map[string]any{
		"username": "hozyain", "display_name": "Хозяин", "email": "hozyain@example.com", "password": "secret-123",
	}, &registered)
	other.register(map[string]any{
		"username": "sosed2", "display_name": "Сосед", "email": "sosed2@example.com", "password": "secret-123",
	}, nil)

	// --- name ---
	var edited userJSON
	me.must("PATCH", "/api/v1/auth/me", map[string]any{"display_name": "  Станислав  "}, &edited, http.StatusOK)
	// It normalizes before it is stored, the way registration does.
	if edited.DisplayName != "Станислав" {
		t.Fatalf("edited = %+v, want the trimmed name", edited)
	}
	if edited.Username != registered.Username {
		t.Fatalf("username changed to %q — it is not editable", edited.Username)
	}
	var after userJSON
	me.must("GET", "/api/v1/auth/me", nil, &after, http.StatusOK)
	if after.DisplayName != "Станислав" || after.Email != "hozyain@example.com" {
		t.Fatalf("me after the edit = %+v", after)
	}
	if got := me.do("PATCH", "/api/v1/auth/me", map[string]any{"display_name": strings.Repeat("я", 65)}, nil); got != http.StatusUnprocessableEntity {
		t.Fatalf("display name over 64: %d, want 422", got)
	}
	// The address changes only through a code (TestEmailCodesE2E).
	if got := me.do("PATCH", "/api/v1/auth/me", map[string]any{"display_name": "Станислав", "email": "stas@example.com"}, nil); got != http.StatusUnprocessableEntity {
		t.Fatalf("an address sent with the name: %d, want 422", got)
	}

	// --- password ---
	if got := me.do("POST", "/api/v1/auth/me/password", map[string]any{
		"current_password": "wrong-one", "new_password": "brand-new-456",
	}, nil); got != http.StatusUnprocessableEntity {
		t.Fatalf("change with a wrong current password: %d, want 422", got)
	}
	if got := me.do("POST", "/api/v1/auth/me/password", map[string]any{
		"current_password": "secret-123", "new_password": "short",
	}, nil); got != http.StatusUnprocessableEntity {
		t.Fatalf("new password under 8: %d, want 422", got)
	}
	me.must("POST", "/api/v1/auth/me/password", map[string]any{
		"current_password": "secret-123", "new_password": "brand-new-456",
	}, nil, http.StatusNoContent)
	// The session carries a user id, not a credential, so the device that
	// changed the password — and every other one — stays signed in.
	me.must("GET", "/api/v1/auth/me", nil, &after, http.StatusOK)
	other.must("GET", "/api/v1/auth/me", nil, nil, http.StatusOK)
	next := newClient(t, srv.URL)
	if got := next.do("POST", "/api/v1/auth/login", map[string]any{
		"email": "hozyain@example.com", "password": "secret-123",
	}, nil); got != http.StatusUnauthorized {
		t.Fatalf("login with the old password: %d, want 401", got)
	}
	next.must("POST", "/api/v1/auth/login", map[string]any{
		"email": "hozyain@example.com", "password": "brand-new-456",
	}, nil, http.StatusOK)
}
