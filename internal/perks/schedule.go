package perks

import (
	"errors"
	"time"
)

var (
	ErrLimitRequired = errors.New("укажи лимит на месяц или на год")
	ErrLimitPositive = errors.New("лимит должен быть больше нуля")
	ErrStartDay      = errors.New("период может начинаться с 1 по 28 число")
	ErrLeftOverLimit = errors.New("осталось не может быть больше лимита")
	ErrYearKnown     = errors.New("остаток за год уже известен")
)

// Schedule is what a perk's next periods look like: the limits and the days
// they start on. It opens windows and does nothing else. A window keeps its own
// dates and size, so editing a schedule leaves the past as it was.
type Schedule struct {
	MonthLimit *int
	MonthDay   int
	YearLimit  *int
	YearMonth  time.Month
	YearDay    int
	// YearFrom is set while the running year's balance is unknown: no annual
	// window opens before that date.
	YearFrom *time.Time
}

// ValidateSchedule bounds the typed fields. Days stop at 28 because a later
// one does not exist in every month.
func ValidateSchedule(s Schedule) error {
	for _, l := range []*int{s.MonthLimit, s.YearLimit} {
		if l != nil && *l <= 0 {
			return ErrLimitPositive
		}
	}
	if s.MonthDay < 1 || s.MonthDay > 28 || s.YearDay < 1 || s.YearDay > 28 ||
		s.YearMonth < time.January || s.YearMonth > time.December {
		return ErrStartDay
	}
	return nil
}

// Month is the monthly period that contains a date.
func (s Schedule) Month(on time.Time) Window {
	start := time.Date(on.Year(), on.Month(), s.MonthDay, 0, 0, 0, 0, time.UTC)
	if start.After(on) {
		start = start.AddDate(0, -1, 0)
	}
	return Window{Start: start, End: start.AddDate(0, 1, -1)}
}

// Year is the annual period that contains a date.
func (s Schedule) Year(on time.Time) Window {
	start := time.Date(on.Year(), s.YearMonth, s.YearDay, 0, 0, 0, 0, time.UTC)
	if start.After(on) {
		start = start.AddDate(-1, 0, 0)
	}
	return Window{Start: start, End: start.AddDate(1, 0, -1)}
}

// IsMonth tells the two levels apart by length, since a month with no annual
// window above it is a root like the annual ones.
func (w Window) IsMonth() bool { return w.End.Sub(w.Start) <= 31*24*time.Hour }

// catchUp limits how far back missed periods are opened. They are opened at
// all so that something forgotten can still be recorded where it happened.
const catchUp = 13

// Due lists the windows of one level that should exist by a date and do not,
// oldest first. `existing` holds the windows of that level. Only those that
// have started count: one opened ahead by hand must not hide a gap before it.
//
// The comparison is by start, not by coverage, so moving the start day opens
// the next window on its new date although the old one still runs.
func Due(existing []Window, of func(time.Time) Window, on time.Time) []Window {
	var latest time.Time
	for _, w := range existing {
		if !w.Start.After(on) && w.Start.After(latest) {
			latest = w.Start
		}
	}
	oldest := on.AddDate(0, -catchUp, 0)
	var out []Window
	for w := of(on); w.Start.After(latest); w = of(w.Start.AddDate(0, 0, -1)) {
		if len(out) > 0 && (latest.IsZero() || w.End.Before(oldest)) {
			break
		}
		out = append([]Window{w}, out...)
	}
	return out
}

// Limit is what the bank allows in a window: the last re-rating, or the size it
// opened at, plus gifts. Corrections are left out. They say what is left, and
// «осталось 7 из 15» has to keep its 15.
func Limit(q Quota, events []Event, asOf time.Time) int {
	only := make([]Event, 0, len(events))
	for _, e := range events {
		if e.Kind != KindAdjust {
			only = append(only, e)
		}
	}
	return EffectiveSize(q, only, asOf)
}
