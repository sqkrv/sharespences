package e2e_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestStrangerE2E calls every operation that names a record by id as another
// account and expects the answer a missing record gets.
func TestStrangerE2E(t *testing.T) {
	pool, base := startApp(t)
	ctx := context.Background()

	a, b := newClient(t, base), newClient(t, base)
	for _, u := range []struct {
		c    *client
		name string
	}{{a, "anna"}, {b, "boris"}} {
		u.c.must("POST", "/api/v1/auth/register", map[string]any{
			"username": u.name, "display_name": u.name, "email": u.name + "@example.com", "password": "correct horse",
		}, nil, http.StatusCreated)
	}
	var programs []programJSON
	a.must("GET", "/api/v1/cashback/programs", nil, &programs, http.StatusOK)
	bank := programs[0].BankID
	for _, p := range programs {
		if p.BankName == "Альфа-Банк" {
			bank = p.BankID
		}
	}

	now := time.Now().In(time.FixedZone("MSK", 3*60*60))
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	iso := func(d time.Time) string { return d.Format("2006-01-02") }
	start, end := iso(first), iso(first.AddDate(0, 1, -1))

	type world struct {
		client, period, offer, offer2, selection, partner, perk, quota, event, snapshot, category int64
		card                                                                                      int64
		fileOnPeriod, fileOnPartner, looseFile                                                    string
	}
	type idRow struct {
		ID int64 `json:"id"`
	}
	build := func(c *client) world {
		var w world
		var r idRow
		mk := func(path string, body any) int64 {
			t.Helper()
			r = idRow{}
			c.must("POST", path, body, &r, http.StatusCreated)
			return r.ID
		}
		w.client = mk("/api/v1/bank-clients", map[string]any{"bank_id": bank})
		w.card = mk("/api/v1/cards", map[string]any{"bank_client_id": w.client, "last_4_digits": 1234, "payment_system": "mir"})
		w.period = mk("/api/v1/cashback/offer-periods", map[string]any{"bank_client_id": w.client, "period_start": start, "period_end": end})
		w.category = mk("/api/v1/cashback/bank-categories", map[string]any{"bank_id": bank, "title": "Своя категория"})
		w.offer = mk("/api/v1/cashback/category-offers", map[string]any{"offer_period_id": w.period, "raw_title": "Своя категория", "bank_category_id": w.category, "percent": "5"})
		var rows []struct {
			ID    int64  `json:"id"`
			Title string `json:"title"`
		}
		c.must("GET", fmt.Sprintf("/api/v1/cashback/banks/%d/categories", bank), nil, &rows, http.StatusOK)
		w.offer2 = mk("/api/v1/cashback/category-offers", map[string]any{"offer_period_id": w.period, "raw_title": rows[0].Title, "bank_category_id": rows[0].ID, "percent": "3"})
		w.selection = mk("/api/v1/cashback/selections", map[string]any{"category_offer_id": w.offer})
		w.partner = mk("/api/v1/cashback/partner-offers", map[string]any{"bank_id": bank, "bank_client_id": w.client, "merchant_title": "Пятёрочка", "percent": "7"})
		w.perk = mk("/api/v1/perks", map[string]any{"bank_client_id": w.client, "name": "Такси", "unit": "поездка"})
		w.quota = mk(fmt.Sprintf("/api/v1/perks/%d/quotas", w.perk), map[string]any{"window_start": start, "window_end": end, "size": 5})
		w.event = mk(fmt.Sprintf("/api/v1/perks/quotas/%d/events", w.quota), map[string]any{"kind": "use", "qty": 1, "event_date": iso(now)})
		w.snapshot = mk(fmt.Sprintf("/api/v1/perks/quotas/%d/snapshots", w.quota), map[string]any{"remaining": 4, "observed_on": iso(now)})
		w.fileOnPeriod = c.upload("p.png", "image/png", pngShot(t, 40, 40))
		w.fileOnPartner = c.upload("q.png", "image/png", pngShot(t, 41, 41))
		w.looseFile = c.upload("r.png", "image/png", pngShot(t, 42, 42))
		c.must("POST", fmt.Sprintf("/api/v1/cashback/offer-periods/%d/attachments", w.period), map[string]any{"attachment_id": w.fileOnPeriod}, nil, http.StatusNoContent)
		c.must("POST", fmt.Sprintf("/api/v1/cashback/partner-offers/%d/attachments", w.partner), map[string]any{"attachment_id": w.fileOnPartner}, nil, http.StatusNoContent)
		return w
	}
	wa, wb := build(a), build(b)

	// What the owner sees before and after must be the same.
	state := func() string {
		out := ""
		for _, p := range []string{
			"/api/v1/bank-clients", "/api/v1/cards",
			fmt.Sprintf("/api/v1/cashback/offer-periods/%d", wa.period),
			"/api/v1/cashback/offer-periods", "/api/v1/cashback/partner-offers",
			fmt.Sprintf("/api/v1/cashback/partner-offers/%d", wa.partner),
			fmt.Sprintf("/api/v1/perks/%d/quotas", wa.perk), "/api/v1/perks", "/api/v1/perks/overview",
			fmt.Sprintf("/api/v1/attachments/%s/content", wa.fileOnPeriod),
			fmt.Sprintf("/api/v1/attachments/%s/content", wa.fileOnPartner),
			fmt.Sprintf("/api/v1/attachments/%s/content", wa.looseFile),
		} {
			resp, err := a.http.Get(a.base + p)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("owner GET %s: %d", p, resp.StatusCode)
			}
			out += fmt.Sprintf("%s %d %x\n", p, resp.StatusCode, body)
		}
		return out
	}
	before := state()

	pathf := fmt.Sprintf
	for _, p := range []struct {
		method, path string
		body         any
	}{
		{"PUT", pathf("/api/v1/bank-clients/%d", wa.client), map[string]any{"label": "Моё"}},
		{"DELETE", pathf("/api/v1/bank-clients/%d", wa.client), nil},
		{"POST", "/api/v1/cards", map[string]any{"bank_client_id": wa.client, "last_4_digits": 1111, "payment_system": "mir"}},
		{"PUT", pathf("/api/v1/cards/%d", wa.card), map[string]any{"last_4_digits": 9999, "payment_system": "visa"}},
		{"DELETE", pathf("/api/v1/cards/%d", wa.card), nil},
		{"GET", pathf("/api/v1/attachments/%s/content", wa.fileOnPeriod), nil},
		{"GET", pathf("/api/v1/attachments/%s/content", wa.fileOnPartner), nil},
		{"GET", pathf("/api/v1/attachments/%s/content", wa.looseFile), nil},
		{"POST", "/api/v1/cashback/offer-periods", map[string]any{"bank_client_id": wa.client, "period_start": "2025-01-01", "period_end": "2025-01-31"}},
		{"GET", pathf("/api/v1/cashback/offer-periods/%d", wa.period), nil},
		{"POST", pathf("/api/v1/cashback/offer-periods/%d/attachments", wa.period), map[string]any{"attachment_id": wb.looseFile}},
		{"POST", pathf("/api/v1/cashback/offer-periods/%d/attachments", wb.period), map[string]any{"attachment_id": wa.looseFile}},
		{"DELETE", pathf("/api/v1/cashback/offer-periods/%d/attachments/%s", wa.period, wa.fileOnPeriod), nil},
		{"PUT", pathf("/api/v1/cashback/offer-periods/%d/max-categories", wa.period), map[string]any{"value": 1}},
		{"GET", pathf("/api/v1/cashback/helper-context?offer_period_id=%d", wa.period), nil},
		{"POST", "/api/v1/cashback/category-offers", map[string]any{"offer_period_id": wa.period, "raw_title": "Своя категория", "bank_category_id": wb.category, "percent": "5"}},
		{"PUT", pathf("/api/v1/cashback/category-offers/%d", wa.offer), map[string]any{"raw_title": "Своя категория", "bank_category_id": wb.category, "percent": "1"}},
		{"DELETE", pathf("/api/v1/cashback/category-offers/%d", wa.offer2), nil},
		{"POST", "/api/v1/cashback/selections", map[string]any{"category_offer_id": wa.offer2}},
		{"DELETE", pathf("/api/v1/cashback/selections/%d", wa.selection), nil},
		{"PATCH", pathf("/api/v1/cashback/bank-categories/%d", wa.category), map[string]any{"title": "Чужая"}},
		{"DELETE", pathf("/api/v1/cashback/bank-categories/%d", wa.category), nil},
		{"GET", pathf("/api/v1/cashback/partner-offers/%d", wa.partner), nil},
		{"PUT", pathf("/api/v1/cashback/partner-offers/%d", wa.partner), map[string]any{"bank_id": bank, "merchant_title": "Чужое"}},
		{"POST", pathf("/api/v1/cashback/partner-offers/%d/attachments", wa.partner), map[string]any{"attachment_id": wb.looseFile}},
		{"POST", pathf("/api/v1/cashback/partner-offers/%d/attachments", wb.partner), map[string]any{"attachment_id": wa.looseFile}},
		{"DELETE", pathf("/api/v1/cashback/partner-offers/%d/attachments/%s", wa.partner, wa.fileOnPartner), nil},
		{"POST", pathf("/api/v1/cashback/partner-offers/%d/end", wa.partner), nil},
		{"POST", pathf("/api/v1/cashback/partner-offers/%d/reopen", wa.partner), nil},
		{"DELETE", pathf("/api/v1/cashback/partner-offers/%d", wa.partner), nil},
		{"PATCH", pathf("/api/v1/perks/%d", wa.perk), map[string]any{"name": "Моё"}},
		{"GET", pathf("/api/v1/perks/%d/quotas", wa.perk), nil},
		{"POST", pathf("/api/v1/perks/%d/quotas", wa.perk), map[string]any{"window_start": "2025-01-01", "window_end": "2025-01-31", "size": 5}},
		{"PATCH", pathf("/api/v1/perks/quotas/%d", wa.quota), map[string]any{"size": 9}},
		{"POST", pathf("/api/v1/perks/quotas/%d/events", wa.quota), map[string]any{"kind": "use", "qty": 1, "event_date": iso(now)}},
		{"POST", pathf("/api/v1/perks/quotas/%d/snapshots", wa.quota), map[string]any{"remaining": 1, "observed_on": iso(now)}},
		{"DELETE", pathf("/api/v1/perks/events/%d", wa.event), nil},
		{"DELETE", pathf("/api/v1/perks/snapshots/%d", wa.snapshot), nil},
		{"DELETE", pathf("/api/v1/perks/quotas/%d", wa.quota), nil},
		{"DELETE", pathf("/api/v1/perks/%d", wa.perk), nil},
		{"DELETE", pathf("/api/v1/cashback/offer-periods/%d", wa.period), nil},
	} {
		if got := b.do(p.method, p.path, p.body, nil); got != http.StatusNotFound {
			t.Errorf("stranger %s %s: status %d, want 404", p.method, p.path, got)
		}
	}
	// Friends: a third account, a request a->c, a live link of a.
	c := newClient(t, base)
	c.must("POST", "/api/v1/auth/register", map[string]any{
		"username": "vera", "display_name": "vera", "email": "vera@example.com", "password": "correct horse",
	}, nil, http.StatusCreated)
	d := newClient(t, base)
	d.must("POST", "/api/v1/auth/register", map[string]any{
		"username": "dima", "display_name": "dima", "email": "dima@example.com", "password": "correct horse",
	}, nil, http.StatusCreated)
	a.must("POST", "/api/v1/friends/requests", map[string]any{"username": "vera"}, nil, http.StatusCreated)
	a.must("POST", "/api/v1/friends/invites", nil, nil, http.StatusCreated)
	type reqs struct {
		Incoming []struct{ ID int64 } `json:"incoming"`
		Outgoing []struct{ ID int64 } `json:"outgoing"`
	}
	var ra, rb reqs
	var ia, ib []struct{ ID string }
	a.must("GET", "/api/v1/friends/requests", nil, &ra, http.StatusOK)
	a.must("GET", "/api/v1/friends/invites", nil, &ia, http.StatusOK)
	b.must("GET", "/api/v1/friends/requests", nil, &rb, http.StatusOK)
	b.must("GET", "/api/v1/friends/invites", nil, &ib, http.StatusOK)
	if len(ra.Outgoing) != 1 || len(ia) != 1 {
		t.Fatalf("setup: requests %+v invites %+v", ra, ia)
	}
	if len(rb.Incoming)+len(rb.Outgoing) != 0 {
		t.Errorf("stranger sees a request between two others: %+v", rb)
	}
	if len(ib) != 0 {
		t.Errorf("stranger sees another account's invite link")
	}
	for _, p := range []struct{ method, path string }{
		{"DELETE", pathf("/api/v1/friends/requests/%d", ra.Outgoing[0].ID)},
		{"POST", pathf("/api/v1/friends/requests/%d/accept", ra.Outgoing[0].ID)},
		{"POST", pathf("/api/v1/friends/requests/%d/decline", ra.Outgoing[0].ID)},
		{"DELETE", "/api/v1/friends/invites/" + ia[0].ID},
	} {
		if got := b.do(p.method, p.path, nil, nil); got != http.StatusNotFound {
			t.Errorf("stranger %s %s: status %d, want 404", p.method, p.path, got)
		}
	}
	b.must("POST", "/api/v1/friends/invites", nil, nil, http.StatusCreated)
	a.must("GET", "/api/v1/friends/invites", nil, &ia, http.StatusOK)
	if len(ia) != 1 {
		t.Errorf("another account's new link removed the owner's link")
	}
	// Sharing: a and d become friends, a shares, a switches it off again.
	var dMe struct{ ID string }
	d.must("GET", "/api/v1/auth/me", nil, &dMe, http.StatusOK)
	a.must("POST", "/api/v1/friends/requests", map[string]any{"username": "dima"}, nil, http.StatusCreated)
	d.must("POST", "/api/v1/friends/requests", map[string]any{"username": "anna"}, nil, http.StatusCreated)
	sees := func() int {
		var fr struct {
			Friends []struct {
				Clients []map[string]any `json:"clients"`
			} `json:"friends"`
		}
		d.must("GET", "/api/v1/cashback/friends", nil, &fr, http.StatusOK)
		n := 0
		for _, f := range fr.Friends {
			n += len(f.Clients)
		}
		return n
	}
	share := func(on bool) {
		a.must("PUT", "/api/v1/friends/sharing", map[string]any{"bank_client_id": wa.client, "friend_user_id": dMe.ID, "shared": on}, nil, http.StatusNoContent)
	}
	share(true)
	if sees() != 1 {
		t.Errorf("friend sees %d shared banks after sharing, want 1", sees())
	}
	var sb []map[string]any
	b.must("GET", "/api/v1/friends/sharing", nil, &sb, http.StatusOK)
	if len(sb) != 0 {
		t.Errorf("stranger sees another account's sharing list")
	}
	share(false)
	if sees() != 0 {
		t.Errorf("friend still sees %d banks after sharing was switched off", sees())
	}

	// A shop that waits for moderation is visible to its author only.
	var pos struct{ ID string }
	a.must("POST", "/api/v1/mcc/points-of-sale", map[string]any{"mcc": "5411", "name": "Лавка Анны", "type": "offline"}, &pos, http.StatusCreated)
	shops := func(c *client, path string) int {
		var rows []map[string]any
		c.must("GET", path, nil, &rows, http.StatusOK)
		n := 0
		for _, r := range rows {
			if r["name"] == "Лавка Анны" {
				n++
			}
		}
		return n
	}
	for _, p := range []string{"/api/v1/mcc/codes/5411/merchants", "/api/v1/mcc/points-of-sale/similar?mcc=5411&name=%D0%9B%D0%B0%D0%B2%D0%BA%D0%B0"} {
		if got := shops(a, p); got != 1 {
			t.Errorf("author sees %d own waiting shops at %s, want 1", got, p)
		}
		if got := shops(b, p); got != 0 {
			t.Errorf("stranger sees another account's waiting shop at %s", p)
		}
	}
	// Taking a pick back really removes it.
	b.must("DELETE", pathf("/api/v1/cashback/selections/%d", wb.selection), nil, nil, http.StatusNoContent)
	if got := b.do("DELETE", pathf("/api/v1/cashback/selections/%d", wb.selection), nil, nil); got != http.StatusNotFound {
		t.Errorf("a removed pick is still there: second delete answers %d, want 404", got)
	}
	// Signing out ends the session.
	d.must("POST", "/api/v1/auth/logout", nil, nil, http.StatusNoContent)
	if got := d.do("GET", "/api/v1/auth/me", nil, nil); got != http.StatusUnauthorized {
		t.Errorf("after signing out: %d, want 401", got)
	}

	if after := state(); after != before {
		t.Errorf("the owner's data changed after the stranger's calls")
	}
	// The MCC screen of a friend: the owner's limits and past months stay out.
	d.must("POST", "/api/v1/auth/login", map[string]any{"email": "dima@example.com", "password": "correct horse"}, nil, http.StatusOK)
	share(true)
	if _, err := pool.Exec(ctx, `insert into bank_category_mcc (bank_category_id, mcc_code)
		select bank_category_id, 5411 from category_offer where id = $1 on conflict do nothing`, wa.offer2); err != nil {
		t.Fatal(err)
	}
	var cited int64
	var title string
	if err := pool.QueryRow(ctx, `select bank_category_id, raw_title from category_offer where id = $1`, wa.offer2).Scan(&cited, &title); err != nil {
		t.Fatal(err)
	}
	lastStart := first.AddDate(0, -1, 0)
	var lp, lo idRow
	a.must("POST", "/api/v1/cashback/offer-periods", map[string]any{"bank_client_id": wa.client, "period_start": iso(lastStart), "period_end": iso(first.AddDate(0, 0, -1))}, &lp, http.StatusCreated)
	a.must("POST", "/api/v1/cashback/category-offers", map[string]any{"offer_period_id": lp.ID, "raw_title": title, "bank_category_id": cited, "percent": "9", "cap_value": "1500"}, &lo, http.StatusCreated)
	a.must("POST", "/api/v1/cashback/selections", map[string]any{"category_offer_id": lo.ID, "selected_at": lastStart.AddDate(0, 0, 3).Format(time.RFC3339), "backfill_override": true}, nil, http.StatusCreated)
	a.must("PUT", pathf("/api/v1/cashback/category-offers/%d", wa.offer2), map[string]any{"raw_title": title, "bank_category_id": cited, "percent": "3", "kind": "regular", "cap_value": "1500"}, nil, http.StatusOK)
	a.must("POST", "/api/v1/cashback/selections", map[string]any{"category_offer_id": wa.offer2}, nil, http.StatusCreated)
	board := rawGet(t, d, "/api/v1/cashback/mcc-board?code=5411")
	if !strings.Contains(board, `"friend_name":"anna"`) {
		t.Errorf("the MCC screen does not show the friend's card: %s", board)
	}
	if strings.Contains(board, "cap_") {
		t.Errorf("the MCC screen shows a friend's limits: %s", board)
	}
	if past := rawGet(t, d, "/api/v1/cashback/mcc-board?code=5411&date="+iso(lastStart.AddDate(0, 0, 5))); strings.Contains(past, "anna") {
		t.Errorf("the MCC screen shows a friend's past month: %s", past)
	}
	// The stranger's own lists hold only the stranger's rows.
	for _, l := range []string{"/api/v1/bank-clients", "/api/v1/cards", "/api/v1/cashback/offer-periods", "/api/v1/cashback/partner-offers", "/api/v1/perks", "/api/v1/perks/overview"} {
		var rows []map[string]any
		b.must("GET", l, nil, &rows, http.StatusOK)
		if len(rows) != 1 {
			t.Errorf("stranger's own list %s has %d rows, want 1", l, len(rows))
		}
	}
}
