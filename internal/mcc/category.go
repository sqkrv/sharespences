package mcc

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/sqkrv/sharespences/internal/cashback"
)

// A bank that counts every airline and hotel lists the codes of single
// companies too: hundreds of rows that bury the few codes worth reading.
const (
	longList  = 20 // up to here a list is read whole
	foldsFrom = 5  // fewer companies of one kind stay among the rest
)

// companyKind tells the codes card systems give to single companies, by the
// kind of business; empty for a code of a whole trade. 3990 and up belong to
// ecosystems.
func companyKind(code int16) string {
	switch {
	case code >= 3000 && code <= 3350:
		return "airline"
	case code >= 3351 && code <= 3500:
		return "car_rental"
	case code >= 3501 && code < 3990:
		return "hotel"
	}
	return ""
}

// foldedKinds tells which kinds of company codes a list shows as one row.
func foldedKinds(codes []int16) map[string]bool {
	count, ordinary := map[string]int{}, 0
	for _, c := range codes {
		if CodeNote(c) == "" {
			ordinary++
		}
		if kind := companyKind(c); kind != "" {
			count[kind]++
		}
	}
	folded := map[string]bool{}
	for kind, n := range count {
		folded[kind] = ordinary > longList && n >= foldsFrom
	}
	return folded
}

// CodesOfCategory returns the codes of one catalog row, the shops it names and
// where the bank publishes the list — the value the cashback module's category
// page consumes across the seam. Who may see the row is the caller's to check.
func (s *Service) CodesOfCategory(ctx context.Context, bankCategoryID int64) (cashback.CategoryCodes, error) {
	var out cashback.CategoryCodes
	rows, err := s.Q.ListCategoryCodes(ctx, bankCategoryID)
	if err != nil {
		return out, err
	}
	codes := make([]int16, len(rows))
	for i, r := range rows {
		codes[i] = r.MccCode
	}
	folded := foldedKinds(codes)
	for _, r := range rows {
		code := cashback.CategoryCode{MCC: r.MccCode, Name: r.Name, Note: r.Note}
		if kind := companyKind(r.MccCode); folded[kind] {
			code.Fold = kind
		}
		out.Codes = append(out.Codes, code)
	}

	shops, err := s.Q.ListCategoryShops(ctx, bankCategoryID)
	if err != nil {
		return out, err
	}
	for _, r := range shops {
		out.Shops = append(out.Shops, cashback.CategoryShop{ChainID: r.ID, Name: r.Name, Limited: r.Limited, Note: r.Note})
	}

	source, err := s.Q.GetCategorySource(ctx, bankCategoryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.CapturedOn, out.URL = &source.CapturedOn, source.Url
	return out, nil
}
