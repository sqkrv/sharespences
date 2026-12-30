-- The smallest purchase a menu row pays for («от 1 000 ₽»).
--
-- partner_offer already has the same column. Unlike cap_value it bounds the
-- purchase and not the cashback, so a row may carry both.

-- +goose Up
alter table category_offer
    add column min_amount numeric check (min_amount > 0);
comment on column category_offer.min_amount is
    'the smallest purchase the row pays for, in rubles; a smaller one earns nothing; null = the bank names none';

-- +goose Down
alter table category_offer
    drop column min_amount;
