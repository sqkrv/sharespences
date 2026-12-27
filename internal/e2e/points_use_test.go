package e2e_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/sqkrv/sharespences/internal/seed"
)

// TestPointsUsesE2E covers what the program list says about points: every way
// to spend them with its own rate, and nothing for a program paying rubles.
func TestPointsUsesE2E(t *testing.T) {
	pool, base := startApp(t)
	w := newWallet(t, base, "points")

	type use struct {
		Kind        string  `json:"kind"`
		Title       string  `json:"title"`
		RubPerPoint string  `json:"rub_per_point"`
		Tariff      *string `json:"tariff"`
	}
	type program struct {
		BankName        string  `json:"bank_name"`
		CurrencyKind    string  `json:"currency_kind"`
		PointsSummary   *string `json:"points_summary"`
		PointsExpiry    *string `json:"points_expiry"`
		PointsRules     *string `json:"points_rules_url"`
		PointsCheckedOn *string `json:"points_checked_on"`
		PointsUses      []use   `json:"points_uses"`
	}
	list := func() map[string]program {
		t.Helper()
		var rows []program
		w.must("GET", "/api/v1/cashback/programs", nil, &rows, http.StatusOK)
		out := map[string]program{}
		for _, p := range rows {
			out[p.BankName] = p
			if points := p.CurrencyKind == "points"; points != (p.PointsSummary != nil) || points != (len(p.PointsUses) > 0) ||
				points != (p.PointsRules != nil) || points != (p.PointsCheckedOn != nil) {
				t.Errorf("%s pays %s: summary %v, %d uses", p.BankName, p.CurrencyKind, p.PointsSummary, len(p.PointsUses))
			}
		}
		return out
	}
	rates := func(p program) []string {
		var out []string
		for _, u := range p.PointsUses {
			out = append(out, u.RubPerPoint)
		}
		return out
	}
	equal := func(got, want []string) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}

	first := list()
	if got, want := rates(first["Газпромбанк"]), []string{"0.5", "0.8", "1", "1"}; !equal(got, want) {
		t.Errorf("Газпромбанк rates = %q, want %q", got, want)
	}
	if got, want := rates(first["СберБанк"]), []string{"1", "0.83", "0.5", "0.6", "0.7", "0.5", "0.6", "0.7"}; !equal(got, want) {
		t.Errorf("СберБанк rates = %q, want %q", got, want)
	}
	if u := first["СберБанк"].PointsUses; u[0].Tariff != nil || u[2].Tariff == nil || u[2].Title != u[4].Title {
		t.Errorf("СберБанк: partners for %v, exchange for %v; want everyone and a tariff", u[0].Tariff, u[2].Tariff)
	}

	// Seeding again replaces the rows instead of adding to them.
	if err := seed.Run(context.Background(), pool); err != nil {
		t.Fatalf("re-seed: %v", err)
	}
	for bank, p := range list() {
		if len(p.PointsUses) != len(first[bank].PointsUses) {
			t.Errorf("%s: %d uses after a second seed, want %d", bank, len(p.PointsUses), len(first[bank].PointsUses))
		}
	}
}
