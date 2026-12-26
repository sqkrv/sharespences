package e2e_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/sqkrv/sharespences/internal/cashback"
)

// TestOfferPercentRequiredE2E: a category is written only with a percent above
// zero. One stored earlier without it stays readable and pickable, and asks
// for the percent only when it is edited.
func TestOfferPercentRequiredE2E(t *testing.T) {
	pool, base := startApp(t)
	w := newWallet(t, base, "owner")
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	var cl, period, offer idJSON
	w.must("POST", "/api/v1/bank-clients", map[string]any{"bank_id": w.banks["ВТБ"]}, &cl, http.StatusCreated)
	w.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
		"bank_client_id": cl.ID, "period_start": start.Format("2006-01-02"), "period_end": start.AddDate(0, 1, -1).Format("2006-01-02"),
	}, &period, http.StatusCreated)

	const create = "/api/v1/cashback/category-offers"
	body := func(percent any) map[string]any {
		b := map[string]any{
			"offer_period_id": period.ID, "raw_title": "Такси",
			"bank_category_id": bankCatalogRow(t, w.client, w.banks["ВТБ"], "Такси"),
		}
		if percent != nil {
			b["percent"] = percent
		}
		return b
	}
	w.must("POST", create, body("0,5"), &offer, http.StatusCreated)
	edit := fmt.Sprintf("%s/%d", create, offer.ID)
	for _, req := range []struct{ method, path string }{{"POST", create}, {"PUT", edit}} {
		for _, percent := range []any{nil, "0", "-5"} {
			b := body(percent)
			if req.method == "PUT" {
				delete(b, "offer_period_id")
			}
			code, detail := w.refusal(req.method, req.path, b)
			if code != http.StatusUnprocessableEntity || detail != cashback.ErrPercentRequired.Error() {
				t.Errorf("%s with percent %v: %d %q, want 422 %q", req.method, percent, code, detail, cashback.ErrPercentRequired)
			}
		}
	}

	if _, err := pool.Exec(t.Context(), "update category_offer set percent = null where id = $1", offer.ID); err != nil {
		t.Fatal(err)
	}
	w.must("POST", "/api/v1/cashback/selections", map[string]any{
		"category_offer_id": offer.ID, "selected_at": now.Format(time.RFC3339),
	}, nil, http.StatusCreated)
	for _, path := range []string{fmt.Sprintf("/api/v1/cashback/offer-periods/%d", period.ID), "/api/v1/cashback/overview", "/api/v1/cashback/lookup?category=taxi"} {
		w.must("GET", path, nil, nil, http.StatusOK)
	}
	b := body("7")
	delete(b, "offer_period_id")
	w.must("PUT", edit, b, nil, http.StatusOK)
}
