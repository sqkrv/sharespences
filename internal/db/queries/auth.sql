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

-- The account holder edits their own display name and sign-in email. The
-- username is deliberately not writable: friend search and the sidecar's
-- role commands both address a user by it, so a freed handle would be
-- claimable by somebody else.
-- name: UpdateUserProfile :one
update "user"
set display_name = $2,
    email        = $3
where id = $1
returning *;

-- name: UpdateUserPassword :exec
update "user"
set password_hash = $2
where id = $1;
