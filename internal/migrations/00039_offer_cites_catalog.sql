-- Every recorded menu row cites a catalog row (2026-09-09).
--
-- Until now a row could be typed freely, so one bank category had two ways
-- to exist: a bank_category row, or whatever string sat in category_offer's
-- box. The consequences were quiet — a free-typed row with no canonical is
-- invisible to the MCC boards (they resolve through bank_category_mcc or a
-- canonical, and such a row has neither), and CB-01.e had to group by title
-- because a row with no catalog id has no id to group by.
--
-- Backfill order matters: link to what the catalog already knows first, so
-- the pass below only invents rows for titles nobody has recorded as a
-- category. offer_norm is NormalizeTitle in SQL — NFC, lower case, ё→е,
-- Latin homoglyphs to Cyrillic, collapsed whitespace — and has to stay as
-- strong as it was on this date: a title the app treats as known but this
-- file does not would become a private row that shadows the seeded one.
--
-- The FK becomes ON DELETE RESTRICT: with the column NOT NULL, SET NULL
-- could not fire anyway, and the service answers the refusal in Russian
-- before Postgres has to.

-- +goose Up
-- +goose StatementBegin
create or replace function pg_temp.offer_norm(t text) returns text as $$
select btrim(regexp_replace(
        translate(lower(normalize(t, NFC)), 'ёabcehkmoptxy', 'еавсенкмортху'),
        '[\s\u00a0]+', ' ', 'g'));
$$ language sql immutable;
-- +goose StatementEnd

-- The catalog's unique index rejects values over 2704 bytes, and titles had
-- no length limit: a longer one is cut, with a hash of the whole so that two
-- titles sharing a beginning stay two rows. raw_title is left as recorded.
-- +goose StatementBegin
create or replace function pg_temp.offer_title(t text) returns text as $$
select case
           when octet_length(c) <= 2000 then c
           else left(c, 400) || '… ' || md5(pg_temp.offer_norm(t))
           end
from btrim(regexp_replace(normalize(t, NFC), '[\s\u00a0]+', ' ', 'g')) c;
$$ language sql immutable;
-- +goose StatementEnd

-- 1. Link the rows the catalog already covers. A seeded row and the owner's
--    own custom row may both carry the title (the unique key spans the
--    owner); prefer the one with a mapping, then the owner's — it is the one
--    their picker shows first.
update category_offer co
set bank_category_id = m.id
from (select distinct on (op.id, co2.id) co2.id as offer_id, bc.id
      from category_offer co2
               join offer_period op on op.id = co2.offer_period_id
               join bank_client cl on cl.id = op.bank_client_id
               join bank_category bc on bc.bank_id = cl.bank_id
          and (bc.created_by is null or bc.created_by = cl.user_id)
          and pg_temp.offer_norm(bc.title) = pg_temp.offer_norm(co2.raw_title)
      where co2.bank_category_id is null
      order by op.id, co2.id, (bc.canonical_category_id is null), bc.created_by nulls last, bc.id) m
where co.id = m.offer_id;

-- 2. Invent a private row for every title left, one per (owner, bank,
--    normalized title). The mapping carries over from any row with that
--    title, else from the alias list: the catalog row is found first from
--    now on, so a mapping left behind there would never be suggested again.
insert into bank_category (bank_id, title, canonical_category_id, kind, is_custom, created_by)
select distinct on (cl.user_id, cl.bank_id, pg_temp.offer_norm(co.raw_title))
    cl.bank_id,
    pg_temp.offer_title(co.raw_title),
    coalesce(co.canonical_category_id,
             (select a.canonical_category_id
              from bank_category_alias a
              where a.bank_id = cl.bank_id
                and (a.user_id is null or a.user_id = cl.user_id)
                and pg_temp.offer_norm(a.raw_title) = pg_temp.offer_norm(co.raw_title)
              order by a.user_id nulls last, a.raw_title
              limit 1)),
    'regular',
    true,
    cl.user_id
from category_offer co
         join offer_period op on op.id = co.offer_period_id
         join bank_client cl on cl.id = op.bank_client_id
where co.bank_category_id is null
order by cl.user_id, cl.bank_id, pg_temp.offer_norm(co.raw_title), (co.canonical_category_id is null), co.id;

-- 3. Link them.
update category_offer co
set bank_category_id = bc.id
from offer_period op,
     bank_client cl,
     bank_category bc
where co.bank_category_id is null
  and op.id = co.offer_period_id
  and cl.id = op.bank_client_id
  and bc.bank_id = cl.bank_id
  and bc.created_by = cl.user_id
  and pg_temp.offer_norm(bc.title) = pg_temp.offer_norm(pg_temp.offer_title(co.raw_title));

-- 4. Inherit the catalog's canonical, as 00015 did for the rows of its day:
--    every read path keys on the offer's own canonical_category_id, so a row
--    linked above but left unmapped would stay out of «Категории» and the
--    category lookup while the same title entered today is in both.
update category_offer co
set canonical_category_id = bc.canonical_category_id
from bank_category bc
where bc.id = co.bank_category_id
  and co.canonical_category_id is null
  and bc.canonical_category_id is not null;

alter table category_offer
    alter column bank_category_id set not null;

alter table category_offer
    drop constraint category_offer_bank_category_id_fkey;
alter table category_offer
    add constraint category_offer_bank_category_id_fkey
        foreign key (bank_category_id) references bank_category (id) on delete restrict;

-- +goose Down
-- Lossy, like 00007 and 00016: the links and mappings this made cannot be
-- told apart from the ones a user picked, and the invented catalog rows stay. Only the
-- constraints come back.
alter table category_offer
    drop constraint category_offer_bank_category_id_fkey;
alter table category_offer
    add constraint category_offer_bank_category_id_fkey
        foreign key (bank_category_id) references bank_category (id) on delete set null;
alter table category_offer
    alter column bank_category_id drop not null;
