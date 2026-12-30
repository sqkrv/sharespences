package e2e_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sqkrv/sharespences/internal/mcc"
)

const chainsFixture = `{"schema_version": 1, "chains": [
	{"name": "Звёздный", "kind": "Продукты", "websites": ["zvezda.example", "stars.example"], "recent_count": 40, "last_seen": "2026-07-01",
	 "spellings": ["Звездный магазин"], "codes": [{"mcc": "5411", "shown_first": true, "recent_count": 38},
		{"mcc": "5499", "shown_first": false, "recent_count": 2}],
	 "bank_rows": [{"bank": "ВТБ", "title": "Почта России", "note": "в отделениях"},
		{"bank": "ВТБ", "title": "Магнит в ВТБ Онлайн", "limited": true, "note": "доставка"},
		{"bank": "ВТБ", "title": "Строки нет в каталоге"}]},
	{"name": "Звёздный Дом", "kind": "Дом", "websites": ["dom.zvezda.example"], "confidence": "few", "recent_count": 2,
	 "codes": [{"mcc": "5200", "shown_first": true, "place": "offline"}, {"mcc": "5399", "shown_first": true, "place": "online"}]},
	{"name": "Маркетоза", "kind": "Маркетплейсы", "recent_count": 9, "spellings": ["Маркетоза через Звёздный Пэй"], "logo": "iVBORw0KGgoAAAAA", "codes": [
		{"mcc": "5300", "shown_first": true, "payment_system": "mir"},
		{"mcc": "5262", "shown_first": true, "payment_system": "visa"},
		{"mcc": "5399", "shown_first": true, "payment_method": "sbp", "note": "по QR"}]}
]}`

type chainJSON struct {
	ID         int64    `json:"id"`
	Name       string   `json:"name"`
	Confidence string   `json:"confidence"`
	Website    string   `json:"website"`
	Places     []string `json:"places"`
	Points     int64    `json:"points"`
	LogoURL    string   `json:"logo_url"`
	Codes      []struct {
		MCC           string `json:"mcc"`
		ShownFirst    bool   `json:"shown_first"`
		PaymentSystem string `json:"payment_system"`
	} `json:"codes"`
}

