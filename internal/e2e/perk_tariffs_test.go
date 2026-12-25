package e2e_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/sqkrv/sharespences/internal/db"
	"github.com/sqkrv/sharespences/internal/migrations"
	"github.com/sqkrv/sharespences/internal/perks"
	"github.com/sqkrv/sharespences/internal/server"
)

// TestPerkTariffsE2E covers the import and the endpoint the form reads. The
// banks and limits are invented.
func TestPerkTariffsE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("e2e needs Docker")
	}
	ctx := context.Background()
	pg, err := postgres.Run(ctx, "postgis/postgis:18-3.6",
		postgres.WithDatabase("sharespences"), postgres.WithUsername("sharespences"),
		postgres.WithPassword("sharespences"), postgres.BasicWaitStrategies(),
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
		t.Fatalf("migrations: %v", err)
	}
	ids := map[string]int32{}
	for _, name := range []string{"Ромашка", "Василёк"} {
		var id int32
		if err := pool.QueryRow(ctx, `insert into bank (name) values ($1) returning id`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	srv := httptest.NewServer(server.New(server.Config{Pool: pool, AttachmentsDir: t.TempDir(), InsecureCookie: true}))
	defer srv.Close()

	guest, anna := newClient(t, srv.URL), newClient(t, srv.URL)
	guest.must("GET", fmt.Sprintf("/api/v1/perks/tariffs?bank_id=%d", ids["Ромашка"]), nil, nil, http.StatusUnauthorized)
	anna.must("POST", "/api/v1/auth/register", map[string]any{
		"username": "anna", "display_name": "anna", "email": "anna@example.com", "password": "correct horse",
	}, nil, http.StatusCreated)

	// «level/condition/name month/year» per row, in order.
	list := func(bank string) string {
		t.Helper()
		var rows []struct {
			Level     string `json:"level"`
			Condition string `json:"condition"`
			Name      string `json:"name"`
			Schedule  struct {
				Month int `json:"month_limit"`
				Year  int `json:"year_limit"`
			} `json:"schedule"`
		}
		anna.must("GET", fmt.Sprintf("/api/v1/perks/tariffs?bank_id=%d", ids[bank]), nil, &rows, http.StatusOK)
		out := ""
		for _, r := range rows {
			out += fmt.Sprintf("%s/%s/%s %d/%d;", r.Level, r.Condition, r.Name, r.Schedule.Month, r.Schedule.Year)
		}
		return out
	}
	load := func(data string, dryRun bool) error {
		return perks.ImportTariffs(ctx, pool, []byte(data), dryRun, t.Logf)
	}
	expect := func(step, bank, want string) {
		t.Helper()
		if got := list(bank); got != want {
			t.Errorf("%s: %s has %q, want %q", step, bank, got, want)
		}
	}

	first := `{"banks": [
		{"bank": "Ромашка", "as_of": "2026-01-01", "source": "x", "tariffs": [
			{"level": "Второй", "condition": "Остатки от 2 ₽", "name": "Такси", "month_limit": 7, "year_limit": 70},
			{"level": "Первый", "name": "Такси", "year_limit": 9}]},
		{"bank": "Василёк", "as_of": "2026-01-01", "source": "x", "tariffs": [{"level": "Один", "name": "Залы", "month_limit": 1}]}]}`
	expect("fresh install", "Ромашка", "")
	if err := load(first, true); err != nil {
		t.Fatal(err)
	}
	expect("dry run", "Ромашка", "")
	if err := load(first, false); err != nil {
		t.Fatal(err)
	}
	full := "Второй/Остатки от 2 ₽/Такси 7/70;Первый//Такси 0/9;"
	expect("import", "Ромашка", full)

	// An unknown bank rejects the file, including the good bank before it.
	if err := load(`{"banks": [{"bank": "Ромашка", "as_of": "2026-01-01", "source": "x", "tariffs": []},
		{"bank": "Нет такого", "as_of": "2026-01-01", "source": "x", "tariffs": []}]}`, false); err == nil {
		t.Error("unknown bank accepted")
	}
	expect("rejected file", "Ромашка", full)

	// A bank in the file is replaced, one missing from it is left alone.
	if err := load(`{"banks": [{"bank": "Ромашка", "as_of": "2026-02-01", "source": "x", "tariffs": [
		{"level": "Первый", "name": "Такси", "year_limit": 8}]}]}`, false); err != nil {
		t.Fatal(err)
	}
	expect("second import", "Ромашка", "Первый//Такси 0/8;")
	expect("second import", "Василёк", "Один//Залы 1/0;")

	// --- One monthly count for every perk of a client ---
	if err := load(`{"banks": [{"bank": "Ромашка", "as_of": "2026-02-01", "source": "x", "month_shared": true, "tariffs": [
		{"level": "Первый", "name": "Такси", "month_limit": 5, "year_limit": 50}]}]}`, false); err != nil {
		t.Fatal(err)
	}
	holder := func(bank, label string) int64 {
		t.Helper()
		var c clientJSON
		anna.must("POST", "/api/v1/bank-clients", map[string]any{"bank_id": ids[bank], "label": label}, &c, http.StatusCreated)
		return c.ID
	}
	create := func(client int64, name string, monthLimit, yearLimit int) int64 {
		t.Helper()
		var p perkJSON
		anna.must("POST", "/api/v1/perks", map[string]any{
			"bank_client_id": client, "name": name, "year_left": yearLimit,
			"schedule": map[string]any{"month_limit": monthLimit, "year_limit": yearLimit},
		}, &p, http.StatusCreated)
		return p.ID
	}
	type window struct {
		ID        int64    `json:"id"`
		Level     string   `json:"level"`
		Limit     int      `json:"limit"`
		Remaining int      `json:"remaining"`
		With      []string `json:"shared_with"`
		Active    bool     `json:"active"`
		Children  []window `json:"children"`
	}
	windows := func(perk int64) (month, year window) {
		t.Helper()
		var h struct {
			Quotas []window `json:"quotas"`
		}
		anna.must("GET", fmt.Sprintf("/api/v1/perks/%d/quotas", perk), nil, &h, http.StatusOK)
		for _, q := range h.Quotas {
			switch {
			case q.Active && q.Level == "month":
				month = q
			case q.Active:
				year = q
			}
		}
		return month, year
	}
	left := func(step string, perk int64, wantMonth, wantYear int) {
		t.Helper()
		if m, y := windows(perk); m.Remaining != wantMonth || y.Remaining != wantYear {
			t.Errorf("%s: %d in the month and %d in the year, want %d and %d", step, m.Remaining, y.Remaining, wantMonth, wantYear)
		}
	}
	set := func(perk int64, n int) {
		t.Helper()
		m, _ := windows(perk)
		anna.must("PUT", fmt.Sprintf("/api/v1/perks/quotas/%d/remaining", m.ID), map[string]any{"remaining": n}, nil, http.StatusNoContent)
	}

	mum, dad, apart := holder("Ромашка", "Мама"), holder("Ромашка", "Папа"), holder("Василёк", "Мама")
	taxi, halls := create(mum, "Такси", 5, 50), create(mum, "Залы", 5, 70)
	other, elsewhere := create(dad, "Такси", 5, 50), create(apart, "Залы", 5, 50)
	alone := create(apart, "Такси", 5, 50)

	set(taxi, 3)
	left("two rides, taxi", taxi, 3, 48)
	left("two rides, halls", halls, 3, 70)
	set(halls, 2)
	left("a visit, taxi", taxi, 2, 48)
	left("a visit, halls", halls, 2, 69)
	set(elsewhere, 1)
	left("another client", other, 5, 50)
	left("another bank", alone, 5, 50)
	if m, y := windows(taxi); len(m.With) != 1 || m.With[0] != "Залы" || len(y.With) != 0 {
		t.Errorf("month shared with %v, year with %v", m.With, y.With)
	}
	if m, _ := windows(alone); len(m.With) != 0 {
		t.Errorf("another bank shares with %v", m.With)
	}

	// The list shows the same numbers.
	var overview []struct {
		Client int64 `json:"bank_client_id"`
		Perks  []struct {
			Name   string   `json:"name"`
			Quotas []window `json:"quotas"`
		} `json:"perks"`
	}
	anna.must("GET", "/api/v1/perks/overview", nil, &overview, http.StatusOK)
	seen := 0
	for _, c := range overview {
		if c.Client != mum {
			continue
		}
		for _, p := range c.Perks {
			seen++
			if got := p.Quotas[0].Children[0].Remaining; got != 2 {
				t.Errorf("overview, %s: %d, want 2", p.Name, got)
			}
		}
	}
	if seen != 2 {
		t.Errorf("overview has %d perks, want 2", seen)
	}

	// Taking back more than this perk's own use reaches the other's, year included.
	set(halls, 4)
	left("taken back, halls", halls, 4, 70)
	left("taken back, taxi", taxi, 4, 49)

	// A new monthly limit on one is the new limit of the count. The years stay apart.
	anna.must("PATCH", fmt.Sprintf("/api/v1/perks/%d", taxi), map[string]any{
		"schedule": map[string]any{"month_limit": 9, "year_limit": 60},
	}, nil, http.StatusOK)
	left("new limit, taxi", taxi, 8, 59)
	left("new limit, halls", halls, 8, 70)

	// Another limit is another count.
	concierge := create(mum, "Консьерж", 1, 10)
	left("its own count", concierge, 1, 10)
	left("the shared one", taxi, 8, 59)
}
