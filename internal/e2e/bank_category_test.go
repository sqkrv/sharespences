package e2e_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/sqkrv/sharespences/internal/mcc"
	"github.com/sqkrv/sharespences/internal/server"
)

func TestBankCategoryPage(t *testing.T) {
	ctx := context.Background()
	pool, base := startApp(t, func(cfg *server.Config) {
		cfg.Now = func() time.Time { return time.Date(2026, 7, 15, 9, 0, 0, 0, time.UTC) }
	})
	owner := newWallet(t, base, "vladelec")
	other := newWallet(t, base, "sosed")
	const bank = "Альфа-Банк"
	july := owner.month(bank)
	owner.offer(july, bank, "Супермаркеты", "5", "regular", true)
	market := idJSON{ID: bankCatalogRow(t, owner.client, owner.banks[bank], "Супермаркеты")}

	// --- somebody else's custom category ---
	var custom idJSON
	owner.must("POST", "/api/v1/cashback/bank-categories", map[string]any{
		"bank_id": owner.banks[bank], "title": "Кофейни у офиса",
	}, &custom, http.StatusCreated)
	path := func(id int64) string { return fmt.Sprintf("/api/v1/cashback/bank-categories/%d", id) }
	other.must("GET", path(custom.ID), nil, nil, http.StatusNotFound)
	other.must("GET", path(1<<40), nil, nil, http.StatusNotFound)

	// --- page ---
	type page struct {
		Title         string `json:"title"`
		Mine          bool   `json:"mine"`
		MonthRecorded bool   `json:"month_recorded"`
		Offers        []struct {
			Percent  string `json:"percent"`
			Selected bool   `json:"selected"`
		} `json:"offers"`
		Codes []struct {
			MCC  string `json:"mcc"`
			Note string `json:"note"`
			Fold string `json:"fold"`
		} `json:"codes"`
		EcosystemCodes []struct {
			MCC      string   `json:"mcc"`
			Services []string `json:"services"`
		} `json:"ecosystem_codes"`
		Shops []struct {
			Name string `json:"name"`
		} `json:"shops"`
		CapturedOn string `json:"captured_on"`
		SourceURL  string `json:"source_url"`
	}
	var empty page
	owner.must("GET", path(custom.ID), nil, &empty, http.StatusOK)
	if len(empty.Codes) != 0 || len(empty.Offers) != 0 || empty.CapturedOn != "" || !empty.MonthRecorded {
		t.Fatalf("custom category page = %+v", empty)
	}

	if _, err := pool.Exec(ctx, `insert into mcc (code, name) values (5411, 'Супермаркеты'), (5499, 'Магазины'), (3990, 'Экосистема')
		on conflict do nothing`); err != nil {
		t.Fatal(err)
	}
	if err := mcc.ImportSnapshot(ctx, pool, []byte(`{
		"schema_version": 2, "bank": "Альфа-Банк", "captured_at": "2026-07-10",
		"source": {"id": "test", "file": "t.pdf", "sha256": "aaaa000000000000", "url": "https://bank.example/t.pdf"},
		"categories": [{"title": "Супермаркеты", "mcc": ["5411"], "qualified": [
			{"mcc": "5499", "when": "только в магазинах у дома"},
			{"mcc": "3990", "resolves_to": ["Яндекс Лавка", "Яндекс Маркет"], "when": "только эти сервисы"}]}]
	}`), false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		with c as (insert into chain (name, kind) values ('Тестовая сеть', 'groceries') returning id)
		insert into chain_bank_category (chain_id, bank_category_id) select id, $1 from c`, market.ID); err != nil {
		t.Fatal(err)
	}

	var full page
	owner.must("GET", path(market.ID), nil, &full, http.StatusOK)
	if len(full.Codes) != 2 || full.Codes[0].MCC != "5411" || full.Codes[1].Note != "только в магазинах у дома" {
		t.Fatalf("codes = %+v", full.Codes)
	}
	if len(full.EcosystemCodes) != 1 || !slices.Equal(full.EcosystemCodes[0].Services, []string{"Яндекс Лавка", "Яндекс Маркет"}) {
		t.Fatalf("ecosystem codes = %+v", full.EcosystemCodes)
	}
	if full.CapturedOn != "2026-07-10" || full.SourceURL != "https://bank.example/t.pdf" {
		t.Fatalf("source = %q %q", full.CapturedOn, full.SourceURL)
	}
	if len(full.Offers) != 1 || full.Offers[0].Percent != "5" || !full.Offers[0].Selected {
		t.Fatalf("offers = %+v", full.Offers)
	}
	if len(full.Shops) != 1 || full.Shops[0].Name != "Тестовая сеть" {
		t.Fatalf("shops = %+v", full.Shops)
	}

	// Another account reads the bank's codes and none of the owner's month.
	var foreign page
	other.must("GET", path(market.ID), nil, &foreign, http.StatusOK)
	if len(foreign.Codes) != 2 || foreign.Mine || foreign.MonthRecorded || len(foreign.Offers) != 0 {
		t.Fatalf("page for another account = %+v", foreign)
	}

	// A month may cite a switched-off category, so its page still opens.
	if _, err := pool.Exec(ctx, `update bank_category set active = false where id = $1`, market.ID); err != nil {
		t.Fatal(err)
	}
	owner.must("GET", path(market.ID), nil, &full, http.StatusOK)
}
