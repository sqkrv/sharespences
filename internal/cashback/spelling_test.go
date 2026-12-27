package cashback

import "testing"

func TestSameTitle(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"Вайлдберриз", "Wildberries", true},
		{"WILDBERRIES", "вайлдберриз", true},
		{"KION", "Кион", true},
		{"Дьюти-фри", "Duty Free", true},
		{"Пятёрочка", "пятерочка", true},
		{"Оплата по QR", "Транспорт по QR", false},
		{"Такси", "Wildberries", false},
	} {
		if got := SameTitle(c.a, c.b); got != c.want {
			t.Errorf("SameTitle(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// Two rows of one catalog may be the two spellings: the exact one wins,
// whatever the order.
func TestBuildDraftMatchesOtherSpelling(t *testing.T) {
	shared := CatalogRow{ID: 1, Title: "Вайлдберриз", Kind: OfferRegular}
	own := CatalogRow{ID: 2, Title: "Wildberries", Kind: OfferRegular}
	img := menuImage(row("15", "Wildberries"))

	draft := BuildDraft([]RecognizedImage{img}, []CatalogRow{shared}, nil, "", nil)
	if got := draft.Rows[0]; got.BankCategoryID == nil || *got.BankCategoryID != 1 || got.RawTitle != "Wildberries" {
		t.Errorf("row = %+v, want catalog row 1 with the title as shown", got)
	}
	draft = BuildDraft([]RecognizedImage{img}, []CatalogRow{shared, own}, nil, "", nil)
	if got := draft.Rows[0]; got.BankCategoryID == nil || *got.BankCategoryID != 2 {
		t.Errorf("row = %+v, want the exact title, catalog row 2", got)
	}
}

// OtherSpelling returns one name, so a second pair with the same name would
// never be found.
func TestOtherSpellingsDoNotRepeat(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range otherSpellings {
		for _, title := range p {
			if n := NormalizeTitle(title); seen[n] {
				t.Errorf("«%s» stands in two pairs", title)
			} else {
				seen[n] = true
			}
		}
	}
}
