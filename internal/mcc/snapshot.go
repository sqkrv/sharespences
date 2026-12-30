package mcc

// Canonical snapshot (ADR-0004, schema v2): the stable boundary between the
// per-bank document parsers and this import. Pure layer —
// parsing, validation and diff planning; the DB side lives in
// snapshot_import.go.
//
// Semantics the planner encodes (ADR-0004 §6):
//   - scoped to the snapshot's bank, and within it to the catalog rows the
//     snapshot NAMES — a catalog row absent from the document is untouched
//     (absence in one document proves nothing; the same scoping rule the
//     seed's membership refresh used);
//   - a snapshot carries only the sections its source document is
//     authoritative for: a nil section — and, inside exclusions, a nil
//     kind — is untouched;
//   - an unresolved title THAT CARRIES CODES fails the whole import: it
//     means the picker catalog needs updating first (catalog and MCC data
//     stay in lockstep by construction). An unresolved title with no codes
//     is reported and journaled as category_added, but blocks nothing — it
//     carries no membership data;
//   - ecosystem/conditional codes arrive as `qualified` and land as plain
//     membership with the condition folded into the row note (flat model);
//   - codes missing from the mcc dictionary are skipped and counted, never
//     stubbed (import-pos precedent) — the snapshot's own `dictionary`
//     section is applied first, so glossed appendix codes do land.

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sqkrv/sharespences/internal/cashback"
)

// Snapshot mirrors the schema the utils/ parsers emit.
type Snapshot struct {
	SchemaVersion int                 `json:"schema_version"`
	Bank          string              `json:"bank"`
	CapturedAt    string              `json:"captured_at"`
	Source        SnapshotSource      `json:"source"`
	Note          string              `json:"note,omitempty"`
	Categories    []SnapshotCategory  `json:"categories,omitempty"`
	Exclusions    *SnapshotExclusions `json:"exclusions,omitempty"`
	Dictionary    []SnapshotGloss     `json:"dictionary,omitempty"`
}

// SnapshotSource identifies the parsed document: id is the registry id of
// the source (utils/mcc_sources.tsv) and scopes the exclusion sync — each
// document's import touches only the exclusion rows it produced; file+sha
// pin the exact edition for the journal.
type SnapshotSource struct {
	ID     string `json:"id"`
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	URL    string `json:"url,omitempty"`
}

type SnapshotCategory struct {
	Title     string              `json:"title"`
	Note      string              `json:"note,omitempty"`
	MCC       []string            `json:"mcc"`
	Qualified []SnapshotQualified `json:"qualified,omitempty"`
}

type SnapshotQualified struct {
	MCC        string   `json:"mcc"`
	ResolvesTo []string `json:"resolves_to,omitempty"`
	When       string   `json:"when,omitempty"`
}

// SnapshotExclusions uses pointer slices so an absent kind (key not in the
// JSON) is distinguishable from an explicitly empty one: only present kinds
// are synced.
type SnapshotExclusions struct {
	MCC         *[]string             `json:"mcc,omitempty"`
	Qualified   *[]SnapshotQualified  `json:"qualified,omitempty"`
	Classes     *[]string             `json:"classes,omitempty"`
	Descriptors *[]SnapshotDescriptor `json:"descriptors,omitempty"`
}

// SnapshotDescriptor is one card-statement descriptor. A bare JSON string is
// accepted alongside {"value": …, "note": …} — the note carries provenance a
// plain string cannot (ВТБ dates every blocklist entry). The value is the
// verbatim matching string and must survive untouched.
type SnapshotDescriptor struct {
	Value string `json:"value"`
	Note  string `json:"note,omitempty"`
}

func (d *SnapshotDescriptor) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &d.Value)
	}
	type bare SnapshotDescriptor
	return json.Unmarshal(b, (*bare)(d))
}

type SnapshotGloss struct {
	MCC  string `json:"mcc"`
	Name string `json:"name"`
}

var snapshotCode = regexp.MustCompile(`^\d{4}$`)

