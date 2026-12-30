-- MCC module queries. Seam note: joins to bank / bank_category /
-- canonical_category are the module's read-only reference reads (same seam
-- practice as cashback.sql); no other module touches mcc /
-- bank_category_mcc / mcc_change. Seed writes via pool.Exec (seed.go
-- precedent).

-- name: GetMCC :one
select code, name, description
from mcc
where code = $1;

-- name: SearchMCC :many
select code, name, description
from mcc
where case
          when sqlc.arg(is_numeric)::bool
              then lpad(code::text, 4, '0') like sqlc.arg(query)::text || '%'
          else name ilike '%' || sqlc.arg(query)::text || '%'
    end
order by code
limit sqlc.arg(max_rows);

-- name: ResolveMCC :many
select b.id     as bank_id,
       b.name   as bank_name,
       b.color_hex,
       bc.id    as bank_category_id,
       bc.title,
       bc.kind,
       bc.emoji as bank_emoji,
       cc.emoji as canonical_emoji,
       cc.id    as canonical_category_id,
       cc.slug  as canonical_slug,
       cc.title_ru as canonical_title,
       bcm.note
from bank_category_mcc bcm
         join bank_category bc on bc.id = bcm.bank_category_id
         join bank b on b.id = bc.bank_id
         left join canonical_category cc on cc.id = bc.canonical_category_id
where bcm.mcc_code = sqlc.arg(mcc_code)
  and bc.active
  and (bc.created_by is null or bc.created_by = sqlc.arg(user_id)::uuid)
order by b.name, bc.title;

-- Active rows only, like ResolveMCC above: a switched-off row resolves no
-- code, so for a menu row citing it the list might as well not exist. A user's
-- own category has no bank document behind it: a code added to it by hand is
-- one more answer, not the whole list.
-- name: ListCategoriesWithCodes :many
select distinct bcm.bank_category_id
from bank_category_mcc bcm
         join bank_category bc on bc.id = bcm.bank_category_id
where bc.active
  and bc.created_by is null;

-- name: ListCategoryCodes :many
-- One category's codes with the condition the bank puts on each.
select bcm.mcc_code, m.name, coalesce(bcm.note, '')::text as note
from bank_category_mcc bcm
         join mcc m on m.code = bcm.mcc_code
where bcm.bank_category_id = $1
order by bcm.mcc_code;

-- name: GetCategorySource :one
-- When and where the bank's list for the category was read (00058).
select captured_on, coalesce(url, '')::text as url
from bank_category_source
where bank_category_id = $1;

-- name: ListCategoryShops :many
-- The chains the category names: it pays there under any code.
select c.id, c.name, r.limited, coalesce(r.note, '')::text as note
from chain_bank_category r
         join chain c on c.id = r.chain_id
where r.bank_category_id = $1
order by c.name;

-- name: SearchMerchants :many
-- Pending user submissions are visible to their author only (5e): the общий
-- каталог serves approved rows. Rejected rows are invisible to everyone,
-- the author included (roles-moderation invariant 3).
-- Every word of the query must appear somewhere in the row, in any order:
-- «доставка яндекс» and «яндекс доставка» are the same question. The words
-- arrive already folded (lower case, ё as е) and wrapped in %…%; the columns
-- are folded by the indexed expression (00043).
--
-- total_rows rides along as a window count over the whole match set: the
-- caller pages with offset, and «яндекс» matches 500+ rows — without the
-- count the list would silently end at the page size, which is exactly the
-- bug this replaced (a row found by «яндекс доставка» was missing from
-- «яндекс», buried past row 20 by the confirmations order).
select id,
       name,
       merchant_title,
       mcc_code,
       coalesce(type::text, '')::text as pos_type,
       address,
       confirmations,
       user_confirmations,
       last_confirmed_at,
       status,
       origin::text as origin,
       count(*) over ()::bigint as total_rows
