package perks

import (
	"errors"
	"testing"
	"time"
)

func on(s string) time.Time {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return d
}

func span(a, b string) Window { return Window{Start: on(a), End: on(b)} }

func ptr(n int) *int { return &n }

func TestSchedulePeriods(t *testing.T) {
	calendar := Schedule{MonthDay: 1, YearMonth: time.January, YearDay: 1}
	shifted := Schedule{MonthDay: 20, YearMonth: time.August, YearDay: 15}
	for _, c := range []struct {
		name string
		got  Window
		want Window
	}{
		{"calendar month", calendar.Month(on("2026-12-31")), span("2026-12-01", "2026-12-31")},
		{"leap february", calendar.Month(on("2028-02-10")), span("2028-02-01", "2028-02-29")},
		{"calendar year", calendar.Year(on("2027-01-01")), span("2027-01-01", "2027-12-31")},
		{"before the 20th", shifted.Month(on("2027-01-19")), span("2026-12-20", "2027-01-19")},
		{"on the 20th", shifted.Month(on("2027-01-20")), span("2027-01-20", "2027-02-19")},
		{"programme year, before", shifted.Year(on("2026-08-14")), span("2025-08-15", "2026-08-14")},
		{"programme year, on", shifted.Year(on("2026-08-15")), span("2026-08-15", "2027-08-14")},
	} {
		if c.got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, c.got, c.want)
		}
	}
}

func TestDue(t *testing.T) {
	calendar := Schedule{MonthDay: 1, YearMonth: time.January, YearDay: 1}
	dec := span("2026-12-01", "2026-12-31")
	for _, c := range []struct {
		name     string
		existing []Window
		of       func(time.Time) Window
		on       string
		want     []Window
	}{
		{"nothing yet: only the running one", nil, calendar.Month, "2026-12-24", []Window{dec}},
		{"already open", []Window{dec}, calendar.Month, "2026-12-31", nil},
		{"new month", []Window{dec}, calendar.Month, "2027-01-01", []Window{span("2027-01-01", "2027-01-31")}},
		{"new year", []Window{span("2026-01-01", "2026-12-31")}, calendar.Year, "2027-01-01",
			[]Window{span("2027-01-01", "2027-12-31")}},
		{"missed months, oldest first", []Window{span("2026-10-01", "2026-10-31")}, calendar.Month, "2027-01-05",
			[]Window{span("2026-11-01", "2026-11-30"), dec, span("2027-01-01", "2027-01-31")}},
		{"one opened ahead does not hide the gap", []Window{span("2026-11-01", "2026-11-30"), span("2027-01-01", "2027-01-31")},
			calendar.Month, "2026-12-24", []Window{dec}},
		{"start day moved back to the 1st", []Window{span("2026-07-20", "2026-08-19")}, calendar.Month, "2026-08-05",
			[]Window{span("2026-08-01", "2026-08-31")}},
		{"start day moved, not due yet", []Window{span("2026-07-20", "2026-08-19")}, calendar.Month, "2026-07-31", nil},
	} {
		got := Due(c.existing, c.of, on(c.on))
		if len(got) != len(c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: got %v, want %v", c.name, got, c.want)
			}
		}
	}
	if n := len(Due([]Window{span("2020-01-01", "2020-01-31")}, calendar.Month, on("2026-12-24"))); n > catchUp+1 {
		t.Errorf("a long pause opened %d months", n)
	}
}

func TestIsMonth(t *testing.T) {
	if !span("2026-12-20", "2027-01-19").IsMonth() || span("2026-01-01", "2026-12-31").IsMonth() {
		t.Error("levels mixed up")
	}
}

func TestLimitKeepsCorrectionsOut(t *testing.T) {
	q := Quota{ID: 1, Size: 15}
	d := on("2026-12-01")
	events := []Event{
		{ID: 1, QuotaID: 1, Kind: KindResize, Qty: 12, Date: d},
		{ID: 2, QuotaID: 1, Kind: KindGrant, Qty: 1, Date: d},
		{ID: 3, QuotaID: 1, Kind: KindAdjust, Qty: -5, Date: d},
	}
	if got := Limit(q, events, d); got != 13 {
		t.Errorf("limit = %d, want 13", got)
	}
	if got := Remaining(q, events, d); got != 8 {
		t.Errorf("remaining = %d, want 8", got)
	}
}

func TestValidateSchedule(t *testing.T) {
	ok := Schedule{MonthLimit: ptr(3), MonthDay: 1, YearMonth: time.January, YearDay: 1}
	if err := ValidateSchedule(ok); err != nil {
		t.Fatal(err)
	}
	zero, late, month := ok, ok, ok
	zero.MonthLimit = ptr(0)
	late.MonthDay = 29
	month.YearMonth = 13
	for _, c := range []struct {
		s    Schedule
		want error
	}{{zero, ErrLimitPositive}, {late, ErrStartDay}, {month, ErrStartDay}} {
		if err := ValidateSchedule(c.s); !errors.Is(err, c.want) {
			t.Errorf("%+v: got %v, want %v", c.s, err, c.want)
		}
	}
}
