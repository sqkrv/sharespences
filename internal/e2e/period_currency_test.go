package e2e_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestPeriodCurrencyE2E covers a bank whose client chooses points or rubles
// for every month: the month's choice reaches every screen that compares
// cards, granted rows stay in the program's currency, and a bank that pays in
// one currency refuses the choice.
func TestPeriodCurrencyE2E(t *testing.T) {
	_, base := startApp(t)
	const bank = "WB Банк"
	w := newWallet(t, base, "currency")
	period, vtb := w.month(bank), w.month("ВТБ")
	w.offer(period, bank, "Продукты", "3", "regular", true)
	w.offer(period, bank, "Кафе и рестораны", "5", "super", true)
	w.offer(vtb, "ВТБ", "Супермаркеты", "2", "regular", true)

	path := func(id int64) string { return fmt.Sprintf("/api/v1/cashback/offer-periods/%d", id) }
	type monthJSON struct {
		CurrencyKind *string `json:"currency_kind"`
	}
	// shown reads the month's currency, then what the lookup, the overview card
	// and the comparison on ВТБ's month make of it.
	type shown struct{ month, regular, granted, card, compared string }
	read := func() shown {
		t.Helper()
		var out shown
		var month monthJSON
		w.must("GET", path(period), nil, &month, http.StatusOK)
		if month.CurrencyKind != nil {
			out.month = *month.CurrencyKind
		}
		entry := func(category string) string {
			var lookup struct {
				Ranked []rankedJSON `json:"ranked"`
			}
			w.must("GET", "/api/v1/cashback/lookup?category="+category+"&date=2026-07-15", nil, &lookup, http.StatusOK)
			for _, e := range lookup.Ranked {
				if e.BankName == bank {
					return e.CurrencyKind
				}
			}
			t.Fatalf("%s: no %s in the lookup", category, bank)
			return ""
		}
		out.regular, out.granted = entry("supermarkets"), entry("restaurants")
		var ov struct {
			Clients []struct {
				BankName     string `json:"bank_name"`
				CurrencyKind string `json:"currency_kind"`
			} `json:"clients"`
		}
		w.must("GET", "/api/v1/cashback/overview?date=2026-07-15", nil, &ov, http.StatusOK)
		for _, c := range ov.Clients {
			if c.BankName == bank {
				out.card = c.CurrencyKind
			}
		}
		// ВТБ pays in rubles, so it is compared with a month in rubles only.
		var helper struct {
			Rows []struct {
				Comparisons []struct {
					BankName string `json:"bank_name"`
				} `json:"comparisons"`
			} `json:"rows"`
		}
		w.must("GET", fmt.Sprintf("/api/v1/cashback/helper-context?offer_period_id=%d", vtb), nil, &helper, http.StatusOK)
		for _, r := range helper.Rows {
			for _, c := range r.Comparisons {
				out.compared = c.BankName
			}
		}
		return out
	}
	points := shown{"", "points", "points", "points", ""}
	if got := read(); got != points {
		t.Fatalf("without a choice: %+v, want %+v", got, points)
	}

	w.must("PUT", path(period)+"/currency", map[string]any{"value": "rub"}, nil, http.StatusOK)
	if got, want := read(), (shown{"rub", "rub", "points", "rub", bank}); got != want {
		t.Errorf("rubles: %+v, want %+v", got, want)
	}
	// The next month starts without a choice of its own.
	var months []struct {
		ID           int64   `json:"id"`
		BankClientID int64   `json:"bank_client_id"`
		CurrencyKind *string `json:"currency_kind"`
	}
	w.must("GET", "/api/v1/cashback/offer-periods", nil, &months, http.StatusOK)
	for _, m := range months {
		if chosen := m.CurrencyKind != nil; chosen != (m.ID == period) {
			t.Errorf("month %d lists the currency %v", m.ID, m.CurrencyKind)
		}
		if m.ID == period {
			var next idJSON
			w.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
				"bank_client_id": m.BankClientID, "period_start": "2026-08-01", "period_end": "2026-08-31",
			}, &next, http.StatusCreated)
			var month monthJSON
			w.must("GET", path(next.ID), nil, &month, http.StatusOK)
			if month.CurrencyKind != nil {
				t.Errorf("a new month is in %s, want no choice", *month.CurrencyKind)
			}
		}
	}

	w.must("PUT", path(period)+"/currency", map[string]any{"value": nil}, nil, http.StatusOK)
	if got := read(); got != points {
		t.Errorf("after a reset: %+v, want %+v", got, points)
	}

	status, detail := w.refusal("PUT", path(vtb)+"/currency", map[string]any{"value": "points"})
	if status != http.StatusUnprocessableEntity || !strings.Contains(detail, "баллами и рублями") {
		t.Errorf("ВТБ = %d %q, want 422", status, detail)
	}
	if status, _ := w.refusal("PUT", path(period)+"/currency", map[string]any{"value": "miles"}); status != http.StatusUnprocessableEntity {
		t.Errorf("an unknown currency = %d, want 422", status)
	}

	var programs []struct {
		BankName       string `json:"bank_name"`
		CurrencyChoice bool   `json:"currency_choice"`
	}
	w.must("GET", "/api/v1/cashback/programs", nil, &programs, http.StatusOK)
	for _, p := range programs {
		if p.CurrencyChoice != (p.BankName == bank) {
			t.Errorf("%s: currency_choice = %v", p.BankName, p.CurrencyChoice)
		}
	}
}
