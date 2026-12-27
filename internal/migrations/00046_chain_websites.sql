-- The sites of a chain: the first is the one to show, the rest are other
-- addresses a link to the same shop may carry (an old name, a second domain).
-- Reviewed data like the rest of a chain, imported with it.

-- +goose Up
alter table chain
    add column websites text[] not null default '{}';

-- +goose Down
alter table chain
    drop column websites;
