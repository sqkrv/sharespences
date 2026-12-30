-- Letters are counted and then recorded, so two requests at once must not both
-- see room for one. The lock is for all addresses because one of the limits is.
-- name: LockEmailCodes :exec
select pg_advisory_xact_lock(hashtext('email_code'));

-- name: ListLettersTo :many
select s.at::timestamptz
from email_code c
cross join lateral unnest(c.sent_at) as s(at)
where c.email = sqlc.arg(email)
  and s.at > sqlc.arg(since)::timestamptz
order by 1;

-- name: CountLetters :one
select count(*)
from email_code c
cross join lateral unnest(c.sent_at) as s(at)
where s.at >= sqlc.arg(since)::timestamptz;

-- name: CreateEmailCode :one
insert into email_code (purpose, email, user_id, code_hash, created_at, expires_at, sent_at,
                        username, display_name, password_hash)
values (sqlc.arg(purpose), sqlc.arg(email), sqlc.narg(user_id), sqlc.arg(code_hash),
        sqlc.arg(now)::timestamptz, sqlc.arg(expires_at), array[sqlc.arg(now)::timestamptz],
        sqlc.narg(username), sqlc.narg(display_name), sqlc.narg(password_hash))
returning *;

-- name: DeleteEmailCode :exec
delete from email_code
where id = $1;

-- name: GetOpenEmailCode :one
select *
from email_code
where id = $1
  and closed_at is null;

-- name: AddLetter :exec
update email_code
set sent_at = sent_at || sqlc.arg(at)::timestamptz
where id = sqlc.arg(id);

-- name: RemoveLetter :exec
update email_code
set sent_at = array_remove(sent_at, sqlc.arg(at)::timestamptz)
where id = sqlc.arg(id);

-- name: ReplaceEmailCode :exec
update email_code
set code_hash  = sqlc.arg(code_hash),
    expires_at = sqlc.arg(expires_at),
    attempts   = 0
where id = sqlc.arg(id);

-- The attempt is counted before the code is compared, so parallel guesses
-- cannot all slip in under the limit.
-- name: CountEmailCodeAttempt :one
update email_code
set attempts = attempts + 1
where id = sqlc.arg(id)
  and closed_at is null
  and attempts < sqlc.arg(max_attempts)::smallint
returning *;

-- name: CloseEmailCode :execrows
update email_code
set closed_at     = sqlc.arg(at)::timestamptz,
    username      = null,
    display_name  = null,
    password_hash = null
where id = sqlc.arg(id)
  and closed_at is null;

-- name: CloseUserEmailCodes :exec
update email_code
set closed_at = sqlc.arg(at)::timestamptz
where user_id = sqlc.arg(user_id)::uuid
  and closed_at is null;

-- name: DeleteOldEmailCodes :exec
delete from email_code
where created_at < sqlc.arg(before);
