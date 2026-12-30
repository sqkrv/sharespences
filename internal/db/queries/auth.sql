-- name: CreateUser :one
insert into "user" (username, display_name, email, password_hash)
values ($1, $2, $3, $4)
returning *;

-- name: GetUserByEmail :one
select *
from "user"
where email = $1;

-- name: ListUsersCreatedAt :many
select id, created_at
from "user"
where id = any (sqlc.arg(ids)::uuid[]);

-- name: GetUserByID :one
select *
from "user"
where id = $1;

-- name: TakenIdentity :one
select exists (select 1 from "user" u where u.username = sqlc.arg(username)) as username_taken,
       exists (select 1 from "user" u where u.email = sqlc.arg(email))       as email_taken;

-- The account holder edits their own display name. The username is
-- deliberately not writable: friend search and the sidecar's role commands
-- both address a user by it, so a freed handle would be claimable by somebody
-- else.
-- name: UpdateUserDisplayName :one
update "user"
set display_name = $2
where id = $1
returning *;

-- name: UpdateUserEmail :one
update "user"
set email = $2
where id = $1
returning *;

-- name: UpdateUserPassword :exec
update "user"
set password_hash = $2
where id = $1;

-- Ends every browser sign-in of the account. scs keeps the user id as plain
-- text inside the encoded session, and has no column for it.
-- name: DeleteUserSessions :exec
delete from sessions
where position(convert_to(sqlc.arg(user_id)::uuid::text, 'UTF8') in data) > 0;
