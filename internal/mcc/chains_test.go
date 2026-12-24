package mcc

import (
	"slices"
	"testing"

	"github.com/sqkrv/sharespences/internal/db"
)

func TestChainPlaces(t *testing.T) {
	code := func(place string) db.ListChainCodesRow { return db.ListChainCodesRow{ShownFirst: true, Place: place} }
	sbp := db.ListChainCodesRow{ShownFirst: true, Place: "online", PaymentMethod: "sbp"}
	also := db.ListChainCodesRow{Place: "online"}
	for _, tc := range []struct {
		name  string
		codes []db.ListChainCodesRow
		want  []string
	}{
		{"one code everywhere", []db.ListChainCodesRow{code("")}, nil},
		{"two placed codes", []db.ListChainCodesRow{code("online"), code("pickup")}, []string{"online", "pickup"}},
		{"online differs from the rest", []db.ListChainCodesRow{code(""), code("online")}, []string{"offline", "online"}},
		{"the shop differs from the rest", []db.ListChainCodesRow{code("offline"), code("")}, []string{"offline", "online"}},
		{"one place is no choice", []db.ListChainCodesRow{code("offline"), code("offline")}, nil},
		{"only codes a card gets count", []db.ListChainCodesRow{code(""), sbp, also}, nil},
	} {
		if got := (Chain{Codes: tc.codes}).Places(); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
