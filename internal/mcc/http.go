package mcc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/sqkrv/sharespences/internal/auth"
	"github.com/sqkrv/sharespences/internal/db"
)

// CodeDTO is one dictionary entry; Code is zero-padded («0742») — the form
// banks print.
type CodeDTO struct {
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	Note        string  `json:"note,omitempty" doc:"set when the code alone does not tell the category: the cashback depends on the shop"`
}

func codeDTO(m db.Mcc) CodeDTO {
	return CodeDTO{Code: FormatCode(m.Code), Name: m.Name, Description: m.Description, Note: CodeNote(m.Code)}
}

// ResolveEntryDTO — one bank's catalog category containing the code.
type ResolveEntryDTO struct {
	BankID         int32   `json:"bank_id"`
	BankName       string  `json:"bank_name"`
	BankColorHex   *string `json:"bank_color_hex,omitempty"`
	BankCategoryID int64   `json:"bank_category_id"`
	Title          string  `json:"title"`
	Kind           string  `json:"kind"` // regular | super | special — special pays only in its channel
	Emoji          *string `json:"emoji,omitempty"`
	CanonicalSlug  *string `json:"canonical_slug,omitempty"`
	CanonicalTitle *string `json:"canonical_title,omitempty"`
	Note           *string `json:"note,omitempty"`
}

// CanonicalRefDTO — a distinct canonical category among the resolutions;
// feeds the existing cashback category lookup («Какой картой?»).
type CanonicalRefDTO struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

// MerchantDTO — one point of sale from the imported merchant base
// (mcc-codes.ru scrape; данные mcc-codes.ru — the SPA renders the credit).
type MerchantDTO struct {
	ID            string  `json:"id"` // the site's own row UUID — stable across re-imports
	Name          string  `json:"name"`
	MerchantTitle *string `json:"merchant_title,omitempty"`
	MCC           string  `json:"mcc"` // zero-padded
	Type          *string `json:"type,omitempty" enum:"offline,online,app,other"`
	Address       *string `json:"address,omitempty"`
	// Origin says where the row came from, which is what lets a client
	// credit mcc-codes.ru for the rows that are actually theirs once the
	// base is mixed (00027).
	Origin string `json:"origin" enum:"mcc_codes,user_manual,user_transaction,admin"`
	// Confirmations is mcc-codes.ru's own counter; UserConfirmations is
	// this app's. Kept apart deliberately — they count different things.
	Confirmations     int64      `json:"confirmations"`
	UserConfirmations int64      `json:"user_confirmations"`
	LastConfirmedAt   *time.Time `json:"last_confirmed_at,omitempty"`
	Status            string     `json:"status,omitempty" enum:"approved,pending" doc:"pending rows are the caller's own submissions awaiting moderation"`
	PaymentSystem     string     `json:"payment_system,omitempty" enum:"visa,mastercard,mir,unionpay,american_express" doc:"the card's payment system the code was seen with; only on a single point, absent when not stated"`
	Comment           *string    `json:"comment,omitempty" doc:"free text from whoever added the point; only on a single point"`
	// Chain is what the point's own screen draws beside its name.
	Chain *ChainRefDTO `json:"chain,omitempty" doc:"the chain the point belongs to; only in the answer for one point"`
}

// ChainRefDTO names a chain without its codes.
type ChainRefDTO struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	LogoURL string `json:"logo_url,omitempty"`
}

// SimilarPointDTO is one 5e duplicate-net hit: an existing точка the form
// offers to open instead of creating a copy.
type SimilarPointDTO struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	MCC           string `json:"mcc"`
	PaymentSystem string `json:"payment_system,omitempty" enum:"visa,mastercard,mir,unionpay,american_express"`
}

// MerchantSearchDTO wraps the page in an object so the count travels with
// it: a broad query matches hundreds of rows, and a bare array cannot say
// whether the list ended or the page did.
type MerchantSearchDTO struct {
	Items []MerchantDTO `json:"items"`
	Total int64         `json:"total" doc:"matches in the whole base, not just this page"`
}

