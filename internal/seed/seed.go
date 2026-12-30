// Package seed loads the cashback module's reference data: the banks with
// their КБ programs and tiers, ~55 canonical categories (with UI emoji), the
// known bank-title aliases, the per-bank picker catalogs (bank_category) and
// the bank brand colors. Program and tier figures carry an as-of date in
// their notes; re-verify against the bank's own terms before relying on them.
//
// Idempotent: safe to run repeatedly (natural-key upserts). Knowledge-
// derived reference facts (program policy, program tiers, emoji, brand colors,
// seeded bank_category rows) are refreshed on existing rows. User-created
// custom bank_category rows are left alone, except when a shared row with the
// same title first arrives: see foldOwnRows.
package seed

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sqkrv/sharespences/internal/cashback"
)

const asOf = "as of 2025-05; re-verify in the bank app"

// ВТБ's «Мультибонус» rules, edition 21.12.2026. Таблица 2 gives the caps per
// package; Таблица 3 gives the slot counts.
const vtbAsOf = "as of 2026-12-21, официальные Условия ПЛ «Мультибонус» (Таблица 2 — лимиты, Таблица 3 — слоты)"

// СберСпасибо rules, редакция 20.12.2026, Таблица 2 — sixteen priority rungs
// keyed on package/subscription/card, each with its own slot count and cap.
const sberAsOf = "as of 2026-12-20, официальные Правила «СберСпасибо», Таблица 2"

// Ozon Банк Ultra levels, from the bank's own pages (finance.ozon.ru/promo/ultra
// and its blog explainer, published 2026-05-26, «действительна на май 2026»).
const ozonUltraAsOf = "as of 2026-05, first-party finance.ozon.ru (промо Ultra + блог)"

const otpAsOf = "as of 2026-12, официальные Правила бонусной программы ОТП (от 24.09.2026) и инструкция по МСС"
const gpbAsOf = "as of 2026-12-17, официальная Программа лояльности Газпромбанка (Приложение №1, таблицы 1 и 3)"
const ubrrAsOf = "as of 2026-12-01, официальные Правила ПЛ «Моя жизнь» (пп. 3.2–3.12 + Приложение №1)"
const sovcomAsOf = "as of 2026-09-24, официальная ПЛ «Дебетовая карта с кешбэком на категории», версия 13.0"
const mtsAsOf = "as of 2026-08"
const pskbAsOf = "as of 2026-12, официальные Правила программы (с 01.10.2026) и Тарифы"
const sinaraAsOf = "as of 2026-12-01, официальные условия «БОНУС КЛУБ», версия 5.9"

// Карта Яндекс Про, from Yandex's own partner knowledge base (2025-12-17) and
// the ПЛ at yandex.ru/legal/card_and_pay_points.
const wbAsOf = "as of 2026-12-25, официальные правила программы лояльности ВБ Банка"

const yandexProAsOf = "as of 2025-12-17, first-party pro.yandex.ru (база знаний Яндекс Про)"

const mkbAsOf = "as of 2026-12, официальные Правила «МКБ Бонус» (с 08.11.2026) и Тарифы (с 22.06.2026)"

// Альфа-Банк's cap ladder is read off the bank's own MCCD appendix (2026-08),
// which states it verbatim: cards outside the Alfa Only / Максимум packages get
// 5000, or 7000 with an Альфа-Смарт subscription; cards inside them get 30 000.
// That supersedes the earlier 2025-05 figure of 15 000 for Alfa Only.
const alfaAsOf = "as of 2026-08 (MCCD appendix, банковский документ)"

const tbankAsOf = "as of 2026-12-01, официальные условия программы лояльности Т-Банка"

type tier struct {
	name           string
	paid           bool
	capValue       string // "" = unknown
	capScope       string
	capPerCategory string
	maxCategories  int // 0 = unknown
	notes          string
}

type program struct {
	bank          string
	name          string
	periodType    string
	selectionMode string
	currencyKind  string
	// currencyChoice: the client picks points or rubles for every month;
	// currencyKind is then what a month without a choice pays in.
	currencyChoice bool
	pointsLabel    string
	opensDay       int // 0 = unknown
	// midPeriodAdd: can a category be ADDED mid-period? (allowed |
	// locked_after_first | paid | unknown). NOT derivable from
	// selectionMode — Альфа is atomic yet allows adds (2026-07-16).
	midPeriodAdd string
	// activation: when a fresh pick starts paying (immediate | next_day |
	// unknown). МКБ activates next day — «выбери перед покупкой» advice
	// would be wrong there.
	activation string
	// ecosystemOwnCode: under 3990–3999 the bank counts the code of the
	// purchase itself (migration 00054).
	ecosystemOwnCode bool
	notes            string
	tiers            []tier
}

