package seed

import (
	"testing"

	"github.com/sqkrv/sharespences/internal/cashback"
)

func findProgram(t *testing.T, bank string) program {
	t.Helper()
	for _, p := range programs {
		if p.bank == bank {
			return p
		}
	}
	t.Fatalf("no program for %s", bank)
	return program{}
}

// The caps and slot counts each bank publishes, as of 2026-12. A zero slot
// count or an empty cap means the bank sets none.
func TestTierTermsMatchPublishedRules(t *testing.T) {
	cases := []struct {
		bank, tier     string
		capValue       string
		capPerCategory string
		slots          int
	}{
		{"ВТБ", "Мультикарта", "3000", "", 3},
		{"ВТБ", "Привилегия-Мультикарта", "30000", "", 5},
		{"ВТБ", "Прайм+", "100000", "", 3},
		{"Ozon Банк", "Ozon Premium", "3000", "1500", 5},
		{"Газпромбанк", "Стандартный", "5000", "", 5},
		{"Газпромбанк", "Газпром Бонус «Плюс»", "10000", "", 6},
		{"Газпромбанк", "Газпром Бонус «Премиум»", "40000", "", 7},
		{"МКБ", "Без пакета", "500", "", 2},
		{"МКБ", "Стандарт", "3000", "", 3},
		{"МКБ", "Выгодный", "3000", "", 3},
		{"МКБ", "Премиальный без сегмента «Премиум»", "5000", "", 4},
		{"МКБ", "Премиальный", "20000", "", 4},
		{"МКБ", "Эксклюзивный", "50000", "", 4},
		{"СберБанк", "СберПремьер, уровни 1–3", "20000", "", 5},
		{"СберБанк", "СберПервый, уровень 4", "50000", "", 5},
		{"СберБанк", "СберПервый 5, Private Banking 6", "", "", 6},
		{"СберБанк", "СберПервый (старый пакет)", "20000", "", 5},
		{"Т-Банк", "Private", "100000", "", 0},
		{"ОТП Банк", "ОТП Карта", "3000", "", 4},
		{"ОТП Банк", "Зарплатный клиент", "5000", "", 5},
		{"ОТП Банк", "Premium Light", "5000", "", 6},
		{"ОТП Банк", "Premium", "20000", "", 8},
		{"ОТП Банк", "Private", "100000", "", 0},
		{"УБРиР", "Базовый", "3000", "500", 3},
		{"УБРиР", "Подписка «Моя жизнь+»", "5000", "", 3},
		{"Примсоцбанк", "Стандартный", "2500", "1000", 4},
		{"Примсоцбанк", "Зарплатный", "3500", "1000", 5},
		{"Примсоцбанк", "Премиальный", "5000", "1500", 4},
		{"Примсоцбанк", "Персона Мир Supreme", "10000", "1500", 4},
		{"Примсоцбанк", "Подписка «Кэш+»", "5000", "1000", 5},
		{"Примсоцбанк", "Премиальный с подпиской «Кэш+»", "7000", "1500", 5},
		{"Примсоцбанк", "Персона Мир Supreme с подпиской «Кэш+»", "15000", "1500", 5},
	}
	for _, c := range cases {
		var got *tier
		for _, tr := range findProgram(t, c.bank).tiers {
			if tr.name == c.tier {
				got = &tr
				break
			}
		}
		if got == nil {
			t.Errorf("%s / %s: tier missing", c.bank, c.tier)
			continue
		}
		if got.capValue != c.capValue || got.capPerCategory != c.capPerCategory || got.maxCategories != c.slots {
			t.Errorf("%s / %s = cap %q, per category %q, %d slots; want %q, %q, %d",
				c.bank, c.tier, got.capValue, got.capPerCategory, got.maxCategories,
				c.capValue, c.capPerCategory, c.slots)
		}
	}
}

func TestGazprombankPaysPoints(t *testing.T) {
	p := findProgram(t, "Газпромбанк")
	if p.currencyKind != "points" || p.pointsLabel == "" {
		t.Errorf("currency = %q, label %q; want points with a label", p.currencyKind, p.pointsLabel)
	}
	if p.midPeriodAdd != "locked_after_first" {
		t.Errorf("midPeriodAdd = %q, want locked_after_first", p.midPeriodAdd)
	}
}

// A title on both lists would be deleted and re-created by every seed run,
// which drops its MCC memberships and fails outright once an offer cites it.
func TestRetiredTitlesAreNotInTheCatalog(t *testing.T) {
	retired := map[[2]string]bool{}
	for _, r := range retiredBankCategories {
		retired[[2]string{r.bank, r.title}] = true
	}
	for _, c := range bankCategories {
		if retired[[2]string{c.bank, c.title}] {
			t.Errorf("%s «%s» is both retired and seeded", c.bank, c.title)
		}
	}
}

