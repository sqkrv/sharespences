-- Chains: one shop brand with the codes it is known to charge under. A
-- point_of_sale row is one place; a chain is what a person looks for. The
-- codes are reviewed data, not computed from the points: a chain charges
-- under several codes at once, and which one applies depends on the card's
-- payment system or on whether the purchase is made in the shop or online.
--
-- The chains themselves are data and are imported at runtime
-- (`sharespences import-chains`); a fresh install has none.

-- +goose Up

-- The spelling of a shop name with everything that does not tell two shops
-- apart removed: case, ё, quotes, brackets, a trailing .ru, punctuation.
-- Immutable, because a generated column and its index are built on it.
create function shop_name_key(name text) returns text
    language sql immutable strict parallel safe
    return btrim(regexp_replace(
            regexp_replace(
                    regexp_replace(translate(lower(name), 'ё', 'е'), '\([^)]*\)|["«»“”''`!]', ' ', 'g'),
                    '\.(ru|рф|com)\M', '', 'g'),
            '[^a-zа-я0-9&+]+', ' ', 'g'));

create table chain
(
    id           bigint primary key generated always as identity,
    name         text        not null unique,
    kind         text        not null,
    -- null = the code is settled; few = under five recent records;
    -- changing = enough records, and they disagree.
    confidence   text check (confidence in ('few', 'changing')),
    recent_count integer     not null default 0,
    last_seen    date,
    updated_at   timestamptz not null default now()
);

-- The chain's own mark. Apart from chain, so that reading chains does not read
-- the pictures; the version is part of the address, and a client may keep the
-- picture for as long as the address stays the same.
create table chain_logo
(
    chain_id bigint primary key references chain (id) on delete cascade,
    image    bytea not null,
    version  text  not null generated always as (left(md5(image), 8)) stored
);

-- A point belongs to a chain when its whole name is one of these spellings,
-- never because the name contains one: «Звёздный» is not «Звёздный Дом».
create table chain_spelling
(
    spelling text primary key check (spelling <> '' and spelling = shop_name_key(spelling)),
    chain_id bigint not null references chain (id) on delete cascade
);
create index chain_spelling_chain_idx on chain_spelling (chain_id);

-- place, payment_system and payment_method are what the code depends on; all
-- null = the code applies whatever the purchase looks like. shown_first
-- separates the codes a payment is expected to get from the ones merely met.
create table chain_code
(
    chain_id       bigint   not null references chain (id) on delete cascade,
    position       smallint not null,
    mcc_code       smallint not null references mcc (code),
    shown_first    boolean  not null,
    place          text check (place in ('offline', 'online', 'app', 'pickup')),
    payment_system payment_system,
    payment_method text check (payment_method in ('sbp', 'yandex_pay')),
    note           text,
    recent_count   integer  not null default 0,
    primary key (chain_id, position)
);

alter table point_of_sale
    add column name_key text generated always as (shop_name_key(name)) stored;
create index point_of_sale_name_key_idx on point_of_sale (name_key);

-- е and ё are one letter to the search. The queries compare the lower-cased,
-- folded text, and the index expression has to match theirs literally, or the
-- planner falls back to a full scan.
drop index idx_point_of_sale_name_trgm;
drop index idx_point_of_sale_merchant_title_trgm;
create index idx_point_of_sale_name_folded_trgm
    on point_of_sale using gin (translate(lower(name), 'ё', 'е') gin_trgm_ops);
create index idx_point_of_sale_merchant_title_folded_trgm
    on point_of_sale using gin (translate(lower(merchant_title), 'ё', 'е') gin_trgm_ops);

-- +goose Down
drop index idx_point_of_sale_merchant_title_folded_trgm;
drop index idx_point_of_sale_name_folded_trgm;
create index idx_point_of_sale_name_trgm
    on point_of_sale using gin (name gin_trgm_ops);
create index idx_point_of_sale_merchant_title_trgm
    on point_of_sale using gin (merchant_title gin_trgm_ops);
drop index point_of_sale_name_key_idx;
alter table point_of_sale
    drop column name_key;
drop table chain_code;
drop table chain_logo;
drop table chain_spelling;
drop table chain;
drop function shop_name_key(text);
