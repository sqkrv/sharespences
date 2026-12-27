package e2e_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/sqkrv/sharespences/internal/seed"
	"github.com/sqkrv/sharespences/internal/server"
)

// TestPurchaseStepE2E covers which rounding of a purchase a card carries, and
// the exceptions that depend on the tariff, the category and the code.
func TestPurchaseStepE2E(t *testing.T) {
	pool, base := startApp(t, func(c *server.Config) {
		c.Now = func() time.Time { return time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC) }
	})
	ctx := context.Background()
	w := newWallet(t, base, "stepper")

	// 5411 is groceries, 4111 is transport.
	link := func(bank, title string, code int) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			insert into bank_category_mcc (bank_category_id, mcc_code)
			select id, $3 from bank_category where bank_id = $1 and title = $2 and created_by is null
			on conflict do nothing`, w.banks[bank], title, code); err != nil {
			t.Fatal(err)
		}
	}
	add := func(bank, tier string, titles ...string) {
		t.Helper()
		body := map[string]any{"bank_id": w.banks[bank], "label": tier}
		if tier != "" {
			var id int64
			if err := pool.QueryRow(ctx, `
				select pt.id from program_tier pt join cashback_program cp on cp.id = pt.program_id
				where cp.bank_id = $1 and pt.name = $2`, w.banks[bank], tier).Scan(&id); err != nil {
				t.Fatal(err)
			}
			body["program_tier_id"] = id
		}
		var cl, period idJSON
		w.must("POST", "/api/v1/bank-clients", body, &cl, http.StatusCreated)
		w.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
			"bank_client_id": cl.ID, "period_start": "2026-07-01", "period_end": "2026-07-31",
		}, &period, http.StatusCreated)
		for _, title := range titles {
			w.offer(period.ID, bank, title, "5", "regular", true)
		}
	}
	link("ВТБ", "Супермаркеты", 5411)
	link("ВТБ", "Транспорт", 4111)
	link("СберБанк", "Супермаркеты", 5411)
	link("СберБанк", "Транспорт", 4111)
	link("ОТП Банк", "Супермаркеты", 5411)
	link("Ozon Банк", "Супермаркеты", 5411)
	add("ВТБ", "", "Супермаркеты", "Все покупки")
	add("СберБанк", "СберКарта", "Супермаркеты", "Транспорт")
	add("СберБанк", "Детская СберКарта", "Супермаркеты")
	add("ОТП Банк", "ОТП Карта", "Супермаркеты")
	add("ОТП Банк", "Private", "Супермаркеты")
	add("Ozon Банк", "", "Супермаркеты")

	type entry struct {
		BankName    string `json:"bank_name"`
		HolderLabel string `json:"holder_label"`
		Step        int    `json:"purchase_step"`
		Rounding    string `json:"reward_rounding"`
	}
	type terms struct {
		step     int
		rounding string
	}
	expect := func(code string, want map[string]terms) {
		t.Helper()
		var b struct {
			Ranked []entry `json:"ranked"`
			Base   []entry `json:"base"`
		}
		w.must("GET", "/api/v1/cashback/mcc-board?code="+code, nil, &b, http.StatusOK)
		got := map[string]terms{}
		for _, e := range append(b.Ranked, b.Base...) {
			got[e.BankName+" "+e.HolderLabel] = terms{e.Step, e.Rounding}
		}
		if len(got) != len(want) {
			t.Errorf("%s: %d rows %v, want %d", code, len(got), got, len(want))
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: %s = %+v, want %+v", code, k, got[k], v)
			}
		}
	}
	check := func() {
		t.Helper()
		expect("5411", map[string]terms{
			"ВТБ ":               {100, "nearest"},
			"СберБанк СберКарта": {100, ""},
			"СберБанк Детская СберКарта": {0, ""},
			"ОТП Банк ОТП Карта":         {100, ""},
			"ОТП Банк Private":           {0, ""},
			"Ozon Банк ":                 {0, "down"},
		})
		// ВТБ pays 4111 from «Все покупки» here, and exactly all the same.
		expect("4111", map[string]terms{
			"ВТБ ":               {0, "nearest"},
			"СберБанк СберКарта": {0, ""},
		})
	}
	check()

	// A seed run restores a changed rule and removes one no longer listed.
	for _, q := range []string{
		`update cashback_program set purchase_step = 10, reward_rounding = 'down'`,
		`update program_tier set exact_amount = true`,
		`update bank_category set exact_amount = 'codes'`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := seed.Run(ctx, pool); err != nil {
		t.Fatal(err)
	}
	check()
}
