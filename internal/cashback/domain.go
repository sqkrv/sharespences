// Package cashback implements the КБ (cashback) module: recording offer
// menus and selections per bank client (a person's relationship with one
// bank — all of the client's cards share the selection), the constraint
// helper, and the category-level lookup. Domain rules follow
// docs/specs/cashback.md; invariant numbers in comments
// refer to its "Invariants" section.
package cashback

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"
	"golang.org/x/text/unicode/norm"
)

// CurrencyKind is the currency a program pays КБ in. Helper comparisons and
// lookup ranking never cross currency kinds (invariant 5).
type CurrencyKind string

const (
	CurrencyRub    CurrencyKind = "rub"
	CurrencyPoints CurrencyKind = "points"
	// CurrencyUnknown marks a rate whose currency nobody stated: a bank with
	// no program, a партнёрка entered without one. Never compared with
	// anything; listed as its own last group in lookups.
	CurrencyUnknown CurrencyKind = "unknown"
)

// OfferKind separates three shapes of menu row (spec invariant 6):
//
//   - regular — a chosen menu category: consumes a tier slot, collides
//     across clients, ranks in lookup.
//   - super   — a full-period STACKING bonus that is a genuine best-card
//     candidate (the Альфа monthly барабан суперкэшбека: +1 category, whole
//     period, stacks with the monthly pick). Ranks like a regular, но — like
//     special — is granted, not chosen: no slot, no collision warning
//     (2026-07-15).
//   - special — a time-boxed / non-stacking / channel bonus (Альфа-Пятница,
//     Яндекс колесо, timed flash): granted, not chosen — no slot, no
//     collision, never a comparison candidate, never offered in S3b. It DOES
//     rank in lookup/overview since the invariant-6 amendment (2026-07-27:
//     a 7% special must not hide below a 5% regular); the UI
//     marks it «спец» with the offer's raw title and a «проверь условие»
//     caveat, because its condition (пятница, только в сервисе) is not
//     modelled.
//
// «За все покупки» is an ORDINARY regular row (2026-07-09): it takes a
// slot and collides like any category; it merely pays only when no other
// selected category matches — a display concern (the «Остальное» fallback),
// not a kind.
type OfferKind string

const (
	OfferRegular OfferKind = "regular"
	OfferSuper   OfferKind = "super"
	OfferSpecial OfferKind = "special"
	// OfferPartner marks a partner_offer entry inside a ranking (партнёрки
	// v2, 2026-08-06). NOT a cashback_offer_kind enum label — partner offers
	// live in their own table; the kind exists so ranked lists can carry
	// them uniformly. Like special: never a slot, never a comparison
	// candidate, never stacked, never S3b; unlike special it has no
	// per-week condition — the scope (merchant/category) is the condition.
	OfferPartner OfferKind = "partner"
)

// PartnerScope mirrors partner_offer.scope_kind: where the offer applies.
// merchant — one магазин/сервис, matched by normalized name (the canonical
// category is an optional hint); category — the whole canonical category.
type PartnerScope string

const (
	PartnerScopeMerchant PartnerScope = "merchant"
	PartnerScopeCategory PartnerScope = "category"
)

// PartnerStatus derives the lifecycle chip: ended (by the user — a dated
// event, valid_to untouched) wins over the calendar; then scheduled /
// expired / active come from the validity bounds, nil = open.
func PartnerStatus(now time.Time, validFrom, validTo, endedAt *time.Time) string {
	switch {
	case endedAt != nil:
		return "ended"
	case validFrom != nil && dateOnly(now).Before(dateOnly(*validFrom)):
		return "scheduled"
	case validTo != nil && dateOnly(now).After(dateOnly(*validTo)):
		return "expired"
	default:
		return "active"
	}
}

// offerWindow is the span a month view judges партнёрки by. The view names a
// month by some date inside it, which is enough for menus — they cover whole
// months — while an offer starts and ends on any day. In the current month
// only today tells what works; any other month lists whatever runs in it.
func offerWindow(viewed, now time.Time) DateRange {
	if viewed.Year() == now.Year() && viewed.Month() == now.Month() {
		return DateRange{Start: dateOnly(now), End: dateOnly(now)}
	}
	first := Date(viewed.Year(), viewed.Month(), 1)
	return DateRange{Start: first, End: first.AddDate(0, 1, -1)}
}

// askedWindow is offerWindow for a question about one date: in the current
// month the date is taken as that day, another month is answered whole, as its
// feed is.
func askedWindow(onDate, now time.Time) DateRange {
	if onDate.Year() == now.Year() && onDate.Month() == now.Month() {
		return DateRange{Start: dateOnly(onDate), End: dateOnly(onDate)}
	}
	return offerWindow(onDate, now)
}

// PartnerPeriod turns the nullable validity bounds into the inclusive
// DateRange the rankers filter on; an open bound extends to the calendar's
// edge so «бессрочно» offers stay active on any lookup date.
func PartnerPeriod(validFrom, validTo *time.Time) DateRange {
	r := DateRange{Start: Date(1, time.January, 1), End: Date(9999, time.December, 31)}
	if validFrom != nil {
		r.Start = dateOnly(*validFrom)
	}
	if validTo != nil {
		r.End = dateOnly(*validTo)
	}
	return r
}

