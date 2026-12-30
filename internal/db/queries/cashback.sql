-- Cashback module queries. Seam note: joins to bank / bank_client are the
-- module's read-only reference reads (decided at skeleton, see
-- 00003_cashback.sql header; re-keyed card→client in 00006); no other
-- module touches cashback tables.

-- name: ListPrograms :many
select cp.*, b.name as bank_name
from cashback_program cp
         join bank b on b.id = cp.bank_id
order by cp.id;

-- name: ListPointsUses :many
select *
from points_use
order by program_id, position;

-- name: GetProgram :one
select *
from cashback_program
where id = $1;

-- name: ListTiersForProgram :many
select *
from program_tier
where program_id = $1
order by id;

-- Every tier of the banks that name a ceiling, the ones without it included:
-- whether tiers differ is part of the answer.
-- name: ListPurchaseCeilings :many
select pt.id as program_tier_id,
       b.name as bank_name,
       pt.purchase_ceiling,
       pt.purchase_ceiling_over,
       pt.purchase_ceiling_scope
from program_tier pt
         join cashback_program cp on cp.id = pt.program_id
         join bank b on b.id = cp.bank_id
where exists (select 1
              from program_tier x
              where x.program_id = pt.program_id
                and x.purchase_ceiling is not null)
order by pt.id;

-- The banks that count the purchase's own code and not an ecosystem's one.
-- name: ListOwnCodeBanks :many
select distinct bank_id
from cashback_program
where ecosystem_own_code;

-- How each bank rounds one purchase, with what is exempt from its step.
-- name: ListPurchaseRounding :many
select b.name as bank_name,
       cp.purchase_step,
       cp.reward_rounding,
       array(select pt.id
             from program_tier pt
             where pt.program_id = cp.id
               and pt.exact_amount)::bigint[]              as exact_tiers,
       array(select bc.id
             from bank_category bc
             where bc.bank_id = cp.bank_id
               and bc.exact_amount is not null)::bigint[]  as exact_categories,
       array(select bc.id
             from bank_category bc
             where bc.bank_id = cp.bank_id
               and bc.exact_amount = 'codes')::bigint[]    as exact_codes_of
from cashback_program cp
         join bank b on b.id = cp.bank_id
where cp.purchase_step is not null
   or cp.reward_rounding is not null
order by cp.id;

-- name: GetTier :one
select *
from program_tier
where id = $1;

-- name: ListCanonicalCategories :many
select *
from canonical_category
order by slug;

-- name: GetCanonicalCategoryBySlug :one
select *
from canonical_category
where slug = $1;

-- The catalog is global rows (created_by null, seed-managed) plus the caller's
-- own; another account's custom row is invisible and, through
-- GetBankCategory, unattachable to an offer (00019).

-- name: ListBankCategories :many
select bc.*,
       cc.slug     as canonical_slug,
       cc.title_ru as canonical_title_ru,
       cc.emoji    as canonical_emoji
from bank_category bc
         left join canonical_category cc on cc.id = bc.canonical_category_id
where bc.bank_id = sqlc.arg(bank_id)
  and bc.active
  and (bc.created_by is null or bc.created_by = sqlc.arg(user_id)::uuid)
order by bc.kind, bc.title;

-- name: GetBankCategory :one
select *
from bank_category
where id = sqlc.arg(id)
  and (created_by is null or created_by = sqlc.arg(user_id)::uuid);

-- name: ListVisibleBankCategories :many
-- Every bank's catalog under the visibility rule of ListBankCategories, for the
-- search by name. mine = the caller has this bank.
select bc.id,
       bc.title,
       bc.canonical_category_id,
       bc.emoji,
       cc.emoji as canonical_emoji,
       b.id     as bank_id,
       b.name   as bank_name,
       exists(select from bank_client cl
              where cl.bank_id = b.id and cl.user_id = sqlc.arg(user_id)::uuid) as mine
from bank_category bc
         join bank b on b.id = bc.bank_id
         left join canonical_category cc on cc.id = bc.canonical_category_id
where bc.active
  and (bc.created_by is null or bc.created_by = sqlc.arg(user_id)::uuid)
