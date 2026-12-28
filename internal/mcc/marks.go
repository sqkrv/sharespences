package mcc

import (
	"cmp"
	"slices"
	"time"

	"github.com/google/uuid"
)

// PaidWithSBP is a way to pay with a code of its own. Most banks pay no
// cashback on it, so its code never decides what card to pay with.
const PaidWithSBP = "sbp"

// CardSystems are the payment systems a code has been seen to depend on.
var CardSystems = []string{"mir", "visa", "mastercard"}

const (
	// quorum is how many people with cards of one payment system replace the
	// code for it: one can mistype.
	quorum = 2
	// staleYears without a mark make a code old enough for one person to
	// replace: waiting for a second one would keep a wrong code for years.
	staleYears = 2
	// voiceDays is how old an account must be for its marks to count for
	// others: a fresh one costs nothing to make. Its earlier marks start to
	// count then too.
	voiceDays = 7
	// aloneDays is how old it must be to replace an old code without a second
	// person.
	aloneDays = 30
	// dailyMarks is how many shops one person may answer about in a day.
	dailyMarks = 20
)

// moscow is the day everything in the app is counted by.
var moscow = time.FixedZone("MSK", 3*60*60)

// Mark is one answer to «какой код был у тебя?». A Silent one counts for its
// author only; a Young one cannot replace a code without a second person.
type Mark struct {
	User     uuid.UUID
	Code     int16
	PaidWith string
	At       time.Time
	Silent   bool
	Young    bool
}

// audible are the marks that count for the viewer.
func audible(marks []Mark, viewer uuid.UUID) []Mark {
	return slices.DeleteFunc(slices.Clone(marks), func(m Mark) bool { return m.Silent && m.User != viewer })
}

// Record is what the point_of_sale row says by itself. PaidWith is empty when
// it does not say which cards the code was seen with. Date is the last
// confirmation, or with Added set the day the row appeared.
type Record struct {
	Code     int16
	PaidWith string
	Date     time.Time
	Added    bool
	People   int64
}

// The states of a code at a точка, as its row words them.
const (
	CodeMain   = "main"   // «основной»
	CodeMine   = "mine"   // «твой код»: first for its author, for nobody else yet
	CodeRest   = "rest"   // «у остальных», next to a CodeMine
	CodeCards  = "cards"  // «для карт …»
	CodeOthers = "others" // «для других карт», next to a CodeCards
	CodePast   = "past"   // the record's own code, replaced for its own cards
	CodeMaybe  = "maybe"  // «возможно»: reported, not enough yet
	CodeSBP    = "sbp"    // «по СБП»
)

// CodeRow is one code of a точка. Last is a day for the viewer's own mark and
// for a date that came with the record, and only a month for other people's
// marks; empty when nobody confirmed the code.
type CodeRow struct {
	Code     int16
	State    string
	PaidWith []string
	People   int64
	Last     string
}

// CardCode is the code a card of the system gets; an empty System holds for
// every card without a code of its own.
type CardCode struct {
	Code   int16
	System string
}

// Codes is what is known of one точка's codes, as one person sees it.
type Codes struct {
	Rows   []CodeRow
	ByCard []CardCode
}

type vote struct {
	code int16
	at   time.Time
}

// replay goes through the marks of one payment system, oldest first, and says
// which code they leave in charge and what is reported against it. The record
// joins in as one more voice on its own date. The viewer's mark needs nobody
// else's.
func replay(record Record, marks []Mark, viewer uuid.UUID) (current int16, against map[uuid.UUID]vote) {
	against = map[uuid.UUID]vote{}
	var last time.Time // unknown until something confirms the code
	current = record.Code
	step := func(m Mark) {
		if m.Code == current {
			last = m.At
			clear(against)
			return
		}
		against[m.User] = vote{m.Code, m.At}
		votes := 0
		for _, v := range against {
			if v.code == m.Code && v.at.After(last) {
				votes++
			}
		}
		own := viewer != uuid.Nil && m.User == viewer
		stale := !m.Young && !last.IsZero() && last.Before(m.At.AddDate(-staleYears, 0, 0))
		if !own && votes < quorum && !stale && current != 0 {
			return
		}
		current, last = m.Code, m.At
		if votes < quorum && own {
			// The others have not agreed: what they reported still stands.
			for user, v := range against {
				if v.code == m.Code {
					delete(against, user)
				}
			}
			return
		}
		clear(against)
	}
	seen := record.Code == 0
	for _, m := range audible(marks, viewer) {
		if !seen && !m.At.Before(record.Date) {
			step(Mark{Code: record.Code, At: record.Date})
			seen = true
		}
		step(m)
	}
	if !seen {
		step(Mark{Code: record.Code, At: record.Date})
	}
	return current, against
}