// PeriodType mirrors cashback_program.period_type.
type PeriodType string

const (
	PeriodCalendarMonth PeriodType = "calendar_month"
	PeriodQuarter       PeriodType = "quarter"
	PeriodWeek          PeriodType = "week"
	PeriodRolling       PeriodType = "rolling"
)

// SelectionMode mirrors cashback_program.selection_mode.
type SelectionMode string

const (
	SelectionAtomic      SelectionMode = "atomic"
	SelectionIncremental SelectionMode = "incremental"
)

// CapScope mirrors program_tier.cap_scope.
type CapScope string

const (
	CapTotal       CapScope = "total"
	CapPerCategory CapScope = "per_category"
	CapBoth        CapScope = "both"
)

var (
	// ErrInvalidPeriod — period range has End before Start.
	ErrInvalidPeriod = errors.New("конец периода раньше начала")
	// ErrPeriodOverlap — invariant 4: offer_period ranges for one bank client never overlap.
	ErrPeriodOverlap = errors.New("период пересекается с другим периодом этого банка")
	// ErrSlotsExhausted — invariant 1: selections per period ≤ tier.max_categories.
	ErrSlotsExhausted = errors.New("все слоты категорий по тарифу заняты")
	// ErrOutsidePeriod — invariant 2: selected_at date outside the offer's period.
	ErrOutsidePeriod = errors.New("дата выбора вне периода")
	// ErrAlreadySelected — an offer is selected at most once.
	ErrAlreadySelected = errors.New("категория уже выбрана")
)

// Date builds a calendar date (UTC midnight). Period bounds are dates, not
// instants; keep them constructed through this helper.
func Date(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// DateRange is an inclusive [Start, End] calendar-date range
// (МКБ quarter: 01.01–31.03; months: 01.07–31.07).
type DateRange struct {
	Start time.Time
	End   time.Time
}

// dateOnly truncates t to its calendar date in t's own location,
// re-anchored to UTC so all range math compares plain dates.
func dateOnly(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// moscow is where «today» is read when a caller names no date. Banks open and
// close their months on Moscow time, while a container runs in UTC, where
// yesterday lasts until 03:00. A fixed offset, because the
// image need not carry a zone database and Moscow has no daylight saving.
var moscow = time.FixedZone("MSK", 3*60*60)

// Valid reports whether Start ≤ End.
func (r DateRange) Valid() bool {
	return !dateOnly(r.End).Before(dateOnly(r.Start))
}

// Contains reports whether the calendar date of t (in t's own location)
// falls inside the range, boundaries inclusive.
func (r DateRange) Contains(t time.Time) bool {
	d := dateOnly(t)
	return !d.Before(dateOnly(r.Start)) && !d.After(dateOnly(r.End))
}

// FriendShareWindow bounds what a granted friend can read (friends-sharing
// invariant 8): periods overlapping [today .. the end of next month] — the
// current picture plus the next-month coordination window (menus are
// entered around the 25th), never history. Always computed from server
// time; a request's date can narrow the friend view, not widen it.
func FriendShareWindow(now time.Time) DateRange {
	endOfNext := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 2, -1)
	return DateRange{Start: dateOnly(now), End: endOfNext}
}

// Overlaps reports whether two inclusive ranges share at least one day.
// Overlap is computed on date ranges regardless of period kind, so a МКБ
// quarter collides with an Альфа-Банк month (S5).
func (r DateRange) Overlaps(o DateRange) bool {
	return !dateOnly(r.Start).After(dateOnly(o.End)) && !dateOnly(o.Start).After(dateOnly(r.End))
}

// ValidateNewPeriod enforces invariant 4 for a bank client's new
// offer_period against its existing period ranges.
func ValidateNewPeriod(candidate DateRange, existing []DateRange) error {
	if !candidate.Valid() {
		return ErrInvalidPeriod
	}
	for _, e := range existing {
		if candidate.Overlaps(e) {
			return ErrPeriodOverlap
		}
	}
	return nil
}

// SelectionCheck carries everything needed to validate one new selection
// event against invariants 1 and 2.
type SelectionCheck struct {
	// Period is the offer's offer_period range.
	Period DateRange
	// SelectedAt is the selection event timestamp; invariant 2 compares its
	// calendar date (in its own location) against Period.
	SelectedAt time.Time
	// OfferKind of the offer being selected. Special selections are recorded
	// but never consume slots.
	OfferKind OfferKind
	// AlreadySelected — this offer already has a selection (UNIQUE in schema).
	AlreadySelected bool
	// MaxCategories is tier.max_categories; nil = unknown/unset → no slot check.
	MaxCategories *int32
	// RegularSelectedCount is the number of existing kind=regular selections
	// in this offer_period.
	RegularSelectedCount int
	// BackfillOverride skips the period-containment check (invariant 2's
	// manual override for entering history).
	BackfillOverride bool
}

// ValidateSelection returns nil if the selection may be recorded, or one of
// ErrAlreadySelected, ErrOutsidePeriod, ErrSlotsExhausted (hard rejects).
// Cross-client duplicates are NOT checked here — they are warnings, never
// blocks (invariant 3); see DetectCollisions.
func ValidateSelection(c SelectionCheck) error {
	if c.AlreadySelected {
		return ErrAlreadySelected
	}
	if !c.BackfillOverride && !c.Period.Contains(c.SelectedAt) {
		return ErrOutsidePeriod
	}
	if c.OfferKind == OfferRegular && c.MaxCategories != nil &&
		c.RegularSelectedCount >= int(*c.MaxCategories) {
		return ErrSlotsExhausted
	}
	return nil
}

// CandidateSelection identifies the offer a user is about to select, for
// collision warnings.
type CandidateSelection struct {
	ClientID            int64
	CanonicalCategoryID *int64
	Period              DateRange
	Kind                OfferKind
}

// ActiveSelection is an existing selection on some bank client of the same
// user, with display fields the warning message needs.
type ActiveSelection struct {
	ClientID            int64
	ClientLabel         string // «Альфа-Банк» / «Альфа-Банк · Мама»
	HolderLabel         string // держатель («Мама»); empty = the owner
	BankName            string
	CanonicalCategoryID *int64
	Period              DateRange
	Kind                OfferKind
	Percent             *decimal.Decimal
	CurrencyKind        CurrencyKind
	CapNote             string // static cap info for display, e.g. «лимит 1500₽/кат»
}

// Collision is a cross-client duplicate warning (invariant 3): advisory
// only. Same person duplicating a category across two banks, or two people
// at one bank, is deliberate and legal — both caps get filled.
type Collision struct {
	Other ActiveSelection
}

// DetectCollisions returns a warning per existing selection of the same
// canonical category on a DIFFERENT bank client with an overlapping period.
// Only regular offers collide: super and special are granted, not chosen, so
// a duplicate warning on them is noise (invariant 6). Offers without a
// canonical mapping cannot collide.
func DetectCollisions(candidate CandidateSelection, others []ActiveSelection) []Collision {
	if candidate.CanonicalCategoryID == nil || candidate.Kind != OfferRegular {
		return nil
	}
	var out []Collision
	for _, o := range others {
		switch {
		case o.Kind != OfferRegular,
			o.CanonicalCategoryID == nil,
			*o.CanonicalCategoryID != *candidate.CanonicalCategoryID,
			o.ClientID == candidate.ClientID,
			!candidate.Period.Overlaps(o.Period):
			continue
		}
		out = append(out, Collision{Other: o})
	}
	return out
}

// cmpPercentDesc orders percents descending with unknown (nil) last.
func cmpPercentDesc(a, b *decimal.Decimal) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	default:
		return b.Cmp(*a)
	}
}

