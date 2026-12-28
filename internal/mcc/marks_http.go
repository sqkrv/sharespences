package mcc

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/sqkrv/sharespences/internal/auth"
)

// PointCodeDTO is one code of a точка as the caller sees it.
type PointCodeDTO struct {
	MCC      string   `json:"mcc"`
	Name     string   `json:"name"`
	State    string   `json:"state" enum:"main,mine,rest,cards,others,past,maybe,sbp" doc:"main — the code; mine — the caller's own report, first for them only, beside rest — what the others get; cards — the code for the cards in paid_with, beside others; past — replaced; maybe — reported by too few people; sbp — for payments by СБП"`
	PaidWith []string `json:"paid_with,omitempty" enum:"mir,visa,mastercard,sbp" doc:"what the code was seen with; absent when it holds for any card"`
	People   int64    `json:"people" doc:"how many people confirm the code"`
	Last     string   `json:"last,omitempty" doc:"the last confirmation: YYYY-MM-DD for the caller's own or the source's, YYYY-MM for another person's"`
}

// OwnMarkDTO is the caller's mark of today; it can be changed or taken back
// until the day ends in Moscow.
type OwnMarkDTO struct {
	ID       string `json:"id"`
	MCC      string `json:"mcc"`
	PaidWith string `json:"paid_with" enum:"mir,visa,mastercard,sbp"`
}

// PointCodesDTO is the «Код MCC» block of a точка.
type PointCodesDTO struct {
	Codes    []PointCodeDTO `json:"codes" doc:"the first one is what the caller should expect"`
	Mark     *OwnMarkDTO    `json:"mark,omitempty" doc:"absent when the caller has not answered today"`
	PaidWith string         `json:"paid_with,omitempty" enum:"mir,visa,mastercard,sbp" doc:"the caller's last answer about any shop, to fill in"`
	// CountsFrom is a day, not a moment: it is only ever shown.
	CountsFrom string `json:"counts_from,omitempty" doc:"YYYY-MM-DD; the caller's account is new, and its answers count for others from this day on"`
}

// ChainReportDTO is a code people reported for a chain at one place.
type ChainReportDTO struct {
	MCC      string   `json:"mcc"`
	Name     string   `json:"name"`
	Place    string   `json:"place" enum:"offline,online"`
	PaidWith []string `json:"paid_with" enum:"mir,visa,mastercard,sbp"`
	People   int64    `json:"people"`
	Last     string   `json:"last" doc:"YYYY-MM-DD for the caller's own report, YYYY-MM for another person's"`
	Mine     bool     `json:"mine"`
}

type ChainReportsDTO struct {
	Reports    []ChainReportDTO `json:"reports"`
	Mark       *OwnMarkDTO      `json:"mark,omitempty"`
	PaidWith   string           `json:"paid_with,omitempty" enum:"mir,visa,mastercard,sbp"`
	CountsFrom string           `json:"counts_from,omitempty" doc:"as in PointCodesDTO"`
}

// ModerationMarkDTO is one mark in the review stream. Like ModerationRowDTO it
// has no author on purpose.
type ModerationMarkDTO struct {
	ID       string  `json:"id"`
	Shop     string  `json:"shop"`
	Address  *string `json:"address,omitempty"`
	MCC      string  `json:"mcc"`
	MCCName  string  `json:"mcc_name"`
	PointMCC string  `json:"point_mcc,omitempty" doc:"the code the точка is recorded with; absent for a chain"`
	PaidWith string  `json:"paid_with" enum:"mir,visa,mastercard,sbp"`
	Place    string  `json:"place,omitempty" enum:"offline,online"`
	MarkedOn string  `json:"marked_on"`
	ByAuthor int64   `json:"by_author" doc:"how many of the listed marks the same person left, this one included; who it is stays unknown"`
}

type ModerationMarksDTO struct {
	Total int64               `json:"total"`
	Items []ModerationMarkDTO `json:"items"`
}

func ownMarkDTO(m *OwnMark) *OwnMarkDTO {
	if m == nil {
		return nil
	}
	return &OwnMarkDTO{ID: m.ID.String(), MCC: FormatCode(m.Code), PaidWith: m.PaidWith}
}

