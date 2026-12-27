// Covers what a fresh database never reaches: 00050 over a database whose
// СберБанк tiers carry the earlier names and have clients and perk usage on
// them, followed by the seed. A mismatch between the migration's names and the
// seed's would leave those clients on rows that nothing refreshes.
package seed

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/sqkrv/sharespences/internal/migrations"
)

func TestSberPremiumTiersKeepTheirClients(t *testing.T) {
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
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.FS)
	if err != nil {
		t.Fatal(err)
	}

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	up := func() {
		t.Helper()
		if _, err := provider.Up(ctx); err != nil {
			t.Fatalf("up: %v", err)
		}
	}
	reseed := func() {
		t.Helper()
		if err := Run(ctx, pool); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	// A seeded database taken back to the earlier names, without the closed
	// package: 00050's Down leaves that row alone.
	up()
	reseed()
	const closed = "СберПервый (старый пакет)"
	exec(`delete from program_tier where name = $1`, closed)
	if _, err := provider.DownTo(ctx, 49); err != nil {
		t.Fatalf("down: %v", err)
	}

	// One client per earlier name; ids are read back, never assumed.
	renames := map[string]string{
		"СберПремьер": "СберПремьер, уровни 1–3",
		"Премиальное обслуживание, уровень 4":    "СберПервый, уровень 4",
		"Премиальное обслуживание, уровни 5 и 6": "СберПервый 5, Private Banking 6",
	}
	exec(`insert into "user" (username, email, display_name, password_hash)
	      values ('tiertester', 'tier@example.com', 'Tier Tester', 'x')`)
	tierIDs := map[string]int64{}
	for old := range renames {
		var id int64
		if err := pool.QueryRow(ctx, `select id from program_tier where name = $1`, old).Scan(&id); err != nil {
			t.Fatalf("no tier «%s» after the Down: %v", old, err)
		}
		tierIDs[old] = id
		exec(`insert into bank_client (user_id, bank_id, label, program_tier_id)
		      select u.id, b.id, $1, $2 from "user" u, bank b
		      where u.username = 'tiertester' and b.name = 'СберБанк'`, old, id)
	}
	exec(`insert into perk (user_id, bank_client_id, name, unit)
	      select user_id, id, 'Бизнес-залы', 'проход' from bank_client where label = 'СберПремьер'`)
	exec(`insert into perk_quota (perk_id, window_start, window_end, size)
	      select id, '2026-12-01', '2026-12-31', 6 from perk`)
	exec(`insert into perk_event (quota_id, kind, qty, event_date)
	      select id, 'use', 2, '2026-12-10' from perk_quota`)

	var tiers int
	count := func(sql string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const sberTiers = `select count(*) from program_tier pt
		join cashback_program cp on cp.id = pt.program_id
		join bank b on b.id = cp.bank_id where b.name = 'СберБанк'`
	tiers = count(sberTiers)

	check := func(step string, want func(old string) string, wantTiers int) {
		t.Helper()
		for old, id := range tierIDs {
			var gotID int64
			var gotName string
			if err := pool.QueryRow(ctx, `
				select pt.id, pt.name from bank_client bc
				         join program_tier pt on pt.id = bc.program_tier_id
				where bc.label = $1`, old).Scan(&gotID, &gotName); err != nil {
				t.Fatalf("%s: client «%s» lost its tier: %v", step, old, err)
			}
			if gotID != id || gotName != want(old) {
				t.Errorf("%s: client «%s» on tier %d «%s», want %d «%s»", step, old, gotID, gotName, id, want(old))
			}
		}
		if n := count(sberTiers); n != wantTiers {
			t.Errorf("%s: %d СберБанк tiers, want %d", step, n, wantTiers)
		}
		if n := count(`select coalesce(sum(e.qty), 0) from perk_event e
			join perk_quota q on q.id = e.quota_id
			join perk p on p.id = q.perk_id
			join bank_client bc on bc.id = p.bank_client_id
			where bc.label = 'СберПремьер' and q.size = 6`); n != 2 {
			t.Errorf("%s: %d perk uses, want 2", step, n)
		}
	}
	renamed := func(old string) string { return renames[old] }
	earlier := func(old string) string { return old }

	up()
	check("up", renamed, tiers)
	reseed()
	check("seed", renamed, tiers+1)
	reseed()
	check("second seed", renamed, tiers+1)

	ceilingOf := func(name string) string {
		t.Helper()
		var v string
		if err := pool.QueryRow(ctx, `select coalesce(purchase_ceiling::text, '') from program_tier where name = $1`,
			name).Scan(&v); err != nil {
			t.Fatalf("ceiling of «%s»: %v", name, err)
		}
		return v
	}
	if got := ceilingOf("СберПремьер, уровни 1–3"); got != "100000" {
		t.Errorf("levels 1–3 ceiling = %q, want 100000", got)
	}
	for _, name := range []string{closed, "СберПервый, уровень 4", "СберПервый 5, Private Banking 6"} {
		if got := ceilingOf(name); got != "" {
			t.Errorf("«%s» ceiling = %q, want none", name, got)
		}
	}

	// A client moved onto the closed package keeps it through Down and Up.
	exec(`insert into bank_client (user_id, bank_id, label, program_tier_id)
	      select u.id, b.id, 'старый', pt.id from "user" u, bank b, program_tier pt
	      where u.username = 'tiertester' and b.name = 'СберБанк' and pt.name = $1`, closed)
	onClosed := func(step string) {
		t.Helper()
		if n := count(`select count(*) from bank_client bc join program_tier pt on pt.id = bc.program_tier_id
			where bc.label = 'старый' and pt.name = $1`, closed); n != 1 {
			t.Errorf("%s: the client of the closed package lost it", step)
		}
	}
	if _, err := provider.DownTo(ctx, 49); err != nil {
		t.Fatalf("second down: %v", err)
	}
	check("down", earlier, tiers+1)
	onClosed("down")
	up()
	reseed()
	check("up again", renamed, tiers+1)
	onClosed("up again")
}
