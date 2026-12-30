package cashback

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/sqkrv/sharespences/internal/auth"
	"github.com/sqkrv/sharespences/internal/db"
	"github.com/sqkrv/sharespences/internal/vision"
)

// Decimal values travel as strings in the JSON API («5», «7.5», «1500») —
// exact, no float rounding, and huma schemas stay primitive.

func decToStr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.String()
	return &s
}

// Bounds on a money/percent field, both checked before the value can reach
// the driver. The columns are numeric(19,4), so nothing legitimate comes close
// to either limit — but shopspring's parser accepts a 500 000-digit integer
// and an exponent up to MaxInt32, and pgx then materialises whichever it gets
// as a big.Int while encoding the statement. Measured on this code: `1e-200000`
// cost 1.6 s of server time for a 40-byte body and was accepted (201); larger
// exponents do not come back at all, and http.Server sets no WriteTimeout, so
// nothing cuts the request off.
const (
	maxDecimalLen = 32  // digits a human types, with room to spare
	maxDecimalExp = 100 // numeric(19,4) needs -4..0
)

func strToDec(s *string, field string) (*decimal.Decimal, error) {
	if s == nil {
		return nil, nil
	}
	notANumber := huma.Error422UnprocessableEntity(fmt.Sprintf("%s: «%s» — не число", field, *s))
	if len(*s) > maxDecimalLen {
		return nil, notANumber
	}
	// RU keyboards type «1,5» — the comma is a decimal separator here.
	d, err := decimal.NewFromString(strings.ReplaceAll(*s, ",", "."))
	if err != nil {
		return nil, notANumber
	}
	if e := d.Exponent(); e < -maxDecimalExp || e > maxDecimalExp {
		return nil, notANumber
	}
	return &d, nil
}

func parseDate(s string, field string) (time.Time, error) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, huma.Error422UnprocessableEntity(fmt.Sprintf("%s: ожидается дата вида ГГГГ-ММ-ДД, получено «%s»", field, s))
	}
	return t, nil
}

func httpErr(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return huma.Error404NotFound("не найдено")
	case errors.Is(err, ErrSlotsExhausted),
		errors.Is(err, ErrAlreadySelected),
		errors.Is(err, ErrPeriodOverlap),
		errors.Is(err, ErrOfferRepeated):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, ErrBankCategoryExists), errors.Is(err, ErrBankCategoryInUse):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, ErrOutsidePeriod), errors.Is(err, ErrInvalidPeriod),
		errors.Is(err, ErrBankCategoryWrongBank), errors.Is(err, ErrRecognitionImages),
		errors.Is(err, ErrInvalidEmoji), errors.Is(err, ErrBankCategoryRequired),
		errors.Is(err, ErrPercentRequired), errors.Is(err, ErrNoCurrencyChoice):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, ErrRecognitionBusy):
		return huma.Error409Conflict(err.Error())
	// Vision failures must not surface as a bare 500 with no message:
	// backend absent/unreachable is honest degradation (manual entry
	// still works), a failed read is a per-job 422.
	case errors.Is(err, vision.ErrUnavailable):
		return huma.Error503ServiceUnavailable("распознавание сейчас недоступно — заполни период вручную")
	case errors.Is(err, vision.ErrFailed):
		return huma.Error422UnprocessableEntity("не удалось разобрать скриншот — попробуй другой снимок или заполни вручную")
	case errors.Is(err, vision.ErrBadImage):
		return huma.Error422UnprocessableEntity("файл не похож на скриншот с категориями")
	}
	return err
}

type ProgramDTO struct {
	ID                int64   `json:"id"`
	BankID            int32   `json:"bank_id"`
	BankName          string  `json:"bank_name,omitempty"`
	Name              string  `json:"name"`
	PeriodType        string  `json:"period_type"`
	SelectionMode     string  `json:"selection_mode"`
	CurrencyKind      string  `json:"currency_kind"`
	CurrencyChoice    bool    `json:"currency_choice,omitempty" doc:"the client chooses points or rubles for every month; currency_kind is what a month without a choice pays in"`
	PointsLabel       *string `json:"points_label,omitempty"`
	SelectionOpensDay *int32  `json:"selection_opens_day,omitempty"`
	// The two policy axes selection_mode does NOT capture (migration 00008):
	// Альфа is atomic yet allows mid-period adds, ВТБ/Озон are atomic and
	// lock after the first confirm.
	MidPeriodAdd string  `json:"mid_period_add" enum:"allowed,locked_after_first,paid,unknown"`
	Activation   string  `json:"activation" enum:"immediate,next_day,unknown"`
	Notes        *string `json:"notes,omitempty"`
	// What the program's points are worth. Display only: no total is ever
	// converted and no ranking reads these.
	PointsSummary   *string        `json:"points_summary,omitempty" doc:"One line on what a point is worth; absent for ruble programs"`
	PointsExpiry    *string        `json:"points_expiry,omitempty" doc:"When unspent points are lost"`
	PointsRulesURL  *string        `json:"points_rules_url,omitempty" doc:"The bank's own terms for its points"`
	PointsCheckedOn *string        `json:"points_checked_on,omitempty" format:"date" doc:"When the points terms were last compared with the bank's"`
	PointsUses      []PointsUseDTO `json:"points_uses,omitempty" doc:"Ways to spend the points. Rows sharing a title are one way with a rate per tariff"`
}

// PointsUseDTO is one way to spend a program's points.
type PointsUseDTO struct {
	Kind          string  `json:"kind" enum:"discount,rubles" doc:"discount = pays for a purchase, rubles = becomes money"`
	Title         string  `json:"title"`
	Tariff        *string `json:"tariff,omitempty" doc:"Who gets this rate; absent when everyone does"`
	RubPerPoint   string  `json:"rub_per_point" doc:"Rubles per point"`
	Condition     *string `json:"condition,omitempty"`
	Minimum       *string `json:"minimum,omitempty"`
	SpendingLimit *string `json:"spending_limit,omitempty"`
	Note          *string `json:"note,omitempty"`
}

func pointsUseDTO(u db.PointsUse) PointsUseDTO {
	return PointsUseDTO{
		Kind: u.Kind, Title: u.Title, Tariff: u.Tariff, RubPerPoint: u.RubPerPoint.String(),
		Condition: u.Condition, Minimum: u.Minimum, SpendingLimit: u.SpendingLimit, Note: u.Note,
	}
}

func programDTO(p db.CashbackProgram, bankName string) ProgramDTO {
	return ProgramDTO{
		ID: p.ID, BankID: p.BankID, BankName: bankName, Name: p.Name,
		PeriodType: string(p.PeriodType), SelectionMode: string(p.SelectionMode),
		CurrencyKind: string(p.CurrencyKind), CurrencyChoice: p.CurrencyChoice, PointsLabel: p.PointsLabel,
		SelectionOpensDay: p.SelectionOpensDay,
		MidPeriodAdd:      string(p.MidPeriodAdd), Activation: string(p.Activation),
		Notes:         p.Notes,
		PointsSummary: p.PointsSummary, PointsExpiry: p.PointsExpiry,
		PointsRulesURL: p.PointsRulesUrl, PointsCheckedOn: fmtDatePtr(p.PointsCheckedOn),
	}
}

type TierDTO struct {
	ID                 int64   `json:"id"`
	ProgramID          int64   `json:"program_id"`
	Name               string  `json:"name"`
	IsPaidSubscription bool    `json:"is_paid_subscription"`
	CapValue           *string `json:"cap_value,omitempty"`
	CapScope           string  `json:"cap_scope"`
	CapPerCategory     *string `json:"cap_per_category,omitempty"`
	MaxCategories      *int32  `json:"max_categories,omitempty"`
	Notes              *string `json:"notes,omitempty"`
}

func tierDTO(t db.ProgramTier) TierDTO {
	return TierDTO{
		ID: t.ID, ProgramID: t.ProgramID, Name: t.Name, IsPaidSubscription: t.IsPaidSubscription,
		CapValue: decToStr(t.CapValue), CapScope: string(t.CapScope),
		CapPerCategory: decToStr(t.CapPerCategory), MaxCategories: t.MaxCategories, Notes: t.Notes,
	}
}

type OfferPeriodDTO struct {
	ID                    int64   `json:"id"`
	BankClientID          int64   `json:"bank_client_id"`
	PeriodStart           string  `json:"period_start"`
	PeriodEnd             string  `json:"period_end"`
	MaxCategoriesOverride *int32  `json:"max_categories_override,omitempty"`
	CurrencyKind          *string `json:"currency_kind,omitempty" enum:"rub,points" doc:"the currency chosen for this period; absent = the program's own"`
}

func offerPeriodDTO(p db.OfferPeriod) OfferPeriodDTO {
	dto := OfferPeriodDTO{
		ID: p.ID, BankClientID: p.BankClientID,
		PeriodStart:           p.PeriodStart.Format("2006-01-02"),
		PeriodEnd:             p.PeriodEnd.Format("2006-01-02"),
		MaxCategoriesOverride: p.MaxCategoriesOverride,
	}
	if p.CurrencyKind.Valid {
		ck := string(p.CurrencyKind.CashbackCurrencyKind)
		dto.CurrencyKind = &ck
	}
	return dto
}

type categoryOfferBody struct {
	RawTitle            string  `json:"raw_title" minLength:"1"`
	CanonicalCategoryID *int64  `json:"canonical_category_id,omitempty"`
	BankCategoryID      *int64  `json:"bank_category_id,omitempty" doc:"the catalog row this menu row cites; required, but checked by the service so that its absence is answered in words"`
	Percent             *string `json:"percent,omitempty" doc:"above zero; required, but checked by the service so that its absence is answered in words"`
	Kind                string  `json:"kind,omitempty" enum:"regular,super,special" default:"regular"`
	Notes               *string `json:"notes,omitempty"`
	CapValue            *string `json:"cap_value,omitempty" doc:"per-offer КБ cap for the period (ВТБ «Кешбэк до N ₽»); static display, no tracking"`
	MinAmount           *string `json:"min_amount,omitempty" doc:"the smallest purchase the row pays for, in rubles («от 1 000 ₽»); above zero"`
}

type CategoryOfferDTO struct {
	ID                  int64      `json:"id"`
	OfferPeriodID       int64      `json:"offer_period_id"`
	RawTitle            string     `json:"raw_title"`
	CanonicalCategoryID *int64     `json:"canonical_category_id,omitempty"`
	BankCategoryID      int64      `json:"bank_category_id"`
	Percent             *string    `json:"percent,omitempty"`
	Kind                string     `json:"kind"`
	Notes               *string    `json:"notes,omitempty"`
	CapValue            *string    `json:"cap_value,omitempty"`
	MinAmount           *string    `json:"min_amount,omitempty"`
	SelectionID         *int64     `json:"selection_id,omitempty"`
	SelectedAt          *time.Time `json:"selected_at,omitempty"`
}

// OfferPeriodListItem is one row of the period list (needs a name so huma
// doesn't auto-name slice elements and collide). The fill counts let the
// month picker mark a client's month «заполнен/нет» from the list alone.
type OfferPeriodListItem struct {
	OfferPeriodDTO
	BankName      string `json:"bank_name"`
	OfferCount    int32  `json:"offer_count"`
	SelectedCount int32  `json:"selected_count"`
}

// HelperRowDTO is one menu row in the helper-context response.
type HelperRowDTO struct {
	CategoryOfferID int64           `json:"category_offer_id"`
	RawTitle        string          `json:"raw_title"`
	Percent         *string         `json:"percent,omitempty"`
	Kind            string          `json:"kind"`
	Selected        bool            `json:"selected"`
	Collisions      []CollisionDTO  `json:"collisions,omitempty"`
	Comparisons     []ComparisonDTO `json:"comparisons,omitempty"`
}

type CollisionDTO struct {
	BankName    string  `json:"bank_name"`
	ClientLabel string  `json:"client_label"`
	HolderLabel string  `json:"holder_label,omitempty"`
	Percent     *string `json:"percent,omitempty"`
	CapNote     string  `json:"cap_note,omitempty"`
	Message     string  `json:"message"`
}

type ComparisonDTO struct {
	BankName    string  `json:"bank_name"`
	ClientLabel string  `json:"client_label"`
	RawTitle    string  `json:"raw_title"`
	Percent     *string `json:"percent,omitempty"`
	Selected    bool    `json:"selected"`
}

