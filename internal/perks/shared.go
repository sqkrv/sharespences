package perks

import (
	"context"

	"github.com/google/uuid"

	"github.com/sqkrv/sharespences/internal/db"
)

// Some banks give one monthly count for several services and cap each service
// by the year. Every service is a perk with windows of its own here, so the
// month is put together on reading: a use stays on the perk it was made on,
// burns that perk's year, and lowers the month of all of them.

// MonthWindow is one perk's month at such a bank.
type MonthWindow struct {
	Quota
	Window Window
	Perk   string
}

// baseSize is the limit without gifts and corrections: the last re-rating, or
// the size the window opened at.
func baseSize(q Quota, events []Event) int {
	size, last := q.Size, Event{}
	for _, e := range events {
		if e.QuotaID == q.ID && e.Kind == KindResize &&
			(e.Date.After(last.Date) || (e.Date.Equal(last.Date) && e.ID > last.ID)) {
			size, last = e.Qty, e
		}
	}
	return size
}

// Shared returns the ledger a window is counted from and the perks it shares
// the count with. A month also gets what the others recorded on theirs, when
// the dates and the limit are the same: a different limit is a different
// allowance. The copies carry no parent, so they never reach this perk's year.
func Shared(q Quota, w Window, others []MonthWindow, events []Event) ([]Event, []string) {
	if !w.IsMonth() {
		return events, nil
	}
	var names []string
	out := events
	for _, o := range others {
		if o.ID == q.ID || !o.Window.Start.Equal(w.Start) || !o.Window.End.Equal(w.End) || baseSize(o.Quota, events) != baseSize(q, events) {
			continue
		}
		names = append(names, o.Perk)
		for _, e := range events {
			if e.QuotaID == o.ID && e.Kind != KindResize {
				e.QuotaID, e.ParentID = q.ID, nil
				out = append(out[:len(out):len(out)], e)
			}
		}
	}
	return out, names
}

// sharedMonths reads the months one perk shares, with their ledger. Both are
// empty at a bank that counts every perk apart.
func sharedMonths(ctx context.Context, q *db.Queries, userID uuid.UUID, perkID int64) ([]MonthWindow, []db.ListPerkEventsForQuotaTreeRow, error) {
	perks, err := q.ListPerksSharingMonth(ctx, db.ListPerksSharingMonthParams{ID: perkID, UserID: userID})
	if err != nil || len(perks) == 0 {
		return nil, nil, err
	}
	ids, names := make([]int64, len(perks)), map[int64]string{}
	for i, p := range perks {
		ids[i], names[p.ID] = p.ID, p.Name
	}
	rows, err := q.ListPerkMonths(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	months, quotaIDs := make([]MonthWindow, len(rows)), make([]int64, len(rows))
	for i, r := range rows {
		quotaIDs[i] = r.ID
		months[i] = MonthWindow{
			Quota:  Quota{ID: r.ID, ParentID: r.ParentQuotaID, Size: int(r.Size)},
			Window: windowOf(r), Perk: names[r.PerkID],
		}
	}
	events, err := q.ListPerkEventsForQuotaTree(ctx, quotaIDs)
	return months, events, err
}
