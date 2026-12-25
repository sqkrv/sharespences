-- Perk limits by bank and service level, so the form can be filled from a row
-- instead of typed in.
--
-- The rows are reference data loaded per deployment by `perk-tariffs-import`,
-- like the merchant base: a fresh install has none, and the form then stays
-- manual. Picking a row copies its numbers into the perk and keeps no link, so
-- a later import never changes a perk that already exists. That is also why an
-- import can replace a bank's rows wholesale.
--
-- `month_shared` is a fact about the bank and is the same on all its rows: the
-- monthly allowance is one count for every service, while each service keeps a
-- yearly cap of its own. It is read live, so it also covers perks typed in by
-- hand.

-- +goose Up
create table perk_tariff
(
    id               bigint generated always as identity primary key,
    bank_id          integer not null references bank (id),
    level            text    not null, -- the bank's service level or package
    condition        text,             -- what puts a client on this row; null = the level alone
    name             text    not null,
    month_limit      integer check (month_limit > 0),
    month_start_day  integer not null default 1 check (month_start_day between 1 and 28),
    year_limit       integer check (year_limit > 0),
    year_start_month integer not null default 1 check (year_start_month between 1 and 12),
    year_start_day   integer not null default 1 check (year_start_day between 1 and 28),
    note             text,
    month_shared     boolean not null default false,
    check (month_limit is not null or year_limit is not null),
    unique nulls not distinct (bank_id, level, condition, name)
);

-- +goose Down
drop table perk_tariff;