from point_of_sale
where mcc_code is not null -- a merchant row without an MCC answers nothing here
  and (status = 'approved' or (author_user_id = sqlc.arg(user_id)::uuid and status = 'pending'))
  -- Point-of-sale type filter: empty means «any». The same merchant is often
  -- a different MCC at the till than in its app, so «где я плачу» is a real
  -- question the base can answer.
  and (sqlc.arg(pos_type)::text = '' or coalesce(type::text, '') = sqlc.arg(pos_type)::text)
  -- The first word, per column and without coalesce, is the clause the two
  -- gin_trgm_ops indexes can serve: a BitmapOr over name/merchant_title
  -- instead of a 62k-row scan (11 ms vs 115 ms on the live base). It is
  -- implied by the ALL below, so it changes no result — only the plan.
  and (translate(lower(name), 'ё', 'е') like sqlc.arg(head)::text
    or translate(lower(merchant_title), 'ё', 'е') like sqlc.arg(head)::text)
  -- Every word, against the two fields joined. Matching the concatenation is
  -- the same as matching either column, because the words come from a
  -- whitespace split: a spaceless pattern cannot straddle the joining space.
  and translate(lower(name || ' ' || coalesce(merchant_title, '')), 'ё', 'е') like all (sqlc.arg(patterns)::text[])
-- id last: offset paging needs a total order, or a row can repeat or vanish
-- between pages when confirmations tie (they tie constantly — most rows sit
-- at 0).
order by confirmations desc nulls last, last_confirmed_at desc nulls last, name, id
limit sqlc.arg(max_rows) offset sqlc.arg(skip_rows);

-- name: SearchShops :many
-- The merchant search with one row per chain: a chain is hundreds of points,
-- and listing them buries every other answer. Points of no known chain stay
-- rows of their own.
--
-- Chains come before points, so that a client can show them apart and paging
-- never brings one in below. A chain answers when its name holds every word
-- or one of its spellings starts with them. Only when no chain does, one may
-- answer by the middle of a spelling («… через Яндекс Пэй» is no answer to
-- «яндекс») or by the выписка string of its points, of which a tenth must
-- match: one odd point does not put a big chain into somebody else's search.
-- Words that lead to more than five chains by their spellings alone («магазин»,
-- «аптека») name none of them, and those chains are left out.
-- The start of a site's address finds its chain too («5ka», «vprok.r»), beside
-- whatever the words find.
-- The author's pending point stays a row of its own until it is approved.
with matched as (
    select p.id, p.name, p.last_confirmed_at, coalesce(p.confirmations, 0) as confirmations, sp.chain_id
    from point_of_sale p
             left join chain_spelling sp on sp.spelling = p.name_key and p.status = 'approved'
    where p.mcc_code is not null
      and (p.status = 'approved' or (p.author_user_id = sqlc.arg(user_id)::uuid and p.status = 'pending'))
      and (sqlc.arg(pos_type)::text = '' or coalesce(p.type::text, '') = sqlc.arg(pos_type)::text)
      and (translate(lower(p.name), 'ё', 'е') like sqlc.arg(head)::text
        or translate(lower(p.merchant_title), 'ё', 'е') like sqlc.arg(head)::text)
      and translate(lower(p.name || ' ' || coalesce(p.merchant_title, '')), 'ё', 'е') like all (sqlc.arg(patterns)::text[])
),
words as (
    select array_agg('%' || w || '%') as patterns
    from unnest(string_to_array(shop_name_key(sqlc.arg(query)::text), ' ')) w
),
named as (
    select c.id,
           c.name,
           c.recent_count,
           case
               when exists(select from chain_spelling s
                           where s.chain_id = c.id and s.spelling = shop_name_key(sqlc.arg(query)::text)) then 0
               when shop_name_key(c.name) like shop_name_key(sqlc.arg(query)::text) || '%' then 1
               when shop_name_key(c.name) like all (words.patterns) then 2
               when exists(select from chain_spelling s
                           where s.chain_id = c.id and s.spelling like shop_name_key(sqlc.arg(query)::text) || '%') then 2
               when exists(select from chain_spelling s
                           where s.chain_id = c.id and s.spelling like all (words.patterns)) then 3
               end as tier,
           sqlc.arg(site)::text <> '' and exists(select from unnest(c.websites) w
                                                 where w like sqlc.arg(site)::text || '%') as by_site
    from chain c, words
    where words.patterns is not null
      and (sqlc.arg(pos_type)::text = '' or exists(
            select from chain_spelling s join point_of_sale p on p.name_key = s.spelling
            where s.chain_id = c.id and p.status = 'approved' and p.type::text = sqlc.arg(pos_type)::text))
),
chains as (
    select c.id as chain_id, c.name, coalesce(case when n.by_site then least(n.tier, 2) else n.tier end, 3) as tier,
           coalesce(n.by_site or n.tier < 2 or shop_name_key(c.name) like all ((select patterns from words)::text[]), false) as by_name,
           case when n.by_site or n.tier < 3 then c.recent_count else coalesce(m.confirmations, 0) end as weight,
           m.last_confirmed_at
    from chain c
             left join named n on n.id = c.id
             left join (select chain_id, max(confirmations) as confirmations, max(last_confirmed_at) as last_confirmed_at
                        from matched m where chain_id is not null group by chain_id
                        having count(*) * 10 >= (select count(*) from chain_spelling s
                                                     join point_of_sale p on p.name_key = s.spelling
                                                 where s.chain_id = m.chain_id and p.status = 'approved')) m on m.chain_id = c.id
    where n.by_site
       or n.tier < 3
       or (n.tier is not null or m.chain_id is not null) and not exists(select from named where tier < 3)
),
found as (
    select chain_id, null::uuid as point_id, name, tier, weight, last_confirmed_at
    from chains
    where by_name or (select count(*) from chains where not by_name) <= 5
    union all
    select null, id, name, 3, confirmations, last_confirmed_at
    from matched
    where chain_id is null
)
select coalesce(chain_id, 0)::bigint as chain_id,
       coalesce(point_id, '00000000-0000-0000-0000-000000000000')::uuid as point_id,
       count(*) over ()::bigint as total_rows
