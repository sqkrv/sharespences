-- Points or rubles, chosen by the client for each month.
--
-- cashback_program.currency_kind stays the currency of a month nobody has
-- chosen one for. Banks without the choice keep a single currency, and their
-- months never carry one of their own. A granted row (kind super or special) is
-- outside the choice and always pays in the program's currency.

-- +goose Up
alter table cashback_program
    add column currency_choice boolean not null default false;
comment on column cashback_program.currency_choice is
    'the client chooses points or rubles for every month; currency_kind is what a month without a choice counts in';

alter table offer_period
    add column currency_kind cashback_currency_kind;
comment on column offer_period.currency_kind is
    'the currency chosen for this month; null = the program''s own';

-- +goose Down
alter table offer_period
    drop column currency_kind;
alter table cashback_program
    drop column currency_choice;