// ParseSnapshot decodes and validates a snapshot document.
func ParseSnapshot(data []byte) (*Snapshot, error) {
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	if s.SchemaVersion != 2 {
		return nil, fmt.Errorf("snapshot: schema_version %d, this build imports 2", s.SchemaVersion)
	}
	if s.Bank == "" || s.Source.File == "" || s.Source.SHA256 == "" || s.CapturedAt == "" {
		return nil, fmt.Errorf("snapshot: bank, captured_at and source file+sha256 are required")
	}
	if s.Source.ID == "" {
		return nil, fmt.Errorf("snapshot: source.id (the registry source id) is required — it scopes the exclusion sync")
	}
	if _, err := s.CapturedOn(); err != nil {
		return nil, fmt.Errorf("snapshot: captured_at %q (want YYYY-MM-DD)", s.CapturedAt)
	}
	check := func(code, where string) error {
		if !snapshotCode.MatchString(code) {
			return fmt.Errorf("snapshot: bad MCC %q in %s (want 4 digits, zero-padded)", code, where)
		}
		return nil
	}
	for _, c := range s.Categories {
		if c.Title == "" {
			return nil, fmt.Errorf("snapshot: category with empty title")
		}
		for _, code := range c.MCC {
			if err := check(code, "«"+c.Title+"»"); err != nil {
				return nil, err
			}
		}
		for _, q := range c.Qualified {
			if err := check(q.MCC, "«"+c.Title+"» qualified"); err != nil {
				return nil, err
			}
		}
	}
	if e := s.Exclusions; e != nil {
		if e.MCC != nil {
			for _, code := range *e.MCC {
				if err := check(code, "exclusions.mcc"); err != nil {
					return nil, err
				}
			}
		}
		if e.Qualified != nil {
			for _, q := range *e.Qualified {
				if err := check(q.MCC, "exclusions.qualified"); err != nil {
					return nil, err
				}
			}
		}
		if e.Descriptors != nil {
			for _, d := range *e.Descriptors {
				if d.Value == "" {
					return nil, fmt.Errorf("snapshot: exclusions.descriptors entry with empty value")
				}
			}
		}
	}
	for _, g := range s.Dictionary {
		if err := check(g.MCC, "dictionary"); err != nil {
			return nil, err
		}
		if g.Name == "" {
			return nil, fmt.Errorf("snapshot: dictionary entry %s has no name", g.MCC)
		}
	}
	return &s, nil
}

// SourceID is the journal `source` string: the immutable identity of the
// parsed document.
func (s *Snapshot) SourceID() string {
	sha := s.Source.SHA256
	if len(sha) > 12 {
		sha = sha[:12]
	}
	return fmt.Sprintf("import: %s sha256:%s (captured %s)", s.Source.File, sha, s.CapturedAt)
}

// CapturedOn is the day the document was read.
func (s *Snapshot) CapturedOn() (time.Time, error) {
	return time.Parse(time.DateOnly, s.CapturedAt)
}

// PublicURL is the document's web address; empty when the source has none that
// a browser opens.
func (s *Snapshot) PublicURL() string {
	u, err := url.Parse(s.Source.URL)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return u.String()
}

// CatalogEntry is one global bank_category row of the snapshot's bank.
type CatalogEntry struct {
	ID     int64
	BankID int32
	Title  string
}

// PlanInput is the current DB state the planner diffs against, already
// restricted to the snapshot's bank (catalog: global rows only).
type PlanInput struct {
	Catalog         []CatalogEntry
	Membership      map[int64]map[int16]string   // category id → code → note ("" = null)
	KnownCodes      map[int16]bool               // mcc dictionary
	Exclusions      map[string]map[string]string // kind → identity key → note
	JournaledTitles map[string]bool              // normalized titles already journaled category_added
	// JournaledUnknown: codes already journaled code_unknown for this bank —
	// a re-import of an unchanged document must not journal them again.
	JournaledUnknown map[int16]bool
}

// ExclusionIdentity keys a bank_exclusion row within a kind: the note is
// part of the identity because one qualified code carries several rows with
// different conditions (ГПБ's 3990).
func ExclusionIdentity(value, note string) string { return value + "\x00" + note }

// MembershipChange is one planned ±code on a resolved catalog row.
type MembershipChange struct {
	Category CatalogEntry
	Code     int16
	Note     string
}

// ExclusionChange is one planned ±row in bank_exclusion.
type ExclusionChange struct {
	Kind  string
	Value string
	Note  string
}