var programs = []program{
	{
		bank: "Альфа-Банк", name: "Кешбэк", periodType: "calendar_month", selectionMode: "atomic",
		currencyKind: "rub", opensDay: 25,
		midPeriodAdd: "allowed", activation: "immediate", // 2026-07-16: add while a slot is free
		notes: asOf,
		tiers: []tier{
			{name: "Стандартный", capValue: "5000", capScope: "total", maxCategories: 3, notes: alfaAsOf},
			// Альфа-Смарт is two products (bank's subscription page, 2026-08): a
			// set of 9 привилегий at 199 ₽/мес and one of 15 at 399 ₽ личный /
			// 499 ₽ семейный. Only the 15-privilege set carries the cashback
			// privileges — the 4th slot, the extra барабан spin, and the
			// 5000 → 7000 cap — so S is seeded at base-equivalent terms.
			// Migration 00030 renames the pre-split row to M, which preserves
			// the terms every existing subscriber already has.
			{name: "Альфа-Смарт S", paid: true, capValue: "5000", capScope: "total", maxCategories: 3,
				notes: alfaAsOf + "; набор из 9 привилегий (199 ₽/мес) — кешбэк на базовых условиях"},
			{name: "Альфа-Смарт M", paid: true, capValue: "7000", capScope: "total", maxCategories: 4,
				notes: alfaAsOf + "; набор из 15 привилегий (399 ₽ личный / 499 ₽ семейный)"},
			// Same cap covers the Максимум package; А-Клуб (30 000 / 200 000) is
			// a further level and is not modelled yet.
			{name: "Alfa Only", paid: true, capValue: "30000", capScope: "total", maxCategories: 5, notes: alfaAsOf},
		},
	},
	{
		bank: "ВТБ", name: "Кешбэк", periodType: "calendar_month", selectionMode: "atomic",
		currencyKind: "rub", opensDay: 26,
		midPeriodAdd: "locked_after_first", activation: "immediate", // one-shot (п. 3.5); +5 мин ≈ immediate
		ecosystemOwnCode: true, // п. 1.43
		notes:            vtbAsOf + "; Отчетный период = календарный месяц (п. 1.7); бонусные рубли зачисляются на счёт 1:1, баланс обнуляется в начале периода (пп. 2.13–2.14); дополнительные категории за хранение остатков — record-only",
		tiers: []tier{
			// Names are the packages the rules themselves use (Таблица 2);
			// 00032 renames the project's earlier «Стандартный»/«Привилегия».
			// maxCategories is the STANDARD count — Таблица 3 adds slots for a
			// client's Уровень (+1 Золото / +2 Платина on Мультикарта; +2 for
			// Private Banking on Прайм+), which is a per-period fact and
			// belongs in offer_period.max_categories_override, not here.
			// Привилегия-Мультикарта is the exception: all four of its Уровни
			// carry the same +2, so its count is 5 outright.
			{name: "Мультикарта", capValue: "3000", capScope: "total", maxCategories: 3,
				notes: vtbAsOf + "; +1 категория для Уровня «Золото», +2 для «Платина»; базовый Уровень — «Серебро» (до 01.12.2026 те же ступени назывались «Базовый», «Серебряный», «Золотой»); % варьируется до 15%"},
			{name: "Привилегия-Мультикарта", capValue: "30000", capScope: "total", maxCategories: 5,
				notes: vtbAsOf + "; 3 стандартные категории + 2 дополнительные на любом Уровне («Изумруд», «Сапфир», «Рубин», «Бриллиант»)"},
			{name: "Прайм+", capValue: "100000", capScope: "total", maxCategories: 3,
				notes: vtbAsOf + "; +2 категории для Уровня «Private Banking»"},
		},
	},
	{
		bank: "Ozon Банк", name: "Кешбэк", periodType: "calendar_month", selectionMode: "atomic",
		currencyKind: "rub", opensDay: 25,
		midPeriodAdd: "locked_after_first", activation: "immediate", // «единожды» per the loyalty rules
		notes: asOf,
		tiers: []tier{
			{name: "Стандартный", capValue: "3000", capScope: "both", capPerCategory: "1500", maxCategories: 4, notes: asOf},
			{name: "Ozon Premium", paid: true, capValue: "3000", capScope: "both", capPerCategory: "1500", maxCategories: 5,
				notes: "as of 2026-12; подписка добавляет пятую категорию, лимиты те же; выбранные категории можно поменять раз в месяц"},
			// Ultra is a premium SERVICE, and the Ozon Premium subscription above
			// comes with it: 5 slots, not 6. Four levels, each raising the cap.
			// Per-category cap is deliberately unset — the published pages state
			// only the total.
			//
			// ⚠️ `paid` is true for all four, but a level is EITHER bought (Бронзовый,
			// 2 990 ₽/мес) OR earned by holding a balance (2 / 3 / 6 / 12 млн ₽).
			// is_paid_subscription is a property of the tier, and here it is a property
			// of how a given client reached it — the same gap ОТП Premium and
			// Газпромбанк have.
			{name: "Ultra Бронзовый", paid: true, capValue: "20000", capScope: "total", maxCategories: 5,
				notes: ozonUltraAsOf + "; 2 990 ₽/мес либо бесплатно от 2 млн ₽ на счетах; 2 бизнес-зала, компенсации до 1 000 ₽"},
			{name: "Ultra Серебряный", paid: true, capValue: "30000", capScope: "total", maxCategories: 5,
				notes: ozonUltraAsOf + "; от 3 млн ₽ на счетах; 4 бизнес-зала, компенсации до 1 500 ₽"},
			{name: "Ultra Золотой", paid: true, capValue: "40000", capScope: "total", maxCategories: 5,
				notes: ozonUltraAsOf + "; от 6 млн ₽ на счетах; 6 бизнес-залов, компенсации до 2 000 ₽, персональный менеджер"},
			{name: "Ultra Платиновый", paid: true, capValue: "50000", capScope: "total", maxCategories: 5,
				notes: ozonUltraAsOf + "; от 12 млн ₽ на счетах; безлимит бизнес-залов, компенсации до 2 500 ₽, персональный менеджер"},
		},
	},
	{
		bank: "Яндекс Пэй", name: "Кешбэк", periodType: "calendar_month", selectionMode: "incremental",
		currencyKind: "points", pointsLabel: "Баллы Плюс",
		// The categories can be chosen in parts («Выберите ещё 2 категории», as
		// of 2026-10). A saved one is not replaced, and one added later pays from
		// that moment (п. 5.3.3).
		// No opensDay: п. 5.3.4 dates the window to the offer itself — «с момента
		// предложения ему Категорий … на следующий календарный месяц до истечения
		// календарного месяца», once per month. «ему» is doing real work there:
		// the set is rolled out per client rather than to everyone at once, which
		// is why observation finds a 26th–1st band (28th–29th most often) instead
		// of a date, and why users without it are told to look again tomorrow.
		midPeriodAdd: "allowed", activation: "immediate",
		notes: asOf + "; набор категорий на следующий месяц появляется в самом конце текущего — по наблюдениям 2023–2026 не раньше 26 числа, чаще 28–29-го — и раскатывается на клиентов не одновременно, так что у части он появляется позже остальных; баллы требуют активной подписки Яндекс Плюс; колесо фортуны — record-only",
		tiers: []tier{
			// 5 slots. The menu size varies (12–14) and is NOT the slot count.
			{name: "Стандартный", capValue: "10000", capScope: "total", maxCategories: 5, notes: asOf + "; 5 слотов"},
		},
	},
	{
		bank: "Газпромбанк", name: "Кешбэк", periodType: "calendar_month", selectionMode: "atomic",
		currencyKind: "points", pointsLabel: "баллы Газпромбанка", opensDay: 25,
		// The window opens on the 25th of the preceding month and stays open
		// until the period itself ends; a category chosen for the current period
		// counts from the moment it is switched on, one chosen ahead from 00:00
		// on the 1st. The pick is one-shot: it cannot be changed (п. 25) and
		// cannot be smaller than the slot count (п. 26). Only a new subscription
		// or client type adds slots mid-period (п. 29).
		midPeriodAdd: "locked_after_first", activation: "immediate",
		notes: gpbAsOf + "; подключение категорий с 25 числа предыдущего месяца и до конца текущего Отчетного периода; выбранная на текущий период категория действует с момента подключения, выбранная заранее — с 1 числа; ⚠️ выбрать нужно сразу все положенные категории, изменить выбор нельзя (пп. 25–26); ⚠️ балл — не рубль: 1 балл = 1 ₽ с подпиской «Газпром Бонус», без неё 0,5 ₽ при среднемесячном остатке до 30 000 ₽ и 0,8 ₽ от 30 000 ₽ (у зарплатных клиентов 1 ₽ от 30 000 ₽); ставка зависит от остатка: 1% от 10 000 ₽, 3% от 30 000 ₽, 4% от 60 000 ₽, 6% от 120 000 ₽",
		tiers: []tier{
			// The cap also doubles from a 120 000 ₽ average balance, and the slot
			// count grows with a premium or salary card. Neither is a property of
			// the subscription, so both stay in the notes (ADR-0009) and a
			// period's own overrides carry the actual figures.
			{name: "Стандартный", capValue: "5000", capScope: "total", maxCategories: 5,
				notes: gpbAsOf + "; без подписки; лимит 10 000 б при остатке от 120 000 ₽ или с премиальной картой; категорий: 6 с премиальной картой, 7 у зарплатных, 8 у зарплатных премиальных"},
			{name: "Газпром Бонус «Плюс»", paid: true, capValue: "10000", capScope: "total", maxCategories: 6,
				notes: gpbAsOf + "; лимит 20 000 б при остатке от 120 000 ₽; категорий: 7 с премиальной картой, 8 у зарплатных, 9 у зарплатных премиальных"},
			{name: "Газпром Бонус «Премиум»", paid: true, capValue: "40000", capScope: "total", maxCategories: 7,
				notes: gpbAsOf + "; лимит от остатка не зависит; категорий: 8 с премиальной картой, 9 у зарплатных, 10 у зарплатных премиальных"},
		},
	},
	{
		bank: "МКБ", name: "Кешбэк", periodType: "quarter", selectionMode: "atomic",
		currencyKind: "points", pointsLabel: "баллы МКБ",
		// п. 3.4: a category chosen for the NEXT period runs from its first day,
		// one chosen inside the current period «действует с момента выбора» —
		// so activation is immediate, not next-day as summaries had it. The
		// opening has no fixed day: it is «дата установления Банком Категорий»,
		// observed landing on the 25th of the month before each quarter.
		midPeriodAdd: "paid", activation: "immediate",
		notes: mkbAsOf + "; баллами возвращают стоимость покупок прошлого месяца от 1 ₽ (1 б = 1 ₽), выплата до 20 числа; бонусируются покупки от 300 ₽ (кроме соц. карты); платная смена категории посреди квартала (п. 3.5), выбранная внутри квартала категория действует с момента выбора; ⚠️ с 30.06.25 банк следит, чтобы на повышенные категории приходилось не более 70% всех покупок, иначе ПЛ урезают",
		tiers: []tier{
			// The tariffs define five loyalty levels keyed on the service package.
			// «Стандарт» and «Выгодный» are both level 2 («any package»), kept
			// apart because bank_client rows may reference either. A salary or
			// pension credit adds one slot at every level — a per-period fact,
			// so it stays in the notes.
			{name: "Без пакета", capValue: "500", capScope: "total", maxCategories: 2,
				notes: mkbAsOf + "; уровень 1: карта без пакета услуг, 5% в 2 категориях; +1 категория при зачислении зарплаты или пенсии"},
			{name: "Стандарт", capValue: "3000", capScope: "total", maxCategories: 3,
				notes: mkbAsOf + "; уровень 2: любой пакет услуг, 5% в 3 категориях; +1 категория при зачислении зарплаты или пенсии"},
			{name: "Выгодный", capValue: "3000", capScope: "total", maxCategories: 3,
				notes: mkbAsOf + "; уровень 2, те же условия, что у «Стандарта»"},
			{name: "Премиальный без сегмента «Премиум»", capValue: "5000", capScope: "total", maxCategories: 4,
				notes: mkbAsOf + "; уровень 3: пакет «Премиальный» или «Зарплатная Премиум», сегмент «Премиум» не присвоен; 7% в 4 категориях; +1 категория при зачислении зарплаты или пенсии"},
			{name: "Премиальный", capValue: "20000", capScope: "total", maxCategories: 4,
				notes: mkbAsOf + "; уровень 4: тот же пакет с сегментом «Премиум» или «Премиум Плюс»; 7% в 4 категориях; +1 категория при зачислении зарплаты или пенсии"},
			{name: "Эксклюзивный", capValue: "50000", capScope: "total", maxCategories: 4,
				notes: mkbAsOf + "; уровень 5; 7% в 4 категориях; +1 категория при зачислении зарплаты или пенсии"},
		},
	},
	{
		// Таблица 2 is a sixteen-rung PRIORITY ladder, not a set of products: a
		// client matching several criteria gets exactly one — the highest
		// порядковый номер — except Детская СберКарта, which is pinned to rung 1
		// however else the holder qualifies (п. 2.1.7). Seeded here are the
		// distinct (slots, cap) shapes; rungs sharing a shape are listed in the
		// notes rather than duplicated as rows.
		bank: "СберБанк", name: "СберСпасибо", periodType: "calendar_month", selectionMode: "atomic",
		currencyKind: "points", pointsLabel: "бонусы СберСпасибо", opensDay: 28,
		// «Активация Категории» is per-period and one-shot; purchases in the
		// first 15 minutes after activating may not count (п. 2.1.9), which is
		// a delay no `activation` value expresses — recorded as immediate,
		// with the caveat in the notes.
		midPeriodAdd: "locked_after_first", activation: "immediate",
		notes: sberAsOf + "; предложение по активации категорий появляется в «Сбербанк Онлайн» с 00:00 28 числа предыдущего месяца, но не позднее 00:00 первого дня Расчетного периода (п. 23) — на практике набор чаще виден только с 1 числа;  Расчетный период = календарный месяц; начисление за каждые полные 100 ₽ с округлением вниз (п. 3.2.4); покупки в первые 15 минут после активации категории могут не учитываться (п. 2.1.9); ⚠️ курс бонуса к рублю устанавливается Уполномоченной компанией и в Правилах не зафиксирован",
		tiers: []tier{
			{name: "Детская СберКарта", capValue: "3000", capScope: "total", maxCategories: 2,
				notes: sberAsOf + "; категории назначаются банком, самостоятельная активация не требуется; приоритет 1 независимо от других критериев"},
			{name: "Карты Standart, Gold, Classic", capValue: "2000", capScope: "total", maxCategories: 3,
				notes: sberAsOf + "; по картам Momentum, МИР Моментальная, ПРО100, «Подари жизнь», Maestro и Visa Electron бонусы не начисляются (п. 3.9)"},
			{name: "СберКарта", capValue: "2000", capScope: "total", maxCategories: 3,
				notes: sberAsOf + "; либо владелец Платежного счета или Счёта кредитной карты: обычная Кредитная СберКарта — эта ступень"},
			{name: "Тарифный план «СберПрайм Зарплатный»", paid: true, capValue: "2000", capScope: "total", maxCategories: 4,
				notes: sberAsOf + "; 5 000 бонусов, если зарплатные зачисления за предыдущий месяц ≥ 70 000 ₽; та же ступень — ТП «Релиз» и ТП «Патриот»"},
			{name: "Тарифный план «СберПрайм Старт»", paid: true, capValue: "5000", capScope: "total", maxCategories: 4,
				notes: sberAsOf + "; либо пакет услуг «СберПрайм Старт Зарплатный»"},
			{name: "Карты с «большими бонусами»", capValue: "5000", capScope: "total", maxCategories: 5,
				notes: sberAsOf + "; премиальные пластики (Visa Infinite/Platinum, World MasterCard Elite/Black Edition, МИР Премиальная); Кредитная СберКарта — только полученная при перевыпуске Visa Signature или World MasterCard Black Edition"},
			{name: "Подписка СберПрайм", paid: true, capValue: "10000", capScope: "total", maxCategories: 5,
				notes: sberAsOf + "; та же ступень — ТП «Формула выгоды»"},
			{name: "Подписка СберПрайм+", paid: true, capValue: "15000", capScope: "total", maxCategories: 5, notes: sberAsOf},
			{name: "СберПремьер, уровни 1–3", capValue: "20000", capScope: "total", maxCategories: 5,
				notes: sberAsOf + "; пакет услуг «Премиальное обслуживание» уровней 1–3"},
			{name: "СберПервый, уровень 4", capValue: "50000", capScope: "total", maxCategories: 5,
				notes: sberAsOf + "; пакет услуг «Премиальное обслуживание» уровня 4; 20 000 бонусов для держателя дополнительной карты, а не владельца пакета"},
			{name: "СберПервый 5, Private Banking 6", capScope: "total", maxCategories: 6,
				notes: sberAsOf + "; пакет услуг «Премиальное обслуживание» уровней 5 и 6; лимит не установлен; на уровне 5 держателю дополнительной карты — 20 000 бонусов"},
			{name: "Sber Private Banking", capScope: "total", maxCategories: 6,
				notes: sberAsOf + "; лимит не установлен; категории назначаются банком, самостоятельная активация не требуется"},
			{name: "СберПервый (старый пакет)", capValue: "20000", capScope: "total", maxCategories: 5,
				notes: sberAsOf + "; отдельный пакет услуг «СберПервый», закрыт для новых клиентов"},
		},
	},
	{
		bank: "Т-Банк", name: "Кешбэк", periodType: "calendar_month", selectionMode: "incremental",
		currencyKind: "rub",
		// Filling a still-empty slot later is allowed; a TAKEN slot cannot be
		// swapped. No opensDay: the
		// help page says «выбрать категории можно в любой день в течение
		// календарного месяца», with next month's set offered «в конце» this one
		// — observed arriving on the 27th–28th every month since 2023, but the
		// bank publishes no date, so the note carries it and the field does not.
		midPeriodAdd: "allowed", activation: "immediate",
		notes: tbankAsOf + "; набор категорий на следующий месяц появляется в приложении около 27–28 числа (по наблюдениям 2023–2026, банк даты не публикует); выбрать можно в любой день месяца",
		tiers: []tier{
			// The subscription buys cap, not slots — 4 on every tier.
			{name: "Стандартный", capValue: "3000", capScope: "total", maxCategories: 4, notes: tbankAsOf},
			{name: "Pro", paid: true, capValue: "5000", capScope: "total", maxCategories: 4, notes: tbankAsOf},
			{name: "Premium", paid: true, capValue: "30000", capScope: "total", maxCategories: 4, notes: tbankAsOf},
			{name: "Private", paid: true, capValue: "100000", capScope: "total",
				notes: tbankAsOf + "; число категорий в условиях не указано"},
		},
	},
	{
		// A SEPARATE bank row, not a second programme under Яндекс Пэй. Both are
		// products of Яндекс Банк, but `bank` here means the cashback surface a user
		// actually deals with. Про carries its OWN 10 000-балл pool, and two pools
		// only model correctly as two bank_clients with independent periods, which
		// needs two banks.
		//
		// It also sidesteps a latent bug: the S3b policy lookup resolves
		// mid_period_add/activation with `where cpb.bank_id = cl.bank_id limit 1`,
		// unordered — a second programme under one bank would make it read an
		// arbitrary row.
		//
		// ⚠️ NOT a retail card: only партнёры Яндекс Про (Такси / Доставка / Смена,
		// RF citizenship) can hold it, and it doubles as their payout card. ⚠️ Its
		// «уровни» (Начальный/Базовый/Продвинутый) are IDENTIFICATION tiers set by
		// KYC depth and govern payment limits — the cashback terms are identical
		// across all three, so they are deliberately not modelled as program_tier.
		bank: "Яндекс Про", name: "Кешбэк", periodType: "calendar_month", selectionMode: "atomic",
		currencyKind: "points", pointsLabel: "Баллы Плюса", opensDay: 28,
		midPeriodAdd: "unknown", activation: "unknown",
		notes: yandexProAsOf + "; карта для исполнителей Яндекс Про, она же карта для выплат; выбор категорий с 28 числа, период — полный календарный месяц; ⚠️ кешбэк начисляется ТОЛЬКО за покупки вне сервисов Яндекса; ⚠️ балл = 1 ₽ скидки внутри сервисов Яндекса, в рубли не выводится; уровни Начальный/Базовый/Продвинутый — это ступени идентификации (лимиты хранения и трат), на кешбэк не влияют",
		tiers: []tier{
			// One tier: the card has no cashback levels at all. «Стандартный» is this
			// project's own label, as with Т-Банк's base level.
			{name: "Стандартный", capValue: "10000", capScope: "total", maxCategories: 6,
				notes: yandexProAsOf + "; до 30% в 6 категориях + постоянная строка «Все покупки»; баллы приходят в течение 21 дня, тратятся сразу"},
		},
	},
	{
		bank: "Совкомбанк", name: "Кешбэк", periodType: "calendar_month", selectionMode: "atomic",
		currencyKind: "rub",
		midPeriodAdd: "unknown", activation: "unknown",
		// No opensDay by construction: the period is anchored to each card's issue
		// date, so «the Nth of the month» describes nothing for this bank.
		//
		// ⚠️ periodType is «monthly cadence», NOT the calendar month: Совкомбанк
		// accounts caps per расчетный период, which runs from each card's issue
		// date. The start day belongs on bank_client.period_anchor_day (00033,
		// ADR-0009 §2); this row only says how LONG a period is.
		notes: sovcomAsOf + "; ⚠️ если выбрано меньше категорий, чем положено, кешбэк за период не начисляется вовсе (п. 3.11.3), а вне выбранных категорий его нет (п. 3.10.12); ⚠️ расчетный период у каждого клиента свой (от даты выдачи карты) — день начала задаётся в bank_client.period_anchor_day, а не здесь; «Халва» — отдельный продукт со своей ПЛ, здесь не отражён",
		tiers: []tier{
			{name: "Стандартный", capValue: "3000", capScope: "total", maxCategories: 3,
				notes: sovcomAsOf + "; до 15% в 3 категориях"},
			{name: "Подписка «Оптима»", paid: true, capValue: "5000", capScope: "total", maxCategories: 5,
				notes: sovcomAsOf + "; 399 ₽/мес; до 30% в 5 категориях"},
		},
	},
	{
		bank: "ОТП Банк", name: "Кешбэк", periodType: "calendar_month", selectionMode: "atomic",
		currencyKind: "points", pointsLabel: "баллы ОТП", opensDay: 25,
		// п. 2.2.2: the list is offered on the 25th for the following month and
		// the choice stays open «до последнего дня календарного месяца», with
		// points accruing «не ранее даты их выбора» — so a late pick pays from
		// the day it is made, never retroactively.
		midPeriodAdd: "allowed", activation: "immediate",
		// ⚠️ The offered set is RANDOM after a client's first two months — the
		// catalog below is a POOL no client ever sees whole (ADR-0009 §1).
		notes: otpAsOf + "; баллы 1:1 в рубли от 500 б, начисление по 10 числам; ⚠️ покупки округляются вниз до 100 ₽ — покупка за 99 ₽ не приносит ничего; ⚠️ после первых двух месяцев набор предлагаемых категорий случаен, каталог — это пул; лимит общий на все карты клиента, но дебетовая и кредитная не суммируются (в seed — дебетовые лимиты)",
		tiers: []tier{
			{name: "ОТП Карта", capValue: "3000", capScope: "total", maxCategories: 4,
				notes: otpAsOf + "; кредитная карта того же уровня — 1 000 б"},
			{name: "Зарплатный клиент", capValue: "5000", capScope: "total", maxCategories: 5,
				notes: otpAsOf + "; статус подтверждается зачислением от 1 ₽ до 19 числа прошлого месяца; кредитная — 1 000 б"},
			{name: "Premium Light", capValue: "5000", capScope: "total", maxCategories: 6,
				notes: otpAsOf + "; кредитная — 1 000 б"},
			{name: "Premium", paid: true, capValue: "20000", capScope: "total", maxCategories: 8,
				notes: otpAsOf + "; ⚠️ отдельный набор категорий, а не расширенный — пять строк доступны только здесь, и восемнадцать базовых недоступны; какие именно предлагают, зависит от остатка (≥2 млн ₽ → Супермаркеты и Искусство); кредитная — 3 000 б"},
			{name: "Private", paid: true, capValue: "100000", capScope: "total",
				notes: otpAsOf + "; категории не выбираются: 5% на все покупки, без округления до 100 ₽; кредитная — 3 000 б"},
		},
	},
	{
		bank: "МТС Деньги", name: "Кешбэк", periodType: "calendar_month", selectionMode: "atomic",
		currencyKind: "points", pointsLabel: "баллы МТС", opensDay: 25,
		// The rules are silent on timing; the bank's help page states it —
		// «категории на новый месяц открываются после 25 числа» and «ваш выбор
		// нельзя будет изменить до конца следующего месяца».
		midPeriodAdd: "locked_after_first", activation: "unknown",
		// ⚠️ Not МТС Банк — a different credit institution. The card is issued
		// by Экси Банк, and it is Экси Банк that runs this picker.
		notes: mtsAsOf + "; категории на новый месяц открываются после 25 числа, выбор нельзя изменить до конца следующего месяца; карту выпускает Экси Банк (не МТС Банк — это другая кредитная организация); ⚠️ баллы тратятся только в экосистеме МТС и только при активной подписке — для большинства клиентов они НЕ превращаются в рубли; части клиентов доступна компенсация покупок от 500 ₽ (1 б = 1 ₽), и это единственный путь обратно в деньги",
		tiers: []tier{
			{name: "Стандартный", capValue: "10000", capScope: "both", capPerCategory: "1000", maxCategories: 5,
				notes: mtsAsOf + "; до 30% в сервисах МТС, до 20% в остальных категориях; подписка МТС Premium 99 ₽ первый месяц, далее 349 ₽/мес"},
		},
	},
	{
		bank: "УБРиР", name: "Кешбэк", periodType: "calendar_month", selectionMode: "atomic",
		currencyKind: "rub", opensDay: 25,
		midPeriodAdd: "locked_after_first", activation: "immediate",
		// ⚠️ `activation: immediate` is an approximation the document does not
		// quite support: chosen BEFORE the period → retroactive to the 1st;
		// chosen DURING it → from the moment of confirmation (п. 3.4). Neither
		// `immediate` nor `next_day` says that. ADR-0009 §5 keeps it as text.
		notes: ubrrAsOf + "; карта «Моя Жизнь»; выбор открывается 25 числа, подтверждённые категории изменению не подлежат (п. 3.5), без выбора кешбэка нет вовсе кроме Транспорта и Онлайн-покупок (п. 3.11); ⚠️ активация: выбрано до начала месяца → с 1 числа, выбрано внутри месяца → с момента подтверждения; ⚠️ кешбэк только при обороте от 5 000 ₽/мес (ЖКХ в оборот не входит) и с покупок от 200 ₽; ⚠️ у части строк условие ежедневного остатка от 10 000 ₽ в течение 20 дней, а при нехватке остатка оплачиваются категории с наибольшим оборотом, при равном — случайно (п. 3.12)",
		tiers: []tier{
			{name: "Базовый", capValue: "3000", capScope: "both", capPerCategory: "500", maxCategories: 3,
				notes: ubrrAsOf + "; ⚠️ банк устанавливает 3 ИЛИ 4 категории на каждый расчетный месяц (пп. 3.2, 3.7) — здесь базовое значение, фактическое пишется в offer_period.max_categories_override; «Оплата ЖКУ» — не более 250 ₽"},
			{name: "Подписка «Моя жизнь+»", paid: true, capValue: "5000", capScope: "total", maxCategories: 3,
				notes: ubrrAsOf + "; 329 ₽/мес; открывает 10% на онлайн-покупки (до 600 ₽/мес); лимит на категорию — до 5 000 ₽ вместо 500 ₽, кроме «Оплаты ЖКУ» (250 ₽) и «Бубль Гум онлайн» (3 000 ₽)"},
		},
	},
	{
		bank: "Примсоцбанк", name: "Кешбэк", periodType: "calendar_month", selectionMode: "atomic",
		currencyKind: "rub", opensDay: 25,
		// п. 5.1: the choice for the next month opens on the 25th.
		midPeriodAdd: "unknown", activation: "unknown",
		notes: pskbAsOf + "; выбор категорий открывается 25 числа на следующий месяц (п. 5.1), подтверждённые категории не меняются (п. 5.2); выплата до 15 числа, учёт по дате покупки; ⚠️ кешбэк за каждые полные 100 ₽ покупки (п. 4.28), кроме общественного транспорта — там 4 ₽ за поездку от 25 ₽; ⚠️ если за прошлый месяц на выбранные категории пришлось 80% покупок и больше, ставки в них умножаются на 0,8 (п. 4.16), кроме общественного транспорта; список категорий одинаков для всех клиентов",
		tiers: []tier{
			{name: "Стандартный", capValue: "2500", capScope: "both", capPerCategory: "1000", maxCategories: 4,
				notes: pskbAsOf + "; лимит на категорию действует лишь на часть строк"},
			{name: "Зарплатный", capValue: "3500", capScope: "both", capPerCategory: "1000", maxCategories: 5,
				notes: pskbAsOf + "; зарплата в банке не менее трёх месяцев; пятая категория — из отдельного набора из трёх"},
			{name: "Премиальный", paid: true, capValue: "5000", capScope: "both", capPerCategory: "1500", maxCategories: 4,
				notes: pskbAsOf + "; тарифы «Персона» и «Премиум плюс Зарплатный»; зарплатным клиентам доступна ещё одна категория"},
			{name: "Персона Мир Supreme", paid: true, capValue: "10000", capScope: "both", capPerCategory: "1500", maxCategories: 4,
				notes: pskbAsOf + "; тот же лимит у тарифа «Мир Supreme-Зарплатный»; зарплатным клиентам доступна ещё одна категория"},
			// «Кэш+» (299 ₽/мес) raises the monthly cap to a figure that depends on
			// the tariff and adds one category, so each combination is a level.
			{name: "Подписка «Кэш+»", paid: true, capValue: "5000", capScope: "both", capPerCategory: "1000", maxCategories: 5,
				notes: pskbAsOf + "; 299 ₽/мес; действует с 1 числа месяца после подключения; тот же лимит у зарплатных клиентов, у них ещё одна категория"},
			{name: "Премиальный с подпиской «Кэш+»", paid: true, capValue: "7000", capScope: "both", capPerCategory: "1500", maxCategories: 5,
				notes: pskbAsOf + "; тарифы «Персона» и «Премиум плюс Зарплатный»; 299 ₽/мес"},
			{name: "Персона Мир Supreme с подпиской «Кэш+»", paid: true, capValue: "15000", capScope: "both", capPerCategory: "1500", maxCategories: 5,
				notes: pskbAsOf + "; 299 ₽/мес"},
		},
	},
	{
		bank: "Банк Синара", name: "Кешбэк", periodType: "calendar_month", selectionMode: "atomic",
		currencyKind: "points", pointsLabel: "баллы Синары",
		// opensDay stays unset on purpose: the published rule is relative —
		// «за 5 календарных дней до начала нового месяца» — so the day of month
		// moves with the month's length (27th in a 31-day month, 24th in February).
		midPeriodAdd: "unknown", activation: "immediate",
		notes: sinaraAsOf + "; выбор открывается за 5 календарных дней до начала месяца (24–27 числа, по длине месяца); до начала месяца выбор можно менять, после — нет (п. 4.3); карта «Та Самая», 4 категории из 11, список одинаков для всех клиентов; ⚠️ баллы меняются на рубли 1:1 ТОЛЬКО от 1 000 б — заработанное ниже порога нереализуемо; у кредитной карты своя ПЛ (1 категория с разбавлением 70/30, новые карты не выдают)",
		tiers: []tier{
			{name: "Стандартный", capValue: "3000", capScope: "total", maxCategories: 4,
				notes: sinaraAsOf + "; до 15%; первые 3 месяца +5% по всем категориям в рамках продлеваемой акции"},
			{name: "Опция «Можно больше»", paid: true, capValue: "5000", capScope: "total", maxCategories: 4,
				notes: sinaraAsOf + "; 599 ₽/мес; ⚠️ покупает лимит, но не слоты — 4 категории на обеих ступенях"},
		},
	},
	{
		// The client picks points or rubles for every month, with lower percents
		// in rubles. Points are the currency of a month without a choice, and the
		// one the gift categories always pay in.
		bank: "WB Банк", name: "Кешбэк", periodType: "calendar_month", selectionMode: "atomic",
		currencyKind: "points", currencyChoice: true, pointsLabel: "баллы ВБ",
		// opensDay stays unset: the rules only promise that the choice opens by
		// 23:59 on the last day of the month before.
		midPeriodAdd: "allowed", activation: "immediate",
		notes: wbAsOf + "; 4 категории на месяц; оставшиеся можно добрать в течение месяца, они действуют с момента подтверждения, подтверждённые не меняются; на каждый месяц выбирается вид вознаграждения — баллы ВБ или рубли, в рублях процент обычно ниже; ⚠️ за покупки на Wildberries кешбэка нет; оплата по QR-коду через СБП кешбэк даёт; «На всё» занимает место и не складывается с выбранной категорией; выплата в течение 10 рабочих дней следующего месяца",
		tiers: []tier{
			// The bank has no levels; «Стандартный» is this project's own label.
			{name: "Стандартный", capValue: "3000", capScope: "total", maxCategories: 4,
				notes: wbAsOf + "; лимит общий для баллов и рублей, подарочные категории входят в него; у отдельных категорий банк может поставить свой лимит"},
		},
	},
}

