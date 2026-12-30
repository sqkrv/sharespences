-- Which banks look past an ecosystem's code.
--
-- Codes 3990–3999 say whose service it is and not what it sells. Some banks
-- list them in their categories. Others count the code of the purchase itself,
-- which the shop's bank sends along with the ecosystem's one: their categories
-- never name 3990–3999, and they pay there all the same.
--
-- A rule of the program, written by the seed.

-- +goose Up
alter table cashback_program
    add column ecosystem_own_code boolean not null default false;

comment on column cashback_program.ecosystem_own_code is
    'codes 3990–3999 do not count, the purchase''s own code does; false = the bank''s categories list 3990–3999, or the terms do not say';

-- +goose Down
alter table cashback_program
    drop column ecosystem_own_code;
