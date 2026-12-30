package vision

import (
	"encoding/json"
	"strings"
)

// PromptVersion identifies the prompt+schema revision stored alongside
// results. Bump on ANY change here, and re-run the evaluation before
// shipping: recorded scores belong to one exact wording and stop being
// true of another.
const PromptVersion = "2026-12-30"

// rowPromptBase is bench.py ROW_PROMPT with three differences: an absent
// cap is an empty string, title_visible lets a row cut off by the screen
// edge go without a title (see RowSchema), and "До 100%" is spelled out,
// since the model otherwise repeats a neighbouring tile's percentage.
const rowPromptBase = `You are reading a screenshot from a Russian bank's mobile app — the screen where a user picks cashback categories for a period.

Extract, as JSON:

- screen_type:
  - "menu" — the picker with the offered category rows
  - "summary" — ONLY already-selected categories are listed, no unselected ones
  - "wheel_result" — a single large prize card with one big percentage (Альфа барабан суперкэшбека)
  - "not_relevant" — anything else
- bank — the bank's name as shown
- period_text — the month or end date in the header, verbatim ("на август", "май", "до 31.12"). Omit if absent.
- rows — EVERY category row visible, top to bottom. Per row:
  - percent — the number printed on this very row or tile ("7", "1.5"); for "До 100%" it is "100"
  - title_visible — false if the title is cut off by the edge of the screen or covered by the footer, so that only the percentage can be read (a section heading above it is not its title); otherwise true
  - title — the category name EXACTLY as printed, without the leading percentage. Empty string if title_visible is false
  - cap — the number alone, from a "Кешбэк до N ₽" chip or a "До N баллов" line under the title. Empty string if absent.
  - state — "checked" if its checkbox/circle is ticked or filled, else "unchecked", else "unknown"

Rules:
- Transcribe titles verbatim. Do not translate, correct or normalise them.
- Include merchant/brand rows (Tasty Coffee, М.Косметик, MODI) — they are ordinary rows.
- Do NOT include section headers, footer buttons, links, or non-category rows
  (e.g. "4 категории кешбэка вместо 3" is a slot modifier; a prize draw is not a category).
- Report only what is visible. Never invent a row.
`

// rowPromptExtra is the delta over the benchmarked prompt: has_header /
// has_footer_button feed the completeness warning (spec §7), row_kind is
// the safety net behind invariant 2 (a non-category row must never
// prefill), catalog_match is the constrained-vocabulary lever (spec §3),
// and subtitle/section separate a granted row from an offered one that
// happens to share its title (2026-07-31).
const rowPromptExtra = `
Also report, top-level:
- has_header — true if the picker's own header/title area is visible in this screenshot
- has_footer_button — true if a footer confirm button («Выбрать», «Продолжить») is visible

Also report, per row:
- subtitle — the grey line printed under the title, verbatim. Empty string if absent.
- section — the heading of the section this row belongs to, verbatim ("Уже действующая выгода", "Основные категории кешбэка"). Omit when the screen has no headings or none is visible. The heading itself is still NOT a row.

The same title may legitimately appear TWICE under different headings — a bank lists a category both among the ones you may pick and among the benefits you already have, at different percentages. Report both rows; never merge or drop one.

If a non-category row does end up in rows, mark it with row_kind: "slot_modifier", "mechanic" or "section_header"; ordinary rows may omit row_kind or use "category".
`

const vocabularyHeader = `
Known catalog titles for this bank:
`

const vocabularyFooter = `For each row whose category is one of the known titles above, also set catalog_match to that exact known title; use an empty string for rows not in the list. title itself must STAY verbatim as printed on screen.
`

// RowPrompt builds the row-pass prompt, injecting the bank's known
// catalog titles as a constrained vocabulary when available.
func RowPrompt(catalog []string) string {
	if len(catalog) == 0 {
		return rowPromptBase + rowPromptExtra
	}
	var b strings.Builder
	b.WriteString(rowPromptBase)
	b.WriteString(rowPromptExtra)
	b.WriteString(vocabularyHeader)
	for _, title := range catalog {
		b.WriteString("- ")
		b.WriteString(title)
		b.WriteByte('\n')
	}
	b.WriteString(vocabularyFooter)
	return b.String()
}

// SlotPrompt describes the wordings instead of quoting them. A small model
// asked about a screen that states no number answers with a quoted example.
// The subtitle line in rowPromptExtra quotes none for the same reason.
const SlotPrompt = `Look ONLY at the heading above the list and at the footer of this cashback category picker.
The heading may be a request or a question. How many categories does it let the user choose this period?

- source_text — copy, word for word, the text on this screenshot that states this number. Empty string if there is none.
- slot_count — the number:
  - a request to choose N categories: N
  - a request to choose N more: N (how many REMAIN; do not add the already-ticked rows)
  - a counter of chosen categories, "X of N": N
  - "N out of M", where M is the size of the menu: N, never M

On many screenshots the header is scrolled away and the footer is only a button. Then nothing states the number: source_text is an empty string and slot_count is 0.
Percentages and amounts in rubles are never this number.`

// noReason is the rung-3 suffix (bench.py NO_REASON): grammar off, prose
// forbidden.
const noReason = "\n\nRespond with ONLY the JSON object. No reasoning, no explanation, " +
	"no <think> tags, no prose before or after it."

// RowSchema is the benchmarked ROW_SCHEMA plus the additions above.
// Constrained decoding writes a row's fields in this order, and a small
// model that may skip cap skips it on rows that have both a subtitle and a
// «Кешбэк до N ₽» chip. So cap comes right after subtitle, and both are
// required, empty when absent; catalog_match too, or it is dropped in turn.
// additionalProperties:false is required by the hosted backend's structured
// outputs and harmless for Ollama's grammar.
//
// title_visible comes before title: without it the model makes up a title
// for a tile whose percentage is visible and title is not, whatever the
// prompt says. maxItems is about twice the longest screen and stops a run of
// empty rows, which otherwise fills the whole context; the hosted backend
// removes it (see anthropic.go).
var RowSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "screen_type": {"type": "string", "enum": ["menu", "summary", "wheel_result", "not_relevant"]},
    "bank": {"type": "string"},
    "period_text": {"type": "string"},
    "has_header": {"type": "boolean"},
    "has_footer_button": {"type": "boolean"},
    "rows": {"type": "array", "maxItems": 25, "items": {
      "type": "object",
      "additionalProperties": false,
      "properties": {
        "percent": {"type": "string"},
        "title_visible": {"type": "boolean"},
        "title": {"type": "string"},
        "subtitle": {"type": "string"},
        "cap": {"type": "string"},
        "state": {"type": "string", "enum": ["unchecked", "checked", "unknown"]},
        "section": {"type": "string"},
        "catalog_match": {"type": "string"},
        "row_kind": {"type": "string", "enum": ["category", "slot_modifier", "mechanic", "section_header"]}
      },
      "required": ["percent", "title_visible", "title", "subtitle", "cap", "state", "catalog_match"]}}
  },
  "required": ["screen_type", "bank", "rows"]
}`)

// SlotSchema is bench.py SLOT_SCHEMA, verbatim plus additionalProperties.
var SlotSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "source_text": {"type": "string"},
    "slot_count": {"type": "integer"}
  },
  "required": ["source_text", "slot_count"]
}`)
