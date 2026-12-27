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