// OfferView is a menu row as the helper compares them.
type OfferView struct {
	OfferID      int64
	RawTitle     string
	Percent      *decimal.Decimal
	Kind         OfferKind
	CurrencyKind CurrencyKind
	ClientID     int64
	ClientLabel  string
	BankName     string
}

// ComparableOffers returns the pool rows the helper may show side by side
// with the candidate: same currency_kind only (invariant 5), kind=regular
// only (invariant 6 — granted super/special are not menu alternatives), the
// candidate itself excluded. Result is sorted by percent descending (unknown
// percent last), then by bank and client label. A super or special candidate
// has no comparisons at all.
func ComparableOffers(candidate OfferView, pool []OfferView) []OfferView {
	if candidate.Kind != OfferRegular {
		return nil
	}
	var out []OfferView
	for _, o := range pool {
		if o.OfferID == candidate.OfferID || o.Kind != OfferRegular ||
			o.CurrencyKind != candidate.CurrencyKind {
			continue
		}
		out = append(out, o)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if c := cmpPercentDesc(out[i].Percent, out[j].Percent); c != 0 {
			return c < 0
		}
		if out[i].BankName != out[j].BankName {
			return out[i].BankName < out[j].BankName
		}
		return out[i].ClientLabel < out[j].ClientLabel
	})
	return out
}