order by b.name, bc.title, bc.id;

-- name: GetVisibleBankCategory :one
-- One category for its own page. A switched-off one opens too: a recorded month
-- may still cite it.
select bc.id,
       bc.title,
       bc.is_custom,
       bc.emoji,
       cc.emoji                                 as canonical_emoji,
       b.id                                     as bank_id,
       b.name                                   as bank_name,
       coalesce(cc.slug = 'all-purchases', false)::bool as all_purchases,
       exists(select from bank_service s where s.bank_category_id = bc.id) as bank_service,
       exists(select from bank_client cl
              where cl.bank_id = b.id and cl.user_id = sqlc.arg(user_id)::uuid) as mine
from bank_category bc
         join bank b on b.id = bc.bank_id
         left join canonical_category cc on cc.id = bc.canonical_category_id
where bc.id = sqlc.arg(id)
  and (bc.created_by is null or bc.created_by = sqlc.arg(user_id)::uuid);

-- The unique constraint spans the owner, so it no longer catches a custom row
-- that shadows a SEEDED title — this does, over exactly the rows the caller
-- can pick: a seeded row that is switched off is not offered, so it must not
-- block the title either.
-- name: CountVisibleBankCategoriesWithTitle :one
select count(*)
from bank_category
where bank_id = sqlc.arg(bank_id)
  and title = sqlc.arg(title)
  and ((created_by is null and active) or created_by = sqlc.arg(user_id)::uuid);

-- Same visibility rule as the count above, minus the row being renamed —
-- an edit that keeps the title must not collide with itself.
-- name: CountVisibleBankCategoriesWithTitleExcept :one
select count(*)
from bank_category
where bank_id = sqlc.arg(bank_id)
  and title = sqlc.arg(title)
  and id <> sqlc.arg(except_id)
  and ((created_by is null and active) or created_by = sqlc.arg(user_id)::uuid);

-- name: CreateBankCategory :one
insert into bank_category (bank_id, title, canonical_category_id, kind, emoji, is_custom, created_by)
values (sqlc.arg(bank_id), sqlc.arg(title), sqlc.arg(canonical_category_id), sqlc.arg(kind),
        sqlc.arg(emoji), true, sqlc.arg(created_by)::uuid)
returning *;

-- Editing and deleting reach only the caller's OWN custom rows: `is_custom`
-- keeps the seed out (it would be reverted on the next deploy anyway) and
-- `created_by` keeps one account out of another's catalog. A row that a
-- recorded menu cites cannot be deleted: category_offer.bank_category_id is
-- ON DELETE RESTRICT since 00039.
--
-- Recorded menus follow a remap: every read path keys on the offer's own
-- canonical, a copy of this row's. An offer mapped by hand to something else
-- keeps its mapping.
-- name: UpdateOwnBankCategory :one
with prev as (select own.id, own.canonical_category_id
              from bank_category own
              where own.id = sqlc.arg(id)
                and own.is_custom
                and own.created_by = sqlc.arg(user_id)::uuid),
     followed as (
         update category_offer co
             set canonical_category_id = sqlc.arg(canonical_category_id)
             from prev
             where co.bank_category_id = prev.id
                 and (co.canonical_category_id is null
                     or co.canonical_category_id = prev.canonical_category_id))
update bank_category bc
set title                 = sqlc.arg(title),
    canonical_category_id = sqlc.arg(canonical_category_id),
    emoji                 = sqlc.arg(emoji)
where bc.id = sqlc.arg(id)
  and bc.is_custom
  and bc.created_by = sqlc.arg(user_id)::uuid
returning bc.*;

-- name: CountOffersUsingBankCategory :one
select count(*)
from category_offer
where bank_category_id = $1;

-- name: DeleteOwnBankCategory :execrows
delete
from bank_category
where id = sqlc.arg(id)
  and is_custom
  and created_by = sqlc.arg(user_id)::uuid;

