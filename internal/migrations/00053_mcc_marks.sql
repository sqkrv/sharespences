-- «Какой код был у тебя?» — what people say about the code of a точка or of a
-- chain.
--
-- A mark is one answer: this code, seen when paying this way. Which code a
-- точка shows first is computed from the marks (internal/mcc/marks.go) and is
-- never stored, so taking a mark back undoes everything it caused.
--
-- paid_with is not the payment_system enum: СБП is a way to pay with its own
-- code, and no card has it as its system.

-- +goose Up
create table mcc_mark
(
    id               uuid primary key     default uuidv7(),
    user_id          uuid        not null references "user" (id) on delete cascade,
    point_of_sale_id uuid references point_of_sale (id) on delete cascade,
    chain_id         bigint references chain (id) on delete cascade,
    mcc_code         smallint    not null references mcc (code),
    paid_with        text        not null check (paid_with in ('mir', 'visa', 'mastercard', 'sbp')),
    place            text check (place in ('offline', 'online')),
    marked_at        timestamptz not null default now(),
    marked_on        date        not null,
    hidden_at        timestamptz,
    check (num_nonnulls(point_of_sale_id, chain_id) = 1),
    check ((place is null) = (chain_id is null)),
    -- One answer a day about one thing: a second one corrects the first.
    unique nulls not distinct (user_id, point_of_sale_id, chain_id, place, paid_with, marked_on)
);
create index mcc_mark_point_idx on mcc_mark (point_of_sale_id) where point_of_sale_id is not null;
create index mcc_mark_chain_idx on mcc_mark (chain_id) where chain_id is not null;

comment on column mcc_mark.place is
    'where the purchase was made; asked for a chain only, a точка has its own type';
comment on column mcc_mark.marked_on is
    'the Moscow day of the mark; its author may take it back until the day ends';
comment on column mcc_mark.hidden_at is
    'set by a moderator: the mark is spam and counts for nobody';

-- An account whose marks a moderator stopped counting. The marks stay, so
-- taking the decision back brings them all back.
create table mcc_mark_mute
(
    user_id  uuid primary key references "user" (id) on delete cascade,
    muted_at timestamptz not null default now()
);

-- +goose Down
drop table mcc_mark_mute;
drop table mcc_mark;