type LookupEntryDTO struct {
	// BankClientID is absent when the row belongs to no single client: a
	// партнёрка recorded for a whole bank has none. It used to serialize as
	// 0, which a client could only tell from a real id by failing to find
	// it in the roster.
	BankClientID   int64   `json:"bank_client_id,omitempty" doc:"absent when the row belongs to no single client — a bank-wide партнёрка"`
	BankName       string  `json:"bank_name"`
	ClientLabel    string  `json:"client_label"`
	HolderLabel    string  `json:"holder_label,omitempty"`
	RawTitle       string  `json:"raw_title" doc:"the bank's own menu title — names the mechanic on marked super/special rows («Пятница»)"`
	Emoji          string  `json:"emoji,omitempty" doc:"the row's icon: its catalog row's, else the canonical's"`
	Kind           string  `json:"kind"` // regular | super | special | partner — all rank; the UI marks барабан/спец/партнёрку
	Percent        *string `json:"percent,omitempty"`
	CurrencyKind   string  `json:"currency_kind"`
	PointsLabel    string  `json:"points_label,omitempty"`
	CapValue       *string `json:"cap_value,omitempty"`
	CapPerCategory *string `json:"cap_per_category,omitempty"`
	CapScope       string  `json:"cap_scope,omitempty"`
	OfferCapValue  *string `json:"offer_cap_value,omitempty" doc:"per-offer cap (ВТБ «Кешбэк до N ₽»); display it over the tier cap"`
	PeriodStart    string  `json:"period_start"`
	PeriodEnd      string  `json:"period_end"`
	StackedRegular *string `json:"stacked_regular,omitempty" doc:"percent is a sum: the client's own monthly pick. Set together with stacked_super (invariant 6 amendment 2026-07-31)"`
	StackedSuper   *string `json:"stacked_super,omitempty" doc:"the барабан granted on top of that pick — mark the row «барабан» when this is set"`
	FriendName     string  `json:"friend_name,omitempty" doc:"карта друга («картой Стаса»); пусто — своя карта. Caps на карте друга не сериализуются никогда"`
	FriendUsername string  `json:"friend_username,omitempty"`
	// Партнёрка entries (kind=partner, v2 2026-08-06): the source row's id;
	// merchant scope in a category ranking means «только в „<raw_title>“»;
	// needs_activation ranks with a warning, never silently.
	PartnerID       int64   `json:"partner_id,omitempty"`
	PartnerScope    string  `json:"partner_scope,omitempty" enum:"merchant,category,"`
	NeedsActivation bool    `json:"needs_activation,omitempty"`
	MinAmount       *string `json:"min_amount,omitempty" doc:"a purchase below this earns nothing"`
	// The largest single purchase the bank counts, a public rule of its own
	// and not a cap: on a friend's card it is always the ordinary tariff's.
	PurchaseCeiling         *string `json:"purchase_ceiling,omitempty" doc:"the largest single purchase counted for cashback, in rubles; set by the MCC board and the merchant match"`
	PurchaseCeilingOver     string  `json:"purchase_ceiling_over,omitempty" enum:"excess,whole,unstated," doc:"excess: only the part above it earns nothing; whole: a purchase of this amount or more earns nothing; unstated: the bank does not say"`
	PurchaseCeilingOrdinary bool    `json:"purchase_ceiling_ordinary,omitempty" doc:"the bank's tariffs differ and this is the ordinary one: the card's own is not known"`
	PurchaseStep            int32   `json:"purchase_step,omitempty" doc:"only full steps of this many rubles are counted, per purchase; absent = the exact amount. Set by the MCC board"`
	RewardRounding          string  `json:"reward_rounding,omitempty" enum:"down,nearest," doc:"how the cashback of one purchase becomes a whole number; absent = it stays exact or the bank does not say. Set by the MCC board"`
	Condition               string  `json:"condition,omitempty" doc:"which purchases the bank's row for this shop pays for, in words"`
}

// FoundCategoryDTO is one bank category the search by name found.
type FoundCategoryDTO struct {
	ID           int64   `json:"id"`
	Title        string  `json:"title"`
	Emoji        string  `json:"emoji,omitempty"`
	BankName     string  `json:"bank_name"`
	Mine         bool    `json:"mine" doc:"the caller has this bank"`
	Offered      bool    `json:"offered" doc:"one of the caller's own menus has the category on the date asked"`
	Selected     bool    `json:"selected" doc:"and it is chosen there"`
	Percent      *string `json:"percent,omitempty" doc:"of the chosen offer, else of the best one"`
	CurrencyKind string  `json:"currency_kind,omitempty" enum:"rub,points,unknown"`
}

type CategorySearchDTO struct {
	Categories     []FoundCategoryDTO `json:"categories" doc:"own-title matches first"`
	CanonicalSlugs []string           `json:"canonical_slugs" doc:"general categories found through the banks' own titles, when none matches by its own"`
}

// CategoryMonthOfferDTO is a category as recorded for one of the caller's clients.
type CategoryMonthOfferDTO struct {
	LookupEntryDTO
	Selected bool `json:"selected"`
}

// CategoryCodeDTO is one code of a bank category.
type CategoryCodeDTO struct {
	MCC  string `json:"mcc"`
	Name string `json:"name"`
	Note string `json:"note,omitempty" doc:"the condition the bank puts on the code, in its own words"`
	Fold string `json:"fold,omitempty" enum:"airline,car_rental,hotel" doc:"the list is long and has many codes of single companies of this kind: show them as one row"`
}

// EcosystemCodeDTO is a code shared by the shops and services of one group of
// companies, so the category pays under it for some of them only.
type EcosystemCodeDTO struct {
	MCC      string   `json:"mcc"`
	Name     string   `json:"name"`
	Services []string `json:"services,omitempty" doc:"the services that count; absent when the bank names none"`
	Note     string   `json:"note,omitempty" doc:"the condition in the bank's own words"`
}

type CategoryShopDTO struct {
	ChainID int64  `json:"chain_id"`
	Name    string `json:"name"`
	Limited bool   `json:"limited" doc:"pays for some of the purchases only, which note names"`
	Note    string `json:"note,omitempty"`
}

// BankCategoryPageDTO is everything known of one bank category.
type BankCategoryPageDTO struct {
	ID             int64                   `json:"id"`
	Title          string                  `json:"title"`
	Emoji          string                  `json:"emoji,omitempty"`
	BankName       string                  `json:"bank_name"`
	IsCustom       bool                    `json:"is_custom"`
	Mine           bool                    `json:"mine" doc:"the caller has this bank"`
	MonthRecorded  bool                    `json:"month_recorded" doc:"the caller has a menu of this bank for today"`
	Offers         []CategoryMonthOfferDTO `json:"offers" doc:"the category in the caller's own menus on the date asked, the chosen first"`
	Codes          []CategoryCodeDTO       `json:"codes"`
	EcosystemCodes []EcosystemCodeDTO      `json:"ecosystem_codes"`
	Shops          []CategoryShopDTO       `json:"shops" doc:"chains the category pays in under any code"`
	AllPurchases   bool                    `json:"all_purchases" doc:"the category is for any purchase, so it has no codes of its own"`
	BankService    bool                    `json:"bank_service" doc:"pays through a service of the bank only"`
	CapturedOn     string                  `json:"captured_on,omitempty" doc:"YYYY-MM-DD the bank's list was read; absent when unknown"`
	SourceURL      string                  `json:"source_url,omitempty" doc:"the bank's published document"`
}

func bankCategoryPageDTO(p BankCategoryPage) BankCategoryPageDTO {
	dto := BankCategoryPageDTO{
		ID: p.Category.ID, Title: p.Category.Title, BankName: p.Category.BankName,
		Emoji:    rowEmoji(p.Category.Emoji, p.Category.CanonicalEmoji),
		IsCustom: p.Category.IsCustom, Mine: p.Category.Mine, MonthRecorded: p.MonthRecorded,
		Offers: []CategoryMonthOfferDTO{}, Codes: []CategoryCodeDTO{}, EcosystemCodes: []EcosystemCodeDTO{}, Shops: []CategoryShopDTO{},
		AllPurchases: p.Category.AllPurchases, BankService: p.Category.BankService,
		SourceURL: p.URL,
	}
	for _, o := range p.Offers {
		dto.Offers = append(dto.Offers, CategoryMonthOfferDTO{LookupEntryDTO: lookupEntryDTO(o.Entry), Selected: o.Selected})
	}
	for _, c := range p.Codes {
		code := fmt.Sprintf("%04d", c.MCC)
		if isEcosystemCode(c.MCC) {
			dto.EcosystemCodes = append(dto.EcosystemCodes, EcosystemCodeDTO{MCC: code, Name: c.Name, Services: listedServices(c.Note), Note: c.Note})
			continue
		}
		dto.Codes = append(dto.Codes, CategoryCodeDTO{MCC: code, Name: c.Name, Note: c.Note, Fold: c.Fold})
	}
	for _, s := range p.Shops {
		dto.Shops = append(dto.Shops, CategoryShopDTO(s))
	}
	if p.CapturedOn != nil {
		dto.CapturedOn = p.CapturedOn.Format(time.DateOnly)
	}
	return dto
}

func lookupEntryDTOPtr(e *LookupEntry) *LookupEntryDTO {
	if e == nil {
		return nil
	}
	dto := lookupEntryDTO(*e)
	return &dto
}

func availableEntryDTO(a AvailableEntry) AvailableEntryDTO {
	return AvailableEntryDTO{
		LookupEntryDTO: lookupEntryDTO(a.Entry),
		OfferID:        a.OfferID,
		Verdict:        string(a.Verdict), Activation: string(a.Activation),
	}
}

func availableEntryDTOPtr(a *AvailableEntry) *AvailableEntryDTO {
	if a == nil {
		return nil
	}
	dto := availableEntryDTO(*a)
	return &dto
}

func lookupEntryDTO(e LookupEntry) LookupEntryDTO {
	dto := LookupEntryDTO{
		BankClientID: e.ClientID, Kind: string(e.Kind), RawTitle: e.RawTitle, Emoji: e.Emoji,
		BankName: e.BankName, ClientLabel: e.ClientLabel, HolderLabel: e.HolderLabel, Percent: decToStr(e.Percent),
		CurrencyKind: string(e.CurrencyKind), PointsLabel: e.PointsLabel,
		CapValue: decToStr(e.CapValue), CapPerCategory: decToStr(e.CapPerCategory),
		CapScope: string(e.CapScope), OfferCapValue: decToStr(e.OfferCapValue),
		PeriodStart:    e.Period.Start.Format("2006-01-02"),
		PeriodEnd:      e.Period.End.Format("2006-01-02"),
		StackedRegular: decToStr(e.StackedRegular), StackedSuper: decToStr(e.StackedSuper),
		FriendName: e.FriendName, FriendUsername: e.FriendUsername,
		PartnerID: e.PartnerID, PartnerScope: string(e.PartnerScope), NeedsActivation: e.NeedsActivation,
		MinAmount:    decToStr(e.MinAmount),
		PurchaseStep: e.Step, RewardRounding: string(e.Rounding),
		Condition: e.Condition,
	}
	if e.Ceiling != nil {
		dto.PurchaseCeiling = decToStr(&e.Ceiling.Amount)
		dto.PurchaseCeilingOver = string(e.Ceiling.Over)
		dto.PurchaseCeilingOrdinary = e.Ceiling.Ordinary
	}
	return dto
}

// writtenBankCategoryDTO renders a row the caller just created or edited,
// resolving the canonical's title/slug/emoji the way the list endpoint does
// so the SPA can use the fresh row without refetching the catalog.
func writtenBankCategoryDTO(ctx context.Context, s *Service, bc db.BankCategory) BankCategoryDTO {
	out := BankCategoryDTO{
		ID: bc.ID, BankID: bc.BankID, Title: bc.Title, OtherSpelling: OtherSpelling(bc.Title),
		CanonicalCategoryID: bc.CanonicalCategoryID,
		Kind:                string(bc.Kind), Emoji: bc.Emoji, IsCustom: bc.IsCustom,
	}
	if bc.CanonicalCategoryID == nil {
		return out
	}
	cats, err := s.Q.ListCanonicalCategories(ctx)
	if err != nil {
		return out
	}
	for _, c := range cats {
		if c.ID == *bc.CanonicalCategoryID {
			out.CanonicalSlug, out.CanonicalTitleRu = &c.Slug, &c.TitleRu
			if out.Emoji == nil {
				out.Emoji = c.Emoji
			}
			break
		}
	}
	return out
}

// OverviewSingleDTO is one CB-01.e row: a category with no canonical, so
// nothing across banks compares with it — the bank's own services and the
// caller's own catalog rows. Merged per bank across держатели, which is why
// the members travel with the row: there is no lookup endpoint to expand a
// category that has no canonical slug.
type OverviewSingleDTO struct {
	Title         string              `json:"title"`
	Emoji         string              `json:"emoji,omitempty"`
	BankName      string              `json:"bank_name"`
	Ranked        []LookupEntryDTO    `json:"ranked,omitempty" doc:"selected rows for this category, ranked — the first is the row's headline"`
	AvailableRows []AvailableEntryDTO `json:"available_rows,omitempty" doc:"rows still pickable here; the headline (dashed) when nothing is selected, the rest inside the expansion"`
}

// AvailableEntryDTO is one S3b «Можно выбрать» row: an offered-but-unselected
// menu offer with a fact-based verdict (spec S3b, 2026-07-16). The verdict
// decides which list carries it: `available` holds the pickable three, the
// lookup boards' `blocked` holds slots_full/locked — dead ends this period
// (no bank lets a pick be removed mid-period), served since 2026-08-28 as
// «есть у банка, но не выбрано» rather than dropped. The feed drops them still.
type AvailableEntryDTO struct {
	LookupEntryDTO
	OfferID    int64  `json:"offer_id" doc:"category_offer id — «Отметить выбранной» posts the ordinary selection for it"`
	Verdict    string `json:"verdict" enum:"free,paid,unknown,slots_full,locked"`
	Activation string `json:"activation" enum:"immediate,next_day,unknown" doc:"next_day (МКБ): a fresh pick won't cover a purchase made right now"`
}

// ChainEntryDTO and ChainAvailableDTO are the MCC board's rows for a chain,
// which may charge under several codes.
type ChainEntryDTO struct {
	LookupEntryDTO
	ChainCodesDTO
}

type ChainAvailableDTO struct {
	AvailableEntryDTO
	ChainCodesDTO
}

// ChainCodesDTO says under which of the shop's codes a row pays.
type ChainCodesDTO struct {
	Codes      []string           `json:"codes,omitempty" doc:"the category holds only for these codes and the card could get another one; absent — it holds whichever code comes"`
	Also       []ChainCategoryDTO `json:"also,omitempty" doc:"the bank's other categories that pay the same on the same terms, each under its own codes"`
	CodeShare  *float64           `json:"code_share,omitempty" minimum:"0" maximum:"1" doc:"how often a payment gets one of the row's codes, by the records; the order of the rows is the percent times this. Absent — always"`
	AssumedMir bool               `json:"assumed_mir,omitempty" doc:"the card's payment system is not recorded, and the codes are those of a Мир card"`
}

type ChainCategoryDTO struct {
	RawTitle string   `json:"raw_title"`
	Emoji    string   `json:"emoji,omitempty"`
	Codes    []string `json:"codes"`
}

func chainCodesDTO(e ChainEntry) ChainCodesDTO {
	out := ChainCodesDTO{Codes: chainCodes(e.Codes), AssumedMir: e.AssumedMir}
	for _, a := range e.Also {
		out.Also = append(out.Also, ChainCategoryDTO{RawTitle: a.RawTitle, Emoji: a.Emoji, Codes: chainCodes(a.Codes)})
	}
	if e.Share != 0 {
		out.CodeShare = &e.Share
	}
	return out
}