func TestCatalogCarriesCurrentPickerRows(t *testing.T) {
	have := map[[2]string]bool{}
	for _, c := range bankCategories {
		key := [2]string{c.bank, cashback.NormalizeTitle(c.title)}
		if have[key] {
			t.Errorf("%s «%s» is seeded twice", c.bank, c.title)
		}
		have[key] = true
	}
	for _, w := range [][2]string{
		{"Альфа-Банк", "Супермаркеты"},
		{"Т-Банк", "Медицина"},
		{"Т-Банк", "Ювелирные изделия и часы"},
		{"Яндекс Пэй", "Салоны красоты"},
		{"Яндекс Пэй", "Парфюмерия и косметика"},
		{"ВТБ", "Вайлдберриз"},
		{"ВТБ", "ЖКУ в ВТБ-Онлайн"},
		{"МТС Деньги", "Налоги и штрафы"},
		{"МТС Деньги", "Благотворительность"},
		{"ОТП Банк", "Дом и ремонт"},
		{"Совкомбанк", "На всё"},
		{"Банк Синара", "ЖКУ (жилищно-коммунальные услуги)"},
		{"УБРиР", "hollyshop онлайн"},
		{"WB Банк", "Рив Гош"},
		{"МКБ", "Четыре лапы"},
		{"Альфа-Банк", "Штрафы ГАИ"},
		{"Альфа-Банк", "ВкусВилл"},
		{"Альфа-Банк", "Перекрёсток доставка"},
		{"Альфа-Банк", "Рестораны в городе"},
		{"МТС Деньги", "Кафе и рестораны"},
		{"МТС Деньги", "Rostic's"},
		{"Газпромбанк", "100% Газпром Бонус"},
		{"Альфа-Банк", "Чижик"},
		{"Альфа-Банк", "Суперигра"},
		{"Альфа-Банк", "РИВ ГОШ"},
		{"Альфа-Банк", "Еаптека"},
		{"Альфа-Банк", "KARI"},
		{"ВТБ", "Подружка"},
		{"ВТБ", "МЕДСИ"},
		{"ВТБ", "Грузовичкоф"},
		{"Ozon Банк", "Все покупки по QR"},
		{"Ozon Банк", "ВинЛаб"},
		{"Ozon Банк", "ГЛОБУС"},
		{"Ozon Банк", "ГЛОБУС Доставка"},
		{"Ozon Банк", "FMART by flowwow"},
		{"Ozon Банк", "Железнодорожные билеты"},
		{"Яндекс Пэй", "Улыбка радуги"},
		{"Яндекс Пэй", "Яндекс Путешествия"},
		{"Яндекс Пэй", "ВинЛаб"},
		{"Яндекс Пэй", "ВкусВилл"},
		{"Яндекс Пэй", "Покупки вне Яндекса"},
		{"Т-Банк", "Анализы от СберЗдоровья"},
		{"Т-Банк", "Пятёрочка"},
		{"Т-Банк", "Купер"},
		{"Т-Банк", "Перекрёсток доставка"},
		{"Т-Банк", "Лемана ПРО Доставка"},
		{"Т-Банк", "Подружка"},
		{"Т-Банк", "Улыбка радуги Онлайн"},
		{"Т-Банк", "Подписка MyBook в Т-Банке"},
		{"Т-Банк", "Красота в Шопинге"},
		{"Т-Банк", "Дикси доставка"},
		{"МКБ", "Супермаркеты и маркетплейсы"},
		{"МКБ", "Супермаркеты"},
		{"МКБ", "Парфюмерия и косметика"},
	} {
		if !have[[2]string{w[0], cashback.NormalizeTitle(w[1])}] {
			t.Errorf("%s «%s» missing from the catalog", w[0], w[1])
		}
	}
}

// A misspelt tier would leave its ceiling unseeded without an error.
func TestPurchaseCeilingsNameSeededTiers(t *testing.T) {
	seen := map[[2]string]bool{}
	for _, c := range purchaseCeilings {
		tiers := map[string]bool{}
		for _, tr := range findProgram(t, c.bank).tiers {
			tiers[tr.name] = true
		}
		for _, name := range c.tiers {
			if !tiers[name] {
				t.Errorf("%s / %s: no such tier", c.bank, name)
			}
			if key := [2]string{c.bank, name}; seen[key] {
				t.Errorf("%s / %s: listed twice", c.bank, name)
			} else {
				seen[key] = true
			}
		}
	}
}

// The same for the rounding of a purchase: a misspelt tariff or category would
// silently lose its exception.
func TestPurchaseStepsNameSeededRows(t *testing.T) {
	for _, s := range purchaseSteps {
		tiers := map[string]bool{}
		for _, tr := range findProgram(t, s.bank).tiers {
			tiers[tr.name] = true
		}
		for _, name := range s.exactTiers {
			if !tiers[name] {
				t.Errorf("%s / %s: no such tier", s.bank, name)
			}
		}
		for title := range s.exact {
			found := false
			for _, c := range bankCategories {
				found = found || (c.bank == s.bank && c.title == title)
			}
			if !found {
				t.Errorf("%s / %s: no such category", s.bank, title)
			}
		}
		if (len(s.exactTiers) > 0 || len(s.exact) > 0) && s.step == 0 {
			t.Errorf("%s: exceptions without a step", s.bank)
		}
	}
}
