package seed

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pointsUse is one way to spend a program's points (migration 00049).
type pointsUse struct {
	kind      string // discount | rubles
	title     string
	rate      string // rubles per point, when everyone gets the same
	rates     []pointsRate
	condition string
	minimum   string
	limit     string
	note      string
}

// pointsRate is one tariff's rate, for a way whose rate depends on it.
type pointsRate struct{ tariff, rate string }

type pointsTerms struct {
	bank    string
	summary string // one line for the bank's own screen
	expiry  string
	rules   string // the bank's own terms
	uses    []pointsUse
}

const pointsCheckedOn = "2026-12-27"

// Within a bank the uses go from the most widely available to the narrowest.
// Offers with an end date are left out.
var pointsPrograms = []pointsTerms{
	{
		bank:    "Яндекс Пэй",
		summary: "1 балл = 1 ₽ в сервисах Яндекса и у партнёров",
		expiry:  "На уровне Бронзовый через 3 месяца, на Серебряном через 12, на Золотом не сгорают. Без подписки Плюс через 30 дней.",
		rules:   "https://yandex.ru/legal/plus_loyalty_conditions/ru/",
		uses: []pointsUse{
			{kind: "discount", title: "Сервисы Яндекса", rate: "1",
				condition: "нужна подписка Плюс",
				note:      "Go, Маркет, Лавка, Еда, Афиша, Заправки, Путешествия и другие. На Маркете есть исключения."},
			{kind: "discount", title: "Магазины-партнёры через Яндекс Пэй", rate: "1",
				condition: "нужна подписка Плюс, хотя бы 10 ₽ надо доплатить деньгами"},
			{kind: "rubles", title: "Возврат за покупку", rate: "1",
				condition: "уровень Серебряный (раз в месяц) или Золотой (без ограничений)",
				minimum:   "покупка от 100 ₽",
				limit:     "покупка до 10 000 ₽, всего до 10 000 ₽ в месяц",
				note:      "Покупка по карте Пэй за последние 30 дней, но не в сервисах Яндекса и не оплата связи или ЖКУ."},
		},
	},
	{
		bank:    "Газпромбанк",
		summary: "1 балл = 0,5–1 ₽, зависит от подписки и остатка",
		expiry:  "Через 12 месяцев.",
		rules:   "https://www.gazprombank.ru/upload/files/iblock/e18/7xguoxqjoud692e5g62h32cxcltbpob2/Programma-loyalnosti-Banka-GPB-_AO_-po-nachisleniyu-keshbeka-_deystvuet-s-17.12.2026_.pdf",
		uses: []pointsUse{
			// The bank fixes a month's rate from the month before it.
			{kind: "rubles", title: "Перевод в рубли",
				rates: []pointsRate{
					{"Без подписки, остаток до 30 000 ₽", "0.5"},
					{"Без подписки, остаток от 30 000 ₽", "0.8"},
					{"С подпиской «Газпром Бонус»", "1"},
				},
				minimum: "500 баллов",
				note:    "Остаток средний за прошлый месяц. Зарплатным клиентам с остатком от 30 000 ₽ курс 1 ₽ и без подписки."},
			{kind: "discount", title: "Оплата подписки «Газпром Бонус»", rate: "1"},
		},
	},
	{
		bank:    "МКБ",
		summary: "1 балл = 1 ₽, только возврат за прошлые покупки",
		expiry:  "Через 12 месяцев. Все сразу, если 180 дней не заходить в МКБ Онлайн или не совершать операций, кроме уровня «Эксклюзивный».",
		rules:   "https://mkb.ru/personal/cards/privileges",
		uses: []pointsUse{
			{kind: "rubles", title: "Возврат за покупку", rate: "1",
				condition: "покупка прошлого месяца и только целиком",
				limit:     "от 500 до 100 000 баллов в месяц, зависит от уровня",
				note:      "В МКБ Онлайн открой «МКБ Бонус» и выбери покупку. В магазинах баллами платить нельзя."},
		},
	},
	{
		bank:    "СберБанк",
		summary: "1 бонус = 1 ₽ у партнёров, в рубли 0,5–0,7 ₽",
		expiry:  "Через 24 месяца. Все сразу после 12 месяцев без операций. Могут сгореть, если 6 месяцев подряд не выбирать категории.",
		rules:   "https://www.sberbank.ru/common/img/spasibo/docs/loyalty_rules.pdf",
		uses: []pointsUse{
			{kind: "discount", title: "Партнёры и сервисы Сбера", rate: "1",
				condition: "до 99% цены, хотя бы 1 ₽ надо доплатить деньгами",
				note:      "На Мегамаркете часто бывают короткие акции, когда бонус стоит дороже. Курс смотри в приложении."},
			// п. 5.3.1: «1,2 Бонуса = 1 рубль стоимости Товара».
			{kind: "discount", title: "Авиабилеты, поезда и отели на СпасибоТревел", rate: "0.83",
				note: "1 ₽ стоит 1,2 бонуса."},
			// The rules leave these rates to the operator and print no number
			// (п. 5.1.3); the app states them.
			{kind: "rubles", title: "Обмен на рубли", rates: sberRubleRates,
				limit: "до 10 000 ₽ в месяц",
				note:  sberRubleNote},
			{kind: "rubles", title: "Возврат за платёж в СберБанк Онлайн", rates: sberRubleRates,
				condition: "ЖКУ, мобильная связь и другие платежи за последние 45 дней",
				note:      sberRubleNote},
		},
	},
	{
		bank:    "Яндекс Про",
		summary: "1 балл = 1 ₽ в сервисах Яндекса",
		expiry:  "Без подписки Плюс через 30 дней.",
		rules:   "https://yandex.ru/support/pro-card/ru/cashback",
		uses: []pointsUse{
			{kind: "discount", title: "Сервисы Яндекса", rate: "1",
				condition: "нужна подписка Плюс",
				note:      "Go, Еда, Деливери, Маркет, Лавка, Путешествия, Афиша, Драйв, Заправки и сама подписка."},
		},
	},
	{
		bank:    "ОТП Банк",
		summary: "1 балл = 1 ₽, перевод в рубли от 500 баллов",
		expiry:  "Через 365 дней.",
		rules:   "https://www.otpbank.ru/media/documents/otpcard/pbp-priveleg.pdf",
		uses: []pointsUse{
			{kind: "rubles", title: "Перевод в рубли", rate: "1",
				condition: "в любой день",
				minimum:   "500 баллов"},
		},
	},
	{
		bank:    "МТС Деньги",
		summary: "1 балл = 1 ₽ в МТС, обычно нужен МТС Premium",
		expiry:  "Через 3 месяца. С МТС Premium не сгорают.",
		rules:   "https://support.mts.ru/karti_mts_dengi/keshbek-i-vibor-kategorii/na-chto-potratit-keshbek",
		uses: []pointsUse{
			{kind: "discount", title: "Связь, домашний интернет и магазины МТС", rate: "1",
				condition: "нужен МТС Premium",
				note:      "Без подписки баллы можно отдать на благотворительность."},
			{kind: "rubles", title: "Возврат за покупку", rate: "1",
				condition: "нужен МТС Premium; банк открыл это пока не всем",
				minimum:   "500 баллов, покупка от 500 ₽",
				note:      "Покупка целиком за последние 30 дней, кроме супермаркетов."},
		},
	},
	{
		bank:    "Банк Синара",
		summary: "1 балл = 1 ₽, перевод в рубли от 1 000 баллов",
		expiry:  "Через 12 месяцев без начислений и списаний.",
		rules:   "https://cdn.sinara.ru/files/actions/Bonus_5_9.pdf",
		uses: []pointsUse{
			{kind: "rubles", title: "Перевод в рубли", rate: "1",
				minimum: "1 000 баллов"},
		},
	},
	{
		bank:    "WB Банк",
		summary: "1 балл = 1 ₽ на Wildberries",
		expiry:  "Через 12 месяцев.",
		rules:   "https://legal.wildberries.ru/loyalty-program/country/ru/lang/ru/",
		uses: []pointsUse{
			{kind: "discount", title: "Покупки на Wildberries", rate: "1",
				condition: "оплата с WB Кошелька, хотя бы 1 ₽ за каждый товар надо доплатить деньгами",
				note:      "Не действует на товары из-за рубежа, товары от частных лиц и покупки в кредит или рассрочку. Наибольшую скидку Wildberries ставит сам."},
		},
	},
}

