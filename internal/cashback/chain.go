package cashback

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// ChainCode is one code a chain charges under, and what it depends on; empty
// conditions mean the code applies whatever the purchase looks like.
type ChainCode struct {
	MCC           int16
	Place         string
	PaymentSystem string
	PaymentMethod string
}

// Chain is what the ranking needs to know of a chain. Places is where its
// codes differ, the default first; empty when the place changes nothing. Met
// is every code seen in the chain, the ones not expected included.
type Chain struct {
	Name      string
	Spellings []string
	Places    []string
	Codes     []ChainCode
	Met       []ChainCode
	BankRows  []BankRow
	// ExcludedBanks pay nothing here, their rows for the shop by name aside.
	ExcludedBanks []string
}

// BankRow is a catalog row a bank has for one shop by name; it pays there
// under any code. Limited: for some of the purchases only, which Note names.
type BankRow struct {
	BankCategoryID int64
	Limited        bool
	Note           string
}

// bankRows lists the chain's rows of one sort.
func (c Chain) bankRows(limited bool) (out []MembershipRow) {
	for _, r := range c.BankRows {
		if r.Limited == limited {
			out = append(out, MembershipRow{BankCategoryID: r.BankCategoryID})
		}
	}
	return out
}

// Condition is what the chain's row in this catalog category asks for.
func (c Chain) condition(bankCategoryID int64) string {
	for _, r := range c.BankRows {
		if r.BankCategoryID == bankCategoryID {
			return r.Note
		}
	}
	return ""
}

// withoutExcluded drops the rows of the banks that pay nothing in the chain. A
// row a bank has for the shop by name is an offer of its own and stays.
func (c Chain) withoutExcluded(b MCCBoard) MCCBoard {
	if len(c.ExcludedBanks) == 0 {
		return b
	}
	drop := func(e LookupEntry) bool {
		return slices.Contains(c.ExcludedBanks, e.BankName) &&
			!slices.ContainsFunc(c.BankRows, func(r BankRow) bool { return r.BankCategoryID == e.BankCategoryID })
	}
	entries := func(list []LookupEntry) []LookupEntry { return slices.DeleteFunc(slices.Clone(list), drop) }
	rows := func(list []AvailableEntry) []AvailableEntry {
		return slices.DeleteFunc(slices.Clone(list), func(a AvailableEntry) bool { return drop(a.Entry) })
	}
	return MCCBoard{
		Ranked: entries(b.Ranked), Available: rows(b.Available), Blocked: rows(b.Blocked),
		FriendAvailable: rows(b.FriendAvailable), Base: entries(b.Base),
	}
}

// isEcosystemCode tells the codes a group of companies put on all of its
// services (3990 Яндекс, 3991 Сбер, 3992 Газпром): the code says whose shop it
// is and not what it sells, so a taxi and a grocery order share one.
func isEcosystemCode(code int16) bool { return code >= 3990 && code <= 3999 }

// EcosystemMembers keeps the categories in which a bank counts an ecosystem's
// code for this chain. Several categories of one bank hold the code, each for
// its own services. A note that lists them («Яндекс Еда, Яндекс Лавка — …»)
// decides by name; otherwise the category has to hold one of the chain's
// ordinary codes, which is how the service is told from the others.
func EcosystemMembers(members []MembershipRow, chain Chain, ordinary map[int64]bool) []MembershipRow {
	names := map[string]bool{shopKey(chain.Name): true}
	for _, s := range chain.Spellings {
		names[shopKey(s)] = true
	}
	var out []MembershipRow
	for _, m := range members {
		counts := ordinary[m.BankCategoryID]
		if services := listedServices(m.Note); len(services) > 0 {
			counts = slices.ContainsFunc(services, func(s string) bool { return names[shopKey(s)] })
		}
		if counts {
			out = append(out, m)
		}
	}
	return out
}

// listedServices reads the services a note names before its dash; nil when the
// note is only a condition.
func listedServices(note string) []string {
	list, _, listed := strings.Cut(note, " — ")
	// «3990 (Яндекс), 3991 (Сбер) — …» lists the codes, not the services.
	if !listed || strings.ContainsAny(list, "0123456789") {
		return nil
	}
	services := strings.Split(list, ",")
	for i, s := range services {
		services[i] = strings.TrimSpace(s)
	}
	return services
}

