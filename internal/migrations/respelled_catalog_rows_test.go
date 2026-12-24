// Migration test for 00041. A fresh database never has the old spellings, so
// only a staged one exercises the merge.
package migrations

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func TestUp00041MergesRespelledRows(t *testing.T) {
	ctx := context.Background()
	pool := newPG(ctx, t)

	sqlDB := stdlib.OpenDBFromPool(pool)
	defer func() { _ = sqlDB.Close() }()
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 39); err != nil {
		t.Fatalf("up to 39: %v", err)
	}

	// Альфа-Банк has both spellings, a menu on each and codes on the old one;
	// Ozon Банк has both, and the new one was imported since; СберБанк has the
	// old one alone; МКБ has the title as somebody's own row.
	if _, err := pool.Exec(ctx, `
		insert into bank (name) values ('Альфа-Банк'), ('СберБанк'), ('Ozon Банк'), ('МКБ');
		insert into "user" (username, email, display_name) values ('proba', 'proba@example.com', 'Проба');
		insert into mcc (code, name) values (5814, 'a'), (7298, 'b'), (742, 'c'), (5995, 'd') on conflict do nothing;
		insert into bank_category (bank_id, title)
		select b.id, v.title
		from (values ('Альфа-Банк', 'Спорт и красота у партнера'), ('Альфа-Банк', 'Спорт и красота у партнёра'),
		             ('СберБанк', 'ЖКХ в Сбербанк Онлайн'),
		             ('Ozon Банк', 'Ветклиники и зоомагазины'), ('Ozon Банк', 'Вет клиники и зоомагазины')) v (bank, title)
		         join bank b on b.name = v.bank;
		insert into bank_category (bank_id, title, is_custom, created_by)
		select b.id, 'МКБ Travel', true, u.id from bank b, "user" u where b.name = 'МКБ';
		insert into bank_category_mcc (bank_category_id, mcc_code)
		select bc.id, v.code
		from (values ('Спорт и красота у партнера', 7298), ('Ветклиники и зоомагазины', 742),
		             ('Вет клиники и зоомагазины', 5995)) v (title, code)
		         join bank_category bc on bc.title = v.title;
		insert into bank_client (user_id, bank_id) select u.id, b.id from "user" u, bank b;
		insert into offer_period (bank_client_id, period_start, period_end)
		select id, date '2026-12-01', date '2026-12-31' from bank_client;
		insert into category_offer (offer_period_id, raw_title, bank_category_id)
		select op.id, bc.title, bc.id
		from offer_period op
		         join bank_client cl on cl.id = op.bank_client_id
		         join bank_category bc on bc.bank_id = cl.bank_id;`); err != nil {
		t.Fatal(err)
	}

	if _, err := provider.UpTo(ctx, 41); err != nil {
		t.Fatalf("up to 41: %v", err)
	}

	got := map[string]string{}
	rows, err := pool.Query(ctx, `
		select bc.title,
		       (select count(*) from category_offer co where co.bank_category_id = bc.id)::text || ' menus, codes ' ||
		       coalesce((select string_agg(mcc_code::text, ',') from bank_category_mcc m where m.bank_category_id = bc.id), '-')
		from bank_category bc`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var title, state string
		if err := rows.Scan(&title, &state); err != nil {
			t.Fatal(err)
		}
		got[title] = state
	}
	want := map[string]string{
		"Спорт и красота у партнёра": "2 menus, codes 7298",
		"ЖКХ в СберБанк Онлайн":      "1 menus, codes -",
		"Вет клиники и зоомагазины":  "2 menus, codes 5995",
		"МКБ Travel": "1 menus, codes -",
	}
	for title, state := range want {
		if got[title] != state {
			t.Errorf("«%s»: %q, want %q", title, got[title], state)
		}
	}
	if len(got) != len(want) {
		t.Errorf("catalog = %v, want only the new spellings and the private row", got)
	}
}