// LookupEntry is one bank client's selection of the looked-up category (S3),
// with static tier-cap reference data passed through for display.
type LookupEntry struct {
	ClientID       int64
	ClientLabel    string
	HolderLabel    string // держатель («Мама»); empty = the owner
	BankName       string
	RawTitle       string // the bank's own menu title — names the mechanic on marked super/special rows («Пятница»)
	BankCategoryID int64  // the catalog row behind it; 0 on a партнёрка
	Condition      string // which purchases it pays for in the shop asked about; empty = all
	Emoji          string // the row's icon: catalog row's, else canonical's; "" when neither
	Percent        *decimal.Decimal
	CurrencyKind   CurrencyKind
	Kind           OfferKind
	Period         DateRange
	CapValue       *decimal.Decimal
	CapPerCategory *decimal.Decimal
	CapScope       CapScope
	OfferCapValue  *decimal.Decimal // per-offer cap (ВТБ «Кешбэк до N ₽» rows); wins over the tier cap in display
	PointsLabel    string           // 'Баллы Плюс', 'баллы МКБ'; empty for rubles
	// StackedRegular/StackedSuper are the parts behind a stacked Percent: the
	// client's own monthly pick and the барабан granted on top of it, summed
	// into one answer by stackSupers (invariant 6 amendment 2026-07-31). Both
	// nil on an ordinary entry, both set on a stacked one.
	StackedRegular *decimal.Decimal
	StackedSuper   *decimal.Decimal
	// FriendName/FriendUsername mark a friend's shared card
	// (docs/specs/friends-sharing.md); empty = the viewer's own card. Friend
	// entries rank alongside own ones but never enter Available or the
	// fallback, and their cap fields are cleared before they get here
	// (invariant 4 — caps never serialize to a viewer).
	FriendName     string
	FriendUsername string
	// PartnerID/PartnerScope/NeedsActivation mark a партнёрка entry (kind =
	// OfferPartner): the source row's id, where it applies (merchant scope in
	// a category ranking carries the «только в …» caveat), and whether the
	// bank still wants an activation tap — it ranks anyway, with a warning
	// (the S3b philosophy: activating is an on-the-spot action).
	PartnerID       int64
	PartnerScope    PartnerScope
	NeedsActivation bool
	MinAmount       *decimal.Decimal // the smallest purchase the row or партнёрка pays for
	// Ceiling is the largest single purchase the bank counts; nil = none known.
	Ceiling *PurchaseCeiling
	// Step: the bank counts only full steps of this many rubles; 0 = the exact
	// amount. Rounding is how the cashback itself becomes whole.
	Step     int32
	Rounding RewardRounding
}

// CeilingOver says what a purchase above the ceiling earns (00048).
type CeilingOver string

const (
	CeilingExcess   CeilingOver = "excess"   // the part above it earns nothing
	CeilingWhole    CeilingOver = "whole"    // a purchase of this amount or more earns nothing
	CeilingUnstated CeilingOver = "unstated" // the terms do not say
)

// PurchaseCeiling is the largest single purchase a bank counts for cashback.
// Unlike a cap it is a published rule of the bank and says nothing about the
// holder, so a friend's card carries it too.
type PurchaseCeiling struct {
	Amount decimal.Decimal
	Over   CeilingOver
	// AllPurchasesOnly: the picked categories are exempt.
	AllPurchasesOnly bool
	// Ordinary: the bank's tariffs differ here, and this is the ordinary one
	// because the holder's own is not known or not the viewer's to see.
	Ordinary bool
}

// PurchaseCeilings answers for one viewer's cards.
type PurchaseCeilings struct {
	byTier   map[int64]*PurchaseCeiling
	ordinary map[string]*PurchaseCeiling // by bank name
}

// TierCeiling is one tariff's ceiling; nil Ceiling = the tariff has none.
type TierCeiling struct {
	TierID   int64
	BankName string
	Ceiling  *PurchaseCeiling
}

// NewPurchaseCeilings takes every tier of the banks that name a ceiling. The
// ordinary client's one is the lowest: tariffs only ever raise or lift it.
func NewPurchaseCeilings(tiers []TierCeiling) PurchaseCeilings {
	p := PurchaseCeilings{byTier: map[int64]*PurchaseCeiling{}, ordinary: map[string]*PurchaseCeiling{}}
	for _, t := range tiers {
		p.byTier[t.TierID] = t.Ceiling
		low := p.ordinary[t.BankName]
		if t.Ceiling != nil && (low == nil || t.Ceiling.Amount.LessThan(low.Amount)) {
			c := *t.Ceiling
			p.ordinary[t.BankName] = &c
		}
	}
	for _, t := range tiers {
		if low := p.ordinary[t.BankName]; low != nil && (t.Ceiling == nil || !t.Ceiling.Amount.Equal(low.Amount)) {
			low.Ordinary = true
		}
	}
	return p
}

// For picks the ceiling of one entry. tierID is the holder's tariff, nil when
// not set. A friend's tariff is never consulted: the ordinary terms are public,
// a tariff-specific figure would give the tariff away.
func (p PurchaseCeilings) For(e LookupEntry, tierID *int64, allPurchases bool) *PurchaseCeiling {
	c := p.ordinary[e.BankName]
	if e.FriendName == "" && tierID != nil {
		c = p.byTier[*tierID]
	}
	if c == nil || (c.AllPurchasesOnly && !allPurchases) {
		return nil
	}
	return c
}

// RewardRounding says how the cashback of one purchase becomes a whole number
// (00052); "" = the terms do not say, or it stays exact.
type RewardRounding string

const (
	RewardDown    RewardRounding = "down"
	RewardNearest RewardRounding = "nearest"
)

// BankRounding is how one bank rounds a purchase, with what is exempt from its
// step.
type BankRounding struct {
	Step            int32 // 0 = the exact amount counts
	Reward          RewardRounding
	ExactTiers      []int64
	ExactCategories []int64 // while the category itself pays
	ExactCodesOf    []int64 // to the codes of these, whichever rate pays
}