// Plan is everything an import run would write, in deterministic order.
type Plan struct {
	SourceID string

	// Named is every catalog row the document speaks of, changed or not.
	Named []CatalogEntry

	DictionaryAdds []SnapshotGloss // codes the dictionary lacks

	Adds        []MembershipChange
	Removes     []MembershipChange
	NoteUpdates []MembershipChange
	// Baseline categories journal `imported` instead of `added`: their
	// membership was empty before this run (seed precedent — the digest
	// must not render a first load as «bank added N codes today»).
	Baseline map[int64]bool

	// NewTitles: snapshot rows with no codes and no catalog row — reported
	// and journaled category_added (once), never a failure.
	NewTitles []string

	// SkippedCodes: title → codes absent from the dictionary even after
	// DictionaryAdds; counted, not imported.
	SkippedCodes map[string][]string
	// UnknownCodes: the subset of SkippedCodes this bank has never had
	// journaled — written once as code_unknown so a code that appears in a
	// new issue surfaces in the ritual instead of scrolling past in a log.
	// Codes inside a long unbroken run are left out: a bank writing «4011-4112»
	// covers the unassigned gap between the two, and 99 journal rows for one
	// range would bury the isolated code this exists to surface.
	UnknownCodes []MembershipChange

	ExclusionAdds    []ExclusionChange
	ExclusionRemoves []ExclusionChange
	// ExclusionBaseline marks kinds that were empty before this run —
	// their adds journal `excluded_imported`.
	ExclusionBaseline map[string]bool
}

// Empty reports whether the document changes nothing in the base; the date it
// was read is written either way.
func (p *Plan) Empty() bool {
	return len(p.DictionaryAdds) == 0 && len(p.Adds) == 0 && len(p.Removes) == 0 &&
		len(p.NoteUpdates) == 0 && len(p.NewTitles) == 0 && len(p.UnknownCodes) == 0 &&
		len(p.ExclusionAdds) == 0 && len(p.ExclusionRemoves) == 0
}

func qualifiedNote(q SnapshotQualified) string {
	parts := make([]string, 0, 2)
	if len(q.ResolvesTo) > 0 {
		parts = append(parts, strings.Join(q.ResolvesTo, ", "))
	}
	if q.When != "" {
		parts = append(parts, q.When)
	}
	return strings.Join(parts, " — ")
}

// bandRun is how many consecutive unknown codes read as a band the bank wrote
// as a range rather than as codes it actually names.
const bandRun = 10

// isolated drops codes that sit inside an unbroken run of bandRun or more.
func isolated(codes []int16) []int16 {
	sort.Slice(codes, func(i, j int) bool { return codes[i] < codes[j] })
	var out []int16
	for i := 0; i < len(codes); {
		j := i + 1
		for j < len(codes) && codes[j] == codes[j-1]+1 {
			j++
		}
		if j-i < bandRun {
			out = append(out, codes[i:j]...)
		}
		i = j
	}
	return out
}

func mustCode(s string) int16 {
	n, _ := strconv.ParseInt(s, 10, 16) // validated by ParseSnapshot
	return int16(n)
}