type ChainBoardDTO struct {
	Ranked          []ChainEntryDTO     `json:"ranked,omitempty"`
	Available       []ChainAvailableDTO `json:"available,omitempty"`
	Blocked         []ChainAvailableDTO `json:"blocked,omitempty"`
	FriendAvailable []ChainAvailableDTO `json:"friend_available,omitempty"`
	Base            []ChainEntryDTO     `json:"base,omitempty"`
	Limited         []ShopCardDTO       `json:"limited,omitempty" doc:"the banks' rows that pay for some of the shop's purchases only; each names them in condition"`
}

// PointBasisDTO says what told a точка from the other shops of its ecosystem.
type PointBasisDTO struct {
	Code      string `json:"code,omitempty" doc:"the code written in the name the bank sees the точка under"`
	ChainID   int64  `json:"chain_id,omitempty" doc:"the chain it was judged as"`
	ChainName string `json:"chain_name,omitempty"`
	Unknown   bool   `json:"unknown,omitempty" doc:"nothing did, so no category answers for it"`
}

// ShopCardDTO is the top line of a shop's board, for a row of the search.
type ShopCardDTO struct {
	Place string        `json:"place,omitempty" enum:"offline,online,app,pickup" doc:"set when the best card differs by place"`
	State string        `json:"state" enum:"selected,available,partner,base" doc:"available — the category still has to be picked; base — «Кешбэк на всё»"`
	Entry ChainEntryDTO `json:"entry"`
}

type ChainCardsDTO struct {
	Chain int64         `json:"chain"`
	Cards []ShopCardDTO `json:"cards"`
}

type CodeCardDTO struct {
	Code string      `json:"code"`
	Card ShopCardDTO `json:"card"`
}

type ShopCardsDTO struct {
	Chains []ChainCardsDTO `json:"chains" doc:"chains no card answers for are absent"`
	Codes  []CodeCardDTO   `json:"codes" doc:"codes no card answers for are absent"`
}

func shopCardDTOs(cards []ShopCard) (out []ShopCardDTO) {
	for _, c := range cards {
		out = append(out, shopCardDTO(c))
	}
	return out
}

func shopCardDTO(c ShopCard) ShopCardDTO {
	return ShopCardDTO{Place: c.Place, State: c.State, Entry: ChainEntryDTO{lookupEntryDTO(c.Entry), chainCodesDTO(c.ChainEntry)}}
}

func chainCodes(codes []int16) []string {
	var out []string
	for _, c := range codes {
		out = append(out, fmt.Sprintf("%04d", c))
	}
	return out
}

func chainBoardDTO(b ChainBoard) ChainBoardDTO {
	entries := func(rows []ChainEntry) (out []ChainEntryDTO) {
		for _, r := range rows {
			out = append(out, ChainEntryDTO{lookupEntryDTO(r.Entry), chainCodesDTO(r)})
		}
		return out
	}
	available := func(rows []ChainEntry) (out []ChainAvailableDTO) {
		for _, r := range rows {
			out = append(out, ChainAvailableDTO{availableEntryDTO(r.AvailableEntry), chainCodesDTO(r)})
		}
		return out
	}
	return ChainBoardDTO{
		Limited: shopCardDTOs(b.Limited),
		Ranked:  entries(b.Ranked), Available: available(b.Available), Blocked: available(b.Blocked),
		FriendAvailable: available(b.FriendAvailable), Base: entries(b.Base),
	}
}

type PartnerOfferDTO struct {
	ID            int64   `json:"id"`
	BankID        int32   `json:"bank_id"`
	BankName      string  `json:"bank_name,omitempty"`
	BankClientID  *int64  `json:"bank_client_id,omitempty"`
	MerchantTitle string  `json:"merchant_title"`
	Percent       *string `json:"percent,omitempty"`
	ValidFrom     *string `json:"valid_from,omitempty"`
	ValidTo       *string `json:"valid_to,omitempty"`
	CapValue      *string `json:"cap_value,omitempty"`
	// MinAmount bounds the qualifying purchase («при заказе от 2 000 ₽»);
	// CapValue bounds the payout. Independent — an offer may carry either.
	MinAmount     *string     `json:"min_amount,omitempty"`
	Notes         *string     `json:"notes,omitempty"`
	AttachmentIDs []uuid.UUID `json:"attachment_ids,omitempty"`
	// v2 (2026-08-06): where the offer applies, what it pays in, and the
	// lifecycle. cap_value's unit follows currency_kind — never assume ₽.
	ScopeKind           string  `json:"scope_kind" enum:"merchant,category"`
	CanonicalCategoryID *int64  `json:"canonical_category_id,omitempty"`
	CanonicalSlug       *string `json:"canonical_slug,omitempty"`
	CanonicalTitleRu    *string `json:"canonical_title_ru,omitempty"`
	MerchantKind        *string `json:"merchant_kind,omitempty" doc:"offline | online | app | other — the «магазин» type chip"`
	CurrencyKind        *string `json:"currency_kind,omitempty" doc:"rub | points; absent = unknown, ranks last"`
	PointsLabel         *string `json:"points_label,omitempty"`
	HolderLabel         *string `json:"holder_label,omitempty"`
	RequiresActivation  bool    `json:"requires_activation"`
	ActivatedAt         *string `json:"activated_at,omitempty"`
	EndedAt             *string `json:"ended_at,omitempty"`
	Status              string  `json:"status,omitempty" enum:"active,scheduled,expired,ended" doc:"derived; «Завершить» sets ended without touching valid_to"`
}

// partnerOfferDTO maps the shared columns. Callers add BankName, the
// canonical/holder/points joins and AttachmentIDs, which come from joins
// the write queries do not return.
func partnerOfferDTO(p db.PartnerOffer, today time.Time) PartnerOfferDTO {
	dto := PartnerOfferDTO{
		ID: p.ID, BankID: p.BankID, BankClientID: p.BankClientID,
		MerchantTitle: p.MerchantTitle, Percent: decToStr(p.Percent),
		ValidFrom: fmtDatePtr(p.ValidFrom), ValidTo: fmtDatePtr(p.ValidTo),
		CapValue: decToStr(p.CapValue), MinAmount: decToStr(p.MinAmount),
		Notes:     p.Notes,
		ScopeKind: string(p.ScopeKind), CanonicalCategoryID: p.CanonicalCategoryID,
		RequiresActivation: p.RequiresActivation,
		ActivatedAt:        fmtTimePtr(p.ActivatedAt), EndedAt: fmtTimePtr(p.EndedAt),
		Status: PartnerStatus(today, p.ValidFrom, p.ValidTo, p.EndedAt),
	}
	if p.MerchantKind.Valid {
		mk := string(p.MerchantKind.PointOfSaleType)
		dto.MerchantKind = &mk
	}
	if p.CurrencyKind.Valid {
		ck := string(p.CurrencyKind.CashbackCurrencyKind)
		dto.CurrencyKind = &ck
	}
	return dto
}

func fmtTimePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.Format(time.RFC3339)
	return &s
}

// partnerRowDTO decorates the shared columns with the list/get joins
// (bank name, canonical, держатель, points label). Get and List return the
// same column set; sqlc merely names the row types differently.
func partnerRowDTO(p db.ListPartnerOffersForUserRow, today time.Time) PartnerOfferDTO {
	dto := partnerOfferDTO(db.PartnerOffer{
		ID: p.ID, UserID: p.UserID, BankID: p.BankID, MerchantTitle: p.MerchantTitle,
		Percent: p.Percent, ValidFrom: p.ValidFrom, ValidTo: p.ValidTo, CapValue: p.CapValue,
		Notes: p.Notes, BankClientID: p.BankClientID, MinAmount: p.MinAmount,
		ScopeKind: p.ScopeKind, CanonicalCategoryID: p.CanonicalCategoryID,
		MerchantKind: p.MerchantKind, CurrencyKind: p.CurrencyKind,
		RequiresActivation: p.RequiresActivation, ActivatedAt: p.ActivatedAt, EndedAt: p.EndedAt,
	}, today)
	dto.BankName = p.BankName
	dto.CanonicalSlug = p.CanonicalSlug
	dto.CanonicalTitleRu = p.CanonicalTitleRu
	dto.HolderLabel = p.HolderLabel
	if dto.CurrencyKind != nil && *dto.CurrencyKind == "points" {
		dto.PointsLabel = p.PointsLabel
	}
	return dto
}

// PartnerV2Input carries the v2 fields create and update share (embedded
// into both bodies — huma flattens it into the schema).
type PartnerV2Input struct {
	ScopeKind           *string `json:"scope_kind,omitempty" enum:"merchant,category" doc:"где действует; default merchant"`
	CanonicalCategoryID *int64  `json:"canonical_category_id,omitempty" doc:"required for category scope; an optional hint for merchant scope (ranks in that category's lookup with a «только в …» caveat)"`
	MerchantKind        *string `json:"merchant_kind,omitempty" enum:"offline,online,app,other"`
	CurrencyKind        *string `json:"currency_kind,omitempty" enum:"rub,points" doc:"what the offer pays in; absent ranks in the unknown group"`
	RequiresActivation  bool    `json:"requires_activation,omitempty"`
	Activated           bool    `json:"activated,omitempty" doc:"true stamps the activation moment (kept on update); false clears it"`
}

// partnerV2Params validates and converts the v2 fields. prevActivatedAt
// keeps an update from re-stamping an already-recorded activation moment.
func partnerV2Params(in PartnerV2Input, prevActivatedAt *time.Time) (db.PartnerScope, db.NullPointOfSaleType, db.NullCashbackCurrencyKind, *time.Time, error) {
	scope := db.PartnerScopeMerchant
	if in.ScopeKind != nil {
		scope = db.PartnerScope(*in.ScopeKind)
	}
	if scope == db.PartnerScopeCategory && in.CanonicalCategoryID == nil {
		return "", db.NullPointOfSaleType{}, db.NullCashbackCurrencyKind{}, nil,
			huma.Error422UnprocessableEntity("для акции на всю категорию укажи каноническую категорию")
	}
	var mk db.NullPointOfSaleType
	if in.MerchantKind != nil {
		mk = db.NullPointOfSaleType{PointOfSaleType: db.PointOfSaleType(*in.MerchantKind), Valid: true}
	}
	var ck db.NullCashbackCurrencyKind
	if in.CurrencyKind != nil {
		ck = db.NullCashbackCurrencyKind{CashbackCurrencyKind: db.CashbackCurrencyKind(*in.CurrencyKind), Valid: true}
	}
	var activatedAt *time.Time
	if in.Activated {
		if prevActivatedAt != nil {
			activatedAt = prevActivatedAt
		} else {
			now := time.Now()
			activatedAt = &now
		}
	}
	return scope, mk, ck, activatedAt, nil
}

// partnerFields is the parsed form of the four free-text/date inputs that
// create and update share verbatim.
type partnerFields struct {
	percent, cap, min *decimal.Decimal
	from, to          *time.Time
}

// parseMinAmount reads the smallest purchase a menu row pays for. A row that
// pays from any amount has none, so a zero is a slip.
func parseMinAmount(s *string) (*decimal.Decimal, error) {
	d, err := strToDec(s, "минимальная покупка")
	if err != nil {
		return nil, err
	}
	if d != nil && !d.IsPositive() {
		return nil, huma.Error422UnprocessableEntity("минимальная покупка: впиши сумму больше нуля или оставь поле пустым")
	}
	return d, nil
}

func parsePartnerFields(percent, capValue, minAmount, validFrom, validTo *string) (partnerFields, error) {
	var f partnerFields
	var err error
	if f.percent, err = strToDec(percent, "процент"); err != nil {
		return f, err
	}
	if f.cap, err = strToDec(capValue, "лимит"); err != nil {
		return f, err
	}
	if f.min, err = strToDec(minAmount, "мин. сумма"); err != nil {
		return f, err
	}
	if validFrom != nil {
		t, err := parseDate(*validFrom, "начало действия")
		if err != nil {
			return f, err
		}
		f.from = &t
	}
	if validTo != nil {
		t, err := parseDate(*validTo, "окончание действия")
		if err != nil {
			return f, err
		}
		f.to = &t
	}
	return f, nil
}

// attachToPartner links screenshots after checking each one belongs to the
// caller — an attachment id is guessable, so ownership is verified per file.
func (s *Service) attachToPartner(ctx context.Context, userID uuid.UUID, offerID int64, ids []uuid.UUID) error {
	if err := s.assertOwnsAttachments(ctx, userID, ids); err != nil {
		return httpErr(err)
	}
	for _, aid := range ids {
		if err := s.Q.AttachToPartnerOffer(ctx, db.AttachToPartnerOfferParams{
			PartnerOfferID: offerID, AttachmentID: aid,
		}); err != nil {
			return err
		}
	}
	return nil
}

// assertOwnsAttachments is the pre-flight the create paths run before writing
// anything: a foreign id used to be discovered only after the parent row had
// been inserted, which answered 404 while leaving the row behind.
func (s *Service) assertOwnsAttachments(ctx context.Context, userID uuid.UUID, ids []uuid.UUID) error {
	uid := userID
	for _, aid := range ids {
		if _, err := s.Q.GetAttachmentForUser(ctx, db.GetAttachmentForUserParams{ID: aid, UserID: &uid}); err != nil {
			return notFound(err)
		}
	}
	return nil
}

func fmtDatePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.Format("2006-01-02")
	return &s
}

type CanonicalCategoryDTO struct {
	ID      int64   `json:"id"`
	Slug    string  `json:"slug"`
	TitleRu string  `json:"title_ru"`
	Emoji   *string `json:"emoji,omitempty"`
}

func canonicalCategoryDTO(c db.CanonicalCategory) CanonicalCategoryDTO {
	return CanonicalCategoryDTO{ID: c.ID, Slug: c.Slug, TitleRu: c.TitleRu, Emoji: c.Emoji}
}

