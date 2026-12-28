package mcc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sqkrv/sharespences/internal/db"
)

// ErrMarkClosed — the mark is not the caller's or its day has ended.
var ErrMarkClosed = errors.New("отметку можно изменить только в тот же день")

// ErrMarkExists — the day already has a mark for that way to pay.
var ErrMarkExists = errors.New("для этой платёжной системы сегодня уже есть отметка")

// ErrMarkLimit — the caller has answered about enough shops for one day.
var ErrMarkLimit = fmt.Errorf("за день можно ответить не больше %d раз, продолжи завтра", dailyMarks)

// OwnMark is the caller's mark of today, the one that can still be taken back.
type OwnMark struct {
	ID       uuid.UUID
	Code     int16
	PaidWith string
	Place    string
}

// MarksView is what every screen with marks starts from. PaidWith is the
// caller's last answer about any shop, empty before the first one. CountsFrom
// is set while the caller's account is too new to count for others.
type MarksView struct {
	Names      map[int16]string
	Own        *OwnMark
	PaidWith   string
	CountsFrom time.Time
	marks      []Mark
}

// PointCodesView is the codes of one точка for one person.
type PointCodesView struct {
	MarksView
	Codes
}

// ChainReport is a code people reported for a chain.
type ChainReport struct {
	Code     int16
	Place    string
	PaidWith []string
	People   int64
	Last     string
	Mine     bool
}

// ChainMarksView is what people reported for one chain.
type ChainMarksView struct {
	MarksView
	Reports []ChainReport
}

func today() time.Time {
	now := time.Now().In(moscow)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

func (s *Service) marksView(ctx context.Context, userID uuid.UUID, rows []db.ListMarksRow) (MarksView, error) {
	out := MarksView{Names: map[int16]string{}}
	day := today()
	for _, r := range rows {
		out.Names[r.MccCode] = r.MccName
		if r.UserID == userID && r.MarkedOn.Equal(day) {
			out.Own = &OwnMark{ID: r.ID, Code: r.MccCode, PaidWith: r.PaidWith, Place: r.Place}
		}
	}
	ids := []uuid.UUID{userID}
	for _, r := range rows {
		if !slices.Contains(ids, r.UserID) {
			ids = append(ids, r.UserID)
		}
	}
	created, err := s.CreatedAt(ctx, ids)
	if err != nil {
		return out, err
	}
	now := time.Now()
	youngerThan := func(user uuid.UUID, days int) bool { return created[user].AddDate(0, 0, days).After(now) }
	if youngerThan(userID, voiceDays) {
		out.CountsFrom = created[userID].AddDate(0, 0, voiceDays)
	}
	for _, r := range rows {
		out.marks = append(out.marks, Mark{
			User: r.UserID, Code: r.MccCode, PaidWith: r.PaidWith, At: r.MarkedAt,
			Silent: r.Muted || youngerThan(r.UserID, voiceDays), Young: youngerThan(r.UserID, aloneDays),
		})
	}
	out.PaidWith, err = s.Q.GetLastPaidWith(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return out, err
}

// PointCodes answers which codes a точка has, under the visibility rule of the
// search.
func (s *Service) PointCodes(ctx context.Context, userID, id uuid.UUID) (PointCodesView, error) {
	point, err := s.Point(ctx, userID, id)
	if err != nil {
		return PointCodesView{}, err
	}
	if point.MccCode == nil {
		return PointCodesView{}, ErrNotFound
	}
	rows, err := s.Q.ListMarks(ctx, db.ListMarksParams{PointOfSaleID: &id})
	if err != nil {
		return PointCodesView{}, err
	}
	view, err := s.marksView(ctx, userID, rows)
	if err != nil {
		return PointCodesView{}, err
	}
	record := Record{Code: *point.MccCode, PaidWith: point.PaymentSystem, Date: point.CreatedAt, Added: true, People: point.UserConfirmations}
	if point.LastConfirmedAt != nil {
		record.Date, record.Added = *point.LastConfirmedAt, false
	}
	if point.Confirmations != nil {
		record.People += *point.Confirmations
	}
	if view.Names[record.Code] == "" {
		entry, err := s.Q.GetMCC(ctx, record.Code)
		if err != nil {
			return PointCodesView{}, err
		}
		view.Names[record.Code] = entry.Name
	}
	return PointCodesView{MarksView: view, Codes: PointCodes(record, view.marks, userID)}, nil
}

// ChainMarks lists what people reported for a chain, the caller's own first.
func (s *Service) ChainMarks(ctx context.Context, userID uuid.UUID, chainID int64) (ChainMarksView, error) {
	if _, err := s.Chain(ctx, chainID); err != nil {
		return ChainMarksView{}, err
	}
	rows, err := s.Q.ListMarks(ctx, db.ListMarksParams{ChainID: &chainID})
	if err != nil {
		return ChainMarksView{}, err
	}
	view, err := s.marksView(ctx, userID, rows)
	if err != nil {
		return ChainMarksView{}, err
	}
	byPlace := map[string][]Mark{}
	for i, m := range view.marks {
		byPlace[rows[i].Place] = append(byPlace[rows[i].Place], m)
	}
	var reports []ChainReport
	for place, marks := range byPlace {
		reports = append(reports, chainReports(place, marks, userID)...)
	}
	sortReports(reports)
	return ChainMarksView{MarksView: view, Reports: reports}, nil
}

// saveMark records the caller's answer; a second one on the same day about the
// same thing corrects the first. Exactly one of the two shops is set.
func (s *Service) saveMark(ctx context.Context, p db.SaveMarkParams) error {
	if _, err := s.Q.GetMCC(ctx, p.MccCode); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	p.MarkedOn = today()
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		if err := q.LockMarks(ctx, p.UserID); err != nil {
			return err
		}
		n, err := q.CountOtherMarks(ctx, db.CountOtherMarksParams{
			UserID: p.UserID, MarkedOn: p.MarkedOn, PointOfSaleID: p.PointOfSaleID, ChainID: p.ChainID, Place: p.Place, PaidWith: p.PaidWith,
		})
		if err != nil {
			return err
		}
		if n >= dailyMarks {
			return ErrMarkLimit
		}
		_, err = q.SaveMark(ctx, p)
		return err
	})
}