func countsFrom(v MarksView) string {
	if v.CountsFrom.IsZero() {
		return ""
	}
	return v.CountsFrom.In(moscow).Format(time.DateOnly)
}

func pointCodesDTO(v PointCodesView) PointCodesDTO {
	out := PointCodesDTO{Codes: make([]PointCodeDTO, len(v.Rows)), Mark: ownMarkDTO(v.Own), PaidWith: v.PaidWith, CountsFrom: countsFrom(v.MarksView)}
	for i, r := range v.Rows {
		out.Codes[i] = PointCodeDTO{
			MCC: FormatCode(r.Code), Name: v.Names[r.Code], State: r.State, PaidWith: r.PaidWith, People: r.People, Last: r.Last,
		}
	}
	return out
}

func chainReportsDTO(v ChainMarksView) ChainReportsDTO {
	out := ChainReportsDTO{Reports: make([]ChainReportDTO, len(v.Reports)), Mark: ownMarkDTO(v.Own), PaidWith: v.PaidWith, CountsFrom: countsFrom(v.MarksView)}
	for i, r := range v.Reports {
		out.Reports[i] = ChainReportDTO{
			MCC: FormatCode(r.Code), Name: v.Names[r.Code], Place: r.Place, PaidWith: r.PaidWith, People: r.People, Last: r.Last, Mine: r.Mine,
		}
	}
	return out
}

// pointErr words a missing точка; the module's ErrNotFound speaks of a code.
func pointErr(err error) error {
	if errors.Is(err, ErrNotFound) {
		return huma.Error404NotFound("точка не найдена")
	}
	return httpErr(err)
}

func moderationMarkErr(err error) error {
	if errors.Is(err, ErrNotFound) {
		return huma.Error404NotFound("отметка не найдена")
	}
	return httpErr(err)
}

