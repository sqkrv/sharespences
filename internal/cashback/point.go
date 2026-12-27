package cashback

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// Point is what the ranking needs to know of one точка. NamedCode is the code
// written in the name the bank sees it under, 0 when there is none; ChainID is
// 0 for a shop of its own.
type Point struct {
	Name      string
	MCC       int16
	Place     string
	NamedCode int16
	ChainID   int64
}

// PointBoard is the board of one точка. At a code shared by an ecosystem's
// shops it was judged by NamedCode or, without one, by the chain; when neither
// is known, only a category whose note names the shop counts, and with Unknown
// set there is not even that. Limited is the chain's.
type PointBoard struct {
	MCCBoard
	NamedCode int16
	ChainID   int64
	ChainName string
	Unknown   bool
	Limited   []ShopCard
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
		out.MCCBoard, err = plain(code)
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
	if isEcosystemCode(code) {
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
	if out.MCCBoard, err = s.chainLookup(ctx, userID, chain, place, onDate, plain)(code); err != nil {
		return out, err
	}
	if out.Limited, err = s.limitedCards(ctx, userID, chain.bankRows(true), chain.condition, onDate); err != nil {
		return out, err
	}
	out.Unknown = isEcosystemCode(code) && out.NamedCode == 0 && out.ChainID == 0 &&
		len(out.Ranked)+len(out.Available)+len(out.Blocked)+len(out.FriendAvailable) == 0
	return out, nil
}
