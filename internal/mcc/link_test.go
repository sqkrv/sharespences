package mcc

import "testing"

func TestLinkHost(t *testing.T) {
	for query, want := range map[string]string{
		"https://www.Example.ru/catalog/1?utm=2":    "example.ru",
		"http://shop.example.ru":                    "shop.example.ru",
		"Кофемашина по скидке https://example.ru/x": "example.ru",
		"https://example.ru:443/":                   "example.ru",
		"example.ru/catalog":                        "example.ru",
		" example.ru ":                              "example.ru",
		"магазин.рф":                                "магазин.рф",
		"пятёрочка":                                 "",
		"кафе example.ru":                           "",
		"5411":                                      "",
		"12.5":                                      "",
		"ИП Иванов/Петров":                          "",
		"https://":                                  "",
	} {
		if host := LinkHost(query); host != want {
			t.Errorf("%q = %q, want %q", query, host, want)
		}
	}
}

func TestSiteStart(t *testing.T) {
	for query, want := range map[string]string{
		"5ka": "5ka", "Example.r": "example.r", "www.exam": "exam", "https://exam": "exam", "example.ru/cat": "example.ru",
		"кафе example": "", "e": "", "exam%": "", "www.": "",
	} {
		if got := siteStart(query); got != want {
			t.Errorf("%q = %q, want %q", query, got, want)
		}
	}
}