// PointCodes decides which codes a точка shows, the first one first, and which
// of them each card gets. The marks come oldest first.
func PointCodes(record Record, marks []Mark, viewer uuid.UUID) Codes {
	bySystem := map[string][]Mark{}
	for _, m := range audible(marks, viewer) {
		bySystem[m.PaidWith] = append(bySystem[m.PaidWith], m)
	}
	current, public := map[string]int16{}, map[string]int16{}
	against := map[string]map[uuid.UUID]vote{}
	for _, system := range CardSystems {
		current[system], against[system] = replay(record, bySystem[system], viewer)
		public[system], _ = replay(record, bySystem[system], uuid.Nil)
	}

	// The systems each code was replaced or, for a record that names its
	// system, confirmed for.
	systems := map[int16][]string{}
	replaced, onlyMine := false, false
	for _, system := range CardSystems {
		code := current[system]
		switch {
		case code != record.Code:
			systems[code] = append(systems[code], system)
			replaced = replaced || public[system] != record.Code
			onlyMine = true
		case record.PaidWith == "":
		case system == record.PaidWith || len(voters(bySystem, []string{system}, code)) > 0:
			systems[code] = append(systems[code], system)
		}
	}

	row := func(code int16, state string, paidWith []string) CodeRow {
		counted := paidWith
		if len(counted) == 0 {
			counted = CardSystems
		}
		who := voters(bySystem, counted, code)
		if state == CodeMaybe {
			// Only the reports that still count: a later confirmation of the
			// current code has answered the earlier ones.
			who = map[uuid.UUID]time.Time{}
			for _, system := range counted {
				for user, v := range against[system] {
					if v.code == code && v.at.After(who[user]) {
						who[user] = v.at
					}
				}
			}
		}
		r := CodeRow{Code: code, State: state, PaidWith: paidWith, People: int64(len(who))}
		var confirmed time.Time
		if code == record.Code && state != CodeSBP && state != CodeMaybe && !slices.Contains(paidWith, PaidWithSBP) {
			r.People += record.People
			if !record.Added {
				confirmed = record.Date
			}
		}
		r.Last = lastSeen(confirmed, who, viewer)
		return r
	}

	var mine, shared, maybe, sbp []CodeRow
	for code, of := range systems {
		if code == record.Code {
			continue
		}
		if slices.ContainsFunc(of, func(system string) bool { return public[system] == code }) {
			shared = append(shared, row(code, CodeCards, of))
		} else {
			mine = append(mine, row(code, CodeMine, of))
		}
	}
	base := CodeMain
	switch {
	case record.PaidWith != "" && len(systems[record.Code]) > 0:
		base = CodeCards
	case record.PaidWith != "" && public[record.PaidWith] != record.Code:
		base = CodePast
	case replaced:
		base = CodeOthers
	case onlyMine:
		base = CodeRest
	}
	byPeople := func(a, b CodeRow) int {
		return cmp.Or(cmp.Compare(b.People, a.People), cmp.Compare(a.Code, b.Code))
	}
	baseRow := row(record.Code, base, systems[record.Code])
	if base == CodeCards {
		shared = append(shared, baseRow)
	}
	slices.SortFunc(mine, byPeople)
	slices.SortFunc(shared, byPeople)
	out := Codes{Rows: append(mine, shared...)}
	if base != CodeCards {
		out.Rows = append(out.Rows, baseRow)
	}

	reported := map[int16][]string{}
	for _, system := range CardSystems {
		for _, v := range against[system] {
			known := v.code == record.Code || len(systems[v.code]) > 0
			if !known && !slices.Contains(reported[v.code], system) {
				reported[v.code] = append(reported[v.code], system)
			}
		}
	}
	for code, of := range reported {
		maybe = append(maybe, row(code, CodeMaybe, of))
	}
	slices.SortFunc(maybe, byPeople)

	if paid := bySystem[PaidWithSBP]; len(paid) > 0 {
		only := []string{PaidWithSBP}
		var code int16
		code, against[PaidWithSBP] = replay(Record{}, paid, viewer)
		state := CodeSBP
		if public, _ := replay(Record{}, paid, uuid.Nil); public != code {
			state = CodeMine
		}
		sbp = append(sbp, row(code, state, only))
		listed := []int16{code}
		for _, v := range against[PaidWithSBP] {
			if !slices.Contains(listed, v.code) {
				listed = append(listed, v.code)
				sbp = append(sbp, row(v.code, CodeMaybe, only))
			}
		}
		slices.SortFunc(sbp[1:], byPeople)
	}
	out.Rows = append(append(out.Rows, maybe...), sbp...)

	for _, r := range out.Rows {
		for _, system := range r.PaidWith {
			if current[system] == r.Code && r.State != CodeMaybe {
				out.ByCard = append(out.ByCard, CardCode{r.Code, system})
			}
		}
		if r.Code == record.Code && len(r.PaidWith) == 0 && r.State != CodePast {
			out.ByCard = append(out.ByCard, CardCode{Code: r.Code})
		}
	}
	return out
}

// voters are the people whose latest mark for one of the ways to pay is the
// code, with the time of it.
func voters(bySystem map[string][]Mark, paidWith []string, code int16) map[uuid.UUID]time.Time {
	out := map[uuid.UUID]time.Time{}
	for _, system := range paidWith {
		latest := map[uuid.UUID]Mark{}
		for _, m := range bySystem[system] {
			latest[m.User] = m
		}
		for user, m := range latest {
			if m.Code == code && m.At.After(out[user]) {
				out[user] = m.At
			}
		}
	}
	return out
}

// lastSeen is the newest of the record's own date and the marks.
func lastSeen(confirmed time.Time, who map[uuid.UUID]time.Time, viewer uuid.UUID) string {
	last, format := confirmed, time.DateOnly
	for user, at := range who {
		if !at.After(last) {
			continue
		}
		last, format = at.In(moscow), "2006-01"
		if user == viewer {
			format = time.DateOnly
		}
	}
	if last.IsZero() {
		return ""
	}
	return last.Format(format)
}
