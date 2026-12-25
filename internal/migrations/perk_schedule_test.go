// Migration test for 00042: the limits come from the windows that are there,
// and nothing already recorded changes.
package migrations

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func TestUp00042ReadsLimitsFromWindows(t *testing.T) {
	ctx := context.Background()
	pool := newPG(ctx, t)
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer func() { _ = sqlDB.Close() }()
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 41); err != nil {
		t.Fatalf("up to 41: %v", err)
	}
	// Dates hang off the clock, as the backfill does.
	if _, err := pool.Exec(ctx, `
		insert into bank (name) values ('Альфа-Банк');
		insert into "user" (username, email, display_name) values ('proba', 'proba@example.com', 'Проба');
		insert into bank_client (user_id, bank_id) select u.id, b.id from "user" u, bank b;
		insert into perk (user_id, bank_client_id, name, unit)
		select cl.user_id, cl.id, v.name, 'поездка'
		from bank_client cl, (values ('both'), ('month only'), ('long gone'), ('odd length'), ('empty'), ('rerated'), ('withdrawn')) v (name);

		insert into perk_quota (perk_id, window_start, window_end, size)
		select p.id, date_trunc('year', now())::date, (date_trunc('year', now()) + interval '1 year')::date - 1, 15
		from perk p where p.name in ('both', 'rerated', 'withdrawn');
		insert into perk_quota (perk_id, parent_quota_id, window_start, window_end, size)
		select q.perk_id, q.id, q.window_start, (q.window_start + interval '1 month')::date - 1, 3
		from perk_quota q join perk p on p.id = q.perk_id where p.name = 'both';
		insert into perk_event (quota_id, kind, qty, event_date)
		select q.id, 'resize', 12, current_date from perk_quota q join perk p on p.id = q.perk_id where p.name = 'rerated';
		insert into perk_event (quota_id, kind, qty, event_date)
		select q.id, 'resize', 0, current_date from perk_quota q join perk p on p.id = q.perk_id where p.name = 'withdrawn';

		insert into perk_quota (perk_id, window_start, window_end, size)
		select p.id, d.s, (d.s + interval '1 month')::date - 1, 2
		from perk p, (select (date_trunc('month', now()) - interval '1 month' + interval '19 days')::date as s) d
		where p.name = 'month only';
		insert into perk_quota (perk_id, window_start, window_end, size)
		select p.id, date '2024-01-01', date '2024-12-31', 9 from perk p where p.name = 'long gone';
		insert into perk_quota (perk_id, window_start, window_end, size)
		select p.id, current_date - 40, current_date + 40, 9 from perk p where p.name = 'odd length';`); err != nil {
		t.Fatal(err)
	}
	dump := func() string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, `
			select (select string_agg(q::text, ';' order by q.id) from perk_quota q) || '|' ||
			       (select string_agg(e::text, ';' order by e.id) from perk_event e)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := dump()
	if _, err := provider.UpTo(ctx, 42); err != nil {
		t.Fatalf("up to 42: %v", err)
	}
	if dump() != before {
		t.Error("the migration changed recorded windows or events")
	}
	rows, err := pool.Query(ctx, `select name, concat_ws(' ', coalesce(month_limit::text, '-'), month_start_day,
		coalesce(year_limit::text, '-'), year_start_month, year_start_day) from perk`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := map[string]string{
		"both": "3 1 15 1 1", "month only": "2 20 - 1 1", "long gone": "- 1 - 1 1",
		"odd length": "- 1 - 1 1", "empty": "- 1 - 1 1", "rerated": "- 1 12 1 1", "withdrawn": "- 1 15 1 1",
	}
	n := 0
	for rows.Next() {
		var name, got string
		if err := rows.Scan(&name, &got); err != nil {
			t.Fatal(err)
		}
		n++
		if got != want[name] {
			t.Errorf("%s: %q, want %q", name, got, want[name])
		}
	}
	if n != len(want) {
		t.Errorf("%d perks, want %d", n, len(want))
	}
}
