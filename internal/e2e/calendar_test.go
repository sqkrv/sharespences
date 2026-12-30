// TestCalendarE2E covers what depends on the day: the turn of a month in
// Moscow, and which партнёрки a month's view lists.
package e2e_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sqkrv/sharespences/internal/server"
)

func TestCalendarE2E(t *testing.T) {
	var clock atomic.Pointer[time.Time]
	set := func(at time.Time) { clock.Store(&at) }
	set(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	pool, base := startApp(t, func(c *server.Config) {
		c.Now = func() time.Time { return *clock.Load() }
	})
	ctx := context.Background()

	type partnerJSON struct {
		ID            int64  `json:"id"`
		MerchantTitle string `json:"merchant_title"`
		Status        string `json:"status"`
	}
	partner := func(w *wallet, title, from, to, slug string) partnerJSON {
		t.Helper()
		body := map[string]any{"bank_id": w.banks["Альфа-Банк"], "merchant_title": title, "percent": "10", "currency_kind": "rub"}
		if from != "" {
			body["valid_from"] = from
		}
		if to != "" {
			body["valid_to"] = to
		}
		if slug != "" {
			var id int64
			if err := pool.QueryRow(ctx, `select id from canonical_category where slug = $1`, slug).Scan(&id); err != nil {
				t.Fatal(err)
			}
			body["canonical_category_id"] = id
		}
		var p partnerJSON
		w.must("POST", "/api/v1/cashback/partner-offers", body, &p, http.StatusCreated)
		return p
	}

	t.Run("a month's view lists the offers that run in it", func(t *testing.T) {
		w := newWallet(t, base, "monthview")
		w.must("POST", "/api/v1/bank-clients", map[string]any{"bank_id": w.banks["Альфа-Банк"]}, nil, http.StatusCreated)
		for title, dates := range map[string][2]string{
			"Начало января": {"2027-01-01", "2027-01-10"},
			"Новый год":     {"2026-12-20", "2027-01-10"},
			"Конец января":  {"2027-01-16", "2027-01-31"},
			"Начало ноября": {"2026-11-01", "2026-11-10"},
			"Конец декабря": {"2026-12-28", "2026-12-31"},
			"Бессрочно":     {"", ""},
		} {
			partner(w, title, dates[0], dates[1], "cosmetics")
		}
		for month, want := range map[string]string{
			"2026-11": "Бессрочно, Начало ноября",
			"2026-12": "Бессрочно, Новый год",
			"2027-01": "Бессрочно, Конец января, Начало января, Новый год",
			"2027-02": "Бессрочно",
		} {
			var ov struct {
				Partners []struct {
					RawTitle    string `json:"raw_title"`
					PeriodStart string `json:"period_start"`
					Status      string `json:"status"`
				} `json:"partners"`
				Clients []struct {
					Partners []partnerJSON `json:"partner_offers"`
				} `json:"clients"`
			}
			w.must("GET", "/api/v1/cashback/overview?date="+month+"-15", nil, &ov, http.StatusOK)
			var feed []string
			for _, p := range ov.Partners {
				feed = append(feed, p.RawTitle)
				if p.RawTitle == "Конец января" && (p.PeriodStart != "2027-01-16" || p.Status != "scheduled") {
					t.Errorf("%s: %+v, want the offer's own start and today's status", month, p)
				}
			}
			slices.Sort(feed)
			if got := strings.Join(feed, ", "); got != want {
				t.Errorf("feed of %s = %q, want %q", month, got, want)
			}
			// The bank card states what holds today, whatever month is open.
			for _, p := range ov.Clients[0].Partners {
				if now := map[string]string{"Новый год": "active", "Бессрочно": "active", "Начало ноября": "expired"}[p.MerchantTitle]; now != "" && p.Status != now {
					t.Errorf("%s: chip %s is %s, want %s", month, p.MerchantTitle, p.Status, now)
				}
			}
			if month == "2026-12" {
				continue // the app asks for the current month without a date
			}
			var lookup struct {
				Ranked []rankedJSON `json:"ranked"`
			}
			w.must("GET", "/api/v1/cashback/lookup?category=cosmetics&date="+month+"-15", nil, &lookup, http.StatusOK)
			var opened []string
			for _, r := range lookup.Ranked {
				opened = append(opened, r.RawTitle)
			}
			slices.Sort(opened)
			if got := strings.Join(opened, ", "); got != want {
				t.Errorf("opened category in %s = %q, want %q", month, got, want)
			}
			// A shop's screen finds the same offers by the shop's name.
			var matched []string
			for _, title := range []string{"Бессрочно", "Конец декабря", "Конец января", "Начало ноября", "Начало января", "Новый год"} {
				var found struct {
					Matches []rankedJSON `json:"matches"`
				}
				w.must("GET", "/api/v1/cashback/partner-offers/match?date="+month+"-15&query="+url.QueryEscape(title), nil, &found, http.StatusOK)
				for _, r := range found.Matches {
					matched = append(matched, r.RawTitle)
				}
			}
			if got := strings.Join(matched, ", "); got != want {
				t.Errorf("offers matched by name in %s = %q, want %q", month, got, want)
			}
		}
	})

	// Half past midnight in Moscow on 1 January, still 31 December in UTC.
	set(time.Date(2026, 12, 31, 21, 30, 0, 0, time.UTC))

	t.Run("the month turns at midnight in Moscow", func(t *testing.T) {
		w, friend := newWallet(t, base, "midnight"), newWallet(t, base, "midfriend")
		var alfa, id idJSON
		w.must("POST", "/api/v1/bank-clients", map[string]any{"bank_id": w.banks["Альфа-Банк"]}, &alfa, http.StatusCreated)
		w.must("POST", "/api/v1/bank-clients", map[string]any{"bank_id": w.banks["ВТБ"]}, nil, http.StatusCreated)
		if _, err := pool.Exec(ctx, `
			insert into bank_category_mcc (bank_category_id, mcc_code)
			select id, 5411 from bank_category where bank_id = $1 and title = 'Продукты' and created_by is null
			on conflict do nothing`, w.banks["Альфа-Банк"]); err != nil {
			t.Fatal(err)
		}
		slugOf := func(title string) (slug string) {
			t.Helper()
			if err := pool.QueryRow(ctx, `
				select cc.slug from bank_category bc join canonical_category cc on cc.id = bc.canonical_category_id
				where bc.bank_id = $1 and bc.title = $2 and bc.created_by is null`, w.banks["Альфа-Банк"], title).Scan(&slug); err != nil {
				t.Fatalf("%s: %v", title, err)
			}
			return slug
		}
		food, taxi := slugOf("Продукты"), slugOf("Такси")
		for _, m := range []string{"2027-01-01/2027-01-31", "2027-02-01/2027-02-28"} {
			start, end, _ := strings.Cut(m, "/")
			var period idJSON
			w.must("POST", "/api/v1/cashback/offer-periods", map[string]any{"bank_client_id": alfa.ID, "period_start": start, "period_end": end}, &period, http.StatusCreated)
			w.offer(period.ID, "Альфа-Банк", "Такси", "5", "regular", false)
			w.must("POST", "/api/v1/cashback/category-offers", map[string]any{
				"offer_period_id": period.ID, "raw_title": "Продукты", "percent": "7",
				"bank_category_id": bankCatalogRow(t, w.client, w.banks["Альфа-Банк"], "Продукты"),
			}, &id, http.StatusCreated)
			pick := map[string]any{"category_offer_id": id.ID}
			if start != "2027-01-01" {
				pick["backfill_override"] = true
			}
			// Without a date the pick is made now, which is January.
			w.must("POST", "/api/v1/cashback/selections", pick, nil, http.StatusCreated)
		}

		offer := partner(w, "Лавка", "2027-01-01", "2027-01-01", "")
		one := fmt.Sprintf("/api/v1/cashback/partner-offers/%d", offer.ID)
		if offer.Status != "active" {
			t.Errorf("created offer is %s, want active", offer.Status)
		}
		w.must("GET", one, nil, &offer, http.StatusOK)
		if offer.Status != "active" {
			t.Errorf("one offer is %s, want active", offer.Status)
		}
		w.must("PUT", one, map[string]any{"bank_id": w.banks["Альфа-Банк"], "merchant_title": "Лавка", "percent": "11",
			"valid_from": "2027-01-01", "valid_to": "2027-01-01"}, &offer, http.StatusOK)
		if offer.Status != "active" {
			t.Errorf("edited offer is %s, want active", offer.Status)
		}
		var offers []partnerJSON
		w.must("GET", "/api/v1/cashback/partner-offers", nil, &offers, http.StatusOK)
		if len(offers) != 1 || offers[0].Status != "active" {
			t.Errorf("listed offers = %+v, want one active", offers)
		}
		var found struct {
			Matches []rankedJSON `json:"matches"`
		}
		w.must("GET", "/api/v1/cashback/partner-offers/match?query="+url.QueryEscape("Лавка"), nil, &found, http.StatusOK)
		if len(found.Matches) != 1 {
			t.Errorf("shop search finds %v, want one offer", found.Matches)
		}

		var ov struct {
			Categories []struct {
				Slug string      `json:"slug"`
				Best *rankedJSON `json:"best"`
			} `json:"categories"`
			Partners []rankedJSON `json:"partners"`
			Clients  []struct {
				BankName    string  `json:"bank_name"`
				PendingFrom *string `json:"pending_from"`
			} `json:"clients"`
		}
		w.must("GET", "/api/v1/cashback/overview", nil, &ov, http.StatusOK)
		if len(ov.Partners) != 1 || len(ov.Categories) == 0 {
			t.Errorf("feed without a date = %+v, want January's menu and offer", ov)
		}
		for _, c := range ov.Clients {
			if c.BankName == "ВТБ" && (c.PendingFrom == nil || *c.PendingFrom != "2027-01-01") {
				t.Errorf("ВТБ waits for %v, want 2027-01-01", c.PendingFrom)
			}
		}

		type answer struct {
			Ranked          []rankedJSON `json:"ranked"`
			FriendAvailable []rankedJSON `json:"friend_available"`
		}
		ask := func(c *wallet, path string) (a answer) {
			t.Helper()
			c.must("GET", "/api/v1/cashback/"+path, nil, &a, http.StatusOK)
			return a
		}
		if a := ask(w, "mcc-board?code=5411"); len(a.Ranked) != 1 {
			t.Errorf("5411 without a date = %v, want January's pick", a.Ranked)
		}
		if a := ask(w, "lookup?category="+food); len(a.Ranked) != 1 {
			t.Errorf("category without a date = %v, want January's pick", a.Ranked)
		}
		// A date in the current month is that very day.
		partner(w, "Десятое", "2027-01-10", "2027-01-20", "cosmetics")
		if a := ask(w, "lookup?category=cosmetics&date=2027-01-05"); len(a.Ranked) != 0 {
			t.Errorf("5 January = %v, want nothing before the 10th", a.Ranked)
		}

		// A friend sees this month and the next: February, once it is January.
		w.must("POST", "/api/v1/friends/requests", map[string]any{"username": "midfriend"}, nil, http.StatusCreated)
		friend.must("POST", "/api/v1/friends/requests", map[string]any{"username": "midnight"}, nil, http.StatusCreated)
		var me struct {
			ID string `json:"id"`
		}
		friend.must("GET", "/api/v1/auth/me", nil, &me, http.StatusOK)
		w.must("PUT", "/api/v1/friends/sharing", map[string]any{"bank_client_id": alfa.ID, "friend_user_id": me.ID, "shared": true}, nil, http.StatusNoContent)
		if got := rawGet(t, friend.client, "/api/v1/cashback/friends"); !strings.Contains(got, "2027-01-01") || !strings.Contains(got, "2027-02-01") {
			t.Errorf("shared periods = %s, want January and February", got)
		}
		if a := ask(friend, "lookup?category="+food+"&date=2027-02-15"); len(a.Ranked) != 1 {
			t.Errorf("friend's February pick = %v, want one", a.Ranked)
		}
		if a := ask(friend, "lookup?category="+taxi+"&date=2027-02-15"); len(a.FriendAvailable) != 1 {
			t.Errorf("friend's February menu = %v, want one", a.FriendAvailable)
		}
		if a := ask(friend, "mcc-board?code=5411&date=2027-02-15"); len(a.Ranked) != 1 {
			t.Errorf("friend's 5411 in February = %v, want one", a.Ranked)
		}
	})
}
