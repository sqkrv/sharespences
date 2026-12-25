package perks

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sqkrv/sharespences/internal/db"
)

func toInt(v *int32) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

func toInt32(v *int) *int32 {
	if v == nil {
		return nil
	}
	n := int32(*v)
	return &n
}

// ScheduleOf reads a perk's schedule off its row.
func ScheduleOf(p db.Perk) Schedule {
	s := Schedule{
		MonthLimit: toInt(p.MonthLimit), MonthDay: int(p.MonthStartDay),
		YearLimit: toInt(p.YearLimit), YearMonth: time.Month(p.YearStartMonth), YearDay: int(p.YearStartDay),
	}
	if p.YearFrom != nil {
		d := day(*p.YearFrom)
		s.YearFrom = &d
	}
	return s
}

// inTx runs fn over one transaction. Everything here reads a perk's windows
// before writing them, so it also locks the perk first.
func (s *Service) inTx(ctx context.Context, fn func(q *db.Queries) error) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(s.Q.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func windowOf(q db.PerkQuotum) Window {
	return Window{Start: day(q.WindowStart), End: day(q.WindowEnd)}
}

// due works out what one perk is missing: annual windows, then monthly ones.
func due(s Schedule, quotas []db.PerkQuotum, on time.Time) (years, months []Window) {
	var haveYears, haveMonths []Window
	for _, q := range quotas {
		if w := windowOf(q); w.IsMonth() {
			haveMonths = append(haveMonths, w)
		} else if q.ParentQuotaID == nil {
			haveYears = append(haveYears, w)
		}
	}
	if s.YearLimit != nil {
		for _, w := range Due(haveYears, s.Year, on) {
			if s.YearFrom == nil || !w.Start.Before(*s.YearFrom) {
				years = append(years, w)
			}
		}
	}
	if s.MonthLimit != nil {
		months = Due(haveMonths, s.Month, on)
	}
	return years, months
}

// open creates the windows a perk is missing. A month goes inside the annual
// window its first day falls in, also when it ends in the next one.
func (s *Service) open(ctx context.Context, q *db.Queries, p db.Perk, on time.Time) error {
	quotas, err := q.ListPerkQuotasForPerk(ctx, db.ListPerkQuotasForPerkParams{PerkID: p.ID, UserID: p.UserID})
	if err != nil {
		return err
	}
	have := make([]db.PerkQuotum, len(quotas))
	type pool struct {
		id int64
		w  Window
	}
	var pools []pool
	for i, r := range quotas {
		have[i] = db.PerkQuotum{ID: r.ID, ParentQuotaID: r.ParentQuotaID, WindowStart: r.WindowStart, WindowEnd: r.WindowEnd}
		if w := windowOf(have[i]); r.ParentQuotaID == nil && !w.IsMonth() {
			pools = append(pools, pool{r.ID, w})
		}
	}
	years, months := due(ScheduleOf(p), have, on)
	add := func(parent *int64, w Window, size int32) (int64, error) {
		row, err := q.CreatePerkQuota(ctx, db.CreatePerkQuotaParams{
			PerkID: p.ID, UserID: p.UserID, ParentQuotaID: parent,
			WindowStart: w.Start, WindowEnd: w.End, Size: size,
		})
		return row.ID, err
	}
	for _, w := range years {
		id, err := add(nil, w, *p.YearLimit)
		if err != nil {
			return err
		}
		pools = append(pools, pool{id, w})
	}
	for _, w := range months {
		var parent *int64
		var from time.Time
		for _, y := range pools {
			if y.w.Contains(w.Start) && y.w.Start.After(from) {
				id := y.id
				parent, from = &id, y.w.Start
			}
		}
		if _, err := add(parent, w, *p.MonthLimit); err != nil {
			return err
		}
	}
	return nil
}

// openDue opens whatever became due since the user last looked. Reads call it,
// so the 1st of a month needs no job and no button. The date comes from the
// client, whose day may be ahead of the server's, and a date further off than
// that is a question about another day, not a reason to open its windows.
func (s *Service) openDue(ctx context.Context, userID uuid.UUID, on time.Time) error {
	if gap := on.Sub(s.today()); gap > 24*time.Hour || gap < -24*time.Hour {
		return nil
	}
	perks, err := s.Q.ListScheduledPerksForUser(ctx, userID)
	if err != nil || len(perks) == 0 {
		return err
	}
	rows, err := s.Q.ListPerkWindowsForUser(ctx, userID)
	if err != nil {
		return err
	}
	byPerk := map[int64][]db.PerkQuotum{}
	for _, r := range rows {
		byPerk[r.PerkID] = append(byPerk[r.PerkID], r)
	}
	for _, p := range perks {
		if years, months := due(ScheduleOf(p), byPerk[p.ID], on); len(years)+len(months) == 0 {
			continue
		}
		err := s.inTx(ctx, func(q *db.Queries) error {
			// Read again under the lock: another screen may have opened them.
			locked, err := q.LockPerkForUser(ctx, db.LockPerkForUserParams{ID: p.ID, UserID: userID})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			return s.open(ctx, q, locked, on)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// PerkStart is what the user knows when adding a perk: how much is left now.
// A missing month means nothing is spent yet. A missing year means the bank
// does not show it, and counting starts with the next one.
type PerkStart struct {
	MonthLeft *int
	YearLeft  *int
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// checkLeft bounds a balance by its limit.
func checkLeft(left, limit *int) error {
	switch {
	case left == nil:
		return nil
	case *left < 0:
		return ErrRemainingNegative
	case limit == nil || *left > *limit:
		return ErrLeftOverLimit
	}
	return nil
}

// CreateScheduledPerk adds a perk with its running periods already open.
func (s *Service) CreateScheduledPerk(ctx context.Context, userID uuid.UUID, bankClientID int64, name, unit string, note *string, sc Schedule, start PerkStart, on time.Time) (db.Perk, error) {
	name, unit, on = NormalizeName(name), NormalizeName(unit), day(on)
	if err := ValidatePerk(name, unit); err != nil {
		return db.Perk{}, err
	}
	if sc.MonthLimit == nil && sc.YearLimit == nil {
		return db.Perk{}, ErrLimitRequired
	}
	if err := firstErr(ValidateSchedule(sc), checkLeft(start.MonthLeft, sc.MonthLimit), checkLeft(start.YearLeft, sc.YearLimit)); err != nil {
		return db.Perk{}, err
	}
	// With no month to count there is nothing to show for an unknown year, so
	// it starts full.
	if sc.YearLimit != nil && sc.MonthLimit != nil && start.YearLeft == nil {
		next := sc.Year(on).End.AddDate(0, 0, 1)
		sc.YearFrom = &next
	}
	var out db.Perk
	err := s.inTx(ctx, func(q *db.Queries) error {
		p, err := q.CreatePerk(ctx, createParams(userID, bankClientID, name, unit, note, sc))
		if isPgCode(err, "23505") {
			return ErrPerkExists
		}
		if err != nil {
			return notFound(err)
		}
		out = p
		if err := s.open(ctx, q, p, on); err != nil {
			return err
		}
		// The month first: its uses count towards the year, which is then set
		// to the number the bank shows.
		if start.MonthLeft != nil {
			if err := s.setCurrent(ctx, q, p, true, *start.MonthLeft, on); err != nil {
				return err
			}
		}
		if start.YearLeft != nil {
			return s.setCurrent(ctx, q, p, false, *start.YearLeft, on)
		}
		return nil
	})
	return out, err
}

func createParams(userID uuid.UUID, clientID int64, name, unit string, note *string, sc Schedule) db.CreatePerkParams {
	return db.CreatePerkParams{
		UserID: userID, BankClientID: clientID, Name: name, Unit: unit, Note: note,
		MonthLimit: toInt32(sc.MonthLimit), MonthStartDay: int32(sc.MonthDay),
		YearLimit: toInt32(sc.YearLimit), YearStartMonth: int32(sc.YearMonth), YearStartDay: int32(sc.YearDay),
		YearFrom: sc.YearFrom,
	}
}

// current finds the running window of a level; the later one wins where two
// overlap.
func current(quotas []db.ListPerkQuotasForPerkRow, month bool, on time.Time) *db.ListPerkQuotasForPerkRow {
	var out *db.ListPerkQuotasForPerkRow
	for i, r := range quotas {
		w := Window{Start: day(r.WindowStart), End: day(r.WindowEnd)}
		if w.IsMonth() != month || !w.Contains(on) || (!month && r.ParentQuotaID != nil) {
			continue
		}
		if out == nil || r.WindowStart.After(out.WindowStart) {
			out = &quotas[i]
		}
	}
	return out
}

func (s *Service) setCurrent(ctx context.Context, q *db.Queries, p db.Perk, month bool, left int, on time.Time) error {
	quotas, err := q.ListPerkQuotasForPerk(ctx, db.ListPerkQuotasForPerkParams{PerkID: p.ID, UserID: p.UserID})
	if err != nil {
		return err
	}
	if c := current(quotas, month, on); c != nil {
		return s.setRemaining(ctx, q, p, c.ID, left, on)
	}
	return nil
}

// SetRemaining makes a window show the number the user names.
func (s *Service) SetRemaining(ctx context.Context, userID uuid.UUID, quotaID int64, left int, on time.Time) error {
	if left < 0 {
		return ErrRemainingNegative
	}
	row, err := s.Q.GetPerkQuotaForUser(ctx, db.GetPerkQuotaForUserParams{ID: quotaID, UserID: userID})
	if err != nil {
		return notFound(err)
	}
	return s.inTx(ctx, func(q *db.Queries) error {
		p, err := q.LockPerkForUser(ctx, db.LockPerkForUserParams{ID: row.PerkID, UserID: userID})
		if err != nil {
			return notFound(err)
		}
		return s.setRemaining(ctx, q, p, quotaID, left, day(on))
	})
}

// setRemaining writes the difference as ledger rows, so the number stays
// derived and the history says what happened.
//
// Where rides are claimed, on the month or on a year without months, less
// means something was used and more means a mark made by mistake is taken back.
// Both move the year along. On a year with months inside it the number is a
// correction of the count alone.
//
// A past window takes the entry on its own last day: a ride forgotten in
// November belongs to November.
func (s *Service) setRemaining(ctx context.Context, q *db.Queries, p db.Perk, quotaID int64, left int, on time.Time) error {
	quotas, err := q.ListPerkQuotasForPerk(ctx, db.ListPerkQuotasForPerkParams{PerkID: p.ID, UserID: p.UserID})
	if err != nil {
		return err
	}
	var row *db.ListPerkQuotasForPerkRow
	hasMonths := p.MonthLimit != nil
	for i, r := range quotas {
		if r.ID == quotaID {
			row = &quotas[i]
		}
		hasMonths = hasMonths || (r.ParentQuotaID != nil && *r.ParentQuotaID == quotaID)
	}
	if row == nil {
		return ErrNotFound
	}
	events, err := q.ListPerkEventsForPerk(ctx, db.ListPerkEventsForPerkParams{PerkID: p.ID, UserID: p.UserID})
	if err != nil {
		return err
	}
	ledger := make([]Event, len(events))
	for i, e := range events {
		ledger[i] = eventOf(e.ID, e.QuotaID, e.ParentQuotaID, e.Kind, e.Qty, e.EventDate)
	}
	w := Window{Start: day(row.WindowStart), End: day(row.WindowEnd)}
	months, monthEvents, err := sharedMonths(ctx, q, p.UserID, p.ID)
	if err != nil {
		return err
	}
	for _, e := range monthEvents {
		ledger = append(ledger, eventOf(e.ID, e.QuotaID, e.ParentQuotaID, e.Kind, e.Qty, e.EventDate))
	}
	quota := Quota{ID: row.ID, ParentID: row.ParentQuotaID, Size: int(row.Size)}
	ledger, _ = Shared(quota, w, months, ledger)
	at := on
	if at.After(w.End) {
		at = w.End
	}
	if at.Before(w.Start) {
		at = w.Start
	}
	delta := left - Remaining(quota, ledger, on)
	if delta == 0 {
		return nil
	}

	// One correction a day: tapping «−» five times is one change of mind.
	adjust := func(id int64, d int) error {
		for _, e := range events {
			if e.QuotaID != id || e.Kind != db.PerkEventKindAdjust || e.Note != nil || !day(e.EventDate).Equal(at) {
				continue
			}
			if sum := int(e.Qty) + d; sum != 0 {
				return q.SetPerkEventQty(ctx, db.SetPerkEventQtyParams{ID: e.ID, Qty: int32(sum)})
			}
			_, err := q.DeletePerkEventForUser(ctx, db.DeletePerkEventForUserParams{ID: e.ID, UserID: p.UserID})
			return err
		}
		_, err := q.CreatePerkEvent(ctx, db.CreatePerkEventParams{
			QuotaID: id, UserID: p.UserID, Kind: db.PerkEventKindAdjust, Qty: int32(d), EventDate: at,
		})
		return err
	}

	if !w.IsMonth() && hasMonths {
		return adjust(quotaID, delta)
	}
	if delta < 0 {
		_, err := q.CreatePerkEvent(ctx, db.CreatePerkEventParams{
			QuotaID: quotaID, UserID: p.UserID, Kind: db.PerkEventKindUse, Qty: int32(-delta), EventDate: at,
		})
		return err
	}
	// Newest first, and never one with a note: that one was written down on
	// purpose, so it is corrected rather than erased. A shared month falls back
	// to uses made on the other perks, which gives them their year back too.
	inWindow := map[int64]bool{}
	for _, e := range ledger {
		if e.QuotaID == quotaID {
			inWindow[e.ID] = true
		}
	}
	uses := make([]db.ListPerkEventsForQuotaTreeRow, 0, len(monthEvents)+len(events))
	uses = append(uses, monthEvents...)
	for _, e := range events {
		uses = append(uses, db.ListPerkEventsForQuotaTreeRow(e))
	}
	for i := len(uses) - 1; i >= 0 && delta > 0; i-- {
		e := uses[i]
		if !inWindow[e.ID] || e.Kind != db.PerkEventKindUse || e.Note != nil || day(e.EventDate).After(on) {
			continue
		}
		if rest := int(e.Qty) - delta; rest > 0 {
			return q.SetPerkEventQty(ctx, db.SetPerkEventQtyParams{ID: e.ID, Qty: int32(rest)})
		}
		if _, err := q.DeletePerkEventForUser(ctx, db.DeletePerkEventForUserParams{ID: e.ID, UserID: p.UserID}); err != nil {
			return err
		}
		delta -= int(e.Qty)
	}
	if delta == 0 {
		return nil
	}
	if err := adjust(quotaID, delta); err != nil {
		return err
	}
	if row.ParentQuotaID != nil {
		return adjust(*row.ParentQuotaID, delta)
	}
	return nil
}

// SetSchedule changes a perk's limits. The running periods follow at once and
// past ones keep what they had. yearLeft fills in a year that was unknown.
func (s *Service) SetSchedule(ctx context.Context, userID uuid.UUID, perkID int64, sc Schedule, yearLeft *int, on time.Time) error {
	on = day(on)
	if err := firstErr(ValidateSchedule(sc), checkLeft(yearLeft, sc.YearLimit)); err != nil {
		return err
	}
	return s.inTx(ctx, func(q *db.Queries) error {
		p, err := q.LockPerkForUser(ctx, db.LockPerkForUserParams{ID: perkID, UserID: userID})
		if err != nil {
			return notFound(err)
		}
		quotas, err := q.ListPerkQuotasForPerk(ctx, db.ListPerkQuotasForPerkParams{PerkID: perkID, UserID: userID})
		if err != nil {
			return err
		}
		year, month := current(quotas, false, on), current(quotas, true, on)
		if yearLeft != nil && year != nil {
			return ErrYearKnown
		}
		if sc.YearLimit != nil && sc.MonthLimit != nil && year == nil && yearLeft == nil {
			next := sc.Year(on).End.AddDate(0, 0, 1)
			sc.YearFrom = &next
		}
		if err := q.SetPerkSchedule(ctx, db.SetPerkScheduleParams{
			ID: perkID, UserID: userID,
			MonthLimit: toInt32(sc.MonthLimit), MonthStartDay: int32(sc.MonthDay),
			YearLimit: toInt32(sc.YearLimit), YearStartMonth: int32(sc.YearMonth), YearStartDay: int32(sc.YearDay),
			YearFrom: sc.YearFrom,
		}); err != nil {
			return err
		}
		was := ScheduleOf(p)
		if err := s.shareMonthLimit(ctx, q, p, sc, on); err != nil {
			return err
		}
		if err := s.rerate(ctx, q, userID, month, was.MonthLimit, sc.MonthLimit, on); err != nil {
			return err
		}
		if err := s.rerate(ctx, q, userID, year, was.YearLimit, sc.YearLimit, on); err != nil {
			return err
		}
		if yearLeft == nil {
			return nil
		}
		w := sc.Year(on)
		row, err := q.CreatePerkQuota(ctx, db.CreatePerkQuotaParams{
			PerkID: perkID, UserID: userID, WindowStart: w.Start, WindowEnd: w.End, Size: int32(*sc.YearLimit),
		})
		if err != nil {
			return err
		}
		if err := q.AdoptPerkMonths(ctx, db.AdoptPerkMonthsParams{
			ParentID: row.ID, PerkID: perkID, YearStart: w.Start, YearEnd: w.End,
		}); err != nil {
			return err
		}
		return s.setCurrent(ctx, q, p, false, *yearLeft, on)
	})
}

// shareMonthLimit carries a new monthly limit to the perks that spend the same
// one. Left behind, they would start counting apart.
func (s *Service) shareMonthLimit(ctx context.Context, q *db.Queries, p db.Perk, sc Schedule, on time.Time) error {
	if p.MonthLimit == nil || sc.MonthLimit == nil ||
		(int(*p.MonthLimit) == *sc.MonthLimit && int(p.MonthStartDay) == sc.MonthDay) {
		return nil
	}
	others, err := q.ListPerksSharingMonth(ctx, db.ListPerksSharingMonthParams{ID: p.ID, UserID: p.UserID})
	if err != nil {
		return err
	}
	for _, o := range others {
		if o.MonthLimit == nil || *o.MonthLimit != *p.MonthLimit || o.MonthStartDay != p.MonthStartDay {
			continue
		}
		if err := q.SetPerkSchedule(ctx, db.SetPerkScheduleParams{
			ID: o.ID, UserID: o.UserID, MonthLimit: toInt32(sc.MonthLimit), MonthStartDay: int32(sc.MonthDay),
			YearLimit: o.YearLimit, YearStartMonth: o.YearStartMonth, YearStartDay: o.YearStartDay, YearFrom: o.YearFrom,
		}); err != nil {
			return err
		}
		quotas, err := q.ListPerkQuotasForPerk(ctx, db.ListPerkQuotasForPerkParams{PerkID: o.ID, UserID: o.UserID})
		if err != nil {
			return err
		}
		if err := s.rerate(ctx, q, o.UserID, current(quotas, true, on), toInt(o.MonthLimit), sc.MonthLimit, on); err != nil {
			return err
		}
	}
	return nil
}

// rerate moves a running window to a new limit. A window with a history gets a
// dated «пересчёт»; an untouched one simply had the wrong size.
func (s *Service) rerate(ctx context.Context, q *db.Queries, userID uuid.UUID, row *db.ListPerkQuotasForPerkRow, was, now *int, on time.Time) error {
	if row == nil || now == nil || (was != nil && *was == *now) || (was == nil && int(row.Size) == *now) {
		return nil
	}
	h, err := q.CountPerkQuotaHistory(ctx, row.ID)
	if err != nil {
		return err
	}
	if h.Events+h.Snapshots == 0 {
		_, err := q.UpdatePerkQuotaForUser(ctx, db.UpdatePerkQuotaForUserParams{ID: row.ID, UserID: userID, Size: toInt32(now)})
		return err
	}
	_, err = q.CreatePerkEvent(ctx, db.CreatePerkEventParams{
		QuotaID: row.ID, UserID: userID, Kind: db.PerkEventKindResize, Qty: int32(*now), EventDate: on,
	})
	return err
}

// DeletePerkWithHistory removes a perk with everything recorded on it. The
// plain delete still refuses, so nothing loses a ledger without asking for it.
func (s *Service) DeletePerkWithHistory(ctx context.Context, userID uuid.UUID, id int64) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		if err := q.DeletePerkQuotasForUser(ctx, db.DeletePerkQuotasForUserParams{PerkID: id, UserID: userID}); err != nil {
			return err
		}
		n, err := q.DeletePerkForUser(ctx, db.DeletePerkForUserParams{ID: id, UserID: userID})
		if err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}