from found
order by chain_id is null, tier, weight desc, last_confirmed_at desc nulls last, name, chain_id, point_id
limit sqlc.arg(max_rows) offset sqlc.arg(skip_rows);

-- name: ListPointsByID :many
-- The points of one page of SearchShops, which has applied the visibility rule.
select id, name, merchant_title, mcc_code, coalesce(type::text, '')::text as pos_type, address,
       confirmations, user_confirmations, last_confirmed_at, status, origin::text as origin
from point_of_sale
where id = any (sqlc.arg(ids)::uuid[]);

-- name: ListChainsByID :many
select c.id, c.name, c.kind, coalesce(c.confidence, '')::text as confidence, c.recent_count, c.last_seen, c.websites,
       (select count(*) from chain_spelling s join point_of_sale p on p.name_key = s.spelling
        where s.chain_id = c.id and p.status = 'approved' and p.mcc_code is not null)::bigint as points,
       coalesce(l.version, '')::text as logo_version,
       array(select s.spelling from chain_spelling s where s.chain_id = c.id)::text[] as spellings
from chain c
         left join chain_logo l on l.chain_id = c.id
where c.id = any (sqlc.arg(ids)::bigint[]);

-- name: ListChainBankRows :many
-- The rows banks have for a chain by name.
select chain_id, bank_category_id, limited, coalesce(note, '')::text as note
from chain_bank_category
where chain_id = any (sqlc.arg(ids)::bigint[]);

-- name: ListChainExcludedBanks :many
-- The banks whose terms name the chain among the shops they pay nothing in.
select distinct cs.chain_id, b.name as bank_name
from bank_exclusion e
         join chain_spelling cs on cs.spelling = shop_name_key(e.value)
         join bank b on b.id = e.bank_id
where e.kind = 'descriptor'
  and cs.chain_id = any (sqlc.arg(ids)::bigint[]);

-- name: FindChainByHost :one
-- The chain whose site the host is, or lies under; of a site and its
-- subdomain («yandex.ru», «eda.yandex.ru») the longer one decides.
select c.id
from chain c, unnest(c.websites) as site
where site = sqlc.arg(host)::text or sqlc.arg(host)::text like '%.' || site
order by length(site) desc
limit 1;

