package seed

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// purchaseStep is how a bank rounds one purchase (migration 00052 has the
// meaning of the values).
type purchaseStep struct {
	bank       string
	step       int               // 0 = the exact amount
	rounding   string            // of the cashback: down | nearest | "" = not stated
	exactTiers []string          // tariffs the step does not apply to
	exact      map[string]string // the same for categories: title → category | codes
}

// As of 2026-12-27. For Банк Синара and Яндекс Про the terms name no rounding,
// and Совкомбанк keeps the cashback to hundredths (п. 4.1).
var purchaseSteps = []purchaseStep{
	// Программа «Альфа-Выгодно», п. 2.1.3: 2 760 ₽ count as 2 700 ₽. Points
	// keep two decimals (п. 2.1.7).
	{bank: "Альфа-Банк", step: 100},
	// Правила программы «Мультибонус», п. 2.8: transport codes are exact inside
	// «Все покупки» too. The cashback is rounded by п. 4.3.
	{bank: "ВТБ", step: 100, rounding: "nearest", exact: map[string]string{"Транспорт": "codes"}},
	// Правила «СберСпасибо», п. 3.2.4: the two categories are exact when they
	// are activated, the child's card always.
	{bank: "СберБанк", step: 100, exactTiers: []string{"Детская СберКарта"},
		exact: map[string]string{"Транспорт": "category", "Транспортные карты": "category"}},
	// Программа лояльности, Приложение № 1, раздел I, п. 2.
	{bank: "Газпромбанк", step: 100, rounding: "down"},
	// Правила бонусной программы, п. 2.5.
	{bank: "ОТП Банк", step: 100, exactTiers: []string{"Private"}},
	// Правила «Моя жизнь», п. 3.17.
	{bank: "УБРиР", step: 100, exact: map[string]string{"Транспорт (местный и пригородный)": "codes"}},
	// Правила программы лояльности, п. 4.28; public transport is paid per trip
	// (п. 3.12).
	{bank: "Примсоцбанк", step: 100, exact: map[string]string{"Общественный транспорт": "category"}},
	// Программа лояльности Black, п. 4.2.
	{bank: "Т-Банк", rounding: "down"},
	// Правила программы лояльности, п. 3.2.3.
	{bank: "Ozon Банк", rounding: "down"},
	// Правила акции, п. 5.3.4: points are whole, the fraction is dropped.
	{bank: "Яндекс Пэй", rounding: "down"},
	// Тарифы «МКБ Бонус», note 1 to п. 1.2.
	{bank: "МКБ", rounding: "down"},
	// Условия программы лояльности, п. 3.7.
	{bank: "МТС Деньги", rounding: "nearest"},
	// Правила программы лояльности, п. 2.7.
	{bank: "WB Банк", rounding: "nearest"},
}

// seedPurchaseSteps rewrites the rounding of every seeded program, tariff and
// category, so a rule that a bank has dropped disappears as well.
func seedPurchaseSteps(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		exec := func(q string, args ...any) error {
			if _, err := tx.Exec(ctx, q, args...); err != nil {
				return fmt.Errorf("purchase step %v: %w", args, err)
			}
			return nil
		}
		for _, q := range []string{
			`update cashback_program set purchase_step = null, reward_rounding = null
			 where purchase_step is not null or reward_rounding is not null`,
			`update program_tier set exact_amount = false where exact_amount`,
			`update bank_category set exact_amount = null where exact_amount is not null`,
		} {
			if err := exec(q); err != nil {
				return err
			}
		}
		for _, s := range purchaseSteps {
			if err := exec(`
				update cashback_program cp
				set purchase_step = nullif($2, 0), reward_rounding = nullif($3, '')
				from bank b
				where b.id = cp.bank_id and b.name = $1`, s.bank, s.step, s.rounding); err != nil {
				return err
			}
			if err := exec(`
				update program_tier pt
				set exact_amount = true
				from cashback_program cp
				         join bank b on b.id = cp.bank_id
				where pt.program_id = cp.id and b.name = $1 and pt.name = any ($2)`, s.bank, s.exactTiers); err != nil {
				return err
			}
			for title, scope := range s.exact {
				if err := exec(`
					update bank_category bc
					set exact_amount = $3
					from bank b
					where b.id = bc.bank_id and b.name = $1 and bc.title = $2 and bc.created_by is null`,
					s.bank, title, scope); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
