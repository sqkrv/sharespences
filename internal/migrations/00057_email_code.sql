-- Codes sent by email: one row is one unfinished step — a registration, a
-- password reset or a change of address — from the first letter to the right
-- code.
--
-- A registration waits here with its fields, so an account appears only with
-- a confirmed address, and nobody holds a login or an address without one.
--
-- sent_at has every letter of the step. The limits on letters count these, so
-- a finished step keeps its row, without the registration fields, until the
-- hourly cleanup.

-- +goose Up
create table email_code
(
    id            uuid primary key     default uuidv7(),
    purpose       text        not null check (purpose in ('registration', 'password', 'address')),
    email         text        not null check (email = lower(email)),
    user_id       uuid references "user" (id) on delete cascade,
    code_hash     text        not null,
    attempts      smallint    not null default 0,
    created_at    timestamptz not null,
    expires_at    timestamptz not null,
    sent_at       timestamptz[] not null,
    closed_at     timestamptz,
    username      text,
    display_name  text,
    password_hash text,
    check ((purpose = 'registration') = (user_id is null)),
    check (purpose <> 'registration' or closed_at is not null
        or num_nulls(username, display_name, password_hash) = 0)
);
create index email_code_email_idx on email_code (email);
create index email_code_user_idx on email_code (user_id) where user_id is not null;

comment on column email_code.closed_at is
    'the code was used, or the step was cancelled by a change of the account';

-- +goose Down
drop table email_code;
