// Migration test for 00039 (every menu row cites a catalog row). A fresh
// database has no menu rows, so the backfill only ever runs against existing
// data — which is what this builds: rows recorded without a catalog link.
package migrations

import (
	"context"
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
		            select b.id, 'Альфа-Тревел', null from b),
		     cl as (insert into bank_client (user_id, bank_id) select u.id, b.id from u, b returning id),
		     op as (insert into offer_period (bank_client_id, period_start, period_end)
		            select id, '2026-07-01', '2026-07-31' from cl returning id)
		insert into category_offer (offer_period_id, raw_title)
		select op.id, t from op, unnest(array ['аптеки', 'Альфа-Тревел', 'Ёлки-палки', 'елки-палки']) t`); err != nil {
		t.Fatalf("insert pre-00039 rows: %v", err)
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

	if _, err := pool.Exec(ctx, `update category_offer set bank_category_id = null`); err == nil {
		t.Error("a menu row without a catalog row was accepted")
	}
	if _, err := pool.Exec(ctx, `delete from bank_category`); err == nil {
		t.Error("a catalog row that a menu cites was deleted")
	}
}