// Reference-only banks: no programs seeded.
var extraBanks = []string{}

// Emoji are the picker's UI icons.
var canonicalCategories = [][3]string{
	{"supermarkets", "Супермаркеты", "🛒"},
	{"restaurants", "Кафе и рестораны", "🍽️"},
	{"fastfood", "Фастфуд", "🍔"},
	{"gas-stations", "АЗС", "⛽"},
	{"pharmacies", "Аптеки", "💊"},
	{"taxi", "Такси", "🚕"},
	{"transport", "Транспорт", "🚌"},
	{"travel", "Путешествия", "🧳"},
	{"auto", "Авто", "🚗"},
	{"car-rental", "Аренда авто", "🚙"},
	{"home-repair", "Дом и ремонт", "🏠"},
	{"pets", "Животные", "🐾"},
	{"books", "Книги", "📚"},
	{"utilities", "Коммунальные услуги", "💡"},
	{"beauty", "Красота", "💅"},
	{"education", "Образование", "🎓"},
	{"clothes", "Одежда и обувь", "👕"},
	{"subscriptions", "Подписки", "🔁"},
	{"entertainment", "Развлечения", "🎉"},
	{"telecom", "Связь, интернет и ТВ", "📡"},
	{"sport-goods", "Спортивные товары", "⚽"},
	{"electronics", "Техника", "💻"},
	{"flowers", "Цветы", "💐"},
	{"digital-goods", "Цифровые товары", "🎮"},
	{"kids", "Детские товары", "🧸"},
	{"jewelry", "Ювелирные изделия", "💍"},
	{"marketplaces", "Маркетплейсы", "📦"},
	{"medicine", "Медицина", "🩺"},
	{"charity", "Благотворительность", "🤝"},
	{"all-purchases", "Все покупки", "🧾"},
	// Additions from the category taxonomy.
	{"avia-tickets", "Авиабилеты", "✈️"},
	{"rail-tickets", "Ж/д билеты", "🚆"},
	{"hotels", "Отели", "🏨"},
	{"travel-agencies", "Турагентства", "🗺️"},
	{"duty-free", "Duty Free", "🛫"},
	{"auto-parts", "Автозапчасти", "🔧"},
	{"auto-services", "Автоуслуги", "🛠️"},
	{"car-purchase", "Покупка авто", "🚘"},
	{"toll-roads", "Платные дороги", "🛣️"},
	{"cosmetics", "Косметика и парфюмерия", "💄"},
	{"accessories", "Аксессуары", "👜"},
	{"online-cinema", "Онлайн-кинотеатры", "📺"},
	{"culture", "Культура и искусство", "🎭"},
	{"cinema", "Кино и театры", "🎬"},
	{"music", "Музыка", "🎵"},
	{"active-leisure", "Активный отдых и фитнес", "🏋️"},
	{"health", "Здоровье", "❤️"},
	{"health-goods", "Товары для здоровья", "🩹"},
	{"alcohol", "Алкоголь", "🍷"},
	{"hobby", "Хобби", "🎨"},
	{"insurance", "Страхование", "🛡️"},
	{"household-services", "Бытовые услуги", "🧺"},
	{"photo-video", "Фото и видео", "📷"},
	{"souvenirs", "Сувениры", "🎁"},
	{"fines", "Штрафы", "🚨"},
}

// Known raw-title aliases. Banks whose exact raw titles are not known yet
// have none; the table grows inline (S1).
var aliases = []struct{ bank, raw, slug string }{
	{"Альфа-Банк", "Продукты", "supermarkets"},
	{"Альфа-Банк", "Супермаркеты", "supermarkets"},
	{"Альфа-Банк", "АЗС", "gas-stations"},
	{"Альфа-Банк", "Аптеки", "pharmacies"},
	{"Альфа-Банк", "Кафе и рестораны", "restaurants"},
	{"Альфа-Банк", "Рестораны", "restaurants"},
	{"Альфа-Банк", "Фастфуд", "fastfood"},
	{"Альфа-Банк", "Фастфуд, кафе, рестораны", "restaurants"},
	{"Альфа-Банк", "Такси", "taxi"},
	{"Альфа-Банк", "Транспорт", "transport"},
	{"Альфа-Банк", "Путешествия", "travel"},
	{"Альфа-Банк", "Авто", "auto"},
	{"Альфа-Банк", "Аренда авто", "car-rental"},
	{"Альфа-Банк", "Дом и ремонт", "home-repair"},
	{"Альфа-Банк", "Животные", "pets"},
	{"Альфа-Банк", "Книги", "books"},
	{"Альфа-Банк", "Красота", "beauty"},
	{"Альфа-Банк", "Образование", "education"},
	{"Альфа-Банк", "Одежда и обувь", "clothes"},
	{"Альфа-Банк", "Подписки", "subscriptions"},
	{"Альфа-Банк", "Развлечения", "entertainment"},
	{"Альфа-Банк", "Связь, интернет и ТВ", "telecom"},
	{"Альфа-Банк", "Спортивные товары", "sport-goods"},
	{"Альфа-Банк", "Техника", "electronics"},
	{"Альфа-Банк", "Цветы", "flowers"},
	{"Альфа-Банк", "Цифровые товары", "digital-goods"},
	{"Ozon Банк", "Продукты", "supermarkets"},
	{"Ozon Банк", "Аптеки", "pharmacies"},
	{"Ozon Банк", "Кафе и Рестораны", "restaurants"},
	{"Ozon Банк", "Фастфуд", "fastfood"},
	// Additions from the category taxonomy — documented raw titles only;
	// service/partner rows stay alias-less by design.
	{"Альфа-Банк", "Продукты (Супермаркеты)", "supermarkets"},
	{"Альфа-Банк", "Фастфуд, кафе и рестораны", "restaurants"},
	{"Альфа-Банк", "За все покупки", "all-purchases"},
	{"Альфа-Банк", "Маркетплейсы", "marketplaces"},
	{"Альфа-Банк", "Медицинские услуги", "medicine"},
	{"Альфа-Банк", "Детские товары", "kids"},
	{"Альфа-Банк", "Ювелирные изделия", "jewelry"},
	{"Альфа-Банк", "Автозапчасти", "auto-parts"},
	{"Альфа-Банк", "Автоуслуги", "auto-services"},
	{"Альфа-Банк", "Покупка авто", "car-purchase"},
	{"Альфа-Банк", "Аксессуары", "accessories"},
	{"Альфа-Банк", "Активный отдых", "active-leisure"},
	{"Альфа-Банк", "Алкоголь", "alcohol"},
	{"Альфа-Банк", "Хобби", "hobby"},
	{"Альфа-Банк", "Культура и искусство", "culture"},
	{"Альфа-Банк", "Здоровье", "health"},
	{"Альфа-Банк", "Товары для здоровья", "health-goods"},
	{"Ozon Банк", "Супермаркеты", "supermarkets"},
	{"Ozon Банк", "Рестораны", "restaurants"},
	{"Ozon Банк", "Топливо и АЗС", "gas-stations"},
	{"Ozon Банк", "Топливо и автомобильные заправочные станции", "gas-stations"},
	{"Ozon Банк", "Такси", "taxi"},
	{"Ozon Банк", "Транспорт", "transport"},
	{"Ozon Банк", "Каршеринг", "car-rental"},
	{"Ozon Банк", "Аренда автомобилей", "car-rental"},
	{"Ozon Банк", "Автоуслуги", "auto-services"},
	{"Ozon Банк", "Автомобильные услуги", "auto-services"},
	{"Ozon Банк", "Авиабилеты", "avia-tickets"},
	{"Ozon Банк", "ЖД билеты", "rail-tickets"},
	{"Ozon Банк", "Железнодорожные билеты", "rail-tickets"},
	{"Ozon Банк", "Отели", "hotels"},
	{"Ozon Банк", "Турагентства", "travel-agencies"},
	{"Ozon Банк", "Магазины беспошлинной торговли - Duty Free", "duty-free"},
	{"Ozon Банк", "VIP-залы", "travel"},
	{"Ozon Банк", "Круизы", "travel"},
	{"Ozon Банк", "Салоны красоты и СПА", "beauty"},
	{"Ozon Банк", "Салоны красоты и SPA", "beauty"},
	{"Ozon Банк", "Косметика", "cosmetics"},
	{"Ozon Банк", "Косметика и парфюмерия", "cosmetics"},
	{"Ozon Банк", "Дом и ремонт", "home-repair"},
	{"Ozon Банк", "Дом, ремонт", "home-repair"},
	{"Ozon Банк", "Ветклиники и зоомагазины", "pets"},
	{"Ozon Банк", "Зоотовары", "pets"},
	{"Ozon Банк", "Ветеринарные клиники", "pets"},
	{"Ozon Банк", "Искусство", "culture"},
	{"Ozon Банк", "Выставки и музеи", "culture"},
	{"Ozon Банк", "Книги", "books"},
	{"Ozon Банк", "Кино", "cinema"},
	{"Ozon Банк", "Развлечения", "entertainment"},
	{"Ozon Банк", "Всё для геймеров", "entertainment"},
	{"Ozon Банк", "Фитнес", "active-leisure"},
	{"Ozon Банк", "Медицинские клиники", "medicine"},
	{"Ozon Банк", "Медицинские клиники и эстетическая медицина", "medicine"},
	{"Ozon Банк", "Медицинские услуги", "medicine"},
	{"Ozon Банк", "Стоматология", "medicine"},
	{"Ozon Банк", "Музыка", "music"},
	{"Ozon Банк", "Музыкальные инструменты", "music"},
	{"Ozon Банк", "Электроника и бытовая техника", "electronics"},
	{"Ozon Банк", "Связь и Интернет", "telecom"},
	{"Ozon Банк", "Химчистки", "household-services"},
	{"Ozon Банк", "Фото и видео", "photo-video"},
	{"Ozon Банк", "Фото/Видео", "photo-video"},
	{"Ozon Банк", "Сувениры", "souvenirs"},
	{"Ozon Банк", "Цветы", "flowers"},
	{"Ozon Банк", "Спорттовары", "sport-goods"},
	{"Ozon Банк", "Одежда и обувь", "clothes"},
	{"Ozon Банк", "Одежда, обувь", "clothes"},
	{"Ozon Банк", "Товары для детей", "kids"},
	{"Ozon Банк", "Ювелирные изделия", "jewelry"},
	{"Ozon Банк", "ЖКХ", "utilities"},
	{"Ozon Банк", "Образование", "education"},
	{"Ozon Банк", "Все покупки", "all-purchases"},
	{"Ozon Банк", "На все покупки", "all-purchases"}, // 2024 loyalty PDF wording; app says «Все покупки»
	{"Ozon Банк", "Стандартный кешбэк 1%", "all-purchases"},
	{"ВТБ", "Супермаркеты", "supermarkets"},
	{"ВТБ", "Аптеки", "pharmacies"},
	{"ВТБ", "Здоровье", "health"},
	{"ВТБ", "Кафе и рестораны", "restaurants"},
	{"ВТБ", "Одежда и обувь", "clothes"},
	{"ВТБ", "Детские товары", "kids"},
	{"ВТБ", "Транспорт", "transport"},
	{"ВТБ", "Такси", "taxi"},
	{"ВТБ", "Аренда авто", "car-rental"},
	{"ВТБ", "Красота", "beauty"},
	{"ВТБ", "Электроника", "electronics"},
	{"ВТБ", "Авиабилеты", "avia-tickets"},
	{"ВТБ", "Duty Free", "duty-free"},
	{"ВТБ", "Отели", "hotels"},
	{"ВТБ", "Ж/д билеты", "rail-tickets"},
	{"ВТБ", "Турагентства", "travel-agencies"},
	{"ВТБ", "АЗС", "gas-stations"},
	{"ВТБ", "Автоуслуги", "auto-services"},
	{"ВТБ", "Платные дороги", "toll-roads"},
	{"ВТБ", "Дом и ремонт", "home-repair"},
	{"ВТБ", "Образование", "education"},
	{"ВТБ", "Фитнес", "active-leisure"},
	{"ВТБ", "Спортивные товары", "sport-goods"},
	{"ВТБ", "Страхование", "insurance"},
	{"ВТБ", "Бытовые услуги", "household-services"},
	{"ВТБ", "Цветы", "flowers"},
	{"ВТБ", "Украшения и бижутерия", "jewelry"},
	{"ВТБ", "Зоотовары", "pets"},
	{"ВТБ", "Цифровой контент", "digital-goods"},
	{"ВТБ", "Развлечения", "entertainment"},
	{"ВТБ", "Театры и кино", "cinema"},
	{"ВТБ", "Услуги ЖКХ", "utilities"},
	{"ВТБ", "Алкоголь", "alcohol"},
	{"ВТБ", "Искусство", "culture"},
	{"ВТБ", "Книги и канцтовары", "books"},
	{"ВТБ", "Маркетплейсы", "marketplaces"},
	{"ВТБ", "Продажа авто", "car-purchase"},
	{"ВТБ", "Услуги связи", "telecom"},
	{"ВТБ", "Все покупки", "all-purchases"},
	{"ВТБ", "Все остальные покупки", "all-purchases"},
	{"Т-Банк", "Автоуслуги", "auto-services"},
	{"Т-Банк", "Заправки", "gas-stations"},
	{"Т-Банк", "Платные дороги", "toll-roads"},
	{"Т-Банк", "Животные", "pets"},
	{"Т-Банк", "Ремонт и мебель", "home-repair"},
	{"Т-Банк", "Кино", "cinema"},
	{"Т-Банк", "Онлайн-кинотеатры", "online-cinema"},
	{"Т-Банк", "Развлечения", "entertainment"},
	{"Т-Банк", "Цифровые товары", "digital-goods"},
	{"Т-Банк", "Косметика", "cosmetics"},
	{"Т-Банк", "Красота", "beauty"},
	{"Т-Банк", "Аптеки", "pharmacies"},
	{"Т-Банк", "Рестораны", "restaurants"},
	{"Т-Банк", "Супермаркеты", "supermarkets"},
	{"Т-Банк", "Фастфуд", "fastfood"},
	{"Т-Банк", "Искусство", "culture"},
	{"Т-Банк", "Музыка", "music"},
	{"Т-Банк", "Образование", "education"},
	{"Т-Банк", "Книги и канцтовары", "books"},
	{"Т-Банк", "Авиабилеты", "avia-tickets"},
	{"Т-Банк", "Ж/д билеты", "rail-tickets"},
	{"Т-Банк", "Duty Free", "duty-free"},
	{"Т-Банк", "Спорттовары", "sport-goods"},
	{"Т-Банк", "Тренировки", "active-leisure"},
	{"Т-Банк", "Каршеринг", "car-rental"},
	{"Т-Банк", "Местный транспорт", "transport"},
	{"Т-Банк", "Самокаты", "transport"},
	{"Т-Банк", "Такси", "taxi"},
	{"Т-Банк", "Гаджеты и техника", "electronics"},
	{"Т-Банк", "Детские товары", "kids"},
	{"Т-Банк", "Маркетплейсы", "marketplaces"},
	{"Т-Банк", "Одежда и обувь", "clothes"},
	{"Т-Банк", "Подарки и творчество", "hobby"},
	{"Т-Банк", "Цветы", "flowers"},
	{"Т-Банк", "Все покупки", "all-purchases"},
	// The «… в Городе» family maps to NO canonical — see the catalog block
	// below; aliasing them would make the lookup promise the rate at any
	// АЗС / supermarket.
	{"Яндекс Пэй", "Кафе, бары и рестораны", "restaurants"},
	{"Яндекс Пэй", "Кафе, рестораны и бары", "restaurants"}, // 2026-07 rules wording; app says «бары и рестораны»
	{"Яндекс Пэй", "Образование", "education"},
	{"Яндекс Пэй", "Одежда и обувь", "clothes"},
	{"Яндекс Пэй", "Развлечения", "entertainment"},
	{"Яндекс Пэй", "Городской транспорт", "transport"},
	{"Яндекс Пэй", "Цветы", "flowers"},
	{"Яндекс Пэй", "Аптеки", "pharmacies"},
	{"Яндекс Пэй", "Товары для дома", "home-repair"},
	{"Яндекс Пэй", "Красота", "beauty"},
	{"Яндекс Пэй", "Спорт и фитнес", "active-leisure"},
	{"Яндекс Пэй", "Медицина", "medicine"},
	{"Яндекс Пэй", "Супермаркеты", "supermarkets"},
	{"Яндекс Пэй", "Кино", "cinema"},
	{"Яндекс Пэй", "Автоуслуги", "auto-services"},
	{"Яндекс Пэй", "Онлайн-кинотеатры", "online-cinema"},
	{"Яндекс Пэй", "Питомцы", "pets"},
	{"Яндекс Пэй", "Книги", "books"},
	{"Яндекс Пэй", "Электроника и бытовая техника", "electronics"},
	{"Яндекс Пэй", "Ювелирные изделия", "jewelry"},
	{"Яндекс Пэй", "Платные дороги и парковки", "toll-roads"},
	{"Яндекс Пэй", "Товары для детей", "kids"},
	{"Яндекс Пэй", "АЗС", "gas-stations"},
	{"Яндекс Пэй", "Все покупки", "all-purchases"},
	// МКБ
	{"МКБ", "на все покупки", "all-purchases"},
	{"МКБ", "на АЗС", "gas-stations"},
	{"МКБ", "Такси", "taxi"},
	{"МКБ", "Городской транспорт", "transport"},
	{"МКБ", "Каршеринг", "car-rental"},
	{"МКБ", "Автопутешествия", "toll-roads"},
	{"МКБ", "Спортивные клубы", "active-leisure"},
	{"МКБ", "Бытовые услуги", "household-services"},
	{"МКБ", "Детские товары", "kids"},
	{"МКБ", "Домашние питомцы", "pets"},
	{"МКБ", "Салоны красоты и барбершопы", "beauty"},
	{"МКБ", "Дьюти-фри", "duty-free"},
	{"МКБ", "Развлечения", "entertainment"},
	{"МКБ", "Кино и театры", "cinema"},
	{"МКБ", "Видеоигры", "digital-goods"},
	{"Яндекс Пэй", "На всё", "all-purchases"}, // 2026-07 rules wording; app says «Все покупки»
}

