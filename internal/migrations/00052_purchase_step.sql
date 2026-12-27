-- How a bank rounds one purchase.
--
-- Many banks pay for every full 100 ₽: 190 ₽ counts as 100 ₽, and 99 ₽ earns
-- nothing. Others count the exact amount and round the cashback instead. Both
-- are rules of the program, so they live there, with the exceptions next to
-- what they are tied to: a tariff, or a category such as public transport.
--
-- Null means the published terms name no rounding. Values are reference data
-- written by the seed.

-- +goose Up
alter table cashback_program
    add column purchase_step   integer check (purchase_step > 0),
    add column reward_rounding text check (reward_rounding in ('down', 'nearest'));

alter table program_tier
    add column exact_amount boolean not null default false;

alter table bank_category
    add column exact_amount text check (exact_amount in ('category', 'codes'));

comment on column cashback_program.purchase_step is
    'only full steps of this many rubles are counted, per purchase; null = the exact amount';
comment on column cashback_program.reward_rounding is
    'how the cashback of one purchase becomes a whole number; null = the terms do not say, or it stays exact';
comment on column program_tier.exact_amount is
    'the program''s purchase_step does not apply to this tariff';
comment on column bank_category.exact_amount is
    'the program''s purchase_step does not apply: category = while this category pays; codes = to its codes whichever rate of the bank pays';

-- +goose Down
alter table bank_category
    drop column exact_amount;
alter table program_tier
    drop column exact_amount;
alter table cashback_program
    drop column reward_rounding,
    drop column purchase_step;