// For answers for one entry. tierID is the holder's tariff, nil when not set;
// a friend's is never consulted. matched are the bank categories that hold the
// looked-up code. A партнёрка has terms of its own and is left exact.
func (r BankRounding) For(e LookupEntry, tierID *int64, matched map[int64]bool) (int32, RewardRounding) {
	if e.Kind == OfferPartner {
		return 0, ""
	}
	exact := slices.Contains(r.ExactCategories, e.BankCategoryID) ||
		slices.ContainsFunc(r.ExactCodesOf, func(id int64) bool { return matched[id] }) ||
		(e.FriendName == "" && tierID != nil && slices.Contains(r.ExactTiers, *tierID))
	if exact {
		return 0, r.Reward
	}
	return r.Step, r.Reward
}

// MidPeriodAddPolicy mirrors cashback_program.mid_period_add (2026-07-16):
// whether a category can be ADDED mid-period. Deliberately not
// derived from SelectionMode — Альфа is atomic yet allows adds while a slot
// is free; ВТБ/Озон (also atomic) lock after the one-shot confirmation.
type MidPeriodAddPolicy string

const (
	AddAllowed          MidPeriodAddPolicy = "allowed"
	AddLockedAfterFirst MidPeriodAddPolicy = "locked_after_first"
	AddPaid             MidPeriodAddPolicy = "paid"
	AddUnknown          MidPeriodAddPolicy = "unknown"
)

// ActivationKind mirrors cashback_program.activation: when a fresh pick
// starts paying. МКБ = next_day, so «выбери перед покупкой» must warn there.
type ActivationKind string

const (
	ActivationImmediate ActivationKind = "immediate"
	ActivationNextDay   ActivationKind = "next_day"
	ActivationUnknown   ActivationKind = "unknown"
)

// AvailabilityVerdict is S3b's honest answer per offered-but-unselected row —
// a fact-based state, never a guess (spec S3b, 2026-07-16).
type AvailabilityVerdict string

const (
	AvailFree      AvailabilityVerdict = "free"       // pick it now
	AvailPaid      AvailabilityVerdict = "paid"       // bank charges for the change (МКБ)
	AvailLocked    AvailabilityVerdict = "locked"     // one-shot selection already confirmed
	AvailSlotsFull AvailabilityVerdict = "slots_full" // no free regular slot
	AvailUnknown   AvailabilityVerdict = "unknown"    // program policy not gathered
)

// AvailabilityCheck is the input for one offered-but-unselected menu row.
type AvailabilityCheck struct {
	Kind                 OfferKind
	Policy               MidPeriodAddPolicy
	HasRegularSelection  bool   // the client already confirmed picks this period
	MaxCategories        *int32 // effective limit (override ?? tier); nil = unknown → no slot check
	RegularSelectedCount int
}

// AssessAvailability decides whether the row can still be picked. super
// (барабан) is granted, slot-free and never locked — always markable. For
// regular rows the slot check comes first (invariant 1 would hard-reject the
// selection anyway), then the program's mid-period policy.
func AssessAvailability(c AvailabilityCheck) AvailabilityVerdict {
	if c.Kind == OfferSuper {
		return AvailFree
	}
	if c.MaxCategories != nil && c.RegularSelectedCount >= int(*c.MaxCategories) {
		return AvailSlotsFull
	}
	switch c.Policy {
	case AddAllowed:
		return AvailFree
	case AddPaid:
		return AvailPaid
	case AddLockedAfterFirst:
		if c.HasRegularSelection {
			return AvailLocked
		}
		return AvailFree
	default:
		return AvailUnknown
	}
}

// Pickable reports whether the row can still become a selection. slots_full
// and locked are dead ends: no bank lets a chosen category be unpicked
// mid-period, so «free a slot first» is never an action the user can take
// (2026-08-07).
//
// Since 2026-08-28 that governs the call to action, not visibility: the
// lookup boards serve blocked rows in a section of their own — «есть у
// банка, но не выбрано» — because «этот банк считает код в своей категории» is worth
// knowing even when the period is settled, and a board that hides it reads
// as broken. The feed still drops them: its row advertises a rate the user
// can go and take.
func (v AvailabilityVerdict) Pickable() bool {
	return v != AvailSlotsFull && v != AvailLocked
}

// AvailableEntry is one S3b row: the menu offer, its verdict and the
// program's activation timing (next_day must be warned about).
type AvailableEntry struct {
	Entry      LookupEntry // carries the row's raw title
	OfferID    int64
	Verdict    AvailabilityVerdict
	Activation ActivationKind
}

// verdictOrder: free first, then paid, then unknown, then the blocked pair
// (slots_full, locked). Blocked rows are ranked in a list of their own, but
// the shared order keeps a mixed slice honest — nothing that cannot be
// picked ever sorts above something that can, whatever its percent.
func verdictOrder(v AvailabilityVerdict) int {
	switch v {
	case AvailFree:
		return 0
	case AvailPaid:
		return 1
	case AvailUnknown:
		return 2
	default: // AvailSlotsFull, AvailLocked
		return 3
	}
}

