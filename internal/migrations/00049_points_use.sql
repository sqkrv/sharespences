-- What a program's points can be spent on, and what one point is then worth.
--
-- The value belongs to the way the points are spent and not to the point: the
-- same balance can be worth 1 ₽ as a discount and half of that as money. A bank
-- can also tie one way's rate to a subscription or a balance; those are rows
-- with the same title, told apart by tariff. A single rate per program would be
-- wrong for most of the banks that pay points.
--
-- Standing terms only: an offer with an end date does not belong here.
--
-- The rows are reference data written by the seed. They are shown, never
-- computed with: points are not converted to rubles anywhere, and ranking does
-- not read this table. That is why conditions and limits are text.

-- +goose Up
create table points_use
(
    id             bigint generated always as identity primary key,
    program_id     bigint   not null references cashback_program (id),
    position       smallint not null,
    kind           text     not null check (kind in ('discount', 'rubles')),
    title          text     not null,
    tariff         text,
    rub_per_point  numeric  not null check (rub_per_point > 0),
    condition      text,
    minimum        text,
    spending_limit text,
    note           text,
    unique (program_id, position),
    unique nulls not distinct (program_id, title, tariff)
);

comment on column points_use.kind is
    'discount = points pay for a purchase; rubles = points become money on the account';
comment on column points_use.tariff is
    'who gets this rate, when one way has several; null = everyone';
comment on column points_use.rub_per_point is
    'what one point is worth this way, in rubles';

alter table cashback_program
    add column points_summary    text,
    add column points_expiry     text,
    add column points_rules_url  text check (points_rules_url like 'https://%'),
    add column points_checked_on date;

comment on column cashback_program.points_summary is
    'one line on what a point is worth; null for ruble programs';
comment on column cashback_program.points_expiry is
    'when unspent points are lost';
comment on column cashback_program.points_rules_url is
    'the bank''s own terms for its points';
comment on column cashback_program.points_checked_on is
    'when the points terms were last compared with the bank''s';

-- +goose Down
alter table cashback_program
    drop column points_checked_on,
    drop column points_rules_url,
    drop column points_expiry,
    drop column points_summary;
drop table points_use;
