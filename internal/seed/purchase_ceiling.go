package seed

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// purchaseCeiling is the largest single purchase a tier counts for cashback
// (migration 00048 has the meaning of over and scope).
type purchaseCeiling struct {
	bank   string
	amount string
	over   string // excess | whole | unstated
	scope  string // all | all_purchases
	tiers  []string
}

// As of 2026-12-27. A tier that is not listed has no published ceiling.
var purchaseCeilings = []purchaseCeiling{
	// Программа «Альфа-Выгодно», п. 2.1.2: nothing is accrued «на часть суммы,
	// превышающую указанное значение»; the amounts are in Приложение № 1 to the
	// monthly cashback terms.
	{"Альфа-Банк", "100000", "excess", "all", []string{"Стандартный", "Альфа-Смарт S", "Альфа-Смарт M"}},
	{"Альфа-Банк", "500000", "excess", "all", []string{"Alfa Only"}},
	// Правила программы «Мультибонус», п. 5.1.1: transactions «на сумму равную
	// или превышающую 1 (Один) миллион рублей» are not counted.
	{"ВТБ", "1000000", "whole", "all", []string{"Мультикарта", "Привилегия-Мультикарта", "Прайм+"}},
	// Правила «СберСпасибо», Таблица 2 and п. 3.7.2; the programme's page adds
	// that a larger purchase earns «только за 100 000 ₽». «СберПервый»,
	// the closed package included, and Private Banking have none.
	{"СберБанк", "100000", "excess", "all", []string{
		"Детская СберКарта", "Карты Standart, Gold, Classic", "СберКарта",
		"Тарифный план «СберПрайм Зарплатный»", "Тарифный план «СберПрайм Старт»",
		"Карты с «большими бонусами»", "Подписка СберПрайм", "Подписка СберПрайм+", "СберПремьер, уровни 1–3",
	}},
	// Тарифы «МКБ Бонус», п. 1.2.1: «максимальная сумма Операции оплаты
	// 15 000 RUB» without saying what a larger one earns. Levels 3–5 and the
	// raised and special categories are exempt.
	{"МКБ", "15000", "unstated", "all_purchases", []string{"Без пакета", "Стандарт", "Выгодный"}},
}

// seedPurchaseCeilings rewrites the ceilings of every seeded tier, so one that
// a bank has dropped disappears as well.
func seedPurchaseCeilings(ctx context.Context, pool *pgxpool.Pool) error {
	type key struct{ bank, tier string }
	ceilings := map[key]purchaseCeiling{}
	for _, c := range purchaseCeilings {
		for _, t := range c.tiers {
			ceilings[key{c.bank, t}] = c
		}
	}
	for _, p := range programs {
		for _, t := range p.tiers {
			c := ceilings[key{p.bank, t.name}]
			if _, err := pool.Exec(ctx, `
				update program_tier pt
				set purchase_ceiling       = nullif($4, '')::numeric,
				    purchase_ceiling_over  = nullif($5, ''),
				    purchase_ceiling_scope = nullif($6, '')
				from cashback_program cp
				         join bank b on b.id = cp.bank_id
				where pt.program_id = cp.id
				  and b.name = $1
				  and cp.name = $2
				  and pt.name = $3`,
				p.bank, p.name, t.name, c.amount, c.over, c.scope); err != nil {
				return fmt.Errorf("purchase ceiling %s/%s: %w", p.bank, t.name, err)
			}
		}
	}
	return nil
}
