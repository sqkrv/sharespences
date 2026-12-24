// TestCustomCategoryE2E covers the caller's own catalog rows end to end:
// the icon rule (one emoji, nothing else), editing and deleting a row of
// one's own — and only one's own — and the feed's treatment of a row that
// no canonical groups, both before and after it is picked.
package e2e_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/sqkrv/sharespences/internal/cashback"
	"github.com/sqkrv/sharespences/internal/db"
	"github.com/sqkrv/sharespences/internal/migrations"
	"github.com/sqkrv/sharespences/internal/seed"
	"github.com/sqkrv/sharespences/internal/server"
)

func TestCustomCategoryE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("e2e needs Docker")
	}
	ctx := context.Background()

	pg, err := postgres.Run(ctx, "postgis/postgis:18-3.6",
		postgres.WithDatabase("sharespences"),
		postgres.WithUsername("sharespences"),
		postgres.WithPassword("sharespences"),
		postgres.BasicWaitStrategies(),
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
		t.Fatal(err)
	}
	if err := seed.Run(ctx, pool); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(server.Config{Pool: pool, AttachmentsDir: t.TempDir(), InsecureCookie: true}))
	defer srv.Close()

	owner := newClient(t, srv.URL)
	other := newClient(t, srv.URL)
	owner.must("POST", "/api/v1/auth/register", map[string]any{
		"username": "vladelec", "display_name": "Владелец", "email": "vladelec@example.com", "password": "secret-123",
	}, nil, http.StatusCreated)
	other.must("POST", "/api/v1/auth/register", map[string]any{
		"username": "sosed", "display_name": "Сосед", "email": "sosed@example.com", "password": "secret-123",
	}, nil, http.StatusCreated)

	var banks []struct {
		ID   int32  `json:"id"`
		Name string `json:"name"`
	}
	owner.must("GET", "/api/v1/banks", nil, &banks, http.StatusOK)
	var alfaID int32
	for _, b := range banks {
		if b.Name == "Альфа-Банк" {
			alfaID = b.ID
		}
	}
	if alfaID == 0 {
		t.Fatal("seed has no Альфа-Банк")
	}

	type catalogRow struct {
		ID                  int64   `json:"id"`
		Title               string  `json:"title"`
		Emoji               *string `json:"emoji"`
		CanonicalCategoryID *int64  `json:"canonical_category_id"`
		CanonicalTitleRu    *string `json:"canonical_title_ru"`
		IsCustom            bool    `json:"is_custom"`
	}
	catalogPath := fmt.Sprintf("/api/v1/cashback/banks/%d/categories", alfaID)

	// --- the icon is one emoji, and the field was taking anything ---
	for _, bad := range []string{"123", "abc", "Кофе", "☕☕", "☕x", "+"} {
		if got := owner.do("POST", "/api/v1/cashback/bank-categories", map[string]any{
			"bank_id": alfaID, "title": "Проба " + bad, "emoji": bad,
		}, nil); got != http.StatusUnprocessableEntity {
			t.Fatalf("custom row with emoji %q: %d, want 422", bad, got)
		}
	}
	var row catalogRow
	owner.must("POST", "/api/v1/cashback/bank-categories", map[string]any{
		"bank_id": alfaID, "title": "Кофейни у офиса", "emoji": "☕",
	}, &row, http.StatusCreated)
	if !row.IsCustom || row.Emoji == nil || *row.Emoji != "☕" || row.CanonicalCategoryID != nil {
		t.Fatalf("created row = %+v, want a custom canonical-less ☕ row", row)
	}
	// A blank icon is not an error — an empty field and an omitted one mean
	// the same thing to whoever typed it.
	var blank catalogRow
	owner.must("POST", "/api/v1/cashback/bank-categories", map[string]any{
		"bank_id": alfaID, "title": "Без иконки", "emoji": "  ",
	}, &blank, http.StatusCreated)
	if blank.Emoji != nil {
		t.Fatalf("blank emoji stored as %v, want null", blank.Emoji)
	}

	// --- a title the catalog holds but does not offer ---
	// The picker lists active rows only, so a switched-off one must not
	// block recording its title; an active one still does.
	for title, want := range map[string]int{
		"Фастфуд, кафе и рестораны": http.StatusCreated,
		"Кафе и рестораны":          http.StatusConflict,
	} {
		if got := owner.do("POST", "/api/v1/cashback/bank-categories", map[string]any{
			"bank_id": alfaID, "title": title,
		}, nil); got != want {
			t.Fatalf("own row «%s»: %d, want %d", title, got, want)
		}
	}

	// --- editing one's own row ---
	var cats []struct {
		ID    int64  `json:"id"`
		Slug  string `json:"slug"`
		Title string `json:"title_ru"`
	}
	owner.must("GET", "/api/v1/cashback/canonical-categories", nil, &cats, http.StatusOK)
	var restaurantsID int64
	for _, c := range cats {
		if c.Slug == "restaurants" {
			restaurantsID = c.ID
		}
	}
	var edited catalogRow
	owner.must("PATCH", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", row.ID), map[string]any{
		"title": "Кофейни", "emoji": "🥐", "canonical_category_id": restaurantsID,
	}, &edited, http.StatusOK)
	if edited.ID != row.ID || edited.Title != "Кофейни" || edited.Emoji == nil || *edited.Emoji != "🥐" ||
		edited.CanonicalCategoryID == nil || *edited.CanonicalCategoryID != restaurantsID || edited.CanonicalTitleRu == nil {
		t.Fatalf("edited row = %+v, want the renamed 🥐 row mapped to restaurants", edited)
	}
	// Omitting the optional fields clears them — the form sends all of them.
	var cleared catalogRow
	owner.must("PATCH", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", row.ID), map[string]any{
		"title": "Кофейни",
	}, &cleared, http.StatusOK)
	if cleared.Emoji != nil || cleared.CanonicalCategoryID != nil {
		t.Fatalf("cleared row = %+v, want no icon and no mapping", cleared)
	}
	if got := owner.do("PATCH", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", row.ID), map[string]any{
		"title": "Кофейни", "emoji": "123",
	}, nil); got != http.StatusUnprocessableEntity {
		t.Fatalf("edit to a non-emoji icon: %d, want 422", got)
	}
	// Renaming onto a title already in the visible catalog is the create
	// path's 409; renaming to what it already has is not a collision.
	if got := owner.do("PATCH", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", row.ID), map[string]any{
		"title": "Без иконки",
	}, nil); got != http.StatusConflict {
		t.Fatalf("rename onto an existing title: %d, want 409", got)
	}
	owner.must("PATCH", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", row.ID), map[string]any{
		"title": "Кофейни",
	}, nil, http.StatusOK)

	// --- the seed's rows and other people's rows are not editable ---
	var catalog []catalogRow
	owner.must("GET", catalogPath, nil, &catalog, http.StatusOK)
	var seeded int64
	for _, r := range catalog {
		if !r.IsCustom {
			seeded = r.ID
			break
		}
	}
	if seeded == 0 {
		t.Fatal("Альфа-Банк catalog has no seeded row")
	}
	if got := owner.do("PATCH", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", seeded), map[string]any{
		"title": "Своё название",
	}, nil); got != http.StatusNotFound {
		t.Fatalf("editing a seeded catalog row: %d, want 404", got)
	}
	if got := owner.do("DELETE", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", seeded), nil, nil); got != http.StatusNotFound {
		t.Fatalf("deleting a seeded catalog row: %d, want 404", got)
	}
	if got := other.do("PATCH", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", row.ID), map[string]any{
		"title": "Чужое",
	}, nil); got != http.StatusNotFound {
		t.Fatalf("editing another account's row: %d, want 404", got)
	}
	if got := other.do("DELETE", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", row.ID), nil, nil); got != http.StatusNotFound {
		t.Fatalf("deleting another account's row: %d, want 404", got)
	}

	// --- the feed: a canonical-less row before and after it is picked ---
	var client struct {
		ID int64 `json:"id"`
	}
	owner.must("POST", "/api/v1/bank-clients", map[string]any{"bank_id": alfaID}, &client, http.StatusCreated)
	var period struct {
		ID int64 `json:"id"`
	}
	owner.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
		"bank_client_id": client.ID, "period_start": "2026-07-01", "period_end": "2026-07-31",
	}, &period, http.StatusCreated)
	var offer struct {
		ID int64 `json:"id"`
	}
	owner.must("POST", "/api/v1/cashback/category-offers", map[string]any{
		"offer_period_id": period.ID, "raw_title": "Кофейни", "percent": "6", "bank_category_id": row.ID,
	}, &offer, http.StatusCreated)

	// A client from before the catalog became mandatory sends no
	// bank_category_id: the refusal has to say what to do about it.
	for _, req := range []struct{ method, path string }{
		{"POST", "/api/v1/cashback/category-offers"},
		{"PUT", fmt.Sprintf("/api/v1/cashback/category-offers/%d", offer.ID)},
	} {
		body := map[string]any{"raw_title": "Без каталога"}
		if req.method == "POST" {
			body["offer_period_id"] = period.ID
		}
		if code, detail := owner.refusal(req.method, req.path, body); code != http.StatusUnprocessableEntity ||
			detail != cashback.ErrBankCategoryRequired.Error() {
			t.Fatalf("%s without a catalog row: %d %q, want 422 %q", req.method, code, detail, cashback.ErrBankCategoryRequired)
		}
	}

	type singleJSON struct {
		Title  string `json:"title"`
		Ranked []struct {
			Percent     *string `json:"percent"`
			HolderLabel string  `json:"holder_label"`
		} `json:"ranked"`
		AvailableRows []struct {
			OfferID int64  `json:"offer_id"`
			Verdict string `json:"verdict"`
		} `json:"available_rows"`
	}
	type overviewJSON struct {
		SingleBank []singleJSON `json:"bank_rows"`
		// The flat list an app from before bank_rows still reads.
		Flat []struct {
			RawTitle string  `json:"raw_title"`
			Percent  *string `json:"percent"`
		} `json:"single_bank"`
	}
	// `omitempty` means an absent list leaves the previous decode's value in
	// place, so every read below gets a fresh struct.
	var ov overviewJSON
	owner.must("GET", "/api/v1/cashback/overview?date=2026-07-15", nil, &ov, http.StatusOK)
	// Before this, an unpicked row with no canonical was in no feed list at
	// all: the «можно выбрать» path keys by canonical category, so a row
	// without one fell through it and through bank_rows alike.
	if len(ov.SingleBank) != 1 || ov.SingleBank[0].Title != "Кофейни" || len(ov.SingleBank[0].Ranked) != 0 ||
		len(ov.SingleBank[0].AvailableRows) != 1 || ov.SingleBank[0].AvailableRows[0].OfferID != offer.ID ||
		ov.SingleBank[0].AvailableRows[0].Verdict != "free" {
		t.Fatalf("bank_rows = %+v, want the unpicked Кофейни row and nothing selected", ov.SingleBank)
	}
	owner.must("POST", "/api/v1/cashback/selections", map[string]any{
		"category_offer_id": offer.ID, "selected_at": "2026-07-05T12:00:00Z",
	}, nil, http.StatusCreated)
	var picked overviewJSON
	owner.must("GET", "/api/v1/cashback/overview?date=2026-07-15", nil, &picked, http.StatusOK)
	if len(picked.SingleBank) != 1 || picked.SingleBank[0].Title != "Кофейни" ||
		len(picked.SingleBank[0].Ranked) != 1 || len(picked.SingleBank[0].AvailableRows) != 0 {
		t.Fatalf("bank_rows after picking = %+v, want one selected Кофейни row", picked.SingleBank)
	}
	if len(ov.Flat) != 0 || len(picked.Flat) != 1 || picked.Flat[0].RawTitle != "Кофейни" || picked.Flat[0].Percent == nil {
		t.Fatalf("flat single_bank = %+v then %+v, want only the selected row", ov.Flat, picked.Flat)
	}

	// --- one category, two держателя: one row, both inside it ---
	var second struct {
		ID int64 `json:"id"`
	}
	owner.must("POST", "/api/v1/bank-clients", map[string]any{
		"bank_id": alfaID, "label": "Мама",
	}, &second, http.StatusCreated)
	var secondPeriod struct {
		ID int64 `json:"id"`
	}
	owner.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
		"bank_client_id": second.ID, "period_start": "2026-07-01", "period_end": "2026-07-31",
	}, &secondPeriod, http.StatusCreated)
	var secondOffer struct {
		ID int64 `json:"id"`
	}
	owner.must("POST", "/api/v1/cashback/category-offers", map[string]any{
		"offer_period_id": secondPeriod.ID, "raw_title": "Кофейни", "percent": "9", "bank_category_id": row.ID,
	}, &secondOffer, http.StatusCreated)
	owner.must("POST", "/api/v1/cashback/selections", map[string]any{
		"category_offer_id": secondOffer.ID, "selected_at": "2026-07-05T12:00:00Z",
	}, nil, http.StatusCreated)
	var grouped overviewJSON
	owner.must("GET", "/api/v1/cashback/overview?date=2026-07-15", nil, &grouped, http.StatusOK)
	if len(grouped.SingleBank) != 1 || len(grouped.SingleBank[0].Ranked) != 2 {
		t.Fatalf("bank_rows = %+v, want one row holding both держателя", grouped.SingleBank)
	}
	// The headline is the better rate, and the members carry their own
	// держатель — the row answers «чем платить» before it is expanded.
	if got := grouped.SingleBank[0].Ranked[0]; got.Percent == nil || *got.Percent != "9" || got.HolderLabel != "Мама" {
		t.Fatalf("headline = %+v, want Мама at 9%%", got)
	}

	// Renaming the catalog row moves the whole group: the offers keep their
	// own older raw_title, and grouping follows the row they cite.
	owner.must("PATCH", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", row.ID), map[string]any{
		"title": "Кофе с собой",
	}, nil, http.StatusOK)
	var renamed overviewJSON
	owner.must("GET", "/api/v1/cashback/overview?date=2026-07-15", nil, &renamed, http.StatusOK)
	if len(renamed.SingleBank) != 1 || renamed.SingleBank[0].Title != "Кофе с собой" || len(renamed.SingleBank[0].Ranked) != 2 {
		t.Fatalf("after rename bank_rows = %+v, want one «Кофе с собой» row with both rows", renamed.SingleBank)
	}

	// --- remapping: recorded menus follow the row, both ways ---
	type offersJSON struct {
		Offers []struct {
			ID                  int64  `json:"id"`
			CanonicalCategoryID *int64 `json:"canonical_category_id"`
		} `json:"offers"`
	}
	mappingOf := func(periodID, offerID int64) *int64 {
		t.Helper()
		var p offersJSON
		owner.must("GET", fmt.Sprintf("/api/v1/cashback/offer-periods/%d", periodID), nil, &p, http.StatusOK)
		for _, o := range p.Offers {
			if o.ID == offerID {
				return o.CanonicalCategoryID
			}
		}
		t.Fatalf("offer %d is not in period %d", offerID, periodID)
		return nil
	}
	remap := func(canonicalID *int64) {
		t.Helper()
		body := map[string]any{"title": "Кофе с собой"}
		if canonicalID != nil {
			body["canonical_category_id"] = *canonicalID
		}
		owner.must("PATCH", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", row.ID), body, nil, http.StatusOK)
	}
	remap(&restaurantsID)
	for _, o := range [][2]int64{{period.ID, offer.ID}, {secondPeriod.ID, secondOffer.ID}} {
		if got := mappingOf(o[0], o[1]); got == nil || *got != restaurantsID {
			t.Fatalf("offer %d after the remap: canonical %v, want %d", o[1], got, restaurantsID)
		}
	}
	var mapped overviewJSON
	owner.must("GET", "/api/v1/cashback/overview?date=2026-07-15", nil, &mapped, http.StatusOK)
	if len(mapped.SingleBank) != 0 {
		t.Fatalf("bank_rows after the remap = %+v, want it empty", mapped.SingleBank)
	}
	// A menu row mapped by hand to something else is not the row's copy.
	var otherCanonical int64
	for _, r := range catalog {
		if r.CanonicalCategoryID != nil && *r.CanonicalCategoryID != restaurantsID {
			otherCanonical = *r.CanonicalCategoryID
			break
		}
	}
	owner.must("PUT", fmt.Sprintf("/api/v1/cashback/category-offers/%d", secondOffer.ID), map[string]any{
		"raw_title": "Кофейни", "percent": "9", "bank_category_id": row.ID, "canonical_category_id": otherCanonical,
	}, nil, http.StatusOK)
	remap(nil)
	if got := mappingOf(period.ID, offer.ID); got != nil {
		t.Fatalf("offer after the mapping was cleared: canonical %d, want none", *got)
	}
	if got := mappingOf(secondPeriod.ID, secondOffer.ID); got == nil || *got != otherCanonical {
		t.Fatalf("hand-mapped offer: canonical %v, want %d kept", got, otherCanonical)
	}

	// --- deleting: refused while a menu cites the row, allowed otherwise ---
	if got := owner.do("DELETE", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", row.ID), nil, nil); got != http.StatusConflict {
		t.Fatalf("deleting a row two menus cite: %d, want 409", got)
	}
	owner.must("GET", catalogPath, nil, &catalog, http.StatusOK)
	if !slices.ContainsFunc(catalog, func(r catalogRow) bool { return r.ID == row.ID }) {
		t.Fatal("a refused delete removed the row anyway")
	}
	// The refusal is the owner's alone to see: for another account a cited
	// row is as absent as an uncited one, and so is a seeded row for anybody.
	if got := other.do("DELETE", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", row.ID), nil, nil); got != http.StatusNotFound {
		t.Fatalf("deleting another account's cited row: %d, want 404", got)
	}
	owner.must("POST", "/api/v1/cashback/category-offers", map[string]any{
		"offer_period_id": period.ID, "raw_title": "Из каталога", "percent": "5", "bank_category_id": seeded,
	}, nil, http.StatusCreated)
	if got := owner.do("DELETE", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", seeded), nil, nil); got != http.StatusNotFound {
		t.Fatalf("deleting a seeded row a menu cites: %d, want 404", got)
	}
	// The rows a menu cites are the ones history depends on; an unused row
	// is still the caller's to remove.
	owner.must("DELETE", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", blank.ID), nil, nil, http.StatusNoContent)
	owner.must("GET", catalogPath, nil, &catalog, http.StatusOK)
	if slices.ContainsFunc(catalog, func(r catalogRow) bool { return r.ID == blank.ID }) {
		t.Fatal("deleted row still in the catalog")
	}
	if got := owner.do("DELETE", fmt.Sprintf("/api/v1/cashback/bank-categories/%d", blank.ID), nil, nil); got != http.StatusNotFound {
		t.Fatalf("deleting the same row twice: %d, want 404", got)
	}
}
