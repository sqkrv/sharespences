-- Four seeded picker titles changed their spelling in the seed without a
-- migration (2026-09). The seed inserts by exact title, so a database from
-- before the change holds both spellings: the picker shows the category
-- twice, and mcc-import refuses the whole bank where the two read as the same
-- title («партнера»/«партнёра»).
--
-- An old row that is alone is renamed. Where the seed already added the new
-- spelling, everything that cites the old row moves over and the old row goes. Its MCC list is carried only into a row
-- without one: a list imported since is newer.
--
-- 00040 is left free on purpose; goose does not mind the gap.

-- +goose Up
-- +goose StatementBegin
do $$
declare
    r record;
begin
    for r in
        select o.id as old_id, n.id as new_id, v.new_title
        from (values ('Альфа-Банк', 'Спорт и красота у партнера', 'Спорт и красота у партнёра'),
                     ('СберБанк', 'ЖКХ в Сбербанк Онлайн', 'ЖКХ в СберБанк Онлайн'),
                     ('Ozon Банк', 'Ветклиники и зоомагазины', 'Вет клиники и зоомагазины'),
                     ('МКБ', 'МКБ Travel', 'МКБ Путешествия')) v (bank, old_title, new_title)
                 join bank b on b.name = v.bank
                 join bank_category o on o.bank_id = b.id and o.title = v.old_title
            and o.created_by is null and not o.is_custom
                 left join bank_category n on n.bank_id = b.id and n.title = v.new_title
            and n.created_by is null
        loop
            if r.new_id is null then
                update bank_category set title = r.new_title where id = r.old_id;
                continue;
            end if;
            update category_offer set bank_category_id = r.new_id where bank_category_id = r.old_id;
            update mcc_change set bank_category_id = r.new_id where bank_category_id = r.old_id;
            update bank_category_mcc
            set bank_category_id = r.new_id
            where bank_category_id = r.old_id
              and not exists (select from bank_category_mcc have where have.bank_category_id = r.new_id);
            delete from bank_category where id = r.old_id;
        end loop;
end
$$;
-- +goose StatementEnd

-- +goose Down
-- Nothing to restore: a merged row cannot be told apart, and the seed of the
-- version before this one already wrote the new spellings.
select 1;
