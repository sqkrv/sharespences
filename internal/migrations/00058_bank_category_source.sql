-- The bank's own list behind a category's codes: when it was read and where it
-- is published. The import (internal/mcc/snapshot_import.go) writes a row for
-- every category a list names, also when the list changed no code: a list
-- checked again without changes is as fresh as one that brought some.
--
-- A category an import has not reached since this table exists has no row, and
-- the reader is told nothing rather than a guessed date.

-- +goose Up
create table bank_category_source
(
    bank_category_id bigint primary key references bank_category (id) on delete cascade,
    captured_on      date not null,
    url              text check (url ~ '^https?://')
);

comment on column bank_category_source.captured_on is
    'the day the list was read, not the day the bank issued it';
comment on column bank_category_source.url is
    'the published document; null when the list has no public address';

-- +goose Down
drop table bank_category_source;