-- One row per raw title: the caller's own mapping shadows the seeded one
-- (`nulls last` sorts a non-null owner first).
-- name: ListAliasesForBank :many
select distinct on (raw_title) *
from bank_category_alias
where bank_id = sqlc.arg(bank_id)
  and (user_id is null or user_id = sqlc.arg(user_id)::uuid)
order by raw_title, user_id nulls last;

-- name: ListVisibleAliases :many
-- Every bank's other spellings, the seeded ones and the caller's own.
select raw_title, canonical_category_id
from bank_category_alias
where user_id is null
   or user_id = sqlc.arg(user_id)::uuid;

-- name: UpsertAlias :exec
insert into bank_category_alias (canonical_category_id, bank_id, raw_title, user_id)
values (sqlc.arg(canonical_category_id), sqlc.arg(bank_id), sqlc.arg(raw_title), sqlc.arg(user_id)::uuid)
on conflict (bank_id, raw_title, user_id) do update set canonical_category_id = excluded.canonical_category_id;

-- name: CreateOfferPeriod :one
insert into offer_period (bank_client_id, period_start, period_end)
values ($1, $2, $3)
returning *;

-- name: ListPeriodRangesForClient :many
select period_start, period_end
from offer_period
where bank_client_id = $1;

-- name: GetOfferPeriodForUser :one
select op.*, cl.bank_id, cl.label as holder_label, cl.program_tier_id, b.name as bank_name
from offer_period op
         join bank_client cl on cl.id = op.bank_client_id
         join bank b on b.id = cl.bank_id
where op.id = $1
  and cl.user_id = $2;

-- ListOfferPeriodsForUser carries fill counts so the month picker can render
-- «заполнен/нет» per client without N+1 period fetches. selection is unique
-- per category_offer, so the left joins cannot fan out the counts.
-- name: ListOfferPeriodsForUser :many
select op.*,
       cl.bank_id,
       cl.label          as holder_label,
       b.name            as bank_name,
       count(co.id)::int as offer_count,
       count(s.id)::int  as selected_count
from offer_period op
         join bank_client cl on cl.id = op.bank_client_id
         join bank b on b.id = cl.bank_id
         left join category_offer co on co.offer_period_id = op.id
         left join selection s on s.category_offer_id = co.id
where cl.user_id = $1
group by op.id, cl.bank_id, cl.label, b.name
order by op.period_start desc, op.id;

-- name: AttachToOfferPeriod :exec
insert into offer_period_attachment (offer_period_id, attachment_id)
values ($1, $2)
on conflict do nothing;

-- name: ListOfferPeriodAttachments :many
select a.*
from attachment a
         join offer_period_attachment opa on opa.attachment_id = a.id
where opa.offer_period_id = $1;

-- name: DetachFromOfferPeriod :execrows
delete
from offer_period_attachment
where offer_period_id = $1
  and attachment_id = $2;

-- DeleteAttachmentIfOrphan removes the attachment row once nothing links
-- to it (period or partner joins); the caller then removes the disk file.
-- name: DeleteAttachmentIfOrphan :execrows
delete
from attachment a
where a.id = $1
  and a.user_id = $2
  and not exists (select 1 from offer_period_attachment where attachment_id = $1)
  and not exists (select 1 from partner_offer_attachment where attachment_id = $1);

-- LockOfferPeriod queues writers of one month's menu, so that a check and the
-- write it allows are not interleaved with another request's.
-- name: LockOfferPeriod :exec
select id
from offer_period
where id = $1
for no key update;

-- HasSameOffer: does the month already hold this category under the same type
-- and percent? exclude_id is the row being edited, 0 for a new one.
-- name: HasSameOffer :one
select exists(select 1
              from category_offer
              where offer_period_id = @offer_period_id
                and bank_category_id = @bank_category_id
                and kind = @kind
                and percent is not distinct from sqlc.narg('percent')::numeric
                and id <> @exclude_id);

-- name: CreateCategoryOffer :one
insert into category_offer (offer_period_id, raw_title, canonical_category_id, percent, kind, notes, bank_category_id, cap_value, min_amount)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9)
returning *;