// Seeded titles that were later renamed/retired: the refresh upsert keys on
// (bank, title), so a rename leaves the old row behind — this list removes
// it from existing DBs. A row some recorded menu cites cannot be deleted
// (00039); it is deactivated instead, which keeps it out of the picker while
// the menu goes on reading and ranking as recorded.
var retiredBankCategories = []struct{ bank, title string }{
	{"Т-Банк", "Бензин в городе"}, // → «Топливо в Городе»
	// Titles the app renders differently from the rules documents. The
	// right-hand side is the current wording.
	{"Т-Банк", "Топливо в городе"},           // → «Топливо в Городе»
	{"Т-Банк", "Шоппинг в городе"},           // → «Шопинг в Городе»
	{"Ozon Банк", "На все покупки"},          // → «Все покупки»
	{"Яндекс Пэй", "На всё"},                 // → «Все покупки»
	{"Яндекс Пэй", "Кафе, рестораны и бары"}, // → «Кафе, бары и рестораны»
	{"Яндекс Пэй", "Сервис «Яндекс Маркет»"}, // → «Яндекс Маркет»
	{"Яндекс Пэй", "Подписка Яндекс Плюс"},   // → «Яндекс Плюс»
}

// Aliases seeded for titles that turned out not to exist: same problem as
// retiredBankCategories, one table down (a stale alias would keep resolving a
// raw title nobody can enter).
var retiredAliases = []struct{ bank, raw string }{
	{"Т-Банк", "Бензин в городе"},
	// The «… в Городе» family lost its canonical mappings; the aliases have to
	// go too, or a raw title typed into a period would still resolve to
	// АЗС / Супермаркеты / Автоуслуги.
	{"Т-Банк", "Топливо в Городе"},
	{"Т-Банк", "Топливо в городе"},
	{"Т-Банк", "Супермаркеты в Городе"},
	{"Т-Банк", "Автосервисы в Городе"},
	// Paid in the bank's app only: a typed title must not promise the rate
	// anywhere else.
	{"Альфа-Банк", "Коммунальные услуги"},
	{"Альфа-Банк", "Штрафы ГАИ"},
}

// Brand colors for UI bank tinting.
var bankColors = map[string]string{
	"Альфа-Банк":  "#EF3124",
	"ВТБ":         "#0A2896",
	"Ozon Банк":   "#005BFF",
	"Яндекс Пэй":  "#FC3F1D",
	"Газпромбанк": "#10069F",
	"МКБ":         "#E31E24",
	"СберБанк":    "#21A038",
	"Т-Банк":      "#FFDD2D",
	// Read off the background of each bank's own logo in web/src/assets/banks:
	// the color tints the two-letter chip that stands in for that very logo, so
	// matching the icon's own background makes the fallback look like a
	// placeholder for the mark instead of an unrelated square.
	"Совкомбанк":  "#213A8B",
	"ОТП Банк":    "#C3FF0B",
	"УБРиР":       "#CC163F",
	"Примсоцбанк": "#BEA980",
	"Банк Синара": "#E40134",
	// МТС Деньги's icon is a gradient (#FD2D42 → #E8001F), and a chip takes one
	// flat color — this is the midpoint of the two stops, not a value the brand
	// states anywhere.
	"МТС Деньги": "#F21630",
	"Яндекс Про": "#FFC806",
	"WB Банк":    "#FF22CC",
}

type bankCategory struct {
	bank, title, slug, kind, emoji string
	inactive                       bool // seeded hidden; the insert-only active flag stays an operator control afterwards
	returned                       bool // was in retiredBankCategories once: shown again where that seed had hidden it
}