type shopsJSON struct {
	Items []struct {
		Chain *chainJSON `json:"chain"`
		Point *struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"point"`
	} `json:"items"`
	Total int64 `json:"total"`
}

func (p shopsJSON) names() (out []string) {
	for _, i := range p.Items {
		if i.Chain != nil {
			out = append(out, "сеть "+i.Chain.Name)
		} else {
			out = append(out, i.Point.Name)
		}
	}
	return out
}

func TestChainsE2E(t *testing.T) {
	pool, base := startApp(t)
	ctx := context.Background()

	// Codes the fixture uses must be in the dictionary; the points come first,
	// the chains later — neither import may depend on the order.
	var csv strings.Builder
	csv.WriteString("id;title;merchant_title;mcc;type;address;confirmations;created_at;actual_at\n")
	n := 0
	point := func(name, title, code, posType, address, confirmations string) {
		n++
		fmt.Fprintf(&csv, "9e0e3ba5-0000-4000-8000-%012d;%s;%s;%s;%s;%s;%s;2024-05-01;2026-06-15\n",
			n, name, title, code, posType, address, confirmations)
	}
	point("Звездный", "ZVEZDA 1", "5411", "offline", "Тверь, Советская 1", "50")
	point("ЗВЁЗДНЫЙ", "ZVEZDA 2", "5411", "online", "zvezda.example", "1")
	point("«Звёздный» магазин", "ZVEZDA 3", "5499", "offline", "Казань, Лесная 5", "0")
	point("Звёздный", "LUNA AT ZVEZDA", "5411", "offline", "Пермь, Мира 2", "3")
	point("Кафе Звёздный путь", "PUT", "5812", "offline", "Омск, Мира 3", "90")
	point("Магазин Луна", "LUNA", "5712", "offline", "Омск, Мира 4", "5")
	// One code of an ecosystem's: the second shop's own code is in its name.
	point("Звёздный Дом", "GAZPROM DOM", "3992", "offline", "Тула, Мира 1", "0")
	point("Мойка", "GAZPROM*5411*MOYKA", "3992", "offline", "Тула, Мира 2", "0")
	point("Мойка без кода", "GAZPROM*1111*MOYKA", "3992", "offline", "Тула, Мира 3", "0")
	if _, err := mcc.ImportPointsOfSale(ctx, pool, strings.NewReader(csv.String()), nil); err != nil {
		t.Fatal(err)
	}
	importChains := func(data string) error { return mcc.ImportChains(ctx, pool, []byte(data), nil) }
	if err := importChains(chainsFixture); err != nil {
		t.Fatal(err)
	}

	if got := newClient(t, base).do("GET", "/api/v1/mcc/shops?query=zvezda", nil, nil); got != http.StatusUnauthorized {
		t.Fatalf("anonymous shop search: %d, want 401", got)
	}
	w := newWallet(t, base, "shopper")
	search := func(cl *client, query, extra string) shopsJSON {
		t.Helper()
		var p shopsJSON
		cl.must("GET", "/api/v1/mcc/shops?query="+url.QueryEscape(query)+extra, nil, &p, http.StatusOK)
		return p
	}
	want := func(query, extra string, names ...string) shopsJSON {
		t.Helper()
		p := search(w.client, query, extra)
		if !slices.Equal(p.names(), names) || p.Total != int64(len(names)) {
			t.Fatalf("shops %q%s = %v of %d, want %v", query, extra, p.names(), p.Total, names)
		}
		return p
	}

	t.Run("search", func(t *testing.T) {
		for _, q := range []string{"звездный", "ЗВЁЗДНЫЙ"} {
			p := want(q, "", "сеть Звёздный", "сеть Звёздный Дом", "Кафе Звёздный путь")
			c := p.Items[0].Chain
			if c.Points != 4 || len(c.Codes) != 2 || c.Codes[0].MCC != "5411" || c.Codes[1].ShownFirst || c.Places != nil {
				t.Fatalf("chain = %+v, want four points and 5411 before 5499", c)
			}
			if d := p.Items[1].Chain; d.Confidence != "few" || !slices.Equal(d.Places, []string{"offline", "online"}) {
				t.Fatalf("chain = %+v, want few records and a place to choose", d)
			}
		}
		want("магазин звездный", "", "сеть Звёздный")
		want("маркетоза", "", "сеть Маркетоза") // a chain without points still answers
		// The middle of a spelling answers only when no chain is named so: the
		// searches above do not bring this one.
		want("пэй", "", "сеть Маркетоза")
		// Chains come first, and the выписка string finds them too.
		want("luna", "", "сеть Звёздный", "Магазин Луна")
		want("звездный", "&type=online", "сеть Звёздный")
		want("%%", "")
		first := search(w.client, "звездный", "&limit=2")
		second := search(w.client, "звездный", "&limit=2&offset=2")
		if first.Total != 3 || len(first.Items) != 2 || !slices.Equal(second.names(), []string{"Кафе Звёздный путь"}) {
			t.Fatalf("pages = %v / %v", first.names(), second.names())
		}
	})

	t.Run("a link finds the chain by its site", func(t *testing.T) {
		for q, name := range map[string]string{
			"https://www.zvezda.example/catalog/1?x=2": "сеть Звёздный",
			"Смотри: https://stars.example/a":          "сеть Звёздный",
			"https://dom.zvezda.example/":              "сеть Звёздный Дом",
			"m.stars.example":                          "сеть Звёздный",
		} {
			if got := want(q, "", name).Items[0].Chain.Website; got == "" || got == "stars.example" {
				t.Fatalf("%q: website = %q, want the first one", q, got)
			}
		}
		want("https://notzvezda.example/", "")
		// The start of an address is enough, and hides nothing the words find.
		want("stars.ex", "", "сеть Звёздный")
		want("www.dom.z", "", "сеть Звёздный Дом")
		want("zvezda", "", "сеть Звёздный")
	})

	t.Run("a pending point is its author's own row", func(t *testing.T) {
		w.must("POST", "/api/v1/mcc/points-of-sale", map[string]any{"name": "Маркетоза", "mcc": "5812", "type": "offline", "payment_system": "mir"}, nil, http.StatusCreated)
		p := want("маркетоза", "", "сеть Маркетоза", "Маркетоза")
		if p.Items[1].Point.Status != "pending" || p.Items[0].Chain.Points != 0 {
			t.Fatalf("author's view = %+v", p.Items)
		}
		if p := search(newWallet(t, base, "other").client, "маркетоза", ""); p.Total != 1 {
			t.Fatalf("another account sees %v, want the chain only", p.names())
		}
	})

	t.Run("chain screen", func(t *testing.T) {
		id := search(w.client, "звездный", "").Items[0].Chain.ID
		var c chainJSON
		w.must("GET", fmt.Sprintf("/api/v1/mcc/chains/%d", id), nil, &c, http.StatusOK)
		if c.Name != "Звёздный" || len(c.Codes) != 2 {
			t.Fatalf("chain = %+v", c)
		}
		var points struct {
			Total int64 `json:"total"`
			Items []struct {
				MCC string `json:"mcc"`
			} `json:"items"`
		}
		w.must("GET", fmt.Sprintf("/api/v1/mcc/chains/%d/points", id), nil, &points, http.StatusOK)
		if points.Total != 4 {
			t.Fatalf("points = %+v, want four", points)
		}
		w.must("GET", fmt.Sprintf("/api/v1/mcc/chains/%d/points?query=%s", id, url.QueryEscape("казань лесная")), nil, &points, http.StatusOK)
		if points.Total != 1 || points.Items[0].MCC != "5499" {
			t.Fatalf("points by address = %+v, want the one with 5499", points)
		}
		for _, path := range []string{"/api/v1/mcc/chains/999999", "/api/v1/cashback/chain-board?chain=999999"} {
			w.must("GET", path, nil, nil, http.StatusNotFound)
		}
	})

	t.Run("chains by code", func(t *testing.T) {
		for code, want := range map[int][]string{
			5399: {"Звёздный Дом", "Маркетоза"},
			5499: nil, // met in the records, not expected
		} {
			var chains []chainJSON
			w.must("GET", fmt.Sprintf("/api/v1/mcc/codes/%d/chains", code), nil, &chains, http.StatusOK)
			var names []string
			for _, c := range chains {
				names = append(names, c.Name)
			}
			if !slices.Equal(names, want) {
				t.Fatalf("chains with %d = %v, want %v", code, names, want)
			}
		}
	})

	t.Run("logo", func(t *testing.T) {
		c := search(w.client, "маркетоза", "").Items[0].Chain
		if !strings.HasPrefix(c.LogoURL, fmt.Sprintf("/api/v1/mcc/chains/%d/logo?v=", c.ID)) {
			t.Fatalf("logo_url = %q", c.LogoURL)
		}
		res, err := w.http.Get(base + c.LogoURL)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/png" || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
			t.Fatalf("logo: %d %v", res.StatusCode, res.Header)
		}
		bare := search(w.client, "звездный", "").Items[0].Chain
		if bare.LogoURL != "" {
			t.Fatalf("a chain without a logo has %q", bare.LogoURL)
		}
		w.must("GET", fmt.Sprintf("/api/v1/mcc/chains/%d/logo", bare.ID), nil, nil, http.StatusNotFound)
		// A точка answers with its chain; one of its own has none.
		type ref struct {
			ID      int64  `json:"id"`
			Name    string `json:"name"`
			LogoURL string `json:"logo_url"`
		}
		for query, want := range map[string]*ref{
			"маркетоза": {c.ID, c.Name, c.LogoURL},
			"луна":      nil,
		} {
			items := search(w.client, query, "").Items
			var point struct {
				Chain *ref `json:"chain"`
			}
			w.must("GET", "/api/v1/mcc/points-of-sale/"+items[len(items)-1].Point.ID, nil, &point, http.StatusOK)
			if !reflect.DeepEqual(point.Chain, want) {
				t.Errorf("%s: chain = %+v, want %+v", query, point.Chain, want)
			}
		}
	})

	t.Run("the card's payment system picks the code", func(t *testing.T) {
		for title, code := range map[string]int{"Супермаркеты": 5300, "Рестораны": 5262} {
			if _, err := pool.Exec(ctx, `insert into bank_category (bank_id, title) values ($1, $2) on conflict do nothing`, w.banks["ВТБ"], title); err != nil {
				t.Fatal(err)
			}
			if tag, err := pool.Exec(ctx, `
				insert into bank_category_mcc (bank_category_id, mcc_code)
				select id, $3 from bank_category where bank_id = $1 and title = $2 and created_by is null`,
				w.banks["ВТБ"], title, code); err != nil || tag.RowsAffected() != 1 {
				t.Fatalf("link %s: %v %v", title, tag, err)
			}
		}
		period := w.month("ВТБ")
		w.offer(period, "ВТБ", "Супермаркеты", "5", "regular", true)
		w.offer(period, "ВТБ", "Рестораны", "10", "regular", true)
		var clientID int64
		if err := pool.QueryRow(ctx, `select bank_client_id from offer_period where id = $1`, period).Scan(&clientID); err != nil {
			t.Fatal(err)
		}
		id := search(w.client, "маркетоза", "").Items[0].Chain.ID
		board := func() string {
			t.Helper()
			var b struct {
				Ranked []struct {
					RawTitle string   `json:"raw_title"`
					Codes    []string `json:"codes"`
				} `json:"ranked"`
			}
			w.must("GET", fmt.Sprintf("/api/v1/cashback/chain-board?chain=%d&date=2026-07-15", id), nil, &b, http.StatusOK)
			var out []string
			for _, r := range b.Ranked {
				out = append(out, r.RawTitle+strings.Join(r.Codes, ","))
			}
			return strings.Join(out, " ")
		}
		if got := board(); got != "Супермаркеты" {
			t.Fatalf("no cards recorded: %q, want the row of a Мир card's code", got)
		}
		w.must("POST", "/api/v1/cards", map[string]any{"bank_client_id": clientID, "last_4_digits": 1234, "payment_system": "mir"}, nil, http.StatusCreated)
		if got := board(); got != "Супермаркеты" {
			t.Fatalf("a Мир card: %q, want its code's row alone", got)
		}
		// The search row answers what the screen's first line does.
		var cards struct {
			Chains []struct {
				Chain int64 `json:"chain"`
				Cards []struct {
					State string `json:"state"`
					Entry struct {
						RawTitle string `json:"raw_title"`
					} `json:"entry"`
				} `json:"cards"`
			} `json:"chains"`
			Codes []struct {
				Code string `json:"code"`
				Card struct {
					Entry struct {
						Percent string `json:"percent"`
					} `json:"entry"`
				} `json:"card"`
			} `json:"codes"`
		}
		w.must("GET", fmt.Sprintf("/api/v1/cashback/shop-cards?chain=%d&chain=999999&code=5262&code=742&date=2026-07-15", id), nil, &cards, http.StatusOK)
		if len(cards.Chains) != 1 || len(cards.Chains[0].Cards) != 1 || cards.Chains[0].Cards[0].State != "selected" ||
			cards.Chains[0].Cards[0].Entry.RawTitle != "Супермаркеты" {
			t.Fatalf("shop cards = %+v, want the picked Супермаркеты alone", cards.Chains)
		}
		if len(cards.Codes) != 1 || cards.Codes[0].Code != "5262" || cards.Codes[0].Card.Entry.Percent != "10" {
			t.Fatalf("shop cards by code = %+v, want 5262 at 10%%", cards.Codes)
		}
		w.must("POST", "/api/v1/cards", map[string]any{"bank_client_id": clientID, "last_4_digits": 4321, "payment_system": "visa"}, nil, http.StatusCreated)
		if got := board(); got != "Рестораны5262 Супермаркеты5300" {
			t.Fatalf("Мир and Visa: %q, want both rows with their codes", got)
		}
	})

	t.Run("an ecosystem's code is told by the shop", func(t *testing.T) {
		w := newWallet(t, base, "ecosystem")
		period := w.month("ВТБ")
		for title, codes := range map[string][]int{"Супермаркеты": {3992, 5411}, "Рестораны": {3992, 5200}} {
			w.offer(period, "ВТБ", title, "5", "regular", true)
			for _, code := range codes {
				if _, err := pool.Exec(ctx, `
					insert into bank_category_mcc (bank_category_id, mcc_code)
					select id, $3 from bank_category where bank_id = $1 and title = $2 and created_by is null`,
					w.banks["ВТБ"], title, code); err != nil {
					t.Fatal(err)
				}
			}
		}
		for n, want := range map[int]string{
			7:  "[Рестораны] by {Code: ChainName:Звёздный Дом Unknown:false}",
			8:  "[Супермаркеты] by {Code:5411 ChainName: Unknown:false}",
			9:  "[] by {Code: ChainName: Unknown:true}",
			99: "[] by {Code: ChainName: Unknown:true}", // no such точка
		} {
			var b struct {
				Ranked []struct {
					RawTitle string `json:"raw_title"`
				} `json:"ranked"`
				By struct {
					Code      string `json:"code"`
					ChainName string `json:"chain_name"`
					Unknown   bool   `json:"unknown"`
				} `json:"by"`
			}
			w.must("GET", fmt.Sprintf("/api/v1/cashback/mcc-board?code=3992&date=2026-07-15&point=9e0e3ba5-0000-4000-8000-%012d", n), nil, &b, http.StatusOK)
			var titles []string
			for _, r := range b.Ranked {
				titles = append(titles, r.RawTitle)
			}
			if got := fmt.Sprintf("%v by %+v", titles, b.By); got != want {
				t.Errorf("point %d: %s, want %s", n, got, want)
			}
		}
	})

	link := func(t *testing.T, w *wallet, bank, title string, code int) {
		t.Helper()
		if tag, err := pool.Exec(ctx, `
			insert into bank_category_mcc (bank_category_id, mcc_code)
			select id, $3 from bank_category where bank_id = $1 and title = $2 and created_by is null
			on conflict do nothing`, w.banks[bank], title, code); err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("link %s %s: %v %v", bank, title, tag, err)
		}
	}
	titles := func(t *testing.T, w *wallet, path string) string {
		t.Helper()
		var b struct {
			Ranked, Base []struct {
				BankName string `json:"bank_name"`
				RawTitle string `json:"raw_title"`
			}
		}
		w.must("GET", "/api/v1/cashback/"+path+"&date=2026-07-15", nil, &b, http.StatusOK)
		return fmt.Sprintf("%v base %v", b.Ranked, b.Base)
	}

	t.Run("a bank that goes by the purchase's own code", func(t *testing.T) {
		w := newWallet(t, base, "owncode")
		// Neither lists the ecosystem's code; only ВТБ's rules say it looks at
		// the code behind it.
		for _, bank := range []string{"ВТБ", "Альфа-Банк"} {
			link(t, w, bank, "Дом и ремонт", 5200)
			w.offer(w.month(bank), bank, "Дом и ремонт", "5", "regular", true)
		}
		for path, want := range map[string]string{
			"mcc-board?code=3992&point=9e0e3ba5-0000-4000-8000-000000000007": "[{ВТБ Дом и ремонт}] base []",
			"mcc-board?code=3992&point=9e0e3ba5-0000-4000-8000-000000000008": "[] base []", // sells under 5411
		} {
			if got := titles(t, w, path); got != want {
				t.Errorf("%s: %s, want %s", path, got, want)
			}
		}
	})

	t.Run("a bank that pays nothing in the shop", func(t *testing.T) {
		w := newWallet(t, base, "excluded")
		for bank, others := range map[string][]string{"ВТБ": {"Все покупки", "Почта России"}, "Альфа-Банк": nil} {
			link(t, w, bank, "Дом и ремонт", 5411)
			period := w.month(bank)
			w.offer(period, bank, "Дом и ремонт", "5", "regular", true)
			for _, title := range others {
				w.offer(period, bank, title, "1", "regular", true)
			}
		}
		if _, err := pool.Exec(ctx, `
			insert into bank_exclusion (bank_id, kind, value, source_id)
			values ($1, 'descriptor', 'ЗВЕЗДНЫЙ ', 'test')`, w.banks["ВТБ"]); err != nil {
			t.Fatal(err)
		}
		defer func() { _, _ = pool.Exec(ctx, `delete from bank_exclusion where source_id = 'test'`) }()
		// Its row for the shop by name is an offer of its own and stays.
		excluded := "[{Альфа-Банк Дом и ремонт} {ВТБ Почта России}] base []"
		for path, want := range map[string]string{
			fmt.Sprintf("chain-board?chain=%d", search(w.client, "звездный", "").Items[0].Chain.ID): excluded,
			"mcc-board?code=5411&point=9e0e3ba5-0000-4000-8000-000000000001":                        excluded,
			"mcc-board?code=5411": "[{Альфа-Банк Дом и ремонт} {ВТБ Дом и ремонт}] base []",
			"mcc-board?code=5812": "[] base [{ВТБ Все покупки}]",
		} {
			if got := titles(t, w, path); got != want {
				t.Errorf("%s: %s, want %s", path, got, want)
			}
		}
	})

	t.Run("a bank's own row for the shop", func(t *testing.T) {
		w := newWallet(t, base, "ownrow")
		period := w.month("ВТБ")
		w.offer(period, "ВТБ", "Почта России", "12", "regular", true)
		w.offer(period, "ВТБ", "Магнит в ВТБ Онлайн", "20", "regular", true)
		w.offer(period, "ВТБ", "ВТБ Путешествия", "7", "regular", true)
		type card struct {
			State string `json:"state"`
			Entry struct {
				RawTitle  string `json:"raw_title"`
				Condition string `json:"condition"`
			} `json:"entry"`
		}
		type board struct {
			Ranked []struct {
				RawTitle  string `json:"raw_title"`
				Condition string `json:"condition"`
			} `json:"ranked"`
			Available []struct{} `json:"available"`
			Limited   []card     `json:"limited"`
		}
		id := search(w.client, "звездный", "").Items[0].Chain.ID
		for path, own := range map[string]bool{
			fmt.Sprintf("chain-board?chain=%d", id):                          true,
			"mcc-board?code=5411&point=9e0e3ba5-0000-4000-8000-000000000001": true,
			"mcc-board?code=5411":                                            false, // the code alone is any shop's
			"mcc-board?code=5812&point=9e0e3ba5-0000-4000-8000-000000000005": false, // another shop
		} {
			var b board
			w.must("GET", "/api/v1/cashback/"+path+"&date=2026-07-15", nil, &b, http.StatusOK)
			got, want := fmt.Sprintf("%v %v %v", b.Ranked, b.Available, b.Limited), "[] [] []"
			if own {
				want = "[{Почта России в отделениях}] [] [{selected {Магнит в ВТБ Онлайн доставка}}]"
			}
			if got != want {
				t.Errorf("%s: %s, want %s", path, got, want)
			}
		}
		var cards struct {
			Chains []struct {
				Cards []card `json:"cards"`
			} `json:"chains"`
			Codes []struct {
				Card card `json:"card"`
			} `json:"codes"`
		}
		w.must("GET", fmt.Sprintf("/api/v1/cashback/shop-cards?chain=%d&code=5411&in_chain=%d&date=2026-07-15", id, id), nil, &cards, http.StatusOK)
		if len(cards.Chains) != 1 || cards.Chains[0].Cards[0].Entry.RawTitle != "Почта России" ||
			len(cards.Codes) != 1 || cards.Codes[0].Card.Entry.RawTitle != "Почта России" {
			t.Errorf("shop cards = %+v, want the shop's own row for the chain and its точка", cards)
		}
		// A service of the bank stands beside the category's answer.
		var lookup struct {
			Ranked   []struct{} `json:"ranked"`
			Services []card     `json:"services"`
		}
		w.must("GET", "/api/v1/cashback/lookup?category=travel&date=2026-07-15", nil, &lookup, http.StatusOK)
		if len(lookup.Ranked) != 0 || len(lookup.Services) != 1 || lookup.Services[0].Entry.RawTitle != "ВТБ Путешествия" {
			t.Errorf("travel = %+v, want the service apart from the ranking", lookup)
		}
		// The code it holds is every agency's, so at a shop it is no answer.
		if _, err := pool.Exec(ctx, `insert into bank_category_mcc (bank_category_id, mcc_code)
			select id, 4722 from bank_category where title = 'ВТБ Путешествия' and created_by is null`); err != nil {
			t.Fatal(err)
		}
		var agency board
		w.must("GET", "/api/v1/cashback/mcc-board?code=4722&date=2026-07-15", nil, &agency, http.StatusOK)
		if len(agency.Ranked) != 0 {
			t.Errorf("4722 = %+v, want no service in the ranking", agency.Ranked)
		}
	})

	t.Run("import", func(t *testing.T) {
		id := search(w.client, "звездный", "").Items[0].Chain.ID
		for name, broken := range map[string]string{
			"unknown code":     strings.Replace(chainsFixture, `"5200"`, `"0001"`, 1),
			"shared spelling":  strings.Replace(chainsFixture, `"Звездный магазин"`, `"Звёздный дом"`, 1),
			"unknown field":    strings.Replace(chainsFixture, `"note"`, `"notes"`, 1),
			"unknown system":   strings.Replace(chainsFixture, `"visa"`, `"viza"`, 1),
			"no expected code": strings.Replace(chainsFixture, `"5411", "shown_first": true`, `"5411", "shown_first": false`, 1),
			"an SVG logo":      strings.Replace(chainsFixture, `"iVBORw0KGgoAAAAA"`, `"PHN2Zz48L3N2Zz4="`, 1),
			"a shared website": strings.Replace(chainsFixture, `"dom.zvezda.example"`, `"zvezda.example"`, 1),
			"a website's link": strings.Replace(chainsFixture, `"dom.zvezda.example"`, `"https://dom.zvezda.example"`, 1),
			"no limit named":   strings.Replace(chainsFixture, `"limited": true, "note": "доставка"`, `"limited": true`, 1),
			"no chains":        `{"schema_version": 1, "chains": []}`,
		} {
			if err := importChains(broken); err == nil {
				t.Errorf("%s: imported", name)
			}
		}
		want("звездный", "", "сеть Звёздный", "сеть Звёздный Дом", "Кафе Звёздный путь")
		// The next file drops a chain: its точка answers for itself, and the
		// other chains keep their ids.
		i, j := strings.Index(chainsFixture, `	{"name": "Звёздный Дом"`), strings.Index(chainsFixture, `	{"name": "Маркетоза"`)
		if err := importChains(chainsFixture[:i] + chainsFixture[j:]); err != nil {
			t.Fatal(err)
		}
		if p := want("звездный", "", "сеть Звёздный", "Кафе Звёздный путь", "Звёздный Дом"); p.Items[0].Chain.ID != id {
			t.Fatal("the chain changed its id on re-import")
		}
	})

	// A word many chains are spelled with names none of them; one more word does.
	t.Run("a common word", func(t *testing.T) {
		data := strings.Replace(chainsFixture, `"chains": [`, `"chains": [`+strings.Join(func() (out []string) {
			for _, name := range []string{"Альфа", "Бета", "Гамма", "Дельта", "Омега", "Сигма"} {
				out = append(out, fmt.Sprintf(`{"name": %q, "kind": "Дом", "spellings": ["Лавка %s"], "codes": [{"mcc": "5200", "shown_first": true}]},`, name, name))
			}
			return out
		}(), ""), 1)
		if err := importChains(data); err != nil {
			t.Fatal(err)
		}
		want("лавк", "")
		want("лавка бета", "", "сеть Бета")
	})
}