// RankAvailable orders S3b rows: verdict actionability, then the ranked
// ordering within (currency group rub→points, percent desc with unknown
// last, whose card, bank name, client label).
func RankAvailable(entries []AvailableEntry) []AvailableEntry {
	out := append([]AvailableEntry(nil), entries...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if va, vb := verdictOrder(a.Verdict), verdictOrder(b.Verdict); va != vb {
			return va < vb
		}
		if ca, cb := currencyOrder(a.Entry.CurrencyKind), currencyOrder(b.Entry.CurrencyKind); ca != cb {
			return ca < cb
		}
		if c := cmpPercentDesc(a.Entry.Percent, b.Entry.Percent); c != 0 {
			return c < 0
		}
		if oa, ob := cardOwnerOrder(a.Entry), cardOwnerOrder(b.Entry); oa != ob {
			return oa < ob
		}
		if a.Entry.BankName != b.Entry.BankName {
			return a.Entry.BankName < b.Entry.BankName
		}
		return a.Entry.ClientLabel < b.Entry.ClientLabel
	})
	return out
}

// LookupResult is the S3 answer: the ranked selections. All three kinds rank
// since the invariant-6 amendment (2026-07-27) — kind rides along on
// each entry so the UI can mark барабан/спец rows.
type LookupResult struct {
	Ranked []LookupEntry
}

func sameAmount(a, b *decimal.Decimal) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// stackSupers folds each client's барабан into that same client's monthly
// pick of the category: Альфа pays both on the same purchase, so the honest
// answer to «какой картой» is their sum. Ranking the барабан by its own
// percent made the highest-value screen recommend the worse card — Озон 8%
// beat Альфа's 7% барабан stacked onto a 7% pick (report 2026-07-31, the
// same failure the 2026-07-27 amendment fixed for специальные rows).
//
// Only `super` stacks: it is granted unconditionally for the whole period.
// `special` may stack too (the ВТБ остаток-категория does), but only while
// its condition holds, so summing it would promise a rate the user may not
// earn — it keeps ranking on its own percent with «проверь условие».
//
// A missing percent on either side leaves both rows untouched: the app never
// invents a number. A барабан on a category the client did not pick has
// nothing to stack onto and ranks alone, as before.
//
// PRECONDITION: entries belong to ONE canonical category — every caller
// groups by category (or by all-purchases) before ranking. Merging is keyed
// on the client alone, so a mixed slice would sum unrelated categories.
func stackSupers(entries []LookupEntry) []LookupEntry {
	// Best regular pick per client, and every барабан it can absorb.
	pick := make(map[int64]int)
	supers := make(map[int64][]int)
	for i, e := range entries {
		if e.Percent == nil {
			continue
		}
		switch e.Kind {
		case OfferRegular:
			if j, ok := pick[e.ClientID]; !ok || e.Percent.GreaterThan(*entries[j].Percent) {
				pick[e.ClientID] = i
			}
		case OfferSuper:
			supers[e.ClientID] = append(supers[e.ClientID], i)
		}
	}
	merged := make(map[int]bool)
	for clientID, idxs := range supers {
		j, ok := pick[clientID]
		if !ok {
			continue // барабан on a category this client didn't pick
		}
		base := *entries[j].Percent
		bonus := decimal.Zero
		absorbed := false
		for _, i := range idxs {
			// With different minimums the two pay for different purchases,
			// and no one percent is true of both.
			if !sameAmount(entries[i].MinAmount, entries[j].MinAmount) {
				continue
			}
			bonus = bonus.Add(*entries[i].Percent)
			merged[i] = true
			absorbed = true
		}
		if !absorbed {
			continue
		}
		total := base.Add(bonus)
		entries[j].Percent = &total
		entries[j].StackedRegular = &base
		entries[j].StackedSuper = &bonus
	}
	if len(merged) == 0 {
		return entries
	}
	out := entries[:0:0]
	for i, e := range entries {
		if !merged[i] {
			out = append(out, e)
		}
	}
	return out
}

// RankActiveSelections filters entries to those whose period covers onDate,
// stacks each client's барабан onto its own pick of the category, then ranks
// what is left: grouped by currency (rub before points — groups are never
// compared to each other, invariant 5), percent descending within a group
// (unknown percent last), ties by bank name then client label. Kind does not
// affect the order (amendment 2026-07-27); it only reaches the UI as a mark.
//
// Stacking runs after the date filter on purpose: invariant 4 gives a client
// at most one period covering a date, so only rows that genuinely pay
// together can meet here.
func RankActiveSelections(onDate time.Time, entries []LookupEntry) LookupResult {
	var res LookupResult
	for _, e := range entries {
		if !e.Period.Contains(onDate) {
			continue
		}
		res.Ranked = append(res.Ranked, e)
	}
	res.Ranked = stackSupers(res.Ranked)
	entryLess := func(s []LookupEntry) func(i, j int) bool {
		return func(i, j int) bool {
			a, b := s[i], s[j]
			if ca, cb := currencyOrder(a.CurrencyKind), currencyOrder(b.CurrencyKind); ca != cb {
				return ca < cb
			}
			if c := cmpPercentDesc(a.Percent, b.Percent); c != 0 {
				return c < 0
			}
			if oa, ob := cardOwnerOrder(a), cardOwnerOrder(b); oa != ob {
				return oa < ob
			}
			if a.BankName != b.BankName {
				return a.BankName < b.BankName
			}
			return a.ClientLabel < b.ClientLabel
		}
	}
	sort.SliceStable(res.Ranked, entryLess(res.Ranked))
	return res
}