// BankCategoryDTO is one row of a bank's picker catalog. Emoji is resolved
// server-side: the row's own override, else the canonical's, else null (the
// SPA shows a generic fallback).
type BankCategoryDTO struct {
	ID                  int64   `json:"id"`
	BankID              int32   `json:"bank_id"`
	Title               string  `json:"title"`
	OtherSpelling       string  `json:"other_spelling,omitempty" doc:"the title's second spelling («Wildberries» for «Вайлдберриз»), for search"`
	CanonicalCategoryID *int64  `json:"canonical_category_id,omitempty"`
	CanonicalSlug       *string `json:"canonical_slug,omitempty"`
	CanonicalTitleRu    *string `json:"canonical_title_ru,omitempty"`
	Kind                string  `json:"kind"` // regular | super | special — prefill hint for the entry form
	Emoji               *string `json:"emoji,omitempty"`
	IsCustom            bool    `json:"is_custom"`
}

// OverviewCategoryDTO is one «Категории» row: category + its best card.
// best is the viewer's own winner (absent when only a friend covers the
// category); friend_best appears only when a friend's card outranks every
// own one or fills such a hole — the row falls back to best when friends
// are hidden, it never vanishes (redesign 2026-08-06).
type OverviewCategoryDTO struct {
	CategoryID      int64               `json:"category_id"`
	Slug            string              `json:"slug"`
	TitleRu         string              `json:"title_ru"`
	Emoji           string              `json:"emoji,omitempty" doc:"canonical category icon for the list"`
	Best            *LookupEntryDTO     `json:"best,omitempty" doc:"the viewer's own best card; absent when only a friend covers the category"`
	FriendBest      *LookupEntryDTO     `json:"friend_best,omitempty" doc:"a friend's card that wins the ranking or fills a hole"`
	Available       *AvailableEntryDTO  `json:"available,omitempty" doc:"best «можно выбрать» row while nothing is selected for the category — the feed's dashed state"`
	Pickable        []AvailableEntryDTO `json:"pickable,omitempty" doc:"every own row still pickable here, whatever is already selected; search ranks them with the selected cards"`
	FriendAvailable *AvailableEntryDTO  `json:"friend_available,omitempty" doc:"a friend's shared menu row they have not picked and still have room for — display only: offer_id is 0, picking is the owner's action"`
	OthersCount     int                 `json:"others_count" doc:"other own cards beyond best; friends are not counted"`
	BankStack       []BankStackDTO      `json:"bank_stack,omitempty" doc:"every bank where the category exists this month, rank order — the row's overlap logos"`
}

// PartnerFeedDTO is one партнёрка feed row (v2): its rankable entry plus
// the lifecycle facts the row states («по 31.08», требует активации).
type PartnerFeedDTO struct {
	LookupEntryDTO
	ValidTo      *string `json:"valid_to,omitempty"`
	Status       string  `json:"status" enum:"active,scheduled,expired,ended"`
	CategorySlug *string `json:"category_slug,omitempty" doc:"the category an offer on a whole category covers"`
}

// OverviewPartnerChipDTO is a партнёрка chip on a bank client card (3c);
// ended/expired ones fold into the card's collapsed group client-side.
type OverviewPartnerChipDTO struct {
	ID            int64   `json:"id"`
	MerchantTitle string  `json:"merchant_title"`
	Percent       *string `json:"percent,omitempty"`
	CurrencyKind  string  `json:"currency_kind"`
	ValidTo       *string `json:"valid_to,omitempty"`
	Status        string  `json:"status" enum:"active,scheduled,expired,ended"`
}

// OverviewChipDTO is a selected menu row rendered as a chip on a card.
type OverviewChipDTO struct {
	OfferID  int64   `json:"offer_id"`
	RawTitle string  `json:"raw_title"`
	Kind     string  `json:"kind"` // regular | super | special — «спец» vs «супер» chip label
	Percent  *string `json:"percent,omitempty"`
	Emoji    string  `json:"emoji,omitempty" doc:"canonical category icon; absent on canonical-less rows"`
}

// OverviewBaseDTO is the «Остальное» row: the best base rate across clients.
type OverviewBaseDTO struct {
	Emoji       string         `json:"emoji,omitempty" doc:"all-purchases icon — keeps the list's icon column aligned"`
	Best        LookupEntryDTO `json:"best"`
	OthersCount int            `json:"others_count"`
	BankStack   []BankStackDTO `json:"bank_stack,omitempty" doc:"banks with a selected base row, rank order"`
}

// BankStackDTO is one logo of a feed row's overlap stack (9a): a bank where
// the category exists this month. The client fronts the displayed winner
// and may drop friend-only banks when the toggle hides friends.
type BankStackDTO struct {
	BankName string `json:"bank_name"`
	Friend   bool   `json:"friend,omitempty" doc:"present only via a friend's card"`
}

func bankStackDTO(entries []BankStackEntry) []BankStackDTO {
	if len(entries) == 0 {
		return nil
	}
	out := make([]BankStackDTO, len(entries))
	for i, e := range entries {
		out[i] = BankStackDTO(e)
	}
	return out
}

// OverviewCardChipDTO is one plastic of the client — any of them pays with
// the client's shared selection.
type OverviewCardChipDTO struct {
	CardID        int32  `json:"card_id"`
	Last4Digits   int32  `json:"last_4_digits"`
	PaymentSystem string `json:"payment_system"`
}

// OverviewClientDTO is one «Карты» row — a bank client (person × bank) with
// its plastics; period fields are null when the client has no offer_period
// covering the date.
type OverviewClientDTO struct {
	BankClientID      int64                 `json:"bank_client_id"`
	BankID            int32                 `json:"bank_id"`
	BankName          string                `json:"bank_name"`
	HolderLabel       *string               `json:"holder_label,omitempty"`
	Cards             []OverviewCardChipDTO `json:"cards"`
	TierName          *string               `json:"tier_name,omitempty"`
	IsPaidTier        bool                  `json:"is_paid_tier,omitempty"`
	CapValue          *string               `json:"cap_value,omitempty"`
	CapPerCategory    *string               `json:"cap_per_category,omitempty"`
	CapScope          string                `json:"cap_scope,omitempty"`
	CurrencyKind      string                `json:"currency_kind"`
	PointsLabel       string                `json:"points_label,omitempty"`
	MidPeriodAdd      string                `json:"mid_period_add,omitempty" enum:"allowed,locked_after_first,paid,unknown" doc:"can a category still be ADDED to a live period"`
	Activation        string                `json:"activation,omitempty" enum:"immediate,next_day,unknown" doc:"next_day (МКБ): a fresh pick won't cover a purchase made right now"`
	SelectionOpensDay *int32                `json:"selection_opens_day,omitempty" doc:"day of month the bank opens the next period's selection («выбор с 25-го»)"`
	// PendingFrom/PendingTo: the period this client still has to fill while
	// its selection window is open — today's period, or the next one once the
	// bank opened it. Absent = nothing pending.
	PendingFrom   *string           `json:"pending_from,omitempty"`
	PendingTo     *string           `json:"pending_to,omitempty"`
	PeriodID      *int64            `json:"period_id,omitempty"`
	PeriodStart   *string           `json:"period_start,omitempty"`
	PeriodEnd     *string           `json:"period_end,omitempty"`
	SlotsUsed     int               `json:"slots_used"`
	MaxCategories *int32            `json:"max_categories,omitempty"`
	Selected      []OverviewChipDTO `json:"selected"`
	Specials      []OverviewChipDTO `json:"specials,omitempty"`
	// PartnerOffers carries every status; alive ones render as gold chips,
	// ended/expired fold into the card's collapsed group (v2, 3c).
	PartnerOffers []OverviewPartnerChipDTO `json:"partner_offers,omitempty"`
}

