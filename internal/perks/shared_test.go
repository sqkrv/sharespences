package perks

import (
	"testing"
	"time"
)

func TestShared(t *testing.T) {
	d := func(day int) time.Time { return time.Date(2026, time.December, day, 0, 0, 0, 0, time.UTC) }
	month := Window{Start: d(1), End: d(31)}
	year := Window{Start: time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC), End: d(31)}
	parent := func(id int64) *int64 { return &id }

	// Two perks: windows 1 and 2 are their months, 10 and 20 their years.
	taxi, halls := Quota{ID: 1, ParentID: parent(10), Size: 5}, Quota{ID: 2, ParentID: parent(20), Size: 5}
	months := []MonthWindow{{Quota: taxi, Window: month, Perk: "Такси"}, {Quota: halls, Window: month, Perk: "Залы"}}
	events := []Event{
		{ID: 1, QuotaID: 1, ParentID: parent(10), Kind: KindUse, Qty: 1, Date: d(3)},
		{ID: 2, QuotaID: 2, ParentID: parent(20), Kind: KindUse, Qty: 2, Date: d(4)},
		{ID: 3, QuotaID: 2, ParentID: parent(20), Kind: KindGrant, Qty: 1, Date: d(5)},
	}
	left := func(q Quota, w Window, events []Event) int {
		ledger, _ := Shared(q, w, months, events)
		return Remaining(q, ledger, d(31))
	}
	if a, b := left(taxi, month, events), left(halls, month, events); a != 3 || b != 3 {
		t.Errorf("months = %d and %d, want 3 and 3", a, b)
	}
	if a, b := left(Quota{ID: 10, Size: 50}, year, events), left(Quota{ID: 20, Size: 50}, year, events); a != 49 || b != 48 {
		t.Errorf("years = %d and %d, want 49 and 48", a, b)
	}
	if _, with := Shared(taxi, month, months, events); len(with) != 1 || with[0] != "Залы" {
		t.Errorf("shared with %v, want Залы", with)
	}

	// One new limit on both keeps the count shared; on one it is another count.
	one := append(events[:3:3], Event{ID: 4, QuotaID: 2, Kind: KindResize, Qty: 8, Date: d(6)})
	if a, b := left(taxi, month, one), left(halls, month, one); a != 4 || b != 7 {
		t.Errorf("different limits = %d and %d, want 4 and 7", a, b)
	}
	both := append(one[:4:4], Event{ID: 5, QuotaID: 1, Kind: KindResize, Qty: 8, Date: d(6)})
	if a, b := left(taxi, month, both), left(halls, month, both); a != 6 || b != 6 {
		t.Errorf("same new limit = %d and %d, want 6 and 6", a, b)
	}

	// Another month is another count.
	months[1].Window = Window{Start: d(2), End: d(31)}
	if a := left(taxi, month, events); a != 4 {
		t.Errorf("other dates = %d, want 4", a)
	}
}