// PlanImport diffs a parsed snapshot against the current state. It fails on
// an unresolved title that carries codes and on ambiguous title resolution;
// everything else lands in the plan.
func PlanImport(s *Snapshot, in PlanInput) (*Plan, error) {
	byNorm := map[string][]CatalogEntry{}
	for _, c := range in.Catalog {
		k := cashback.NormalizeTitle(c.Title)
		byNorm[k] = append(byNorm[k], c)
	}

	plan := &Plan{
		SourceID:          s.SourceID(),
		Baseline:          map[int64]bool{},
		SkippedCodes:      map[string][]string{},
		ExclusionBaseline: map[string]bool{},
	}

	known := make(map[int16]bool, len(in.KnownCodes))
	for c := range in.KnownCodes {
		known[c] = true
	}
	for _, g := range s.Dictionary {
		if code := mustCode(g.MCC); !known[code] {
			known[code] = true
			plan.DictionaryAdds = append(plan.DictionaryAdds, g)
		}
	}
	sort.Slice(plan.DictionaryAdds, func(i, j int) bool {
		return plan.DictionaryAdds[i].MCC < plan.DictionaryAdds[j].MCC
	})

	var unresolved, ambiguous []string
	unknownSeen := map[int16]bool{} // one journal row per (bank, code), not per category
	for _, cat := range s.Categories {
		matches := byNorm[cashback.NormalizeTitle(cat.Title)]
		hasCodes := len(cat.MCC) > 0 || len(cat.Qualified) > 0
		switch {
		case len(matches) > 1:
			ambiguous = append(ambiguous, cat.Title)
			continue
		case len(matches) == 0 && hasCodes:
			unresolved = append(unresolved, cat.Title)
			continue
		case len(matches) == 0:
			if !in.JournaledTitles[cashback.NormalizeTitle(cat.Title)] {
				plan.NewTitles = append(plan.NewTitles, cat.Title)
			}
			continue
		}
		row := matches[0]
		plan.Named = append(plan.Named, row)

		want := map[int16]string{}
		for _, code := range cat.MCC {
			want[mustCode(code)] = ""
		}
		for _, q := range cat.Qualified { // a qualified entry wins over a plain duplicate
			want[mustCode(q.MCC)] = qualifiedNote(q)
		}
		var unknown []int16
		for code := range want {
			if !known[code] {
				plan.SkippedCodes[cat.Title] = append(plan.SkippedCodes[cat.Title], FormatCode(code))
				unknown = append(unknown, code)
				delete(want, code)
			}
		}
		sort.Strings(plan.SkippedCodes[cat.Title])
		for _, code := range isolated(unknown) {
			if !in.JournaledUnknown[code] && !unknownSeen[code] {
				unknownSeen[code] = true
				plan.UnknownCodes = append(plan.UnknownCodes, MembershipChange{Category: row, Code: code})
			}
		}

		have := in.Membership[row.ID]
		if len(have) == 0 && len(want) > 0 {
			plan.Baseline[row.ID] = true
		}
		for code, note := range want {
			cur, ok := have[code]
			switch {
			case !ok:
				plan.Adds = append(plan.Adds, MembershipChange{row, code, note})
			case cur != note:
				plan.NoteUpdates = append(plan.NoteUpdates, MembershipChange{row, code, note})
			}
		}
		for code := range have {
			if _, ok := want[code]; !ok {
				plan.Removes = append(plan.Removes, MembershipChange{row, code, ""})
			}
		}
	}
	if len(ambiguous) > 0 {
		return nil, fmt.Errorf("import: ambiguous titles (several catalog rows normalize equal): %s",
			strings.Join(ambiguous, ", "))
	}
	if len(unresolved) > 0 {
		return nil, fmt.Errorf("import: no catalog row for titles carrying MCC data: %s — add the picker rows first (catalog and MCC data ship in lockstep)",
			strings.Join(unresolved, ", "))
	}
	sortMembership(plan.Adds)
	sortMembership(plan.Removes)
	sortMembership(plan.NoteUpdates)

	if s.Exclusions != nil {
		planExclusions(plan, "mcc", codesAsExclusions(s.Exclusions.MCC), in)
		planExclusions(plan, "mcc_qualified", qualifiedAsExclusions(s.Exclusions.Qualified), in)
		planExclusions(plan, "class", textAsExclusions("class", s.Exclusions.Classes), in)
		planExclusions(plan, "descriptor", descriptorsAsExclusions(s.Exclusions.Descriptors), in)
	}
	return plan, nil
}

func sortMembership(list []MembershipChange) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Category.Title != list[j].Category.Title {
			return list[i].Category.Title < list[j].Category.Title
		}
		return list[i].Code < list[j].Code
	})
}

func codesAsExclusions(codes *[]string) []ExclusionChange {
	if codes == nil {
		return nil
	}
	out := make([]ExclusionChange, 0, len(*codes))
	for _, c := range *codes {
		out = append(out, ExclusionChange{Kind: "mcc", Value: c})
	}
	return out
}

func qualifiedAsExclusions(quals *[]SnapshotQualified) []ExclusionChange {
	if quals == nil {
		return nil
	}
	out := make([]ExclusionChange, 0, len(*quals))
	for _, q := range *quals {
		out = append(out, ExclusionChange{Kind: "mcc_qualified", Value: q.MCC, Note: qualifiedNote(q)})
	}
	return out
}

func textAsExclusions(kind string, values *[]string) []ExclusionChange {
	if values == nil {
		return nil
	}
	out := make([]ExclusionChange, 0, len(*values))
	for _, v := range *values {
		out = append(out, ExclusionChange{Kind: kind, Value: v})
	}
	return out
}

func descriptorsAsExclusions(descs *[]SnapshotDescriptor) []ExclusionChange {
	if descs == nil {
		return nil
	}
	out := make([]ExclusionChange, 0, len(*descs))
	for _, d := range *descs {
		out = append(out, ExclusionChange{Kind: "descriptor", Value: d.Value, Note: d.Note})
	}
	return out
}

