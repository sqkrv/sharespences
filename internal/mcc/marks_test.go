package mcc

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// day is a moment in 2026 told as month and day, or an earlier year's one.
func day(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// marksOf reads «2026-12-01 anna 5814 mir» lines; «silent» or «young» at the
// end is what the age of the account makes of the mark.
func marksOf(t *testing.T, lines ...string) []Mark {
	t.Helper()
	var out []Mark
	for _, l := range lines {
		var date, who, with string
		var code int16
		if _, err := fmt.Sscan(l, &date, &who, &code, &with); err != nil {
			t.Fatalf("%q: %v", l, err)
		}
		out = append(out, Mark{
			User: person(who), Code: code, PaidWith: with, At: day(t, date),
			Silent: strings.HasSuffix(l, " silent"), Young: strings.HasSuffix(l, " silent") || strings.HasSuffix(l, " young"),
		})
	}
	return out
}

func person(name string) uuid.UUID { return uuid.NewSHA1(uuid.Nil, []byte(name)) }

func (r CodeRow) String() string {
	return strings.TrimSpace(fmt.Sprintf("%d %s %s %d", r.Code, r.State, strings.Join(r.PaidWith, "+"), r.People))
}

func TestPointCodes(t *testing.T) {
	fresh := Record{Code: 5462, Date: day(t, "2026-09-14"), People: 6}
	old := Record{Code: 5462, Date: day(t, "2022-04-07"), People: 6}
	forMir := Record{Code: 5462, PaidWith: "mir", Date: day(t, "2026-09-14")}

	for _, tc := range []struct {
		name   string
		record Record
		marks  []string
		viewer string
		rows   []string
		cards  string // code/system pairs the cards are judged by
	}{
		{"nobody marked", fresh, nil, "", []string{"5462 main  6"}, "5462/"},
		{"confirmed", fresh, []string{"2026-12-01 anna 5462 mir"}, "", []string{"5462 main  7"}, "5462/"},
		{"one person is not enough", fresh, []string{"2026-12-01 anna 5814 mir"}, "",
			[]string{"5462 main  6", "5814 maybe mir 1"}, "5462/"},
		{"the author sees the own code first", fresh, []string{"2026-12-01 anna 5814 mir"}, "anna",
			[]string{"5814 mine mir 1", "5462 rest  6"}, "5814/mir 5462/"},
		{"two people change it for their system", fresh, []string{"2026-12-01 anna 5814 mir", "2026-12-03 boris 5814 mir"}, "",
			[]string{"5814 cards mir 2", "5462 others  6"}, "5814/mir 5462/"},
		{"one person twice is one person", fresh, []string{"2026-12-01 anna 5814 mir", "2026-12-03 anna 5814 mir"}, "",
			[]string{"5462 main  6", "5814 maybe mir 1"}, "5462/"},
		{"two systems do not add up", fresh, []string{"2026-12-01 anna 5814 mir", "2026-12-03 boris 5814 visa"}, "",
			[]string{"5462 main  6", "5814 maybe mir+visa 2"}, "5462/"},
		{"a confirmation in between starts the count again", fresh,
			[]string{"2026-12-01 anna 5814 mir", "2026-12-02 vera 5462 mir", "2026-12-03 boris 5814 mir"}, "",
			[]string{"5462 main  7", "5814 maybe mir 1"}, "5462/"},
		{"a confirmation of another system does not", fresh,
			[]string{"2026-12-01 anna 5814 mir", "2026-12-02 vera 5462 visa", "2026-12-03 boris 5814 mir"}, "",
			[]string{"5814 cards mir 2", "5462 others  7"}, "5814/mir 5462/"},
		{"one person changes an old record", old, []string{"2026-12-01 anna 5814 mir"}, "",
			[]string{"5814 cards mir 1", "5462 others  6"}, "5814/mir 5462/"},
		{"and the new code is not old", old, []string{"2026-12-01 anna 5814 mir", "2026-12-02 boris 5999 mir"}, "",
			[]string{"5814 cards mir 1", "5462 others  6", "5999 maybe mir 1"}, "5814/mir 5462/"},
		{"two people bring it back", old,
			[]string{"2026-12-01 anna 5814 mir", "2026-12-02 boris 5462 mir", "2026-12-03 vera 5462 mir"}, "",
			[]string{"5462 main  8"}, "5462/"},
		{"a newer record outdates one report", fresh, []string{"2026-08-01 anna 5814 mir"}, "", []string{"5462 main  6"}, "5462/"},
		{"but is one voice against two", fresh, []string{"2026-08-01 anna 5814 mir", "2026-08-02 boris 5814 mir"}, "",
			[]string{"5814 cards mir 2", "5462 others  6"}, "5814/mir 5462/"},
		{"two against the author's code win over it", fresh,
			[]string{"2026-12-01 anna 5814 mir", "2026-12-02 boris 5462 mir", "2026-12-03 vera 5462 mir"}, "anna",
			[]string{"5462 main  8"}, "5462/"},
		{"one against it does not", fresh, []string{"2026-12-01 anna 5814 mir", "2026-12-02 boris 5462 mir"}, "anna",
			[]string{"5814 mine mir 1", "5462 rest  7"}, "5814/mir 5462/"},
		{"another person's code stays in the author's sight", fresh,
			[]string{"2026-12-01 anna 5999 mir", "2026-12-02 boris 5814 mir"}, "boris",
			[]string{"5814 mine mir 1", "5462 rest  6", "5999 maybe mir 1"}, "5814/mir 5462/"},
		{"a record for one system", forMir, nil, "", []string{"5462 cards mir 0"}, "5462/mir"},
		{"confirmed for another", forMir, []string{"2026-12-01 anna 5462 visa"}, "", []string{"5462 cards mir+visa 1"}, "5462/mir 5462/visa"},
		{"each system has its code", forMir, []string{"2026-12-01 anna 5814 mastercard", "2026-12-02 boris 5814 mastercard"}, "",
			[]string{"5814 cards mastercard 2", "5462 cards mir 0"}, "5814/mastercard 5462/mir"},
		{"the record's own system moved on", forMir, []string{"2026-12-01 anna 5814 mir", "2026-12-02 boris 5814 mir"}, "",
			[]string{"5814 cards mir 2", "5462 past  0"}, "5814/mir"},
		{"СБП is apart and one person starts it", fresh, []string{"2026-12-01 anna 5999 sbp"}, "",
			[]string{"5462 main  6", "5999 sbp sbp 1"}, "5462/"},
		{"СБП with the same code is a row too", fresh, []string{"2026-12-01 anna 5462 sbp"}, "",
			[]string{"5462 main  6", "5462 sbp sbp 1"}, "5462/"},
		{"a new account counts for nobody", fresh, []string{"2026-12-01 anna 5814 mir silent", "2026-12-02 boris 5814 mir silent"}, "",
			[]string{"5462 main  6"}, "5462/"},
		{"but for its owner at once", fresh, []string{"2026-12-01 anna 5814 mir silent"}, "anna",
			[]string{"5814 mine mir 1", "5462 rest  6"}, "5814/mir 5462/"},
		{"and is no second voice", fresh, []string{"2026-12-01 anna 5814 mir", "2026-12-02 boris 5814 mir silent"}, "vera",
			[]string{"5462 main  6", "5814 maybe mir 1"}, "5462/"},
		{"nor a confirmation that starts the count again", fresh,
			[]string{"2026-12-01 anna 5814 mir", "2026-12-02 vera 5462 mir silent", "2026-12-03 boris 5814 mir"}, "",
			[]string{"5814 cards mir 2", "5462 others  6"}, "5814/mir 5462/"},
		{"a new account does not touch an old record", old, []string{"2026-12-01 anna 5814 mir silent"}, "", []string{"5462 main  6"}, "5462/"},
		{"a young one does not change it alone", old, []string{"2026-12-01 anna 5814 mir young"}, "",
			[]string{"5462 main  6", "5814 maybe mir 1"}, "5462/"},
		{"two young ones do", old, []string{"2026-12-01 anna 5814 mir young", "2026-12-02 boris 5814 mir young"}, "",
			[]string{"5814 cards mir 2", "5462 others  6"}, "5814/mir 5462/"},
		{"СБП of a new account is its own", fresh, []string{"2026-12-01 anna 5999 sbp silent"}, "", []string{"5462 main  6"}, "5462/"},
		{"and its owner sees it", fresh, []string{"2026-12-01 anna 5999 sbp silent"}, "anna",
			[]string{"5462 main  6", "5999 mine sbp 1"}, "5462/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viewer := uuid.Nil
			if tc.viewer != "" {
				viewer = person(tc.viewer)
			}
			got := PointCodes(tc.record, marksOf(t, tc.marks...), viewer)
			var rows, cards []string
			for _, r := range got.Rows {
				rows = append(rows, r.String())
			}
			for _, c := range got.ByCard {
				cards = append(cards, fmt.Sprintf("%d/%s", c.Code, c.System))
			}
			if strings.Join(rows, "\n") != strings.Join(tc.rows, "\n") {
				t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(rows, "\n"), strings.Join(tc.rows, "\n"))
			}
			if s := strings.Join(cards, " "); s != tc.cards {
				t.Errorf("cards are judged by %q, want %q", s, tc.cards)
			}
		})
	}
}

// Others learn the month of a mark, its author the day.
func TestRowDate(t *testing.T) {
	record := Record{Code: 5462, Date: day(t, "2026-09-14"), People: 6}
	marks := marksOf(t, "2026-12-01 anna 5814 mir", "2026-12-05 boris 5462 visa")
	for _, tc := range []struct{ viewer, reported, main string }{
		{"", "2026-12", "2026-12"},
		{"anna", "2026-12-01", "2026-12"},
		{"boris", "2026-12", "2026-12-05"},
	} {
		viewer := uuid.Nil
		if tc.viewer != "" {
			viewer = person(tc.viewer)
		}
		for _, r := range PointCodes(record, marks, viewer).Rows {
			want := tc.main
			if r.Code == 5814 {
				want = tc.reported
			}
			if r.Last != want {
				t.Errorf("viewer %q, code %d: %q, want %q", tc.viewer, r.Code, r.Last, want)
			}
		}
	}
	if last := PointCodes(record, nil, uuid.Nil).Rows[0].Last; last != "2026-09-14" {
		t.Errorf("the record's own date = %q, want the day the source gives", last)
	}
}