// RegisterHTTP mounts the module's API (spec «Interfaces & files»).
func RegisterHTTP(api huma.API, s *Service) {
	// --- programs / tiers (seed-managed reference data, read-only here) ---

	huma.Register(api, huma.Operation{
		OperationID: "cashback-program-list", Method: http.MethodGet,
		Path: "/api/v1/cashback/programs", Summary: "List cashback programs", Tags: []string{"cashback"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []ProgramDTO }, error) {
		rows, err := s.Q.ListPrograms(ctx)
		if err != nil {
			return nil, err
		}
		uses, err := s.Q.ListPointsUses(ctx)
		if err != nil {
			return nil, err
		}
		usesOf := map[int64][]PointsUseDTO{}
		for _, u := range uses {
			usesOf[u.ProgramID] = append(usesOf[u.ProgramID], pointsUseDTO(u))
		}
		out := make([]ProgramDTO, len(rows))
		for i, r := range rows {
			// MidPeriodAdd/Activation were forgotten here since 00008 — the
			// SPA's one-shot detection (2j) reads them off this list.
			out[i] = programDTO(db.CashbackProgram{
				ID: r.ID, BankID: r.BankID, Name: r.Name, PeriodType: r.PeriodType,
				SelectionMode: r.SelectionMode, CurrencyKind: r.CurrencyKind, CurrencyChoice: r.CurrencyChoice,
				PointsLabel: r.PointsLabel, SelectionOpensDay: r.SelectionOpensDay, Notes: r.Notes,
				MidPeriodAdd: r.MidPeriodAdd, Activation: r.Activation,
				PointsSummary: r.PointsSummary, PointsExpiry: r.PointsExpiry,
				PointsRulesUrl: r.PointsRulesUrl, PointsCheckedOn: r.PointsCheckedOn,
			}, r.BankName)
			out[i].PointsUses = usesOf[r.ID]
		}
		return &struct{ Body []ProgramDTO }{out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-tier-list", Method: http.MethodGet,
		Path: "/api/v1/cashback/programs/{id}/tiers", Summary: "List tiers of a program", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		ID int64 `path:"id"`
	}) (*struct{ Body []TierDTO }, error) {
		rows, err := s.Q.ListTiersForProgram(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		out := make([]TierDTO, len(rows))
		for i, r := range rows {
			out[i] = tierDTO(r)
		}
		return &struct{ Body []TierDTO }{out}, nil
	})

	// --- canonical categories ---

	huma.Register(api, huma.Operation{
		OperationID: "cashback-canonical-list", Method: http.MethodGet,
		Path: "/api/v1/cashback/canonical-categories", Summary: "List canonical categories", Tags: []string{"cashback"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []CanonicalCategoryDTO }, error) {
		rows, err := s.Q.ListCanonicalCategories(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]CanonicalCategoryDTO, len(rows))
		for i, r := range rows {
			out[i] = canonicalCategoryDTO(r)
		}
		return &struct{ Body []CanonicalCategoryDTO }{out}, nil
	})

	// Canonical categories are seed-managed and read-only over the API: they
	// are the cross-bank identity every account's lookup and overview key on,
	// and the taxonomy already covers the banks' menus, so a new one is rare
	// enough to belong in the knowledge base and the seed derived from it. A
	// category the seed does not know yet is recorded as a canonical-less
	// catalog row, which is what that state is for.

	// --- bank picker catalogs ---

	huma.Register(api, huma.Operation{
		OperationID: "cashback-bank-category-list", Method: http.MethodGet,
		Path: "/api/v1/cashback/banks/{bank_id}/categories", Summary: "The bank's picker catalog (current menu rows)", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		BankID int32 `path:"bank_id"`
	}) (*struct{ Body []BankCategoryDTO }, error) {
		rows, err := s.ListBankCategories(ctx, auth.UserID(ctx), in.BankID)
		if err != nil {
			return nil, err
		}
		out := make([]BankCategoryDTO, len(rows))
		for i, r := range rows {
			emoji := r.Emoji
			if emoji == nil {
				emoji = r.CanonicalEmoji
			}
			out[i] = BankCategoryDTO{
				ID: r.ID, BankID: r.BankID, Title: r.Title, OtherSpelling: OtherSpelling(r.Title),
				CanonicalCategoryID: r.CanonicalCategoryID,
				CanonicalSlug:       r.CanonicalSlug, CanonicalTitleRu: r.CanonicalTitleRu,
				Kind: string(r.Kind), Emoji: emoji, IsCustom: r.IsCustom,
			}
		}
		return &struct{ Body []BankCategoryDTO }{out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-bank-category-search", Method: http.MethodGet,
		Path: "/api/v1/cashback/bank-categories", Summary: "Find the categories of every bank by name", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		Query string `query:"query" required:"true" minLength:"1" doc:"words of the category's title or of the general category it belongs to"`
		Date  string `query:"date" doc:"YYYY-MM-DD, the day the percents are for; defaults to today"`
	}) (*struct{ Body CategorySearchDTO }, error) {
		onDate := s.today()
		if in.Date != "" {
			var err error
			if onDate, err = parseDate(in.Date, "дата"); err != nil {
				return nil, err
			}
		}
		found, slugs, err := s.SearchBankCategories(ctx, auth.UserID(ctx), in.Query, onDate)
		if err != nil {
			return nil, err
		}
		out := &struct{ Body CategorySearchDTO }{}
		out.Body.Categories = make([]FoundCategoryDTO, len(found))
		for i, f := range found {
			dto := FoundCategoryDTO{
				ID: f.Category.ID, Title: f.Category.Title, BankName: f.Category.BankName,
				Emoji: rowEmoji(f.Category.Emoji, f.Category.CanonicalEmoji), Mine: f.Category.Mine,
			}
			if f.Offer != nil {
				dto.Offered, dto.Selected = true, f.Offer.Selected
				dto.Percent, dto.CurrencyKind = decToStr(f.Offer.Entry.Percent), string(f.Offer.Entry.CurrencyKind)
			}
			out.Body.Categories[i] = dto
		}
		out.Body.CanonicalSlugs = append([]string{}, slugs...)
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-bank-category-get", Method: http.MethodGet,
		Path: "/api/v1/cashback/bank-categories/{id}", Summary: "One bank category: its codes, conditions, source and the month's percent", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		ID   int64  `path:"id"`
		Date string `query:"date" doc:"YYYY-MM-DD, the day the percent is for; defaults to today"`
	}) (*struct{ Body BankCategoryPageDTO }, error) {
		onDate := s.today()
		if in.Date != "" {
			var err error
			if onDate, err = parseDate(in.Date, "дата"); err != nil {
				return nil, err
			}
		}
		page, err := s.BankCategory(ctx, auth.UserID(ctx), in.ID, onDate)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body BankCategoryPageDTO }{bankCategoryPageDTO(page)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-bank-category-create", Method: http.MethodPost,
		Path: "/api/v1/cashback/bank-categories", Summary: "Add a custom category to a bank's picker catalog (visible to its author only)", Tags: []string{"cashback"},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *struct {
		Body struct {
			BankID              int32   `json:"bank_id"`
			Title               string  `json:"title" minLength:"1"`
			CanonicalCategoryID *int64  `json:"canonical_category_id,omitempty"`
			Kind                string  `json:"kind,omitempty" enum:"regular,super,special" default:"regular"`
			Emoji               *string `json:"emoji,omitempty"`
		}
	}) (*struct{ Body BankCategoryDTO }, error) {
		kind := OfferKind(in.Body.Kind)
		if kind == "" {
			kind = OfferRegular
		}
		bc, err := s.CreateBankCategory(ctx, auth.UserID(ctx), in.Body.BankID, in.Body.Title, in.Body.CanonicalCategoryID, kind, in.Body.Emoji)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body BankCategoryDTO }{writtenBankCategoryDTO(ctx, s, bc)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-bank-category-update", Method: http.MethodPatch,
		Path: "/api/v1/cashback/bank-categories/{id}", Summary: "Edit one of your own custom catalog rows", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		ID   int64 `path:"id"`
		Body struct {
			Title               string  `json:"title" minLength:"1"`
			CanonicalCategoryID *int64  `json:"canonical_category_id,omitempty" doc:"absent clears the mapping — the whole form is sent every time"`
			Emoji               *string `json:"emoji,omitempty" doc:"one emoji; absent or blank clears the icon"`
		}
	}) (*struct{ Body BankCategoryDTO }, error) {
		bc, err := s.UpdateBankCategory(ctx, auth.UserID(ctx), in.ID, in.Body.Title, in.Body.CanonicalCategoryID, in.Body.Emoji)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body BankCategoryDTO }{writtenBankCategoryDTO(ctx, s, bc)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-bank-category-delete", Method: http.MethodDelete,
		Path: "/api/v1/cashback/bank-categories/{id}", Summary: "Delete one of your own custom catalog rows", Tags: []string{"cashback"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID int64 `path:"id"`
	}) (*struct{}, error) {
		if err := s.DeleteBankCategory(ctx, auth.UserID(ctx), in.ID); err != nil {
			return nil, httpErr(err)
		}
		return &struct{}{}, nil
	})

	// --- offer periods ---

	huma.Register(api, huma.Operation{
		OperationID: "cashback-offer-period-create", Method: http.MethodPost,
		Path: "/api/v1/cashback/offer-periods", Summary: "Open a selection period for a bank client", Tags: []string{"cashback"},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *struct {
		Body struct {
			BankClientID  int64       `json:"bank_client_id"`
			PeriodStart   string      `json:"period_start" format:"date"`
			PeriodEnd     string      `json:"period_end" format:"date"`
			AttachmentIDs []uuid.UUID `json:"attachment_ids,omitempty" maxItems:"10" doc:"скриншоты, уже загруженные через /attachments"`
		}
	}) (*struct{ Body OfferPeriodDTO }, error) {
		start, err := parseDate(in.Body.PeriodStart, "начало периода")
		if err != nil {
			return nil, err
		}
		end, err := parseDate(in.Body.PeriodEnd, "конец периода")
		if err != nil {
			return nil, err
		}
		p, err := s.CreateOfferPeriod(ctx, auth.UserID(ctx), in.Body.BankClientID, start, end, in.Body.AttachmentIDs)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body OfferPeriodDTO }{offerPeriodDTO(p)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-offer-period-list", Method: http.MethodGet,
		Path: "/api/v1/cashback/offer-periods", Summary: "List the user's selection periods", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		BankClientID int64 `query:"bank_client_id"`
	}) (*struct{ Body []OfferPeriodListItem }, error) {
		rows, err := s.Q.ListOfferPeriodsForUser(ctx, auth.UserID(ctx))
		if err != nil {
			return nil, err
		}
		out := &struct{ Body []OfferPeriodListItem }{}
		for _, r := range rows {
			if in.BankClientID != 0 && r.BankClientID != in.BankClientID {
				continue
			}
			out.Body = append(out.Body, OfferPeriodListItem{
				OfferPeriodDTO: offerPeriodDTO(db.OfferPeriod{ID: r.ID, BankClientID: r.BankClientID, PeriodStart: r.PeriodStart, PeriodEnd: r.PeriodEnd, MaxCategoriesOverride: r.MaxCategoriesOverride, CurrencyKind: r.CurrencyKind}),
				BankName:       r.BankName,
				OfferCount:     r.OfferCount,
				SelectedCount:  r.SelectedCount,
			})
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-offer-period-get", Method: http.MethodGet,
		Path: "/api/v1/cashback/offer-periods/{id}", Summary: "Selection period with its menu", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		ID int64 `path:"id"`
	}) (*struct {
		Body struct {
			OfferPeriodDTO
			BankID      int32              `json:"bank_id"`
			BankName    string             `json:"bank_name"`
			Offers      []CategoryOfferDTO `json:"offers"`
			Attachments []uuid.UUID        `json:"attachment_ids"`
		}
	}, error) {
		p, err := s.Q.GetOfferPeriodForUser(ctx, db.GetOfferPeriodForUserParams{ID: in.ID, UserID: auth.UserID(ctx)})
		if err != nil {
			return nil, httpErr(notFound(err))
		}
		offers, err := s.Q.ListOffersForPeriod(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		atts, err := s.Q.ListOfferPeriodAttachments(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		out := &struct {
			Body struct {
				OfferPeriodDTO
				BankID      int32              `json:"bank_id"`
				BankName    string             `json:"bank_name"`
				Offers      []CategoryOfferDTO `json:"offers"`
				Attachments []uuid.UUID        `json:"attachment_ids"`
			}
		}{}
		out.Body.OfferPeriodDTO = offerPeriodDTO(db.OfferPeriod{ID: p.ID, BankClientID: p.BankClientID, PeriodStart: p.PeriodStart, PeriodEnd: p.PeriodEnd, MaxCategoriesOverride: p.MaxCategoriesOverride, CurrencyKind: p.CurrencyKind})
		out.Body.BankID = int32(p.BankID)
		out.Body.BankName = p.BankName
		out.Body.Offers = make([]CategoryOfferDTO, len(offers))
		for i, o := range offers {
			out.Body.Offers[i] = CategoryOfferDTO{
				ID: o.ID, OfferPeriodID: o.OfferPeriodID, RawTitle: o.RawTitle,
				CanonicalCategoryID: o.CanonicalCategoryID, BankCategoryID: o.BankCategoryID,
				Percent: decToStr(o.Percent), CapValue: decToStr(o.CapValue), MinAmount: decToStr(o.MinAmount),
				Kind: string(o.Kind), Notes: o.Notes, SelectionID: o.SelectionID,
				SelectedAt: o.SelectedAt,
			}
		}
		out.Body.Attachments = make([]uuid.UUID, len(atts))
		for i, a := range atts {
			out.Body.Attachments[i] = a.ID
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-offer-period-attach", Method: http.MethodPost,
		Path: "/api/v1/cashback/offer-periods/{id}/attachments", Summary: "Attach a screenshot to the period", Tags: []string{"cashback"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID   int64 `path:"id"`
		Body struct {
			AttachmentID uuid.UUID `json:"attachment_id"`
		}
	}) (*struct{}, error) {
		if err := s.AttachScreenshot(ctx, auth.UserID(ctx), in.ID, in.Body.AttachmentID); err != nil {
			return nil, httpErr(err)
		}
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-offer-period-detach", Method: http.MethodDelete,
		Path: "/api/v1/cashback/offer-periods/{id}/attachments/{attachment_id}", Summary: "Detach a screenshot (orphaned file is removed)", Tags: []string{"cashback"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID           int64     `path:"id"`
		AttachmentID uuid.UUID `path:"attachment_id"`
	}) (*struct{}, error) {
		if err := s.DetachScreenshot(ctx, auth.UserID(ctx), in.ID, in.AttachmentID); err != nil {
			return nil, httpErr(err)
		}
		return &struct{}{}, nil
	})

	// --- alias suggestion + category offers ---

	huma.Register(api, huma.Operation{
		OperationID: "cashback-alias-suggestion", Method: http.MethodGet,
		Path: "/api/v1/cashback/alias-suggestion", Summary: "Suggest a canonical category for a raw menu title (S1)", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		OfferPeriodID int64  `query:"offer_period_id" required:"true"`
		RawTitle      string `query:"raw_title" required:"true"`
	}) (*struct {
		Body struct {
			Suggestion *CanonicalCategoryDTO `json:"suggestion"`
		}
	}, error) {
		c, err := s.SuggestAlias(ctx, auth.UserID(ctx), in.OfferPeriodID, in.RawTitle)
		if err != nil {
			return nil, httpErr(err)
		}
		out := &struct {
			Body struct {
				Suggestion *CanonicalCategoryDTO `json:"suggestion"`
			}
		}{}
		if c != nil {
			dto := canonicalCategoryDTO(*c)
			out.Body.Suggestion = &dto
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-category-offer-create", Method: http.MethodPost,
		Path: "/api/v1/cashback/category-offers", Summary: "Record one row of a bank's offer menu", Tags: []string{"cashback"},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *struct {
		Body struct {
			OfferPeriodID       int64   `json:"offer_period_id"`
			RawTitle            string  `json:"raw_title" minLength:"1"`
			CanonicalCategoryID *int64  `json:"canonical_category_id,omitempty"`
			BankCategoryID      *int64  `json:"bank_category_id,omitempty" doc:"the catalog row this menu row cites; required, but checked by the service so that its absence is answered in words"`
			Percent             *string `json:"percent,omitempty" doc:"above zero; required, but checked by the service so that its absence is answered in words"`
			Kind                string  `json:"kind,omitempty" enum:"regular,super,special" default:"regular"`
			Notes               *string `json:"notes,omitempty"`
			CapValue            *string `json:"cap_value,omitempty" doc:"per-offer КБ cap for the period (ВТБ «Кешбэк до N ₽»); static display, no tracking"`
			MinAmount           *string `json:"min_amount,omitempty" doc:"the smallest purchase the row pays for, in rubles («от 1 000 ₽»); above zero"`
		}
	}) (*struct{ Body CategoryOfferDTO }, error) {
		pctVal, err := strToDec(in.Body.Percent, "процент")
		if err != nil {
			return nil, err
		}
		capVal, err := strToDec(in.Body.CapValue, "лимит")
		if err != nil {
			return nil, err
		}
		minVal, err := parseMinAmount(in.Body.MinAmount)
		if err != nil {
			return nil, err
		}
		kind := OfferKind(in.Body.Kind)
		if kind == "" {
			kind = OfferRegular
		}
		o, err := s.CreateCategoryOffer(ctx, auth.UserID(ctx), in.Body.OfferPeriodID, in.Body.RawTitle, in.Body.CanonicalCategoryID, pctVal, kind, in.Body.Notes, in.Body.BankCategoryID, capVal, minVal)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body CategoryOfferDTO }{CategoryOfferDTO{
			ID: o.ID, OfferPeriodID: o.OfferPeriodID, RawTitle: o.RawTitle,
			CanonicalCategoryID: o.CanonicalCategoryID, BankCategoryID: o.BankCategoryID,
			Percent: decToStr(o.Percent), CapValue: decToStr(o.CapValue), MinAmount: decToStr(o.MinAmount),
			Kind: string(o.Kind), Notes: o.Notes,
		}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-category-offer-update", Method: http.MethodPut,
		Path: "/api/v1/cashback/category-offers/{id}", Summary: "Edit a menu row (full replace of mutable fields)", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		ID   int64 `path:"id"`
		Body categoryOfferBody
	}) (*struct{ Body CategoryOfferDTO }, error) {
		pctVal, err := strToDec(in.Body.Percent, "процент")
		if err != nil {
			return nil, err
		}
		capVal, err := strToDec(in.Body.CapValue, "лимит")
		if err != nil {
			return nil, err
		}
		minVal, err := parseMinAmount(in.Body.MinAmount)
		if err != nil {
			return nil, err
		}
		kind := OfferKind(in.Body.Kind)
		if kind == "" {
			kind = OfferRegular
		}
		o, err := s.UpdateCategoryOffer(ctx, auth.UserID(ctx), in.ID, in.Body.RawTitle, in.Body.CanonicalCategoryID, pctVal, kind, in.Body.Notes, in.Body.BankCategoryID, capVal, minVal)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body CategoryOfferDTO }{CategoryOfferDTO{
			ID: o.ID, OfferPeriodID: o.OfferPeriodID, RawTitle: o.RawTitle,
			CanonicalCategoryID: o.CanonicalCategoryID, BankCategoryID: o.BankCategoryID,
			Percent: decToStr(o.Percent), CapValue: decToStr(o.CapValue), MinAmount: decToStr(o.MinAmount),
			Kind: string(o.Kind), Notes: o.Notes,
		}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-category-offer-delete", Method: http.MethodDelete,
		Path: "/api/v1/cashback/category-offers/{id}", Summary: "Delete a menu row (with its selection)", Tags: []string{"cashback"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID int64 `path:"id"`
	}) (*struct{}, error) {
		if err := s.DeleteCategoryOffer(ctx, auth.UserID(ctx), in.ID); err != nil {
			return nil, httpErr(err)
		}
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-offer-period-slots", Method: http.MethodPut,
		Path: "/api/v1/cashback/offer-periods/{id}/max-categories", Summary: "Set the period's slot count (null resets to the tier default)", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		ID   int64 `path:"id"`
		Body struct {
			Value *int32 `json:"value" minimum:"1"`
		}
	}) (*struct{ Body OfferPeriodDTO }, error) {
		p, err := s.SetPeriodMaxOverride(ctx, auth.UserID(ctx), in.ID, in.Body.Value)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body OfferPeriodDTO }{offerPeriodDTO(p)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-offer-period-currency", Method: http.MethodPut,
		Path: "/api/v1/cashback/offer-periods/{id}/currency", Summary: "Set what the period pays in, for a program with the choice (null resets to the program's currency)", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		ID   int64 `path:"id"`
		Body struct {
			Value *CurrencyKind `json:"value" enum:"rub,points"`
		}
	}) (*struct{ Body OfferPeriodDTO }, error) {
		p, err := s.SetPeriodCurrency(ctx, auth.UserID(ctx), in.ID, in.Body.Value)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body OfferPeriodDTO }{offerPeriodDTO(p)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-offer-period-delete", Method: http.MethodDelete,
		Path: "/api/v1/cashback/offer-periods/{id}", Summary: "Delete a period with its menu and selections", Tags: []string{"cashback"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID int64 `path:"id"`
	}) (*struct{}, error) {
		if err := s.DeleteOfferPeriod(ctx, auth.UserID(ctx), in.ID); err != nil {
			return nil, httpErr(err)
		}
		return &struct{}{}, nil
	})

	// --- selections ---

	huma.Register(api, huma.Operation{
		OperationID: "cashback-selection-create", Method: http.MethodPost,
		Path: "/api/v1/cashback/selections", Summary: "Select an offer (dated event; invariants 1–2 enforced)", Tags: []string{"cashback"},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *struct {
		Body struct {
			CategoryOfferID  int64      `json:"category_offer_id"`
			SelectedAt       *time.Time `json:"selected_at,omitempty"`
			BackfillOverride bool       `json:"backfill_override,omitempty"`
		}
	}) (*struct {
		Body struct {
			ID              int64     `json:"id"`
			CategoryOfferID int64     `json:"category_offer_id"`
			SelectedAt      time.Time `json:"selected_at"`
		}
	}, error) {
		at := s.today()
		if in.Body.SelectedAt != nil {
			at = *in.Body.SelectedAt
		}
		sel, err := s.CreateSelection(ctx, auth.UserID(ctx), in.Body.CategoryOfferID, at, in.Body.BackfillOverride)
		if err != nil {
			return nil, httpErr(err)
		}
		out := &struct {
			Body struct {
				ID              int64     `json:"id"`
				CategoryOfferID int64     `json:"category_offer_id"`
				SelectedAt      time.Time `json:"selected_at"`
			}
		}{}
		out.Body.ID = sel.ID
		out.Body.CategoryOfferID = sel.CategoryOfferID
		out.Body.SelectedAt = sel.SelectedAt
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-selection-delete", Method: http.MethodDelete,
		Path: "/api/v1/cashback/selections/{id}", Summary: "Undo a selection", Tags: []string{"cashback"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID int64 `path:"id"`
	}) (*struct{}, error) {
		if err := s.DeleteSelection(ctx, auth.UserID(ctx), in.ID); err != nil {
			return nil, httpErr(err)
		}
		return &struct{}{}, nil
	})

	// --- helper context (S1 entry screen) ---

	huma.Register(api, huma.Operation{
		OperationID: "cashback-helper-context", Method: http.MethodGet,
		Path: "/api/v1/cashback/helper-context", Summary: "Collisions + comparisons + slot tracking for the entry screen", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		OfferPeriodID int64 `query:"offer_period_id" required:"true"`
	}) (*struct {
		Body struct {
			OfferPeriodID         int64          `json:"offer_period_id"`
			ClientLabel           string         `json:"client_label"`
			SlotsUsed             int            `json:"slots_used"`
			MaxCategories         *int32         `json:"max_categories,omitempty" doc:"effective limit: period override, else tier default"`
			MaxCategoriesOverride *int32         `json:"max_categories_override,omitempty"`
			Rows                  []HelperRowDTO `json:"rows"`
		}
	}, error) {
		res, err := s.HelperContext(ctx, auth.UserID(ctx), in.OfferPeriodID)
		if err != nil {
			return nil, httpErr(err)
		}
		out := &struct {
			Body struct {
				OfferPeriodID         int64          `json:"offer_period_id"`
				ClientLabel           string         `json:"client_label"`
				SlotsUsed             int            `json:"slots_used"`
				MaxCategories         *int32         `json:"max_categories,omitempty" doc:"effective limit: period override, else tier default"`
				MaxCategoriesOverride *int32         `json:"max_categories_override,omitempty"`
				Rows                  []HelperRowDTO `json:"rows"`
			}
		}{}
		out.Body.OfferPeriodID = res.Period.ID
		out.Body.ClientLabel = clientLabel(res.Period.BankName, res.Period.HolderLabel)
		out.Body.SlotsUsed = res.SlotsUsed
		out.Body.MaxCategories = res.MaxCategories
		out.Body.MaxCategoriesOverride = res.Override
		for _, r := range res.Rows {
			dto := HelperRowDTO{
				CategoryOfferID: r.Offer.ID, RawTitle: r.Offer.RawTitle,
				Percent: decToStr(r.Offer.Percent), Kind: string(r.Offer.Kind),
				Selected: r.Offer.SelectionID != nil,
			}
			for _, c := range r.Collisions {
				onWhom := c.Other.BankName
				if c.Other.HolderLabel != "" {
					onWhom += " (" + c.Other.HolderLabel + ")"
				}
				msg := fmt.Sprintf("«%s» уже выбраны на %s", r.Offer.RawTitle, onWhom)
				var details []string
				if c.Other.Percent != nil {
					details = append(details, c.Other.Percent.String()+"%")
				}
				if c.Other.CapNote != "" {
					details = append(details, c.Other.CapNote)
				}
				if len(details) > 0 {
					msg += " (" + details[0]
					for _, d := range details[1:] {
						msg += ", " + d
					}
					msg += ")"
				}
				dto.Collisions = append(dto.Collisions, CollisionDTO{
					BankName: c.Other.BankName, ClientLabel: c.Other.ClientLabel, HolderLabel: c.Other.HolderLabel,
					Percent: decToStr(c.Other.Percent), CapNote: c.Other.CapNote, Message: msg,
				})
			}
			for _, cmp := range r.Comparisons {
				dto.Comparisons = append(dto.Comparisons, ComparisonDTO{
					BankName: cmp.BankName, ClientLabel: cmp.ClientLabel,
					RawTitle: cmp.RawTitle, Percent: decToStr(cmp.Percent),
				})
			}
			out.Body.Rows = append(out.Body.Rows, dto)
		}
		return out, nil
	})

	// --- overview (design screens 01/02: Категории / Карты cuts) ---

	huma.Register(api, huma.Operation{
		OperationID: "cashback-overview", Method: http.MethodGet,
		Path: "/api/v1/cashback/overview", Summary: "Обзор кешбэка: лучшие карты по категориям и срез по картам", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		Date string `query:"date" doc:"YYYY-MM-DD; defaults to today"`
	}) (*struct {
		Body struct {
			Date              string                `json:"date"`
			Categories        []OverviewCategoryDTO `json:"categories"`
			Base              *OverviewBaseDTO      `json:"base,omitempty"`
			BankRows          []OverviewSingleDTO   `json:"bank_rows,omitempty" doc:"the bank's own rows: categories no canonical groups, merged per bank across держатели"`
			SingleBank        []LookupEntryDTO      `json:"single_bank,omitempty" deprecated:"true" doc:"the selected bank_rows as a flat list, for clients that predate bank_rows"`
			Partners          []PartnerFeedDTO      `json:"partners,omitempty" doc:"alive партнёрки active on the date, ranked by the category-row key — interleave, points never above rubles"`
			Clients           []OverviewClientDTO   `json:"clients"`
			SelectionOpensDay *int32                `json:"selection_opens_day,omitempty"`
		}
	}, error) {
		onDate := s.today()
		if in.Date != "" {
			var err error
			if onDate, err = parseDate(in.Date, "дата"); err != nil {
				return nil, err
			}
		}
		res, err := s.Overview(ctx, auth.UserID(ctx), onDate)
		if err != nil {
			return nil, httpErr(err)
		}
		out := &struct {
			Body struct {
				Date              string                `json:"date"`
				Categories        []OverviewCategoryDTO `json:"categories"`
				Base              *OverviewBaseDTO      `json:"base,omitempty"`
				BankRows          []OverviewSingleDTO   `json:"bank_rows,omitempty" doc:"the bank's own rows: categories no canonical groups, merged per bank across держатели"`
				SingleBank        []LookupEntryDTO      `json:"single_bank,omitempty" deprecated:"true" doc:"the selected bank_rows as a flat list, for clients that predate bank_rows"`
				Partners          []PartnerFeedDTO      `json:"partners,omitempty" doc:"alive партнёрки active on the date, ranked by the category-row key — interleave, points never above rubles"`
				Clients           []OverviewClientDTO   `json:"clients"`
				SelectionOpensDay *int32                `json:"selection_opens_day,omitempty"`
			}
		}{}
		out.Body.Date = onDate.Format("2006-01-02")
		out.Body.SelectionOpensDay = res.SelectionOpensDay
		if res.Base != nil {
			out.Body.Base = &OverviewBaseDTO{
				Emoji: res.Base.Emoji, Best: lookupEntryDTO(res.Base.Best), OthersCount: res.Base.OthersCount,
				BankStack: bankStackDTO(res.Base.BankStack),
			}
		}
		out.Body.Categories = make([]OverviewCategoryDTO, len(res.Categories))
		for i, g := range res.Categories {
			out.Body.Categories[i] = OverviewCategoryDTO{
				CategoryID: g.CategoryID, Slug: g.Slug, TitleRu: g.TitleRu, Emoji: g.Emoji,
				Best: lookupEntryDTOPtr(g.Best), FriendBest: lookupEntryDTOPtr(g.FriendBest),
				Available:       availableEntryDTOPtr(g.Available),
				FriendAvailable: availableEntryDTOPtr(g.FriendAvailable),
				OthersCount:     g.OthersCount,
				BankStack:       bankStackDTO(g.BankStack),
			}
			for _, a := range g.Pickable {
				out.Body.Categories[i].Pickable = append(out.Body.Categories[i].Pickable, availableEntryDTO(a))
			}
		}
		for _, g := range res.SingleBank {
			row := OverviewSingleDTO{Title: g.Title, Emoji: g.Emoji, BankName: g.BankName}
			for _, e := range g.Ranked {
				row.Ranked = append(row.Ranked, lookupEntryDTO(e))
				out.Body.SingleBank = append(out.Body.SingleBank, lookupEntryDTO(e))
			}
			for _, a := range g.AvailableRows {
				row.AvailableRows = append(row.AvailableRows, availableEntryDTO(a))
			}
			out.Body.BankRows = append(out.Body.BankRows, row)
		}
		for _, p := range res.Partners {
			out.Body.Partners = append(out.Body.Partners, PartnerFeedDTO{
				LookupEntryDTO: lookupEntryDTO(p.Entry),
				ValidTo:        fmtDatePtr(p.ValidTo),
				Status:         p.Status,
				CategorySlug:   p.CategorySlug,
			})
		}
		out.Body.Clients = make([]OverviewClientDTO, len(res.Clients))
		for i, c := range res.Clients {
			dto := OverviewClientDTO{
				BankClientID: c.ClientID, BankID: c.BankID, BankName: c.BankName,
				HolderLabel: c.HolderLabel, TierName: c.TierName, IsPaidTier: c.IsPaidTier,
				CapValue: decToStr(c.CapValue), CapPerCategory: decToStr(c.CapPerCat),
				CapScope: string(c.CapScope), CurrencyKind: string(c.CurrencyKind),
				PointsLabel: c.PointsLabel, MidPeriodAdd: c.MidPeriodAdd, Activation: c.Activation,
				SelectionOpensDay: c.SelectionOpensDay,
				PeriodID:          c.PeriodID, SlotsUsed: c.SlotsUsed, MaxCategories: c.MaxCategories,
			}
			if c.Pending != nil {
				from := c.Pending.Start.Format("2006-01-02")
				to := c.Pending.End.Format("2006-01-02")
				dto.PendingFrom, dto.PendingTo = &from, &to
			}
			dto.Cards = make([]OverviewCardChipDTO, len(c.Cards))
			for j, cc := range c.Cards {
				dto.Cards[j] = OverviewCardChipDTO(cc)
			}
			for _, ch := range c.Partners {
				dto.PartnerOffers = append(dto.PartnerOffers, OverviewPartnerChipDTO{
					ID: ch.ID, MerchantTitle: ch.MerchantTitle, Percent: decToStr(ch.Percent),
					CurrencyKind: string(ch.CurrencyKind), ValidTo: fmtDatePtr(ch.ValidTo), Status: ch.Status,
				})
			}
			if c.PeriodStart != nil {
				s := c.PeriodStart.Format("2006-01-02")
				dto.PeriodStart = &s
			}
			if c.PeriodEnd != nil {
				e := c.PeriodEnd.Format("2006-01-02")
				dto.PeriodEnd = &e
			}
			dto.Selected = make([]OverviewChipDTO, len(c.Selected))
			for j, r := range c.Selected {
				dto.Selected[j] = OverviewChipDTO{OfferID: r.OfferID, RawTitle: r.RawTitle, Kind: string(r.Kind), Percent: decToStr(r.Percent), Emoji: r.Emoji}
			}
			for _, r := range c.Specials {
				dto.Specials = append(dto.Specials, OverviewChipDTO{OfferID: r.OfferID, RawTitle: r.RawTitle, Kind: string(r.Kind), Percent: decToStr(r.Percent), Emoji: r.Emoji})
			}
			out.Body.Clients[i] = dto
		}
		return out, nil
	})

	// --- lookup (S3) ---

	huma.Register(api, huma.Operation{
		OperationID: "cashback-chain-board", Method: http.MethodGet,
		Path: "/api/v1/cashback/chain-board", Summary: "«Чем платить» in a chain — the MCC board over the codes each client's cards get there", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		Chain int64  `query:"chain" required:"true"`
		Place string `query:"place" enum:",offline,online,app,pickup" doc:"one of the chain's places; empty — any"`
		Date  string `query:"date" doc:"YYYY-MM-DD; defaults to today"`
	}) (*struct{ Body ChainBoardDTO }, error) {
		onDate := s.today()
		if in.Date != "" {
			var err error
			if onDate, err = parseDate(in.Date, "дата"); err != nil {
				return nil, err
			}
		}
		board, err := s.LookupByChain(ctx, auth.UserID(ctx), in.Chain, in.Place, onDate)
		if errors.Is(err, ErrNotFound) {
			return nil, huma.Error404NotFound("сеть не найдена")
		}
		if err != nil {
			return nil, err
		}
		return &struct{ Body ChainBoardDTO }{chainBoardDTO(board)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-shop-cards", Method: http.MethodGet,
		Path: "/api/v1/cashback/shop-cards", Summary: "The one card to pay with, for each chain and MCC of a search page", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		Chains  []int64 `query:"chain,explode" maxItems:"200"`
		Codes   []int16 `query:"code,explode" maxItems:"200"`
		InChain int64   `query:"in_chain" doc:"the chain whose shops the codes are asked for"`
		Friends bool    `query:"friends" doc:"let friends' cards answer too"`
		Date    string  `query:"date" doc:"YYYY-MM-DD; defaults to today"`
	}) (*struct{ Body ShopCardsDTO }, error) {
		onDate := s.today()
		if in.Date != "" {
			var err error
			if onDate, err = parseDate(in.Date, "дата"); err != nil {
				return nil, err
			}
		}
		cards, err := s.ShopCards(ctx, auth.UserID(ctx), in.Chains, in.Codes, in.InChain, in.Friends, onDate)
		if err != nil {
			return nil, err
		}
		out := ShopCardsDTO{Chains: []ChainCardsDTO{}, Codes: []CodeCardDTO{}}
		for _, id := range slices.Sorted(maps.Keys(cards.Chains)) {
			row := ChainCardsDTO{Chain: id}
			for _, c := range cards.Chains[id] {
				row.Cards = append(row.Cards, shopCardDTO(c))
			}
			out.Chains = append(out.Chains, row)
		}
		for _, code := range slices.Sorted(maps.Keys(cards.Codes)) {
			out.Codes = append(out.Codes, CodeCardDTO{Code: chainCodes([]int16{code})[0], Card: shopCardDTO(cards.Codes[code])})
		}
		return &struct{ Body ShopCardsDTO }{out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-mcc-board", Method: http.MethodGet,
		Path: "/api/v1/cashback/mcc-board", Summary: "«Чем платить» for one MCC — exact per-bank matching", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		Code  int16     `query:"code" minimum:"1" maximum:"9999" doc:"MCC code"`
		Point uuid.UUID `query:"point" doc:"the точка the code is asked for; matters for the codes an ecosystem's shops share"`
		Date  string    `query:"date" doc:"YYYY-MM-DD; defaults to today"`
	}) (*struct {
		Body struct {
			Ranked          []ChainEntryDTO     `json:"ranked,omitempty" doc:"selected rows whose bank counts this code in that category (bank_category_mcc) — own + friends'"`
			Available       []ChainAvailableDTO `json:"available,omitempty" doc:"exact-matched menu rows still pickable («свободный слот»)"`
			Blocked         []ChainAvailableDTO `json:"blocked,omitempty" doc:"exact-matched menu rows this period can no longer take (slots_full/locked) — shown apart, the client still answers with its base row"`
			FriendAvailable []ChainAvailableDTO `json:"friend_available,omitempty" doc:"a friend's shared menu row holding this code that they have not picked and still can — display only, offer_id is 0: the action is asking them"`
			Base            []ChainEntryDTO     `json:"base,omitempty" doc:"«Кешбэк на всё»: clients whose only answer is the selected base row — incl. every bank without ingested MCC memberships"`
			By              *PointBasisDTO      `json:"by,omitempty" doc:"how the точка was judged; only for a code shared by an ecosystem's shops"`
			Limited         []ShopCardDTO       `json:"limited,omitempty" doc:"for a точка of a chain: the banks' rows that pay for some of its purchases only"`
		}
	}, error) {
		onDate := s.today()
		if in.Date != "" {
			var err error
			if onDate, err = parseDate(in.Date, "дата"); err != nil {
				return nil, err
			}
		}
		var board PointBoard
		var err error
		if in.Point != uuid.Nil {
			board, err = s.LookupByPoint(ctx, auth.UserID(ctx), in.Code, in.Point, onDate)
		} else {
			var plain MCCBoard
			plain, err = s.LookupByMCC(ctx, auth.UserID(ctx), in.Code, onDate)
			board.ChainBoard = boardOfOneCode(plain)
		}
		if err != nil {
			return nil, err
		}
		out := &struct {
			Body struct {
				Ranked          []ChainEntryDTO     `json:"ranked,omitempty" doc:"selected rows whose bank counts this code in that category (bank_category_mcc) — own + friends'"`
				Available       []ChainAvailableDTO `json:"available,omitempty" doc:"exact-matched menu rows still pickable («свободный слот»)"`
				Blocked         []ChainAvailableDTO `json:"blocked,omitempty" doc:"exact-matched menu rows this period can no longer take (slots_full/locked) — shown apart, the client still answers with its base row"`
				FriendAvailable []ChainAvailableDTO `json:"friend_available,omitempty" doc:"a friend's shared menu row holding this code that they have not picked and still can — display only, offer_id is 0: the action is asking them"`
				Base            []ChainEntryDTO     `json:"base,omitempty" doc:"«Кешбэк на всё»: clients whose only answer is the selected base row — incl. every bank without ingested MCC memberships"`
				By              *PointBasisDTO      `json:"by,omitempty" doc:"how the точка was judged; only for a code shared by an ecosystem's shops"`
				Limited         []ShopCardDTO       `json:"limited,omitempty" doc:"for a точка of a chain: the banks' rows that pay for some of its purchases only"`
			}
		}{}
		rows := chainBoardDTO(board.ChainBoard)
		out.Body.Ranked, out.Body.Base, out.Body.Limited = rows.Ranked, rows.Base, rows.Limited
		out.Body.Available, out.Body.Blocked, out.Body.FriendAvailable = rows.Available, rows.Blocked, rows.FriendAvailable
		if board.NamedCode != 0 || board.ChainID != 0 || board.Unknown {
			out.Body.By = &PointBasisDTO{ChainID: board.ChainID, ChainName: board.ChainName, Unknown: board.Unknown}
			if board.NamedCode != 0 {
				out.Body.By.Code = fmt.Sprintf("%04d", board.NamedCode)
			}
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-lookup", Method: http.MethodGet,
		Path: "/api/v1/cashback/lookup", Summary: "«Какой картой платить?» for a canonical category", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		Category string `query:"category" required:"true" doc:"canonical category slug"`
		Date     string `query:"date" doc:"YYYY-MM-DD; defaults to today"`
	}) (*struct {
		Body struct {
			Category        CanonicalCategoryDTO `json:"category"`
			Date            string               `json:"date"`
			Ranked          []LookupEntryDTO     `json:"ranked" doc:"regular + super + special, marked by kind (invariant 6 amendment 2026-07-27)"`
			Fallback        []LookupEntryDTO     `json:"fallback,omitempty" doc:"selected «За все покупки» — pays when nothing ranks"`
			Available       []AvailableEntryDTO  `json:"available,omitempty" doc:"S3b: offered-but-unselected menu rows, actionable verdicts first"`
			Blocked         []AvailableEntryDTO  `json:"blocked,omitempty" doc:"offered-but-unselected rows this period can no longer take (slots_full/locked)"`
			FriendAvailable []AvailableEntryDTO  `json:"friend_available,omitempty" doc:"a friend's shared menu row they have not picked and still have room for — display only, no offer id"`
			Partner         []PartnerOfferDTO    `json:"partner,omitempty"`
			Message         string               `json:"message,omitempty"`
			Services        []ShopCardDTO        `json:"services,omitempty" doc:"rows of the banks' own services («Альфа-Тревел»): they pay here only when the purchase goes through the service"`
		}
	}, error) {
		onDate := s.today()
		if in.Date != "" {
			var err error
			if onDate, err = parseDate(in.Date, "дата"); err != nil {
				return nil, err
			}
		}
		res, err := s.Lookup(ctx, auth.UserID(ctx), in.Category, onDate)
		if err != nil {
			return nil, httpErr(err)
		}
		out := &struct {
			Body struct {
				Category        CanonicalCategoryDTO `json:"category"`
				Date            string               `json:"date"`
				Ranked          []LookupEntryDTO     `json:"ranked" doc:"regular + super + special, marked by kind (invariant 6 amendment 2026-07-27)"`
				Fallback        []LookupEntryDTO     `json:"fallback,omitempty" doc:"selected «За все покупки» — pays when nothing ranks"`
				Available       []AvailableEntryDTO  `json:"available,omitempty" doc:"S3b: offered-but-unselected menu rows, actionable verdicts first"`
				Blocked         []AvailableEntryDTO  `json:"blocked,omitempty" doc:"offered-but-unselected rows this period can no longer take (slots_full/locked)"`
				FriendAvailable []AvailableEntryDTO  `json:"friend_available,omitempty" doc:"a friend's shared menu row they have not picked and still have room for — display only, no offer id"`
				Partner         []PartnerOfferDTO    `json:"partner,omitempty"`
				Message         string               `json:"message,omitempty"`
				Services        []ShopCardDTO        `json:"services,omitempty" doc:"rows of the banks' own services («Альфа-Тревел»): they pay here only when the purchase goes through the service"`
			}
		}{}
		out.Body.Services = shopCardDTOs(res.Services)
		out.Body.Category = CanonicalCategoryDTO{ID: res.Category.ID, Slug: res.Category.Slug, TitleRu: res.Category.TitleRu, Emoji: res.Category.Emoji}
		out.Body.Date = onDate.Format("2006-01-02")
		out.Body.Ranked = make([]LookupEntryDTO, len(res.Ranked))
		for i, e := range res.Ranked {
			out.Body.Ranked[i] = lookupEntryDTO(e)
		}
		for _, e := range res.Fallback {
			out.Body.Fallback = append(out.Body.Fallback, lookupEntryDTO(e))
		}
		for _, a := range res.Available {
			out.Body.Available = append(out.Body.Available, availableEntryDTO(a))
		}
		for _, a := range res.Blocked {
			out.Body.Blocked = append(out.Body.Blocked, availableEntryDTO(a))
		}
		for _, a := range res.FriendAvailable {
			out.Body.FriendAvailable = append(out.Body.FriendAvailable, availableEntryDTO(a))
		}
		for _, p := range res.Partner {
			out.Body.Partner = append(out.Body.Partner, PartnerOfferDTO{
				ID: p.ID, BankID: p.BankID, BankName: p.BankName, BankClientID: p.BankClientID,
				MerchantTitle: p.MerchantTitle, Percent: decToStr(p.Percent),
				ValidFrom: fmtDatePtr(p.ValidFrom), ValidTo: fmtDatePtr(p.ValidTo),
				CapValue: decToStr(p.CapValue), MinAmount: decToStr(p.MinAmount), Notes: p.Notes,
			})
		}
		// The dead-end message only when there is truly nothing — neither
		// ranked nor available (spec S3b), nor a bank's service.
		if len(out.Body.Ranked) == 0 && len(out.Body.Available) == 0 && len(out.Body.Services) == 0 {
			out.Body.Message = "нет активных выборов"
		}
		return out, nil
	})

	// --- partner offers (record-only, S4) ---

	huma.Register(api, huma.Operation{
		OperationID: "cashback-partner-offer-create", Method: http.MethodPost,
		Path: "/api/v1/cashback/partner-offers", Summary: "Record a partner offer", Tags: []string{"cashback"},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *struct {
		Body struct {
			BankID        int32       `json:"bank_id"`
			BankClientID  *int64      `json:"bank_client_id,omitempty"`
			MerchantTitle string      `json:"merchant_title" minLength:"1"`
			Percent       *string     `json:"percent,omitempty"`
			ValidFrom     *string     `json:"valid_from,omitempty" format:"date"`
			ValidTo       *string     `json:"valid_to,omitempty" format:"date"`
			CapValue      *string     `json:"cap_value,omitempty"`
			MinAmount     *string     `json:"min_amount,omitempty" doc:"minimum qualifying purchase («от 2 000 ₽»); display only"`
			Notes         *string     `json:"notes,omitempty"`
			AttachmentIDs []uuid.UUID `json:"attachment_ids,omitempty" maxItems:"10" doc:"скриншоты, уже загруженные через /attachments"`
			PartnerV2Input
		}
	}) (*struct{ Body PartnerOfferDTO }, error) {
		f, err := parsePartnerFields(in.Body.Percent, in.Body.CapValue, in.Body.MinAmount,
			in.Body.ValidFrom, in.Body.ValidTo)
		if err != nil {
			return nil, err
		}
		if err := s.AssertOwnsClient(ctx, auth.UserID(ctx), in.Body.BankClientID); err != nil {
			return nil, httpErr(err)
		}
		if err := s.assertOwnsAttachments(ctx, auth.UserID(ctx), in.Body.AttachmentIDs); err != nil {
			return nil, httpErr(err)
		}
		scope, mk, ck, activatedAt, err := partnerV2Params(in.Body.PartnerV2Input, nil)
		if err != nil {
			return nil, err
		}
		p, err := s.Q.CreatePartnerOffer(ctx, db.CreatePartnerOfferParams{
			UserID: auth.UserID(ctx), BankID: in.Body.BankID, BankClientID: in.Body.BankClientID,
			MerchantTitle: in.Body.MerchantTitle, Percent: f.percent,
			ValidFrom: f.from, ValidTo: f.to, CapValue: f.cap, MinAmount: f.min,
			Notes:     in.Body.Notes,
			ScopeKind: scope, CanonicalCategoryID: in.Body.CanonicalCategoryID,
			MerchantKind: mk, CurrencyKind: ck,
			RequiresActivation: in.Body.RequiresActivation, ActivatedAt: activatedAt,
		})
		if err != nil {
			return nil, httpErr(err)
		}
		if err := s.attachToPartner(ctx, auth.UserID(ctx), p.ID, in.Body.AttachmentIDs); err != nil {
			return nil, err
		}
		out := partnerOfferDTO(p, s.today())
		out.AttachmentIDs = in.Body.AttachmentIDs
		return &struct{ Body PartnerOfferDTO }{out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-partner-offer-get", Method: http.MethodGet,
		Path: "/api/v1/cashback/partner-offers/{id}", Summary: "One partner offer with its screenshots", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		ID int64 `path:"id"`
	}) (*struct{ Body PartnerOfferDTO }, error) {
		row, err := s.Q.GetPartnerOfferForUser(ctx, db.GetPartnerOfferForUserParams{
			ID: in.ID, UserID: auth.UserID(ctx),
		})
		if err != nil {
			return nil, httpErr(notFound(err))
		}
		out := partnerRowDTO(db.ListPartnerOffersForUserRow(row), s.today())
		atts, err := s.Q.ListPartnerOfferAttachments(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		out.AttachmentIDs = make([]uuid.UUID, len(atts))
		for i, a := range atts {
			out.AttachmentIDs[i] = a.ID
		}
		return &struct{ Body PartnerOfferDTO }{out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-partner-offer-update", Method: http.MethodPut,
		Path: "/api/v1/cashback/partner-offers/{id}", Summary: "Correct a recorded partner offer", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		ID   int64 `path:"id"`
		Body struct {
			BankID        int32   `json:"bank_id"`
			BankClientID  *int64  `json:"bank_client_id,omitempty"`
			MerchantTitle string  `json:"merchant_title" minLength:"1"`
			Percent       *string `json:"percent,omitempty"`
			ValidFrom     *string `json:"valid_from,omitempty" format:"date"`
			ValidTo       *string `json:"valid_to,omitempty" format:"date"`
			CapValue      *string `json:"cap_value,omitempty"`
			MinAmount     *string `json:"min_amount,omitempty"`
			Notes         *string `json:"notes,omitempty"`
			PartnerV2Input
		}
	}) (*struct{ Body PartnerOfferDTO }, error) {
		f, err := parsePartnerFields(in.Body.Percent, in.Body.CapValue, in.Body.MinAmount,
			in.Body.ValidFrom, in.Body.ValidTo)
		if err != nil {
			return nil, err
		}
		if err := s.AssertOwnsClient(ctx, auth.UserID(ctx), in.Body.BankClientID); err != nil {
			return nil, httpErr(err)
		}
		// The current row supplies the activation moment: re-sending
		// activated=true must not move a timestamp already recorded.
		prev, err := s.Q.GetPartnerOfferForUser(ctx, db.GetPartnerOfferForUserParams{ID: in.ID, UserID: auth.UserID(ctx)})
		if err != nil {
			return nil, httpErr(notFound(err))
		}
		scope, mk, ck, activatedAt, err := partnerV2Params(in.Body.PartnerV2Input, prev.ActivatedAt)
		if err != nil {
			return nil, err
		}
		p, err := s.Q.UpdatePartnerOfferForUser(ctx, db.UpdatePartnerOfferForUserParams{
			ID: in.ID, UserID: auth.UserID(ctx),
			BankID: in.Body.BankID, BankClientID: in.Body.BankClientID,
			MerchantTitle: in.Body.MerchantTitle, Percent: f.percent,
			ValidFrom: f.from, ValidTo: f.to, CapValue: f.cap, MinAmount: f.min,
			Notes:     in.Body.Notes,
			ScopeKind: scope, CanonicalCategoryID: in.Body.CanonicalCategoryID,
			MerchantKind: mk, CurrencyKind: ck,
			RequiresActivation: in.Body.RequiresActivation, ActivatedAt: activatedAt,
		})
		if err != nil {
			return nil, httpErr(notFound(err))
		}
		return &struct{ Body PartnerOfferDTO }{partnerOfferDTO(p, s.today())}, nil
	})

	// «Завершить» / «Вернуть»: a dated event pair — valid_to is never
	// rewritten (it stays the recorded bank term), so undo is lossless.
	huma.Register(api, huma.Operation{
		OperationID: "cashback-partner-offer-end", Method: http.MethodPost,
		Path: "/api/v1/cashback/partner-offers/{id}/end", Summary: "End a partner offer (undoable)", Tags: []string{"cashback"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID int64 `path:"id"`
	}) (*struct{}, error) {
		n, err := s.Q.EndPartnerOfferForUser(ctx, db.EndPartnerOfferForUserParams{ID: in.ID, UserID: auth.UserID(ctx)})
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, huma.Error404NotFound("не найдено")
		}
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-partner-offer-reopen", Method: http.MethodPost,
		Path: "/api/v1/cashback/partner-offers/{id}/reopen", Summary: "Reopen an ended partner offer", Tags: []string{"cashback"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID int64 `path:"id"`
	}) (*struct{}, error) {
		n, err := s.Q.ReopenPartnerOfferForUser(ctx, db.ReopenPartnerOfferForUserParams{ID: in.ID, UserID: auth.UserID(ctx)})
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, huma.Error404NotFound("не найдено")
		}
		return &struct{}{}, nil
	})

	// The точка продаж match: alive offers whose merchant name matches the
	// queried point, normalized both directions — honest name-based
	// matching, flagged as such by shape (it is a separate list, never
	// merged into the category ranking).
	huma.Register(api, huma.Operation{
		OperationID: "cashback-partner-offer-match", Method: http.MethodGet,
		Path: "/api/v1/cashback/partner-offers/match", Summary: "Partner offers matching a merchant name", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		Query string `query:"query" minLength:"1" doc:"merchant / точка продаж name"`
		Date  string `query:"date" doc:"YYYY-MM-DD; defaults to today"`
	}) (*struct {
		Body struct {
			Matches []LookupEntryDTO `json:"matches,omitempty"`
		}
	}, error) {
		onDate := s.today()
		if in.Date != "" {
			var err error
			if onDate, err = parseDate(in.Date, "дата"); err != nil {
				return nil, err
			}
		}
		entries, err := s.MatchPartnerOffers(ctx, auth.UserID(ctx), in.Query, onDate)
		if err != nil {
			return nil, err
		}
		out := &struct {
			Body struct {
				Matches []LookupEntryDTO `json:"matches,omitempty"`
			}
		}{}
		for _, e := range entries {
			out.Body.Matches = append(out.Body.Matches, lookupEntryDTO(e))
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-partner-offer-attach", Method: http.MethodPost,
		Path: "/api/v1/cashback/partner-offers/{id}/attachments", Summary: "Attach a screenshot", Tags: []string{"cashback"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID   int64 `path:"id"`
		Body struct {
			AttachmentID uuid.UUID `json:"attachment_id"`
		}
	}) (*struct{}, error) {
		userID := auth.UserID(ctx)
		if _, err := s.Q.GetPartnerOfferForUser(ctx, db.GetPartnerOfferForUserParams{ID: in.ID, UserID: userID}); err != nil {
			return nil, httpErr(notFound(err))
		}
		if err := s.attachToPartner(ctx, userID, in.ID, []uuid.UUID{in.Body.AttachmentID}); err != nil {
			return nil, err
		}
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-partner-offer-detach", Method: http.MethodDelete,
		Path: "/api/v1/cashback/partner-offers/{id}/attachments/{attachment_id}", Summary: "Remove a screenshot", Tags: []string{"cashback"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID           int64     `path:"id"`
		AttachmentID uuid.UUID `path:"attachment_id"`
	}) (*struct{}, error) {
		if err := s.DetachPartnerScreenshot(ctx, auth.UserID(ctx), in.ID, in.AttachmentID); err != nil {
			return nil, httpErr(err)
		}
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-partner-offer-list", Method: http.MethodGet,
		Path: "/api/v1/cashback/partner-offers", Summary: "List partner offers", Tags: []string{"cashback"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []PartnerOfferDTO }, error) {
		rows, err := s.Q.ListPartnerOffersForUser(ctx, auth.UserID(ctx))
		if err != nil {
			return nil, err
		}
		out := make([]PartnerOfferDTO, len(rows))
		for i, p := range rows {
			out[i] = partnerRowDTO(p, s.today())
		}
		return &struct{ Body []PartnerOfferDTO }{out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-partner-offer-delete", Method: http.MethodDelete,
		Path: "/api/v1/cashback/partner-offers/{id}", Summary: "Delete a partner offer", Tags: []string{"cashback"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID int64 `path:"id"`
	}) (*struct{}, error) {
		if err := s.DeletePartnerOffer(ctx, auth.UserID(ctx), in.ID); err != nil {
			return nil, httpErr(err)
		}
		return &struct{}{}, nil
	})

	// --- Screenshot recognizer (docs/specs/cashback-recognizer.md): the
	// job extracts a prefill draft; commit replays the four existing
	// write endpoints. 202 = accepted for background processing (~2.5
	// min/screenshot on the reference model) — poll the GET below. ---

	huma.Register(api, huma.Operation{
		OperationID: "cashback-recognition-create", Method: http.MethodPost,
		Path: "/api/v1/cashback/recognitions", Summary: "Start recognizing uploaded picker screenshots", Tags: []string{"cashback"},
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *struct {
		Body struct {
			BankClientID  int64       `json:"bank_client_id"`
			AttachmentIDs []uuid.UUID `json:"attachment_ids" minItems:"1" maxItems:"10"`
		}
	}) (*struct{ Body RecognitionJobDTO }, error) {
		job, err := s.StartRecognition(ctx, auth.UserID(ctx), in.Body.BankClientID, in.Body.AttachmentIDs)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body RecognitionJobDTO }{job}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-recognition-get", Method: http.MethodGet,
		Path: "/api/v1/cashback/recognitions/{id}", Summary: "Poll a recognition job", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		ID uuid.UUID `path:"id"`
	}) (*struct{ Body RecognitionJobDTO }, error) {
		job, err := s.GetRecognition(auth.UserID(ctx), in.ID)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body RecognitionJobDTO }{job}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-recognition-cancel", Method: http.MethodPost,
		Path: "/api/v1/cashback/recognitions/{id}/cancel", Summary: "Stop a recognition job, keeping the screenshots already read", Tags: []string{"cashback"},
	}, func(ctx context.Context, in *struct {
		ID uuid.UUID `path:"id"`
	}) (*struct{ Body RecognitionJobDTO }, error) {
		job, err := s.CancelRecognition(ctx, auth.UserID(ctx), in.ID)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body RecognitionJobDTO }{job}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "cashback-friends", Method: http.MethodGet,
		Path: "/api/v1/cashback/friends", Summary: "Кешбэк друзей: shared clients' window (current + next month)", Tags: []string{"cashback"},
		// No date parameter on purpose (invariant 8): the shared window is
		// [today .. end of next month] from SERVER time — a caller-supplied
		// date must never page a friend's history.
	}, func(ctx context.Context, _ *struct{}) (*struct {
		Body struct {
			Friends []FriendCashbackDTO `json:"friends"`
		}
	}, error) {
		views, err := s.FriendsOffers(ctx, auth.UserID(ctx), s.today())
		if err != nil {
			return nil, httpErr(err)
		}
		out := &struct {
			Body struct {
				Friends []FriendCashbackDTO `json:"friends"`
			}
		}{}
		out.Body.Friends = make([]FriendCashbackDTO, len(views))
		for i, v := range views {
			out.Body.Friends[i] = friendCashbackDTO(v)
		}
		return out, nil
	})
}