-- name: UpdateCategoryOfferForUser :one
update category_offer co
set raw_title             = $3,
    canonical_category_id = $4,
    percent               = $5,
    kind                  = $6,
    notes                 = $7,
    bank_category_id      = $8,
    cap_value             = $9,
    min_amount            = $10
from offer_period op,
     bank_client cl
where co.id = $1
  and op.id = co.offer_period_id
  and cl.id = op.bank_client_id
  and cl.user_id = $2
returning co.*;

-- name: DeleteSelectionByOffer :exec
delete
from selection
where category_offer_id = $1;

-- name: DeleteCategoryOffer :exec
delete
from category_offer
where id = $1;

-- name: SetOfferPeriodMaxOverride :one
update offer_period op
set max_categories_override = $3
from bank_client cl
where op.id = $1
  and cl.id = op.bank_client_id
  and cl.user_id = $2
returning op.*;

-- Only a program with the choice has months of their own currency.
-- name: SetOfferPeriodCurrency :one
update offer_period op
set currency_kind = sqlc.narg('currency_kind')
from bank_client cl
         join cashback_program cp on cp.bank_id = cl.bank_id
where op.id = @id
  and cl.id = op.bank_client_id
  and cl.user_id = @user_id
  and cp.currency_choice
returning op.*;

-- name: ListOfferIDsForPeriod :many
select id
from category_offer
where offer_period_id = $1;

-- name: DeleteOfferPeriodAttachments :exec
delete
from offer_period_attachment
where offer_period_id = $1;

-- name: DeleteOfferPeriod :exec
delete
from offer_period
where id = $1;

-- name: ListOffersForPeriod :many
select co.*, s.id as selection_id, s.selected_at
from category_offer co
         left join selection s on s.category_offer_id = co.id
where co.offer_period_id = $1
order by co.id;

-- name: GetOfferWithContextForUser :one
select co.*,
       op.bank_client_id,
       op.period_start,
       op.period_end,
       op.max_categories_override,
       cl.bank_id,
       cl.program_tier_id,
       (s.id is not null)::bool as already_selected
from category_offer co
         join offer_period op on op.id = co.offer_period_id
         join bank_client cl on cl.id = op.bank_client_id
         left join selection s on s.category_offer_id = co.id
where co.id = $1
  and cl.user_id = $2;

-- name: CountRegularSelectionsInPeriod :one
select count(*)
from selection s
         join category_offer co on co.id = s.category_offer_id
where co.offer_period_id = $1
  and co.kind = 'regular';

-- name: CreateSelection :one
insert into selection (category_offer_id, selected_at)
values ($1, $2)
returning *;

-- name: DeleteSelectionForUser :execrows
delete
from selection s
    using category_offer co, offer_period op, bank_client cl
where s.id = $1
  and co.id = s.category_offer_id
  and op.id = co.offer_period_id
  and cl.id = op.bank_client_id
  and cl.user_id = $2;

-- ListUserOffers is the helper/lookup workhorse: every menu row of the
-- user's bank clients with its period, client, tier-cap and program-currency
-- context, plus whether it is selected. Filtering (overlap, currency, kind,
-- date) is domain logic in Go — data volume is personal-app sized.
-- name: ListUserOffers :many
select co.id                     as category_offer_id,
       co.raw_title,
       co.canonical_category_id,
       co.percent,
       co.kind,
       co.cap_value              as offer_cap_value,
       co.min_amount             as offer_min_amount,
       co.bank_category_id,
       op.id                     as offer_period_id,
       op.bank_client_id,
       op.period_start,
       op.period_end,
       op.max_categories_override,
       op.currency_kind          as period_currency_kind,
       cl.label                  as holder_label,
       b.id                      as bank_id,
       b.name                    as bank_name,
       -- The row's icon (9a/12a): its catalog row's emoji, else the
       -- canonical's — resolved here so every reader shows the same icon.
       bc.emoji                  as bank_category_emoji,
       -- The catalog row's CURRENT title: canonical-less rows group by it
       -- (CB-01.e), so renaming a custom category moves its whole group
       -- instead of splitting the months entered under the old name.
       bc.title                  as bank_category_title,
       cc.emoji                  as canonical_emoji,
       pt.cap_value,
       pt.cap_scope              as tier_cap_scope,
       pt.cap_per_category,
       pt.max_categories,
       cp.currency_kind          as program_currency_kind,
       cp.points_label,
       -- Program-level policy reached via the BANK, not the tier: a client
       -- without a tier still falls under the bank's program (S3b verdicts
       -- must not degrade to 'unknown' just because no tier is set).
       -- coalesce: a bank with no seeded program at all → unknown. Every bank
       -- shipped today has one, but a user-visible bank need not.
       coalesce((select cpb.mid_period_add
                 from cashback_program cpb
                 where cpb.bank_id = cl.bank_id
                 limit 1), 'unknown')::cashback_mid_period_add as mid_period_add,
       coalesce((select cpb.activation
                 from cashback_program cpb
                 where cpb.bank_id = cl.bank_id
                 limit 1), 'unknown')::cashback_activation     as activation,
       (s.id is not null)::bool  as selected,
       s.selected_at
