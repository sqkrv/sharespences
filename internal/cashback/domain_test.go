package cashback

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func pct(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

func catID(id int64) *int64 { return &id }

func maxCats(n int32) *int32 { return &n }

var (
	july2026   = DateRange{Start: Date(2026, time.July, 1), End: Date(2026, time.July, 31)}
	august2026 = DateRange{Start: Date(2026, time.August, 1), End: Date(2026, time.August, 31)}
	june2026   = DateRange{Start: Date(2026, time.June, 1), End: Date(2026, time.June, 30)}
	q3_2026    = DateRange{Start: Date(2026, time.July, 1), End: Date(2026, time.September, 30)}
)

// Bank clients (person × bank): the same user's relationships with three
// banks. Cards do not appear here — selections are keyed by client.
const (
	clientAlfa int64 = 1
	clientOzon int64 = 2
	clientMKB  int64 = 3
)

// supermarkets is the canonical category shared by Альфа-Банк «Супермаркеты»
// and Озон «Продукты» in the E2E scenario.
const supermarketsID int64 = 10

func alfaSupermarkets() ActiveSelection {
	return ActiveSelection{
		ClientID:            clientAlfa,
		ClientLabel:         "Альфа-Банк",
		BankName:            "Альфа-Банк",
		CanonicalCategoryID: catID(supermarketsID),
		Period:              july2026,
		Kind:                OfferRegular,
		Percent:             pct("5"),
		CurrencyKind:        CurrencyRub,
		CapNote:             "лимит 7000₽",
	}
}

// TestDetectCollisions_MainScenario is the spec's E2E step 3 at unit level:
// Супермаркеты already selected on Альфа-Банк; selecting Озон «Продукты»
// (mapped to the same canonical category, overlapping July periods) must
// produce a warning naming Альфа-Банк — a warning, never a block.
func TestDetectCollisions_MainScenario(t *testing.T) {
	candidate := CandidateSelection{
		ClientID:            clientOzon,
		CanonicalCategoryID: catID(supermarketsID),
		Period:              july2026,
		Kind:                OfferRegular,
	}

	got := DetectCollisions(candidate, []ActiveSelection{alfaSupermarkets()})

	if len(got) != 1 {
		t.Fatalf("DetectCollisions() returned %d collisions, want exactly 1", len(got))
	}
	if got[0].Other.BankName != "Альфа-Банк" {
		t.Errorf("collision names bank %q, want %q", got[0].Other.BankName, "Альфа-Банк")
	}
	if got[0].Other.CapNote != "лимит 7000₽" {
		t.Errorf("collision cap note %q, want pass-through %q", got[0].Other.CapNote, "лимит 7000₽")
	}
}

func TestDetectCollisions(t *testing.T) {
	base := CandidateSelection{
		ClientID:            clientOzon,
		CanonicalCategoryID: catID(supermarketsID),
		Period:              july2026,
		Kind:                OfferRegular,
	}

	tests := []struct {
		name      string
		candidate CandidateSelection
		others    []ActiveSelection
		want      int
	}{
		{
			name:      "same category, different client, overlapping period → warn",
			candidate: base,
			others:    []ActiveSelection{alfaSupermarkets()},
			want:      1,
		},
		{
			name:      "different canonical category → no warning",
			candidate: base,
			others: []ActiveSelection{func() ActiveSelection {
				s := alfaSupermarkets()
				s.CanonicalCategoryID = catID(99)
				return s
			}()},
			want: 0,
		},
		{
			name: "same client → no warning (a second card of the same client is still the same client)",
			candidate: CandidateSelection{
				ClientID:            clientAlfa,
				CanonicalCategoryID: catID(supermarketsID),
				Period:              july2026,
				Kind:                OfferRegular,
			},
			others: []ActiveSelection{alfaSupermarkets()},
			want:   0,
		},
		{
			name: "non-overlapping periods → no warning",
			candidate: CandidateSelection{
				ClientID:            clientOzon,
				CanonicalCategoryID: catID(supermarketsID),
				Period:              august2026,
				Kind:                OfferRegular,
			},
			others: []ActiveSelection{func() ActiveSelection {
				s := alfaSupermarkets()
				s.Period = june2026
				return s
			}()},
			want: 0,
		},
		{
			name: "quarter (МКБ) overlaps month → warn (S5: overlap on date ranges)",
			candidate: CandidateSelection{
				ClientID:            clientMKB,
				CanonicalCategoryID: catID(supermarketsID),
				Period:              q3_2026,
				Kind:                OfferRegular,
			},
			others: []ActiveSelection{alfaSupermarkets()},
			want:   1,
		},
		{
			name: "already-entered NEXT period collides too (S1)",
			candidate: CandidateSelection{
				ClientID:            clientOzon,
				CanonicalCategoryID: catID(supermarketsID),
				Period:              august2026,
				Kind:                OfferRegular,
			},
			others: []ActiveSelection{func() ActiveSelection {
				s := alfaSupermarkets()
				s.Period = august2026
				return s
			}()},
			want: 1,
		},
		{
			name:      "candidate without canonical mapping → no warning",
			candidate: CandidateSelection{ClientID: clientOzon, Period: july2026, Kind: OfferRegular},
			others:    []ActiveSelection{alfaSupermarkets()},
			want:      0,
		},
		{
			name:      "other without canonical mapping → no warning",
			candidate: base,
			others: []ActiveSelection{func() ActiveSelection {
				s := alfaSupermarkets()
				s.CanonicalCategoryID = nil
				return s
			}()},
			want: 0,
		},
		{
			name: "special candidate → excluded from helper math (invariant 6)",
			candidate: CandidateSelection{
				ClientID:            clientOzon,
				CanonicalCategoryID: catID(supermarketsID),
				Period:              july2026,
				Kind:                OfferSpecial,
			},
			others: []ActiveSelection{alfaSupermarkets()},
			want:   0,
		},
		{
			name:      "special existing selection → excluded (invariant 6)",
			candidate: base,
			others: []ActiveSelection{func() ActiveSelection {
				s := alfaSupermarkets()
				s.Kind = OfferSpecial
				return s
			}()},
			want: 0,
		},
		{
			name:      "two colliding clients → two warnings",
			candidate: base,
			others: []ActiveSelection{alfaSupermarkets(), func() ActiveSelection {
				s := alfaSupermarkets()
				s.ClientID = clientMKB
				s.BankName = "МКБ"
				s.Period = q3_2026
				return s
			}()},
			want: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DetectCollisions(tt.candidate, tt.others)
			if len(got) != tt.want {
				t.Errorf("DetectCollisions() = %d collisions, want %d", len(got), tt.want)
			}
		})
	}
}