// ChainCodeDTO is one code of a chain and what it depends on. Every condition
// is optional: a code with none applies whatever the purchase looks like.
type ChainCodeDTO struct {
	MCC           string `json:"mcc"`
	Name          string `json:"name"`
	ShownFirst    bool   `json:"shown_first" doc:"false — «также встречается»: met in the records, not expected"`
	Place         string `json:"place,omitempty" enum:"offline,online,app,pickup" doc:"where the purchase is paid; pickup = on receiving the order"`
	PaymentSystem string `json:"payment_system,omitempty" enum:"visa,mastercard,mir,unionpay,american_express"`
	PaymentMethod string `json:"payment_method,omitempty" enum:"sbp,yandex_pay" doc:"set when the code belongs to a way of paying, not to a card"`
	Note          string `json:"note,omitempty"`
	RecentCount   int32  `json:"recent_count"`
}

// ChainDTO is a shop brand. Clients must expect several codes shown first.
type ChainDTO struct {
	ID          int64          `json:"id"`
	Name        string         `json:"name"`
	Kind        string         `json:"kind"`
	Confidence  string         `json:"confidence,omitempty" enum:"few,changing" doc:"few — «Мало данных», changing — «Код меняется»; absent — the code is settled"`
	Codes       []ChainCodeDTO `json:"codes"`
	Places      []string       `json:"places,omitempty" doc:"the places the codes differ by, the default first; absent when the place changes nothing"`
	RecentCount int32          `json:"recent_count" doc:"records of the last two years behind the codes"`
	LastSeen    *string        `json:"last_seen,omitempty" doc:"YYYY-MM-DD of the newest record"`
	Points      int64          `json:"points" doc:"known points of sale of the chain"`
	Website     string         `json:"website,omitempty" doc:"host of the chain's site, without a scheme"`
	LogoURL     string         `json:"logo_url,omitempty" doc:"the address changes with the picture, so it may be kept forever"`
}

func chainDTO(c Chain) ChainDTO {
	d := ChainDTO{
		ID: c.ID, Name: c.Name, Kind: c.Kind, Confidence: c.Confidence,
		RecentCount: c.RecentCount, Points: c.Points, Places: c.Places(),
		Codes: make([]ChainCodeDTO, len(c.Codes)),
	}
	if c.LogoVersion != "" {
		d.LogoURL = fmt.Sprintf("/api/v1/mcc/chains/%d/logo?v=%s", c.ID, c.LogoVersion)
	}
	if len(c.Websites) > 0 {
		d.Website = c.Websites[0]
	}
	if c.LastSeen != nil {
		seen := c.LastSeen.Format(time.DateOnly)
		d.LastSeen = &seen
	}
	for i, code := range c.Codes {
		d.Codes[i] = ChainCodeDTO{
			MCC: FormatCode(code.MccCode), Name: code.MccName, ShownFirst: code.ShownFirst,
			Place: code.Place, PaymentSystem: code.PaymentSystem, PaymentMethod: code.PaymentMethod,
			RecentCount: code.RecentCount,
		}
		if code.Note != nil {
			d.Codes[i].Note = *code.Note
		}
	}
	return d
}

type logoOutput struct {
	ContentType  string `header:"Content-Type"`
	CacheControl string `header:"Cache-Control"`
	Body         []byte
}

// ShopDTO is one row of the shop search: exactly one of the two is set.
type ShopDTO struct {
	Chain *ChainDTO    `json:"chain,omitempty"`
	Point *MerchantDTO `json:"point,omitempty"`
}

type ShopSearchDTO struct {
	Items []ShopDTO `json:"items"`
	Total int64     `json:"total" doc:"rows in the whole answer, not just this page"`
}