-- name: ListChainIDsByCode :many
-- Chains expected to charge under the code, the best evidenced first.
select cc.chain_id
from chain_code cc
         join chain c on c.id = cc.chain_id
where cc.mcc_code = sqlc.arg(code) and cc.shown_first
group by cc.chain_id, c.name
order by max(cc.recent_count) desc, c.name;

-- name: GetChainLogo :one
select image from chain_logo where chain_id = $1;

-- name: ListChainCodes :many
select cc.chain_id, cc.mcc_code, m.name as mcc_name, cc.shown_first,
       coalesce(cc.place, '')::text as place,
       coalesce(cc.payment_system::text, '')::text as payment_system,
       coalesce(cc.payment_method, '')::text as payment_method,
       cc.note, cc.recent_count
from chain_code cc
         join mcc m on m.code = cc.mcc_code
where cc.chain_id = any (sqlc.arg(ids)::bigint[])
order by cc.chain_id, cc.position;

-- name: ListChainPoints :many
-- One chain's places, freshest first; the words narrow them by address, name
-- or выписка string.
select p.id, p.name, p.merchant_title, p.mcc_code, coalesce(p.type::text, '')::text as pos_type, p.address,
       p.confirmations, p.user_confirmations, p.last_confirmed_at, p.status, p.origin::text as origin,
       count(*) over ()::bigint as total_rows
from chain_spelling s
         join point_of_sale p on p.name_key = s.spelling
where s.chain_id = sqlc.arg(chain_id)
  and p.status = 'approved'
  and p.mcc_code is not null
  and translate(lower(concat_ws(' ', p.name, p.merchant_title, p.address)), 'ё', 'е') like all (sqlc.arg(patterns)::text[])
order by greatest(p.last_confirmed_at, p.created_at) desc, p.id
limit sqlc.arg(max_rows) offset sqlc.arg(skip_rows);

-- name: ListMerchantsByCode :many
-- «Точки с кодом NNNN» (13a): the known points carrying a code,
-- confirmations first — the search's visibility rule applies.
select id,
       name,
       merchant_title,
       mcc_code,
       coalesce(type::text, '')::text as pos_type,
       address,
       confirmations,
       user_confirmations,
       last_confirmed_at,
       status,
       origin::text as origin
from point_of_sale
where mcc_code = sqlc.arg(mcc_code)
  and (status = 'approved' or (author_user_id = sqlc.arg(user_id)::uuid and status = 'pending'))
order by confirmations desc nulls last, name, id
limit sqlc.arg(max_rows);

-- name: GetPointOfSale :one
-- The «О точке» card (8b): one row by id — approved, or the caller's own
-- pending submission (the same visibility rule the search applies).
select id,
       name,
       merchant_title,
       mcc_code,
       coalesce(type::text, '')::text as pos_type,
       address,
       confirmations,
       user_confirmations,
       last_confirmed_at,
       status,
       origin::text as origin,
       coalesce(payment_system::text, '')::text as payment_system,
       created_at,
       comment,
       sp.chain_id
from point_of_sale
left join chain_spelling sp on sp.spelling = point_of_sale.name_key
where id = $1
  and (status = 'approved' or (author_user_id = sqlc.arg(user_id)::uuid and status = 'pending'))
  -- Point-of-sale type filter: empty means «any». The same merchant is often
  -- a different MCC at the till than in its app, so «где я плачу» is a real
  -- question the base can answer.
  and (sqlc.arg(pos_type)::text = '' or coalesce(type::text, '') = sqlc.arg(pos_type)::text);

