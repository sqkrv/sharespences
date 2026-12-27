-- СберБанк's premium tiers take the names a client meets.
--
-- Пакет услуг «Премиальное обслуживание» has six levels, and the bank markets
-- them as «СберПремьер» (1–3), «СберПервый» (4 and 5) and «Sber Private
-- Banking» (6). The tiers named «Премиальное обслуживание, …» did not say which
-- of these they were. A separate пакет услуг «СберПервый», closed to new
-- clients, has its own row in Таблица 2 of the «СберСпасибо» rules: the seed
-- adds it as a tier of its own.
--
-- A migration and not a seed edit, as in 00030: the seed finds tiers by name,
-- so a new literal alone would add rows and leave every bank_client on the old
-- ones. Renaming in place keeps the ids, the terms and the clients.

-- +goose Up
update program_tier pt
set name = r.new_name
from cashback_program cp
         join bank b on b.id = cp.bank_id,
     (values ('СберПремьер', 'СберПремьер, уровни 1–3'),
             ('Премиальное обслуживание, уровень 4', 'СберПервый, уровень 4'),
             ('Премиальное обслуживание, уровни 5 и 6',
              'СберПервый 5, Private Banking 6')) as r (old_name, new_name)
where pt.program_id = cp.id
  and b.name = 'СберБанк'
  and pt.name = r.old_name;

-- +goose Down
-- «СберПервый (старый пакет)» stays, with every client on it: the earlier
-- names have no tier with its terms, and an extra row does no harm.
update program_tier pt
set name = r.old_name
from cashback_program cp
         join bank b on b.id = cp.bank_id,
     (values ('СберПремьер', 'СберПремьер, уровни 1–3'),
             ('Премиальное обслуживание, уровень 4', 'СберПервый, уровень 4'),
             ('Премиальное обслуживание, уровни 5 и 6',
              'СберПервый 5, Private Banking 6')) as r (old_name, new_name)
where pt.program_id = cp.id
  and b.name = 'СберБанк'
  and pt.name = r.new_name;