func pointDTO(r db.ListPointsByIDRow) MerchantDTO {
	d := MerchantDTO{
		ID: r.ID.String(), Name: r.Name, MerchantTitle: r.MerchantTitle,
		Address: r.Address, LastConfirmedAt: r.LastConfirmedAt,
		Status: string(r.Status),
		Origin: r.Origin, UserConfirmations: r.UserConfirmations,
	}
	if r.MccCode != nil {
		d.MCC = FormatCode(*r.MccCode)
	}
	if r.PosType != "" {
		d.Type = &r.PosType
	}
	if r.Confirmations != nil {
		d.Confirmations = *r.Confirmations
	}
	return d
}

type ChangeDTO struct {
	ID             int64     `json:"id"`
	BankID         int32     `json:"bank_id"`
	BankName       string    `json:"bank_name"`
	BankCategoryID *int64    `json:"bank_category_id,omitempty"`
	CategoryTitle  string    `json:"category_title"`
	MCCCode        *string   `json:"mcc_code,omitempty"` // padded; null for category_* events
	Action         string    `json:"action" enum:"imported,added,removed,category_added,category_removed,excluded_imported,excluded_added,excluded_removed"`
	NotedAt        time.Time `json:"noted_at"`
	Source         string    `json:"source"`
	Note           *string   `json:"note,omitempty"`
}

func httpErr(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return huma.Error404NotFound(ErrNotFound.Error())
	case errors.Is(err, ErrChainNotFound):
		return huma.Error404NotFound(ErrChainNotFound.Error())
	case errors.Is(err, ErrMarkClosed), errors.Is(err, ErrMarkExists):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, ErrMarkLimit):
		return huma.Error429TooManyRequests(err.Error())
	case errors.Is(err, ErrBadCode):
		return huma.Error422UnprocessableEntity(ErrBadCode.Error())
	case errors.Is(err, ErrNotModerator):
		return huma.Error403Forbidden(ErrNotModerator.Error())
	}
	return err
}

// ModerationRowDTO is one row of the queue or review stream. DELIBERATELY
// no author field of any kind: the query never selects author_user_id, so
// this shape cannot leak the submitter (roles-moderation invariant 1).
type ModerationRowDTO struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	MerchantTitle *string `json:"merchant_title,omitempty"`
	MCC           string  `json:"mcc,omitempty"` // zero-padded
	MCCName       *string `json:"mcc_name,omitempty" doc:"словарное название кода — категория в свёрнутой строке"`
	Type          *string `json:"type,omitempty" enum:"offline,online,app,other"`
	Address       *string `json:"address,omitempty"`
	PaymentSystem string  `json:"payment_system,omitempty" enum:"visa,mastercard,mir,unionpay,american_express"`
	Comment       *string `json:"comment,omitempty"`
	Origin        string  `json:"origin" enum:"mcc_codes,user_manual,user_transaction,admin"`
	CreatedAt     string  `json:"created_at"`
	// ModeratedAt is the verdict moment — for a manual row also its publish
	// moment («одобрена 10.08» in the review stream). Published rows only.
	ModeratedAt *string `json:"moderated_at,omitempty"`
}

