package seed

import (
	"testing"

	"github.com/sqkrv/sharespences/internal/cashback"
)

// The seed writes rows by (bank, title), so a repeated title would silently
// overwrite the earlier row; and two spellings of one name are one row.
func TestBankCategoriesAreDistinct(t *testing.T) {
	slugs := map[string]bool{}
	for _, c := range canonicalCategories {
		slugs[c[0]] = true
	}
	banks := map[string]bool{}
	for _, p := range programs {
		banks[p.bank] = true
	}
	for i, c := range bankCategories {
		if !banks[c.bank] {
			t.Errorf("%s/%s: no such bank in the seed", c.bank, c.title)
		}
		if c.slug != "" && !slugs[c.slug] {
			t.Errorf("%s/%s: no such category %q", c.bank, c.title, c.slug)
		}
		if c.slug == "" && c.emoji == "" && !c.inactive {
			t.Errorf("%s/%s: neither a category nor an icon", c.bank, c.title)
		}
		for _, o := range bankCategories[:i] {
			if o.bank == c.bank && cashback.SameTitle(o.title, c.title) {
				t.Errorf("%s: «%s» and «%s» name one row", c.bank, o.title, c.title)
			}
		}
	}
}

// A bank's own wording finds the row that the catalog titles differently.
func TestOtherSpellingFindsRow(t *testing.T) {
	for _, c := range []struct{ bank, shown, title string }{
		{"МТС Деньги", "Автоуслуги", "Автомобильные услуги"},
		{"МТС Деньги", "Ж/д билеты", "Железнодорожные билеты"},
		{"МТС Деньги", "МТС SHOP", "Shop.mts.ru"},
		{"МТС Деньги", "Техника", "Техника, электроника"},
		{"МТС Деньги", "Питомцы", "Зоотовары"},
		{"МТС Деньги", "Косметика, духи", "Косметика и парфюмерия"},
		{"МТС Деньги", "Спорт товары", "Спортивные товары"},
		{"ВТБ", "М.Косметик в ВТБ Онлайн", "М.Косметик"},
		{"Яндекс Пэй", "Электроника", "Электроника и бытовая техника"},
		{"Яндекс Пэй", "Все покупки на кассе", "Все покупки"},
		{"Газпромбанк", "1% на все покупки", "1% на всё"},
		{"Примсоцбанк", "Одежда и обувь", "Одежда, обувь"},
		{"УБРиР", "Одежда и обувь", "Одежда, обувь"},
		{"УБРиР", "Остальное", "Остальные покупки"},
		{"Альфа-Банк", "Вкусно — и точка", "Вкусно и точка"},
		{"ВТБ", "ЖКУ в ВТБ Онлайн", "ЖКУ в ВТБ-Онлайн"},
		{"Ozon Банк", "Туту Отели", "Отели на Туту"},
		{"Яндекс Пэй", "КАСКО «Автостарт»", "КАСКО"},
		{"Т-Банк", "Отели в Т-Путешествиях", "Отели в Т-Банк Путешествиях"},
		{"Т-Банк", "Поезда в Т-Путешествиях", "Поезда в Т-Банк Путешествиях"},
		{"Т-Банк", "Спорттовары, Black", "Спорттовары"},
		{"Т-Банк", "Все покупки, Black", "Все покупки"},
		{"Совкомбанк", "На все покупки", "На всё"},
		{"МТС Деньги", "Мед услуги", "Медицинские услуги"},
		{"МТС Деньги", "Аренда авто", "Аренда автомобилей"},
	} {
		var found []string
		for _, bc := range bankCategories {
			if bc.bank == c.bank && cashback.SameTitle(c.shown, bc.title) {
				found = append(found, bc.title)
			}
		}
		if len(found) != 1 || found[0] != c.title {
			t.Errorf("%s «%s» finds %q, want «%s»", c.bank, c.shown, found, c.title)
		}
	}
}
