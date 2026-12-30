package cashback

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sqkrv/sharespences/internal/vision"
)

func TestParseExtractedNumber(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"7", "7", true},
		{"1.5", "1.5", true},
		{"1,5", "1.5", true}, // RU keyboard / model comma decimal
		{"1%", "1", true},    // the model ignores «digits only» (run 2)
		{"1.5%", "1.5", true},
		{"2 000 ₽", "2000", true}, // ASCII space
		{"2 000", "2000", true},   // NBSP
		{"5 000 ₽", "5000", true}, // narrow NBSP
		{"до 5000", "5000", true},
		{"7.", "7", true},
		{"", "", false},
		{"пять", "", false},
	}
	for _, tc := range cases {
		got, ok := parseExtractedNumber(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseExtractedNumber(%q) = %q,%v want %q,%v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func reading(screen vision.Screen, slots *vision.Slots) *vision.Reading {
	return &vision.Reading{Screen: screen, Slots: slots}
}

func menuImage(rows ...vision.Row) RecognizedImage {
	return RecognizedImage{AttachmentID: uuid.New(), Reading: reading(vision.Screen{ScreenType: "menu", Rows: rows}, nil)}
}

func row(percent, title string) vision.Row {
	return vision.Row{Percent: percent, Title: title, State: "unchecked"}
}

func hasNote(notes []string, frag string) bool {
	for _, n := range notes {
		if strings.Contains(n, frag) {
			return true
		}
	}
	return false
}

// Scroll overlap collapses: the same normalized title across images is
// one row; Latin homoglyphs and case fold into the same key.
func TestBuildDraftMergesScrollOverlap(t *testing.T) {
	draft := BuildDraft([]RecognizedImage{
		menuImage(row("5", "Супермаркеты"), row("7", "Такси")),
		menuImage(row("7", "Tакси"), row("3", "Аптеки")), // Latin «T»
	}, nil, nil, "Альфа-Банк", nil)
	if len(draft.Rows) != 3 {
		t.Fatalf("rows = %d (%+v), want 3", len(draft.Rows), draft.Rows)
	}
	taxi := draft.Rows[1]
	if taxi.RawTitle != "Такси" || len(taxi.SourceImages) != 2 {
		t.Fatalf("taxi = %+v, want merged from images 1 and 2", taxi)
	}
	if taxi.Percent == nil || *taxi.Percent != "7" || taxi.NeedsReview {
		t.Fatalf("taxi = %+v, want clean percent 7", taxi)
	}
}

// The model sometimes leaves the row's percent in the title. Such a row is the
// same as the clean one from the next screenshot, and matches the catalog.
func TestBuildDraftDropsPercentFromTitle(t *testing.T) {
	catalog := []CatalogRow{{ID: 1, Title: "Такси", Kind: OfferRegular}, {ID: 2, Title: "Каршеринг", Kind: OfferRegular}}
	draft := BuildDraft([]RecognizedImage{
		menuImage(row("5", "5% Такси"), row("1.5", "1,5 % Каршеринг")),
		menuImage(row("5", "Такси")),
	}, catalog, nil, "", nil)
	if len(draft.Rows) != 2 {
		t.Fatalf("rows = %+v, want «Такси» merged and «Каршеринг»", draft.Rows)
	}
	for i, want := range []string{"Такси", "Каршеринг"} {
		if r := draft.Rows[i]; r.RawTitle != want || r.BankCategoryID == nil || r.NeedsReview {
			t.Errorf("row %d = %+v, want «%s» from the catalog", i, r, want)
		}
	}
}

func TestWithoutPercent(t *testing.T) {
	catalog := []CatalogRow{{ID: 1, Title: "1% на всё"}, {ID: 2, Title: "100% Газпром Бонус"}}
	for _, tc := range []struct{ title, percent, want, why string }{
		{"5% Детские товары", "5%", "Детские товары", "the row's own percent"},
		{"10%\u00a0МКБ Путешествия", "10", "МКБ Путешествия", "a no-break space"},
		{"100% Газпром Бонус", "100", "100% Газпром Бонус", "a catalog title"},
		{"1% на все покупки", "1", "1% на все покупки", "another spelling of a catalog title"},
		{"5% Такси", "7", "5% Такси", "a different percent"},
		{"5% Такси", "", "5% Такси", "no percent of its own"},
		{"5%", "5", "5%", "nothing else in the title"},
		{"36,6", "36.6", "36,6", "a number that is not a percent"},
	} {
		if got := withoutPercent(tc.title, tc.percent, catalog); got != tc.want {
			t.Errorf("withoutPercent(%q, %q) = %q, want %q (%s)", tc.title, tc.percent, got, tc.want, tc.why)
		}
	}
}

// Same title + different percent = surfaced conflict, never auto-resolved.
func TestBuildDraftSurfacesPercentConflict(t *testing.T) {
	draft := BuildDraft([]RecognizedImage{
		menuImage(row("5", "Такси")),
		menuImage(row("7", "Такси")),
	}, nil, nil, "", nil)
	r := draft.Rows[0]
	if r.Percent != nil || !r.NeedsReview {
		t.Fatalf("row = %+v, want nil percent + needs_review", r)
	}
	if len(r.ConflictPercents) != 2 || r.ConflictPercents[0] != "5" || r.ConflictPercents[1] != "7" {
		t.Fatalf("conflicts = %v, want [5 7]", r.ConflictPercents)
	}
}

// «120%» prefills AND flags — never silently dropped (plan phase 2 step 1).
func TestBuildDraftFlagsOutOfRangePercent(t *testing.T) {
	draft := BuildDraft([]RecognizedImage{menuImage(row("120", "Ошибка"))}, nil, nil, "", nil)
	r := draft.Rows[0]
	if r.Percent == nil || *r.Percent != "120" || !r.NeedsReview {
		t.Fatalf("row = %+v, want percent 120 prefetched with needs_review", r)
	}
}

func TestBuildDraftKeepsUnparseableRaw(t *testing.T) {
	draft := BuildDraft([]RecognizedImage{menuImage(row("пять", "Кафе"))}, nil, nil, "", nil)
	r := draft.Rows[0]
	if r.Percent != nil || r.RawPercent != "пять" || !r.NeedsReview {
		t.Fatalf("row = %+v, want nil percent, raw kept, needs_review", r)
	}
}

func TestBuildDraftNormalizesCosmetics(t *testing.T) {
	img := menuImage(vision.Row{Percent: "1,5%", Title: "Все покупки", Cap: "2 000 ₽", State: "unchecked"})
	draft := BuildDraft([]RecognizedImage{img}, nil, nil, "", nil)
	r := draft.Rows[0]
	if r.Percent == nil || *r.Percent != "1.5" || r.CapValue == nil || *r.CapValue != "2000" {
		t.Fatalf("row = %+v, want 1.5 / 2000", r)
	}
	if r.RawPercent != "1,5%" || r.RawCap != "2 000 ₽" {
		t.Fatalf("raw strings not kept verbatim: %+v", r)
	}
	if r.NeedsReview {
		t.Fatalf("cosmetic normalisation must not flag review: %+v", r)
	}
}

// Two барабан cards → ONE kind=super row, latest wins, pre-ticked
// (invariants 5 and 5a).
func TestBuildDraftWheelLatestWins(t *testing.T) {
	wheel := func(percent, title string) RecognizedImage {
		return RecognizedImage{AttachmentID: uuid.New(), Reading: reading(vision.Screen{
			ScreenType: "wheel_result",
			Rows:       []vision.Row{{Percent: percent, Title: title, State: "unknown"}},
		}, nil)}
	}
	draft := BuildDraft([]RecognizedImage{wheel("5", "Такси"), wheel("7", "Рестораны")}, nil, nil, "", nil)
	if len(draft.Rows) != 1 {
		t.Fatalf("rows = %+v, want exactly one super row", draft.Rows)
	}
	r := draft.Rows[0]
	if r.Kind != "super" || r.RawTitle != "Рестораны" || r.Percent == nil || *r.Percent != "7" || !r.Checked {
		t.Fatalf("row = %+v, want latest wheel (Рестораны 7) as pre-ticked super", r)
	}
}

func TestBuildDraftChecksStateHint(t *testing.T) {
	img := menuImage(vision.Row{Percent: "5", Title: "Аптеки", State: "checked"}, row("3", "Кафе"))
	draft := BuildDraft([]RecognizedImage{img}, nil, nil, "", nil)
	if !draft.Rows[0].Checked || draft.Rows[1].Checked {
		t.Fatalf("rows = %+v, want only Аптеки pre-ticked", draft.Rows)
	}
}

// row_kind ≠ category never prefills (invariant 2, decision 2 —
// slot modifiers are ignored, not harvested), but is not silently lost.
func TestBuildDraftDropsNonCategoryRows(t *testing.T) {
	img := menuImage(
		vision.Row{Percent: "1", Title: "4 категории кешбэка вместо 3", State: "unchecked", RowKind: "slot_modifier"},
		row("5", "Супермаркеты"),
	)
	draft := BuildDraft([]RecognizedImage{img}, nil, nil, "", nil)
	if len(draft.Rows) != 1 || draft.Rows[0].RawTitle != "Супермаркеты" {
		t.Fatalf("rows = %+v, want the slot modifier dropped", draft.Rows)
	}
	if !hasNote(draft.Notes, "4 категории кешбэка вместо 3") {
		t.Fatalf("notes = %v, want the dropped row named", draft.Notes)
	}
}

// A tile cut off by the screen edge shows its percent and no title. The next
// screenshot has it whole, so the cut reading adds nothing.
func TestBuildDraftDropsRowsWithoutTitle(t *testing.T) {
	img := menuImage(row("7", "Книги"), row("7", ""), row("7", " "), row("До 100%", "До 100%"), row("10%", "10%"), row("5", "36,6"))
	draft := BuildDraft([]RecognizedImage{img}, nil, nil, "", nil)
	if len(draft.Rows) != 2 || draft.Rows[0].RawTitle != "Книги" || draft.Rows[1].RawTitle != "36,6" {
		t.Fatalf("rows = %+v, want only the two with a title", draft.Rows)
	}
}

func TestBuildDraftSlotGrammar(t *testing.T) {
	total := RecognizedImage{AttachmentID: uuid.New(), Reading: reading(
		vision.Screen{ScreenType: "menu", Rows: []vision.Row{row("5", "Такси")}},
		&vision.Slots{SourceText: "Выберите 4 категории", SlotCount: 4},
	)}
	if got, _ := resolveSlots([]RecognizedImage{total}); got == nil || *got != 4 {
		t.Fatalf("total grammar = %v, want 4", got)
	}

	remaining := RecognizedImage{AttachmentID: uuid.New(), Reading: reading(
		vision.Screen{ScreenType: "menu", Rows: []vision.Row{
			{Percent: "5", Title: "Такси", State: "checked"},
			{Percent: "3", Title: "Кафе", State: "checked"},
			{Percent: "2", Title: "Аптеки", State: "unchecked"},
		}},
		&vision.Slots{SourceText: "Выберите ещё 2 категории", SlotCount: 2},
	)}
	if got, _ := resolveSlots([]RecognizedImage{remaining}); got == nil || *got != 4 {
		t.Fatalf("remaining grammar = %v, want 2 + 2 checked = 4", got)
	}

	english := RecognizedImage{AttachmentID: uuid.New(), Reading: reading(
		vision.Screen{ScreenType: "menu", Rows: []vision.Row{{Percent: "5", Title: "Taxi", State: "checked"}}},
		&vision.Slots{SourceText: "Select 4 more out of 14", SlotCount: 4},
	)}
	// The pool size (14) must never leak into the count (spec: a Яндекс
	// screenshot must not prefill max_categories = 14).
	if got, _ := resolveSlots([]RecognizedImage{english}); got == nil || *got != 5 {
		t.Fatalf("remaining-of-pool = %v, want 4 + 1 checked = 5", got)
	}
}

func TestBuildDraftSlotDisagreementSurfaces(t *testing.T) {
	imgAt := func(count int) RecognizedImage {
		return RecognizedImage{AttachmentID: uuid.New(), Reading: reading(
			vision.Screen{ScreenType: "menu"},
			&vision.Slots{SourceText: "Выберите категории", SlotCount: count},
		)}
	}
	draft := BuildDraft([]RecognizedImage{imgAt(4), imgAt(5)}, nil, nil, "", nil)
	if draft.SlotCount != nil {
		t.Fatalf("slot = %v, want nil on disagreement", *draft.SlotCount)
	}
	if len(draft.SlotCandidates) != 2 || draft.SlotCandidates[0].Value != 4 || draft.SlotCandidates[1].Value != 5 {
		t.Fatalf("candidates = %+v", draft.SlotCandidates)
	}
}

func TestBuildDraftCatalogMatching(t *testing.T) {
	canonical := int64(31)
	catalog := []CatalogRow{
		{ID: 1, Title: "Такси", CanonicalCategoryID: &canonical, Kind: OfferRegular},
		{ID: 2, Title: "Альфа-Пятница", Kind: OfferSpecial},
	}
	aliases := []Alias{{CanonicalCategoryID: 42, RawTitle: "Продукты"}}
	img := menuImage(
		vision.Row{Percent: "7", Title: "Tакси", State: "unchecked", CatalogMatch: "Такси"}, // model matched
		vision.Row{Percent: "5", Title: "альфа-пятница", State: "unchecked"},                // Go-side title match
		row("3", "Продукты"),        // alias hit
		row("2", "Новая категория"), // genuinely new
	)
	draft := BuildDraft([]RecognizedImage{img}, catalog, aliases, "", nil)

	taxi := draft.Rows[0]
	if taxi.BankCategoryID == nil || *taxi.BankCategoryID != 1 || taxi.CatalogTitle == nil || *taxi.CatalogTitle != "Такси" {
		t.Fatalf("taxi = %+v, want bank_category 1 via the model's catalog_match", taxi)
	}
	if taxi.RawTitle != "Tакси" {
		t.Fatalf("raw_title = %q — must stay verbatim as shown (invariant 3)", taxi.RawTitle)
	}
	if taxi.CanonicalCategoryID != nil {
		t.Fatalf("taxi = %+v — catalog matches send bank_category_id ALONE, no alias write", taxi)
	}

	friday := draft.Rows[1]
	if friday.BankCategoryID == nil || *friday.BankCategoryID != 2 || friday.Kind != "special" {
		t.Fatalf("friday = %+v, want catalog row 2 with its special kind", friday)
	}

	products := draft.Rows[2]
	if products.CanonicalCategoryID == nil || *products.CanonicalCategoryID != 42 || products.BankCategoryID != nil {
		t.Fatalf("products = %+v, want canonical 42 from the existing alias", products)
	}

	fresh := draft.Rows[3]
	if fresh.BankCategoryID != nil || fresh.CanonicalCategoryID != nil {
		t.Fatalf("fresh = %+v, want no mapping for a new title", fresh)
	}
}

// A catalog_match naming a title the catalog lacks is a model
// hallucination — dropped, then ordinary matching proceeds.
func TestBuildDraftBogusCatalogMatchIgnored(t *testing.T) {
	img := menuImage(vision.Row{Percent: "5", Title: "Кафе", State: "unchecked", CatalogMatch: "Несуществующая"})
	draft := BuildDraft([]RecognizedImage{img}, []CatalogRow{{ID: 9, Title: "Кафе"}}, nil, "", nil)
	r := draft.Rows[0]
	if r.BankCategoryID == nil || *r.BankCategoryID != 9 || r.CatalogTitle == nil || *r.CatalogTitle != "Кафе" {
		t.Fatalf("row = %+v, want the direct title match to win over the bogus catalog_match", r)
	}
}

func TestBuildDraftCompletenessWarning(t *testing.T) {
	no, yes := false, true
	headless := RecognizedImage{AttachmentID: uuid.New(), Reading: reading(vision.Screen{
		ScreenType: "menu", Rows: []vision.Row{row("5", "Такси")}, HasHeader: &no, HasFooterButton: &no,
	}, nil)}
	draft := BuildDraft([]RecognizedImage{headless}, nil, nil, "", nil)
	if !hasNote(draft.Notes, "часть категорий не попала") {
		t.Fatalf("notes = %v, want the completeness warning", draft.Notes)
	}

	withHeader := RecognizedImage{AttachmentID: uuid.New(), Reading: reading(vision.Screen{
		ScreenType: "menu", Rows: []vision.Row{row("5", "Такси")}, HasHeader: &yes,
	}, nil)}
	draft = BuildDraft([]RecognizedImage{headless, withHeader}, nil, nil, "", nil)
	if hasNote(draft.Notes, "часть категорий не попала") {
		t.Fatalf("notes = %v, header present — no warning", draft.Notes)
	}
}

func TestBuildDraftSummaryHint(t *testing.T) {
	img := RecognizedImage{AttachmentID: uuid.New(), Reading: reading(vision.Screen{
		ScreenType: "summary", Rows: []vision.Row{{Percent: "5", Title: "Такси", State: "checked"}},
	}, nil)}
	draft := BuildDraft([]RecognizedImage{img}, nil, nil, "", nil)
	if len(draft.Rows) != 1 {
		t.Fatalf("rows = %+v — a summary still prefills its rows (never rejected)", draft.Rows)
	}
	if !hasNote(draft.Notes, "уже выбранных категорий") {
		t.Fatalf("notes = %v, want the summary hint", draft.Notes)
	}
}

// The warning fires on positive evidence only: the guess has to look like
// a DIFFERENT known bank. Anything unreadable is silence by design — the
// model's bank field is measurably unreliable, and a false
// positive on the first real run («ozon банк» vs a client «Озон Банк»).
func TestBuildDraftBankMismatch(t *testing.T) {
	seeded := []string{"Альфа-Банк", "ВТБ", "Ozon Банк", "Яндекс Пэй", "Газпромбанк", "МКБ", "СберБанк", "Т-Банк"}
	others := func(chosen string) []string {
		var out []string
		for _, b := range seeded {
			if b != chosen {
				out = append(out, b)
			}
		}
		return out
	}
	draftFor := func(guess, chosen string) RecognitionDraftDTO {
		img := RecognizedImage{AttachmentID: uuid.New(), Reading: reading(vision.Screen{
			ScreenType: "menu", Bank: guess, Rows: []vision.Row{row("5", "Такси")},
		}, nil)}
		return BuildDraft([]RecognizedImage{img}, nil, nil, chosen, others(chosen))
	}

	quiet := []struct{ guess, chosen, why string }{
		{"ozon банк", "Ozon Банк", "the reported false positive — Latin/Cyrillic mix of the same name"},
		{"Ozon Bank", "Ozon Банк", "fully-Latin reading of the same bank"},
		{"Альфа Банк", "Альфа-Банк", "hyphen only"},
		{"T-BANK", "Т-Банк", "Latin transliteration — unreadable, must stay silent, not warn"},
		{"SELECT PLUSES", "Альфа-Банк", "a header mistaken for a bank name (measured in run 3)"},
		{"", "Альфа-Банк", "no guess at all"},
		{"ВТБ Путешествия", "ВТБ", "a row title containing the right bank"},
	}
	for _, c := range quiet {
		if d := draftFor(c.guess, c.chosen); hasNote(d.Notes, "другого банка") {
			t.Errorf("guess %q vs %q warned (%s): %v", c.guess, c.chosen, c.why, d.Notes)
		}
	}

	loud := []struct{ guess, chosen, want string }{
		{"Альфа Банк", "Т-Банк", "Альфа-Банк"},
		{"Ozon Банк", "Альфа-Банк", "Ozon Банк"},
		{"Газпромбанк", "МКБ", "Газпромбанк"},
	}
	for _, c := range loud {
		d := draftFor(c.guess, c.chosen)
		if !hasNote(d.Notes, "другого банка") {
			t.Errorf("guess %q vs %q should warn: %v", c.guess, c.chosen, d.Notes)
		}
		if !hasNote(d.Notes, c.want) {
			t.Errorf("guess %q vs %q should name %q: %v", c.guess, c.chosen, c.want, d.Notes)
		}
	}

	// Without a bank list there is nothing to be positive about.
	img := RecognizedImage{AttachmentID: uuid.New(), Reading: reading(vision.Screen{
		ScreenType: "menu", Bank: "Альфа Банк", Rows: []vision.Row{row("5", "Такси")},
	}, nil)}
	if d := BuildDraft([]RecognizedImage{img}, nil, nil, "Т-Банк", nil); hasNote(d.Notes, "другого банка") {
		t.Errorf("no bank list must mean no warning: %v", d.Notes)
	}
}

func TestBuildDraftNotRelevantAndSkipped(t *testing.T) {
	skipped := RecognizedImage{AttachmentID: uuid.New(), SkipNote: "не удалось декодировать (HEIC)"}
	irrelevant := RecognizedImage{AttachmentID: uuid.New(), Reading: reading(vision.Screen{
		ScreenType: "not_relevant", Rows: []vision.Row{row("5", "Мусор")},
	}, nil)}
	draft := BuildDraft([]RecognizedImage{skipped, irrelevant, menuImage(row("5", "Такси"))}, nil, nil, "", nil)
	if len(draft.Rows) != 1 {
		t.Fatalf("rows = %+v, want only the menu row", draft.Rows)
	}
	if !draft.Images[0].Skipped || draft.Images[0].Note == "" {
		t.Fatalf("images[0] = %+v, want skipped with note", draft.Images[0])
	}
	if !draft.Images[1].Skipped || draft.Images[1].ScreenType != "not_relevant" {
		t.Fatalf("images[1] = %+v", draft.Images[1])
	}
}

// ВТБ lists «АЗС» TWICE: 3% among the offered rows and 5% under «Уже
// действующая выгода» (granted за хранение остатков, its own 25.07–23.08
// window). The two land in different screenshots, so only the section
// heading separates them — keyed on the title alone they collapsed into
// one row with a fabricated «3 / 5» percent conflict, and the granted row
// prefilled as regular, where ticking it would burn one of ВТБ's 3 slots.
func TestBuildDraftGrantedSectionSplitsSameTitle(t *testing.T) {
	offered := menuImage(vision.Row{
		Percent: "3", Title: "АЗС", State: "unchecked",
		Section: "Основные категории кешбэка", Subtitle: "Оплата топлива и сопутствующих товаров",
	})
	granted := menuImage(vision.Row{
		Percent: "5", Title: "АЗС", State: "unknown",
		Section: "Уже действующая выгода", Subtitle: "За хранение остатков",
	})
	draft := BuildDraft([]RecognizedImage{offered, granted}, nil, nil, "ВТБ", nil)
	if len(draft.Rows) != 2 {
		t.Fatalf("rows = %+v, want two «АЗС» rows", draft.Rows)
	}
	a, b := draft.Rows[0], draft.Rows[1]
	if a.Kind != string(OfferRegular) || a.Percent == nil || *a.Percent != "3" || a.Checked {
		t.Errorf("offered row = %+v, want regular 3%% unticked", a)
	}
	if a.Subtitle != "Оплата топлива и сопутствующих товаров" {
		t.Errorf("offered subtitle = %q", a.Subtitle)
	}
	// Granted, condition-gated and time-boxed → special: slot-free and
	// ranked, never a comparison candidate (spec invariant 6).
	if b.Kind != string(OfferSpecial) || b.Percent == nil || *b.Percent != "5" {
		t.Errorf("granted row = %+v, want special 5%%", b)
	}
	if !b.Checked {
		t.Errorf("granted row = %+v, want pre-ticked — «уже действующая» is the bank stating it is live", b)
	}
	if b.Subtitle != "За хранение остатков" {
		t.Errorf("granted subtitle = %q", b.Subtitle)
	}
	for _, r := range draft.Rows {
		if r.NeedsReview || len(r.ConflictPercents) != 0 {
			t.Errorf("row %+v: two genuine rows must not read as a conflict", r)
		}
	}
}

// The last offered row stands right above «Уже действующая выгода», and a
// reading can put it under that heading. The screenshot that shows it among
// the offered rows decides: one row, regular and unticked.
func TestBuildDraftMisplacedGrantedRowStaysOffered(t *testing.T) {
	fitness := vision.Row{Percent: "5", Title: "Фитнес", State: "unchecked", Subtitle: "Оплата в фитнес-клубах"}
	offered := vision.Row{Percent: "3", Title: "Wildberries", Cap: "500", State: "unchecked", Subtitle: "Покупки на сайте и в"}
	misplaced := offered
	misplaced.Section = "Уже действующая выгода"
	misplaced.Subtitle = "Покупки на сайте и в приложении партнера"

	scrolled, end := menuImage(fitness, offered), menuImage(misplaced)
	for _, images := range [][]RecognizedImage{{scrolled, end}, {end, scrolled}} {
		draft := BuildDraft(images, nil, nil, "ВТБ", nil)
		if len(draft.Rows) != 2 {
			t.Fatalf("rows = %+v, want «Фитнес» and one «Wildberries»", draft.Rows)
		}
		for _, r := range draft.Rows {
			if r.Kind != string(OfferRegular) || r.Checked || r.NeedsReview {
				t.Errorf("row = %+v, want regular, unticked, nothing to review", r)
			}
			if r.RawTitle == "Wildberries" && r.Subtitle != misplaced.Subtitle {
				t.Errorf("subtitle = %q, want the fuller one", r.Subtitle)
			}
		}
	}
}

// The other way round: the next screenshot starts below the heading, so a
// granted row comes back without its section. It is still one granted row.
func TestBuildDraftGrantedRowBelowScrolledHeading(t *testing.T) {
	granted := func(section, percent, title string) vision.Row {
		return vision.Row{Percent: percent, Title: title, State: "unknown", Section: section, Subtitle: "За хранение остатков"}
	}
	const heading = "Уже действующая выгода"
	draft := BuildDraft([]RecognizedImage{
		menuImage(row("3", "Такси"), granted(heading, "5", "АЗС"), granted(heading, "7", "Аптеки")),
		menuImage(granted("", "5", "АЗС"), granted("", "7", "Аптеки")),
	}, nil, nil, "ВТБ", nil)
	if len(draft.Rows) != 3 {
		t.Fatalf("rows = %+v, want three", draft.Rows)
	}
	for _, r := range draft.Rows[1:] {
		if r.Kind != string(OfferSpecial) || !r.Checked {
			t.Errorf("row = %+v, want one pre-ticked special row", r)
		}
	}
}

// Same title and percent, but the grey lines tell two benefits apart.
func TestBuildDraftGrantedTwinAtSamePercentStays(t *testing.T) {
	draft := BuildDraft([]RecognizedImage{
		menuImage(row("3", "Такси"), vision.Row{Percent: "5", Title: "АЗС", State: "unchecked", Subtitle: "Оплата топлива"}),
		menuImage(vision.Row{Percent: "5", Title: "АЗС", State: "unknown", Section: "Уже действующая выгода", Subtitle: "За хранение остатков"}),
	}, nil, nil, "ВТБ", nil)
	if len(draft.Rows) != 3 || draft.Rows[1].Kind != string(OfferRegular) || draft.Rows[2].Kind != string(OfferSpecial) {
		t.Fatalf("rows = %+v, want the offered and the granted «АЗС» apart", draft.Rows)
	}
}

// A heading is not by itself a grant: Альфа's «Сервисы Альфа-Банка» rows
// are ordinary selectable categories (2026-07-21). An unknown section
// must default to regular, never to a slot-free grant.
func TestBuildDraftOrdinarySectionStaysRegular(t *testing.T) {
	draft := BuildDraft([]RecognizedImage{menuImage(vision.Row{
		Percent: "5", Title: "Альфа-Тревел", State: "unchecked", Section: "Сервисы Альфа-Банка",
	})}, nil, nil, "", nil)
	if r := draft.Rows[0]; r.Kind != string(OfferRegular) || r.Checked {
		t.Fatalf("row = %+v, want an ordinary unticked regular row", r)
	}
}

// Fallback when no section separates them: one screenshot lists each
// visible row once, so the same title twice in the SAME image at a
// different percent is two offers — split, both flagged. Across images
// the identical pair stays a conflict (TestBuildDraftSurfacesPercentConflict):
// there it is one row read twice.
func TestBuildDraftSplitsSameImageDuplicate(t *testing.T) {
	draft := BuildDraft([]RecognizedImage{menuImage(row("3", "АЗС"), row("5", "АЗС"))}, nil, nil, "", nil)
	if len(draft.Rows) != 2 {
		t.Fatalf("rows = %+v, want both «АЗС» rows", draft.Rows)
	}
	for i, r := range draft.Rows {
		want := []string{"3", "5"}[i]
		if r.Percent == nil || *r.Percent != want {
			t.Errorf("row %d = %+v, want percent %s", i, r, want)
		}
		if len(r.ConflictPercents) != 0 {
			t.Errorf("row %d = %+v, want a split, not a conflict", i, r)
		}
		if !r.NeedsReview || !hasNote(r.ReviewNotes, "две строки") {
			t.Errorf("row %d = %+v, want the ambiguity surfaced", i, r)
		}
	}
}

// Scroll overlap still merges when the percent repeats, and the subtitle
// survives from whichever screenshot caught it.
func TestBuildDraftCarriesSubtitleAcrossOverlap(t *testing.T) {
	cut := menuImage(vision.Row{Percent: "15", Title: "Театры и кино", State: "unchecked"})
	full := menuImage(vision.Row{
		Percent: "15", Title: "Театры и кино", State: "unchecked",
		Subtitle: "Покупка билетов в театры и кинотеатры",
	})
	draft := BuildDraft([]RecognizedImage{cut, full}, nil, nil, "", nil)
	if len(draft.Rows) != 1 {
		t.Fatalf("rows = %+v, want one merged row", draft.Rows)
	}
	if r := draft.Rows[0]; r.Subtitle != "Покупка билетов в театры и кинотеатры" || r.NeedsReview {
		t.Fatalf("row = %+v, want the subtitle kept and no review flag", r)
	}
}

// A row at the edge of the screen shows only part of its subtitle: the fuller
// one wins, whichever screenshot comes first.
func TestBuildDraftKeepsFullerSubtitle(t *testing.T) {
	const full = "Пополнение проездных карт, оплата проезда в общественном транспорте"
	img := func(subtitle string) RecognizedImage {
		return menuImage(vision.Row{Percent: "5", Title: "Городской транспорт", Subtitle: subtitle, State: "unchecked"})
	}
	cut := img("Пополнение проездных карт, оплата проезда в")
	for _, images := range [][]RecognizedImage{{cut, img(full)}, {img(full), cut}} {
		draft := BuildDraft(images, nil, nil, "", nil)
		if len(draft.Rows) != 1 || draft.Rows[0].Subtitle != full {
			t.Errorf("rows = %+v, want one row with the full subtitle", draft.Rows)
		}
	}
}

// bank_category is unique on (bank_id, title), so ВТБ holds ONE «АЗС»
// row and the granted twin reuses it for traceability (2026-07-31). The
// match must not pull the catalog's kind=regular back over the granted
// row's special — that would hand it a slot again.
func TestBuildDraftGrantedRowKeepsKindOverCatalog(t *testing.T) {
	catalog := []CatalogRow{{ID: 42, Title: "АЗС", Kind: OfferRegular}}
	draft := BuildDraft([]RecognizedImage{menuImage(vision.Row{
		Percent: "5", Title: "АЗС", State: "unknown",
		Section: "Уже действующая выгода", Subtitle: "За хранение остатков",
	})}, catalog, nil, "ВТБ", nil)
	r := draft.Rows[0]
	if r.BankCategoryID == nil || *r.BankCategoryID != 42 {
		t.Fatalf("row = %+v, want the ordinary catalog row for traceability", r)
	}
	if r.Kind != string(OfferSpecial) {
		t.Fatalf("row = %+v, the catalog kind must not overwrite a granted row", r)
	}
}

// A row without a printed limit sometimes comes back with its own percent as
// one, and «3 тыс.» parses as 3: neither may be saved as a limit in rubles.
func TestBuildDraftImplausibleCap(t *testing.T) {
	build := func(percent, limit string) RecognitionDraftDTO {
		return BuildDraft([]RecognizedImage{menuImage(vision.Row{Percent: percent, Title: "Такси", Cap: limit})}, nil, nil, "", nil)
	}
	for _, c := range []string{"5000", "до 5 000 кешбэка", "10 000 ₽", "1500,50 ₽"} {
		if r := build("30", c).Rows[0]; r.CapValue == nil || r.NeedsReview {
			t.Errorf("cap %q: row = %+v, want the limit without a note", c, r)
		}
	}
	if r := build("100", "100").Rows[0]; r.CapValue != nil || !r.NeedsReview {
		t.Errorf("a limit repeating the percent: row = %+v, want no limit and a note", r)
	}
	for _, c := range []string{"30", "3 тыс.", "до 100 тыс. ₽", "150к", "200 к ₽", "300 млн", "100.000 ₽", "100,000"} {
		draft := build("30", c)
		if r := draft.Rows[0]; r.CapValue != nil || !r.NeedsReview || !hasNote(r.ReviewNotes, "не похоже на лимит") {
			t.Errorf("cap %q: row = %+v, want no limit and a note", c, r)
		}
	}
}

// A paid category shows its price where others show nothing, and the model
// may repeat it as the limit.
func TestBuildDraftDropsPriceReadAsCap(t *testing.T) {
	d := BuildDraft([]RecognizedImage{{Reading: &vision.Reading{Screen: vision.Screen{ScreenType: "menu", Rows: []vision.Row{
		{Percent: "7", Title: "АЗС", Subtitle: "За 299 ₽", Cap: "299"},
		{Percent: "5", Title: "Техника", Subtitle: "За 1 199 ₽", Cap: "Кешбэк до 3 000 ₽"},
		{Percent: "5", Title: "Такси", Subtitle: "За\u00a01\u202f199\u00a0₽", Cap: "1 199"},
		{Percent: "1.5", Title: "Все остальные покупки", Subtitle: "За активы от 2 млн. ₽", Cap: "2000"},
	}}}}}, nil, nil, "", nil)
	want := []string{"", "3000", "", "2000"}
	for i, r := range d.Rows {
		got := ""
		if r.CapValue != nil {
			got = *r.CapValue
		}
		if got != want[i] {
			t.Errorf("%s: cap = %q, want %q", r.RawTitle, got, want[i])
		}
	}
	if d.Rows[0].RawCap != "" {
		t.Errorf("raw cap = %q, want the price gone", d.Rows[0].RawCap)
	}
}

func TestBuildDraftReadsMinPurchase(t *testing.T) {
	for subtitle, want := range map[string]string{
		"На покупки от 5 000 ₽":                                 "5000",
		"На\u00a0одну покупку онлайн от\u00a01\u202f000\u00a0₽": "1000",
		"При заказе от 2000 ₽ в приложении":                     "2000",
		"От 1 000 ₽": "1000",
		"Оплата топлива и сопутствующих товаров": "",
		"За сбережения от 50 000 ₽":              "",
		"На сумму покупок от 10 000 ₽":           "",
		"На покупки от 20 000 ₽ в месяц":         "",
		"От 250 000 ₽ на счетах":                 "",
		"Кешбэк до 3 000 ₽":                      "",
		"":                                       "",
	} {
		d := BuildDraft([]RecognizedImage{menuImage(vision.Row{Percent: "5", Title: "Одежда", Subtitle: subtitle})}, nil, nil, "", nil)
		got := ""
		if m := d.Rows[0].MinAmount; m != nil {
			got = *m
		}
		if got != want {
			t.Errorf("%q: min = %q, want %q", subtitle, got, want)
		}
	}
}
