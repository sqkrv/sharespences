-- The largest single purchase a bank counts for cashback.
--
-- Separate from cap_value: a cap bounds the cashback of a period, a ceiling
-- bounds the purchase itself. Banks differ in what happens above it. Some
-- count the part below and drop the rest, some drop the whole purchase, and a
-- published figure does not always come with that answer.
--
-- Null means the published terms name no ceiling. Values are reference data
-- written by the seed.

-- +goose Up
alter table program_tier
    add column purchase_ceiling       numeric check (purchase_ceiling > 0),
    add column purchase_ceiling_over  text check (purchase_ceiling_over in ('excess', 'whole', 'unstated')),
    add column purchase_ceiling_scope text check (purchase_ceiling_scope in ('all', 'all_purchases')),
    add constraint program_tier_purchase_ceiling_complete
        check (num_nonnulls(purchase_ceiling, purchase_ceiling_over, purchase_ceiling_scope) in (0, 3));

comment on column program_tier.purchase_ceiling is
    'the largest single purchase counted for cashback, in rubles; null = the terms name none';
comment on column program_tier.purchase_ceiling_over is
    'excess = only the part above it earns nothing; whole = a purchase of this amount or more earns nothing; unstated = the terms name the amount and not the consequence';
comment on column program_tier.purchase_ceiling_scope is
    'all = every rate of the program; all_purchases = only the rate paid on all purchases, not the picked categories';

-- +goose Down
alter table program_tier
    drop constraint program_tier_purchase_ceiling_complete,
    drop column purchase_ceiling_scope,
    drop column purchase_ceiling_over,
    drop column purchase_ceiling;