// shopKey folds what differs between two spellings of one name: letter case,
// punctuation and ё.
func shopKey(name string) string {
	return strings.Join(strings.FieldsFunc(strings.ReplaceAll(strings.ToLower(name), "ё", "е"), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}

// OrdinaryCodes lists the codes met at the place that say what the chain sells.
// The place matters: a shop that sells cosmetics can take its online orders
// under a department store's code.
func (c Chain) OrdinaryCodes(place string) []int16 {
	var out []int16
	for _, met := range CodesAtPlace(c.Met, place) {
		if !isEcosystemCode(met.MCC) {
			out = append(out, met.MCC)
		}
	}
	return out
}

// chainLookup is LookupByMCC for the codes of one chain at the place, with the
// rows banks have for the chain by name; plain answers when neither they nor
// an ecosystem's code make a difference.
func (s *Service) chainLookup(ctx context.Context, userID uuid.UUID, chain Chain, place string, onDate time.Time, plain func(int16) (MCCBoard, error)) func(int16) (MCCBoard, error) {
	return func(code int16) (MCCBoard, error) {
		named := chain.bankRows(false)
		if !isEcosystemCode(code) && len(named) == 0 || s.MCCMemberships == nil {
			board, err := plain(code)
			return chain.withoutExcluded(board), err
		}
		members, err := s.codeMembers(ctx, userID, code)
		if err != nil {
			return MCCBoard{}, err
		}
		if isEcosystemCode(code) {
			ownCode, err := s.Q.ListOwnCodeBanks(ctx)
			if err != nil {
				return MCCBoard{}, err
			}
			ordinary := map[int64]bool{}
			var byOwnCode []MembershipRow
			for _, met := range chain.OrdinaryCodes(place) {
				members, err := s.codeMembers(ctx, userID, met)
				if err != nil {
					return MCCBoard{}, err
				}
				for _, m := range members {
					ordinary[m.BankCategoryID] = true
					if slices.Contains(ownCode, m.BankID) {
						byOwnCode = append(byOwnCode, m)
					}
				}
			}
			members = append(EcosystemMembers(members, chain, ordinary), byOwnCode...)
		}
		board, err := s.boardOf(ctx, userID, append(members, named...), onDate)
		for i, e := range board.Ranked {
			board.Ranked[i].Condition = chain.condition(e.BankCategoryID)
		}
		for _, list := range [][]AvailableEntry{board.Available, board.Blocked, board.FriendAvailable} {
			for i, a := range list {
				list[i].Entry.Condition = chain.condition(a.Entry.BankCategoryID)
			}
		}
		return chain.withoutExcluded(board), err
	}
}

// CodesAtPlace keeps the codes a card can get at the place. Codes of another
// way of paying (СБП) are not a card's, and an empty place keeps every place.
func CodesAtPlace(codes []ChainCode, place string) []ChainCode {
	var out []ChainCode
	for _, c := range codes {
		if c.PaymentMethod == "" && (place == "" || c.Place == "" || c.Place == place) {
			out = append(out, c)
		}
	}
	return out
}

// CodesForSystems answers which codes the cards of these payment systems get.
// A code naming the system beats one that names none («5300, а по Visa 5262»);
// a system nothing is known about could get any of them, and so could a client
// whose cards are not recorded.
func CodesForSystems(codes []ChainCode, systems []string) []int16 {
	pick := func(system string) []int16 {
		var out []int16
		for _, c := range codes {
			if c.PaymentSystem == system {
				out = append(out, c.MCC)
			}
		}
		return out
	}
	var all []int16
	for _, c := range codes {
		all = append(all, c.MCC)
	}
	var out []int16
	for _, system := range systems {
		got := pick(system)
		if got == nil {
			got = pick("")
		}
		if got == nil {
			got = all
		}
		out = append(out, got...)
	}
	if len(systems) == 0 {
		out = all
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ChainEntry is a board row of a chain. Codes lists the codes the row holds
// for when the card could also get another one; empty = it holds regardless.
type ChainEntry struct {
	AvailableEntry
	Codes []int16
}

// limitedCards are the user's own rows that pay for some purchases only: the
// picked ones and the ones that can still be picked.
func (s *Service) limitedCards(ctx context.Context, userID uuid.UUID, rows []MembershipRow, condition func(int64) string, onDate time.Time) ([]ShopCard, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	board, err := s.boardOf(ctx, userID, rows, onDate)
	if err != nil {
		return nil, err
	}
	var out []ShopCard
	add := func(state string, a AvailableEntry) {
		a.Entry.Condition = condition(a.Entry.BankCategoryID)
		out = append(out, ShopCard{State: state, ChainEntry: ChainEntry{AvailableEntry: a}})
	}
	for _, e := range board.Ranked {
		if e.FriendName == "" {
			add(CardSelected, AvailableEntry{Entry: e})
		}
	}
	for _, a := range board.Available {
		add(CardAvailable, a)
	}
	slices.SortStableFunc(out, func(a, b ShopCard) int { return cmpPercentDesc(a.Entry.Percent, b.Entry.Percent) })
	return out, nil
}

// ChainBoard is MCCBoard over every code a chain charges under. Limited holds
// the banks' rows that pay for some of its purchases only.
type ChainBoard struct {
	Ranked, Available, Blocked, FriendAvailable, Base []ChainEntry
	Limited                                           []ShopCard
}

// LookupByChain answers «чем платить» in a chain: each client is judged by the
// codes its own cards get there, and an answer that is the same for all of
// them is one row.
func (s *Service) LookupByChain(ctx context.Context, userID uuid.UUID, chainID int64, place string, onDate time.Time) (ChainBoard, error) {
	if s.Chains == nil {
		return ChainBoard{}, nil
	}
	chains, err := s.Chains(ctx, []int64{chainID})
	if err != nil {
		return ChainBoard{}, err
	}
	chain, ok := chains[chainID]
	if !ok {
		return ChainBoard{}, ErrNotFound
	}
	systems, err := s.paymentSystems(ctx, userID)
	if err != nil {
		return ChainBoard{}, err
	}
	lookup := s.chainLookup(ctx, userID, chain, place, onDate, func(code int16) (MCCBoard, error) {
		return s.LookupByMCC(ctx, userID, code, onDate)
	})
	board, err := chainBoard(CodesAtPlace(chain.Codes, place), systems, lookup)
	if err != nil {
		return board, err
	}
	board.Limited, err = s.limitedCards(ctx, userID, chain.bankRows(true), chain.condition, onDate)
	return board, err
}

// paymentSystems lists the systems of each client's cards.
func (s *Service) paymentSystems(ctx context.Context, userID uuid.UUID) (map[int64][]string, error) {
	cards, err := s.Q.ListCardsForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	systems := map[int64][]string{}
	for _, c := range cards {
		systems[c.BankClientID] = append(systems[c.BankClientID], string(c.PaymentSystem))
	}
	return systems, nil
}

func chainBoard(codes []ChainCode, systems map[int64][]string, lookup func(code int16) (MCCBoard, error)) (ChainBoard, error) {
	var out ChainBoard

	// A friend's cards are not shared, so any of the codes may be theirs.
	expected := func(e LookupEntry) []int16 {
		if e.FriendName != "" {
			return CodesForSystems(codes, nil)
		}
		return CodesForSystems(codes, systems[e.ClientID])
	}
	add := func(list *[]ChainEntry, a AvailableEntry, code int16) {
		if !slices.Contains(expected(a.Entry), code) {
			return
		}
		key := chainRowKey(a)
		for i := range *list {
			if chainRowKey((*list)[i].AvailableEntry) == key {
				(*list)[i].Codes = append((*list)[i].Codes, code)
				// Transport codes can be exempt from the bank's step; the merged
				// row promises only what holds for each of its codes.
				(*list)[i].Entry.Step = max((*list)[i].Entry.Step, a.Entry.Step)
				return
			}
		}
		*list = append(*list, ChainEntry{AvailableEntry: a, Codes: []int16{code}})
	}
	for _, code := range CodesForSystems(codes, nil) {
		board, err := lookup(code)
		if err != nil {
			return out, err
		}
		for _, e := range board.Ranked {
			add(&out.Ranked, AvailableEntry{Entry: e}, code)
		}
		for _, a := range board.Available {
			add(&out.Available, a, code)
		}
		for _, a := range board.Blocked {
			add(&out.Blocked, a, code)
		}
		for _, a := range board.FriendAvailable {
			add(&out.FriendAvailable, a, code)
		}
		for _, e := range board.Base {
			add(&out.Base, AvailableEntry{Entry: e}, code)
		}
	}
	for _, list := range []*[]ChainEntry{&out.Ranked, &out.Available, &out.Blocked, &out.FriendAvailable, &out.Base} {
		for i, e := range *list {
			if len(e.Codes) == len(expected(e.Entry)) {
				(*list)[i].Codes = nil
			}
		}
		// Each code's rows came ranked; merging the codes needs it again. A
		// row that holds for certain goes before an equal one that may not.
		slices.SortStableFunc(*list, func(a, b ChainEntry) int {
			return cmp.Or(
				cmp.Compare(verdictOrder(a.Verdict), verdictOrder(b.Verdict)),
				cmpPercentDesc(a.Entry.Percent, b.Entry.Percent),
				cmp.Compare(min(len(a.Codes), 1), min(len(b.Codes), 1)),
				cmp.Compare(currencyOrder(a.Entry.CurrencyKind), currencyOrder(b.Entry.CurrencyKind)),
				cmp.Compare(cardOwnerOrder(a.Entry), cardOwnerOrder(b.Entry)),
			)
		})
	}
	return out, nil
}

// chainRowKey tells whether two codes gave the same row. The percent is part
// of it: a барабан stacked under one code only makes a different answer.
func chainRowKey(a AvailableEntry) string {
	e := a.Entry
	percent := ""
	if e.Percent != nil {
		percent = e.Percent.String()
	}
	return fmt.Sprint(e.ClientID, "|", a.OfferID, "|", e.FriendUsername, "|", e.Kind, "|", e.RawTitle, "|", percent)
}

// The ways a ShopCard answers «чем платить».
const (
	CardSelected  = "selected"  // it pays as it is
	CardAvailable = "available" // the category still has to be picked
	CardPartner   = "partner"   // a партнёрка matched by the shop's name
	CardBase      = "base"      // no category for the shop, «Кешбэк на всё»
)

// ShopCard is the one card to pay with in a shop.
type ShopCard struct {
	Place string // empty — the same everywhere in the shop
	State string
	ChainEntry
}

// BestCard is the top line of the board: the highest percent among the picked
// rows, the партнёрки and the rows that can still be picked, in that order on
// a tie. The base rate answers only when nothing else does.
func BestCard(b ChainBoard, partners []LookupEntry, friends bool) (ShopCard, bool) {
	var best ShopCard
	found := false
	consider := func(state string, e ChainEntry) {
		if e.Entry.FriendName != "" && !friends {
			return
		}
		if !found || cmpPercentDesc(e.Entry.Percent, best.Entry.Percent) < 0 {
			best, found = ShopCard{State: state, ChainEntry: e}, true
		}
	}
	for _, e := range b.Ranked {
		consider(CardSelected, e)
	}
	for _, p := range partners {
		consider(CardPartner, ChainEntry{AvailableEntry: AvailableEntry{Entry: p}})
	}
	for _, e := range b.Available {
		consider(CardAvailable, e)
	}
	if !found {
		for _, e := range b.Base {
			consider(CardBase, e)
		}
	}
	return best, found
}

// ShopCards is the best card for each chain and each code of a search page.
type ShopCards struct {
	Chains map[int64][]ShopCard
	Codes  map[int16]ShopCard
}

// ShopCards answers a whole page of shops at once: the shops of one page share
// most of their codes, and each code is looked up once. The codes are asked for
// shops of inChain when it is set.
func (s *Service) ShopCards(ctx context.Context, userID uuid.UUID, chainIDs []int64, codes []int16, inChain int64, friends bool, onDate time.Time) (ShopCards, error) {
	out := ShopCards{Chains: map[int64][]ShopCard{}, Codes: map[int16]ShopCard{}}
	boards := map[int16]MCCBoard{}
	lookup := func(code int16) (MCCBoard, error) {
		if b, ok := boards[code]; ok {
			return b, nil
		}
		b, err := s.LookupByMCC(ctx, userID, code, onDate)
		if err == nil {
			boards[code] = b
		}
		return b, err
	}
	// An ecosystem's code answers for a named chain only.
	var of Chain
	if inChain != 0 && s.Chains != nil {
		chains, err := s.Chains(ctx, []int64{inChain})
		if err != nil {
			return out, err
		}
		of = chains[inChain]
	}
	for _, code := range codes {
		board, err := chainBoard([]ChainCode{{MCC: code}}, nil, s.chainLookup(ctx, userID, of, "", onDate, lookup))
		if err != nil {
			return out, err
		}
		if card, ok := BestCard(board, nil, friends); ok {
			out.Codes[code] = card
		}
	}
	if len(chainIDs) == 0 || s.Chains == nil {
		return out, nil
	}
	chains, err := s.Chains(ctx, chainIDs)
	if err != nil {
		return out, err
	}
	systems, err := s.paymentSystems(ctx, userID)
	if err != nil {
		return out, err
	}
	partners, err := s.Q.ListPartnerOffersForUser(ctx, userID)
	if err != nil {
		return out, err
	}
	for id, chain := range chains {
		matches := matchPartners(partners, chain.Name, onDate)
		places := chain.Places
		if len(places) == 0 {
			places = []string{""}
		}
		var cards []ShopCard
		same := true
		for _, place := range places {
			board, err := chainBoard(CodesAtPlace(chain.Codes, place), systems, s.chainLookup(ctx, userID, chain, place, onDate, lookup))
			if err != nil {
				return out, err
			}
			card, ok := BestCard(board, matches, friends)
			if !ok {
				same = false
				continue
			}
			card.Place = place
			same = same && (len(cards) == 0 || cards[0].State == card.State &&
				chainRowKey(cards[0].AvailableEntry) == chainRowKey(card.AvailableEntry))
			cards = append(cards, card)
		}
		// One answer wherever the purchase is made needs no place named.
		if same && len(cards) > 0 {
			cards = cards[:1]
			cards[0].Place = ""
		}
		if len(cards) > 0 {
			out.Chains[id] = cards
		}
	}
	return out, nil
}