// RegisterHTTP mounts the MCC module's API (session-guarded like the rest
// of /api/v1).
func RegisterHTTP(api huma.API, s *Service) {
	huma.Register(api, huma.Operation{
		OperationID: "mcc-code-search", Method: http.MethodGet,
		Path: "/api/v1/mcc/codes", Summary: "Search the MCC dictionary (code prefix or name substring)", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		Query string `query:"query" required:"true" minLength:"1"`
		Limit int32  `query:"limit" default:"20" minimum:"1" maximum:"50"`
	}) (*struct{ Body []CodeDTO }, error) {
		rows, err := s.Search(ctx, in.Query, in.Limit)
		if err != nil {
			return nil, err
		}
		out := make([]CodeDTO, len(rows))
		for i, r := range rows {
			out[i] = codeDTO(r)
		}
		return &struct{ Body []CodeDTO }{out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-code-merchants", Method: http.MethodGet,
		Path: "/api/v1/mcc/codes/{code}/merchants", Summary: "Known points of sale carrying a code («Точки с кодом», 13a)", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		Code  int16 `path:"code" minimum:"1" maximum:"9999"`
		Limit int32 `query:"limit" default:"10" minimum:"1" maximum:"30"`
	}) (*struct{ Body []MerchantDTO }, error) {
		rows, err := s.MerchantsByCode(ctx, auth.UserID(ctx), in.Code, in.Limit)
		if err != nil {
			return nil, err
		}
		out := make([]MerchantDTO, len(rows))
		for i, r := range rows {
			d := MerchantDTO{
				ID: r.ID.String(), Name: r.Name, MerchantTitle: r.MerchantTitle,
				Address: r.Address, LastConfirmedAt: r.LastConfirmedAt,
				Status: string(r.Status),
				Origin: r.Origin, UserConfirmations: r.UserConfirmations,
			}
			if r.MccCode != nil {
				d.MCC = FormatCode(*r.MccCode)
			}
			if r.PosType != "" {
				t := r.PosType
				d.Type = &t
			}
			if r.Confirmations != nil {
				d.Confirmations = *r.Confirmations
			}
			out[i] = d
		}
		return &struct{ Body []MerchantDTO }{out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-point-get", Method: http.MethodGet,
		Path: "/api/v1/mcc/points-of-sale/{id}", Summary: "One point of sale — the «О точке» card", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		ID uuid.UUID `path:"id"`
	}) (*struct{ Body MerchantDTO }, error) {
		r, err := s.Point(ctx, auth.UserID(ctx), in.ID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, huma.Error404NotFound("точка не найдена")
			}
			return nil, err
		}
		d := MerchantDTO{
			ID: r.ID.String(), Name: r.Name, MerchantTitle: r.MerchantTitle,
			Address: r.Address, LastConfirmedAt: r.LastConfirmedAt,
			Status: string(r.Status),
			Origin: r.Origin, UserConfirmations: r.UserConfirmations,
			PaymentSystem: r.PaymentSystem, Comment: r.Comment,
		}
		if r.MccCode != nil {
			d.MCC = FormatCode(*r.MccCode)
		}
		if r.PosType != "" {
			t := r.PosType
			d.Type = &t
		}
		if r.Confirmations != nil {
			d.Confirmations = *r.Confirmations
		}
		if r.ChainID != nil {
			c, err := s.Chain(ctx, *r.ChainID)
			if err != nil {
				return nil, err
			}
			full := chainDTO(c)
			d.Chain = &ChainRefDTO{ID: full.ID, Name: full.Name, LogoURL: full.LogoURL}
		}
		return &struct{ Body MerchantDTO }{d}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-merchant-search", Method: http.MethodGet,
		Path: "/api/v1/mcc/merchants", Summary: "Search the merchant base (points of sale) by name", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		Query  string `query:"query" required:"true" minLength:"2"`
		Type   string `query:"type" enum:",offline,online,app,other" doc:"point-of-sale type; empty means any"`
		Limit  int32  `query:"limit" default:"20" minimum:"1" maximum:"50"`
		Offset int32  `query:"offset" default:"0" minimum:"0" doc:"rows to skip — the list pages as the user scrolls"`
	}) (*struct{ Body MerchantSearchDTO }, error) {
		rows, total, err := s.SearchMerchants(ctx, auth.UserID(ctx), in.Query, in.Type, in.Limit, in.Offset)
		if err != nil {
			return nil, err
		}
		out := make([]MerchantDTO, len(rows))
		for i, r := range rows {
			d := MerchantDTO{
				ID: r.ID.String(), Name: r.Name, MerchantTitle: r.MerchantTitle,
				Address: r.Address, LastConfirmedAt: r.LastConfirmedAt,
				Status: string(r.Status),
				Origin: r.Origin, UserConfirmations: r.UserConfirmations,
			}
			if r.MccCode != nil {
				d.MCC = FormatCode(*r.MccCode)
			}
			if r.PosType != "" {
				t := r.PosType
				d.Type = &t
			}
			if r.Confirmations != nil {
				d.Confirmations = *r.Confirmations
			}
			out[i] = d
		}
		return &struct{ Body MerchantSearchDTO }{MerchantSearchDTO{Items: out, Total: total}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-shop-search", Method: http.MethodGet,
		Path: "/api/v1/mcc/shops", Summary: "Search shops by name: one row per chain, single points as they are", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		Query  string `query:"query" required:"true" minLength:"2"`
		Type   string `query:"type" enum:",offline,online,app,other" doc:"point-of-sale type; empty means any"`
		Limit  int32  `query:"limit" default:"20" minimum:"1" maximum:"50"`
		Offset int32  `query:"offset" default:"0" minimum:"0"`
	}) (*struct{ Body ShopSearchDTO }, error) {
		rows, total, err := s.SearchShops(ctx, auth.UserID(ctx), in.Query, in.Type, in.Limit, in.Offset)
		if err != nil {
			return nil, err
		}
		out := make([]ShopDTO, len(rows))
		for i, r := range rows {
			if r.Chain != nil {
				d := chainDTO(*r.Chain)
				out[i].Chain = &d
			} else {
				d := pointDTO(*r.Point)
				out[i].Point = &d
			}
		}
		return &struct{ Body ShopSearchDTO }{ShopSearchDTO{Items: out, Total: total}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-chain-get", Method: http.MethodGet,
		Path: "/api/v1/mcc/chains/{id}", Summary: "One chain with its codes and what they depend on", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		ID int64 `path:"id"`
	}) (*struct{ Body ChainDTO }, error) {
		c, err := s.Chain(ctx, in.ID)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body ChainDTO }{chainDTO(c)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-code-chains", Method: http.MethodGet,
		Path: "/api/v1/mcc/codes/{code}/chains", Summary: "Chains expected to charge under a code", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		Code int16 `path:"code" minimum:"1" maximum:"9999"`
	}) (*struct{ Body []ChainDTO }, error) {
		chains, err := s.ChainsByCode(ctx, in.Code)
		if err != nil {
			return nil, err
		}
		out := make([]ChainDTO, len(chains))
		for i, c := range chains {
			out[i] = chainDTO(c)
		}
		return &struct{ Body []ChainDTO }{out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-chain-logo", Method: http.MethodGet,
		Path: "/api/v1/mcc/chains/{id}/logo", Summary: "A chain's logo", Tags: []string{"mcc"},
		Responses: map[string]*huma.Response{"200": {Description: "PNG, JPEG or WebP", Content: map[string]*huma.MediaType{"image/*": {}}}},
	}, func(ctx context.Context, in *struct {
		ID      int64  `path:"id"`
		Version string `query:"v" doc:"as given in logo_url"`
	}) (*logoOutput, error) {
		image, err := s.ChainLogo(ctx, in.ID)
		if err != nil {
			return nil, httpErr(err)
		}
		return &logoOutput{ContentType: LogoType(image), CacheControl: "private, max-age=31536000, immutable", Body: image}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-chain-points", Method: http.MethodGet,
		Path: "/api/v1/mcc/chains/{id}/points", Summary: "A chain's points of sale, freshest first", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		ID     int64  `path:"id"`
		Query  string `query:"query" doc:"words of the address, the name or the выписка string"`
		Limit  int32  `query:"limit" default:"10" minimum:"1" maximum:"50"`
		Offset int32  `query:"offset" default:"0" minimum:"0"`
	}) (*struct{ Body MerchantSearchDTO }, error) {
		rows, total, err := s.ChainPoints(ctx, in.ID, in.Query, in.Limit, in.Offset)
		if err != nil {
			return nil, err
		}
		out := make([]MerchantDTO, len(rows))
		for i, r := range rows {
			out[i] = pointDTO(db.ListPointsByIDRow{
				ID: r.ID, Name: r.Name, MerchantTitle: r.MerchantTitle, MccCode: r.MccCode, PosType: r.PosType,
				Address: r.Address, Confirmations: r.Confirmations, UserConfirmations: r.UserConfirmations,
				LastConfirmedAt: r.LastConfirmedAt, Status: r.Status, Origin: r.Origin,
			})
		}
		return &struct{ Body MerchantSearchDTO }{MerchantSearchDTO{Items: out, Total: total}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-pos-similar", Method: http.MethodGet,
		Path: "/api/v1/mcc/points-of-sale/similar", Summary: "Existing points that look like the one being created", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		Code string `query:"mcc" required:"true" pattern:"^[0-9]{3,4}$"`
		Name string `query:"name" required:"true" minLength:"2"`
		// Empty = not stated: then every record of the code counts.
		PaymentSystem string `query:"payment_system" enum:",visa,mastercard,mir,unionpay,american_express" doc:"leaves out the points that name another one"`
	}) (*struct{ Body []SimilarPointDTO }, error) {
		code, err := ParseCode(in.Code)
		if err != nil {
			return nil, httpErr(err)
		}
		rows, err := s.SimilarPoints(ctx, auth.UserID(ctx), code, in.Name, in.PaymentSystem)
		if err != nil {
			return nil, err
		}
		out := make([]SimilarPointDTO, len(rows))
		for i, r := range rows {
			out[i] = SimilarPointDTO{ID: r.ID.String(), Name: r.Name, PaymentSystem: r.PaymentSystem}
			if r.MccCode != nil {
				out[i].MCC = FormatCode(*r.MccCode)
			}
		}
		return &struct{ Body []SimilarPointDTO }{out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-pos-create", Method: http.MethodPost,
		Path: "/api/v1/mcc/points-of-sale", Summary: "Add a точка продаж (pending until moderated)", Tags: []string{"mcc"},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *struct {
		Body struct {
			MCC           string  `json:"mcc" pattern:"^[0-9]{3,4}$" doc:"4 цифры — из истории транзакций"`
			Name          string  `json:"name" minLength:"2" maxLength:"120"`
			MerchantTitle *string `json:"merchant_title,omitempty" maxLength:"120" doc:"как в выписке или SMS, латиницей"`
			Type          string  `json:"type" enum:"offline,online,app,other"`
			Address       *string `json:"address,omitempty" maxLength:"250" doc:"офлайн — адрес, онлайн — сайт, приложение — название, другое — описание"`
			PaymentSystem *string `json:"payment_system,omitempty" enum:"visa,mastercard,mir,unionpay,american_express" doc:"платёжная система карты, с которой получен код"`
			Comment       *string `json:"comment,omitempty" maxLength:"200" doc:"после модерации виден всем"`
		}
	}) (*struct{ Body MerchantDTO }, error) {
		code, err := ParseCode(in.Body.MCC)
		if err != nil {
			return nil, httpErr(err)
		}
		var system db.NullPaymentSystem
		if in.Body.PaymentSystem != nil {
			system = db.NullPaymentSystem{PaymentSystem: db.PaymentSystem(*in.Body.PaymentSystem), Valid: true}
		}
		p, err := s.CreatePoint(ctx, auth.UserID(ctx), db.CreateUserPointOfSaleParams{
			Name:          in.Body.Name,
			MerchantTitle: in.Body.MerchantTitle,
			MccCode:       &code,
			Type:          db.NullPointOfSaleType{PointOfSaleType: db.PointOfSaleType(in.Body.Type), Valid: true},
			Address:       in.Body.Address,
			PaymentSystem: system,
			Comment:       in.Body.Comment,
		})
		if err != nil {
			return nil, httpErr(err)
		}
		d := MerchantDTO{ID: p.ID.String(), Name: p.Name, MerchantTitle: p.MerchantTitle, Status: string(p.Status),
			PaymentSystem: string(p.PaymentSystem.PaymentSystem), Comment: p.Comment}
		if p.MccCode != nil {
			d.MCC = FormatCode(*p.MccCode)
		}
		return &struct{ Body MerchantDTO }{d}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-resolve", Method: http.MethodGet,
		Path: "/api/v1/mcc/resolve", Summary: "Which bank category the MCC falls into, per bank", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		Code string `query:"code" required:"true" pattern:"^[0-9]{3,4}$"`
	}) (*struct {
		Body struct {
			Code       CodeDTO           `json:"code"`
			Banks      []ResolveEntryDTO `json:"banks"`
			Canonicals []CanonicalRefDTO `json:"canonicals"`
		}
	}, error) {
		code, err := ParseCode(in.Code)
		if err != nil {
			return nil, httpErr(err)
		}
		entry, rows, err := s.Resolve(ctx, auth.UserID(ctx), code)
		if err != nil {
			return nil, httpErr(err)
		}
		out := &struct {
			Body struct {
				Code       CodeDTO           `json:"code"`
				Banks      []ResolveEntryDTO `json:"banks"`
				Canonicals []CanonicalRefDTO `json:"canonicals"`
			}
		}{}
		out.Body.Code = codeDTO(entry)
		out.Body.Banks = make([]ResolveEntryDTO, len(rows))
		for i, r := range rows {
			emoji := r.BankEmoji
			if emoji == nil {
				emoji = r.CanonicalEmoji
			}
			out.Body.Banks[i] = ResolveEntryDTO{
				BankID: r.BankID, BankName: r.BankName, BankColorHex: r.ColorHex,
				BankCategoryID: r.BankCategoryID, Title: r.Title, Kind: string(r.Kind),
				Emoji: emoji, CanonicalSlug: r.CanonicalSlug, CanonicalTitle: r.CanonicalTitle,
				Note: r.Note,
			}
		}
		for _, c := range DedupCanonicals(rows) {
			out.Body.Canonicals = append(out.Body.Canonicals, CanonicalRefDTO(c))
		}
		return out, nil
	})

	// --- moderation (roles-moderation.md): moderator+ only, same Russian
	// 403 on every refusal ---

	type moderationPage struct {
		Total int64              `json:"total"`
		Items []ModerationRowDTO `json:"items"`
	}
	rowDTO := func(id uuid.UUID, name string, merchantTitle *string, mccCode *int16, mccName *string,
		posType string, address *string, paymentSystem string, comment *string, origin string, createdAt time.Time) ModerationRowDTO {
		d := ModerationRowDTO{
			ID: id.String(), Name: name, MerchantTitle: merchantTitle, MCCName: mccName,
			Address: address, PaymentSystem: paymentSystem, Comment: comment, Origin: origin,
			CreatedAt: createdAt.Format("2006-01-02 15:04"),
		}
		if mccCode != nil {
			d.MCC = FormatCode(*mccCode)
		}
		if posType != "" {
			t := posType
			d.Type = &t
		}
		return d
	}

	huma.Register(api, huma.Operation{
		OperationID: "moderation-pos-list", Method: http.MethodGet,
		Path: "/api/v1/moderation/pos", Summary: "Moderation queue / review stream (moderators)", Tags: []string{"moderation"},
	}, func(ctx context.Context, in *struct {
		State  string `query:"state" enum:"pending,published" default:"pending" doc:"pending — очередь на проверку; published — недавно опубликованные (не из скрейпа)"`
		Limit  int32  `query:"limit" default:"50" minimum:"1" maximum:"200"`
		Offset int32  `query:"offset" default:"0" minimum:"0"`
	}) (*struct{ Body moderationPage }, error) {
		out := &struct{ Body moderationPage }{}
		out.Body.Items = []ModerationRowDTO{}
		if in.State == "published" {
			rows, err := s.ModerationPublished(ctx, auth.UserID(ctx), in.Limit, in.Offset)
			if err != nil {
				return nil, httpErr(err)
			}
			for _, r := range rows {
				out.Body.Total = r.Total
				d := rowDTO(r.ID, r.Name, r.MerchantTitle, r.MccCode, r.MccName, r.PosType, r.Address, r.PaymentSystem, r.Comment, r.Origin, r.CreatedAt)
				if r.ModeratedAt != nil {
					m := r.ModeratedAt.Format("2006-01-02 15:04")
					d.ModeratedAt = &m
				}
				out.Body.Items = append(out.Body.Items, d)
			}
			return out, nil
		}
		rows, err := s.ModerationPending(ctx, auth.UserID(ctx), in.Limit, in.Offset)
		if err != nil {
			return nil, httpErr(err)
		}
		for _, r := range rows {
			out.Body.Total = r.Total
			out.Body.Items = append(out.Body.Items,
				rowDTO(r.ID, r.Name, r.MerchantTitle, r.MccCode, r.MccName, r.PosType, r.Address, r.PaymentSystem, r.Comment, r.Origin, r.CreatedAt))
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "moderation-pos-approve", Method: http.MethodPost,
		Path: "/api/v1/moderation/pos/{id}/approve", Summary: "Publish a pending submission (moderators)", Tags: []string{"moderation"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID uuid.UUID `path:"id"`
	}) (*struct{}, error) {
		if err := s.ModerationApprove(ctx, auth.UserID(ctx), in.ID); err != nil {
			return nil, httpErr(err)
		}
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "moderation-pos-reject", Method: http.MethodPost,
		Path: "/api/v1/moderation/pos/{id}/reject", Summary: "Reject a submission or pull a published row (moderators)", Tags: []string{"moderation"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID uuid.UUID `path:"id"`
		// Pointer = the body is optional (huma's contract). The reason stays
		// with the operator (design 1c): stored on the row, shown in the
		// sidecar, never returned to the author.
		Body *struct {
			Note string `json:"note,omitempty" maxLength:"500" doc:"заметка для оператора; автору не возвращается"`
		}
	}) (*struct{}, error) {
		var note *string
		if in.Body != nil {
			if n := strings.TrimSpace(in.Body.Note); n != "" {
				note = &n
			}
		}
		if err := s.ModerationReject(ctx, auth.UserID(ctx), in.ID, note); err != nil {
			return nil, httpErr(err)
		}
		return &struct{}{}, nil
	})

	registerMarks(api, s)

	huma.Register(api, huma.Operation{
		OperationID: "mcc-changes", Method: http.MethodGet,
		Path: "/api/v1/mcc/changes", Summary: "Newest category/MCC rule changes (journal)", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		Limit int32 `query:"limit" default:"50" minimum:"1" maximum:"500"`
	}) (*struct{ Body []ChangeDTO }, error) {
		rows, err := s.Changes(ctx, in.Limit)
		if err != nil {
			return nil, err
		}
		out := make([]ChangeDTO, len(rows))
		for i, r := range rows {
			var code *string
			if r.MccCode != nil {
				c := FormatCode(*r.MccCode)
				code = &c
			}
			out[i] = ChangeDTO{
				ID: r.ID, BankID: r.BankID, BankName: r.BankName,
				BankCategoryID: r.BankCategoryID, CategoryTitle: r.CategoryTitle,
				MCCCode: code, Action: string(r.Action), NotedAt: r.NotedAt,
				Source: r.Source, Note: r.Note,
			}
		}
		return &struct{ Body []ChangeDTO }{out}, nil
	})
}
