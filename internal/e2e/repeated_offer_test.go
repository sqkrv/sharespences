package e2e_test

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// TestRepeatedOfferE2E covers the rule that a month holds a category once per
// type and percent. A browser resends a request whose connection dropped, so
// the copy can arrive while the first one is still being written.
func TestRepeatedOfferE2E(t *testing.T) {
	_, base := startApp(t)
	const bank, title = "ВТБ", "Супермаркеты"
	w := newWallet(t, base, "repeated")
	period := w.month(bank)
	row := func(title, percent, kind string) map[string]any {
		body := map[string]any{
			"offer_period_id": period, "raw_title": title, "kind": kind,
			"bank_category_id": bankCatalogRow(t, w.client, w.banks[bank], title),
		}
		if percent != "" {
			body["percent"] = percent
		}
		return body
	}
	type offerJSON struct {
		ID      int64   `json:"id"`
		Percent *string `json:"percent"`
		Kind    string  `json:"kind"`
	}
	offers := func() []offerJSON {
		t.Helper()
		var month struct {
			Offers []offerJSON `json:"offers"`
		}
		w.must("GET", fmt.Sprintf("/api/v1/cashback/offer-periods/%d", period), nil, &month, http.StatusOK)
		return month.Offers
	}
	refused := func(method, path string, body map[string]any) {
		t.Helper()
		status, detail := w.refusal(method, path, body)
		if status != http.StatusConflict || !strings.Contains(detail, title) {
			t.Fatalf("%s = %d %q, want 409 naming «%s»", method, status, detail, title)
		}
	}
	const create = "/api/v1/cashback/category-offers"

	// Copies of one request arriving together leave one row.
	body := row(title, "5", "regular")
	statuses := make([]int, 8)
	var wg sync.WaitGroup
	for i := range statuses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses[i] = w.do("POST", create, body, nil)
		}()
	}
	wg.Wait()
	if got := offers(); len(got) != 1 {
		t.Fatalf("%d rows after simultaneous copies (statuses %v), want 1", len(got), statuses)
	}
	first := offers()[0]

	refused("POST", create, row(title, "5.0", "regular"))

	// A bank can list one category twice: under another type or percent.
	var other offerJSON
	w.must("POST", create, row(title, "5", "special"), nil, http.StatusCreated)
	w.must("POST", create, row(title, "3", "regular"), &other, http.StatusCreated)
	w.must("POST", create, row(title, "", "regular"), nil, http.StatusCreated)
	refused("POST", create, row(title, "", "regular"))

	// Editing follows the same rule, and a row never collides with itself.
	path := func(id int64) string { return fmt.Sprintf("%s/%d", create, id) }
	edit := func(percent, limit string) map[string]any {
		b := row(title, percent, "regular")
		delete(b, "offer_period_id")
		b["cap_value"] = limit
		return b
	}
	refused("PUT", path(other.ID), edit("5", "1000"))
	w.must("PUT", path(first.ID), edit("5", "1000"), nil, http.StatusOK)
	w.must("PUT", path(other.ID), edit("4", "1000"), nil, http.StatusOK)
	if got := offers(); len(got) != 4 {
		t.Fatalf("%d rows at the end, want 4", len(got))
	}

	// Another month is another menu.
	period = w.month("Альфа-Банк")
	w.must("POST", create, map[string]any{
		"offer_period_id": period, "raw_title": "Продукты", "percent": "5", "kind": "regular",
		"bank_category_id": bankCatalogRow(t, w.client, w.banks["Альфа-Банк"], "Продукты"),
	}, nil, http.StatusCreated)
}