// Per-bank picker catalogs: the currently selectable menu rows. slug "" =
// canonical-less service/channel row — still ordinary kind=regular (special
// is for granted bonus mechanics like Пятница/колесо, never catalog rows);
// emoji "" = inherit the canonical's.
var bankCategories = []bankCategory{
	// Альфа-Банк
	{bank: "Альфа-Банк", title: "Продукты", slug: "supermarkets"},
	// A row of its own beside «Продукты», with a different MCC set.
	{bank: "Альфа-Банк", title: "Супермаркеты", slug: "supermarkets", returned: true},
	{bank: "Альфа-Банк", title: "Кафе и рестораны", slug: "restaurants"},
	{bank: "Альфа-Банк", title: "Фастфуд", slug: "fastfood"},
	{bank: "Альфа-Банк", title: "АЗС", slug: "gas-stations"},
	{bank: "Альфа-Банк", title: "Аптеки", slug: "pharmacies"},
	{bank: "Альфа-Банк", title: "Такси", slug: "taxi"},
	{bank: "Альфа-Банк", title: "Транспорт", slug: "transport"},
	{bank: "Альфа-Банк", title: "Путешествия", slug: "travel"},
	{bank: "Альфа-Банк", title: "Аренда авто", slug: "car-rental"},
	{bank: "Альфа-Банк", title: "Авто", slug: "auto"},
	{bank: "Альфа-Банк", title: "Автозапчасти", slug: "auto-parts"},
	{bank: "Альфа-Банк", title: "Автоуслуги", slug: "auto-services"},
	{bank: "Альфа-Банк", title: "Дом и ремонт", slug: "home-repair"},
	{bank: "Альфа-Банк", title: "Животные", slug: "pets"},
	{bank: "Альфа-Банк", title: "Книги", slug: "books"},
	{bank: "Альфа-Банк", title: "Красота", slug: "beauty"},
	{bank: "Альфа-Банк", title: "Образование", slug: "education"},
	{bank: "Альфа-Банк", title: "Одежда и обувь", slug: "clothes"},
	{bank: "Альфа-Банк", title: "Подписки", slug: "subscriptions"},
	{bank: "Альфа-Банк", title: "Развлечения", slug: "entertainment"},
	{bank: "Альфа-Банк", title: "Связь, интернет и ТВ", slug: "telecom"},
	{bank: "Альфа-Банк", title: "Спортивные товары", slug: "sport-goods"},
	{bank: "Альфа-Банк", title: "Активный отдых", slug: "active-leisure"},
	{bank: "Альфа-Банк", title: "Техника", slug: "electronics"},
	{bank: "Альфа-Банк", title: "Цветы", slug: "flowers"},
	{bank: "Альфа-Банк", title: "Цифровые товары", slug: "digital-goods"},
	{bank: "Альфа-Банк", title: "Детские товары", slug: "kids"},
	{bank: "Альфа-Банк", title: "Ювелирные изделия", slug: "jewelry"},
	{bank: "Альфа-Банк", title: "Маркетплейсы", slug: "marketplaces"},
	{bank: "Альфа-Банк", title: "Медицинские услуги", slug: "medicine"},
	{bank: "Альфа-Банк", title: "Здоровье", slug: "health"},
	{bank: "Альфа-Банк", title: "Алкоголь", slug: "alcohol"},
	{bank: "Альфа-Банк", title: "За все покупки", slug: "all-purchases"},
	{bank: "Альфа-Банк", title: "Альфа-Тревел", emoji: "🧳"},
	{bank: "Альфа-Банк", title: "Альфа-Заправки", emoji: "⛽"},
	{bank: "Альфа-Банк", title: "Альфа-Маркет", emoji: "🛍️"},
	{bank: "Альфа-Банк", title: "Альфа-Афиша", emoji: "🎟️"},
	// Paid in the bank's app or on its site only; a СБП payment does not count.
	{bank: "Альфа-Банк", title: "Коммунальные услуги", emoji: "💡"},
	{bank: "Альфа-Банк", title: "Штрафы ГАИ", emoji: "🚨"},
	{bank: "Альфа-Банк", title: "Интернет", emoji: "🌐"},
	{bank: "Альфа-Банк", title: "Налоги", emoji: "🏛️"},
	{bank: "Альфа-Банк", title: "Транспортные карты", emoji: "🚇"},
	{bank: "Альфа-Банк", title: "На связь Билайн", emoji: "📶"},
	{bank: "Альфа-Банк", title: "Яндекс Еда", emoji: "🍱"},
	{bank: "Альфа-Банк", title: "Яндекс Плюс", emoji: "➕"},
	{bank: "Альфа-Банк", title: "Яндекс Такси", emoji: "🚖"},
	{bank: "Альфа-Банк", title: "Деливери", emoji: "🛵"},
	{bank: "Альфа-Банк", title: "KASSIR.RU", emoji: "🎫"},
	{bank: "Альфа-Банк", title: "Подели", emoji: "💳"},
	// Own services, and shops the menu offers as categories that take a slot.
	// No canonical: the rate holds in that shop or service only.
	{bank: "Альфа-Банк", title: "Рестораны в городе", emoji: "🍽️"},
	{bank: "Альфа-Банк", title: "Авиа в Тревел", emoji: "✈️"},
	{bank: "Альфа-Банк", title: "Отели в Тревел", emoji: "🏨"},
	{bank: "Альфа-Банк", title: "Ж/Д в Тревел", emoji: "🚆"},
	{bank: "Альфа-Банк", title: "Альфа-Подписки", emoji: "⭐"},
	{bank: "Альфа-Банк", title: "ВкусВилл", emoji: "🥬"},
	{bank: "Альфа-Банк", title: "Глобус", emoji: "🛒"},
	{bank: "Альфа-Банк", title: "Детский мир", emoji: "🧸"},
	{bank: "Альфа-Банк", title: "Перекрёсток доставка", emoji: "🛒"},
	{bank: "Альфа-Банк", title: "Перекрёсток оффлайн", emoji: "🛒"},
	{bank: "Альфа-Банк", title: "Пятёрочка", emoji: "🛒"},
	{bank: "Альфа-Банк", title: "Дикси Доставка", emoji: "🛒"},
	{bank: "Альфа-Банк", title: "Купер", emoji: "🛵"},
	{bank: "Альфа-Банк", title: "Реми/РемиСити", emoji: "🛒"},
	{bank: "Альфа-Банк", title: "Здравсити, Ригла", emoji: "💊"},
	{bank: "Альфа-Банк", title: "М.Косметик", emoji: "💄"},
	{bank: "Альфа-Банк", title: "Подружка", emoji: "💄"},
	{bank: "Альфа-Банк", title: "Zolla", emoji: "👗"},
	{bank: "Альфа-Банк", title: "Авторусь", emoji: "🚗"},
	{bank: "Альфа-Банк", title: "Lusio", emoji: "🧺"},
	{bank: "Альфа-Банк", title: "Tasty Coffee", emoji: "☕"},
	{bank: "Альфа-Банк", title: "Комус", emoji: "✏️"},
	{bank: "Альфа-Банк", title: "Вкусно и точка", emoji: "🍔"},
	{bank: "Альфа-Банк", title: "Lamoda", emoji: "👠"},
	{bank: "Альфа-Банк", title: "Азбука Вкуса", emoji: "🥬"},
	{bank: "Альфа-Банк", title: "Альфа-Мания", emoji: "🎁"},
	{bank: "Альфа-Банк", title: "Лемана про", emoji: "🔨"},
	{bank: "Альфа-Банк", title: "Чижик", emoji: "🛒"},
	{bank: "Альфа-Банк", title: "РИВ ГОШ", emoji: "💄"},
	{bank: "Альфа-Банк", title: "Еаптека", emoji: "💊"},
	{bank: "Альфа-Банк", title: "KARI", emoji: "👟"},
	{bank: "Альфа-Банк", title: "Суперигра", emoji: "🎮"},
	// Rows carried by the bank's MCC appendix:
	{bank: "Альфа-Банк", title: "Спорт и красота у партнёра", emoji: "💪"}, // WellPass partner category
	// The umbrella duplicate of Фастфуд + Кафе и рестораны: seeded hidden so
	// mcc-import can attach its codes while the picker and resolve keep showing
	// only the two separate rows.
	{bank: "Альфа-Банк", title: "Фастфуд, кафе и рестораны", inactive: true},
	// Ozon Банк
	{bank: "Ozon Банк", title: "Супермаркеты", slug: "supermarkets"},
	{bank: "Ozon Банк", title: "Рестораны", slug: "restaurants"},
	{bank: "Ozon Банк", title: "Фастфуд", slug: "fastfood"},
	{bank: "Ozon Банк", title: "Топливо и АЗС", slug: "gas-stations"},
	{bank: "Ozon Банк", title: "Аптеки", slug: "pharmacies"},
	{bank: "Ozon Банк", title: "Такси", slug: "taxi"},
	{bank: "Ozon Банк", title: "Транспорт", slug: "transport"},
	{bank: "Ozon Банк", title: "Авиабилеты", slug: "avia-tickets"},
	{bank: "Ozon Банк", title: "ЖД билеты", slug: "rail-tickets"},
	{bank: "Ozon Банк", title: "Железнодорожные билеты", slug: "rail-tickets"}, // the row above, as titled since 2027-01
	{bank: "Ozon Банк", title: "Отели", slug: "hotels"},
	{bank: "Ozon Банк", title: "Каршеринг", slug: "car-rental"},
	{bank: "Ozon Банк", title: "Автоуслуги", slug: "auto-services"},
	{bank: "Ozon Банк", title: "Дом и ремонт", slug: "home-repair"},
	{bank: "Ozon Банк", title: "Вет клиники и зоомагазины", slug: "pets"}, // two words, as the bank's documents write it
	{bank: "Ozon Банк", title: "Книги", slug: "books"},
	{bank: "Ozon Банк", title: "Салоны красоты и СПА", slug: "beauty"},
	{bank: "Ozon Банк", title: "Косметика", slug: "cosmetics"},
	{bank: "Ozon Банк", title: "Образование", slug: "education"},
	{bank: "Ozon Банк", title: "Одежда и обувь", slug: "clothes"},
	{bank: "Ozon Банк", title: "Развлечения", slug: "entertainment"},
	{bank: "Ozon Банк", title: "Искусство", slug: "culture"},
	{bank: "Ozon Банк", title: "Выставки и музеи", slug: "culture"},
	{bank: "Ozon Банк", title: "Музыка", slug: "music"},
	{bank: "Ozon Банк", title: "Спорттовары", slug: "sport-goods"},
	{bank: "Ozon Банк", title: "Фитнес", slug: "active-leisure"},
	{bank: "Ozon Банк", title: "Электроника и бытовая техника", slug: "electronics"},
	{bank: "Ozon Банк", title: "Цветы", slug: "flowers"},
	{bank: "Ozon Банк", title: "Товары для детей", slug: "kids"},
	{bank: "Ozon Банк", title: "Ювелирные изделия", slug: "jewelry"},
	{bank: "Ozon Банк", title: "Медицинские клиники", slug: "medicine"},
	{bank: "Ozon Банк", title: "Химчистки", slug: "household-services"},
	{bank: "Ozon Банк", title: "Фото и видео", slug: "photo-video"},
	{bank: "Ozon Банк", title: "Все покупки", slug: "all-purchases"},
	// Merchant rows rendered inline in the picker with their logos,
	// slot-consuming. Акции outside the menu stay partner_offer.
	{bank: "Ozon Банк", title: "Tasty Coffee", emoji: "☕"},
	{bank: "Ozon Банк", title: "START", emoji: "🎬"},
	{bank: "Ozon Банк", title: "Дикси Доставка", emoji: "🛒"},
	{bank: "Ozon Банк", title: "Пятёрочка Доставка", emoji: "🛒"},
	{bank: "Ozon Банк", title: "РИВ ГОШ", emoji: "💄"},
	{bank: "Ozon Банк", title: "Отели на Туту", emoji: "🏨"},
	{bank: "Ozon Банк", title: "Сварщица Екатерина", emoji: "🔧"},
	{bank: "Ozon Банк", title: "Wollmer", emoji: "🍳"},
	{bank: "Ozon Банк", title: "Яндекс Лавка", emoji: "🥬"},
	{bank: "Ozon Банк", title: "Дикси", emoji: "🛒"},
	{bank: "Ozon Банк", title: "Перекрёсток Доставка", emoji: "🛒"},
	{bank: "Ozon Банк", title: "СберЗдоровье Анализы", emoji: "🧪"},
	{bank: "Ozon Банк", title: "Hoff", emoji: "🛋️"},
	{bank: "Ozon Банк", title: "МЕДСИ", emoji: "🩺"},
	{bank: "Ozon Банк", title: `Аптека "Максавит"`, emoji: "💊"},
	{bank: "Ozon Банк", title: "ВинЛаб", emoji: "🍷"},
	{bank: "Ozon Банк", title: "ГЛОБУС", emoji: "🛒"},
	{bank: "Ozon Банк", title: "ГЛОБУС Доставка", emoji: "🛒"},
	{bank: "Ozon Банк", title: "FMART by flowwow", emoji: "💐"},
	{bank: "Ozon Банк", title: "Все покупки по QR", emoji: "🔳"}, // a way of paying, not «Все покупки»
	{bank: "Ozon Банк", title: "Онлайн-консультации в СберЗдоровье", emoji: "🩺"},
	{bank: "Ozon Банк", title: "Авиабилеты на Туту", emoji: "✈️"},
	// ВТБ
	{bank: "ВТБ", title: "Супермаркеты", slug: "supermarkets"},
	{bank: "ВТБ", title: "Кафе и рестораны", slug: "restaurants"},
	{bank: "ВТБ", title: "АЗС", slug: "gas-stations"},
	{bank: "ВТБ", title: "Аптеки", slug: "pharmacies"},
	{bank: "ВТБ", title: "Такси", slug: "taxi"},
	{bank: "ВТБ", title: "Транспорт", slug: "transport"},
	{bank: "ВТБ", title: "Авиабилеты", slug: "avia-tickets"},
	{bank: "ВТБ", title: "Ж/д билеты", slug: "rail-tickets"},
	{bank: "ВТБ", title: "Отели", slug: "hotels"},
	{bank: "ВТБ", title: "Турагентства", slug: "travel-agencies"},
	{bank: "ВТБ", title: "Duty Free", slug: "duty-free"},
	{bank: "ВТБ", title: "Аренда авто", slug: "car-rental"},
	{bank: "ВТБ", title: "Продажа авто", slug: "car-purchase"},
	{bank: "ВТБ", title: "Автоуслуги", slug: "auto-services"},
	{bank: "ВТБ", title: "Платные дороги", slug: "toll-roads"},
	{bank: "ВТБ", title: "Дом и ремонт", slug: "home-repair"},
	{bank: "ВТБ", title: "Зоотовары", slug: "pets"},
	{bank: "ВТБ", title: "Книги и канцтовары", slug: "books"},
	{bank: "ВТБ", title: "Услуги ЖКХ", slug: "utilities"},
	{bank: "ВТБ", title: "Красота", slug: "beauty"},
	{bank: "ВТБ", title: "Образование", slug: "education"},
	{bank: "ВТБ", title: "Одежда и обувь", slug: "clothes"},
	{bank: "ВТБ", title: "Развлечения", slug: "entertainment"},
	{bank: "ВТБ", title: "Искусство", slug: "culture"},
	{bank: "ВТБ", title: "Театры и кино", slug: "cinema"},
	{bank: "ВТБ", title: "Услуги связи", slug: "telecom"},
	{bank: "ВТБ", title: "Спортивные товары", slug: "sport-goods"},
	{bank: "ВТБ", title: "Фитнес", slug: "active-leisure"},
	{bank: "ВТБ", title: "Электроника", slug: "electronics"},
	{bank: "ВТБ", title: "Цветы", slug: "flowers"},
	{bank: "ВТБ", title: "Цифровой контент", slug: "digital-goods"},
	{bank: "ВТБ", title: "Детские товары", slug: "kids"},
	{bank: "ВТБ", title: "Украшения и бижутерия", slug: "jewelry"},
	{bank: "ВТБ", title: "Маркетплейсы", slug: "marketplaces"},
	{bank: "ВТБ", title: "Здоровье", slug: "health"},
	{bank: "ВТБ", title: "Алкоголь", slug: "alcohol"},
	{bank: "ВТБ", title: "Страхование", slug: "insurance"},
	{bank: "ВТБ", title: "Бытовые услуги", slug: "household-services"},
	{bank: "ВТБ", title: "Все покупки", slug: "all-purchases"},
	{bank: "ВТБ", title: "Все остальные покупки", slug: "all-purchases"},
	{bank: "ВТБ", title: "Оплата ЖКУ в ВТБ-Онлайн", emoji: "🧾"},
	{bank: "ВТБ", title: "ЖКУ в ВТБ-Онлайн", emoji: "🧾"}, // the row above, as titled since 2026-12
	{bank: "ВТБ", title: "Оплата сотовой связи в ВТБ-Онлайн", emoji: "📱"},
	// Own-service row (ж/д и авиабилеты на vtb.aviakassa.ru, «дополнительно к
	// кешбэку в сервисе») — canonical-less: it is a channel, not a spending
	// category.
	{bank: "ВТБ", title: "ВТБ Путешествия", emoji: "🧳"},
	{bank: "ВТБ", title: "ВТБ Шопинг", emoji: "🛍️"},
	{bank: "ВТБ", title: "ВТБ Афиша", emoji: "🎟️"},
	// Rows for one part of a service, and for paying in one way.
	{bank: "ВТБ", title: "Авиа и ж/д в ВТБ Путешествиях", emoji: "🚆"},
	{bank: "ВТБ", title: "Ж/д в ВТБ Путешествиях", emoji: "🚆"},
	{bank: "ВТБ", title: "Технопарк в ВТБ Шопинг", emoji: "💻"},
	{bank: "ВТБ", title: "Магнит в ВТБ Онлайн", emoji: "🧲"},
	{bank: "ВТБ", title: "ВТБ Pay на все покупки", emoji: "📲"},
	// Merchant rows inside the ВТБ picker.
	{bank: "ВТБ", title: "Вайлдберриз", emoji: "🛍️"},
	{bank: "ВТБ", title: "Яндекс Лавка", emoji: "🥬"},
	{bank: "ВТБ", title: "М.Косметик", emoji: "💄"},
	{bank: "ВТБ", title: "Почта России", emoji: "📮"},
	{bank: "ВТБ", title: "WOLLMER", emoji: "🍳"},
	{bank: "ВТБ", title: "Авито Путешествия", emoji: "🧳"},
	{bank: "ВТБ", title: "zolla", emoji: "👗"},
	{bank: "ВТБ", title: "Tasty Coffee", emoji: "☕"},
	{bank: "ВТБ", title: "РИВ ГОШ", emoji: "💄"},
	{bank: "ВТБ", title: "Азбука вкуса", emoji: "🥬"},
	{bank: "ВТБ", title: "Подружка", emoji: "💄"},
	{bank: "ВТБ", title: "МЕДСИ", emoji: "🩺"},
	{bank: "ВТБ", title: "Грузовичкоф", emoji: "🚚"},
	{bank: "ВТБ", title: "Игровые сервисы", emoji: "🎮"},
	// Т-Банк
	{bank: "Т-Банк", title: "Супермаркеты", slug: "supermarkets"},
	{bank: "Т-Банк", title: "Рестораны", slug: "restaurants"},
	{bank: "Т-Банк", title: "Фастфуд", slug: "fastfood"},
	{bank: "Т-Банк", title: "Заправки", slug: "gas-stations"},
	{bank: "Т-Банк", title: "Аптеки", slug: "pharmacies"},
	{bank: "Т-Банк", title: "Такси", slug: "taxi"},
	{bank: "Т-Банк", title: "Местный транспорт", slug: "transport"},
	{bank: "Т-Банк", title: "Самокаты", slug: "transport"},
	{bank: "Т-Банк", title: "Авиабилеты", slug: "avia-tickets"},
	{bank: "Т-Банк", title: "Ж/д билеты", slug: "rail-tickets"},
	{bank: "Т-Банк", title: "Duty Free", slug: "duty-free"},
	{bank: "Т-Банк", title: "Каршеринг", slug: "car-rental"},
	{bank: "Т-Банк", title: "Автоуслуги", slug: "auto-services"},
	{bank: "Т-Банк", title: "Платные дороги", slug: "toll-roads"},
	{bank: "Т-Банк", title: "Ремонт и мебель", slug: "home-repair"},
	{bank: "Т-Банк", title: "Животные", slug: "pets"},
	{bank: "Т-Банк", title: "Книги и канцтовары", slug: "books"},
	{bank: "Т-Банк", title: "Красота", slug: "beauty"},
	{bank: "Т-Банк", title: "Косметика", slug: "cosmetics"},
	{bank: "Т-Банк", title: "Образование", slug: "education"},
	{bank: "Т-Банк", title: "Одежда и обувь", slug: "clothes"},
	{bank: "Т-Банк", title: "Онлайн-кинотеатры", slug: "online-cinema"},
	{bank: "Т-Банк", title: "Развлечения", slug: "entertainment"},
	{bank: "Т-Банк", title: "Искусство", slug: "culture"},
	{bank: "Т-Банк", title: "Кино", slug: "cinema"},
	{bank: "Т-Банк", title: "Музыка", slug: "music"},
	{bank: "Т-Банк", title: "Спорттовары", slug: "sport-goods"},
	{bank: "Т-Банк", title: "Тренировки", slug: "active-leisure"},
	{bank: "Т-Банк", title: "Гаджеты и техника", slug: "electronics"},
	{bank: "Т-Банк", title: "Цветы", slug: "flowers"},
	{bank: "Т-Банк", title: "Цифровые товары", slug: "digital-goods"},
	{bank: "Т-Банк", title: "Детские товары", slug: "kids"},
	{bank: "Т-Банк", title: "Маркетплейсы", slug: "marketplaces"},
	{bank: "Т-Банк", title: "Медицина", slug: "medicine"},
	{bank: "Т-Банк", title: "Ювелирные изделия и часы", slug: "jewelry"},
	{bank: "Т-Банк", title: "Подарки и творчество", slug: "hobby"},
	{bank: "Т-Банк", title: "Культура", slug: "culture"},
	{bank: "Т-Банк", title: "Все покупки", slug: "all-purchases"},
	// Geo-scoped «… в Городе» family — where Т-Банк's headline rates live
	// (10–30% vs 5–7% on plain rows). None of them carries a canonical: «в
	// Городе» pays at partner merchants in the user's city, not across the whole
	// MCC category, so mapping «Топливо в Городе» onto АЗС would make the lookup
	// promise 10% at any filling station. Canonical-less rows stay selectable and
	// visible in their period but never answer «какой картой платить?»; they
	// carry their own emoji, having no canonical to inherit one from.
	{bank: "Т-Банк", title: "Топливо в Городе", emoji: "⛽"},
	{bank: "Т-Банк", title: "Супермаркеты в Городе", emoji: "🛒"},
	{bank: "Т-Банк", title: "Автосервисы в Городе", emoji: "🛠️"},
	// «Шопинг в Городе» also bundles одежда + техника + аксессуары +
	// маркетплейсы, so no single canonical is honest for it either.
	{bank: "Т-Банк", title: "Шопинг в Городе", emoji: "🛍️"},
	{bank: "Т-Банк", title: "Афиша в Городе", emoji: "🎭"},
	{bank: "Т-Банк", title: "Магнит Мигом в Городе", emoji: "🧲"},
	{bank: "Т-Банк", title: "Пятёрочка в Городе", emoji: "🛒"},
	{bank: "Т-Банк", title: "Перекрёсток в Городе", emoji: "🛒"},
	{bank: "Т-Банк", title: "Самокат в Городе", emoji: "🛵"},
	// Own-service rows — slot-consuming, hence catalog rows.
	{bank: "Т-Банк", title: "Т-Страхование", emoji: "🛡️"},
	{bank: "Т-Банк", title: "Долями", emoji: "💳"},
	{bank: "Т-Банк", title: "Поезда в Т-Банк Путешествиях", emoji: "🚆"},
	{bank: "Т-Банк", title: "Отели в Т-Банк Путешествиях", emoji: "🏨"},
	{bank: "Т-Банк", title: "Т-Банк Шоп", emoji: "🛍️"},
	{bank: "Т-Банк", title: "Красота и бытовая химия в Шопинге", emoji: "🧴"},
	{bank: "Т-Банк", title: "Красота в Шопинге", emoji: "💄"},
	{bank: "Т-Банк", title: "Курсы Т—Ж", emoji: "🎓"},
	// Merchant + subscription-reward rows inside the Т-Банк picker.
	{bank: "Т-Банк", title: "MODI", emoji: "🛍️"},
	{bank: "Т-Банк", title: "Подписка Магнит в Т-Банке", emoji: "🧲"},
	{bank: "Т-Банк", title: "PREMIER в Т-Банке", emoji: "🎬"},
	{bank: "Т-Банк", title: "Подписка MyBook в Т-Банке", emoji: "📚"},
	{bank: "Т-Банк", title: "Анализы от СберЗдоровья", emoji: "🧪"},
	{bank: "Т-Банк", title: "Пятёрочка", emoji: "🛒"},
	{bank: "Т-Банк", title: "Купер", emoji: "🛵"},
	{bank: "Т-Банк", title: "Перекрёсток доставка", emoji: "🛒"},
	{bank: "Т-Банк", title: "Дикси доставка", emoji: "🛒"},
	{bank: "Т-Банк", title: "Лемана ПРО Доставка", emoji: "🔨"},
	{bank: "Т-Банк", title: "Подружка", emoji: "💄"},
	{bank: "Т-Банк", title: "Улыбка радуги Онлайн", emoji: "🌈"},
	// Яндекс Пэй
	{bank: "Яндекс Пэй", title: "Супермаркеты", slug: "supermarkets"},
	{bank: "Яндекс Пэй", title: "Кафе, бары и рестораны", slug: "restaurants"},
	{bank: "Яндекс Пэй", title: "АЗС", slug: "gas-stations"},
	{bank: "Яндекс Пэй", title: "Аптеки", slug: "pharmacies"},
	{bank: "Яндекс Пэй", title: "Такси", slug: "taxi"},
	{bank: "Яндекс Пэй", title: "Городской транспорт", slug: "transport"},
	{bank: "Яндекс Пэй", title: "Платные дороги и парковки", slug: "toll-roads"},
	{bank: "Яндекс Пэй", title: "Автоуслуги", slug: "auto-services"},
	{bank: "Яндекс Пэй", title: "Товары для дома", slug: "home-repair"},
	{bank: "Яндекс Пэй", title: "Питомцы", slug: "pets"},
	{bank: "Яндекс Пэй", title: "Книги", slug: "books"},
	{bank: "Яндекс Пэй", title: "Красота", slug: "beauty"},
	{bank: "Яндекс Пэй", title: "Салоны красоты", slug: "beauty"},
	{bank: "Яндекс Пэй", title: "Парфюмерия и косметика", slug: "cosmetics"},
	{bank: "Яндекс Пэй", title: "Образование", slug: "education"},
	{bank: "Яндекс Пэй", title: "Одежда и обувь", slug: "clothes"},
	{bank: "Яндекс Пэй", title: "Онлайн-кинотеатры", slug: "online-cinema"},
	{bank: "Яндекс Пэй", title: "Кино", slug: "cinema"},
	{bank: "Яндекс Пэй", title: "Спорт и фитнес", slug: "active-leisure"},
	{bank: "Яндекс Пэй", title: "Спортивные товары", slug: "sport-goods"},
	{bank: "Яндекс Пэй", title: "Электроника и бытовая техника", slug: "electronics"},
	{bank: "Яндекс Пэй", title: "Цветы", slug: "flowers"},
	{bank: "Яндекс Пэй", title: "Товары для детей", slug: "kids"},
	{bank: "Яндекс Пэй", title: "Ювелирные изделия", slug: "jewelry"},
	{bank: "Яндекс Пэй", title: "Медицина", slug: "medicine"},
	// In the rules' Приложение № 2.
	{bank: "Яндекс Пэй", title: "Развлечения", slug: "entertainment"},
	{bank: "Яндекс Пэй", title: "Все покупки", slug: "all-purchases"},
	// The base row for everything but Яндекс's own services, beside «Все покупки
	// на кассе» in one menu since 2027-01.
	{bank: "Яндекс Пэй", title: "Покупки вне Яндекса", slug: "all-purchases"},
	// Own-service rows, titled as the app renders them («Яндекс Маркет», not
	// «Сервис «Яндекс Маркет»» as the rules PDF has it).
	{bank: "Яндекс Пэй", title: "Яндекс Маркет", emoji: "🛍️"},
	{bank: "Яндекс Пэй", title: "Яндекс Лавка", emoji: "🛒"},
	{bank: "Яндекс Пэй", title: "Яндекс Заправки", emoji: "⛽"},
	{bank: "Яндекс Пэй", title: "Яндекс Такси", emoji: "🚕"},
	{bank: "Яндекс Пэй", title: "Яндекс Плюс", emoji: "➕"},
	// «Яндекс Музыка» here is концертные билеты, not the subscription —
	// the app's own subtitle is «Билеты на концерты».
	{bank: "Яндекс Пэй", title: "Яндекс Музыка", emoji: "🎫"},
	{bank: "Яндекс Пэй", title: "Кинопоиск", emoji: "🎬"},
	// «ОСАГО» sits under «С картой любого банка» and is scoped to Яндекс Заботе.
	// Canonical-less despite `insurance` existing, for the same reason «Яндекс
	// Заправки» is canonical-less despite `gas-stations`: the row pays only
	// through Яндекс's service, so mapping it would make «какой картой платить?»
	// recommend it for an ОСАГО bought anywhere else.
	{bank: "Яндекс Пэй", title: "ОСАГО", emoji: "🛡️"},
	{bank: "Яндекс Пэй", title: "КАСКО", emoji: "🛡️"},
	{bank: "Яндекс Пэй", title: "Яндекс Доставка", emoji: "📦"},
	{bank: "Яндекс Пэй", title: "Яндекс Путешествия", emoji: "🧳"},
	// Channel rows (from the rules PDF).
	{bank: "Яндекс Пэй", title: "Сервис «Яндекс Go»", emoji: "🚖"},
	{bank: "Яндекс Пэй", title: "1% в Сервисах Яндекса", emoji: "🟡"},
	{bank: "Яндекс Пэй", title: "Оплата через Яндекс Сплит", emoji: "💳"},
	{bank: "Яндекс Пэй", title: "Оплата через СБП со Счёта в Яндексе", emoji: "💸"},
	{bank: "Яндекс Пэй", title: "Оплата через SberPay QR", emoji: "🔳"},
	{bank: "Яндекс Пэй", title: "Оплата токеном по NFC", emoji: "📲"},
	// Merchant rows rendered inside the picker, seeded canonical-less on the
	// slot test — picking one spends a slot, so it must exist to record a month
	// (prefer more rows over fewer). These rotate monthly; a row absent from the
	// current menu is not wrong, just idle.
	{bank: "Яндекс Пэй", title: "Свои Плюсы в S7", emoji: "✈️"},
	{bank: "Яндекс Пэй", title: "РИВ ГОШ", emoji: "💄"},
	{bank: "Яндекс Пэй", title: "ЛЭТУАЛЬ", emoji: "💄"},
	{bank: "Яндекс Пэй", title: "Азбука вкуса", emoji: "🥬"},
	{bank: "Яндекс Пэй", title: "Tripster", emoji: "🧭"},
	{bank: "Яндекс Пэй", title: "AFINA", emoji: "🏛️"},
	{bank: "Яндекс Пэй", title: "Фоксфорд", emoji: "🦊"},
	{bank: "Яндекс Пэй", title: "Амедиатека", emoji: "🎬"},
	{bank: "Яндекс Пэй", title: "START", emoji: "🎬"},
	{bank: "Яндекс Пэй", title: "Иви", emoji: "📺"},
	{bank: "Яндекс Пэй", title: "Островок", emoji: "🏨"},
	{bank: "Яндекс Пэй", title: "Перекрёсток", emoji: "🛒"},
	{bank: "Яндекс Пэй", title: "AliExpress", emoji: "📦"},
	{bank: "Яндекс Пэй", title: "Еда и Деливери", emoji: "🍱"},
	{bank: "Яндекс Пэй", title: "СберЗдоровье", emoji: "🩺"},
	{bank: "Яндекс Пэй", title: "СДЭК Шоппинг", emoji: "📦"},
	{bank: "Яндекс Пэй", title: "MAAG, ECRU, VILET, DUB", emoji: "👗"},
	{bank: "Яндекс Пэй", title: "Бристоль", emoji: "🍷"},
	{bank: "Яндекс Пэй", title: "Музторг", emoji: "🎸"},
	{bank: "Яндекс Пэй", title: "Adamas", emoji: "💍"},
	{bank: "Яндекс Пэй", title: "PEGAS Touristik", emoji: "🏖️"},
	{bank: "Яндекс Пэй", title: "Улыбка радуги", emoji: "🌈"},
	{bank: "Яндекс Пэй", title: "ВинЛаб", emoji: "🍷"},
	{bank: "Яндекс Пэй", title: "ВкусВилл", emoji: "🥬"},
	// ⚠️ Provisional titles: the Russian wording of these rows is unconfirmed,
	// so retire them on the first sighting that disagrees. Seeded anyway on the
	// «more rows over fewer» rule.
	{bank: "Яндекс Пэй", title: "Яндекс Афиша", emoji: "🎭"},
	{bank: "Яндекс Пэй", title: "Яндекс Еда", emoji: "🍱"},
	{bank: "Яндекс Пэй", title: "Самокаты в Яндекс Go", emoji: "🛴"},
	// МКБ — the quarter rotates the offered set rather than the rate (flat 5%
	// almost throughout), so this is a per-quarter snapshot, not a stable menu.
	// Lower-case «на …» prefixes are the app's own rendering, not a typo.
	{bank: "МКБ", title: "на все покупки", slug: "all-purchases"},
	{bank: "МКБ", title: "на АЗС", slug: "gas-stations"},
	{bank: "МКБ", title: "Такси", slug: "taxi"},
	{bank: "МКБ", title: "Городской транспорт", slug: "transport"},
	{bank: "МКБ", title: "Каршеринг", slug: "car-rental"},
	{bank: "МКБ", title: "Автопутешествия", slug: "toll-roads"},
	{bank: "МКБ", title: "Спортивные клубы", slug: "active-leisure"},
	{bank: "МКБ", title: "Бытовые услуги", slug: "household-services"},
	{bank: "МКБ", title: "Детские товары", slug: "kids"},
	{bank: "МКБ", title: "Домашние питомцы", slug: "pets"},
	{bank: "МКБ", title: "Салоны красоты и барбершопы", slug: "beauty"},
	{bank: "МКБ", title: "Дьюти-фри", slug: "duty-free"},
	{bank: "МКБ", title: "Парфюмерия и косметика", slug: "cosmetics"}, // offered in 2026-Q4, not in 2027-Q1
	{bank: "МКБ", title: "Развлечения", slug: "entertainment"},
	{bank: "МКБ", title: "Кино и театры", slug: "cinema"},
	{bank: "МКБ", title: "Видеоигры", slug: "digital-goods"},
	{bank: "МКБ", title: "МКБ Путешествия", emoji: "✈️"}, // «МКБ Travel» until 2026-Q2; the bank renamed the service
	{bank: "МКБ", title: "Бургер Кинг", emoji: "🍔"},
	// The catalog is re-cut every quarter, so rows accumulate across issues (a
	// row absent this quarter is an unused search hit, a missing one blocks
	// recording). III квартал 2026: the base row carries its rate in the title;
	// gated rows (pension card, mortgage, «Просто» subscription, Премиум / 5-й
	// уровень, age 14–18) keep the document's titles.
	{bank: "МКБ", title: "1% на все покупки", slug: "all-purchases"},
	{bank: "МКБ", title: "Фастфуд", slug: "fastfood"},
	{bank: "МКБ", title: "Книги и канцтовары", slug: "books"},
	{bank: "МКБ", title: "Цветы и подарки", slug: "flowers"},
	{bank: "МКБ", title: "Салоны красоты", slug: "beauty"},
	{bank: "МКБ", title: "Образование", slug: "education"},
	{bank: "МКБ", title: "Золотое Яблоко", emoji: "🍏"},
	{bank: "МКБ", title: "Четыре лапы", emoji: "🐾"},
	{bank: "МКБ", title: "Аптеки и оптика", slug: "pharmacies"},
	{bank: "МКБ", title: "Кафе и рестораны", slug: "restaurants"},
	{bank: "МКБ", title: "ЦУМ", emoji: "🏬"},
	{bank: "МКБ", title: "Дом и ремонт", slug: "home-repair"},
	{bank: "МКБ", title: "АЗС в рамках подписки «Просто»", slug: "gas-stations"},
	// Offered to some clients in «МКБ Онлайн» and absent from the quarterly
	// document (п. 3.2 of the rules). The second one comes with a pension card.
	{bank: "МКБ", title: "Супермаркеты и маркетплейсы", slug: "supermarkets"},
	{bank: "МКБ", title: "Супермаркеты", slug: "supermarkets"},

	// ─── Tier A banks ──────────────────────────────────────────────────────
	// Titles come from each bank's own published documents. Seeded on «prefer
	// more rows over fewer»: a missing row blocks recording a month, a surplus
	// one is an unused search hit.

	// УБРиР — Приложение №1 to the ПЛ effective 2026-08-01. This is a POOL of
	// ~45 rows; the bank offers a restricted subset each month and the client
	// picks 3–4 of those (п. 3.7). Seeding the pool is correct: seeding a
	// month's offering would make every other month's rows look absent.
	{bank: "УБРиР", title: "Оплата ЖКУ", slug: "utilities"},
	{bank: "УБРиР", title: "Салоны красоты", slug: "beauty"},
	{bank: "УБРиР", title: "Аптеки", slug: "pharmacies"},
	{bank: "УБРиР", title: "Авиабилеты", slug: "avia-tickets"},
	{bank: "УБРиР", title: "Прокат авто", slug: "car-rental"},
	{bank: "УБРиР", title: "Автозапчасти и сервисы", slug: "auto-parts"},
	{bank: "УБРиР", title: "Автомойки", slug: "auto-services"},
	{bank: "УБРиР", title: "Бизнес услуги", slug: "household-services"},
	{bank: "УБРиР", title: "Уход и уборка", slug: "household-services"},
	{bank: "УБРиР", title: "Компьютеры и сервисы", slug: "electronics"},
	{bank: "УБРиР", title: "Маркетплейсы", slug: "marketplaces"},
	{bank: "УБРиР", title: "Образование", slug: "education"},
	{bank: "УБРиР", title: "Кино", slug: "cinema"},
	{bank: "УБРиР", title: "Танцы", slug: "active-leisure"},
	{bank: "УБРиР", title: "Театр", slug: "culture"},
	{bank: "УБРиР", title: "Музыка", slug: "music"},
	{bank: "УБРиР", title: "Цветы", slug: "flowers"},
	{bank: "УБРиР", title: "АЗС и зарядные станции", slug: "gas-stations"},
	{bank: "УБРиР", title: "Охрана и безопасность", slug: "household-services"},
	{bank: "УБРиР", title: "Живопись и декор", slug: "culture"},
	{bank: "УБРиР", title: "Книги", slug: "books"},
	{bank: "УБРиР", title: "Подарки и Сувениры", slug: "souvenirs"},
	{bank: "УБРиР", title: "Творчество", slug: "hobby"},
	{bank: "УБРиР", title: "Фото", slug: "photo-video"},
	{bank: "УБРиР", title: "Гостиницы", slug: "hotels"},
	{bank: "УБРиР", title: "Украшения и аксессуары", slug: "jewelry"},
	{bank: "УБРиР", title: "Аренда лодок и яхт", slug: "active-leisure"},
	{bank: "УБРиР", title: "Медицина", slug: "medicine"},
	{bank: "УБРиР", title: "Автоперевозки", slug: "transport"},
	{bank: "УБРиР", title: "Домашние питомцы", slug: "pets"},
	{bank: "УБРиР", title: "Антиквариат", slug: "culture"},
	{bank: "УБРиР", title: "Спорттовары", slug: "sport-goods"},
	{bank: "УБРиР", title: "Активный спорт", slug: "active-leisure"},
	{bank: "УБРиР", title: "Супермаркеты", slug: "supermarkets"},
	{bank: "УБРиР", title: "Платные дороги", slug: "toll-roads"},
	{bank: "УБРиР", title: "Такси", slug: "taxi"},
	{bank: "УБРиР", title: "Универсамы", slug: "supermarkets"},
	{bank: "УБРиР", title: "Детские товары", slug: "kids"},
	{bank: "УБРиР", title: "Магазины косметики", slug: "cosmetics"},
	// Pool rows whose title cell wraps or carries a comma in the PDF.
	{bank: "УБРиР", title: "Бытовая электроника и сервис", slug: "electronics"},
	{bank: "УБРиР", title: "Аттракционы и видео игры", slug: "entertainment"},
	{bank: "УБРиР", title: "Дом, Ремонт", slug: "home-repair"},
	{bank: "УБРиР", title: "Магазин беспошлинной торговли (DUTY FREE)", slug: "duty-free"},
	{bank: "УБРиР", title: "Одежда, обувь", slug: "clothes"},
	{bank: "УБРиР", title: "Аренда оборудования и инструментов", emoji: "🛠️"},
	{bank: "УБРиР", title: "Кафе, рестораны", slug: "restaurants"},
	{bank: "УБРиР", title: "ТВ, связь", slug: "telecom"},
	{bank: "УБРиР", title: "Туристические агентства и операторы", slug: "travel-agencies"},
	{bank: "УБРиР", title: "Игровые и медиа платформы, программное обеспечение", slug: "digital-goods"},
	{bank: "УБРиР", title: "Железнодорожный и водный транспорт", slug: "rail-tickets"},
	{bank: "УБРиР", title: "Остальные покупки", slug: "all-purchases"},
	// The two rows Приложение №1 lists as «не требуется выбирать» — credited
	// automatically, consuming no slot, and the only thing that still pays when
	// a client picks nothing at all (п. 3.11). They are catalog rows because
	// they appear in the appendix, not because they are pickable.
	{bank: "УБРиР", title: "Транспорт (местный и пригородный)", slug: "transport"},
	{bank: "УБРиР", title: "Онлайн-покупки", slug: "marketplaces"},
	// Single-merchant rows: their MCC is defined as «коды, присвоенные
	// <магазином>», so they are merchants, not categories — canonical-less by
	// the 2026-07-27 rule, and they carry their own emoji since there is no
	// canonical to inherit one from.
	{bank: "УБРиР", title: "Библиотека ароматов онлайн", emoji: "🕯️"},
	{bank: "УБРиР", title: "Бубль Гум онлайн", emoji: "🧸"},
	{bank: "УБРиР", title: "Издательство «МИФ» онлайн", emoji: "📚"},
	{bank: "УБРиР", title: "hollyshop онлайн", emoji: "🧴"},
	{bank: "УБРиР", title: "Мегафон онлайн", emoji: "📱"},
	{bank: "УБРиР", title: "Билайн онлайн", emoji: "📱"},
	{bank: "УБРиР", title: "Очкарик онлайн", emoji: "👓"},
	{bank: "УБРиР", title: "Котофото онлайн", emoji: "📷"},

	// ОТП Банк — the official MCC instruction's category × tier matrix
	// (сентябрь 2026). ⚠️ A POOL: after a client's first two months the bank
	// draws which rows they are offered.
	{bank: "ОТП Банк", title: "Автоуслуги", slug: "auto-services"},
	{bank: "ОТП Банк", title: "Запчасти и аксессуары", slug: "auto-parts"},
	{bank: "ОТП Банк", title: "Прокат авто и каршеринг", slug: "car-rental"},
	{bank: "ОТП Банк", title: "АЗС", slug: "gas-stations"},
	{bank: "ОТП Банк", title: "Авиабилеты", slug: "avia-tickets"},
	{bank: "ОТП Банк", title: "Аптеки", slug: "pharmacies"},
	{bank: "ОТП Банк", title: "Детские товары", slug: "kids"},
	{bank: "ОТП Банк", title: "Дом, ремонт", slug: "home-repair"},
	{bank: "ОТП Банк", title: "Дом и ремонт", slug: "home-repair"}, // the row above, as titled since 2026-12
	{bank: "ОТП Банк", title: "ЖКХ", slug: "utilities"},
	{bank: "ОТП Банк", title: "Животные", slug: "pets"},
	{bank: "ОТП Банк", title: "Здоровье и медицина", slug: "medicine"},
	{bank: "ОТП Банк", title: "Кафе и рестораны", slug: "restaurants"},
	{bank: "ОТП Банк", title: "Книги", slug: "books"},
	{bank: "ОТП Банк", title: "Творчество и хобби", slug: "hobby"},
	{bank: "ОТП Банк", title: "Маркетплейсы", slug: "marketplaces"},
	{bank: "ОТП Банк", title: "Обучение и образование", slug: "education"},
	{bank: "ОТП Банк", title: "Магазины одежды", slug: "clothes"},
	{bank: "ОТП Банк", title: "Продуктовые магазины", slug: "supermarkets"},
	{bank: "ОТП Банк", title: "Кино и развлечения", slug: "entertainment"},
	{bank: "ОТП Банк", title: "Такси", slug: "taxi"},
	{bank: "ОТП Банк", title: "Алкоголь", slug: "alcohol"},
	{bank: "ОТП Банк", title: "Отдых и путешествия", slug: "travel"},
	{bank: "ОТП Банк", title: "Транспорт", slug: "transport"},
	{bank: "ОТП Банк", title: "Часы, ювелирные изделия", slug: "jewelry"},
	{bank: "ОТП Банк", title: "Сувениры", slug: "souvenirs"},
	{bank: "ОТП Банк", title: "Цветы", slug: "flowers"},
	{bank: "ОТП Банк", title: "Фастфуд", slug: "fastfood"},
	{bank: "ОТП Банк", title: "Красота", slug: "beauty"},
	// Further base-tier rows. «Спортивные товары» is credit-card-only per the
	// matrix's footnote 1.
	{bank: "ОТП Банк", title: "Спортивные товары", slug: "sport-goods"},
	{bank: "ОТП Банк", title: "Duty Free", slug: "duty-free"},
	{bank: "ОТП Банк", title: "Цифровые товары", slug: "digital-goods"},
	{bank: "ОТП Банк", title: "Бытовая техника и электроника", slug: "electronics"},
	{bank: "ОТП Банк", title: "На все покупки", slug: "all-purchases"},
	// ⚠️ Premium-only rows. They are NOT renamings of the base rows above —
	// the matrix gives them different MCC sets, and the base card cannot pick
	// them at all. Folding either pair together would erase that.
	{bank: "ОТП Банк", title: "Искусство", slug: "culture"},
	{bank: "ОТП Банк", title: "Рестораны, фастфуд", slug: "restaurants"},
	{bank: "ОТП Банк", title: "Одежда и обувь", slug: "clothes"},
	{bank: "ОТП Банк", title: "Супермаркеты", slug: "supermarkets"},
	{bank: "ОТП Банк", title: "Такси и каршеринг", slug: "taxi"},
	// Premium-only too; pharmacies plus the medical block in one row, which
	// maps cleanly to neither canonical.
	{bank: "ОТП Банк", title: "Аптеки и медицинские услуги", emoji: "💊"},
	// A manufacturer, not a merchant and not a category — 10% at MCC 5722/5712.
	{bank: "ОТП Банк", title: "Tefal", emoji: "🍳"},

	// Примсоцбанк — Приложение 1 of the bank's own rules («Полный перечень
	// категорий покупок и МСС», ред. 30.09.2026), 35 rows. Each month the bank
	// offers about ten of them, the same to every client. «Весь кешбэк» is the
	// base row (all MCC except Приложение 2 and the chosen categories).
	{bank: "Примсоцбанк", title: "Общественный транспорт", slug: "transport"},
	{bank: "Примсоцбанк", title: "Маркетплейсы", slug: "marketplaces"},
	{bank: "Примсоцбанк", title: "Путешествия", slug: "travel"},
	{bank: "Примсоцбанк", title: "Красота, парикмахерские, салоны красоты", slug: "beauty"},
	{bank: "Примсоцбанк", title: "Развлечения, кинотеатры", slug: "entertainment"},
	{bank: "Примсоцбанк", title: "Одежда, обувь", slug: "clothes"},
	{bank: "Примсоцбанк", title: "Рестораны, кафе, закусочные, фастфуд", slug: "restaurants"},
	{bank: "Примсоцбанк", title: "Алкомаркеты", slug: "alcohol"},
	{bank: "Примсоцбанк", title: "Цветы, флористика", slug: "flowers"},
	{bank: "Примсоцбанк", title: "Косметика", slug: "cosmetics"},
	{bank: "Примсоцбанк", title: "Спорттовары, спорт", slug: "sport-goods"},
	{bank: "Примсоцбанк", title: "Товары для дома и ремонта", slug: "home-repair"},
	{bank: "Примсоцбанк", title: "Яндекс+АЗС", slug: "gas-stations"},
	{bank: "Примсоцбанк", title: "Ювелирные украшения и часы", slug: "jewelry"},
	{bank: "Примсоцбанк", title: "Аптеки", slug: "pharmacies"},
	{bank: "Примсоцбанк", title: "Подарки, товары для творчества", slug: "hobby"},
	{bank: "Примсоцбанк", title: "Супермаркеты и универсамы", slug: "supermarkets"},
	{bank: "Примсоцбанк", title: "Такси", slug: "taxi"},
	{bank: "Примсоцбанк", title: "Образование", slug: "education"},
	{bank: "Примсоцбанк", title: "Техника", slug: "electronics"},
	{bank: "Примсоцбанк", title: "Здоровье", slug: "health"},
	{bank: "Примсоцбанк", title: "Бытовые услуги", slug: "household-services"},
	{bank: "Примсоцбанк", title: "Детские товары", slug: "kids"},
	{bank: "Примсоцбанк", title: "Цифровые товары", slug: "digital-goods"},
	{bank: "Примсоцбанк", title: "Домашние животные", slug: "pets"},
	{bank: "Примсоцбанк", title: "Аренда авто", slug: "car-rental"},
	{bank: "Примсоцбанк", title: "Искусство, коллекция", slug: "culture"},
	{bank: "Примсоцбанк", title: "Музыкальные инструменты, магазины", slug: "music"},
	{bank: "Примсоцбанк", title: "Аксессуары, галантерея", slug: "accessories"},
	{bank: "Примсоцбанк", title: "Книги, канцелярия", slug: "books"},
	{bank: "Примсоцбанк", title: "Фото, видео", slug: "photo-video"},
	{bank: "Примсоцбанк", title: "Весь кешбэк", slug: "all-purchases"},
	{bank: "Примсоцбанк", title: "Автоуслуги", slug: "auto-services"},
	// Business-service and logistics rows map cleanly to nothing.
	{bank: "Примсоцбанк", title: "Транспортировка, хранение, доставка", emoji: "📦"},
	{bank: "Примсоцбанк", title: "Агентства, бизнес-услуги", emoji: "🧾"},

	// МТС Деньги — the full pool of «Условия программы лояльности „МТС
	// Cashback"» Приложение №1 (редакция 31.08.2026). 84 rows of three kinds:
	// MCC categories, own-service and merchant rows (no MCC), and QR-channel
	// rows that pay only through the bank's own apps. A client picks 5; the rate
	// is set per row each month.
	{bank: "МТС Деньги", title: "Duty Free", slug: "duty-free"},
	{bank: "МТС Деньги", title: "Авиабилеты", slug: "avia-tickets"},
	{bank: "МТС Деньги", title: "Автомобильные услуги", slug: "auto-services"},
	{bank: "МТС Деньги", title: "Аптеки", slug: "pharmacies"},
	{bank: "МТС Деньги", title: "Аренда автомобилей", slug: "car-rental"},
	{bank: "МТС Деньги", title: "Выставки и музеи", slug: "culture"},
	{bank: "МТС Деньги", title: "Дача, сад", slug: "home-repair"},
	{bank: "МТС Деньги", title: "Детские товары", slug: "kids"},
	{bank: "МТС Деньги", title: "Дом и ремонт", slug: "home-repair"},
	{bank: "МТС Деньги", title: "Железнодорожные билеты", slug: "rail-tickets"},
	{bank: "МТС Деньги", title: "ЖКХ", slug: "utilities"},
	{bank: "МТС Деньги", title: "Здоровье", slug: "health"},
	{bank: "МТС Деньги", title: "Зоотовары", slug: "pets"},
	{bank: "МТС Деньги", title: "Искусство", slug: "culture"},
	{bank: "МТС Деньги", title: "Каршеринг", slug: "car-rental"},
	{bank: "МТС Деньги", title: "Фастфуд и рестораны", slug: "restaurants"},
	{bank: "МТС Деньги", title: "Кафе и рестораны", slug: "restaurants"},
	{bank: "МТС Деньги", title: "Кино", slug: "cinema"},
	{bank: "МТС Деньги", title: "Книги", slug: "books"},
	{bank: "МТС Деньги", title: "Косметика и парфюмерия", slug: "cosmetics"},
	{bank: "МТС Деньги", title: "Красота", slug: "beauty"},
	{bank: "МТС Деньги", title: "Круизы", slug: "travel"},
	{bank: "МТС Деньги", title: "Маркетплейсы", slug: "marketplaces"},
	{bank: "МТС Деньги", title: "Медицинские услуги", slug: "medicine"},
	{bank: "МТС Деньги", title: "Музыка", slug: "music"},
	{bank: "МТС Деньги", title: "Образование", slug: "education"},
	{bank: "МТС Деньги", title: "Одежда и обувь", slug: "clothes"},
	{bank: "МТС Деньги", title: "Одежда, Обувь, Ювелирные изделия и часы", slug: "clothes"},
	{bank: "МТС Деньги", title: "Отели", slug: "hotels"},
	{bank: "МТС Деньги", title: "Платные дороги", slug: "toll-roads"},
	{bank: "МТС Деньги", title: "Путешествия", slug: "travel"},
	{bank: "МТС Деньги", title: "Развлечения и Кино", slug: "entertainment"},
	{bank: "МТС Деньги", title: "Рестораны", slug: "restaurants"},
	{bank: "МТС Деньги", title: "Спортивные товары", slug: "sport-goods"},
	{bank: "МТС Деньги", title: "Стоматология", slug: "medicine"},
	{bank: "МТС Деньги", title: "Сувениры", slug: "souvenirs"},
	{bank: "МТС Деньги", title: "Супермаркеты", slug: "supermarkets"},
	{bank: "МТС Деньги", title: "Такси", slug: "taxi"},
	{bank: "МТС Деньги", title: "Такси, каршеринг и аренда авто", slug: "taxi"},
	{bank: "МТС Деньги", title: "Техника, электроника", slug: "electronics"},
	{bank: "МТС Деньги", title: "Топливо и АЗС", slug: "gas-stations"},
	{bank: "МТС Деньги", title: "Транспорт", slug: "transport"},
	{bank: "МТС Деньги", title: "Турагентства", slug: "travel-agencies"},
	{bank: "МТС Деньги", title: "Фастфуд", slug: "fastfood"},
	{bank: "МТС Деньги", title: "Фитнес", slug: "active-leisure"},
	{bank: "МТС Деньги", title: "Фото, Видео", slug: "photo-video"},
	{bank: "МТС Деньги", title: "Цветы", slug: "flowers"},
	{bank: "МТС Деньги", title: "Часы и украшения", slug: "jewelry"},
	{bank: "МТС Деньги", title: "На все!", slug: "all-purchases"},
	// Canonical-less: umbrella mixes, ecosystem codes, own services, merchants
	// and QR-channel rows — a canonical would make the lookup promise their
	// rate at an ordinary merchant.
	{bank: "МТС Деньги", title: "Налоги и штрафы", emoji: "🏛️"},
	// A donation by the bank, no cashback.
	{bank: "МТС Деньги", title: "Благотворительность", emoji: "🤝"},
	{bank: "МТС Деньги", title: "Бренды из-за рубежа", emoji: "📦"},
	{bank: "МТС Деньги", title: "Канцтовары", emoji: "✏️"},
	{bank: "МТС Деньги", title: "Шик-блеск-красота", emoji: "✨"},
	{bank: "МТС Деньги", title: "Сбер", emoji: "🟢"},
	{bank: "МТС Деньги", title: "Экосистема", emoji: "🔗"},
	{bank: "МТС Деньги", title: "Яндекс", emoji: "🟡"},
	{bank: "МТС Деньги", title: "Билеты в кино на МТС Live", emoji: "🎟️"},
	{bank: "МТС Деньги", title: "На концерт с Авиасейлс", emoji: "🎤"},
	{bank: "МТС Деньги", title: "Школа: одежда и покупки", emoji: "🎒"},
	{bank: "МТС Деньги", title: "Rostic's", emoji: "🍗"},
	{bank: "МТС Деньги", title: "Гемотест", emoji: "🧪"},
	{bank: "МТС Деньги", title: "Дом Лента", emoji: "🏠"},
	{bank: "МТС Деньги", title: "Читай Город", emoji: "📚"},
	{bank: "МТС Деньги", title: "CDEK.Отправления", emoji: "📦"},
	{bank: "МТС Деньги", title: "DPD", emoji: "📦"},
	{bank: "МТС Деньги", title: "Дринкит", emoji: "☕"},
	{bank: "МТС Деньги", title: "Магазины напитков", emoji: "🍷"},
	{bank: "МТС Деньги", title: "Пополнение App Store из России", emoji: "🍎"},
	{bank: "МТС Деньги", title: "Самокат", emoji: "🛒"},
	{bank: "МТС Деньги", title: "Супермаркеты по QR", emoji: "🔳"},
	{bank: "МТС Деньги", title: "Фастфуд и рестораны по QR", emoji: "🔳"},
	{bank: "МТС Деньги", title: "Транспорт по QR", emoji: "🔳"},
	{bank: "МТС Деньги", title: "Wildberries", emoji: "🛍️"},
	{bank: "МТС Деньги", title: "KION", emoji: "🎬"},
	{bank: "МТС Деньги", title: "МТС Music", emoji: "🎵"},
	{bank: "МТС Деньги", title: "МТС Live", emoji: "🎟️"},
	{bank: "МТС Деньги", title: "Ticketland", emoji: "🎫"},
	{bank: "МТС Деньги", title: "МТС Юрент", emoji: "🛴"},
	{bank: "МТС Деньги", title: "МТС Premium", emoji: "⭐"},
	{bank: "МТС Деньги", title: "МТС Junior", emoji: "🧒"},
	{bank: "МТС Деньги", title: "МТС Строки", emoji: "📖"},
	{bank: "МТС Деньги", title: "МТС Fog Play", emoji: "🎮"},
	{bank: "МТС Деньги", title: "МТС Оплата", emoji: "🎮"},
	{bank: "МТС Деньги", title: "МТС Все страховки", emoji: "🛡️"},
	{bank: "МТС Деньги", title: "МТС Флекс", emoji: "💳"},
	{bank: "МТС Деньги", title: "Оплата мобильной связи МТС", emoji: "📱"},
	{bank: "МТС Деньги", title: "Оплата интернета МТС", emoji: "🌐"},
	{bank: "МТС Деньги", title: "Спутниковое ТВ МТС", emoji: "📡"},
	{bank: "МТС Деньги", title: "Магазины МТС", emoji: "🏪"},
	{bank: "МТС Деньги", title: "Shop.mts.ru", emoji: "🏪"},
	{bank: "МТС Деньги", title: "MTC Pay", emoji: "📲"},
	{bank: "МТС Деньги", title: "Оплата по QR", emoji: "🔳"},
	{bank: "МТС Деньги", title: "Экосистема МТС", emoji: "🔴"},
	{bank: "МТС Деньги", title: "Оплата по QR за рубежом в Мой МТС", emoji: "🌍"},

	// Яндекс Про — «Все покупки» stands permanently alongside the six chosen
	// categories. The menu changes monthly and comes from the list in the card's
	// rules (Приложение № 1). The app words some rows differently: the rows down
	// to «Книги» are titled as in the app, the rest as in the rules.
	{bank: "Яндекс Про", title: "Все покупки", slug: "all-purchases"},
	{bank: "Яндекс Про", title: "Кафе и рестораны", slug: "restaurants"},
	{bank: "Яндекс Про", title: "Товары для дома", slug: "home-repair"},
	{bank: "Яндекс Про", title: "Аптеки", slug: "pharmacies"},
	{bank: "Яндекс Про", title: "Одежда и обувь", slug: "clothes"},
	{bank: "Яндекс Про", title: "Медицина", slug: "medicine"},
	{bank: "Яндекс Про", title: "Авиалинии", slug: "avia-tickets"},
	{bank: "Яндекс Про", title: "Ж/Д транспорт", slug: "rail-tickets"},
	{bank: "Яндекс Про", title: "Ювелирные украшения", slug: "jewelry"},
	{bank: "Яндекс Про", title: "Образование", slug: "education"},
	{bank: "Яндекс Про", title: "Кино", slug: "cinema"},
	{bank: "Яндекс Про", title: "Книги", slug: "books"},
	{bank: "Яндекс Про", title: "Развлечения", slug: "entertainment"},
	{bank: "Яндекс Про", title: "Городской транспорт", slug: "transport"},
	{bank: "Яндекс Про", title: "Цветы", slug: "flowers"},
	{bank: "Яндекс Про", title: "Красота", slug: "beauty"},
	{bank: "Яндекс Про", title: "Спорт и фитнес", slug: "active-leisure"},
	{bank: "Яндекс Про", title: "Супермаркеты", slug: "supermarkets"},
	{bank: "Яндекс Про", title: "Автоуслуги", slug: "auto-services"},
	{bank: "Яндекс Про", title: "Питомцы", slug: "pets"},
	{bank: "Яндекс Про", title: "Платные дороги и парковки", slug: "toll-roads"},
	{bank: "Яндекс Про", title: "Аренда авто", slug: "car-rental"},
	{bank: "Яндекс Про", title: "Водный транспорт", emoji: "🚢"},
	{bank: "Яндекс Про", title: "Игрушки и хобби", slug: "hobby"},
	{bank: "Яндекс Про", title: "Канцтовары", emoji: "✏️"},
	{bank: "Яндекс Про", title: "Отели", slug: "hotels"},
	{bank: "Яндекс Про", title: "Транспортные средства", slug: "car-purchase"},
	{bank: "Яндекс Про", title: "Страхование", slug: "insurance"},
	{bank: "Яндекс Про", title: "Такси", slug: "taxi"},
	{bank: "Яндекс Про", title: "Заправки", slug: "gas-stations"},
	{bank: "Яндекс Про", title: "Турагентства", slug: "travel-agencies"},
	{bank: "Яндекс Про", title: "Уборка и химчистка", slug: "household-services"},
	{bank: "Яндекс Про", title: "Фото", slug: "photo-video"},
	{bank: "Яндекс Про", title: "Цифровые товары", slug: "digital-goods"},

	// Газпромбанк — the bank's own MCC appendix («Категории покупок и MCC», in
	// force 17.12.2026). The picker shows 5–10 of these per client, six of them
	// «постоянные» (АЗС, ЖКХ, Транспорт и такси, Кафе и рестораны, Спортивные
	// товары, and Маркетплейсы with a subscription). The 1/3/4/6 % rate is a
	// property of the card balance, not of a row (ADR-0009). Catalog and MCC
	// data ship in lockstep.
	{bank: "Газпромбанк", title: "АЗС", slug: "gas-stations"},
	{bank: "Газпромбанк", title: "ЖКХ", slug: "utilities"},
	// Umbrella: 4111/4121/4131/4789/7512 — taxi and carsharing inside.
	{bank: "Газпромбанк", title: "Транспорт и такси", slug: "transport"},
	{bank: "Газпромбанк", title: "Кафе и рестораны", slug: "restaurants"},
	{bank: "Газпромбанк", title: "Фастфуд", slug: "fastfood"},
	{bank: "Газпромбанк", title: "Спортивные товары", slug: "sport-goods"},
	{bank: "Газпромбанк", title: "Маркетплейсы", slug: "marketplaces"},
	{bank: "Газпромбанк", title: "Супермаркеты", slug: "supermarkets"},
	{bank: "Газпромбанк", title: "Аптеки", slug: "pharmacies"},
	{bank: "Газпромбанк", title: "Медицинские услуги", slug: "medicine"},
	{bank: "Газпромбанк", title: "Автозапчасти", slug: "auto-parts"},
	{bank: "Газпромбанк", title: "Автоуслуги", slug: "auto-services"},
	{bank: "Газпромбанк", title: "Аренда авто", slug: "car-rental"},
	{bank: "Газпромбанк", title: "Алкоголь", slug: "alcohol"},
	{bank: "Газпромбанк", title: "Детские товары", slug: "kids"},
	{bank: "Газпромбанк", title: "Дом и ремонт", slug: "home-repair"},
	{bank: "Газпромбанк", title: "Домашние животные", slug: "pets"},
	{bank: "Газпромбанк", title: "Книги", slug: "books"},
	// Stationery has no canonical and does not map cleanly to books.
	{bank: "Газпромбанк", title: "Канцтовары", emoji: "✏️"},
	{bank: "Газпромбанк", title: "Косметика", slug: "cosmetics"},
	{bank: "Газпромбанк", title: "Образование", slug: "education"},
	{bank: "Газпромбанк", title: "Одежда и обувь", slug: "clothes"},
	// Umbrella over avia/rail/hotels/tours (649 codes).
	{bank: "Газпромбанк", title: "Путешествия", slug: "travel"},
	{bank: "Газпромбанк", title: "Развлечения", slug: "entertainment"},
	{bank: "Газпромбанк", title: "Салоны красоты", slug: "beauty"},
	{bank: "Газпромбанк", title: "Техника и электроника", slug: "electronics"},
	{bank: "Газпромбанк", title: "Фото и видео", slug: "photo-video"},
	{bank: "Газпромбанк", title: "Цветы", slug: "flowers"},
	{bank: "Газпромбанк", title: "Ювелирные изделия", slug: "jewelry"},
	{bank: "Газпромбанк", title: "Дьюти-фри", slug: "duty-free"},
	// Not in the appendix: offered to new clients alongside Супермаркеты.
	{bank: "Газпромбанк", title: "1% на всё", slug: "all-purchases"},
	// A service in place of cashback.
	{bank: "Газпромбанк", title: "100% Газпром Бонус", emoji: "🎁"},

	// СберБанк — Правила «СберСпасибо», Таблица 1 (редакция 01.09.2026),
	// verbatim. The table is the pool; a client's rung (Таблица 2) fixes how
	// many rows they may activate (2–6). Near-duplicate pairs («Такси» / «Такси
	// и каршеринг», «Рестораны» / «Кафе и рестораны», «Фитнес» / «Спорт и
	// фитнес») are distinct rows with distinct MCC sets, kept apart. Catalog and
	// MCC data ship in lockstep.
	{bank: "СберБанк", title: "На все покупки", slug: "all-purchases"},
	{bank: "СберБанк", title: "Супермаркеты", slug: "supermarkets"},
	{bank: "СберБанк", title: "АЗС", slug: "gas-stations"},
	{bank: "СберБанк", title: "Автозапчасти", slug: "auto-parts"},
	{bank: "СберБанк", title: "Автоуслуги", slug: "auto-services"},
	{bank: "СберБанк", title: "Штрафы ГИБДД", slug: "fines"},
	// 5462 + 5811–5814: fast food inside, like ОТП's «Рестораны, фастфуд».
	{bank: "СберБанк", title: "Кафе и рестораны", slug: "restaurants"},
	{bank: "СберБанк", title: "Рестораны", slug: "restaurants"},
	{bank: "СберБанк", title: "Фастфуд", slug: "fastfood"},
	{bank: "СберБанк", title: "Одежда и обувь", slug: "clothes"},
	{bank: "СберБанк", title: "Товары для дома", slug: "home-repair"},
	{bank: "СберБанк", title: "Товары для детей", slug: "kids"},
	{bank: "СберБанк", title: "Питомцы", slug: "pets"},
	{bank: "СберБанк", title: "Такси и каршеринг", slug: "taxi"},
	{bank: "СберБанк", title: "Такси", slug: "taxi"},
	{bank: "СберБанк", title: "Аренда авто", slug: "car-rental"},
	{bank: "СберБанк", title: "Транспорт", slug: "transport"},
	{bank: "СберБанк", title: "Кино и театр", slug: "cinema"},
	// The pure recreation row (cinema, theatre, bowling, attractions, parks).
	{bank: "СберБанк", title: "Впечатления", slug: "entertainment"},
	// Instruments, records, antiques, photo gear, boat rental, arcades — the
	// hobby half dominates the mix.
	{bank: "СберБанк", title: "Хобби и развлечения", slug: "hobby"},
	{bank: "СберБанк", title: "Парфюмерия и косметика", slug: "cosmetics"},
	{bank: "СберБанк", title: "Ювелирные изделия", slug: "jewelry"},
	{bank: "СберБанк", title: "Цифровые товары", slug: "digital-goods"},
	{bank: "СберБанк", title: "Цветы", slug: "flowers"},
	{bank: "СберБанк", title: "Книги", slug: "books"},
	{bank: "СберБанк", title: "Образование", slug: "education"},
	{bank: "СберБанк", title: "Салоны красоты", slug: "beauty"},
	{bank: "СберБанк", title: "Электроника и бытовая техника", slug: "electronics"},
	{bank: "СберБанк", title: "Медицинские услуги", slug: "medicine"},
	{bank: "СберБанк", title: "Аптеки", slug: "pharmacies"},
	{bank: "СберБанк", title: "Спорт и фитнес", slug: "active-leisure"},
	{bank: "СберБанк", title: "Фитнес", slug: "active-leisure"},
	{bank: "СберБанк", title: "Спортивные товары", slug: "sport-goods"},
	{bank: "СберБанк", title: "За оплату ЖКХ", slug: "utilities"},
	{bank: "СберБанк", title: "Связь, Интернет и ТВ", slug: "telecom"},
	// Channel-bound rows pay only inside «Сбербанк Онлайн» / the Тревел
	// section / a payment rail — no canonical, or the lookup would promise the
	// rate at any merchant of that kind (the «… в Городе» rule).
	{bank: "СберБанк", title: "ЖКХ в СберБанк Онлайн", emoji: "💡"},
	{bank: "СберБанк", title: "Транспортные карты", emoji: "🚌"},
	{bank: "СберБанк", title: "Маркетплейс ОСАГО", emoji: "🛡️"},
	{bank: "СберБанк", title: "СпасибоТревел", emoji: "🧳"},
	{bank: "СберБанк", title: "Авиа на СпасибоТревел", emoji: "✈️"},
	{bank: "СберБанк", title: "ЖД на СпасибоТревел", emoji: "🚆"},
	{bank: "СберБанк", title: "Отели на СпасибоТревел", emoji: "🏨"},
	{bank: "СберБанк", title: "Туры на СпасибоТревел", emoji: "🗺️"},
	{bank: "СберБанк", title: "На всё за оплату улыбкой", emoji: "😊"},
	{bank: "СберБанк", title: "На всё по SberPay NFC", emoji: "📱"},
	{bank: "СберБанк", title: "На всё за оплату Вжух", emoji: "💫"},
	{bank: "СберБанк", title: "На траты с близкими", emoji: "👪"},
	// Shops with a choice of their own beside the categories.
	{bank: "СберБанк", title: "Rendez Vous", emoji: "👠"},
	{bank: "СберБанк", title: "Пятёрочка", emoji: "🛒"},

	// Совкомбанк — Приложение №1 of the «Дебетовая карта с кешбэком на
	// категории» rules (версия 13.0, с 24.09.2026). The app deals 8 rows per
	// отчётный период (one boosted, seven generated) and the client picks 3 or 5
	// by «Оптима». Two umbrellas: «Авиа и Ж/Д билеты» → avia-tickets (rail
	// inside), «Транспорт» → transport (the car-rental block, taxi and auto
	// services inside).
	{bank: "Совкомбанк", title: "Рестораны и кафе", slug: "restaurants"},
	{bank: "Совкомбанк", title: "Дом, ремонт", slug: "home-repair"},
	{bank: "Совкомбанк", title: "Одежда и обувь", slug: "clothes"},
	{bank: "Совкомбанк", title: "Авиа и Ж/Д билеты", slug: "avia-tickets"},
	{bank: "Совкомбанк", title: "Путешествия", slug: "travel"},
	{bank: "Совкомбанк", title: "Электроника", slug: "electronics"},
	{bank: "Совкомбанк", title: "Аптеки", slug: "pharmacies"},
	{bank: "Совкомбанк", title: "Медицина", slug: "medicine"},
	{bank: "Совкомбанк", title: "Супермаркеты", slug: "supermarkets"},
	{bank: "Совкомбанк", title: "Топливо", slug: "gas-stations"},
	{bank: "Совкомбанк", title: "Транспорт", slug: "transport"},
	{bank: "Совкомбанк", title: "Цветы", slug: "flowers"},
	{bank: "Совкомбанк", title: "Ювелирные изделия", slug: "jewelry"},
	{bank: "Совкомбанк", title: "Красота", slug: "beauty"},
	{bank: "Совкомбанк", title: "Фото, Видео", slug: "photo-video"},
	{bank: "Совкомбанк", title: "Детские товары", slug: "kids"},
	{bank: "Совкомбанк", title: "Животные", slug: "pets"},
	{bank: "Совкомбанк", title: "Образование", slug: "education"},
	{bank: "Совкомбанк", title: "Развлечения", slug: "entertainment"},
	{bank: "Совкомбанк", title: "Спорттовары", slug: "sport-goods"},
	{bank: "Совкомбанк", title: "На всё", slug: "all-purchases"},

	// Банк Синара — Приложение №1 of «Условия бонусной программы «БОНУС КЛУБ»»
	// (the «Та Самая» debit card, версия 5.9): the whole list, from which the
	// app offers 11 a month and the client picks 4. «Город» is an umbrella
	// (transit, taxi, carsharing, toll roads); «Маркетплейсы» is defined by
	// merchant names; «На все» is the base row.
	{bank: "Банк Синара", title: "АЗС, в том числе для электромобилей", slug: "gas-stations"},
	{bank: "Банк Синара", title: "Аптеки", slug: "pharmacies"},
	{bank: "Банк Синара", title: "Город", slug: "transport"},
	{bank: "Банк Синара", title: "Детские товары", slug: "kids"},
	{bank: "Банк Синара", title: "Дом, ремонт", slug: "home-repair"},
	{bank: "Банк Синара", title: "Досуг и развлечения", slug: "entertainment"},
	{bank: "Банк Синара", title: "Животные", slug: "pets"},
	{bank: "Банк Синара", title: "ЖКУ (жилищно-коммунальные услуги)", slug: "utilities"},
	{bank: "Банк Синара", title: "Книги", slug: "books"},
	{bank: "Банк Синара", title: "Красота и здоровье", slug: "beauty"},
	{bank: "Банк Синара", title: "Маркетплейсы", slug: "marketplaces"},
	{bank: "Банк Синара", title: "Музыка", slug: "music"},
	{bank: "Банк Синара", title: "Одежда и обувь", slug: "clothes"},
	{bank: "Банк Синара", title: "Рестораны", slug: "restaurants"},
	{bank: "Банк Синара", title: "Супермаркеты", slug: "supermarkets"},
	{bank: "Банк Синара", title: "Фастфуд", slug: "fastfood"},
	{bank: "Банк Синара", title: "Цветы и подарки", slug: "flowers"},
	{bank: "Банк Синара", title: "Часы и ювелирные изделия", slug: "jewelry"},
	{bank: "Банк Синара", title: "Электроника и техника для дома", slug: "electronics"},
	{bank: "Банк Синара", title: "Магазины беспошлинной торговли (Duty Free)", slug: "duty-free"},
	{bank: "Банк Синара", title: "На все", slug: "all-purchases"},
	// Department and variety stores (5310/5311/5331) map cleanly to nothing.
	{bank: "Банк Синара", title: "Универмаги и универсамы", emoji: "🏬"},

	// WB Банк — Приложение 1 of the loyalty program's rules (2026-12-25): the
	// whole list, from which the app offers each client about ten a month.
	{bank: "WB Банк", title: "Автоуслуги и автозапчасти", slug: "auto-services"},
	{bank: "WB Банк", title: "Заправки", slug: "gas-stations"},
	{bank: "WB Банк", title: "Платные дороги и парковки", slug: "toll-roads"},
	{bank: "WB Банк", title: "Дом и ремонт", slug: "home-repair"},
	{bank: "WB Банк", title: "Бытовые услуги", slug: "household-services"},
	{bank: "WB Банк", title: "Питомцы", slug: "pets"},
	{bank: "WB Банк", title: "Продукты", slug: "supermarkets"},
	{bank: "WB Банк", title: "Кафе и рестораны", slug: "restaurants"},
	{bank: "WB Банк", title: "Фастфуд", slug: "fastfood"},
	{bank: "WB Банк", title: "Впечатления", slug: "entertainment"},
	{bank: "WB Банк", title: "Хобби и творчество", slug: "hobby"},
	{bank: "WB Банк", title: "Цифровые подписки", slug: "subscriptions"},
	{bank: "WB Банк", title: "Театры и кино", slug: "cinema"},
	{bank: "WB Банк", title: "Искусство", slug: "culture"},
	{bank: "WB Банк", title: "Книги и канцтовары", slug: "books"},
	{bank: "WB Банк", title: "Образование", slug: "education"},
	{bank: "WB Банк", title: "Спортивные товары", slug: "sport-goods"},
	{bank: "WB Банк", title: "Фитнес", slug: "active-leisure"},
	{bank: "WB Банк", title: "Аптеки", slug: "pharmacies"},
	{bank: "WB Банк", title: "Красота", slug: "beauty"},
	{bank: "WB Банк", title: "Медицинские услуги", slug: "medicine"},
	{bank: "WB Банк", title: "Авиабилеты", slug: "avia-tickets"},
	{bank: "WB Банк", title: "Ж/д билеты", slug: "rail-tickets"},
	{bank: "WB Банк", title: "Отели и турагентства", slug: "hotels"},
	{bank: "WB Банк", title: "Duty free", slug: "duty-free"},
	{bank: "WB Банк", title: "Такси и аренда авто", slug: "taxi"},
	{bank: "WB Банк", title: "Городской транспорт", slug: "transport"},
	{bank: "WB Банк", title: "Одежда и обувь", slug: "clothes"},
	{bank: "WB Банк", title: "Детские товары", slug: "kids"},
	{bank: "WB Банк", title: "Электроника и техника", slug: "electronics"},
	{bank: "WB Банк", title: "Ювелирные украшения", slug: "jewelry"},
	{bank: "WB Банк", title: "Цветы", slug: "flowers"},
	{bank: "WB Банк", title: "Маркетплейсы", slug: "marketplaces"},
	{bank: "WB Банк", title: "На всё", slug: "all-purchases"},
	// A shop the menu offers as a category that takes a slot.
	{bank: "WB Банк", title: "Рив Гош", emoji: "💄"},
}