var sberRubleRates = []pointsRate{
	{"Без подписки", "0.5"},
	{"Со СберПрайм+", "0.6"},
	{"С пакетом СберПремьер", "0.7"},
}

const sberRubleNote = "Банк может дать личный курс, он виден в приложении. Для СберПервого и Private Banking курс отдельно не указан."

// seedPointsUses rewrites every program's points terms, so a way the bank has
// closed disappears too. Nothing references the rows.
func seedPointsUses(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `delete from points_use`); err != nil {
			return fmt.Errorf("clear points uses: %w", err)
		}
		for _, p := range pointsPrograms {
			var programID int64
			if err := tx.QueryRow(ctx, `
				update cashback_program cp
				set points_summary    = $2,
				    points_expiry     = $3,
				    points_rules_url  = $4,
				    points_checked_on = $5::date
				from bank b
				where b.id = cp.bank_id
				  and b.name = $1
				  and cp.currency_kind = 'points'
				returning cp.id`, p.bank, p.summary, p.expiry, p.rules, pointsCheckedOn).Scan(&programID); err != nil {
				return fmt.Errorf("points terms %s: %w", p.bank, err)
			}
			position := 0
			for _, u := range p.uses {
				rates := u.rates
				if len(rates) == 0 {
					rates = []pointsRate{{"", u.rate}}
				}
				for _, r := range rates {
					if _, err := tx.Exec(ctx, `
						insert into points_use (program_id, position, kind, title, tariff, rub_per_point,
						                        condition, minimum, spending_limit, note)
						values ($1, $2, $3, $4, nullif($5, ''), $6::numeric,
						        nullif($7, ''), nullif($8, ''), nullif($9, ''), nullif($10, ''))`,
						programID, position, u.kind, u.title, r.tariff, r.rate,
						u.condition, u.minimum, u.limit, u.note); err != nil {
						return fmt.Errorf("points use %s/%s: %w", p.bank, u.title, err)
					}
					position++
				}
			}
		}
		return nil
	})
}
