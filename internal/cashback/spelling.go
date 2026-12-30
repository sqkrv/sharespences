package cashback

import "strings"

// otherSpellings pairs names that banks print in two ways, sometimes both in
// one document: ВТБ's rules have «Вайлдберриз» (Wildberries). A catalog row
// keeps one title, and the other spelling still finds it. The pairs hold for
// every bank, and a name may stand in one pair only.
var otherSpellings = [][2]string{
	{"Вайлдберриз", "Wildberries"},
	{"KION", "КИОН"},
	{"МТС Music", "МТС Музыка"},
	{"Дьюти-фри", "Duty Free"},
	{"Оплата по QR", "Оплата по QR-коду"},
	// The app and the bank's document word these differently.
	{"Автоуслуги", "Автомобильные услуги"},
	{"Ж/д билеты", "Железнодорожные билеты"},
	{"МТС SHOP", "Shop.mts.ru"},
	{"Техника", "Техника, электроника"},
	{"Питомцы", "Зоотовары"},
	{"Косметика, духи", "Косметика и парфюмерия"},
	{"Спорт товары", "Спортивные товары"},
	{"М.Косметик в ВТБ Онлайн", "М.Косметик"},
	{"Электроника", "Электроника и бытовая техника"},
	{"Все покупки на кассе", "Все покупки"},
	{"1% на все покупки", "1% на всё"},
	{"Одежда и обувь", "Одежда, обувь"},
	{"Остальное", "Остальные покупки"},
	{"Вкусно — и точка", "Вкусно и точка"},
	{"ЖКУ в ВТБ Онлайн", "ЖКУ в ВТБ-Онлайн"},
	{"Туту Отели", "Отели на Туту"},
	{"КАСКО «Автостарт»", "КАСКО"},
	{"Отели в Т-Путешествиях", "Отели в Т-Банк Путешествиях"},
	{"Поезда в Т-Путешествиях", "Поезда в Т-Банк Путешествиях"},
	{"На все покупки", "На всё"},
	{"Мед услуги", "Медицинские услуги"},
	{"Аренда авто", "Аренда автомобилей"},
}

// blackSuffix ends the titles of a Т-Банк menu that says which card a row is
// for: «Аптеки, Black» is «Аптеки».
const blackSuffix = ", Black"

// OtherSpelling returns the second spelling of a title, "" when it has none.
func OtherSpelling(title string) string {
	want := NormalizeTitle(title)
	if plain, ok := strings.CutSuffix(want, NormalizeTitle(blackSuffix)); ok {
		return plain
	}
	for _, p := range otherSpellings {
		switch want {
		case NormalizeTitle(p[0]):
			return p[1]
		case NormalizeTitle(p[1]):
			return p[0]
		}
	}
	return ""
}

// SameTitle reports whether two titles name one category: equal once
// normalized, or two spellings of one name.
func SameTitle(a, b string) bool {
	want := NormalizeTitle(b)
	if NormalizeTitle(a) == want {
		return true
	}
	other := OtherSpelling(a)
	return other != "" && NormalizeTitle(other) == want
}
