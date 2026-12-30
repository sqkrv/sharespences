package cashback

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

func TestCodesForSystems(t *testing.T) {
	market := []ChainCode{
		{MCC: 5300, PaymentSystem: "mir"}, {MCC: 5262, PaymentSystem: "visa"},
		{MCC: 5964, PaymentSystem: "mastercard"}, {MCC: 5399, PaymentMethod: "sbp"},
	}
	except := []ChainCode{{MCC: 5300}, {MCC: 5262, PaymentSystem: "visa"}}
	for _, tc := range []struct {
		name    string
		codes   []ChainCode
		systems []string
		want    []int16
	}{
		{"the card's own code", market, []string{"mir"}, []int16{5300}},
		{"two cards of one client", market, []string{"visa", "mir", "visa"}, []int16{5262, 5300}},
		{"no cards recorded: Мир", market, nil, []int16{5300}},
		{"no cards recorded, no code of Мир's own", except, nil, []int16{5300}},
		{"a system nobody wrote about", market, []string{"unionpay"}, []int16{5262, 5300, 5964}},
		{"the exception beats the general code", except, []string{"visa"}, []int16{5262}},
		{"no exception for this card", except, []string{"mir"}, []int16{5300}},
		{"no codes", nil, []string{"mir"}, nil},
	} {
		if got := CodesForSystems(CodesAtPlace(tc.codes, ""), tc.systems); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCodesAtPlace(t *testing.T) {
	codes := []ChainCode{{MCC: 5977, Place: "offline"}, {MCC: 5311, Place: "online"}, {MCC: 5945}}
	for place, want := range map[string][]int16{
		"": {5977, 5311, 5945}, "offline": {5977, 5945}, "online": {5311, 5945}, "pickup": {5945},
	} {
		var got []int16
		for _, c := range CodesAtPlace(codes, place) {
			got = append(got, c.MCC)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", place, got, want)
		}
	}
}

// The online code must not vouch for a category in the shop.
func TestOrdinaryCodes(t *testing.T) {
	chain := Chain{Met: []ChainCode{
		{MCC: 3992, Place: "offline", PaymentSystem: "mir"}, {MCC: 5977, Place: "offline"},
		{MCC: 5311, Place: "online"}, {MCC: 5411},
	}}
	for place, want := range map[string][]int16{"offline": {5977, 5411}, "online": {5311, 5411}, "": {5977, 5311, 5411}} {
		if got := chain.OrdinaryCodes(place); !slices.Equal(got, want) {
			t.Errorf("%q: got %v, want %v", place, got, want)
		}
	}
}

func TestEcosystemMembers(t *testing.T) {
	// One bank lists the services of each category, another leaves it to the
	// service's ordinary code.
	members := []MembershipRow{
		{BankCategoryID: 1, Note: "Яндекс.Еда, Яндекс Лавка — зависит от сервиса"},
		{BankCategoryID: 2, Note: "Яндекс Маркет — зависит от сервиса"},
		{BankCategoryID: 3, Note: "3990 (Яндекс), 3991 (Сбер) — экосистемные коды"},
		{BankCategoryID: 4},
	}
	for _, tc := range []struct {
		name     string
		chain    Chain
		ordinary map[int64]bool
		want     []int64
	}{
		{"named, whatever the punctuation", Chain{Name: "Яндекс Еда"}, nil, []int64{1}},
		{"named by another spelling", Chain{Name: "Лавка", Spellings: []string{"яндекс лавка"}}, nil, []int64{1}},
		{"told by the ordinary code", Chain{Name: "Яндекс Маркет"}, map[int64]bool{3: true}, []int64{2, 3}},
		{"a list of services beats the ordinary code", Chain{Name: "Яндекс Go"}, map[int64]bool{1: true, 4: true}, []int64{4}},
		{"nothing to go by", Chain{}, nil, nil},
	} {
		var got []int64
		for _, m := range EcosystemMembers(members, tc.chain, tc.ordinary) {
			got = append(got, m.BankCategoryID)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestBestCard(t *testing.T) {
	row := func(title, percent, friend string) ChainEntry {
		p := decimal.RequireFromString(percent)
		return ChainEntry{AvailableEntry: AvailableEntry{Entry: LookupEntry{RawTitle: title, Percent: &p, FriendName: friend}}}
	}
	board := ChainBoard{
		Ranked:    []ChainEntry{row("friend", "9", "Друг"), row("own", "5", "")},
		Available: []ChainEntry{row("unpicked", "5", "")},
		Base:      []ChainEntry{row("base", "1", "")},
	}
	rare := row("rare", "10", "")
	rare.Codes, rare.Share = []int16{5651}, 0.3
	tomorrow := row("tomorrow", "7", "")
	tomorrow.Activation = ActivationNextDay
	for _, tc := range []struct {
		name     string
		board    ChainBoard
		partners []LookupEntry
		friends  bool
		want     string
	}{
		{"a tie goes to the picked row", board, nil, false, "own selected"},
		{"friends only when asked for", board, nil, true, "friend selected"},
		{"a better партнёрка", board, []LookupEntry{row("offer", "7", "").Entry}, false, "offer partner"},
		{"a better row still to pick", ChainBoard{Ranked: board.Ranked[1:], Available: []ChainEntry{row("unpicked", "6", "")}}, nil, false, "unpicked available"},
		{"the base rate last", ChainBoard{Base: board.Base}, nil, false, "base base"},
		{"nothing", ChainBoard{Blocked: board.Base}, nil, true, " "},
		{"a rare code", ChainBoard{Ranked: []ChainEntry{row("own", "5", "")}, Available: []ChainEntry{rare}}, nil, false, "own selected"},
		{"a pick that pays from tomorrow", ChainBoard{Ranked: []ChainEntry{row("own", "5", "")}, Available: []ChainEntry{tomorrow}}, nil, false, "own selected"},
		{"nothing pays today", ChainBoard{Available: []ChainEntry{tomorrow}}, nil, false, "tomorrow available"},
	} {
		got, _ := BestCard(tc.board, tc.partners, tc.friends)
		if got.Entry.RawTitle+" "+got.State != tc.want {
			t.Errorf("%s: %s %s, want %s", tc.name, got.Entry.RawTitle, got.State, tc.want)
		}
	}
}

// A bank's base rate counts transport codes exactly and the others by full
// 100 ₽: one row for both codes keeps the step.
func TestChainRowKeepsTheStep(t *testing.T) {
	for _, codes := range [][]ChainCode{{{MCC: 4111}, {MCC: 5411}}, {{MCC: 4111}, {MCC: 4789}}} {
		board, err := chainBoard(codes, nil, func(code int16) (MCCBoard, error) {
			e := LookupEntry{ClientID: 1, RawTitle: "Все покупки", Step: 100}
			if code != 5411 {
				e.Step = 0
			}
			return MCCBoard{Base: []LookupEntry{e}}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		want := int32(0)
		if codes[1].MCC == 5411 {
			want = 100
		}
		if len(board.Base) != 1 || board.Base[0].Entry.Step != want || board.Base[0].Codes != nil {
			t.Errorf("%v: %+v, want one row with step %d", codes, board.Base, want)
		}
	}
}

// The rows of a shop with two codes: one of them comes two times in three.
func TestChainBoardWeighsTheCodes(t *testing.T) {
	entry := func(client int64, title, percent string) LookupEntry {
		p := decimal.RequireFromString(percent)
		return LookupEntry{ClientID: client, RawTitle: title, Percent: &p}
	}
	limited := entry(4, "Одежда", "4")
	limited.OfferCapValue = limited.Percent
	board := func(codes []ChainCode, systems map[int64][]string) string {
		t.Helper()
		b, err := chainBoard(codes, systems, func(code int16) (MCCBoard, error) {
			if code == 5300 {
				return MCCBoard{Ranked: []LookupEntry{entry(1, "Маркетплейсы", "5"), entry(2, "Маркетплейсы", "5"), entry(4, "Маркетплейсы", "4")}}, nil
			}
			return MCCBoard{Ranked: []LookupEntry{entry(3, "Одежда", "7"), entry(1, "Одежда", "5"), limited}}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		var rows []string
		for _, r := range b.Ranked {
			row := fmt.Sprint(r.Entry.ClientID, r.Entry.RawTitle, r.Codes)
			for _, a := range r.Also {
				row += fmt.Sprint("+", a.RawTitle, a.Codes)
			}
			if r.AssumedMir {
				row += " мир"
			}
			rows = append(rows, row)
		}
		return strings.Join(rows, "; ")
	}
	any := []ChainCode{{MCC: 5300, Records: 19}, {MCC: 5651, Records: 9}}
	bySystem := []ChainCode{{MCC: 5300, PaymentSystem: "mir", Records: 19}, {MCC: 5651, PaymentSystem: "visa", Records: 9}}
	both := map[int64][]string{1: {"mir", "visa"}, 2: {"mir", "visa"}, 3: {"mir", "visa"}, 4: {"mir", "visa"}}
	for _, tc := range []struct {
		name    string
		codes   []ChainCode
		systems map[int64][]string
		want    string
	}{
		// 5% whichever code comes; 5% × 2/3; 4% × 2/3; 7% × 1/3; one bank's
		// rows of different terms stay apart.
		{"a rare code moves its row down", any, nil,
			"1Маркетплейсы[5300]+Одежда[5651]; 2Маркетплейсы[5300]; 4Маркетплейсы[5300]; 3Одежда[5651]; 4Одежда[5651]"},
		{"a card that surely gets the code", bySystem, both,
			"3Одежда[5651]; 1Маркетплейсы[5300]+Одежда[5651]; 2Маркетплейсы[5300]; 4Маркетплейсы[5300]; 4Одежда[5651]"},
		{"no cards recorded", bySystem, nil, "1Маркетплейсы[] мир; 2Маркетплейсы[] мир; 4Маркетплейсы[] мир"},
	} {
		if got := board(tc.codes, tc.systems); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}