from category_offer co
         join offer_period op on op.id = co.offer_period_id
         join bank_client cl on cl.id = op.bank_client_id
         join bank b on b.id = cl.bank_id
         left join selection s on s.category_offer_id = co.id
         left join bank_category bc on bc.id = co.bank_category_id
         left join canonical_category cc on cc.id = co.canonical_category_id
         left join program_tier pt on pt.id = cl.program_tier_id
         -- No tariff set: still the bank's program, so the currency is known.
         left join cashback_program cp on cp.id = coalesce(pt.program_id,
                                                           (select x.id
                                                            from cashback_program x
                                                            where x.bank_id = cl.bank_id
                                                            order by x.id
                                                            limit 1))
where cl.user_id = $1;

-- ListOffersForClients is ListUserOffers keyed by explicit client ids
-- instead of the owner — the friends-sharing read path
-- (docs/specs/friends-sharing.md). The row shape is kept identical on
-- purpose: entryOf and the period filters reuse verbatim. The caller is
-- responsible for passing only GRANTED client ids (the friends module
-- resolves them); this module stays the only reader of cashback tables.
-- name: ListOffersForClients :many
select co.id                     as category_offer_id,
       co.raw_title,
       co.canonical_category_id,
       co.percent,
       co.kind,
       co.cap_value              as offer_cap_value,
       co.min_amount             as offer_min_amount,
       co.bank_category_id,
       op.id                     as offer_period_id,
       op.bank_client_id,
       op.period_start,
       op.period_end,
       op.max_categories_override,
       op.currency_kind          as period_currency_kind,
       cl.label                  as holder_label,
       b.id                      as bank_id,
       b.name                    as bank_name,
       -- The row's icon (9a/12a): its catalog row's emoji, else the
       -- canonical's — resolved here so every reader shows the same icon.
       bc.emoji                  as bank_category_emoji,
       -- The catalog row's CURRENT title: canonical-less rows group by it
       -- (CB-01.e), so renaming a custom category moves its whole group
       -- instead of splitting the months entered under the old name.
       bc.title                  as bank_category_title,
       cc.emoji                  as canonical_emoji,
       pt.cap_value,
       pt.cap_scope              as tier_cap_scope,
       pt.cap_per_category,
       pt.max_categories,
       cp.currency_kind          as program_currency_kind,
       cp.points_label,
       coalesce((select cpb.mid_period_add
                 from cashback_program cpb
                 where cpb.bank_id = cl.bank_id
                 limit 1), 'unknown')::cashback_mid_period_add as mid_period_add,
       coalesce((select cpb.activation
                 from cashback_program cpb
                 where cpb.bank_id = cl.bank_id
                 limit 1), 'unknown')::cashback_activation     as activation,
       (s.id is not null)::bool  as selected,
       s.selected_at