-- name: FindSimilarPointsOfSale :many
-- The 5e duplicate net: same MCC and either name contains the other —
-- «Хлебник» must catch a new «Пекарня Хлебник» before a copy is created.
-- Two records that name different payment systems are not copies: the code may
-- hold for one card and not for the other. One that names none can still be.
select id, name, merchant_title, mcc_code, coalesce(payment_system::text, '')::text as payment_system
from point_of_sale
where mcc_code = sqlc.arg(mcc_code)
  and (status = 'approved' or (author_user_id = sqlc.arg(user_id)::uuid and status = 'pending'))
  -- Point-of-sale type filter: empty means «any». The same merchant is often
  -- a different MCC at the till than in its app, so «где я плачу» is a real
  -- question the base can answer.
  and (sqlc.arg(pos_type)::text = '' or coalesce(type::text, '') = sqlc.arg(pos_type)::text)
  and (translate(lower(name), 'ё', 'е') like '%' || translate(lower(sqlc.arg(name)::text), 'ё', 'е') || '%'
    or translate(lower(sqlc.arg(name)::text), 'ё', 'е') like '%' || translate(lower(name), 'ё', 'е') || '%')
  and (sqlc.arg(payment_system)::text = '' or payment_system is null or payment_system::text = sqlc.arg(payment_system)::text)
order by confirmations desc nulls last, name
limit 3;

-- name: CreateUserPointOfSale :one
insert into point_of_sale (name, merchant_title, mcc_code, type, address, payment_system, comment, status, author_user_id, origin)
values ($1, $2, $3, $4, $5, $6, $7, 'pending', $8, 'user_manual')
returning *;

-- Moderation (roles-moderation.md). The queue is ANONYMOUS by column
-- selection: author_user_id is deliberately never selected here — the
-- moderator-facing DTO cannot carry what the query never returns
-- (invariant 1). Writes are scoped to non-scrape rows: the 62k imported
-- rows are the operator's domain (sidecar), not the moderators'.

-- name: ModerationListPendingPOS :many
select p.id,
       p.name,
       p.merchant_title,
       p.mcc_code,
       m.name as mcc_name,
       coalesce(p.type::text, '')::text as pos_type,
       p.address,
       coalesce(p.payment_system::text, '')::text as payment_system,
       p.comment,
       p.origin::text                   as origin,
       p.created_at,
       count(*) over ()::bigint         as total
from point_of_sale p
         left join mcc m on m.code = p.mcc_code
where p.status = 'pending'
order by p.created_at, p.id
limit sqlc.arg(max_rows) offset sqlc.arg(skip);

-- name: ModerationListPublishedPOS :many
-- The review stream: recently published non-scrape rows — what keeps the
-- instant-publish path (user_transaction) supervised after the fact. A
-- manual row's publish moment is its approval (moderated_at), not its
-- creation, so the order coalesces.
select p.id,
       p.name,
       p.merchant_title,
       p.mcc_code,
       m.name as mcc_name,
       coalesce(p.type::text, '')::text as pos_type,
       p.address,
       coalesce(p.payment_system::text, '')::text as payment_system,
       p.comment,
       p.origin::text                   as origin,
       p.created_at,
       p.moderated_at,
       count(*) over ()::bigint         as total
from point_of_sale p
         left join mcc m on m.code = p.mcc_code
where p.status = 'approved'
  and p.origin <> 'mcc_codes'
order by coalesce(p.moderated_at, p.created_at) desc, p.id
limit sqlc.arg(max_rows) offset sqlc.arg(skip);

-- name: ModerationApprovePOS :execrows
update point_of_sale
set status       = 'approved',
    moderated_at = now()
where id = $1
  and status = 'pending';

-- name: ModerationRejectPOS :execrows
-- Reject doubles as the review stream's prune: a published non-scrape row
-- can be pulled back. Rejected rows are kept for audit; the note is the
-- reviewer's reason FOR THE OPERATOR — it never travels to the author.
update point_of_sale
set status          = 'rejected',
    moderated_at    = now(),
    moderation_note = sqlc.narg(note)
where id = $1
  and status in ('pending', 'approved')
  and origin <> 'mcc_codes';

-- name: ListMCCChanges :many
select mc.id,
       mc.bank_id,
       b.name as bank_name,
       mc.bank_category_id,
       mc.category_title,
       mc.mcc_code,
       mc.action,
       mc.noted_at,
       mc.source,
       mc.note
