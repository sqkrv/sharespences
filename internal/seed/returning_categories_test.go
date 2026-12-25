package seed

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/sqkrv/sharespences/internal/migrations"
)

// A title the seed starts to ship may already be on the database: hidden by an
// earlier seed that had retired it, or typed by an account as its own row.
func TestSharedTitleArrives(t *testing.T) {
	ctx := context.Background()
	pg, err := postgres.Run(ctx, "postgis/postgis:18-3.6",
		postgres.WithDatabase("sharespences"),
		postgres.WithUsername("sharespences"),
		postgres.WithPassword("sharespences"),
		postgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Skipf("no Docker: %v", err)
	}
	defer func() { _ = testcontainers.TerminateContainer(pg) }()

	dsn, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(sql string, args ...any) (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	seed := func() {
		t.Helper()
		if err := Run(ctx, pool); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	if err := migrations.Up(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	seed()

	exec(`insert into "user" (id, username, display_name, email)
	      values (gen_random_uuid(), 'proba', 'Проба', 'proba@example.com')`)

	// own adds an account's row with one menu line citing it, both mapped to
	// slug (empty = unmapped).
	own := func(bank, title, slug, emoji string) {
		t.Helper()
		exec(`
			with cat as (
				insert into bank_category (bank_id, title, canonical_category_id, emoji, is_custom, created_by)
				select b.id, $2, (select id from canonical_category where slug = nullif($3, '')), nullif($4, ''), true, u.id
				from bank b, "user" u where b.name = $1
				returning id, bank_id, title, canonical_category_id, created_by
			), cl as (
				insert into bank_client (user_id, bank_id) select created_by, bank_id from cat returning id
			), op as (
				insert into offer_period (bank_client_id, period_start, period_end)
				select id, date '2026-12-01', date '2026-12-31' from cl returning id
			)
			insert into category_offer (offer_period_id, raw_title, bank_category_id, canonical_category_id, percent)
			select op.id, cat.title, cat.id, cat.canonical_category_id, 5 from op, cat`, bank, title, slug, emoji)
	}
	// drop takes a shared title out, as on a database from before it shipped.
	drop := func(bank, title string) {
		t.Helper()
		exec(`delete from bank_category bc using bank b
		      where b.id = bc.bank_id and b.name = $1 and bc.title = $2 and bc.created_by is null`, bank, title)
	}
	const cites = `
		select count(*) from category_offer co
		         join bank_category bc on bc.id = co.bank_category_id
		         join bank b on b.id = bc.bank_id
		where b.name = $1 and co.raw_title = $2 and (bc.created_by is null) = $3`

	// Hidden by an earlier seed; and another row switched off by hand.
	exec(`update bank_category bc set active = false from bank b
	      where b.id = bc.bank_id and bc.created_by is null
	        and (b.name, bc.title) in (('Альфа-Банк', 'Супермаркеты'), ('Альфа-Банк', 'Продукты'))`)
	own("Альфа-Банк", "супермаркеты", "supermarkets", "")

	drop("Т-Банк", "Медицина")
	own("Т-Банк", "Медицина", "", "")
	drop("УБРиР", "Медицина")
	own("УБРиР", "Медицина", "pharmacies", "")
	drop("Совкомбанк", "Медицина")
	own("Совкомбанк", "Медицина", "medicine", "🦷")
	drop("ВТБ", "Вайлдберриз")
	own("ВТБ", "Wildberries", "", "")

	seed()

	active := func(title string) int {
		return count(`select count(*) from bank_category bc join bank b on b.id = bc.bank_id
			where b.name = 'Альфа-Банк' and bc.title = $1 and bc.created_by is null and bc.active`, title)
	}
	if active("Супермаркеты") != 1 {
		t.Error("a title that is back in the catalog stayed hidden")
	}
	if active("Продукты") != 0 {
		t.Error("a row switched off by hand was switched on")
	}

	for _, c := range []struct {
		bank, raw string
		merged    bool
		why       string
	}{
		{"Альфа-Банк", "супермаркеты", true, "same title and mapping"},
		{"Т-Банк", "Медицина", true, "own row without a mapping"},
		{"УБРиР", "Медицина", false, "own row mapped to something else"},
		{"Совкомбанк", "Медицина", false, "own row with its own icon"},
		{"ВТБ", "Wildberries", true, "the shared title in its other spelling"},
	} {
		if n := count(cites, c.bank, c.raw, c.merged); n != 1 {
			t.Errorf("%s (%s): menu cites the shared row = %v, want %v", c.bank, c.why, !c.merged, c.merged)
		}
		left := count(`select count(*) from bank_category bc join bank b on b.id = bc.bank_id
			where b.name = $1 and bc.title = $2 and bc.created_by is not null`, c.bank, c.raw)
		if (left == 0) != c.merged {
			t.Errorf("%s (%s): own rows left = %d", c.bank, c.why, left)
		}
	}
	if n := count(`select count(*) from category_offer co
		         join bank_category bc on bc.id = co.bank_category_id
		         join bank b on b.id = bc.bank_id
		where b.name = 'Т-Банк' and co.canonical_category_id = bc.canonical_category_id`); n != 1 {
		t.Error("an unmapped menu line did not take the shared row's mapping")
	}

	// A row added later beside a shared one is the account's own choice.
	own("Ozon Банк", "супермаркеты", "supermarkets", "")
	seed()
	if n := count(cites, "Ozon Банк", "супермаркеты", false); n != 1 {
		t.Error("an own row added after the shared title was merged on a later seed")
	}
}
