// TestRankingE2E covers what the lookup screens recommend when the facts
// behind a rate are incomplete or overlap: a bank client with no tariff set,
// two catalog rows of one bank under one canonical, and base rates.
package e2e_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/sqkrv/sharespences/internal/db"
	"github.com/sqkrv/sharespences/internal/migrations"
	"github.com/sqkrv/sharespences/internal/seed"
	"github.com/sqkrv/sharespences/internal/server"
)

// startApp runs the seeded app on its own database for one test, with the
// config changed by configure.
func startApp(t *testing.T, configure ...func(*server.Config)) (*pgxpool.Pool, string) {
	t.Helper()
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
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(pg) })
	dsn, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.NewPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrations.Up(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := seed.Run(ctx, pool); err != nil {
		t.Fatal(err)
	}
	cfg := server.Config{Pool: pool, AttachmentsDir: t.TempDir(), InsecureCookie: true}
	for _, change := range configure {
		change(&cfg)
	}
	srv := httptest.NewServer(server.New(cfg))
	t.Cleanup(srv.Close)
	return pool, srv.URL
}

// wallet records menus for one account in July 2026, the tersest way the
// ranking cases below can state their facts.
type wallet struct {
	t *testing.T
	*client
	banks map[string]int32
}

func newWallet(t *testing.T, base, username string) *wallet {
	t.Helper()
	w := &wallet{t: t, client: newClient(t, base), banks: map[string]int32{}}
	w.must("POST", "/api/v1/auth/register", map[string]any{
		"username": username, "display_name": username, "email": username + "@example.com", "password": "secret-123",
	}, nil, http.StatusCreated)
	var banks []struct {
		ID   int32  `json:"id"`
		Name string `json:"name"`
	}
	w.must("GET", "/api/v1/banks", nil, &banks, http.StatusOK)
	for _, b := range banks {
		w.banks[b.Name] = b.ID
	}
	return w
}

type idJSON struct {
	ID int64 `json:"id"`
}

// month adds a client of the bank without a tariff and opens its July.
func (w *wallet) month(bank string) (periodID int64) {
	w.t.Helper()
	var cl, period idJSON
	w.must("POST", "/api/v1/bank-clients", map[string]any{"bank_id": w.banks[bank]}, &cl, http.StatusCreated)
	w.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
		"bank_client_id": cl.ID, "period_start": "2026-07-01", "period_end": "2026-07-31",
	}, &period, http.StatusCreated)
	return period.ID
}

// offer records one menu row by its seeded title, picked or not.
func (w *wallet) offer(periodID int64, bank, title, percent, kind string, picked bool) {
	w.t.Helper()
	var o idJSON
	w.must("POST", "/api/v1/cashback/category-offers", map[string]any{
		"offer_period_id": periodID, "raw_title": title, "percent": percent, "kind": kind,
		"bank_category_id": bankCatalogRow(w.t, w.client, w.banks[bank], title),
	}, &o, http.StatusCreated)
	if picked {
		w.must("POST", "/api/v1/cashback/selections", map[string]any{
			"category_offer_id": o.ID, "selected_at": "2026-07-02T12:00:00Z",
		}, nil, http.StatusCreated)
	}
}

type rankedJSON struct {
	BankName     string  `json:"bank_name"`
	RawTitle     string  `json:"raw_title"`
	Percent      *string `json:"percent"`
	CurrencyKind string  `json:"currency_kind"`
}

func (r rankedJSON) String() string {
	pct := "—"
	if r.Percent != nil {
		pct = *r.Percent
	}
	return fmt.Sprintf("%s «%s» %s%% %s", r.BankName, r.RawTitle, pct, r.CurrencyKind)
}

