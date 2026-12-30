package cashback

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/sqkrv/sharespences/internal/db"
)

// CategoryOffer is a category as recorded for one of the caller's clients.
type CategoryOffer struct {
	Entry    LookupEntry
	Selected bool
}

// currentOffers groups what the caller's menus offer today by catalog row,
// the chosen and then the higher percent first, and tells which banks have a
// menu recorded for today.
func (s *Service) currentOffers(ctx context.Context, userID uuid.UUID) (byCategory map[int64][]CategoryOffer, recorded map[int32]bool, err error) {
	rows, err := s.Q.ListUserOffers(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	today := s.today()
	byCategory, recorded = map[int64][]CategoryOffer{}, map[int32]bool{}
	for _, r := range rows {
		if !rowRange(r.PeriodStart, r.PeriodEnd).Contains(today) {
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
func (s *Service) BankCategory(ctx context.Context, userID uuid.UUID, id int64) (BankCategoryPage, error) {
	row, err := s.Q.GetVisibleBankCategory(ctx, db.GetVisibleBankCategoryParams{ID: id, UserID: userID})
	if err != nil {
		return BankCategoryPage{}, notFound(err)
	}
	offers, recorded, err := s.currentOffers(ctx, userID)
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