// Run loads all seed data.
func Run(ctx context.Context, pool *pgxpool.Pool) error {
	for _, p := range programs {
		if err := seedBank(ctx, pool, p.bank); err != nil {
			return err
		}
	}
	for _, b := range extraBanks {
		if err := seedBank(ctx, pool, b); err != nil {
			return err
		}
	}

	for _, p := range programs {
		if _, err := pool.Exec(ctx, `
			insert into cashback_program (bank_id, name, period_type, selection_mode, currency_kind,
			                              points_label, selection_opens_day, mid_period_add, activation, notes,
			                              currency_choice)
			select b.id, $2, $3::cashback_period_type, $4::cashback_selection_mode,
			       $5::cashback_currency_kind, nullif($6, ''), nullif($7, 0),
			       $8::cashback_mid_period_add, $9::cashback_activation, nullif($10, ''), $11
			from bank b
			where b.name = $1
			  and not exists (select 1
			                  from cashback_program cp
			                  where cp.bank_id = b.id and cp.name = $2)`,
			p.bank, p.name, p.periodType, p.selectionMode, p.currencyKind,
			p.pointsLabel, p.opensDay, p.midPeriodAdd, p.activation, p.notes, p.currencyChoice); err != nil {
			return fmt.Errorf("seed program %s: %w", p.bank, err)
		}
		// Every column here is reference data, not user data, and the insert
		// guard above leaves a pre-existing program exactly as first seeded —
		// which stranded prod on the 'unknown' defaults, then on stale notes,
		// then on a null selection_opens_day. Refresh the whole row rather than
		// adding one column at a time as each turns out to be wrong.
		if _, err := pool.Exec(ctx, `
			update cashback_program cp
			set period_type         = $3::cashback_period_type,
			    selection_mode      = $4::cashback_selection_mode,
			    currency_kind       = $5::cashback_currency_kind,
			    points_label        = nullif($6, ''),
			    selection_opens_day = nullif($7, 0),
			    mid_period_add      = $8::cashback_mid_period_add,
			    activation          = $9::cashback_activation,
			    notes               = nullif($10, ''),
			    ecosystem_own_code  = $11,
			    currency_choice     = $12
			from bank b
			where b.id = cp.bank_id
			  and b.name = $1
			  and cp.name = $2`,
			p.bank, p.name, p.periodType, p.selectionMode, p.currencyKind,
			p.pointsLabel, p.opensDay, p.midPeriodAdd, p.activation, p.notes, p.ecosystemOwnCode, p.currencyChoice); err != nil {
			return fmt.Errorf("seed program refresh %s: %w", p.bank, err)
		}
		for _, t := range p.tiers {
			if _, err := pool.Exec(ctx, `
				insert into program_tier (program_id, name, is_paid_subscription, cap_value, cap_scope,
				                          cap_per_category, max_categories, notes)
				select cp.id, $3, $4, nullif($5, '')::numeric, $6::cashback_cap_scope,
				       nullif($7, '')::numeric, nullif($8, 0), nullif($9, '')
				from cashback_program cp
				         join bank b on b.id = cp.bank_id
				where b.name = $1
				  and cp.name = $2
				  and not exists (select 1
				                  from program_tier pt
				                  where pt.program_id = cp.id and pt.name = $3)`,
				p.bank, p.name, t.name, t.paid, t.capValue, t.capScope,
				t.capPerCategory, t.maxCategories, t.notes); err != nil {
				return fmt.Errorf("seed tier %s/%s: %w", p.bank, t.name, err)
			}
			// Caps and slot counts are knowledge-derived reference facts, same
			// as the program policy above — refresh them on existing rows.
			// Without this the insert guard pins a database to whatever the
			// tiers were on first seed, so a corrected cap never lands: Alfa
			// Only shipped 15 000 ₽ against a documented 30 000 ₽ because the
			// constant was the only thing anyone changed.
			if _, err := pool.Exec(ctx, `
				update program_tier pt
				set is_paid_subscription = $4,
				    cap_value            = nullif($5, '')::numeric,
				    cap_scope            = $6::cashback_cap_scope,
				    cap_per_category     = nullif($7, '')::numeric,
				    max_categories       = nullif($8, 0),
				    notes                = nullif($9, '')
				from cashback_program cp
				         join bank b on b.id = cp.bank_id
				where pt.program_id = cp.id
				  and b.name = $1
				  and cp.name = $2
				  and pt.name = $3`,
				p.bank, p.name, t.name, t.paid, t.capValue, t.capScope,
				t.capPerCategory, t.maxCategories, t.notes); err != nil {
				return fmt.Errorf("refresh tier %s/%s: %w", p.bank, t.name, err)
			}
		}
	}

	if err := seedPurchaseCeilings(ctx, pool); err != nil {
		return err
	}
	if err := seedPointsUses(ctx, pool); err != nil {
		return err
	}

	for _, c := range canonicalCategories {
		if _, err := pool.Exec(ctx, `
			insert into canonical_category (slug, title_ru, emoji)
			values ($1, $2, $3)
			on conflict (slug) do nothing`, c[0], c[1], c[2]); err != nil {
			return fmt.Errorf("seed category %s: %w", c[0], err)
		}
		// Emoji are knowledge-derived reference data — refresh existing rows
		// too (same rationale as the program-policy pass above).
		if _, err := pool.Exec(ctx, `
			update canonical_category
			set emoji = $2
			where slug = $1`, c[0], c[2]); err != nil {
			return fmt.Errorf("seed category emoji %s: %w", c[0], err)
		}
	}

	// The global alias (user_id null) is knowledge-derived, so it REFRESHES on
	// re-runs like the catalog rows below. Until 00019 this was `do nothing`
	// while the API upserted the same row, so a mapping recorded by any single
	// account overwrote the seeded one for everyone and the seed could not take
	// it back. Per-account mappings are separate rows and stay untouched.
	for _, a := range aliases {
		if _, err := pool.Exec(ctx, `
			insert into bank_category_alias (canonical_category_id, bank_id, raw_title, user_id)
			select cc.id, b.id, $3, null
			from canonical_category cc,
			     bank b
			where cc.slug = $1
			  and b.name = $2
			on conflict (bank_id, raw_title, user_id)
				do update set canonical_category_id = excluded.canonical_category_id`, a.slug, a.bank, a.raw); err != nil {
			return fmt.Errorf("seed alias %s/%s: %w", a.bank, a.raw, err)
		}
	}

	for _, r := range retiredAliases {
		if _, err := pool.Exec(ctx, `
			delete from bank_category_alias a
			using bank b
			where b.id = a.bank_id
			  and b.name = $1
			  and a.raw_title = $2
			  and a.user_id is null`, r.bank, r.raw); err != nil {
			return fmt.Errorf("seed retire alias %s/%s: %w", r.bank, r.raw, err)
		}
	}

	// Retired titles go first, so a rename never leaves both spellings behind.
	for _, r := range retiredBankCategories {
		if _, err := pool.Exec(ctx, `
			with retired as (
				select bc.id,
				       exists (select from category_offer co where co.bank_category_id = bc.id) as cited
				from bank_category bc
				         join bank b on b.id = bc.bank_id
				where b.name = $1
				  and bc.title = $2
				  and bc.created_by is null
				  and not bc.is_custom
			), hidden as (
				update bank_category set active = false
				where id in (select id from retired where cited)
			)
			delete from bank_category
			where id in (select id from retired where not cited)`, r.bank, r.title); err != nil {
			return fmt.Errorf("seed retire bank category %s/%s: %w", r.bank, r.title, err)
		}
	}

	// Picker catalogs: seeded rows are knowledge-derived, so kind/canonical/
	// emoji REFRESH on re-runs (the 2026-07-21 спец→regular correction proved
	// manual-SQL-per-correction unworkable). The conflict target is the global
	// row (created_by null) — since 00019 a user's row with the same (bank,
	// title) is a separate row that no longer squats the title, and the
	// is_custom guard now only spares a pre-00019 custom row that could not be
	// attributed to an account.
	for _, c := range bankCategories {
		if err := seedBankCategory(ctx, pool, c); err != nil {
			return fmt.Errorf("seed bank category %s/%s: %w", c.bank, c.title, err)
		}
	}
	if err := seedPurchaseSteps(ctx, pool); err != nil {
		return err
	}

	if err := seedBankServices(ctx, pool); err != nil {
		return err
	}

	// Brand colors are knowledge-derived reference data — refresh
	// unconditionally.
	for name, hex := range bankColors {
		if _, err := pool.Exec(ctx, `
			update bank
			set color_hex = $2
			where name = $1`, name, hex); err != nil {
			return fmt.Errorf("seed bank color %s: %w", name, err)
		}
	}

	// MCC dictionary + per-bank category→MCC membership (embedded CSVs,
	// derived from the curated source — see mcc.go).
	return seedMCC(ctx, pool)
}