// MarkPoint is «Код верный» and «Здесь другой код» at once: which of them it
// is follows from the code.
func (s *Service) MarkPoint(ctx context.Context, userID, id uuid.UUID, code int16, paidWith string) (PointCodesView, error) {
	if _, err := s.Point(ctx, userID, id); err != nil {
		return PointCodesView{}, err
	}
	if err := s.saveMark(ctx, db.SaveMarkParams{UserID: userID, PointOfSaleID: &id, MccCode: code, PaidWith: paidWith}); err != nil {
		return PointCodesView{}, err
	}
	return s.PointCodes(ctx, userID, id)
}

// MarkChain is «Сообщить код» of a chain.
func (s *Service) MarkChain(ctx context.Context, userID uuid.UUID, chainID int64, code int16, paidWith, place string) (ChainMarksView, error) {
	if _, err := s.Chain(ctx, chainID); err != nil {
		return ChainMarksView{}, err
	}
	if err := s.saveMark(ctx, db.SaveMarkParams{UserID: userID, ChainID: &chainID, MccCode: code, PaidWith: paidWith, Place: &place}); err != nil {
		return ChainMarksView{}, err
	}
	return s.ChainMarks(ctx, userID, chainID)
}

// ChangeMark corrects how the caller paid, the same day only.
func (s *Service) ChangeMark(ctx context.Context, userID, id uuid.UUID, paidWith string) error {
	n, err := s.Q.UpdateMarkPaidWith(ctx, db.UpdateMarkPaidWithParams{ID: id, UserID: userID, PaidWith: paidWith, Today: today()})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return ErrMarkExists
	}
	if err == nil && n == 0 {
		return ErrMarkClosed
	}
	return err
}

// UndoMark takes the caller's mark back, the same day only.
func (s *Service) UndoMark(ctx context.Context, userID, id uuid.UUID) error {
	n, err := s.Q.DeleteMark(ctx, db.DeleteMarkParams{ID: id, UserID: userID, Today: today()})
	if err == nil && n == 0 {
		return ErrMarkClosed
	}
	return err
}

// ModerationMarks lists the marks for spam control, newest first.
func (s *Service) ModerationMarks(ctx context.Context, userID uuid.UUID, limit, offset int32) ([]db.ModerationListMarksRow, error) {
	if err := s.requireModerator(ctx, userID); err != nil {
		return nil, err
	}
	return s.Q.ModerationListMarks(ctx, db.ModerationListMarksParams{MaxRows: limit, Skip: offset})
}

// ModerationHideMark takes a spam mark out of every count.
func (s *Service) ModerationHideMark(ctx context.Context, userID, id uuid.UUID) error {
	if err := s.requireModerator(ctx, userID); err != nil {
		return err
	}
	n, err := s.Q.ModerationHideMark(ctx, id)
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// ModerationMuteAuthor stops counting everything the author of the mark says
// about codes, or with mute off starts again. The author's own view stays.
func (s *Service) ModerationMuteAuthor(ctx context.Context, userID, id uuid.UUID, mute bool) error {
	if err := s.requireModerator(ctx, userID); err != nil {
		return err
	}
	set := s.Q.ModerationMuteAuthor
	if !mute {
		set = s.Q.ModerationUnmuteAuthor
	}
	n, err := set(ctx, id)
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// chainReports groups the marks of one place by code.
func chainReports(place string, marks []Mark, viewer uuid.UUID) []ChainReport {
	marks = audible(marks, viewer)
	bySystem := map[string][]Mark{}
	for _, m := range marks {
		bySystem[m.PaidWith] = append(bySystem[m.PaidWith], m)
	}
	var out []ChainReport
	for _, code := range distinctCodes(marks) {
		r := ChainReport{Code: code, Place: place}
		all := append(slices.Clone(CardSystems), PaidWithSBP)
		for _, system := range all {
			if len(voters(bySystem, []string{system}, code)) > 0 {
				r.PaidWith = append(r.PaidWith, system)
			}
		}
		if len(r.PaidWith) == 0 {
			continue // everybody who reported it has since reported another one
		}
		who := voters(bySystem, all, code)
		_, r.Mine = who[viewer]
		r.People, r.Last = int64(len(who)), lastSeen(time.Time{}, who, viewer)
		out = append(out, r)
	}
	return out
}

func distinctCodes(marks []Mark) (out []int16) {
	for _, m := range marks {
		if !slices.Contains(out, m.Code) {
			out = append(out, m.Code)
		}
	}
	return out
}

func sortReports(reports []ChainReport) {
	slices.SortFunc(reports, func(a, b ChainReport) int {
		if a.Mine != b.Mine {
			if a.Mine {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.People, a.People), cmp.Compare(a.Code, b.Code), cmp.Compare(a.Place, b.Place))
	})
}
