package cashback

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/sqkrv/sharespences/internal/db"
)

// CategoryTitle is a name that leads to a canonical category: a bank category's
// own title or another spelling a bank uses. CanonicalID is nil for a bank
// category no canonical groups.
type CategoryTitle struct {
	ID          int64
	Title       string
	CanonicalID *int64
}

// MatchBankCategories finds bank categories by name and answers with their ids,
// the ones whose own title matches first. Every word of the query has to be in
// the title, in any order.
//
// A category also answers to the title of its canonical category: «супермаркеты»
// brings a bank's «Продукты». When no canonical title matches, the canonical
// categories behind the titles and aliases that the query names in full are
// taken instead, and their other categories come along: «продукты» brings the
// banks' «Супермаркеты». They are returned as widened. Doing so every time would
// bring all of «Транспорт» to a search for «такси», and a title named in part is
// about something else: «яндекс» is in «Яндекс+АЗС», but asks for no fuel.
func MatchBankCategories(query string, categories, canonical, aliases []CategoryTitle) (ids, widened []int64) {
	words := strings.Fields(NormalizeTitle(query))
	if len(words) == 0 {
		return nil, nil
	}
	matches := func(title string) bool {
		title = NormalizeTitle(title)
		return !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(title, w) })
	}
	// Every word of the title is typed, or at least begun.
	typed := titleWords(query)
	namedInFull := func(title string) bool {
		return !slices.ContainsFunc(titleWords(title), func(t string) bool {
			return !slices.ContainsFunc(typed, func(w string) bool { return strings.HasPrefix(t, w) })
		})
	}

	found := map[int64]bool{} // canonical ids
	for _, c := range canonical {
		if matches(c.Title) {
			found[c.ID] = true
		}
	}
	if len(found) == 0 {
		for _, t := range slices.Concat(categories, aliases) {
			if t.CanonicalID != nil && !found[*t.CanonicalID] && matches(t.Title) && namedInFull(t.Title) {
				found[*t.CanonicalID] = true
				widened = append(widened, *t.CanonicalID)
			}
		}
	}

	var rest []int64
	for _, c := range categories {
		switch {
		case matches(c.Title):
			ids = append(ids, c.ID)
		case c.CanonicalID != nil && found[*c.CanonicalID]:
			rest = append(rest, c.ID)
		}
	}
	return append(ids, rest...), widened
}