// seedBankCategory writes one shared catalog row. When that puts a title into
// the picker that was not there before, accounts' own rows with the same title
// are folded into it. One transaction: «was not there before» is known only
// once.
func seedBankCategory(ctx context.Context, pool *pgxpool.Pool, c bankCategory) error {
	kind := c.kind
	if kind == "" {
		kind = "regular"
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var id int64
		var arrived bool // xmax is 0 on a row this statement inserted
		err := tx.QueryRow(ctx, `
			insert into bank_category (bank_id, title, canonical_category_id, kind, emoji, is_custom, created_by, active)
			select b.id, $2,
			       (select cc.id from canonical_category cc where cc.slug = nullif($3, '')),
			       $4::cashback_offer_kind, nullif($5, ''), false, null, $6
			from bank b
			where b.name = $1
			on conflict (bank_id, title, created_by) do update
				set canonical_category_id = excluded.canonical_category_id,
				    kind                  = excluded.kind,
				    emoji                 = excluded.emoji
			where not bank_category.is_custom
			returning id, xmax = 0 and active`,
			c.bank, c.title, c.slug, kind, c.emoji, !c.inactive).Scan(&id, &arrived)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // a pre-00019 custom row holds the title
		}
		if err != nil {
			return err
		}
		if c.returned {
			shown, err := tx.Exec(ctx, `update bank_category set active = true where id = $1 and not active`, id)
			if err != nil {
				return err
			}
			arrived = arrived || shown.RowsAffected() > 0
		}
		if !arrived {
			return nil
		}
		return foldOwnRows(ctx, tx, id, c.title)
	})
}