// currencyOrder ranks the currency groups: rubles, points, unknown last.
func currencyOrder(k CurrencyKind) int {
	switch k {
	case CurrencyRub:
		return 0
	case CurrencyPoints:
		return 1
	default:
		return 2
	}
}

// cardOwnerOrder settles an equal percent in one currency by how close the card
// is at hand: the viewer's own, another держатель's, a friend's — the app never
// sends the user to a friend for nothing (friends-sharing invariant 7).
func cardOwnerOrder(e LookupEntry) int {
	switch {
	case e.FriendName != "":
		return 2
	case e.HolderLabel != "":
		return 1
	default:
		return 0
	}
}

// SplitFeedWinner applies the feed's friend rule to one ranked category:
// a friend appears in the row only when ranking put a friend's card first —
// they win outright or fill a hole the viewer has no card for. The own best
// is always returned alongside, so hiding friends (or a friend revoking the
// share) falls the row back to the own winner instead of dropping it.
// Both nil ⇔ the ranked list is empty.
func SplitFeedWinner(ranked []LookupEntry) (own, friend *LookupEntry) {
	for i := range ranked {
		if ranked[i].FriendName == "" {
			own = &ranked[i]
			break
		}
	}
	if len(ranked) > 0 && ranked[0].FriendName != "" {
		friend = &ranked[0]
	}
	return own, friend
}

// homoglyphs maps the Latin letters that are pixel-identical to Cyrillic
// ones onto their Cyrillic twins. Real Альфа menu titles mix them into
// Cyrillic words («Кафе и pестораны», «Цвeты»). Applied to both sides of
// every comparison, so genuinely-Latin titles still match each other.
//
// The set is the full uppercase-identical alphabet (А В Е К М Н О Р С Т У Х),
// not just the letters that also look identical in lowercase: NormalizeTitle
// lower-cases before folding, so an uppercase Latin «Т» reaches this replacer
// as «t» with its origin already erased. Screenshot extraction returns
// exactly that — «T-Страхование» with a Latin T (recognizer benchmark,
// 2026-07-27) — and a title-cased word is where a stray Latin letter is
// most likely to sit.
var homoglyphs = strings.NewReplacer(
	"a", "а", "b", "в", "c", "с", "e", "е", "h", "н", "k", "к",
	"m", "м", "o", "о", "p", "р", "t", "т", "x", "х", "y", "у",
)

// NormalizeTitle canonicalizes a bank's raw category title for alias
// matching: NFC-composed (Альфа sends «й» decomposed), lower-case, trimmed,
// inner whitespace collapsed, ё→е, Latin homoglyphs folded to Cyrillic.
// The normalized form is compared, never stored or displayed.
func NormalizeTitle(s string) string {
	s = norm.NFC.String(s)
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "ё", "е")
	s = homoglyphs.Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

// Emoji rune classes. A custom catalog row's icon is one emoji, and an
// emoji is a sequence, not a character: a base pictograph plus optional
// skin tone, joined to more bases by ZWJ, with a variation selector asking
// for the colourful rendering. Flags are a pair of regional indicators and
// keycaps are the one case where an ASCII digit is legitimate.
const (
	emojiZWJ      = '\u200d'
	emojiVS15     = '\ufe0e'
	emojiVS16     = '\ufe0f'
	emojiKeycap   = '\u20e3'
	emojiRIFirst  = '\U0001f1e6'
	emojiRILast   = '\U0001f1ff'
	maxEmojiRunes = 16 // a four-person family with skin tones is 11
)

// ErrInvalidEmoji — the icon field took anything typable until 2026-09-08,
// so «123» became a category's icon. It holds one emoji or nothing.
var ErrInvalidEmoji = errors.New("иконка должна быть одним эмодзи")

// NormalizeEmoji trims the icon of a catalog row and accepts it only if
// what is left is exactly one emoji. The empty string is an error, not a
// silent «no icon»: clearing an icon is the caller's decision to make
// explicit (it sends null), never a typo's side effect.
func NormalizeEmoji(s string) (string, error) {
	s = strings.TrimSpace(s)
	rs := []rune(s)
	if len(rs) == 0 || len(rs) > maxEmojiRunes {
		return "", ErrInvalidEmoji
	}
	bases, regionals := 0, 0
	for i, r := range rs {
		switch {
		case r >= emojiRIFirst && r <= emojiRILast:
			// A flag is two of these and counts once; three would be two
			// flags, one of them broken.
			regionals++
			if regionals == 1 {
				bases++
			}
			if regionals > 2 {
				return "", ErrInvalidEmoji
			}
		case unicode.Is(unicode.So, r):
			// A base joined by ZWJ continues the emoji before it rather
			// than starting a second one (👩🏽‍🚀 is one icon).
			if i == 0 || rs[i-1] != emojiZWJ {
				bases++
			}
		case unicode.Is(unicode.Sk, r), r == emojiVS15, r == emojiVS16, r == emojiKeycap:
			// Modifiers qualify what precedes them and cannot lead.
			if i == 0 {
				return "", ErrInvalidEmoji
			}
		case r == emojiZWJ:
			if i == 0 || i == len(rs)-1 {
				return "", ErrInvalidEmoji
			}
		case isKeycapBase(r):
			if !keycapFollows(rs[i+1:]) {
				return "", ErrInvalidEmoji
			}
			bases++
		default:
			return "", ErrInvalidEmoji
		}
	}
	if bases != 1 || regionals == 1 {
		return "", ErrInvalidEmoji
	}
	return s, nil
}

