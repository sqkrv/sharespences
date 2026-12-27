package cashback

import (
	"slices"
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
		{"no cards recorded: any code but СБП's", market, nil, []int16{5262, 5300, 5964}},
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
