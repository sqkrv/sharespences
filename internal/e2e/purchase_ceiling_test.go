package e2e_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/sqkrv/sharespences/internal/seed"
	"github.com/sqkrv/sharespences/internal/server"
)

// TestPurchaseCeilingE2E covers which ceiling on a single purchase a card
// carries: its own tariff's, or the ordinary one when that is not known.
func TestPurchaseCeilingE2E(t *testing.T) {
	pool, base := startApp(t, func(c *server.Config) {
		c.Now = func() time.Time { return time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC) }
	})
	ctx := context.Background()

	w, friend := newWallet(t, base, "ceiling"), newWallet(t, base, "ceilfriend")
	w.must("POST", "/api/v1/friends/requests", map[string]any{"username": "ceilfriend"}, nil, http.StatusCreated)
	friend.must("POST", "/api/v1/friends/requests", map[string]any{"username": "ceiling"}, nil, http.StatusCreated)
	var me struct {
		ID string `json:"id"`
	}
	friend.must("GET", "/api/v1/auth/me", nil, &me, http.StatusOK)

	add := func(bank, tier, title string) {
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
		if _, err := pool.Exec(ctx, `
			insert into bank_category_mcc (bank_category_id, mcc_code)
			select bc.id, 5411 from bank_category bc
			         left join canonical_category cc on cc.id = bc.canonical_category_id
			where bc.bank_id = $1 and bc.title = $2 and bc.created_by is null and cc.slug is distinct from 'all-purchases'
			on conflict do nothing`, w.banks[bank], title); err != nil {
			t.Fatal(err)
		}
		var cl, period idJSON
		w.must("POST", "/api/v1/bank-clients", body, &cl, http.StatusCreated)
		w.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
			"bank_client_id": cl.ID, "period_start": "2026-07-01", "period_end": "2026-07-31",
		}, &period, http.StatusCreated)
		w.offer(period.ID, bank, title, "5", "regular", true)
		w.must("PUT", "/api/v1/friends/sharing", map[string]any{"bank_client_id": cl.ID, "friend_user_id": me.ID, "shared": true}, nil, http.StatusNoContent)
	}
	add("Альфа-Банк", "Alfa Only", "Продукты")
	add("Альфа-Банк", "", "Продукты")
	add("ВТБ", "", "Супермаркеты")
	add("Ozon Банк", "", "Супермаркеты")
	add("МКБ", "Стандарт", "1% на все покупки")
	add("МКБ", "Премиальный", "1% на все покупки")

	type entry struct {
		BankName    string `json:"bank_name"`
		HolderLabel string `json:"holder_label"`
		Amount      string `json:"purchase_ceiling"`
		Over        string `json:"purchase_ceiling_over"`
		Ordinary    bool   `json:"purchase_ceiling_ordinary"`
	}
	type terms struct {
		amount, over string
		ordinary     bool
	}
	board := func(c *wallet) map[string]terms {
		t.Helper()
		var b struct {
			Ranked []entry `json:"ranked"`
			Base   []entry `json:"base"`
		}
		c.must("GET", "/api/v1/cashback/mcc-board?code=5411", nil, &b, http.StatusOK)
		got := map[string]terms{}
		for _, e := range append(b.Ranked, b.Base...) {
			got[e.BankName+" "+e.HolderLabel] = terms{e.Amount, e.Over, e.Ordinary}
		}
		return got
	}
	expect := func(who string, got, want map[string]terms) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s: %d rows %v, want %d", who, len(got), got, len(want))
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: %s = %+v, want %+v", who, k, got[k], v)
			}
		}
	}
	own := map[string]terms{
		"Альфа-Банк Alfa Only": {"500000", "excess", false},
		"Альфа-Банк ":          {"100000", "excess", true},
		"ВТБ ":                 {"1000000", "whole", false},
		"Ozon Банк ":           {},
		"МКБ Стандарт":         {"15000", "unstated", false},
		"МКБ Премиальный":      {},
	}
	expect("own cards", board(w), own)
	// Shared cards carry the ordinary terms whatever tariff their owner has.
	expect("a friend's view", board(friend), map[string]terms{
		"Альфа-Банк Alfa Only": {"100000", "excess", true},
		"Альфа-Банк ":          {"100000", "excess", true},
		"ВТБ ":                 {"1000000", "whole", false},
		"Ozon Банк ":           {},
	})

	w.must("POST", "/api/v1/cashback/partner-offers", map[string]any{
		"bank_id": w.banks["ВТБ"], "merchant_title": "Лавка", "percent": "10", "currency_kind": "rub", "min_amount": "3000",
	}, nil, http.StatusCreated)
	var found struct {
		Matches []entry `json:"matches"`
	}
	w.must("GET", "/api/v1/cashback/partner-offers/match?query="+url.QueryEscape("Лавка"), nil, &found, http.StatusOK)
	if len(found.Matches) != 1 || found.Matches[0].Amount != "1000000" {
		t.Errorf("partner offer = %+v, want the bank's ceiling", found.Matches)
	}

	// A seed run restores a changed ceiling and removes one no longer listed.
	if _, err := pool.Exec(ctx, `
		update program_tier set purchase_ceiling = 1, purchase_ceiling_over = 'whole', purchase_ceiling_scope = 'all'`); err != nil {
		t.Fatal(err)
	}
	if err := seed.Run(ctx, pool); err != nil {
		t.Fatal(err)
	}
	expect("after a seed run", board(w), own)
}