// isKeycapBase reports the characters that U+20E3 turns into an emoji.
func isKeycapBase(r rune) bool {
	return (r >= '0' && r <= '9') || r == '#' || r == '*'
}

// keycapFollows reports whether the runes after a keycap base are the
// enclosing keycap, optionally preceded by a variation selector.
func keycapFollows(rest []rune) bool {
	if len(rest) > 0 && (rest[0] == emojiVS16 || rest[0] == emojiVS15) {
		rest = rest[1:]
	}
	return len(rest) > 0 && rest[0] == emojiKeycap
}

// Alias is one bank_category_alias row (already filtered to a bank).
type Alias struct {
	CanonicalCategoryID int64
	RawTitle            string
}

// SuggestCanonical proposes a canonical category for a raw menu title by
// normalized-equality against known aliases. Returns (0, false) when the
// title is unknown (S1: the UI then offers to create a new alias inline).
func SuggestCanonical(rawTitle string, aliases []Alias) (int64, bool) {
	want := NormalizeTitle(rawTitle)
	for _, a := range aliases {
		if NormalizeTitle(a.RawTitle) == want {
			return a.CanonicalCategoryID, true
		}
	}
	return 0, false
}

// PeriodFill is one recorded offer period plus how many menu rows it holds —
// the two facts «is this month done?» needs.
type PeriodFill struct {
	Range  DateRange
	Offers int
}

// PendingMenu answers what CB-09.b marks: which period this bank client still
// has to fill, given today. Nil means nothing is pending.
//
// Two windows count as «пора» (owner 2026-08-27):
//
//   - the period covering today — a forgotten month is still worth filling,
//     because a bank that allows mid-period adds (Альфа) has not taken the
//     month away yet, and even where it has, the record is what the lookup
//     answers from;
//   - the next period, once the bank has opened its selection — the 25th-of-
//     the-month ритуал. «Opened» is day-of-month ≥ selection_opens_day within
//     the month the current period ENDS in, which is the same thing for a
//     monthly program and the honest generalisation for a quarterly one.
//
// «Filled» means the period exists AND holds at least one menu row: an empty
// period is «начал и бросил», exactly the case the mark exists for (owner
// 2026-08-27). A program with no known opens-day (Газпромбанк) never reports
// the next period — the app does not guess a date it was never told.
func PendingMenu(now time.Time, periodType PeriodType, opensDay *int32, filled []PeriodFill) *DateRange {
	current := periodRangeAt(now, periodType)
	if current == nil {
		return nil // week/rolling: no calendar rule to derive a window from
	}
	if !isFilled(*current, filled) {
		return current
	}
	if opensDay == nil {
		return nil
	}
	// The window opens inside the month the current period ends in — the
	// current month for a monthly program, the quarter's last month for МКБ.
	if current.End.Day() < int(*opensDay) || dateOnly(now).Day() < int(*opensDay) ||
		dateOnly(now).Month() != current.End.Month() {
		return nil
	}
	next := periodRangeAt(current.End.AddDate(0, 0, 1), periodType)
	if next == nil || isFilled(*next, filled) {
		return nil
	}
	return next
}

// periodRangeAt returns the calendar range of the given type containing t.
// Only the types with a calendar rule answer; week/rolling return nil rather
// than a guess.
func periodRangeAt(t time.Time, periodType PeriodType) *DateRange {
	d := dateOnly(t)
	switch periodType {
	case PeriodCalendarMonth:
		start := Date(d.Year(), d.Month(), 1)
		return &DateRange{Start: start, End: start.AddDate(0, 1, -1)}
	case PeriodQuarter:
		firstMonth := time.Month((int(d.Month())-1)/3*3 + 1)
		start := Date(d.Year(), firstMonth, 1)
		return &DateRange{Start: start, End: start.AddDate(0, 3, -1)}
	default:
		return nil
	}
}

// isFilled reports whether a recorded period overlaps the calendar range and
// carries menu rows. Overlap rather than equality: a bank's own period may be
// shifted from the calendar month (Ozon's расчётный период), and the question
// is «is this stretch of time recorded», not «does it match to the day».
func isFilled(r DateRange, filled []PeriodFill) bool {
	for _, f := range filled {
		if f.Offers > 0 && f.Range.Overlaps(r) {
			return true
		}
	}
	return false
}
