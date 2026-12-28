package cashback

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
)

// Point is what the ranking needs to know of one точка. NamedCode is the code
// written in the name the bank sees it under, 0 when there is none; ChainID is
// 0 for a shop of its own. Codes is set when people's cards get other codes
// there than MCC, and then lists every code with the cards it is for.
type Point struct {
	Name      string
	MCC       int16
	Place     string
	NamedCode int16
	ChainID   int64
	Codes     []ChainCode
}

// PointBoard is the board of one точка. At a code shared by an ecosystem's
// shops it was judged by NamedCode or, without one, by the chain; when neither
// is known, only a category whose note names the shop counts, and with Unknown
// set there is not even that. Limited is the chain's.
type PointBoard struct {
	ChainBoard
	NamedCode int16
	ChainID   int64
	ChainName string
	Unknown   bool
}

// boardOfOneCode is an MCC's board where one of several codes could stand.
func boardOfOneCode(b MCCBoard) ChainBoard {
	entries := func(rows []LookupEntry) (out []ChainEntry) {
		for _, e := range rows {
			out = append(out, ChainEntry{AvailableEntry: AvailableEntry{Entry: e}})
		}
		return out
	}
	available := func(rows []AvailableEntry) (out []ChainEntry) {
		for _, a := range rows {
			out = append(out, ChainEntry{AvailableEntry: a})
		}
		return out
	}
	return ChainBoard{
		Ranked: entries(b.Ranked), Available: available(b.Available), Blocked: available(b.Blocked),
		FriendAvailable: available(b.FriendAvailable), Base: entries(b.Base),
	}
}

// LookupByPoint is LookupByMCC for a точка: the rows banks have for its chain
// by name count too, and an ecosystem's code, which does not tell what the shop
// sells, is judged by what else is known of it.
func (s *Service) LookupByPoint(ctx context.Context, userID uuid.UUID, code int16, id uuid.UUID, onDate time.Time) (PointBoard, error) {
	var out PointBoard
	plain := func(code int16) (MCCBoard, error) { return s.LookupByMCC(ctx, userID, code, onDate) }
	var point Point
	var err error
	if s.Point != nil {
		point, err = s.Point(ctx, userID, id)
	}
	// A link to a точка that is gone still answers for its code.
	if errors.Is(err, ErrNotFound) || err == nil && point.MCC != code {
		if isEcosystemCode(code) {
			out.Unknown = true
			return out, nil
		}
		board, err := plain(code)
		out.ChainBoard = boardOfOneCode(board)
		return out, err
	}
	if err != nil {
		return out, err
	}
	var chain Chain
	if point.ChainID != 0 && s.Chains != nil {
		chains, err := s.Chains(ctx, []int64{point.ChainID})
		if err != nil {
			return out, err
		}
		chain = chains[point.ChainID]
	}
	place := point.Place
	codes, systems := point.Codes, map[int64][]string(nil)
	if len(codes) == 0 {
		codes = []ChainCode{{MCC: code}}
	} else if systems, err = s.paymentSystems(ctx, userID); err != nil {
		return out, err
	}
	shared := sharedCodeInUse(codes, systems)
	if shared {
		switch {
		case point.NamedCode != 0:
			out.NamedCode = point.NamedCode
			chain.Met, place = []ChainCode{{MCC: point.NamedCode}}, ""
		case chain.Name != "":
			out.ChainID, out.ChainName = point.ChainID, chain.Name
			if len(chain.OrdinaryCodes(place)) == 0 {
				place = "" // the chain's codes are known for its other places only
			}
		}
		chain.Spellings = append([]string{point.Name}, chain.Spellings...)
	}
	lookup := s.chainLookup(ctx, userID, chain, place, onDate, plain)
	if len(point.Codes) == 0 {
		board, err := lookup(code)
		if err != nil {
			return out, err
		}
		out.ChainBoard = boardOfOneCode(board)
	} else if out.ChainBoard, err = chainBoard(codes, systems, lookup); err != nil {
		return out, err
	}
	if out.Limited, err = s.limitedCards(ctx, userID, chain.bankRows(true), chain.condition, onDate); err != nil {
		return out, err
	}
	out.Unknown = shared && out.NamedCode == 0 && out.ChainID == 0 &&
		len(out.Ranked)+len(out.Available)+len(out.Blocked)+len(out.FriendAvailable) == 0
	return out, nil
}

// sharedCodeInUse tells whether a card of the user gets a code an ecosystem's
// shops share; without cards on record any of the codes may come.
func sharedCodeInUse(codes []ChainCode, systems map[int64][]string) bool {
	var all []string
	for _, of := range systems {
		all = append(all, of...)
	}
	return slices.ContainsFunc(CodesForSystems(codes, all), isEcosystemCode)
}