from category_offer co
         join offer_period op on op.id = co.offer_period_id
         join bank_client cl on cl.id = op.bank_client_id
         join bank b on b.id = cl.bank_id
         left join selection s on s.category_offer_id = co.id
         left join bank_category bc on bc.id = co.bank_category_id
         left join canonical_category cc on cc.id = co.canonical_category_id
         left join program_tier pt on pt.id = cl.program_tier_id
         -- No tariff set: still the bank's program, so the currency is known.
         left join cashback_program cp on cp.id = coalesce(pt.program_id,
                                                           (select x.id
                                                            from cashback_program x
                                                            where x.bank_id = cl.bank_id
                                                            order by x.id
                                                            limit 1))
where op.bank_client_id = any (sqlc.arg(client_ids)::bigint[]);

-- name: CreatePartnerOffer :one
insert into partner_offer (user_id, bank_id, bank_client_id, merchant_title, percent,
                           valid_from, valid_to, cap_value, notes, min_amount,
                           scope_kind, canonical_category_id, merchant_kind,
                           currency_kind, requires_activation, activated_at)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
returning *;

-- Partner rows carry their canonical (when hinted/scoped) and the program's
-- points label so lookup/feed can group by currency and name the balance
-- without a second query.
-- name: ListPartnerOffersForUser :many
select po.*,
       b.name       as bank_name,
       cc.slug      as canonical_slug,
       cc.title_ru  as canonical_title_ru,
       cl.label     as holder_label,
       cp.points_label
from partner_offer po
         join bank b on b.id = po.bank_id
         left join canonical_category cc on cc.id = po.canonical_category_id
         left join bank_client cl on cl.id = po.bank_client_id
         left join cashback_program cp on cp.bank_id = po.bank_id
where po.user_id = $1
order by po.id;

-- name: GetPartnerOfferForUser :one
select po.*,
       b.name       as bank_name,
       cc.slug      as canonical_slug,
       cc.title_ru  as canonical_title_ru,
       cl.label     as holder_label,
       cp.points_label
from partner_offer po
         join bank b on b.id = po.bank_id
         left join canonical_category cc on cc.id = po.canonical_category_id
         left join bank_client cl on cl.id = po.bank_client_id
         left join cashback_program cp on cp.bank_id = po.bank_id
where po.id = $1
  and po.user_id = $2;

-- name: UpdatePartnerOfferForUser :one
update partner_offer
set bank_id               = $3,
    bank_client_id        = $4,
    merchant_title        = $5,
    percent               = $6,
    valid_from            = $7,
    valid_to              = $8,
    cap_value             = $9,
    notes                 = $10,
    min_amount            = $11,
    scope_kind            = $12,
    canonical_category_id = $13,
    merchant_kind         = $14,
    currency_kind         = $15,
    requires_activation   = $16,
    activated_at          = $17
where id = $1
  and user_id = $2
returning *;

-- «Завершить» is a dated event, idempotent on repeat; valid_to is never
-- rewritten — it stays the recorded bank term. Reopen is the undo.
-- name: EndPartnerOfferForUser :execrows
update partner_offer
set ended_at = coalesce(ended_at, now())
where id = $1
  and user_id = $2;

-- name: ReopenPartnerOfferForUser :execrows
update partner_offer
set ended_at = null
where id = $1
  and user_id = $2;

-- name: DeletePartnerOfferForUser :execrows
delete
from partner_offer
where id = $1
  and user_id = $2;

-- name: AttachToPartnerOffer :exec
insert into partner_offer_attachment (partner_offer_id, attachment_id)
values ($1, $2)
on conflict do nothing;

-- name: ListPartnerOfferAttachments :many
select a.*
from attachment a
         join partner_offer_attachment poa on poa.attachment_id = a.id
where poa.partner_offer_id = $1;

-- name: DeletePartnerOfferAttachments :exec
delete
from partner_offer_attachment
where partner_offer_id = $1;

-- name: DetachFromPartnerOffer :execrows
delete
from partner_offer_attachment
where partner_offer_id = $1
  and attachment_id = $2;

-- name: ListBankServices :many
-- The catalog rows that pay in this category through a bank's service only.
select bank_category_id
from bank_service
where canonical_category_id = $1;

-- name: ListServiceBankCategories :many
-- Every catalog row that is a bank's service.
select distinct bank_category_id
from bank_service;