func registerMarks(api huma.API, s *Service) {
	huma.Register(api, huma.Operation{
		OperationID: "mcc-point-codes", Method: http.MethodGet,
		Path: "/api/v1/mcc/points-of-sale/{id}/codes", Summary: "The codes of a точка and what people say about them", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		ID uuid.UUID `path:"id"`
	}) (*struct{ Body PointCodesDTO }, error) {
		v, err := s.PointCodes(ctx, auth.UserID(ctx), in.ID)
		if err != nil {
			return nil, pointErr(err)
		}
		return &struct{ Body PointCodesDTO }{pointCodesDTO(v)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-point-mark", Method: http.MethodPost,
		Path: "/api/v1/mcc/points-of-sale/{id}/codes", Summary: "Confirm the code of a точка or report another one", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			MCC      string `json:"mcc" pattern:"^[0-9]{3,4}$"`
			PaidWith string `json:"paid_with" enum:"mir,visa,mastercard,sbp"`
		}
	}) (*struct{ Body PointCodesDTO }, error) {
		code, err := ParseCode(in.Body.MCC)
		if err != nil {
			return nil, httpErr(err)
		}
		// Before the mark: afterwards the module's «not found» is about the code.
		if _, err := s.Point(ctx, auth.UserID(ctx), in.ID); err != nil {
			return nil, pointErr(err)
		}
		v, err := s.MarkPoint(ctx, auth.UserID(ctx), in.ID, code, in.Body.PaidWith)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body PointCodesDTO }{pointCodesDTO(v)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-chain-reports", Method: http.MethodGet,
		Path: "/api/v1/mcc/chains/{id}/reports", Summary: "The codes people reported for a chain", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		ID int64 `path:"id"`
	}) (*struct{ Body ChainReportsDTO }, error) {
		v, err := s.ChainMarks(ctx, auth.UserID(ctx), in.ID)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body ChainReportsDTO }{chainReportsDTO(v)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-chain-mark", Method: http.MethodPost,
		Path: "/api/v1/mcc/chains/{id}/reports", Summary: "Report the code of a purchase in a chain", Tags: []string{"mcc"},
	}, func(ctx context.Context, in *struct {
		ID   int64 `path:"id"`
		Body struct {
			MCC      string `json:"mcc" pattern:"^[0-9]{3,4}$"`
			PaidWith string `json:"paid_with" enum:"mir,visa,mastercard,sbp"`
			Place    string `json:"place" enum:"offline,online"`
		}
	}) (*struct{ Body ChainReportsDTO }, error) {
		code, err := ParseCode(in.Body.MCC)
		if err != nil {
			return nil, httpErr(err)
		}
		v, err := s.MarkChain(ctx, auth.UserID(ctx), in.ID, code, in.Body.PaidWith, in.Body.Place)
		if err != nil {
			return nil, httpErr(err)
		}
		return &struct{ Body ChainReportsDTO }{chainReportsDTO(v)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-mark-change", Method: http.MethodPatch,
		Path: "/api/v1/mcc/marks/{id}", Summary: "Correct how the caller paid, the same day", Tags: []string{"mcc"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			PaidWith string `json:"paid_with" enum:"mir,visa,mastercard,sbp"`
		}
	}) (*struct{}, error) {
		if err := s.ChangeMark(ctx, auth.UserID(ctx), in.ID, in.Body.PaidWith); err != nil {
			return nil, httpErr(err)
		}
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "mcc-mark-undo", Method: http.MethodDelete,
		Path: "/api/v1/mcc/marks/{id}", Summary: "Take the caller's mark back, the same day", Tags: []string{"mcc"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID uuid.UUID `path:"id"`
	}) (*struct{}, error) {
		if err := s.UndoMark(ctx, auth.UserID(ctx), in.ID); err != nil {
			return nil, httpErr(err)
		}
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "moderation-marks-list", Method: http.MethodGet,
		Path: "/api/v1/moderation/marks", Summary: "Marks about codes, newest first (moderators)", Tags: []string{"moderation"},
	}, func(ctx context.Context, in *struct {
		Limit  int32 `query:"limit" default:"50" minimum:"1" maximum:"200"`
		Offset int32 `query:"offset" default:"0" minimum:"0"`
	}) (*struct{ Body ModerationMarksDTO }, error) {
		rows, err := s.ModerationMarks(ctx, auth.UserID(ctx), in.Limit, in.Offset)
		if err != nil {
			return nil, httpErr(err)
		}
		out := ModerationMarksDTO{Items: make([]ModerationMarkDTO, len(rows))}
		for i, r := range rows {
			out.Total = r.Total
			out.Items[i] = ModerationMarkDTO{
				ID: r.ID.String(), Shop: r.Shop, Address: r.Address, MCC: FormatCode(r.MccCode), MCCName: r.MccName,
				PaidWith: r.PaidWith, Place: r.Place, MarkedOn: r.MarkedOn.Format(time.DateOnly), ByAuthor: r.ByAuthor,
			}
			if r.PointCode != nil {
				out.Items[i].PointMCC = FormatCode(*r.PointCode)
			}
		}
		return &struct{ Body ModerationMarksDTO }{out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "moderation-mark-hide", Method: http.MethodPost,
		Path: "/api/v1/moderation/marks/{id}/hide", Summary: "Take a spam mark out of every count (moderators)", Tags: []string{"moderation"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID uuid.UUID `path:"id"`
	}) (*struct{}, error) {
		return &struct{}{}, moderationMarkErr(s.ModerationHideMark(ctx, auth.UserID(ctx), in.ID))
	})

	for _, op := range []struct {
		id, method, summary string
		mute                bool
	}{
		{"moderation-mark-mute-author", http.MethodPost, "Stop counting everything the mark's author says about codes (moderators)", true},
		{"moderation-mark-unmute-author", http.MethodDelete, "Count the mark's author again (moderators)", false},
	} {
		huma.Register(api, huma.Operation{
			OperationID: op.id, Method: op.method,
			Path: "/api/v1/moderation/marks/{id}/mute-author", Summary: op.summary, Tags: []string{"moderation"},
			DefaultStatus: http.StatusNoContent,
		}, func(ctx context.Context, in *struct {
			ID uuid.UUID `path:"id"`
		}) (*struct{}, error) {
			return &struct{}{}, moderationMarkErr(s.ModerationMuteAuthor(ctx, auth.UserID(ctx), in.ID, op.mute))
		})
	}
}
