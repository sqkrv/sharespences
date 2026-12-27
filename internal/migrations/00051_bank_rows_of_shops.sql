-- What a bank's own row pays for, when that is neither a code nor a general
-- category: one shop («Дикси»), or a service of the bank («Альфа-Тревел»).
-- Neither gets codes: other shops charge under the same ones.

-- +goose Up

-- Reviewed data, imported with the chains. limited = only some of the shop's
-- purchases count (delivery, the bank's own app), so the row is no answer to
-- «чем платить» in the shop as such; note says which.
create table chain_bank_category
(
    chain_id         bigint  not null references chain (id) on delete cascade,
    bank_category_id bigint  not null references bank_category (id) on delete cascade,
    limited          boolean not null default false,
    note             text check (note <> ''),
    primary key (chain_id, bank_category_id),
    check (not limited or note is not null)
);
create index chain_bank_category_row_idx on chain_bank_category (bank_category_id);

-- The general categories a bank's service sells: its row pays there only when
-- the purchase goes through the service, so it is shown beside the answer and
-- never as one. Seeded.
create table bank_service
(
    bank_category_id      bigint not null references bank_category (id) on delete cascade,
    canonical_category_id bigint not null references canonical_category (id) on delete cascade,
    primary key (bank_category_id, canonical_category_id)
);
create index bank_service_canonical_idx on bank_service (canonical_category_id);

-- +goose Down
drop table bank_service;
drop table chain_bank_category;
