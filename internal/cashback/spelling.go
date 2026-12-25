package cashback

// otherSpellings pairs names that banks print in two ways, sometimes both in
// one document: ВТБ's rules have «Вайлдберриз» (Wildberries). A catalog row
// keeps one title, and the other spelling still finds it.
var otherSpellings = [][2]string{
	{"Вайлдберриз", "Wildberries"},
	{"KION", "КИОН"},
	{"МТС Music", "МТС Музыка"},
	{"Дьюти-фри", "Duty Free"},
	{"Оплата по QR", "Оплата по QR-коду"},
}

// OtherSpelling returns the second spelling of a title, "" when it has none.
func OtherSpelling(title string) string {
	want := NormalizeTitle(title)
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