func titleWords(title string) []string {
	return strings.FieldsFunc(NormalizeTitle(title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// CategoryOffer is a category as recorded for one of the caller's clients.
type CategoryOffer struct {
	Entry    LookupEntry
	Selected bool
}

// FoundCategory is one answer of the search by name. Offer is the caller's own
// this month, nil when none of their clients has the category.
type FoundCategory struct {
	Category db.ListVisibleBankCategoriesRow
	Offer    *CategoryOffer
}

// SearchBankCategories finds the categories of every bank by name. The slugs
// are of the canonical categories that only the banks' own titles led to.
func (s *Service) SearchBankCategories(ctx context.Context, userID uuid.UUID, query string, onDate time.Time) ([]FoundCategory, []string, error) {
	rows, err := s.Q.ListVisibleBankCategories(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	canonical, err := s.Q.ListCanonicalCategories(ctx)
	if err != nil {
		return nil, nil, err
	}
	aliases, err := s.Q.ListVisibleAliases(ctx, userID)
	if err != nil {
		return nil, nil, err
	}

	byID := make(map[int64]db.ListVisibleBankCategoriesRow, len(rows))
	titles := make([]CategoryTitle, len(rows))
	for i, r := range rows {
		byID[r.ID] = r
		titles[i] = CategoryTitle{ID: r.ID, Title: r.Title, CanonicalID: r.CanonicalCategoryID}
	}
	slugs := make(map[int64]string, len(canonical))
	canonicalTitles := make([]CategoryTitle, len(canonical))
	for i, c := range canonical {
		slugs[c.ID] = c.Slug
		canonicalTitles[i] = CategoryTitle{ID: c.ID, Title: c.TitleRu}
	}
	aliasTitles := make([]CategoryTitle, len(aliases))
	for i, a := range aliases {
		aliasTitles[i] = CategoryTitle{Title: a.RawTitle, CanonicalID: &a.CanonicalCategoryID}
	}

	ids, widened := MatchBankCategories(query, titles, canonicalTitles, aliasTitles)
	if len(ids) == 0 && len(widened) == 0 {
		return nil, nil, nil
	}
	offers, _, err := s.offersOn(ctx, userID, onDate)
	if err != nil {
		return nil, nil, err
	}
	out := make([]FoundCategory, len(ids))
	for i, id := range ids {
		out[i].Category = byID[id]
		if own := offers[id]; len(own) > 0 {
			out[i].Offer = &own[0]
		}
	}
	widenedSlugs := make([]string, len(widened))
	for i, id := range widened {
		widenedSlugs[i] = slugs[id]
	}
	return out, widenedSlugs, nil
}

// offersOn groups what the caller's menus offer on a date by catalog row, the
// chosen and then the higher percent first, and tells which banks have a menu
// recorded for it.
func (s *Service) offersOn(ctx context.Context, userID uuid.UUID, onDate time.Time) (byCategory map[int64][]CategoryOffer, recorded map[int32]bool, err error) {
	rows, err := s.Q.ListUserOffers(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	byCategory, recorded = map[int64][]CategoryOffer{}, map[int32]bool{}
	for _, r := range rows {
		if !rowRange(r.PeriodStart, r.PeriodEnd).Contains(onDate) {
			continue
		}
		recorded[r.BankID] = true
		byCategory[r.BankCategoryID] = append(byCategory[r.BankCategoryID], CategoryOffer{Entry: entryOf(r), Selected: r.Selected})
	}
	for _, offers := range byCategory {
		slices.SortStableFunc(offers, func(a, b CategoryOffer) int {
			if a.Selected != b.Selected {
				if a.Selected {
					return -1
				}
				return 1
			}
			return percentOrZero(b.Entry.Percent).Cmp(percentOrZero(a.Entry.Percent))
		})
	}
	return byCategory, recorded, nil
}

func percentOrZero(p *decimal.Decimal) decimal.Decimal {
	if p == nil {
		return decimal.Zero
	}
	return *p
}

// CategoryCode is one code of a bank category. Fold names the kind of business
// («airline», «car_rental», «hotel») when the list is long and holds many codes
// of single companies of that kind.
type CategoryCode struct {
	MCC  int16
	Name string
	Note string
	Fold string
}

// CategoryShop is a chain a category names: it pays there under any code.
// Limited: for some of the purchases only, which Note names.
type CategoryShop struct {
	ChainID int64
	Name    string
	Limited bool
	Note    string
}

// CategoryCodes is what the bank's documents say of one category. CapturedOn is
// nil when no list was read for it.
type CategoryCodes struct {
	Codes      []CategoryCode
	Shops      []CategoryShop
	CapturedOn *time.Time
	URL        string
}

// BankCategoryPage is everything known of one bank category.
type BankCategoryPage struct {
	Category      db.GetVisibleBankCategoryRow
	MonthRecorded bool
	Offers        []CategoryOffer
	CategoryCodes
}

// BankCategory answers with one category of a bank; another account's custom
// one is ErrNotFound.
func (s *Service) BankCategory(ctx context.Context, userID uuid.UUID, id int64, onDate time.Time) (BankCategoryPage, error) {
	row, err := s.Q.GetVisibleBankCategory(ctx, db.GetVisibleBankCategoryParams{ID: id, UserID: userID})
	if err != nil {
		return BankCategoryPage{}, notFound(err)
	}
	offers, recorded, err := s.offersOn(ctx, userID, onDate)
	if err != nil {
		return BankCategoryPage{}, err
	}
	page := BankCategoryPage{Category: row, MonthRecorded: recorded[row.BankID], Offers: offers[id]}
	if s.CodesOfCategory != nil {
		if page.CategoryCodes, err = s.CodesOfCategory(ctx, id); err != nil {
			return BankCategoryPage{}, err
		}
	}
	return page, nil
}
