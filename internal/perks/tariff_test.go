package perks

import (
	"strings"
	"testing"
)

const tariffFile = `{"banks": [{"bank": "Ромашка", "as_of": "2026-01-01", "source": "https://example.com/t.pdf",
	"tariffs": [%s]}]}`

func TestParseTariffs(t *testing.T) {
	file := func(rows string) []byte { return []byte(strings.Replace(tariffFile, "%s", rows, 1)) }

	got, err := ParseTariffs(file(`{"level": "Первый", "condition": "Остатки от 1 ₽", "name": " Такси ", "month_limit": 4}`))
	if err != nil {
		t.Fatal(err)
	}
	row := got[0].Tariffs[0]
	if row.Name != "Такси" || *row.MonthLimit != 4 || row.YearLimit != nil || row.MonthDay != 1 || row.YearMonth != 1 || row.YearDay != 1 {
		t.Errorf("parsed %+v", row)
	}

	bad := map[string][]byte{
		"no limits":       file(`{"level": "Первый", "name": "Такси"}`),
		"zero limit":      file(`{"level": "Первый", "name": "Такси", "year_limit": 0}`),
		"no level":        file(`{"name": "Такси", "year_limit": 5}`),
		"no name":         file(`{"level": "Первый", "year_limit": 5}`),
		"start day 31":    file(`{"level": "Первый", "name": "Такси", "month_limit": 5, "month_start_day": 31}`),
		"misspelled":      file(`{"level": "Первый", "name": "Такси", "month_limit": 5, "yearlimit": 9}`),
		"repeated row":    file(`{"level": "Первый", "name": "Такси", "month_limit": 5}, {"level": "Первый", "name": "Такси", "month_limit": 6}`),
		"no banks":        []byte(`{"banks": []}`),
		"no source":       []byte(`{"banks": [{"bank": "Ромашка", "as_of": "2026-01-01", "tariffs": []}]}`),
		"no as_of":        []byte(`{"banks": [{"bank": "Ромашка", "source": "x", "tariffs": []}]}`),
		"repeated bank":   []byte(`{"banks": [{"bank": "Р", "as_of": "2026-01-01", "source": "x"}, {"bank": "Р", "as_of": "2026-01-01", "source": "x"}]}`),
		"not a json file": []byte(`bank;level`),
	}
	for name, data := range bad {
		if _, err := ParseTariffs(data); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