func TestRankingE2E(t *testing.T) {
	pool, base := startApp(t)
	ctx := context.Background()

	t.Run("a client without a tariff keeps its bank's currency", func(t *testing.T) {
		w := newWallet(t, base, "notariff")
		alfa, vtb := w.month("Альфа-Банк"), w.month("ВТБ")
		w.offer(alfa, "Альфа-Банк", "Продукты", "10", "regular", true)
		w.offer(vtb, "ВТБ", "Супермаркеты", "5", "regular", true)

		var lookup struct {
			Ranked []rankedJSON `json:"ranked"`
		}
		w.must("GET", "/api/v1/cashback/lookup?category=supermarkets&date=2026-07-15", nil, &lookup, http.StatusOK)
		if len(lookup.Ranked) != 2 || lookup.Ranked[0].BankName != "Альфа-Банк" || lookup.Ranked[0].CurrencyKind != "rub" {
			t.Fatalf("ranked = %v, want Альфа-Банк 10%% in rubles first", lookup.Ranked)
		}
		var ov struct {
			Clients []struct {
				BankName     string `json:"bank_name"`
				CurrencyKind string `json:"currency_kind"`
				MidPeriodAdd string `json:"mid_period_add"`
			} `json:"clients"`
		}
		w.must("GET", "/api/v1/cashback/overview?date=2026-07-15", nil, &ov, http.StatusOK)
		for _, c := range ov.Clients {
			if c.CurrencyKind != "rub" || c.MidPeriodAdd == "" {
				t.Fatalf("client card = %+v, want its bank's currency and rules", c)
			}
		}
	})

	t.Run("a neighbour category with its own code list does not answer for a code", func(t *testing.T) {
		w := newWallet(t, base, "neighbour")
		// Two catalog rows of one bank under one canonical, plus one the
		// bank publishes no codes for.
		link := func(title string, code int) {
			if _, err := pool.Exec(ctx, `
				insert into bank_category_mcc (bank_category_id, mcc_code)
				select id, $3 from bank_category where bank_id = $1 and title = $2 and created_by is null`,
				w.banks["ВТБ"], title, code); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := pool.Exec(ctx, `
			insert into bank_category (bank_id, title, canonical_category_id)
			select $1, t, (select id from canonical_category where slug = 'transport')
			from unnest(array ['Метро', 'Автобусы', 'Электрички']) t`, w.banks["ВТБ"]); err != nil {
			t.Fatal(err)
		}
		link("Метро", 4111)
		link("Автобусы", 4131)

		vtb := w.month("ВТБ")
		w.offer(vtb, "ВТБ", "Автобусы", "9", "regular", true)
		w.offer(vtb, "ВТБ", "Электрички", "4", "regular", true)
		var board struct {
			Ranked []rankedJSON `json:"ranked"`
		}
		w.must("GET", "/api/v1/cashback/mcc-board?code=4111&date=2026-07-15", nil, &board, http.StatusOK)
		if len(board.Ranked) != 1 || board.Ranked[0].RawTitle != "Электрички" {
			t.Fatalf("ranked for 4111 = %v, want only the row without a code list", board.Ranked)
		}
	})

	t.Run("a code added by hand does not narrow a private category", func(t *testing.T) {
		owner, friend := newWallet(t, base, "privowner"), newWallet(t, base, "privfriend")
		owner.must("POST", "/api/v1/friends/requests", map[string]any{"username": "privfriend"}, nil, http.StatusCreated)
		friend.must("POST", "/api/v1/friends/requests", map[string]any{"username": "privowner"}, nil, http.StatusCreated)
		var me struct {
			ID string `json:"id"`
		}
		friend.must("GET", "/api/v1/auth/me", nil, &me, http.StatusOK)
		now := time.Now().In(time.FixedZone("MSK", 3*60*60))
		first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		var id struct {
			ID int64 `json:"id"`
		}
		create := func(path string, body map[string]any) int64 {
			t.Helper()
			owner.must("POST", path, body, &id, http.StatusCreated)
			return id.ID
		}
		// 5812 is in the bank's own «Рестораны», which the private row maps to.
		var canonical, catalogRow int64
		if err := pool.QueryRow(ctx, `
			select bc.id, bc.canonical_category_id from bank_category bc join canonical_category cc on cc.id = bc.canonical_category_id
			where bc.bank_id = $1 and cc.slug = 'restaurants' and bc.active and bc.created_by is null limit 1`,
			owner.banks["МКБ"]).Scan(&catalogRow, &canonical); err != nil {
			t.Fatal(err)
		}
		link := func(category int64, code int) {
			t.Helper()
			if _, err := pool.Exec(ctx, `insert into bank_category_mcc (bank_category_id, mcc_code) values ($1, $2) on conflict do nothing`, category, code); err != nil {
				t.Fatal(err)
			}
		}
		link(catalogRow, 5812)
		client := create("/api/v1/bank-clients", map[string]any{"bank_id": owner.banks["МКБ"]})
		own := create("/api/v1/cashback/bank-categories", map[string]any{"bank_id": owner.banks["МКБ"], "title": "Любимые кафе", "canonical_category_id": canonical})
		period := create("/api/v1/cashback/offer-periods", map[string]any{
			"bank_client_id": client, "period_start": first.Format("2006-01-02"), "period_end": first.AddDate(0, 1, -1).Format("2006-01-02")})
		offer := create("/api/v1/cashback/category-offers", map[string]any{"offer_period_id": period, "raw_title": "Любимые кафе", "bank_category_id": own, "percent": "15"})
		create("/api/v1/cashback/selections", map[string]any{"category_offer_id": offer})
		owner.must("PUT", "/api/v1/friends/sharing", map[string]any{"bank_client_id": client, "friend_user_id": me.ID, "shared": true}, nil, http.StatusNoContent)

		sees := func(w *wallet, code string) bool {
			var board struct {
				Ranked []rankedJSON `json:"ranked"`
			}
			w.must("GET", "/api/v1/cashback/mcc-board?code="+code, nil, &board, http.StatusOK)
			return slices.ContainsFunc(board.Ranked, func(r rankedJSON) bool { return r.RawTitle == "Любимые кафе" })
		}
		if !sees(owner, "5812") || !sees(friend, "5812") {
			t.Fatal("5812 does not find the private category through its mapping")
		}
		link(own, 5814)
		if !sees(owner, "5812") || !sees(friend, "5812") || !sees(owner, "5814") {
			t.Fatalf("after adding 5814: owner 5812 %v, friend 5812 %v, owner 5814 %v — want all", sees(owner, "5812"), sees(friend, "5812"), sees(owner, "5814"))
		}
	})

	t.Run("a rate on all purchases answers whatever its kind", func(t *testing.T) {
		w := newWallet(t, base, "baserate")
		alfa, vtb := w.month("Альфа-Банк"), w.month("ВТБ")
		// Titles without a canonical in the seed would not do: the base row
		// is found by «all-purchases» alone.
		all := func(bank string) string {
			var title string
			if err := pool.QueryRow(ctx, `
				select bc.title from bank_category bc join canonical_category cc on cc.id = bc.canonical_category_id
				where bc.bank_id = $1 and cc.slug = 'all-purchases' and bc.active limit 1`, w.banks[bank]).Scan(&title); err != nil {
				t.Fatalf("%s has no all-purchases row: %v", bank, err)
			}
			return title
		}
		w.offer(alfa, "Альфа-Банк", all("Альфа-Банк"), "5", "super", true)
		w.offer(vtb, "ВТБ", all("ВТБ"), "1", "regular", true)
		// On the menu, not picked: the base rate is what pays today.
		w.offer(alfa, "Альфа-Банк", "Продукты", "7", "regular", false)
		if _, err := pool.Exec(ctx, `
			insert into bank_category_mcc (bank_category_id, mcc_code)
			select id, 5411 from bank_category where bank_id = $1 and title = 'Продукты' and created_by is null
			on conflict do nothing`, w.banks["Альфа-Банк"]); err != nil {
			t.Fatal(err)
		}

		var ov struct {
			Base *struct {
				Best rankedJSON `json:"best"`
			} `json:"base"`
		}
		w.must("GET", "/api/v1/cashback/overview?date=2026-07-15", nil, &ov, http.StatusOK)
		if ov.Base == nil || ov.Base.Best.BankName != "Альфа-Банк" {
			t.Fatalf("feed base = %+v, want the granted 5%%", ov.Base)
		}
		var board struct {
			Available []rankedJSON `json:"available"`
			Base      []rankedJSON `json:"base"`
		}
		w.must("GET", "/api/v1/cashback/mcc-board?code=5411&date=2026-07-15", nil, &board, http.StatusOK)
		if len(board.Available) != 1 || !slices.ContainsFunc(board.Base, func(r rankedJSON) bool { return r.BankName == "Альфа-Банк" }) {
			t.Fatalf("5411: available %v, base %v — want the 5%% that already pays beside the pickable 7%%", board.Available, board.Base)
		}
	})

	t.Run("the feed keeps the picked card in front and lists the pickable ones", func(t *testing.T) {
		w := newWallet(t, base, "pickable")
		w.offer(w.month("Альфа-Банк"), "Альфа-Банк", "Такси", "3", "regular", true)
		w.offer(w.month("ВТБ"), "ВТБ", "Такси", "10", "regular", false)
		var ov struct {
			Categories []struct {
				Slug      string       `json:"slug"`
				Best      *rankedJSON  `json:"best"`
				Available *rankedJSON  `json:"available"`
				Pickable  []rankedJSON `json:"pickable"`
			} `json:"categories"`
		}
		w.must("GET", "/api/v1/cashback/overview?date=2026-07-15", nil, &ov, http.StatusOK)
		if len(ov.Categories) != 1 {
			t.Fatalf("categories = %+v, want taxi alone", ov.Categories)
		}
		g := ov.Categories[0]
		if g.Best == nil || g.Best.BankName != "Альфа-Банк" || g.Available != nil {
			t.Fatalf("feed row = %v / %v, want the picked 3%% and no dashed row", g.Best, g.Available)
		}
		if len(g.Pickable) != 1 || g.Pickable[0].BankName != "ВТБ" {
			t.Fatalf("pickable = %v, want ВТБ 10%%", g.Pickable)
		}
	})

	t.Run("a granted спец leaves the base rate standing", func(t *testing.T) {
		w := newWallet(t, base, "specbase")
		vtb := w.month("ВТБ")
		var title string
		if err := pool.QueryRow(ctx, `
			select bc.title from bank_category bc join canonical_category cc on cc.id = bc.canonical_category_id
			where bc.bank_id = $1 and cc.slug = 'all-purchases' and bc.active limit 1`, w.banks["ВТБ"]).Scan(&title); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `
			insert into bank_category_mcc (bank_category_id, mcc_code)
			select id, 4121 from bank_category where bank_id = $1 and title = 'Такси' and created_by is null
			on conflict do nothing`, w.banks["ВТБ"]); err != nil {
			t.Fatal(err)
		}
		w.offer(vtb, "ВТБ", title, "1", "regular", true)
		w.offer(vtb, "ВТБ", "Такси", "20", "special", true)
		var board struct {
			Base []rankedJSON `json:"base"`
		}
		w.must("GET", "/api/v1/cashback/mcc-board?code=4121&date=2026-07-15", nil, &board, http.StatusOK)
		if len(board.Base) != 1 {
			t.Fatalf("base for 4121 = %v, want the 1%% that pays when the спец's condition is not met", board.Base)
		}
	})

	t.Run("the current month's feed lists the offers that work today", func(t *testing.T) {
		w := newWallet(t, base, "partnerdates")
		w.month("Альфа-Банк")
		// The feed asks for a month by its 15th, whatever today is.
		today := time.Now().In(time.FixedZone("MSK", 3*60*60))
		sample := today.Format("2006-01") + "-15"
		day := func(offset int) string { return today.AddDate(0, 0, offset).Format("2006-01-02") }
		for title, dates := range map[string][2]string{
			"Кончилось": {day(-60), day(-1)},
			"Действует": {day(0), day(60)},
			"Впереди":   {day(1), day(60)},
		} {
			w.must("POST", "/api/v1/cashback/partner-offers", map[string]any{
				"bank_id": w.banks["Альфа-Банк"], "merchant_title": title, "percent": "10",
				"currency_kind": "rub", "valid_from": dates[0], "valid_to": dates[1],
			}, nil, http.StatusCreated)
		}
		var ov struct {
			Partners []rankedJSON `json:"partners"`
		}
		w.must("GET", "/api/v1/cashback/overview?date="+sample, nil, &ov, http.StatusOK)
		if len(ov.Partners) != 1 || ov.Partners[0].RawTitle != "Действует" {
			t.Fatalf("partners = %v, want only the one valid today", ov.Partners)
		}
	})
}