// planExclusions diffs one kind; a nil `want` (kind absent from the
// snapshot) is untouched by contract, so callers pass nil through.
func planExclusions(plan *Plan, kind string, want []ExclusionChange, in PlanInput) {
	if want == nil {
		return
	}
	desired := map[string]ExclusionChange{}
	for _, e := range want {
		desired[ExclusionIdentity(e.Value, e.Note)] = e
	}
	have := in.Exclusions[kind]
	if len(have) == 0 && len(desired) > 0 {
		plan.ExclusionBaseline[kind] = true
	}
	for key, e := range desired {
		if _, ok := have[key]; !ok {
			plan.ExclusionAdds = append(plan.ExclusionAdds, e)
		}
	}
	for key := range have {
		if _, ok := desired[key]; !ok {
			value, note, _ := strings.Cut(key, "\x00")
			plan.ExclusionRemoves = append(plan.ExclusionRemoves, ExclusionChange{Kind: kind, Value: value, Note: note})
		}
	}
	sortExclusions(plan.ExclusionAdds)
	sortExclusions(plan.ExclusionRemoves)
}

func sortExclusions(list []ExclusionChange) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Kind != list[j].Kind {
			return list[i].Kind < list[j].Kind
		}
		if list[i].Value != list[j].Value {
			return list[i].Value < list[j].Value
		}
		return list[i].Note < list[j].Note
	})
}

// Render writes the human-readable plan — the ADR's review gate — through
// logf (developer diagnostics, English by convention).
func (p *Plan) Render(bank string, logf func(format string, args ...any)) {
	logf("%s — %s", bank, p.SourceID)
	if len(p.DictionaryAdds) > 0 {
		codes := make([]string, len(p.DictionaryAdds))
		for i, g := range p.DictionaryAdds {
			codes[i] = g.MCC
		}
		logf("dictionary: +%d (%s)", len(codes), strings.Join(codes, ", "))
	}
	byCat := map[string][3][]string{}
	collect := func(list []MembershipChange, slot int) {
		for _, m := range list {
			entry := byCat[m.Category.Title]
			entry[slot] = append(entry[slot], FormatCode(m.Code))
			byCat[m.Category.Title] = entry
		}
	}
	collect(p.Adds, 0)
	collect(p.Removes, 1)
	collect(p.NoteUpdates, 2)
	titles := make([]string, 0, len(byCat))
	for t := range byCat {
		titles = append(titles, t)
	}
	sort.Strings(titles)
	for _, t := range titles {
		e := byCat[t]
		parts := []string{}
		if len(e[0]) > 0 {
			parts = append(parts, "+"+strings.Join(e[0], ", "))
		}
		if len(e[1]) > 0 {
			parts = append(parts, "−"+strings.Join(e[1], ", "))
		}
		if len(e[2]) > 0 {
			parts = append(parts, fmt.Sprintf("%d note updates", len(e[2])))
		}
		logf("«%s»: %s", t, strings.Join(parts, "  "))
	}
	for _, e := range p.ExclusionAdds {
		logf("exclusions[%s] + %s%s", e.Kind, e.Value, noteSuffix(e.Note))
	}
	for _, e := range p.ExclusionRemoves {
		logf("exclusions[%s] − %s%s", e.Kind, e.Value, noteSuffix(e.Note))
	}
	if len(p.NewTitles) > 0 {
		logf("titles with no catalog row (no codes — journaled, not imported): %s",
			strings.Join(p.NewTitles, ", "))
	}
	for _, t := range sortedKeys(p.SkippedCodes) {
		logf("«%s»: skipped, not in dictionary: %s", t, strings.Join(p.SkippedCodes[t], ", "))
	}
	if len(p.UnknownCodes) > 0 {
		codes := make([]string, 0, len(p.UnknownCodes))
		for _, u := range p.UnknownCodes {
			codes = append(codes, FormatCode(u.Code))
		}
		sort.Strings(codes)
		logf("journaled as code_unknown (first time this bank names them): %s", strings.Join(codes, ", "))
	}
	if p.Empty() {
		logf("no changes — snapshot already applied")
	}
}

func noteSuffix(note string) string {
	if note == "" {
		return ""
	}
	if r := []rune(note); len(r) > 60 {
		note = string(r[:60]) + "…"
	}
	return " (" + note + ")"
}

func sortedKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