from mcc_change mc
         join bank b on b.id = mc.bank_id
order by mc.noted_at desc, mc.id desc
limit $1;

-- name: LockMarks :exec
-- One answer of a person at a time, so that a burst cannot pass the daily limit.
select pg_advisory_xact_lock(hashtextextended('mcc_mark:' || sqlc.arg(user_id)::uuid::text, 0));

-- name: CountOtherMarks :one
-- The person's marks of the day, without the one this answer would correct.
select count(*)
from mcc_mark
where user_id = sqlc.arg(user_id)
  and marked_on = sqlc.arg(marked_on)
  and (point_of_sale_id, chain_id, place, paid_with)
    is distinct from (sqlc.narg(point_of_sale_id)::uuid, sqlc.narg(chain_id)::bigint, sqlc.narg(place)::text, sqlc.arg(paid_with)::text);

-- name: SaveMark :one
insert into mcc_mark (user_id, point_of_sale_id, chain_id, mcc_code, paid_with, place, marked_on)
values (sqlc.arg(user_id), sqlc.narg(point_of_sale_id), sqlc.narg(chain_id), sqlc.arg(mcc_code), sqlc.arg(paid_with), sqlc.narg(place), sqlc.arg(marked_on))
on conflict (user_id, point_of_sale_id, chain_id, place, paid_with, marked_on)
    do update set mcc_code = excluded.mcc_code, marked_at = excluded.marked_at
returning id;

-- name: ListMarks :many
-- The marks of one точка or one chain, oldest first: the replay needs the order.
select k.id, k.user_id, k.mcc_code, m.name as mcc_name, k.paid_with, coalesce(k.place, '')::text as place, k.marked_at, k.marked_on,
       exists(select 1 from mcc_mark_mute u where u.user_id = k.user_id) as muted
from mcc_mark k
         join mcc m on m.code = k.mcc_code
where k.hidden_at is null
  and (k.point_of_sale_id = sqlc.narg(point_of_sale_id) or k.chain_id = sqlc.narg(chain_id))
order by k.marked_at, k.id;

-- name: GetLastPaidWith :one
-- What the person paid with the last time they marked anything.
select paid_with from mcc_mark where user_id = $1 order by marked_at desc, id desc limit 1;

-- name: UpdateMarkPaidWith :execrows
update mcc_mark set paid_with = sqlc.arg(paid_with)
where id = sqlc.arg(id) and user_id = sqlc.arg(user_id) and marked_on = sqlc.arg(today);

-- name: DeleteMark :execrows
delete from mcc_mark where id = sqlc.arg(id) and user_id = sqlc.arg(user_id) and marked_on = sqlc.arg(today);

-- name: ModerationListMarks :many
-- Newest first and without the author, like the точки above.
select k.id, k.mcc_code, m.name as mcc_name, k.paid_with, coalesce(k.place, '')::text as place, k.marked_on,
       coalesce(p.name, c.name)::text as shop, p.address, p.mcc_code as point_code,
       count(*) over ()::bigint as total,
       count(*) over (partition by k.user_id)::bigint as by_author
from mcc_mark k
         join mcc m on m.code = k.mcc_code
         left join point_of_sale p on p.id = k.point_of_sale_id
         left join chain c on c.id = k.chain_id
where k.hidden_at is null
  and not exists(select 1 from mcc_mark_mute u where u.user_id = k.user_id)
order by k.marked_at desc, k.id
limit sqlc.arg(max_rows) offset sqlc.arg(skip);

-- name: ModerationMuteAuthor :execrows
-- The author is found through the mark: a moderator never learns who it is.
insert into mcc_mark_mute (user_id)
select user_id from mcc_mark where id = $1
on conflict (user_id) do update set muted_at = excluded.muted_at;

-- name: ModerationUnmuteAuthor :execrows
delete from mcc_mark_mute where user_id = (select user_id from mcc_mark where id = $1);

-- name: ModerationHideMark :execrows
update mcc_mark set hidden_at = now() where id = $1 and hidden_at is null;