// FriendOfferDTO is one row of a friend's shared picture. Deliberately no
// cap/limit fields — «лимиты не передаются» is a published-policy statement
// (friends-sharing invariant 4), enforced by shape, not filtering.
type FriendOfferDTO struct {
	RawTitle     string  `json:"raw_title"`
	Emoji        string  `json:"emoji,omitempty" doc:"the row's icon — its catalog row's, else the canonical category's"`
	Percent      *string `json:"percent,omitempty"`
	Kind         string  `json:"kind"` // regular | super | special — the UI golds барабан/спец
	CurrencyKind string  `json:"currency_kind"`
	PointsLabel  string  `json:"points_label,omitempty"`
}

// FriendPeriodDTO is one period inside the shared window — the current one
// and anything reaching into next month (invariant 8), earliest first.
type FriendPeriodDTO struct {
	PeriodStart string           `json:"period_start"`
	PeriodEnd   string           `json:"period_end"`
	Selected    []FriendOfferDTO `json:"selected"`
	Granted     []FriendOfferDTO `json:"granted" doc:"барабан/спец — granted, not chosen"`
	Menu        []FriendOfferDTO `json:"menu" doc:"unselected rows — «ты можешь выбрать X»"`
}

type FriendSharedClientDTO struct {
	BankClientID int64             `json:"bank_client_id"`
	BankName     string            `json:"bank_name"`
	HolderLabel  string            `json:"holder_label,omitempty"`
	Periods      []FriendPeriodDTO `json:"periods" doc:"periods in the shared window [today .. конец следующего месяца]; empty — ничего не внесено"`
}