// foldOwnRows moves recorded menus from accounts' own rows titled like the
// shared row to that row, and deletes the emptied ones: the picker would list
// the title twice, and an own row has no MCC list. A row its author mapped to
// another category or gave an icon stays, since the shared row cannot hold
// that. raw_title, percents and existing mappings are left as recorded.
func foldOwnRows(ctx context.Context, tx pgx.Tx, sharedID int64, title string) error {
	// The lock keeps a menu line from citing the row while it is deleted.
	rows, err := tx.Query(ctx, `
		select own.id, own.title
		from bank_category own
		         join bank_category shared on shared.id = $1 and shared.bank_id = own.bank_id
		where own.created_by is not null
		  and own.is_custom
		  and own.active
		  and own.emoji is null
		  and (own.canonical_category_id is null
		    or own.canonical_category_id = shared.canonical_category_id)
		for update of own`, sharedID)
	if err != nil {
		return err
	}
	var same []int64
	var id int64
	var ownTitle string
	if _, err := pgx.ForEachRow(rows, []any{&id, &ownTitle}, func() error {
		if cashback.SameTitle(ownTitle, title) {
			same = append(same, id)
		}
		return nil
	}); err != nil {
		return err
	}
	if len(same) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		update category_offer co
		set bank_category_id      = shared.id,
		    canonical_category_id = coalesce(co.canonical_category_id, shared.canonical_category_id)
		from bank_category shared
		where shared.id = $1
		  and co.bank_category_id = any ($2)`, sharedID, same); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `delete from bank_category where id = any ($1)`, same)
	return err
}

func seedBank(ctx context.Context, pool *pgxpool.Pool, name string) error {
	// bank.name is unique since 00031, so this is both race-free and the
	// database's own guarantee rather than this query's. The previous
	// `where not exists` form let two concurrent seed runs both pass the check
	// and both insert.
	_, err := pool.Exec(ctx, `
		insert into bank (name)
		values ($1)
		on conflict (name) do nothing`, name)
	if err != nil {
		return fmt.Errorf("seed bank %s: %w", name, err)
	}
	return nil
}
