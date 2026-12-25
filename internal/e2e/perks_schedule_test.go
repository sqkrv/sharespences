package e2e_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/sqkrv/sharespences/internal/db"
	"github.com/sqkrv/sharespences/internal/migrations"
	"github.com/sqkrv/sharespences/internal/seed"
	"github.com/sqkrv/sharespences/internal/server"
)

// TestPerksScheduleE2E covers a perk with limits: its months and years open by
// themselves, the year follows the month, and a past month stays correctable.
func TestPerksScheduleE2E(t *testing.T) {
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
	if err := seed.Run(ctx, pool); err != nil {
		t.Fatalf("seed: %v", err)
	}

	var mu sync.Mutex
	today := "2026-12-24"
	srv := httptest.NewServer(server.New(server.Config{
		Pool: pool, AttachmentsDir: t.TempDir(), InsecureCookie: true,
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			d, _ := time.Parse("2006-01-02", today)
			return d
		},
	}))
	defer srv.Close()
	setToday := func(d string) { mu.Lock(); today = d; mu.Unlock() }

	anna, boris := newClient(t, srv.URL), newClient(t, srv.URL)
	for name, c := range map[string]*client{"anna": anna, "boris": boris} {
		c.must("POST", "/api/v1/auth/register", map[string]any{
			"username": name, "display_name": name, "email": name + "@example.com", "password": "correct horse",
		}, nil, http.StatusCreated)
	}
	var banks []struct {
		ID   int32  `json:"id"`
		Name string `json:"name"`
	}
	anna.must("GET", "/api/v1/banks", nil, &banks, http.StatusOK)
	var holder clientJSON
	for _, b := range banks {
		if b.Name == "Альфа-Банк" {
			anna.must("POST", "/api/v1/bank-clients", map[string]any{"bank_id": b.ID, "label": "Мама"}, &holder, http.StatusCreated)
		}
	}

	type quota struct {
		ID        int64  `json:"id"`
		Parent    *int64 `json:"parent_quota_id"`
		Level     string `json:"level"`
		Start     string `json:"window_start"`
		Limit     int    `json:"limit"`
		Remaining int    `json:"remaining"`
	}
	type history struct {
		Quotas []quota `json:"quotas"`
		Events []struct {
			Kind string `json:"kind"`
			Qty  int    `json:"qty"`
			Date string `json:"event_date"`
		} `json:"events"`
	}
	read := func(id int64) history {
		t.Helper()
		var h history
		anna.must("GET", fmt.Sprintf("/api/v1/perks/%d/quotas?on=%s", id, today), nil, &h, http.StatusOK)
		return h
	}
	find := func(h history, level, start string) quota {
		t.Helper()
		for _, q := range h.Quotas {
			if q.Level == level && q.Start == start {
				return q
			}
		}
		t.Fatalf("no %s from %s in %+v", level, start, h.Quotas)
		return quota{}
	}
	expect := func(what string, q quota, remaining, limit int) {
		t.Helper()
		if q.Remaining != remaining || q.Limit != limit {
			t.Fatalf("%s = %d из %d, want %d из %d", what, q.Remaining, q.Limit, remaining, limit)
		}
	}
	set := func(id int64, left int) {
		t.Helper()
		anna.must("PUT", fmt.Sprintf("/api/v1/perks/quotas/%d/remaining", id), map[string]any{"remaining": left, "on": today}, nil, http.StatusNoContent)
	}
	create := func(body map[string]any) int64 {
		t.Helper()
		body["bank_client_id"], body["on"] = holder.ID, today
		var p perkJSON
		anna.must("POST", "/api/v1/perks", body, &p, http.StatusCreated)
		return p.ID
	}

	// --- Both numbers known ---
	taxi := create(map[string]any{
		"name": "Такси", "schedule": map[string]any{"month_limit": 3, "year_limit": 15}, "month_left": 2, "year_left": 7,
	})
	h := read(taxi)
	month, year := find(h, "month", "2026-12-01"), find(h, "year", "2026-01-01")
	expect("month", month, 2, 3)
	expect("year", year, 7, 15)
	if month.Parent == nil || *month.Parent != year.ID {
		t.Fatal("the month is not inside its year")
	}

	// The year moves by the same difference, both ways.
	set(month.ID, 1)
	h = read(taxi)
	expect("month after −", find(h, "month", "2026-12-01"), 1, 3)
	expect("year after −", find(h, "year", "2026-01-01"), 6, 15)
	set(month.ID, 3)
	h = read(taxi)
	expect("month after ++", find(h, "month", "2026-12-01"), 3, 3)
	expect("year after ++", find(h, "year", "2026-01-01"), 8, 15)
	// …and past the last use, where there is nothing left to take back.
	set(month.ID, 4)
	h = read(taxi)
	expect("month over the limit", find(h, "month", "2026-12-01"), 4, 3)
	expect("year over the limit", find(h, "year", "2026-01-01"), 9, 15)
	set(month.ID, 1)
	// The year alone: the month does not move.
	set(year.ID, 5)
	h = read(taxi)
	expect("month", find(h, "month", "2026-12-01"), 1, 3)
	expect("year corrected", find(h, "year", "2026-01-01"), 5, 15)

	// --- Only the month known ---
	prefs := create(map[string]any{
		"name": "Преференции", "schedule": map[string]any{"month_limit": 2, "year_limit": 20}, "month_left": 1,
	})
	h = read(prefs)
	if len(h.Quotas) != 1 {
		t.Fatalf("an unknown year must open nothing: %+v", h.Quotas)
	}
	expect("month alone", find(h, "month", "2026-12-01"), 1, 2)

	// --- The new year opens by itself ---
	setToday("2027-01-01")
	var wg sync.WaitGroup
	for range 6 { // two screens opening at once must not open it twice
		wg.Add(1)
		go func() {
			defer wg.Done()
			anna.do("GET", "/api/v1/perks/overview?on=2027-01-01", nil, nil)
		}()
	}
	wg.Wait()
	h = read(taxi)
	if len(h.Quotas) != 4 {
		t.Fatalf("windows after New Year = %+v, want 2 months and 2 years", h.Quotas)
	}
	jan := find(h, "month", "2027-01-01")
	expect("January", jan, 3, 3)
	expect("2027", find(h, "year", "2027-01-01"), 15, 15)
	expect("December stays", find(h, "month", "2026-12-01"), 1, 3)
	expect("2026 stays", find(h, "year", "2026-01-01"), 5, 15)
	if jan.Parent == nil || *jan.Parent != find(h, "year", "2027-01-01").ID {
		t.Fatal("January is not inside 2027")
	}
	h = read(prefs)
	expect("the unknown year starts counting", find(h, "year", "2027-01-01"), 20, 20)

	// A ride forgotten in December goes to December and to 2026.
	set(month.ID, 0)
	h = read(taxi)
	expect("December corrected", find(h, "month", "2026-12-01"), 0, 3)
	expect("2026 follows", find(h, "year", "2026-01-01"), 4, 15)
	expect("January untouched", find(h, "month", "2027-01-01"), 3, 3)
	expect("2027 untouched", find(h, "year", "2027-01-01"), 15, 15)
	if last := h.Events[len(h.Events)-1]; last.Kind != "use" || last.Date != "2026-12-31" {
		t.Fatalf("the forgotten ride = %+v, want a use dated 2026-12-31", last)
	}

	// Missed months open too, so something can still be recorded in them.
	setToday("2027-04-10")
	h = read(taxi)
	expect("February", find(h, "month", "2027-02-01"), 3, 3)
	expect("April", find(h, "month", "2027-04-01"), 3, 3)

	// A question about another day opens nothing.
	anna.must("GET", "/api/v1/perks/overview?on=2029-01-01", nil, nil, http.StatusOK)
	if n := len(read(taxi).Quotas); n != 7 {
		t.Fatalf("%d windows, want 7", n)
	}

	// --- Changing the limits ---
	set(find(h, "month", "2027-04-01").ID, 2)
	anna.must("PATCH", fmt.Sprintf("/api/v1/perks/%d", taxi), map[string]any{
		"schedule": map[string]any{"month_limit": 4, "year_limit": 12}, "on": today,
	}, nil, http.StatusOK)
	h = read(taxi)
	expect("April after the change", find(h, "month", "2027-04-01"), 3, 4)
	expect("2027 after the change", find(h, "year", "2027-01-01"), 11, 12)
	expect("March keeps its limit", find(h, "month", "2027-03-01"), 3, 3)
	expect("2026 keeps its limit", find(h, "year", "2026-01-01"), 4, 15)

	// --- Filling in a year that was unknown ---
	pass := create(map[string]any{
		"name": "Бизнес-залы", "schedule": map[string]any{"month_limit": 2, "year_limit": 10}, "month_left": 1,
	})
	anna.must("PATCH", fmt.Sprintf("/api/v1/perks/%d", pass), map[string]any{
		"schedule": map[string]any{"month_limit": 2, "year_limit": 10}, "year_left": 6, "on": today,
	}, nil, http.StatusOK)
	h = read(pass)
	expect("the filled-in year", find(h, "year", "2027-01-01"), 6, 10)
	expect("its month", find(h, "month", "2027-04-01"), 1, 2)
	set(find(h, "month", "2027-04-01").ID, 0)
	expect("the year follows", find(read(pass), "year", "2027-01-01"), 5, 10)

	// --- Only a year ---
	yearly := create(map[string]any{"name": "Консьерж", "schedule": map[string]any{"year_limit": 4}, "year_left": 3})
	h = read(yearly)
	set(h.Quotas[0].ID, 2)
	h = read(yearly)
	expect("year without months", h.Quotas[0], 2, 4)
	if last := h.Events[len(h.Events)-1]; last.Kind != "use" {
		t.Fatalf("less on a year without months = %+v, want a use", last)
	}

	// --- Refusals ---
	for name, body := range map[string]map[string]any{
		"no limits":                        {"schedule": map[string]any{}},
		"left over the limit":              {"schedule": map[string]any{"month_limit": 3}, "month_left": 4},
		"a year left without a year limit": {"schedule": map[string]any{"month_limit": 3}, "year_left": 1},
		"day 31":                           {"schedule": map[string]any{"month_limit": 3, "month_start_day": 31}},
	} {
		body["name"], body["bank_client_id"] = name, holder.ID
		if got := anna.do("POST", "/api/v1/perks", body, nil); got != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d, want 422", name, got)
		}
	}
	if got := boris.do("PUT", fmt.Sprintf("/api/v1/perks/quotas/%d/remaining", month.ID), map[string]any{"remaining": 0}, nil); got != http.StatusNotFound {
		t.Errorf("a stranger set the balance: %d", got)
	}
	if got := boris.do("PATCH", fmt.Sprintf("/api/v1/perks/%d", taxi), map[string]any{"schedule": map[string]any{"month_limit": 1}}, nil); got != http.StatusNotFound {
		t.Errorf("a stranger changed the limits: %d", got)
	}
	if got := boris.do("DELETE", fmt.Sprintf("/api/v1/perks/%d?with_history=true", taxi), nil, nil); got != http.StatusNotFound {
		t.Errorf("a stranger deleted the perk: %d", got)
	}
	if len(read(taxi).Quotas) != 7 {
		t.Fatal("a stranger's delete took windows with it")
	}
	if got := anna.do("DELETE", fmt.Sprintf("/api/v1/perks/%d", taxi), nil, nil); got != http.StatusConflict {
		t.Errorf("plain delete of a perk with a history: %d, want 409", got)
	}
	anna.must("DELETE", fmt.Sprintf("/api/v1/perks/%d?with_history=true", taxi), nil, nil, http.StatusNoContent)
}