type FriendCashbackDTO struct {
	UserID      uuid.UUID               `json:"user_id"`
	Username    string                  `json:"username"`
	DisplayName string                  `json:"display_name"`
	Clients     []FriendSharedClientDTO `json:"clients"`
}

func friendCashbackDTO(v FriendView) FriendCashbackDTO {
	out := FriendCashbackDTO{
		UserID: v.UserID, Username: v.Username, DisplayName: v.DisplayName,
		Clients: make([]FriendSharedClientDTO, len(v.Clients)),
	}
	offerDTOs := func(rows []FriendOfferView) []FriendOfferDTO {
		dtos := make([]FriendOfferDTO, len(rows))
		for i, r := range rows {
			dtos[i] = FriendOfferDTO{
				RawTitle: r.RawTitle, Emoji: r.Emoji, Percent: decToStr(r.Percent), Kind: string(r.Kind),
				CurrencyKind: string(r.CurrencyKind), PointsLabel: r.PointsLabel,
			}
		}
		return dtos
	}
	for i, c := range v.Clients {
		dto := FriendSharedClientDTO{
			BankClientID: c.BankClientID, BankName: c.BankName, HolderLabel: c.HolderLabel,
			Periods: make([]FriendPeriodDTO, len(c.Periods)),
		}
		for j, p := range c.Periods {
			dto.Periods[j] = FriendPeriodDTO{
				PeriodStart: p.Period.Start.Format("2006-01-02"),
				PeriodEnd:   p.Period.End.Format("2006-01-02"),
				Selected:    offerDTOs(p.Selected), Granted: offerDTOs(p.Granted), Menu: offerDTOs(p.Menu),
			}
		}
		out.Clients[i] = dto
	}
	return out
}