// TestValidateSelection covers invariants 1 and 2 (hard rejects) plus the
// offer-selected-at-most-once rule. E2E step 4 (5th selection on a 4-slot
// tier) is the "slots exhausted" case.
func TestValidateSelection(t *testing.T) {
	tests := []struct {
		name    string
		check   SelectionCheck
		wantErr error
	}{
		{
			name: "slot available → ok",
			check: SelectionCheck{
				Period:               july2026,
				SelectedAt:           Date(2026, time.July, 10),
				OfferKind:            OfferRegular,
				MaxCategories:        maxCats(4),
				RegularSelectedCount: 3,
			},
			wantErr: nil,
		},
		{
			name: "slots exhausted → hard reject (invariant 1, E2E step 4)",
			check: SelectionCheck{
				Period:               july2026,
				SelectedAt:           Date(2026, time.July, 10),
				OfferKind:            OfferRegular,
				MaxCategories:        maxCats(4),
				RegularSelectedCount: 4,
			},
			wantErr: ErrSlotsExhausted,
		},
		{
			name: "no tier limit set → no slot check",
			check: SelectionCheck{
				Period:               july2026,
				SelectedAt:           Date(2026, time.July, 10),
				OfferKind:            OfferRegular,
				MaxCategories:        nil,
				RegularSelectedCount: 12,
			},
			wantErr: nil,
		},
		{
			name: "special selection never consumes slots",
			check: SelectionCheck{
				Period:               july2026,
				SelectedAt:           Date(2026, time.July, 10),
				OfferKind:            OfferSpecial,
				MaxCategories:        maxCats(4),
				RegularSelectedCount: 4,
			},
			wantErr: nil,
		},
		{
			name: "selected_at before period → hard reject (invariant 2)",
			check: SelectionCheck{
				Period:        july2026,
				SelectedAt:    Date(2026, time.June, 28),
				OfferKind:     OfferRegular,
				MaxCategories: maxCats(4),
			},
			wantErr: ErrOutsidePeriod,
		},
		{
			name: "selected_at after period → hard reject (invariant 2)",
			check: SelectionCheck{
				Period:        july2026,
				SelectedAt:    Date(2026, time.August, 5),
				OfferKind:     OfferRegular,
				MaxCategories: maxCats(4),
			},
			wantErr: ErrOutsidePeriod,
		},
		{
			name: "last day of period, late evening → ok (inclusive end)",
			check: SelectionCheck{
				Period:        july2026,
				SelectedAt:    time.Date(2026, time.July, 31, 23, 59, 0, 0, time.UTC),
				OfferKind:     OfferRegular,
				MaxCategories: maxCats(4),
			},
			wantErr: nil,
		},
		{
			name: "first day of period, midnight → ok (inclusive start)",
			check: SelectionCheck{
				Period:        july2026,
				SelectedAt:    Date(2026, time.July, 1),
				OfferKind:     OfferRegular,
				MaxCategories: maxCats(4),
			},
			wantErr: nil,
		},
		{
			name: "backfill override skips containment (invariant 2 override)",
			check: SelectionCheck{
				Period:           june2026,
				SelectedAt:       Date(2026, time.July, 20),
				OfferKind:        OfferRegular,
				MaxCategories:    maxCats(4),
				BackfillOverride: true,
			},
			wantErr: nil,
		},
		{
			name: "backfill override does NOT bypass slot limit",
			check: SelectionCheck{
				Period:               june2026,
				SelectedAt:           Date(2026, time.July, 20),
				OfferKind:            OfferRegular,
				MaxCategories:        maxCats(3),
				RegularSelectedCount: 3,
				BackfillOverride:     true,
			},
			wantErr: ErrSlotsExhausted,
		},
		{
			name: "offer already selected → reject even with free slots",
			check: SelectionCheck{
				Period:          july2026,
				SelectedAt:      Date(2026, time.July, 10),
				OfferKind:       OfferRegular,
				AlreadySelected: true,
				MaxCategories:   maxCats(4),
			},
			wantErr: ErrAlreadySelected,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSelection(tt.check)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("ValidateSelection() = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

// TestValidateNewPeriod covers invariant 4: one bank client's offer_period
// ranges never overlap. Boundaries are inclusive dates.
func TestValidateNewPeriod(t *testing.T) {
	tests := []struct {
		name      string
		candidate DateRange
		existing  []DateRange
		wantErr   error
	}{
		{"first period of a client", july2026, nil, nil},
		{"adjacent months do not overlap", august2026, []DateRange{july2026}, nil},
		{"identical range", july2026, []DateRange{july2026}, ErrPeriodOverlap},
		{"quarter overlaps its months", q3_2026, []DateRange{july2026}, ErrPeriodOverlap},
		{
			"sharing a single boundary day overlaps (inclusive ranges)",
			DateRange{Start: Date(2026, time.July, 31), End: Date(2026, time.August, 30)},
			[]DateRange{july2026},
			ErrPeriodOverlap,
		},
		{
			"end before start is invalid",
			DateRange{Start: Date(2026, time.July, 31), End: Date(2026, time.July, 1)},
			nil,
			ErrInvalidPeriod,
		},
		{"overlap with any of several", june2026, []DateRange{august2026, june2026}, ErrPeriodOverlap},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateNewPeriod(tt.candidate, tt.existing)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("ValidateNewPeriod() = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestDateRange(t *testing.T) {
	if !july2026.Valid() {
		t.Error("july2026.Valid() = false, want true")
	}
	if (DateRange{Start: Date(2026, time.July, 2), End: Date(2026, time.July, 1)}).Valid() {
		t.Error("inverted range reported valid")
	}

	containsCases := []struct {
		name string
		t    time.Time
		want bool
	}{
		{"start boundary", Date(2026, time.July, 1), true},
		{"end boundary", Date(2026, time.July, 31), true},
		{"end boundary with time-of-day", time.Date(2026, time.July, 31, 18, 30, 0, 0, time.UTC), true},
		{"day before", Date(2026, time.June, 30), false},
		{"day after", Date(2026, time.August, 1), false},
	}
	for _, tt := range containsCases {
		if got := july2026.Contains(tt.t); got != tt.want {
			t.Errorf("july2026.Contains(%s) = %v, want %v", tt.name, got, tt.want)
		}
	}

	overlapsCases := []struct {
		name string
		a, b DateRange
		want bool
	}{
		{"disjoint months", june2026, august2026, false},
		{"identical", july2026, july2026, true},
		{"quarter × month", q3_2026, july2026, true},
		{"adjacent months", july2026, august2026, false},
		{"shared boundary day", DateRange{Start: Date(2026, time.June, 30), End: Date(2026, time.July, 1)}, july2026, true},
	}
	for _, tt := range overlapsCases {
		if got := tt.a.Overlaps(tt.b); got != tt.want {
			t.Errorf("Overlaps(%s) = %v, want %v", tt.name, got, tt.want)
		}
		if got := tt.b.Overlaps(tt.a); got != tt.want {
			t.Errorf("Overlaps(%s, reversed) = %v, want %v — must be symmetric", tt.name, got, tt.want)
		}
	}
}

// TestComparableOffers covers invariants 5 (same currency only) and 6
// (special rows excluded), plus the descending-percent ordering the entry
// screen shows.
func TestComparableOffers(t *testing.T) {
	candidate := OfferView{
		OfferID: 1, RawTitle: "Продукты", Percent: pct("5"),
		Kind: OfferRegular, CurrencyKind: CurrencyRub, ClientID: clientOzon,
		ClientLabel: "Ozon Банк", BankName: "Ozon Банк",
	}
	pool := []OfferView{
		candidate, // itself — must be excluded
		{OfferID: 2, RawTitle: "Супермаркеты", Percent: pct("7"), Kind: OfferRegular, CurrencyKind: CurrencyRub, ClientID: clientAlfa, BankName: "Альфа-Банк"},
		{OfferID: 3, RawTitle: "Рестораны", Percent: pct("3"), Kind: OfferRegular, CurrencyKind: CurrencyRub, ClientID: clientAlfa, BankName: "Альфа-Банк"},
		{OfferID: 4, RawTitle: "Супермаркеты", Percent: pct("10"), Kind: OfferRegular, CurrencyKind: CurrencyPoints, ClientID: 4, BankName: "Яндекс Пэй"},
		{OfferID: 5, RawTitle: "Барабан суперкэшбека", Percent: pct("100"), Kind: OfferSpecial, CurrencyKind: CurrencyRub, ClientID: clientAlfa, BankName: "Альфа-Банк"},
		{OfferID: 6, RawTitle: "Загадка", Percent: nil, Kind: OfferRegular, CurrencyKind: CurrencyRub, ClientID: clientMKB, BankName: "МКБ"},
	}

	got := ComparableOffers(candidate, pool)

	wantIDs := []int64{2, 3, 6} // 7% first, 3% next, unknown percent last
	if len(got) != len(wantIDs) {
		t.Fatalf("ComparableOffers() returned %d offers, want %d (rub+regular only, self excluded)", len(got), len(wantIDs))
	}
	for i, id := range wantIDs {
		if got[i].OfferID != id {
			t.Errorf("ComparableOffers()[%d].OfferID = %d, want %d (order: percent desc, unknown last)", i, got[i].OfferID, id)
		}
	}

	special := candidate
	special.Kind = OfferSpecial
	if got := ComparableOffers(special, pool); len(got) != 0 {
		t.Errorf("special candidate got %d comparisons, want 0 (invariant 6)", len(got))
	}
}

// TestRankActiveSelections covers S3: lookup «какой картой платить?».
// E2E step 5 shape: supermarkets on July 15 → Альфа-Банк and Озон ranked
// together (same currency), points entries grouped separately, inactive
// periods filtered. Since the invariant-6 amendment (2026-07-27)
// specials rank too — by percent, keeping their kind so the UI can mark them.
func TestRankActiveSelections(t *testing.T) {
	entries := []LookupEntry{
		{ClientID: clientOzon, BankName: "Ozon Банк", Percent: pct("5"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026, CapValue: pct("3000"), CapPerCategory: pct("1500"), CapScope: CapBoth},
		{ClientID: clientAlfa, BankName: "Альфа-Банк", Percent: pct("5"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026, CapValue: pct("7000"), CapScope: CapTotal},
		{ClientID: 5, BankName: "ВТБ", Percent: pct("15"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: june2026, CapValue: pct("3000"), CapScope: CapTotal}, // expired
		{ClientID: 4, BankName: "Яндекс Пэй", Percent: pct("10"), CurrencyKind: CurrencyPoints, Kind: OfferRegular, Period: july2026, PointsLabel: "Баллы Плюс"},
		{ClientID: clientAlfa, BankName: "Альфа-Банк", RawTitle: "Пятница", Percent: pct("100"), CurrencyKind: CurrencyRub, Kind: OfferSpecial, Period: july2026},
	}

	got := RankActiveSelections(Date(2026, time.July, 15), entries)

	if len(got.Ranked) != 4 {
		t.Fatalf("Ranked has %d entries, want 4 (expired ВТБ filtered, special ranked in)", len(got.Ranked))
	}
	// The 100% special leads the rub group (amendment 2026-07-27: a better
	// offer is never buried below a worse one), keeping kind + raw title.
	if got.Ranked[0].Kind != OfferSpecial || got.Ranked[0].RawTitle != "Пятница" {
		t.Errorf("Ranked[0] = %s/%q, want the special «Пятница» ranked first by percent", got.Ranked[0].Kind, got.Ranked[0].RawTitle)
	}
	// Rub group first (Ozon Банк vs Альфа-Банк tie on 5% → bank-name order),
	// then points. The Latin «O» of «Ozon Банк» sorts before Cyrillic «А»
	// (and Russian collation agrees), so the 2026-07-28 rename flipped this
	// pair — the tie-break only needs to be deterministic, not alphabetical
	// in one script.
	if got.Ranked[1].BankName != "Ozon Банк" || got.Ranked[2].BankName != "Альфа-Банк" {
		t.Errorf("rub group order = [%s, %s], want [Ozon Банк, Альфа-Банк] (tie on 5%% → bank name)",
			got.Ranked[1].BankName, got.Ranked[2].BankName)
	}
	if got.Ranked[3].CurrencyKind != CurrencyPoints {
		t.Errorf("Ranked[3].CurrencyKind = %s, want points grouped after rub", got.Ranked[3].CurrencyKind)
	}
	// Look the entry up by bank rather than by rank: this asserts the cap
	// passes through, and must not silently start checking a different
	// bank's entry when the ordering shifts (it did — see the tie-break
	// note above).
	var alfa *LookupEntry
	for i := range got.Ranked {
		// Альфа-Банк appears twice here (the regular and «Пятница») — the
		// cap belongs to the regular one.
		if got.Ranked[i].BankName == "Альфа-Банк" && got.Ranked[i].Kind == OfferRegular {
			alfa = &got.Ranked[i]
			break
		}
	}
	if alfa == nil || alfa.CapValue == nil || !alfa.CapValue.Equal(decimal.RequireFromString("7000")) {
		t.Errorf("Альфа-Банк entry must pass through its static 7000₽ cap (E2E step 5)")
	}

	empty := RankActiveSelections(Date(2026, time.July, 15), nil)
	if len(empty.Ranked) != 0 {
		t.Errorf("no entries → empty result (S3: «нет активных выборов»), got %+v", empty)
	}

	higherFirst := RankActiveSelections(Date(2026, time.July, 15), []LookupEntry{
		{ClientID: 1, BankName: "А", Percent: pct("3"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026},
		{ClientID: 2, BankName: "Б", Percent: pct("7"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026},
	})
	if len(higherFirst.Ranked) != 2 || !higherFirst.Ranked[0].Percent.Equal(decimal.RequireFromString("7")) {
		t.Errorf("higher percent must rank first within a currency group")
	}
}

// TestRankActiveSelectionsStacksSuper covers the invariant 6 amendment of
// 2026-07-31: the барабан pays on top of the client's own pick of the same
// category, so the two rank as one answer at their sum. Report: Альфа's 7%
// барабан on «Кафе и рестораны» sat beside a 7% monthly pick of the same
// category and the screen said 7%.
func TestRankActiveSelectionsStacksSuper(t *testing.T) {
	got := RankActiveSelections(Date(2026, time.July, 15), []LookupEntry{
		{ClientID: clientOzon, BankName: "Ozon Банк", Percent: pct("8"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026},
		{ClientID: clientAlfa, BankName: "Альфа-Банк", RawTitle: "Кафе и рестораны", Percent: pct("7"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026},
		{ClientID: clientAlfa, BankName: "Альфа-Банк", RawTitle: "Кафе и рестораны", Percent: pct("7"), CurrencyKind: CurrencyRub, Kind: OfferSuper, Period: july2026},
	})

	if len(got.Ranked) != 2 {
		t.Fatalf("Ranked has %d entries, want 2 — the барабан merges into the pick it pays with", len(got.Ranked))
	}
	// 14% beats Озон's 8%: ranking on the барабан's own 7% recommended the
	// worse card, which is the whole point of the amendment.
	best := got.Ranked[0]
	if best.BankName != "Альфа-Банк" || best.Percent == nil || !best.Percent.Equal(decimal.RequireFromString("14")) {
		t.Fatalf("Ranked[0] = %s at %v, want Альфа-Банк at 14%% (7 pick + 7 барабан)", best.BankName, best.Percent)
	}
	if best.StackedRegular == nil || !best.StackedRegular.Equal(decimal.RequireFromString("7")) ||
		best.StackedSuper == nil || !best.StackedSuper.Equal(decimal.RequireFromString("7")) {
		t.Errorf("stacked parts = %v + %v, want both 7 — the UI shows the sum's breakdown", best.StackedRegular, best.StackedSuper)
	}
	// The merged row is the chosen category, so it keeps consuming its slot
	// semantics: kind stays regular and the UI marks it барабан off the parts.
	if best.Kind != OfferRegular {
		t.Errorf("merged kind = %s, want regular (the pick absorbs the grant)", best.Kind)
	}

	// A барабан on a category this client did not pick has nothing to stack
	// onto — it still ranks on its own, as before the amendment.
	alone := RankActiveSelections(Date(2026, time.July, 15), []LookupEntry{
		{ClientID: clientOzon, BankName: "Ozon Банк", Percent: pct("5"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026},
		{ClientID: clientAlfa, BankName: "Альфа-Банк", Percent: pct("7"), CurrencyKind: CurrencyRub, Kind: OfferSuper, Period: july2026},
	})
	if len(alone.Ranked) != 2 || alone.Ranked[0].Kind != OfferSuper || !alone.Ranked[0].Percent.Equal(decimal.RequireFromString("7")) {
		t.Errorf("unpaired барабан = %+v, want it ranked alone at 7%%", alone.Ranked)
	}

	// special never stacks: the ВТБ остаток-категория pays on top too, but
	// only while its condition holds (amendment 2026-07-31), so the app
	// refuses to promise a sum it cannot verify.
	cond := RankActiveSelections(Date(2026, time.July, 15), []LookupEntry{
		{ClientID: 5, BankName: "ВТБ", Percent: pct("3"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026},
		{ClientID: 5, BankName: "ВТБ", RawTitle: "За хранение остатков", Percent: pct("5"), CurrencyKind: CurrencyRub, Kind: OfferSpecial, Period: july2026},
	})
	if len(cond.Ranked) != 2 {
		t.Errorf("special must not merge into the pick, got %+v", cond.Ranked)
	}

	// Nothing to sum with: an unknown percent on either side leaves both
	// rows alone rather than inventing a total.
	unknown := RankActiveSelections(Date(2026, time.July, 15), []LookupEntry{
		{ClientID: clientAlfa, BankName: "Альфа-Банк", CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026},
		{ClientID: clientAlfa, BankName: "Альфа-Банк", Percent: pct("7"), CurrencyKind: CurrencyRub, Kind: OfferSuper, Period: july2026},
	})
	if len(unknown.Ranked) != 2 {
		t.Errorf("percent-less pick must not absorb the барабан, got %+v", unknown.Ranked)
	}

	// Stacking is per client: another bank's барабан never lifts this one.
	crossed := RankActiveSelections(Date(2026, time.July, 15), []LookupEntry{
		{ClientID: clientOzon, BankName: "Ozon Банк", Percent: pct("5"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026},
		{ClientID: clientAlfa, BankName: "Альфа-Банк", Percent: pct("7"), CurrencyKind: CurrencyRub, Kind: OfferSuper, Period: july2026},
	})
	if len(crossed.Ranked) != 2 || crossed.Ranked[1].Percent.Equal(decimal.RequireFromString("12")) {
		t.Errorf("a барабан must never stack onto another client's pick, got %+v", crossed.Ranked)
	}
}

// TestAssessAvailability covers S3b verdicts (2026-07-16): honest
// «можно ли выбрать прямо сейчас» per offered-but-unselected menu row.
func TestAssessAvailability(t *testing.T) {
	tests := []struct {
		name  string
		check AvailabilityCheck
		want  AvailabilityVerdict
	}{
		{
			// барабан is granted: no slot, no lock — markable even on a
			// one-shot bank with a full menu.
			"super bypasses slots and locks",
			AvailabilityCheck{Kind: OfferSuper, Policy: AddLockedAfterFirst, HasRegularSelection: true, MaxCategories: maxCats(3), RegularSelectedCount: 3},
			AvailFree,
		},
		{
			"allowed with a free slot (Альфа)",
			AvailabilityCheck{Kind: OfferRegular, Policy: AddAllowed, MaxCategories: maxCats(5), RegularSelectedCount: 4},
			AvailFree,
		},
		{
			"slots full wins regardless of policy",
			AvailabilityCheck{Kind: OfferRegular, Policy: AddAllowed, MaxCategories: maxCats(5), RegularSelectedCount: 5},
			AvailSlotsFull,
		},
		{
			"one-shot bank before any pick is still open (ВТБ до выбора)",
			AvailabilityCheck{Kind: OfferRegular, Policy: AddLockedAfterFirst, HasRegularSelection: false, MaxCategories: maxCats(3), RegularSelectedCount: 0},
			AvailFree,
		},
		{
			"one-shot bank after the pick is locked (ВТБ после выбора)",
			AvailabilityCheck{Kind: OfferRegular, Policy: AddLockedAfterFirst, HasRegularSelection: true, MaxCategories: maxCats(3), RegularSelectedCount: 1},
			AvailLocked,
		},
		{
			"paid change (МКБ)",
			AvailabilityCheck{Kind: OfferRegular, Policy: AddPaid, HasRegularSelection: true, MaxCategories: maxCats(3), RegularSelectedCount: 1},
			AvailPaid,
		},
		{
			"unknown policy (Газпромбанк)",
			AvailabilityCheck{Kind: OfferRegular, Policy: AddUnknown},
			AvailUnknown,
		},
		{
			"unknown slot limit skips the slot check",
			AvailabilityCheck{Kind: OfferRegular, Policy: AddAllowed, MaxCategories: nil, RegularSelectedCount: 99},
			AvailFree,
		},
	}
	for _, tt := range tests {
		if got := AssessAvailability(tt.check); got != tt.want {
			t.Errorf("%s: AssessAvailability() = %s, want %s", tt.name, got, tt.want)
		}
	}
}

// TestRankAvailable: actionable verdicts first, then the ranked ordering
// (currency group, percent desc) within. Blocked verdicts (slots_full,
// locked) rank too since 2026-08-28 — the lookup boards show them apart —
// and always land after everything still pickable.
func TestRankAvailable(t *testing.T) {
	mk := func(v AvailabilityVerdict, pctStr string, cur CurrencyKind, bank string) AvailableEntry {
		return AvailableEntry{
			Entry:   LookupEntry{BankName: bank, Percent: pct(pctStr), CurrencyKind: cur, Kind: OfferRegular, Period: july2026},
			Verdict: v,
		}
	}
	got := RankAvailable([]AvailableEntry{
		mk(AvailUnknown, "10", CurrencyRub, "Газпромбанк"),
		mk(AvailFree, "5", CurrencyRub, "А"),
		mk(AvailSlotsFull, "20", CurrencyRub, "ВТБ"),
		mk(AvailFree, "8", CurrencyRub, "Б"),
		mk(AvailFree, "7", CurrencyPoints, "Яндекс Пэй"),
		mk(AvailLocked, "15", CurrencyRub, "Ozon Банк"),
		mk(AvailPaid, "9", CurrencyRub, "МКБ"),
	})
	// free rub desc, free points, paid, unknown — then the blocked pair,
	// however high their percent (they pay nothing this period).
	wantOrder := []string{"8", "5", "7", "9", "10", "20", "15"}
	if len(got) != len(wantOrder) {
		t.Fatalf("RankAvailable() len = %d, want %d", len(got), len(wantOrder))
	}
	for i, w := range wantOrder {
		if got[i].Entry.Percent.String() != w {
			t.Errorf("RankAvailable()[%d].Percent = %s, want %s", i, got[i].Entry.Percent.String(), w)
		}
	}
}

// TestVerdictPickable pins the CTA rule (2026-08-07): a row whose slot
// window is gone can never come back — no bank lets a pick be removed — so
// slots_full and locked carry no call to action, everything else does. Since
// 2026-08-28 that no longer means invisible: the lookup boards serve blocked
// rows in their own section, only the feed still drops them.
func TestVerdictPickable(t *testing.T) {
	want := map[AvailabilityVerdict]bool{
		AvailFree: true, AvailPaid: true, AvailUnknown: true,
		AvailSlotsFull: false, AvailLocked: false,
	}
	for v, w := range want {
		if v.Pickable() != w {
			t.Errorf("%s.Pickable() = %v, want %v", v, v.Pickable(), w)
		}
	}
}

// TestOfferSuper covers the super kind (2026-07-15, spec invariant 6):
// the Альфа monthly барабан ranks like a regular (unlike special), but is
// granted, not chosen — no slot, no collision, not a comparison candidate.
func TestOfferSuper(t *testing.T) {
	// Ranks, and outranks a lower regular on ANOTHER client in the same
	// category/currency. Same-client pairs no longer compete — the барабан
	// pays together with that client's own pick, so they merge into one
	// answer (amendment 2026-07-31, TestRankActiveSelectionsStacksSuper).
	res := RankActiveSelections(Date(2026, time.July, 15), []LookupEntry{
		{ClientID: clientOzon, BankName: "Ozon Банк", Percent: pct("7"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026},
		{ClientID: clientAlfa, BankName: "Альфа-Банк", Percent: pct("15"), CurrencyKind: CurrencyRub, Kind: OfferSuper, Period: july2026},
	})
	if len(res.Ranked) != 2 {
		t.Fatalf("super must rank: got Ranked=%d, want 2", len(res.Ranked))
	}
	if res.Ranked[0].Kind != OfferSuper || !res.Ranked[0].Percent.Equal(decimal.RequireFromString("15")) {
		t.Errorf("super 15%% must rank above the regular 7%%, got %s %v", res.Ranked[0].Kind, res.Ranked[0].Percent)
	}

	// No collision: neither as a candidate nor as an existing selection.
	superCand := CandidateSelection{ClientID: clientOzon, CanonicalCategoryID: catID(supermarketsID), Period: july2026, Kind: OfferSuper}
	if got := DetectCollisions(superCand, []ActiveSelection{alfaSupermarkets()}); len(got) != 0 {
		t.Errorf("super candidate must raise no collision, got %d", len(got))
	}
	regCand := CandidateSelection{ClientID: clientOzon, CanonicalCategoryID: catID(supermarketsID), Period: july2026, Kind: OfferRegular}
	grantedSuper := alfaSupermarkets()
	grantedSuper.Kind = OfferSuper
	if got := DetectCollisions(regCand, []ActiveSelection{grantedSuper}); len(got) != 0 {
		t.Errorf("a regular must not collide against a granted super, got %d", len(got))
	}

	// No slot: a super selection is allowed even at the regular cap.
	if err := ValidateSelection(SelectionCheck{
		Period: july2026, SelectedAt: Date(2026, time.July, 10), OfferKind: OfferSuper,
		MaxCategories: maxCats(3), RegularSelectedCount: 3,
	}); err != nil {
		t.Errorf("super consumes no slot even at the regular cap, got %v", err)
	}

	// Not a menu alternative: a super candidate has no comparisons.
	if got := ComparableOffers(OfferView{OfferID: 1, Kind: OfferSuper, CurrencyKind: CurrencyRub}, nil); got != nil {
		t.Errorf("super candidate has no comparisons, got %v", got)
	}
}

// TestOfferSpecialRanks is the regression guard for the 2026-07-27
// report: Озон такси 5% (regular, selected) was answered as «лучшая карта»
// while an Альфа 7% special sat below under «вне рейтинга». Specials now
// rank by percent — but stay granted, not chosen (no slot, no collision, no
// comparisons), so the UI marks them instead of the ranking hiding them.
func TestOfferSpecialRanks(t *testing.T) {
	res := RankActiveSelections(Date(2026, time.July, 15), []LookupEntry{
		{ClientID: clientOzon, BankName: "Ozon Банк", RawTitle: "Такси", Percent: pct("5"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026},
		{ClientID: clientAlfa, BankName: "Альфа-Банк", RawTitle: "Барабан суперкэшбека", Percent: pct("7"), CurrencyKind: CurrencyRub, Kind: OfferSpecial, Period: july2026},
	})
	if len(res.Ranked) != 2 {
		t.Fatalf("special must rank: got Ranked=%d, want 2", len(res.Ranked))
	}
	if res.Ranked[0].BankName != "Альфа-Банк" || res.Ranked[0].Kind != OfferSpecial {
		t.Errorf("special 7%% must rank above the regular 5%%, got %s/%s", res.Ranked[0].BankName, res.Ranked[0].Kind)
	}

	// Currency segregation still wins over percent (invariant 5): a 100%
	// points special never outranks a rub row.
	mixed := RankActiveSelections(Date(2026, time.July, 15), []LookupEntry{
		{ClientID: 4, BankName: "Яндекс Пэй", Percent: pct("100"), CurrencyKind: CurrencyPoints, Kind: OfferSpecial, Period: july2026},
		{ClientID: clientOzon, BankName: "Ozon Банк", Percent: pct("1"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026},
	})
	if mixed.Ranked[0].CurrencyKind != CurrencyRub {
		t.Errorf("rub group still leads a points special (invariant 5), got %s first", mixed.Ranked[0].CurrencyKind)
	}

	// Still granted, not chosen: no slot, no collision, no comparisons.
	if err := ValidateSelection(SelectionCheck{
		Period: july2026, SelectedAt: Date(2026, time.July, 10), OfferKind: OfferSpecial,
		MaxCategories: maxCats(3), RegularSelectedCount: 3,
	}); err != nil {
		t.Errorf("special consumes no slot even at the regular cap, got %v", err)
	}
	specCand := CandidateSelection{ClientID: clientOzon, CanonicalCategoryID: catID(supermarketsID), Period: july2026, Kind: OfferSpecial}
	if got := DetectCollisions(specCand, []ActiveSelection{alfaSupermarkets()}); len(got) != 0 {
		t.Errorf("special candidate must raise no collision, got %d", len(got))
	}
}

func TestNormalizeTitle(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Продукты", "продукты"},
		{"  Продукты  ", "продукты"},
		{"Кафе  и   Рестораны", "кафе и рестораны"},
		{"ВСЁ ДЛЯ ДОМА", "все для дома"},
		{"Fast Food", "fаsт fооd"}, // a/o/t fold to Cyrillic homoglyphs
		{"Такси\tи каршеринг", "такси и каршеринг"},
		// Альфа sends «й»/«ё» NFD-decomposed (base letter + combining mark).
		{"Чай и кофе", "чай и кофе"},
		{"Вёрный", "верный"},
		// Real Альфа titles mix pixel-identical Latin letters into Cyrillic
		// words; expected values below are pure Cyrillic.
		{"Кафе и pестораны", "кафе и рестораны"},
		{"Цвeты", "цветы"},
		// Genuinely-Latin titles fold too — consistently on both comparison
		// sides, so they keep matching each other.
		{"Duty Free", "duту frее"},
		// Uppercase-only homoglyphs: the Latin letter is lower-cased before
		// folding, so the fold set must cover т/к/м/н/в too. Escapes are
		// explicit because the whole point is a character that renders
		// identically to its Cyrillic twin. «T-Страхование» with a Latin T
		// is what the screenshot recognizer actually returned (2026-07-27).
		{"T-Страхование", "т-страхование"}, // Latin T
		{"Kаршеринг", "каршеринг"},         // Latin K
		{"Мосэнерго", "мосэнерго"},         // Cyrillic М — control case
		{"Mосэнерго", "мосэнерго"},         // Latin M
		{"Hоутбуки", "ноутбуки"},           // Latin H
		{"Bсе покупки", "все покупки"},     // Latin B
	}
	for _, tt := range tests {
		if got := NormalizeTitle(tt.in); got != tt.want {
			t.Errorf("NormalizeTitle(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestSuggestCanonical covers the S1 alias pre-suggestion: Озон «Продукты»
// maps to supermarkets; unknown titles report no match so the UI can offer
// creating a new alias inline.
func TestSuggestCanonical(t *testing.T) {
	aliases := []Alias{
		{CanonicalCategoryID: supermarketsID, RawTitle: "Продукты"},
		{CanonicalCategoryID: 20, RawTitle: "Кафе и рестораны"},
	}

	tests := []struct {
		name   string
		raw    string
		wantID int64
		wantOK bool
	}{
		{"exact match", "Продукты", supermarketsID, true},
		{"case/space-insensitive match", "  ПРОДУКТЫ ", supermarketsID, true},
		{"collapsed whitespace match", "Кафе  и  рестораны", 20, true},
		{"unknown title → no suggestion", "Аптеки", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, ok := SuggestCanonical(tt.raw, aliases)
			if id != tt.wantID || ok != tt.wantOK {
				t.Errorf("SuggestCanonical(%q) = (%d, %v), want (%d, %v)", tt.raw, id, ok, tt.wantID, tt.wantOK)
			}
		})
	}
}

// TestRankActiveSelectionsWithFriends covers the friends-sharing merge
// (FR-S4): friend entries rank by percent alongside own ones, and on equal
// percent the own card wins — the app never sends the user to a friend for
// nothing (friends-sharing invariant 7).
func TestRankActiveSelectionsWithFriends(t *testing.T) {
	entries := []LookupEntry{
		{ClientID: 1, BankName: "ВТБ", Percent: pct("5"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026},
		{ClientID: 2, BankName: "Альфа-Банк", Percent: pct("7"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026, FriendName: "Стас", FriendUsername: "stas"},
		{ClientID: 3, BankName: "Ozon Банк", Percent: pct("5"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026, FriendName: "Стас", FriendUsername: "stas"},
	}

	got := RankActiveSelections(Date(2026, time.July, 15), entries)
	if len(got.Ranked) != 3 {
		t.Fatalf("Ranked has %d entries, want 3", len(got.Ranked))
	}
	// The friend's 7% beats the own 5% — a better answer is never buried.
	if got.Ranked[0].FriendName != "Стас" || got.Ranked[0].BankName != "Альфа-Банк" {
		t.Errorf("Ranked[0] = %s/%q, want the friend's 7%% Альфа-Банк first", got.Ranked[0].BankName, got.Ranked[0].FriendName)
	}
	// 5% tie: own ВТБ before the friend's Ozon Банк, even though «Ozon Банк»
	// sorts before «ВТБ» by name — own-first outranks the bank-name order.
	if got.Ranked[1].FriendName != "" || got.Ranked[1].BankName != "ВТБ" {
		t.Errorf("Ranked[1] = %s/%q, want the own 5%% card on the tie", got.Ranked[1].BankName, got.Ranked[1].FriendName)
	}
	if got.Ranked[2].FriendName != "Стас" {
		t.Errorf("Ranked[2].FriendName = %q, want the friend's 5%% card last", got.Ranked[2].FriendName)
	}
}

// TestSplitFeedWinner covers the feed's friend rule (redesign 2026-08-06):
// a friend enters a category row only by winning the ranking or filling a
// hole, and the own winner survives alongside so the row can fall back when
// friends are hidden or the share is revoked.
func TestSplitFeedWinner(t *testing.T) {
	on := Date(2026, time.July, 15)
	own5 := LookupEntry{ClientID: 1, BankName: "ВТБ", Percent: pct("5"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026}
	own7pts := LookupEntry{ClientID: 4, BankName: "Яндекс Пэй", Percent: pct("7"), CurrencyKind: CurrencyPoints, Kind: OfferRegular, Period: july2026}
	friend10 := LookupEntry{ClientID: 2, BankName: "Т-Банк", Percent: pct("10"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026, FriendName: "Кирилл", FriendUsername: "kirill"}
	friend5 := LookupEntry{ClientID: 3, BankName: "Альфа-Банк", Percent: pct("5"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026, FriendName: "Кирилл", FriendUsername: "kirill"}
	friend9pts := LookupEntry{ClientID: 5, BankName: "Яндекс Пэй", Percent: pct("9"), CurrencyKind: CurrencyPoints, Kind: OfferRegular, Period: july2026, FriendName: "Стас", FriendUsername: "stas"}

	cases := []struct {
		name       string
		entries    []LookupEntry
		wantOwn    string // BankName; "" = nil
		wantFriend string // BankName; "" = nil
	}{
		{"own only", []LookupEntry{own5}, "ВТБ", ""},
		{"friend wins same currency, own retained", []LookupEntry{own5, friend10}, "ВТБ", "Т-Банк"},
		{"tie goes to own, friend hidden", []LookupEntry{own5, friend5}, "ВТБ", ""},
		{"friend fills a hole", []LookupEntry{friend10}, "", "Т-Банк"},
		{"friend points never beat own rubles", []LookupEntry{own5, friend9pts}, "ВТБ", ""},
		{"friend rubles rank above own points by position", []LookupEntry{own7pts, friend5}, "Яндекс Пэй", "Альфа-Банк"},
		{"empty", nil, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			own, friend := SplitFeedWinner(RankActiveSelections(on, tc.entries).Ranked)
			gotOwn, gotFriend := "", ""
			if own != nil {
				gotOwn = own.BankName
			}
			if friend != nil {
				gotFriend = friend.BankName
			}
			if gotOwn != tc.wantOwn || gotFriend != tc.wantFriend {
				t.Fatalf("SplitFeedWinner: own=%q friend=%q, want own=%q friend=%q", gotOwn, gotFriend, tc.wantOwn, tc.wantFriend)
			}
		})
	}
}

// TestPartnerStatus covers the партнёрки v2 lifecycle chip: «Завершить» is
// a dated event that wins over the calendar; the validity bounds say the
// rest; nil bounds mean an open offer.
func TestPartnerStatus(t *testing.T) {
	now := Date(2026, time.August, 6)
	from := Date(2026, time.August, 1)
	to := Date(2026, time.August, 31)
	past := Date(2026, time.July, 31)
	future := Date(2026, time.September, 1)
	ended := Date(2026, time.August, 3)
	cases := []struct {
		name              string
		from, to, endedAt *time.Time
		want              string
	}{
		{"open-ended active", nil, nil, nil, "active"},
		{"inside the window", &from, &to, nil, "active"},
		{"future start", &future, nil, nil, "scheduled"},
		{"past end", nil, &past, nil, "expired"},
		{"ended wins over active", &from, &to, &ended, "ended"},
		{"ended wins over expired", nil, &past, &ended, "ended"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := PartnerStatus(now, tc.from, tc.to, tc.endedAt); got != tc.want {
				t.Fatalf("PartnerStatus = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestRankWithPartner pins the партнёрки v2 ranking rules: invariant 5 keeps
// a points партнёрка below every ruble row regardless of percent; a partner
// entry never merges into stackSupers; unknown currency ranks last; and a
// partner entry is never a friend's (the sharing seam never reads partner
// tables — the zero FriendName here is what the serializer relies on).
func TestRankWithPartner(t *testing.T) {
	on := Date(2026, time.August, 6)
	openPeriod := PartnerPeriod(nil, nil)
	ownRub := LookupEntry{ClientID: 1, BankName: "Альфа-Банк", Percent: pct("7"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: august2026}
	drum := LookupEntry{ClientID: 1, BankName: "Альфа-Банк", Percent: pct("7"), CurrencyKind: CurrencyRub, Kind: OfferSuper, Period: august2026}
	partnerPts := LookupEntry{PartnerID: 5, RawTitle: "Яндекс Лавка", BankName: "Яндекс Пэй", Percent: pct("10"), CurrencyKind: CurrencyPoints, Kind: OfferPartner, Period: openPeriod, PartnerScope: PartnerScopeMerchant}
	partnerUnknown := LookupEntry{PartnerID: 6, RawTitle: "Акция", BankName: "Газпромбанк", Percent: pct("25"), CurrencyKind: CurrencyUnknown, Kind: OfferPartner, Period: openPeriod}

	got := RankActiveSelections(on, []LookupEntry{partnerUnknown, partnerPts, ownRub, drum}).Ranked
	if len(got) != 3 {
		t.Fatalf("Ranked has %d entries, want 3 (барабан merged into the pick, partners intact)", len(got))
	}
	// The stacked 14% rub row first — the 10% points партнёрка must not
	// outrank it by number (invariant 5), and the барабан must not have
	// merged into the partner entry.
	if got[0].Kind != OfferRegular || got[0].Percent.String() != "14" {
		t.Fatalf("Ranked[0] = %s %s%%, want the stacked 14%% rub pick", got[0].Kind, got[0].Percent)
	}
	if got[1].PartnerID != 5 || got[1].StackedSuper != nil {
		t.Fatalf("Ranked[1] = %+v, want the points партнёрка, unstacked", got[1])
	}
	if got[2].PartnerID != 6 {
		t.Fatalf("Ranked[2] = %+v, want the unknown-currency партнёрка last", got[2])
	}
	for _, e := range got {
		if e.PartnerID != 0 && e.FriendName != "" {
			t.Fatalf("partner entry carries FriendName %q — partner offers are never shared", e.FriendName)
		}
	}
}

// TestFriendShareWindow covers friends-sharing invariant 8: a granted
// friend reads periods overlapping [today .. the end of next month] — the
// current picture plus the next-month coordination window, never history.
func TestFriendShareWindow(t *testing.T) {
	cases := []struct {
		name      string
		now       time.Time
		wantStart time.Time
		wantEnd   time.Time
	}{
		{"mid-month", Date(2026, time.July, 15), Date(2026, time.July, 15), Date(2026, time.August, 31)},
		{"year boundary", Date(2026, time.December, 31), Date(2026, time.December, 31), Date(2027, time.January, 31)},
		{"into a leap February", Date(2028, time.January, 1), Date(2028, time.January, 1), Date(2028, time.February, 29)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FriendShareWindow(tc.now)
			if !got.Start.Equal(tc.wantStart) || !got.End.Equal(tc.wantEnd) {
				t.Fatalf("FriendShareWindow(%s) = [%s .. %s], want [%s .. %s]",
					tc.now.Format("2006-01-02"), got.Start.Format("2006-01-02"), got.End.Format("2006-01-02"),
					tc.wantStart.Format("2006-01-02"), tc.wantEnd.Format("2006-01-02"))
			}
		})
	}
	// The window must never reach into the past: a period that ended
	// yesterday is history.
	w := FriendShareWindow(Date(2026, time.August, 1))
	if w.Overlaps(DateRange{Start: Date(2026, time.July, 1), End: Date(2026, time.July, 31)}) {
		t.Fatal("window overlaps last month")
	}
}

// TestPendingMenu covers what CB-09.b marks (owner 2026-08-27): the period a
// bank client still has to fill — today's, or the next one once the bank has
// opened its selection.
func TestPendingMenu(t *testing.T) {
	const alfaOpens = int32(25)
	opens := func(d int32) *int32 { return &d }
	filled := func(r DateRange) PeriodFill { return PeriodFill{Range: r, Offers: 4} }
	empty := func(r DateRange) PeriodFill { return PeriodFill{Range: r, Offers: 0} }
	august := DateRange{Start: Date(2026, time.August, 1), End: Date(2026, time.August, 31)}
	september := DateRange{Start: Date(2026, time.September, 1), End: Date(2026, time.September, 30)}

	tests := []struct {
		name       string
		now        time.Time
		periodType PeriodType
		opensDay   *int32
		filled     []PeriodFill
		want       *DateRange
	}{
		{
			name: "nothing recorded → today's period is pending",
			now:  Date(2026, time.August, 10), periodType: PeriodCalendarMonth, opensDay: opens(alfaOpens),
			want: &august,
		},
		{
			name: "period exists but holds no menu rows → still pending (owner: «начал и бросил»)",
			now:  Date(2026, time.August, 10), periodType: PeriodCalendarMonth, opensDay: opens(alfaOpens),
			filled: []PeriodFill{empty(august)}, want: &august,
		},
		{
			name: "current filled, window not open yet → nothing pending",
			now:  Date(2026, time.August, 10), periodType: PeriodCalendarMonth, opensDay: opens(alfaOpens),
			filled: []PeriodFill{filled(august)}, want: nil,
		},
		{
			name: "current filled, window open, next missing → next is pending",
			now:  Date(2026, time.August, 25), periodType: PeriodCalendarMonth, opensDay: opens(alfaOpens),
			filled: []PeriodFill{filled(august)}, want: &september,
		},
		{
			name: "current filled, window open, next empty → next is pending",
			now:  Date(2026, time.August, 27), periodType: PeriodCalendarMonth, opensDay: opens(alfaOpens),
			filled: []PeriodFill{filled(august), empty(september)}, want: &september,
		},
		{
			name: "both filled → nothing pending",
			now:  Date(2026, time.August, 27), periodType: PeriodCalendarMonth, opensDay: opens(alfaOpens),
			filled: []PeriodFill{filled(august), filled(september)}, want: nil,
		},
		{
			name: "unknown opens-day (Газпромбанк) → the next period is never claimed to be open",
			now:  Date(2026, time.August, 31), periodType: PeriodCalendarMonth, opensDay: nil,
			filled: []PeriodFill{filled(august)}, want: nil,
		},
		{
			name: "current month unfilled outranks the next-month window",
			now:  Date(2026, time.August, 27), periodType: PeriodCalendarMonth, opensDay: opens(alfaOpens),
			filled: []PeriodFill{filled(september)}, want: &august,
		},
		{
			name: "quarter (МКБ): the window opens in the quarter's LAST month, not every month",
			now:  Date(2026, time.August, 27), periodType: PeriodQuarter, opensDay: opens(alfaOpens),
			filled: []PeriodFill{filled(DateRange{Start: Date(2026, time.July, 1), End: Date(2026, time.September, 30)})},
			want:   nil,
		},
		{
			name: "quarter: in the last month past the opens-day the next quarter is pending",
			now:  Date(2026, time.September, 26), periodType: PeriodQuarter, opensDay: opens(alfaOpens),
			filled: []PeriodFill{filled(DateRange{Start: Date(2026, time.July, 1), End: Date(2026, time.September, 30)})},
			want:   &DateRange{Start: Date(2026, time.October, 1), End: Date(2026, time.December, 31)},
		},
		{
			name: "a shifted bank period covering today counts as recorded (Ozon расчётный период)",
			now:  Date(2026, time.August, 10), periodType: PeriodCalendarMonth, opensDay: opens(alfaOpens),
			filled: []PeriodFill{filled(DateRange{Start: Date(2026, time.July, 20), End: Date(2026, time.August, 19)})},
			want:   nil,
		},
		{
			name: "rolling/week programs have no calendar window → never marked",
			now:  Date(2026, time.August, 27), periodType: PeriodRolling, opensDay: opens(alfaOpens),
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := PendingMenu(tt.now, tt.periodType, tt.opensDay, tt.filled)
			switch {
			case tt.want == nil && got != nil:
				t.Fatalf("PendingMenu() = %s…%s, want nothing pending",
					got.Start.Format("2006-01-02"), got.End.Format("2006-01-02"))
			case tt.want != nil && got == nil:
				t.Fatalf("PendingMenu() = nil, want %s…%s",
					tt.want.Start.Format("2006-01-02"), tt.want.End.Format("2006-01-02"))
			case tt.want != nil && (!got.Start.Equal(tt.want.Start) || !got.End.Equal(tt.want.End)):
				t.Fatalf("PendingMenu() = %s…%s, want %s…%s",
					got.Start.Format("2006-01-02"), got.End.Format("2006-01-02"),
					tt.want.Start.Format("2006-01-02"), tt.want.End.Format("2006-01-02"))
			}
		})
	}
}

func TestNormalizeEmoji(t *testing.T) {
	ok := []struct{ in, want string }{
		{"☕", "☕"},       // single BMP pictograph
		{"🍕", "🍕"},       // astral plane
		{" 🛒 ", "🛒"},     // surrounding space is trimmed
		{"❤️", "❤️"},     // pictograph + variation selector
		{"👩🏽‍🚀", "👩🏽‍🚀"}, // ZWJ sequence with a skin-tone modifier
		{"🇷🇺", "🇷🇺"},     // two regional indicators = one flag
		{"1️⃣", "1️⃣"},   // keycap: a digit is allowed only under U+20E3
	}
	for _, c := range ok {
		got, err := NormalizeEmoji(c.in)
		if err != nil {
			t.Errorf("NormalizeEmoji(%q) = error %v, want %q", c.in, err, c.want)
			continue
		}
		if got != c.want {
			t.Errorf("NormalizeEmoji(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	bad := []string{
		"123",    // the reported case: digits are not an icon
		"1",      // a bare digit, without the keycap that would license it
		"abc",    // latin
		"Кофе",   // cyrillic
		"+",      // math symbol, not a pictograph
		".",      // punctuation
		"☕☕",     // two emoji: the field holds one
		"☕x",     // a pictograph does not license the rest of the string
		"🏻",      // a skin-tone modifier alone is not an emoji
		"\u200d", // ZWJ alone
		"   ",    // whitespace only — the caller clears the emoji instead
	}
	for _, in := range bad {
		if got, err := NormalizeEmoji(in); err == nil {
			t.Errorf("NormalizeEmoji(%q) = %q, want ErrInvalidEmoji", in, got)
		}
	}
}

// Half past midnight in Moscow on the 1st: the new month has begun, though
// the same instant is still the 31st in UTC.
func TestMoscowDateOpensTheMonth(t *testing.T) {
	at := time.Date(2026, 12, 31, 21, 30, 0, 0, time.UTC)
	january := DateRange{Start: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), End: time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)}
	if january.Contains(at) || !january.Contains(at.In(moscow)) {
		t.Fatalf("UTC %v, Moscow %v — want only the latter in January", january.Contains(at), january.Contains(at.In(moscow)))
	}
	if _, offset := (&Service{}).today().Zone(); offset != 3*60*60 {
		t.Fatalf("today's offset = %d, want Moscow's", offset)
	}
}

// Equal percent in one currency: the viewer's own card, then another
// держатель's, then a friend's, whatever the banks are called.
func TestEqualPercentPrefersOwnCard(t *testing.T) {
	entry := func(bank, holder, friend, pctStr string, cur CurrencyKind) LookupEntry {
		return LookupEntry{
			BankName: bank, RawTitle: bank, HolderLabel: holder, ClientLabel: bank + holder, FriendName: friend,
			Percent: pct(pctStr), CurrencyKind: cur, Kind: OfferRegular, Period: july2026,
		}
	}
	entries := []LookupEntry{
		entry("А", "", "Катя", "5", CurrencyRub),
		entry("Я", "", "", "5", CurrencyPoints),
		entry("Б", "Мама", "", "5", CurrencyRub),
		entry("Т", "", "", "5", CurrencyRub),
		entry("В", "Мама", "", "7", CurrencyRub),
	}
	want := []string{"В", "Т", "Б", "А", "Я"}
	check := func(name string, got []string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}

	var ranked, available, chain []string
	for _, e := range RankActiveSelections(july2026.Start, entries).Ranked {
		ranked = append(ranked, e.BankName)
	}
	check("RankActiveSelections()", ranked)

	var rows []AvailableEntry
	for _, e := range entries {
		rows = append(rows, AvailableEntry{Entry: e, Verdict: AvailFree})
	}
	for _, a := range RankAvailable(rows) {
		available = append(available, a.Entry.BankName)
	}
	check("RankAvailable()", available)

	// Each code of a shop brings one row, so only the merge can order them.
	codes := make([]ChainCode, len(entries))
	for i := range codes {
		codes[i].MCC = int16(5000 + i)
	}
	board, err := chainBoard(codes, nil, func(code int16) (MCCBoard, error) {
		return MCCBoard{Ranked: []LookupEntry{entries[code-5000]}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range board.Ranked {
		chain = append(chain, e.Entry.BankName)
	}
	check("chainBoard()", chain)
}

func TestPurchaseCeilings(t *testing.T) {
	ceiling := func(amount string, over CeilingOver, allPurchasesOnly bool) *PurchaseCeiling {
		return &PurchaseCeiling{Amount: decimal.RequireFromString(amount), Over: over, AllPurchasesOnly: allPurchasesOnly}
	}
	const basic, premium, flat, small, lifted = int64(1), int64(2), int64(3), int64(4), int64(5)
	ceilings := NewPurchaseCeilings([]TierCeiling{
		{premium, "Разный", ceiling("500000", CeilingExcess, false)},
		{basic, "Разный", ceiling("100000", CeilingExcess, false)},
		{flat, "Единый", ceiling("1000000", CeilingWhole, false)},
		{small, "Базовый", ceiling("15000", CeilingUnstated, true)},
		{lifted, "Базовый", nil},
	})
	tier := func(id int64) *int64 { return &id }
	cases := []struct {
		name         string
		e            LookupEntry
		tier         *int64
		allPurchases bool
		want         string // "" = none
		ordinary     bool
	}{
		{"own tariff", LookupEntry{BankName: "Разный"}, tier(premium), false, "500000", false},
		{"own ordinary tariff is known, not assumed", LookupEntry{BankName: "Разный"}, tier(basic), false, "100000", false},
		{"no tariff set", LookupEntry{BankName: "Разный"}, nil, false, "100000", true},
		{"one ceiling for all tariffs", LookupEntry{BankName: "Единый"}, nil, false, "1000000", false},
		{"a friend's tariff is not consulted", LookupEntry{BankName: "Разный", FriendName: "Катя"}, tier(premium), false, "100000", true},
		{"picked category is exempt", LookupEntry{BankName: "Базовый"}, tier(small), false, "", false},
		{"rate on all purchases", LookupEntry{BankName: "Базовый"}, tier(small), true, "15000", false},
		{"tariff without a ceiling", LookupEntry{BankName: "Базовый"}, tier(lifted), true, "", false},
		{"bank without a ceiling", LookupEntry{BankName: "Другой"}, tier(99), true, "", false},
	}
	for _, c := range cases {
		got := ceilings.For(c.e, c.tier, c.allPurchases)
		switch {
		case c.want == "" && got != nil:
			t.Errorf("%s: ceiling %s, want none", c.name, got.Amount)
		case c.want != "" && got == nil:
			t.Errorf("%s: no ceiling, want %s", c.name, c.want)
		case got != nil && (got.Amount.String() != c.want || got.Ordinary != c.ordinary):
			t.Errorf("%s: %s, ordinary %v; want %s, %v", c.name, got.Amount, got.Ordinary, c.want, c.ordinary)
		}
	}
}

func TestBankRounding(t *testing.T) {
	const ordinary, private = int64(1), int64(2)
	const transport, transportCodes, food = int64(10), int64(11), int64(12)
	bank := BankRounding{
		Step: 100, Reward: RewardDown, ExactTiers: []int64{private},
		ExactCategories: []int64{transport, transportCodes}, ExactCodesOf: []int64{transportCodes},
	}
	tier := func(id int64) *int64 { return &id }
	cases := []struct {
		name    string
		e       LookupEntry
		tier    *int64
		matched int64
		step    int32
		reward  RewardRounding
	}{
		{"ordinary category", LookupEntry{BankCategoryID: food}, tier(ordinary), food, 100, RewardDown},
		{"no tariff set", LookupEntry{BankCategoryID: food}, nil, food, 100, RewardDown},
		{"exact tariff", LookupEntry{BankCategoryID: food}, tier(private), food, 0, RewardDown},
		{"a friend's tariff is not consulted", LookupEntry{BankCategoryID: food, FriendName: "Катя"}, tier(private), food, 100, RewardDown},
		{"exact category", LookupEntry{BankCategoryID: transport}, nil, transport, 0, RewardDown},
		{"its code paid by another rate", LookupEntry{BankCategoryID: food}, nil, transport, 100, RewardDown},
		{"codes exact under any rate", LookupEntry{BankCategoryID: food}, nil, transportCodes, 0, RewardDown},
		{"партнёрка", LookupEntry{Kind: OfferPartner}, nil, food, 0, ""},
	}
	for _, c := range cases {
		step, reward := bank.For(c.e, c.tier, map[int64]bool{c.matched: true})
		if step != c.step || reward != c.reward {
			t.Errorf("%s: step %d, reward %q; want %d, %q", c.name, step, reward, c.step, c.reward)
		}
	}
	if step, reward := (BankRounding{}).For(LookupEntry{}, nil, nil); step != 0 || reward != "" {
		t.Errorf("a bank without a rule: step %d, reward %q", step, reward)
	}
}

func TestMatchBankCategories(t *testing.T) {
	id := func(n int64) *int64 { return &n }
	canonical := []CategoryTitle{{ID: 1, Title: "Супермаркеты"}, {ID: 2, Title: "Такси"}, {ID: 3, Title: "Транспорт"}, {ID: 4, Title: "Кафе и рестораны"}, {ID: 5, Title: "АЗС"}, {ID: 6, Title: "Животные"}}
	categories := []CategoryTitle{
		{ID: 10, Title: "Продукты", CanonicalID: id(1)},
		{ID: 11, Title: "Супермаркеты", CanonicalID: id(1)},
		{ID: 12, Title: "Все супермаркеты", CanonicalID: id(1)},
		{ID: 13, Title: "Такси", CanonicalID: id(2)},
		{ID: 14, Title: "Такси и каршеринг", CanonicalID: id(3)},
		{ID: 15, Title: "Метро", CanonicalID: id(3)},
		{ID: 16, Title: "Пятёрочка"},
		{ID: 17, Title: "Рестораны", CanonicalID: id(4)},
		{ID: 18, Title: "Яндекс+АЗС", CanonicalID: id(5)},
		{ID: 19, Title: "Топливо и АЗС", CanonicalID: id(5)},
		{ID: 20, Title: "Заправки", CanonicalID: id(5)},
		{ID: 21, Title: "Яндекс Заправки"},
		{ID: 22, Title: "Зоотовары", CanonicalID: id(6)},
		{ID: 23, Title: "Питомцы", CanonicalID: id(6)},
		{ID: 24, Title: "Продуктовые магазины", CanonicalID: id(1)},
		{ID: 25, Title: "ВТБ Афиша"},
		{ID: 26, Title: "Альфа-Заправки"},
	}
	aliases := []CategoryTitle{{Title: "Еда вне дома", CanonicalID: id(4)}, {Title: "Топливо", CanonicalID: id(5)}}

	for _, c := range []struct {
		name, query  string
		ids, widened []int64
	}{
		{"own titles before the ones the canonical brought", "супермаркеты", []int64{11, 12, 10, 24}, nil},
		{"a bank's word brings the rest of its canonical", "продукты", []int64{10, 11, 12, 24}, []int64{1}},
		{"no widening while a canonical title matches", "такси", []int64{13, 14}, nil},
		{"a word not typed to the end", "продук", []int64{10, 24, 11, 12}, []int64{1}},
		{"an alias widens too", "еда вне дома", []int64{17}, []int64{4}},
		{"an alias named in part does not", "еда вне", nil, nil},
		{"an alias next to a longer title", "топливо", []int64{19, 18, 20}, []int64{5}},
		{"a title named in full next to a brand's", "заправки", []int64{20, 21, 26, 18, 19}, []int64{5}},
		{"another word for the canonical", "зоотовары", []int64{22, 23}, []int64{6}},
		{"a brand in a longer title", "яндекс", []int64{18, 21}, nil},
		{"a brand in titles with no canonical", "втб", []int64{25}, nil},
		{"a brand before a hyphen", "альфа", []int64{26}, nil},
		{"a brand in no title", "ozon", nil, nil},
		{"a common word in a longer title", "магазины", []int64{24}, nil},
		{"without a canonical, by its own title", "пятерочка", []int64{16}, nil},
		{"every word, in any order", "рестораны кафе", []int64{17}, nil},
		{"one word that fits nowhere", "супермаркеты ночью", nil, nil},
		{"Latin letters that look Cyrillic", "тaкcи", []int64{13, 14}, nil},
		{"nothing typed", "  ", nil, nil},
	} {
		ids, widened := MatchBankCategories(c.query, categories, canonical, aliases)
		if !slices.Equal(ids, c.ids) || !slices.Equal(widened, c.widened) {
			t.Errorf("%s: %q = %v widened %v, want %v widened %v", c.name, c.query, ids, widened, c.ids, c.widened)
		}
	}
}

// A барабан and a pick with different minimums pay for different purchases:
// 14% would be true of neither.
func TestRankActiveSelectionsKeepsDifferentMinimumsApart(t *testing.T) {
	rank := func(pickMin, superMin *decimal.Decimal) []LookupEntry {
		return RankActiveSelections(Date(2026, time.July, 15), []LookupEntry{
			{ClientID: clientAlfa, BankName: "Альфа-Банк", Percent: pct("7"), CurrencyKind: CurrencyRub, Kind: OfferRegular, Period: july2026, MinAmount: pickMin},
			{ClientID: clientAlfa, BankName: "Альфа-Банк", Percent: pct("7"), CurrencyKind: CurrencyRub, Kind: OfferSuper, Period: july2026, MinAmount: superMin},
		}).Ranked
	}
	if got := rank(pct("1000"), nil); len(got) != 2 {
		t.Errorf("a minimum on the pick only: %d rows, want 2", len(got))
	}
	if got := rank(nil, pct("1000")); len(got) != 2 {
		t.Errorf("a minimum on the барабан only: %d rows, want 2", len(got))
	}
	if got := rank(pct("1000"), pct("1000.00")); len(got) != 1 || got[0].MinAmount == nil {
		t.Errorf("one minimum for both: %+v, want one row that keeps it", got)
	}
}
