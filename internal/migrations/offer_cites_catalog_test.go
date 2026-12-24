// Migration test for 00039 (every menu row cites a catalog row). A fresh
// database has no menu rows, so the backfill only ever runs against existing
// data — which is what this builds: rows recorded without a catalog link.
package migrations

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestUp00039LinksEveryMenuRow(t *testing.T) {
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

	sqlDB := stdlib.OpenDBFromPool(pool)
	defer func() { _ = sqlDB.Close() }()
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 38); err != nil {
		t.Fatalf("up to 00038: %v", err)
	}

	// The catalog knows «Аптеки» (mapped) and «Альфа-Тревел» (deliberately
	// unmapped). The menu cites neither, and holds a title nobody recorded.
	if _, err := pool.Exec(ctx, `
		with b as (insert into bank (name) values ('ТестБанк') returning id),
		     u as (insert into "user" (username, display_name, email)
		           values ('aaa', 'A', 'a@example.com') returning id),
		     cc as (insert into canonical_category (slug, title_ru)
		            values ('test-pharmacy', 'Аптеки') returning id),
		     bc as (insert into bank_category (bank_id, title, canonical_category_id)
		            select b.id, 'Аптеки', cc.id from b, cc
		            union all
		            select b.id, 'Альфа-Тревел', null from b
		            union all
		            select b.id, '1% на всё', cc.id from b, cc),
		     pets as (insert into canonical_category (slug, title_ru)
		              values ('test-pets', 'Животные') returning id),
		     al as (insert into bank_category_alias (bank_id, raw_title, canonical_category_id, user_id)
		            select b.id, 'Котики', pets.id, null::uuid from b, pets
		            union all
		            select b.id, 'Пёсики', pets.id, u.id from b, pets, u),
		     cl as (insert into bank_client (user_id, bank_id) select u.id, b.id from u, b returning id),
		     op as (insert into offer_period (bank_client_id, period_start, period_end)
		            select id, '2026-07-01', '2026-07-31' from cl returning id)
		insert into category_offer (offer_period_id, raw_title)
		select op.id, t from op, unnest(array ['аптеки', 'Альфа-Тревел', 'Ёлки-палки', 'елки-палки',
			'1% на все', 'Aптеки', 'Котики', 'песики']) t`); err != nil {
		t.Fatalf("insert pre-00039 rows: %v", err)
	}

	// A title recorded twice, mapped only the second time.
	if _, err := pool.Exec(ctx, `
		insert into category_offer (offer_period_id, raw_title, canonical_category_id)
		select op.id, v.title, cc.id
		from offer_period op,
		     (values (1, 'Рыбки', null), (2, 'рыбки', 'test-pets')) v(n, title, slug)
		         left join canonical_category cc on cc.slug = v.slug
		order by v.n`); err != nil {
		t.Fatalf("insert a title mapped later: %v", err)
	}
	// Titles never had a length limit, while the catalog's unique index
	// refuses long values. These differ only past the point of any cut, and
	// the third repeats the first with other letter case and spacing. Hashes
	// rather than a repeated letter: the index compresses what it stores.
	var long strings.Builder
	for i := range 100 {
		fmt.Fprintf(&long, "%x ", sha256.Sum256([]byte{byte(i)}))
	}
	longA, longB := long.String()+"а", long.String()+"б"
	longA2 := strings.ToUpper(strings.ReplaceAll(longA, " ", "  "))
	for _, title := range []string{longA, longB, longA2} {
		if _, err := pool.Exec(ctx, `
			insert into category_offer (offer_period_id, raw_title)
			select id, $1 from offer_period`, title); err != nil {
			t.Fatalf("insert a long title: %v", err)
		}
	}

	if _, err := provider.UpTo(ctx, 39); err != nil {
		t.Fatalf("up to 00039: %v", err)
	}

	for _, want := range []struct {
		raw, catalog   string
		custom, mapped bool
	}{
		// Linked rows take the catalog's mapping too: without it the row
		// stays out of every category view while a new one is in them.
		{"аптеки", "Аптеки", false, true},
		{"Альфа-Тревел", "Альфа-Тревел", false, false},
		{"Ёлки-палки", "Ёлки-палки", true, false},
		{"елки-палки", "Ёлки-палки", true, false},
		// The fold is NormalizeTitle's: ё/е and a Latin «A» are no difference.
		{"1% на все", "1% на всё", false, true},
		{"Aптеки", "Аптеки", false, true},
		// A mapping already known for the title survives the move.
		{"Котики", "Котики", true, true},
		{"песики", "песики", true, true},
		{"Рыбки", "рыбки", true, true},
	} {
		var title string
		var custom, mapped bool
		if err := pool.QueryRow(ctx, `
			select bc.title, bc.is_custom, co.canonical_category_id is not null
			from category_offer co join bank_category bc on bc.id = co.bank_category_id
			where co.raw_title = $1`, want.raw).Scan(&title, &custom, &mapped); err != nil {
			t.Fatalf("%q: %v", want.raw, err)
		}
		if title != want.catalog || custom != want.custom || mapped != want.mapped {
			t.Errorf("%q → %q custom=%v mapped=%v, want %q custom=%v mapped=%v",
				want.raw, title, custom, mapped, want.catalog, want.custom, want.mapped)
		}
	}

	longRow := func(raw string) (id int64) {
		t.Helper()
		if err := pool.QueryRow(ctx, `
			select bank_category_id from category_offer where raw_title = $1`, raw).Scan(&id); err != nil {
			t.Fatalf("a long title was not kept as recorded: %v", err)
		}
		return id
	}
	if longRow(longA) == longRow(longB) {
		t.Error("two different long titles share a catalog row")
	}
	if longRow(longA) != longRow(longA2) {
		t.Error("one long title got two catalog rows")
	}

	if _, err := pool.Exec(ctx, `update category_offer set bank_category_id = null`); err == nil {
		t.Error("a menu row without a catalog row was accepted")
	}
	if _, err := pool.Exec(ctx, `delete from bank_category`); err == nil {
		t.Error("a catalog row that a menu cites was deleted")
	}
}
