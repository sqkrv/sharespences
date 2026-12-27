package seed

import "testing"

// A program that pays points with no terms would show nothing, and terms for a
// ruble program would fail the seed.
func TestEveryPointsProgramHasTerms(t *testing.T) {
	terms := map[string]pointsTerms{}
	for _, p := range pointsPrograms {
		if _, twice := terms[p.bank]; twice {
			t.Errorf("%s is listed twice", p.bank)
		}
		terms[p.bank] = p
		if p.summary == "" || p.expiry == "" || p.rules == "" || len(p.uses) == 0 {
			t.Errorf("%s: summary, expiry, rules and at least one use are required", p.bank)
		}
		for _, u := range p.uses {
			if (u.rate == "") == (len(u.rates) == 0) {
				t.Errorf("%s «%s»: want either one rate or a rate per tariff", p.bank, u.title)
			}
		}
	}
	for _, p := range programs {
		if _, ok := terms[p.bank]; ok != (p.currencyKind == "points") {
			t.Errorf("%s pays %s, has points terms: %v", p.bank, p.currencyKind, ok)
		}
	}
}
