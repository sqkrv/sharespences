-- A perk learns its own limits, so its months and years open by themselves.
--
-- Until now every window was typed in: a new month and a new year each needed
-- a form before anything could be recorded. The limits and the days a period
-- starts on move onto the perk, and the service opens the windows that are due
-- (internal/perks/schedule.go). The windows stay rows with dates and a size of
-- their own, so changing a limit never rewrites a period that has passed.
--
-- `year_from` marks a year whose balance is not known: a bank may show only
-- the month. No annual window is opened before that date, and the months until
-- then stand on their own.
--
-- The backfill only reads the existing windows and fills the new columns; no
-- window, event or reading is changed. A perk gets limits when it is still in
-- use, meaning its latest annual or monthly window is running or ended within
-- two months. Windows of any other length do not say what the next one looks
-- like, and a perk without limits simply opens nothing. The limit taken is the
-- one in force: a dated «пересчёт» wins over the size the window opened at. One to
-- zero is a period withdrawn, not a limit, and is passed over.

-- +goose Up
alter table perk
    add column month_limit      integer check (month_limit > 0),
    add column month_start_day  integer not null default 1 check (month_start_day between 1 and 28),
    add column year_limit       integer check (year_limit > 0),
    add column year_start_month integer not null default 1 check (year_start_month between 1 and 12),
    add column year_start_day   integer not null default 1 check (year_start_day between 1 and 28),
    add column year_from        date;

comment on column perk.year_from is
    'the year''s balance is unknown until this date; null when it is known';

with annual as (select distinct on (q.perk_id) q.*,
                                             coalesce((select e.qty
                                                       from perk_event e
                                                       where e.quota_id = q.id
                                                         and e.kind = 'resize'
                                                         and e.qty > 0
                                                       order by e.event_date desc, e.id desc
                                                       limit 1), q.size) as limit_now
                from perk_quota q
                where q.parent_quota_id is null
                  and q.window_end = (q.window_start + interval '1 year')::date - 1
                  and q.window_start <= current_date
                order by q.perk_id, q.window_start desc, q.id desc)
update perk p
set year_limit       = a.limit_now,
    year_start_month = extract(month from a.window_start)::integer,
    year_start_day   = extract(day from a.window_start)::integer
from annual a
where a.perk_id = p.id
  and a.limit_now > 0
  and a.window_end >= current_date - 62
  and extract(day from a.window_start) <= 28;

with monthly as (select distinct on (q.perk_id) q.*,
                                             coalesce((select e.qty
                                                       from perk_event e
                                                       where e.quota_id = q.id
                                                         and e.kind = 'resize'
                                                         and e.qty > 0
                                                       order by e.event_date desc, e.id desc
                                                       limit 1), q.size) as limit_now
                 from perk_quota q
                 where q.window_end = (q.window_start + interval '1 month')::date - 1
                   and q.window_start <= current_date
                 order by q.perk_id, q.window_start desc, q.id desc)
update perk p
set month_limit     = m.limit_now,
    month_start_day = extract(day from m.window_start)::integer
from monthly m
         left join perk_quota a on a.id = m.parent_quota_id
where m.perk_id = p.id
  and m.limit_now > 0
  and greatest(m.window_end, a.window_end) >= current_date - 62
  and extract(day from m.window_start) <= 28;

-- +goose Down
alter table perk
    drop column month_limit,
    drop column month_start_day,
    drop column year_limit,
    drop column year_start_month,
    drop column year_start_day,
    drop column year_from;
