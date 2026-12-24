package seed

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/sqkrv/sharespences/internal/migrations"
)

// Retiring a title must not stop the seed when a recorded menu cites it: since
// 00039 the foreign key refuses the delete, and a failed seed keeps the new
// version from starting.
func TestRetiredCategoryCitedByAMenu(t *testing.T) {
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

	if err := migrations.Up(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := Run(ctx, pool); err != nil {
		t.Fatalf("first seed: %v", err)
	}

	// A database from before the titles were retired, with one of them in use.
	if _, err := pool.Exec(ctx, `
		with old as (
			insert into bank_category (bank_id, title)
			select id, title from bank, unnest(array ['Топливо в городе', 'Шоппинг в городе']) title
			where name = 'Т-Банк'
			returning id, bank_id, title
		), u as (
			insert into "user" (id, username, display_name, email)
			values (gen_random_uuid(), 'proba', 'Проба', 'proba@example.com') returning id
		), cl as (
			insert into bank_client (user_id, bank_id)
			select distinct u.id, old.bank_id from u, old returning id
		), op as (
			insert into offer_period (bank_client_id, period_start, period_end)
			select id, date '2026-12-01', date '2026-12-31' from cl returning id
		)
		insert into category_offer (offer_period_id, raw_title, bank_category_id, percent)
		select op.id, old.title, old.id, 5 from op, old where old.title = 'Топливо в городе'`); err != nil {
		t.Fatal(err)
	}

	for range 2 { // every deploy runs it again
		if err := Run(ctx, pool); err != nil {
			t.Fatalf("re-seed: %v", err)
		}
	}

	states := map[string]bool{}
	rows, err := pool.Query(ctx, `
		select bc.title, bc.active from bank_category bc join bank b on b.id = bc.bank_id
		where b.name = 'Т-Банк' and bc.title in ('Топливо в городе', 'Шоппинг в городе')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var title string
		var active bool
		if err := rows.Scan(&title, &active); err != nil {
			t.Fatal(err)
		}
		states[title] = active
	}
	if active, kept := states["Топливо в городе"]; !kept || active {
		t.Errorf("cited row: kept = %v, active = %v, want kept and inactive", kept, active)
	}
	if _, kept := states["Шоппинг в городе"]; kept {
		t.Error("unused row was not deleted")
	}
}
