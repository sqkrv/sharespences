// TestFriendsE2E runs the friends-sharing spec's acceptance script
// (docs/specs/friends-sharing.md, «Definition of done + E2E») — the graph
// half: search, заявка lifecycle with auto-accept, invites (hash-only
// storage, burn/expire/self/revoke), unfriend, the enumeration guard.
// Grant-gated visibility lands with the sharing endpoints.
package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/sqkrv/sharespences/internal/db"
	"github.com/sqkrv/sharespences/internal/migrations"
	"github.com/sqkrv/sharespences/internal/seed"
	"github.com/sqkrv/sharespences/internal/server"
)

type foundUserJSON struct {
	UserID      string `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

type friendJSON struct {
	UserID      string `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

type requestsJSON struct {
	Incoming []struct {
		ID        int64  `json:"id"`
		Username  string `json:"username"`
		ViaInvite bool   `json:"via_invite"`
	} `json:"incoming"`
	Outgoing []struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	} `json:"outgoing"`
}

type inviteCreatedJSON struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	Token string `json:"token"`
}

type claimResultJSON struct {
	Inviter foundUserJSON `json:"inviter"`
	Status  string        `json:"status"`
}

func TestFriendsE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("e2e needs Docker")
	}
	ctx := context.Background()

	pg, err := postgres.Run(ctx, "postgis/postgis:18-3.6",
		postgres.WithDatabase("sharespences"),
		postgres.WithUsername("sharespences"),
		postgres.WithPassword("sharespences"),
		postgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Skipf("cannot start PostGIS container (Docker unavailable?): %v", err)
	}
	defer func() { _ = testcontainers.TerminateContainer(pg) }()

	dsn, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.NewPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := migrations.Up(ctx, pool); err != nil {
		t.Fatalf("migrations: %v", err)
	}
	if err := seed.Run(ctx, pool); err != nil {
		t.Fatalf("seed: %v", err)
	}

	srv := httptest.NewServer(server.New(server.Config{Pool: pool, AttachmentsDir: t.TempDir(), InsecureCookie: true}))
	defer srv.Close()

	anna := newClient(t, srv.URL)
	boris := newClient(t, srv.URL)
	carl := newClient(t, srv.URL)

	var annaMe, borisMe, carlMe struct {
		ID string `json:"id"`
	}
	anna.must("POST", "/api/v1/auth/register", map[string]any{
		"username": "Anna", "display_name": "Аня", "email": "anna@example.com", "password": "correct horse",
	}, &annaMe, http.StatusCreated)
	boris.must("POST", "/api/v1/auth/register", map[string]any{
		"username": "boris", "display_name": "Боря", "email": "boris@example.com", "password": "correct horse",
	}, &borisMe, http.StatusCreated)
	carl.must("POST", "/api/v1/auth/register", map[string]any{
		"username": "carl", "display_name": "Карл", "email": "carl@example.com", "password": "correct horse",
	}, &carlMe, http.StatusCreated)
	// dima never befriends anyone — the clean probe for expired/revoked
	// claims (a friend of the inviter would 409 as already-friends first)
	// and for the rate-limit walk.
	dima := newClient(t, srv.URL)
	dima.must("POST", "/api/v1/auth/register", map[string]any{
		"username": "dima", "display_name": "Дима", "email": "dima@example.com", "password": "correct horse",
	}, nil, http.StatusCreated)

	// The login rule is enforced at registration (internal/auth/domain.go). It
	// matters here rather than in the auth suite because friend search matches
	// the login and nothing else: a rule this module can't rely on is a заявка
	// that reaches the wrong account.
	rules := newClient(t, srv.URL)
	// The email is deliberately independent of the username: derived from it,
	// «ivan petrov» would fail the email format first and the case would pass
	// for the wrong reason.
	for i, c := range []struct {
		username string
		want     int
		why      string
	}{
		{"anna", http.StatusConflict, "already taken"},
		{"ANNA", http.StatusConflict, "a case variant is the same login now"},
		{" anna ", http.StatusConflict, "whitespace is not part of a login"},
		{"an", http.StatusUnprocessableEntity, "shorter than 3"},
		{"1anna", http.StatusUnprocessableEntity, "leading digit"},
		{"_anna", http.StatusUnprocessableEntity, "leading separator"},
		{"nina.", http.StatusUnprocessableEntity, "trailing separator"},
		{"ivan..petrov", http.StatusUnprocessableEntity, "doubled separator"},
		{"ivan._petrov", http.StatusUnprocessableEntity, "adjacent separators"},
		{"ivan-petrov", http.StatusUnprocessableEntity, "hyphen is not a separator"},
		{"ivan petrov", http.StatusUnprocessableEntity, "space"},
		{"аnna", http.StatusUnprocessableEntity, "Cyrillic homoglyph"},
		{"admin", http.StatusUnprocessableEntity, "reserved"},
	} {
		got := rules.do("POST", "/api/v1/auth/register", map[string]any{
			"username": c.username, "display_name": "Тест",
			"email": "rule" + itoa(int64(i)) + "@example.com", "password": "correct horse",
		}, nil)
		if got != c.want {
			t.Fatalf("register %q: status %d, want %d (%s)", c.username, got, c.want, c.why)
		}
	}
	// An email differing only in case is the same account too — registering it
	// used to succeed and then fail to sign in.
	if got := rules.do("POST", "/api/v1/auth/register", map[string]any{
		"username": "nina", "display_name": "Нина",
		"email": "Anna@Example.com", "password": "correct horse",
	}, nil); got != http.StatusConflict {
		t.Fatalf("register with a case-variant email: status %d, want 409", got)
	}
	// The forgiving half of the same rule: what a person pastes off a screen
	// («@nina») or types with a stray newline is normalized, not rejected.
	var nina struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
	}
	rules.must("POST", "/api/v1/auth/register", map[string]any{
		"username": " @Nina ", "display_name": "  Нина \n Петрова  ",
		"email": " NINA@example.com ", "password": "correct horse",
	}, &nina, http.StatusCreated)
	if nina.Username != "nina" || nina.DisplayName != "Нина Петрова" {
		t.Fatalf("normalized registration = %+v, want nina / «Нина Петрова»", nina)
	}
	// …and the folded email is the one that signs in.
	rules.must("POST", "/api/v1/auth/login", map[string]any{
		"email": "Nina@Example.com", "password": "correct horse",
	}, nil, http.StatusOK)

	// --- Step 1: search is exact-only, insensitive to case and «@» ---
	// Anna registered as «Anna» and is stored as «anna»: the login is folded on
	// save, so no case variant can be a second account and search needs no
	// tiebreak (00016_username_rules.sql).
	var found foundUserJSON
	boris.must("GET", "/api/v1/friends/search?username=anna", nil, &found, http.StatusOK)
	if found.Username != "anna" || found.UserID != annaMe.ID {
		t.Fatalf("search: got %+v", found)
	}
	// Every screen renders «@anna», so that is what gets copied and dictated.
	for _, q := range []string{"ANNA", "Anna", "%40anna", "%20anna%20"} {
		var hit foundUserJSON
		boris.must("GET", "/api/v1/friends/search?username="+q, nil, &hit, http.StatusOK)
		if hit.UserID != annaMe.ID {
			t.Fatalf("search %q found %+v, want anna", q, hit)
		}
	}
	if got := boris.do("GET", "/api/v1/friends/search?username=ann", nil, nil); got != http.StatusNotFound {
		t.Fatalf("substring search: status %d, want 404", got)
	}
	if got := boris.do("GET", "/api/v1/friends/search?username=nobody", nil, nil); got != http.StatusNotFound {
		t.Fatalf("miss search: status %d, want 404", got)
	}

	// --- Step 2: заявка lifecycle ---
	var reqStatus struct {
		Status string `json:"status"`
	}
	anna.must("POST", "/api/v1/friends/requests", map[string]any{"username": "boris"}, &reqStatus, http.StatusCreated)
	if reqStatus.Status != "pending" {
		t.Fatalf("first request status = %q, want pending", reqStatus.Status)
	}
	if got := anna.do("POST", "/api/v1/friends/requests", map[string]any{"username": "boris"}, nil); got != http.StatusConflict {
		t.Fatalf("duplicate request: status %d, want 409", got)
	}
	if got := anna.do("POST", "/api/v1/friends/requests", map[string]any{"username": "Anna"}, nil); got != http.StatusUnprocessableEntity {
		t.Fatalf("self request: status %d, want 422", got)
	}

	// Decline quietly removes the pending row from both lists.
	var borisReqs requestsJSON
	boris.must("GET", "/api/v1/friends/requests", nil, &borisReqs, http.StatusOK)
	if len(borisReqs.Incoming) != 1 || borisReqs.Incoming[0].Username != "anna" {
		t.Fatalf("boris incoming = %+v, want one from anna", borisReqs)
	}
	boris.must("POST", "/api/v1/friends/requests/"+itoa(borisReqs.Incoming[0].ID)+"/decline", nil, nil, http.StatusNoContent)
	var annaReqs requestsJSON
	anna.must("GET", "/api/v1/friends/requests", nil, &annaReqs, http.StatusOK)
	if len(annaReqs.Outgoing) != 0 {
		t.Fatalf("after decline, anna outgoing = %+v, want empty", annaReqs.Outgoing)
	}

	// Re-request and accept.
	anna.must("POST", "/api/v1/friends/requests", map[string]any{"username": "boris"}, &reqStatus, http.StatusCreated)
	boris.must("GET", "/api/v1/friends/requests", nil, &borisReqs, http.StatusOK)
	// Only the recipient may accept; the sender probing the id sees 404.
	if got := anna.do("POST", "/api/v1/friends/requests/"+itoa(borisReqs.Incoming[0].ID)+"/accept", nil, nil); got != http.StatusNotFound {
		t.Fatalf("sender accepting own request: status %d, want 404", got)
	}
	boris.must("POST", "/api/v1/friends/requests/"+itoa(borisReqs.Incoming[0].ID)+"/accept", nil, nil, http.StatusNoContent)

	var annaFriends, borisFriends []friendJSON
	anna.must("GET", "/api/v1/friends", nil, &annaFriends, http.StatusOK)
	boris.must("GET", "/api/v1/friends", nil, &borisFriends, http.StatusOK)
	if len(annaFriends) != 1 || annaFriends[0].Username != "boris" {
		t.Fatalf("anna friends = %+v, want [boris]", annaFriends)
	}
	if len(borisFriends) != 1 || borisFriends[0].Username != "anna" {
		t.Fatalf("boris friends = %+v, want [anna]", borisFriends)
	}
	// Request to an existing friend → 409.
	if got := anna.do("POST", "/api/v1/friends/requests", map[string]any{"username": "boris"}, nil); got != http.StatusConflict {
		t.Fatalf("request to a friend: status %d, want 409", got)
	}

	// Mutual pending auto-accepts: boris→carl, then carl→boris.
	boris.must("POST", "/api/v1/friends/requests", map[string]any{"username": "carl"}, &reqStatus, http.StatusCreated)
	carl.must("POST", "/api/v1/friends/requests", map[string]any{"username": "boris"}, &reqStatus, http.StatusCreated)
	if reqStatus.Status != "accepted" {
		t.Fatalf("mutual pending: status %q, want accepted", reqStatus.Status)
	}
	var carlReqs requestsJSON
	carl.must("GET", "/api/v1/friends/requests", nil, &carlReqs, http.StatusOK)
	if len(carlReqs.Incoming)+len(carlReqs.Outgoing) != 0 {
		t.Fatalf("after auto-accept, carl still has pending rows: %+v", carlReqs)
	}

	// Cancel: anna→carl, anna cancels, carl sees nothing.
	anna.must("POST", "/api/v1/friends/requests", map[string]any{"username": "carl"}, &reqStatus, http.StatusCreated)
	anna.must("GET", "/api/v1/friends/requests", nil, &annaReqs, http.StatusOK)
	anna.must("DELETE", "/api/v1/friends/requests/"+itoa(annaReqs.Outgoing[0].ID), nil, nil, http.StatusNoContent)
	carl.must("GET", "/api/v1/friends/requests", nil, &carlReqs, http.StatusOK)
	if len(carlReqs.Incoming) != 0 {
		t.Fatalf("after cancel, carl incoming = %+v, want empty", carlReqs.Incoming)
	}

	// The canonical pair is stored once, ordered.
	var badPairs int
	if err := pool.QueryRow(ctx, "select count(*) from friendship where user_lo >= user_hi").Scan(&badPairs); err != nil {
		t.Fatal(err)
	}
	if badPairs != 0 {
		t.Fatalf("%d friendship rows violate lo<hi", badPairs)
	}

	// --- Step 3: enumeration safety for a non-friend ---
	if got := carl.do("DELETE", "/api/v1/friends/"+annaMe.ID, nil, nil); got != http.StatusNotFound {
		t.Fatalf("unfriending a non-friend: status %d, want 404", got)
	}

	// --- Step 4: invites (multi-use live link since 00037) ---
	var inv inviteCreatedJSON
	anna.must("POST", "/api/v1/friends/invites", nil, &inv, http.StatusCreated)
	if inv.Token == "" || inv.URL != "/join/"+inv.Token {
		t.Fatalf("invite create: %+v", inv)
	}
	// The plaintext token lives at rest now — it is what re-shows the link;
	// the hash stays the lookup key.
	var stored int
	if err := pool.QueryRow(ctx, "select count(*) from friend_invite where token = $1", inv.Token).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 1 {
		t.Fatal("live invite must store its token for re-display")
	}
	var live []inviteCreatedJSON
	anna.must("GET", "/api/v1/friends/invites", nil, &live, http.StatusOK)
	if len(live) != 1 || live[0].Token != inv.Token || live[0].URL != inv.URL {
		t.Fatalf("live invites = %+v, want the link served back", live)
	}

	// A guest learns who the link is from, and nothing else about them.
	guest := newClient(t, anna.base)
	var preview map[string]any
	guest.must("POST", "/api/v1/friends/invites/preview", map[string]any{"token": inv.Token}, &preview, http.StatusOK)
	delete(preview, "$schema")
	if len(preview) != 1 || preview["display_name"] == "" || preview["display_name"] == nil {
		t.Fatalf("preview = %v, want display_name alone", preview)
	}
	if got := guest.do("POST", "/api/v1/friends/invites/preview", map[string]any{"token": "nope"}, nil); got != http.StatusNotFound {
		t.Fatalf("unknown preview: status %d, want 404", got)
	}
	if got := guest.do("POST", "/api/v1/friends/invites/claim", map[string]any{"token": inv.Token}, nil); got != http.StatusUnauthorized {
		t.Fatalf("guest claim: status %d, want 401", got)
	}

	// Self-claim → 422; carl's claim files a via-invite заявка — NOT a
	// friendship; a repeat claim is the benign multi-use case.
	if got := anna.do("POST", "/api/v1/friends/invites/claim", map[string]any{"token": inv.Token}, nil); got != http.StatusUnprocessableEntity {
		t.Fatalf("self claim: status %d, want 422", got)
	}
	var claim claimResultJSON
	carl.must("POST", "/api/v1/friends/invites/claim", map[string]any{"token": inv.Token}, &claim, http.StatusOK)
	if claim.Inviter.Username != "anna" || claim.Status != "request_sent" {
		t.Fatalf("claim = %+v, want anna / request_sent", claim)
	}
	var carlFriends []friendJSON
	carl.must("GET", "/api/v1/friends", nil, &carlFriends, http.StatusOK)
	if len(carlFriends) != 1 {
		t.Fatalf("carl friends after claim = %+v — a claim must not create the friendship", carlFriends)
	}
	claim = claimResultJSON{}
	carl.must("POST", "/api/v1/friends/invites/claim", map[string]any{"token": inv.Token}, &claim, http.StatusOK)
	if claim.Status != "already_requested" {
		t.Fatalf("repeat claim status = %q, want already_requested", claim.Status)
	}

	// The заявка sits in anna's inbox marked via_invite; accepting it is
	// what creates the friendship.
	var annaInbox requestsJSON
	anna.must("GET", "/api/v1/friends/requests", nil, &annaInbox, http.StatusOK)
	if len(annaInbox.Incoming) != 1 || annaInbox.Incoming[0].Username != "carl" || !annaInbox.Incoming[0].ViaInvite {
		t.Fatalf("anna incoming = %+v, want carl via invite", annaInbox)
	}
	anna.must("POST", "/api/v1/friends/requests/"+itoa(annaInbox.Incoming[0].ID)+"/accept", nil, nil, http.StatusNoContent)
	carlFriends = nil
	carl.must("GET", "/api/v1/friends", nil, &carlFriends, http.StatusOK)
	if len(carlFriends) != 2 {
		t.Fatalf("carl friends after accept = %+v, want boris + anna", carlFriends)
	}

	// An existing friend's claim is benign too, and the link stays live.
	var inv2 inviteCreatedJSON
	anna.must("POST", "/api/v1/friends/invites", nil, &inv2, http.StatusCreated)
	claim = claimResultJSON{}
	carl.must("POST", "/api/v1/friends/invites/claim", map[string]any{"token": inv2.Token}, &claim, http.StatusOK)
	if claim.Status != "already_friends" {
		t.Fatalf("already-friends claim status = %q, want already_friends", claim.Status)
	}
	live = nil
	anna.must("GET", "/api/v1/friends/invites", nil, &live, http.StatusOK)
	if len(live) != 1 || live[0].ID != inv2.ID {
		t.Fatalf("live invites = %+v, want the link still alive", live)
	}

	// Expired → 410 (SQL-nudge; the API has no time machine).
	if _, err := pool.Exec(ctx, "update friend_invite set expires_at = now() - interval '1 hour' where id = $1", inv2.ID); err != nil {
		t.Fatal(err)
	}
	if got := dima.do("POST", "/api/v1/friends/invites/claim", map[string]any{"token": inv2.Token}, nil); got != http.StatusGone {
		t.Fatalf("expired claim: status %d, want 410", got)
	}
	if got := guest.do("POST", "/api/v1/friends/invites/preview", map[string]any{"token": inv2.Token}, nil); got != http.StatusGone {
		t.Fatalf("expired preview: status %d, want 410", got)
	}

	// Revoke: a deleted invite claims as 404.
	var inv3 inviteCreatedJSON
	anna.must("POST", "/api/v1/friends/invites", nil, &inv3, http.StatusCreated)
	anna.must("DELETE", "/api/v1/friends/invites/"+inv3.ID, nil, nil, http.StatusNoContent)
	if got := dima.do("POST", "/api/v1/friends/invites/claim", map[string]any{"token": inv3.Token}, nil); got != http.StatusNotFound {
		t.Fatalf("revoked claim: status %d, want 404", got)
	}

	// One live invite per user: creating a new link revokes the previous
	// unclaimed one.
	var inv4, inv5 inviteCreatedJSON
	anna.must("POST", "/api/v1/friends/invites", nil, &inv4, http.StatusCreated)
	anna.must("POST", "/api/v1/friends/invites", nil, &inv5, http.StatusCreated)
	if got := dima.do("POST", "/api/v1/friends/invites/claim", map[string]any{"token": inv4.Token}, nil); got != http.StatusNotFound {
		t.Fatalf("superseded claim: status %d, want 404", got)
	}
	live = nil
	anna.must("GET", "/api/v1/friends/invites", nil, &live, http.StatusOK)
	if len(live) != 1 || live[0].ID != inv5.ID {
		t.Fatalf("live invites after re-create = %+v, want just the newest", live)
	}
	anna.must("DELETE", "/api/v1/friends/invites/"+inv5.ID, nil, nil, http.StatusNoContent)

	// --- Step 5: unfriend ---
	anna.must("DELETE", "/api/v1/friends/"+borisMe.ID, nil, nil, http.StatusNoContent)
	boris.must("GET", "/api/v1/friends", nil, &borisFriends, http.StatusOK)
	for _, f := range borisFriends {
		if f.Username == "anna" {
			t.Fatal("boris still lists anna after unfriend")
		}
	}
	// The graph is symmetric again: a fresh заявка works.
	anna.must("POST", "/api/v1/friends/requests", map[string]any{"username": "boris"}, &reqStatus, http.StatusCreated)
	if reqStatus.Status != "pending" {
		t.Fatalf("post-unfriend request status = %q, want pending", reqStatus.Status)
	}

	// --- Step 6: the enumeration guard rate-limits a search walk ---
	limited := false
	for i := 0; i < 25; i++ {
		if got := dima.do("GET", "/api/v1/friends/search?username=nobody", nil, nil); got == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("25 rapid searches never hit the rate limit")
	}

	// ================= Sharing (grants + the cashback read path) =========

	// Re-friend anna–boris: boris accepts the pending заявка from step 5.
	boris.must("GET", "/api/v1/friends/requests", nil, &borisReqs, http.StatusOK)
	boris.must("POST", "/api/v1/friends/requests/"+itoa(borisReqs.Incoming[0].ID)+"/accept", nil, nil, http.StatusNoContent)

	// --- anna's cashback picture: Альфа-Банк own client (Смарт) with a
	// current-month period — Супермаркеты 7% selected, барабан-Такси 10%
	// super marked, Рестораны 3% unselected — plus a «Мама» client that
	// never gets granted. ---
	var programs []programJSON
	anna.must("GET", "/api/v1/cashback/programs", nil, &programs, http.StatusOK)
	var alfaProgram programJSON
	for _, p := range programs {
		if p.BankName == "Альфа-Банк" {
			alfaProgram = p
		}
	}
	if alfaProgram.ID == 0 {
		t.Fatal("no seeded Альфа-Банк program")
	}
	var tiers []tierJSON
	anna.must("GET", fmt.Sprintf("/api/v1/cashback/programs/%d/tiers", alfaProgram.ID), nil, &tiers, http.StatusOK)
	var smart tierJSON
	for _, tr := range tiers {
		if tr.Name == "Альфа-Смарт M" {
			smart = tr
		}
	}
	if smart.ID == 0 {
		t.Fatal("no seeded Альфа-Смарт M tier")
	}

	var annaOwn, annaMama clientJSON
	anna.must("POST", "/api/v1/bank-clients", map[string]any{
		"bank_id": alfaProgram.BankID, "program_tier_id": smart.ID,
	}, &annaOwn, http.StatusCreated)
	anna.must("POST", "/api/v1/bank-clients", map[string]any{
		"bank_id": alfaProgram.BankID, "label": "Мама", "program_tier_id": smart.ID,
	}, &annaMama, http.StatusCreated)

	var cats []struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
	}
	anna.must("GET", "/api/v1/cashback/canonical-categories", nil, &cats, http.StatusOK)
	catID := func(slug string) int64 {
		for _, c := range cats {
			if c.Slug == slug {
				return c.ID
			}
		}
		t.Fatalf("no canonical category %q", slug)
		return 0
	}

	now := time.Now().In(time.FixedZone("MSK", 3*60*60))
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	monthEnd := monthStart.AddDate(0, 1, -1)
	prevStart := monthStart.AddDate(0, -1, 0)
	prevEnd := monthStart.AddDate(0, 0, -1)
	nextStart := monthStart.AddDate(0, 1, 0)
	nextEnd := monthStart.AddDate(0, 2, -1)
	period := func(c *client, clientID int64, start, end time.Time) int64 {
		var p periodJSON
		c.must("POST", "/api/v1/cashback/offer-periods", map[string]any{
			"bank_client_id": clientID,
			"period_start":   start.Format("2006-01-02"),
			"period_end":     end.Format("2006-01-02"),
		}, &p, http.StatusCreated)
		return p.ID
	}
	// Every menu row cites a catalog row since 00039. Every period in this
	// test belongs to an Альфа-Банк client, so one bank resolves them all.
	addOffer := func(c *client, periodID int64, raw, percent, kind string, canonical int64) int64 {
		body := map[string]any{
			"offer_period_id":  periodID,
			"raw_title":        raw,
			"percent":          percent,
			"kind":             kind,
			"bank_category_id": bankCatalogRow(t, c, alfaProgram.BankID, raw),
		}
		if canonical != 0 {
			body["canonical_category_id"] = canonical
		}
		var o offerJSON
		c.must("POST", "/api/v1/cashback/category-offers", body, &o, http.StatusCreated)
		return o.ID
	}
	selAt := func(c *client, offerID int64, at time.Time) {
		c.must("POST", "/api/v1/cashback/selections",
			map[string]any{"category_offer_id": offerID, "selected_at": at.Format(time.RFC3339)}, nil, http.StatusCreated)
	}
	sel := func(c *client, offerID int64) { selAt(c, offerID, now) }

	annaPeriod := period(anna, annaOwn.ID, monthStart, monthEnd)
	annaSuper := addOffer(anna, annaPeriod, "Супермаркеты", "7", "regular", catID("supermarkets"))
	sel(anna, annaSuper)
	annaDrum := addOffer(anna, annaPeriod, "Барабан: Такси", "10", "super", catID("taxi"))
	sel(anna, annaDrum)
	addOffer(anna, annaPeriod, "Рестораны", "3", "regular", catID("restaurants"))
	// History and the coordination window: last month must never reach a
	// friend (invariant 8), next month must.
	annaPast := period(anna, annaOwn.ID, prevStart, prevEnd)
	pastOffer := addOffer(anna, annaPast, "Архивные Супермаркеты", "9", "regular", catID("supermarkets"))
	selAt(anna, pastOffer, prevStart.AddDate(0, 0, 9))
	annaNext := period(anna, annaOwn.ID, nextStart, nextEnd)
	nextTaxi := addOffer(anna, annaNext, "Такси", "8", "regular", catID("taxi"))
	selAt(anna, nextTaxi, nextStart)
	mamaPeriod := period(anna, annaMama.ID, monthStart, monthEnd)
	mamaPharm := addOffer(anna, mamaPeriod, "Аптеки", "5", "regular", catID("pharmacies"))
	sel(anna, mamaPharm)

	// --- Default nothing shared: boris sees friend anna with zero clients ---
	var browse friendsBrowseJSON
	boris.must("GET", "/api/v1/cashback/friends", nil, &browse, http.StatusOK)
	annaEntry := browse.find(t, "anna")
	if len(annaEntry.Clients) != 0 {
		t.Fatalf("before any grant, anna's clients = %+v, want none", annaEntry.Clients)
	}

	// --- Grant probes are enumeration-safe: not-my-client and not-my-friend
	// answer the same 404 ---
	if got := dima.do("PUT", "/api/v1/friends/sharing", map[string]any{
		"bank_client_id": annaOwn.ID, "friend_user_id": borisMe.ID, "shared": true,
	}, nil); got != http.StatusNotFound {
		t.Fatalf("granting someone else's client: status %d, want 404", got)
	}
	var dimaMe foundUserJSON
	boris.must("GET", "/api/v1/friends/search?username=dima", nil, &dimaMe, http.StatusOK)
	if got := anna.do("PUT", "/api/v1/friends/sharing", map[string]any{
		"bank_client_id": annaOwn.ID, "friend_user_id": dimaMe.UserID, "shared": true,
	}, nil); got != http.StatusNotFound {
		t.Fatalf("granting to a non-friend: status %d, want 404", got)
	}

	// --- anna grants boris the own client (idempotent), not мамин ---
	anna.must("PUT", "/api/v1/friends/sharing", map[string]any{
		"bank_client_id": annaOwn.ID, "friend_user_id": borisMe.ID, "shared": true,
	}, nil, http.StatusNoContent)
	anna.must("PUT", "/api/v1/friends/sharing", map[string]any{
		"bank_client_id": annaOwn.ID, "friend_user_id": borisMe.ID, "shared": true,
	}, nil, http.StatusNoContent)
	var sharing []struct {
		BankClientID int64  `json:"bank_client_id"`
		FriendUserID string `json:"friend_user_id"`
	}
	anna.must("GET", "/api/v1/friends/sharing", nil, &sharing, http.StatusOK)
	if len(sharing) != 1 || sharing[0].BankClientID != annaOwn.ID || sharing[0].FriendUserID != borisMe.ID {
		t.Fatalf("sharing list = %+v, want one grant of the own client to boris", sharing)
	}
	// Invariant 2: every share's client owner is a member of its friendship.
	var corrupt int
	if err := pool.QueryRow(ctx, `select count(*) from friend_cashback_share s
		join bank_client cl on cl.id = s.bank_client_id
		join friendship f on f.id = s.friendship_id
		where cl.user_id <> f.user_lo and cl.user_id <> f.user_hi`).Scan(&corrupt); err != nil {
		t.Fatal(err)
	}
	if corrupt != 0 {
		t.Fatalf("%d corrupt grants (client owner outside the friendship)", corrupt)
	}

	// --- boris sees the granted client's picture; мамин client stays
	// invisible; no cap field ever serializes (invariant 4) ---
	raw := rawGet(t, boris, "/api/v1/cashback/friends")
	for _, needle := range []string{"cap_value", "cap_per_category", "max_categories"} {
		if strings.Contains(raw, needle) {
			t.Fatalf("friend browse payload leaks %q:\n%s", needle, raw)
		}
	}
	if err := json.Unmarshal([]byte(raw), &browse); err != nil {
		t.Fatal(err)
	}
	annaEntry = browse.find(t, "anna")
	if len(annaEntry.Clients) != 1 || annaEntry.Clients[0].BankClientID != annaOwn.ID {
		t.Fatalf("granted clients = %+v, want just the own Альфа-Банк client", annaEntry.Clients)
	}
	cl := annaEntry.Clients[0]
	if cl.BankName != "Альфа-Банк" || len(cl.Periods) != 2 {
		t.Fatalf("client view = %+v, want Альфа-Банк with exactly the current + next periods", cl)
	}
	cur, next := cl.Periods[0], cl.Periods[1]
	if cur.PeriodStart != monthStart.Format("2006-01-02") || next.PeriodStart != nextStart.Format("2006-01-02") {
		t.Fatalf("period order = [%s, %s], want current then next", cur.PeriodStart, next.PeriodStart)
	}
	if len(cur.Selected) != 1 || cur.Selected[0].RawTitle != "Супермаркеты" || *cur.Selected[0].Percent != "7" {
		t.Fatalf("current selected = %+v, want [Супермаркеты 7]", cur.Selected)
	}
	if len(cur.Granted) != 1 || cur.Granted[0].Kind != "super" {
		t.Fatalf("current granted = %+v, want the super барабан row", cur.Granted)
	}
	if len(cur.Menu) != 1 || cur.Menu[0].RawTitle != "Рестораны" {
		t.Fatalf("current menu = %+v, want the unselected Рестораны row", cur.Menu)
	}
	if len(next.Selected) != 1 || next.Selected[0].RawTitle != "Такси" {
		t.Fatalf("next-month selected = %+v, want [Такси 8]", next.Selected)
	}
	// Invariant 8: last month is history — absent from the payload, and a
	// date query cannot page back to it (the param is not part of the op).
	if strings.Contains(raw, "Архивные") {
		t.Fatalf("friend browse leaks history:\n%s", raw)
	}
	rawProbe := rawGet(t, boris, "/api/v1/cashback/friends?date="+prevStart.AddDate(0, 0, 9).Format("2006-01-02"))
	if strings.Contains(rawProbe, "Архивные") {
		t.Fatal("date query paged a friend's history")
	}

	// --- Direction independence: anna's view of boris stays empty ---
	anna.must("GET", "/api/v1/cashback/friends", nil, &browse, http.StatusOK)
	if got := browse.find(t, "boris"); len(got.Clients) != 0 {
		t.Fatalf("boris shared nothing, yet anna sees %+v", got.Clients)
	}

	// --- Lookup ranks the friend's 7% over the own 5%; on the tie the own
	// card wins; fallback and available stay personal (invariant 7) ---
	var borisClient clientJSON
	boris.must("POST", "/api/v1/bank-clients", map[string]any{
		"bank_id": alfaProgram.BankID, "program_tier_id": smart.ID,
	}, &borisClient, http.StatusCreated)
	borisPeriod := period(boris, borisClient.ID, monthStart, monthEnd)
	borisSuper := addOffer(boris, borisPeriod, "Продукты", "5", "regular", catID("supermarkets"))
	sel(boris, borisSuper)

	var lookup friendLookupJSON
	boris.must("GET", "/api/v1/cashback/lookup?category=supermarkets", nil, &lookup, http.StatusOK)
	if len(lookup.Ranked) != 2 {
		t.Fatalf("ranked = %+v, want the friend's card + the own one", lookup.Ranked)
	}
	if lookup.Ranked[0].FriendName != "Аня" || *lookup.Ranked[0].Percent != "7" {
		t.Fatalf("ranked[0] = %+v, want «картой Ани» at 7%%", lookup.Ranked[0])
	}
	if lookup.Ranked[1].FriendName != "" {
		t.Fatalf("ranked[1] = %+v, want the own card", lookup.Ranked[1])
	}
	if lookup.Ranked[0].CapValue != nil || lookup.Ranked[0].OfferCapValue != nil {
		t.Fatalf("friend entry carries caps: %+v", lookup.Ranked[0])
	}

	boris.must("PUT", fmt.Sprintf("/api/v1/cashback/category-offers/%d", borisSuper),
		map[string]any{
			"raw_title": "Продукты", "percent": "7", "canonical_category_id": catID("supermarkets"), "kind": "regular",
			"bank_category_id": bankCatalogRow(t, boris, alfaProgram.BankID, "Продукты"),
		},
		nil, http.StatusOK)
	// Fresh decode target: Unmarshal into a populated struct keeps stale
	// fields for keys absent in the new payload (friend_name is omitempty).
	lookup = friendLookupJSON{}
	boris.must("GET", "/api/v1/cashback/lookup?category=supermarkets", nil, &lookup, http.StatusOK)
	if lookup.Ranked[0].FriendName != "" || lookup.Ranked[1].FriendName != "Аня" {
		t.Fatalf("equal-percent tie: ranked = %+v, want the own card first", lookup.Ranked)
	}

	// anna's unselected Рестораны row must not surface as boris's
	// «Можно выбрать» — verdicts are owner actions. It DOES surface as
	// friend_available, which is display-only: «Марина может это выбрать».
	rawLookup := rawGet(t, boris, "/api/v1/cashback/lookup?category=restaurants")
	for _, needle := range []string{"cap_value", "cap_per_category", "max_categories"} {
		if strings.Contains(rawLookup, needle) {
			t.Fatalf("lookup payload leaks %q for a friend row:\n%s", needle, rawLookup)
		}
	}
	lookup = friendLookupJSON{}
	if err := json.Unmarshal([]byte(rawLookup), &lookup); err != nil {
		t.Fatal(err)
	}
	if len(lookup.Ranked) != 0 || len(lookup.Available) != 0 {
		t.Fatalf("restaurants lookup = %+v, want empty (friend menu rows never rank or offer)", lookup)
	}
	if len(lookup.FriendAvailable) != 1 {
		t.Fatalf("restaurants friend_available = %+v, want anna's unpicked Рестораны row", lookup.FriendAvailable)
	}
	fa := lookup.FriendAvailable[0]
	if fa.FriendName != "Аня" || fa.RawTitle != "Рестораны" {
		t.Fatalf("friend_available row = %+v, want Аня's «Рестораны»", fa)
	}
	// No offer id travels: it is the friend's category_offer, and handing it
	// over would invite a selection posted against someone else's row.
	if fa.OfferID != 0 {
		t.Fatalf("friend_available carries offer_id %d, want none", fa.OfferID)
	}
	if fa.CapValue != nil || fa.OfferCapValue != nil {
		t.Fatalf("friend_available carries a cap: %+v", fa)
	}
	// anna's selected «За все покупки» must not reach boris's fallback.
	annaAll := addOffer(anna, annaPeriod, "За все покупки", "1", "regular", catID("all-purchases"))
	sel(anna, annaAll)
	lookup = friendLookupJSON{}
	boris.must("GET", "/api/v1/cashback/lookup?category=supermarkets", nil, &lookup, http.StatusOK)
	if len(lookup.Fallback) != 0 {
		t.Fatalf("fallback = %+v, want empty (friends' base rates stay personal)", lookup.Fallback)
	}

	// --- Invariant 8 in lookup: the date param picks a day WITHIN the
	// shared window, never history ---
	// Last month: anna's Архивные Супермаркеты 9% is selected there, but the
	// window starts today — no friend entry, even with the date pointing in.
	lookup = friendLookupJSON{}
	boris.must("GET", "/api/v1/cashback/lookup?category=supermarkets&date="+prevStart.AddDate(0, 0, 9).Format("2006-01-02"),
		nil, &lookup, http.StatusOK)
	for _, e := range lookup.Ranked {
		if e.FriendName != "" {
			t.Fatalf("friend entry ranked in a past month: %+v", e)
		}
	}
	// Next month: anna's Такси 8% (next period) is inside the window and
	// ranks; her current-month барабан does not (its period ends first).
	lookup = friendLookupJSON{}
	boris.must("GET", "/api/v1/cashback/lookup?category=taxi&date="+nextStart.AddDate(0, 0, 9).Format("2006-01-02"),
		nil, &lookup, http.StatusOK)
	if len(lookup.Ranked) != 1 || lookup.Ranked[0].FriendName != "Аня" || *lookup.Ranked[0].Percent != "8" {
		t.Fatalf("next-month lookup = %+v, want the friend's Такси 8%%", lookup.Ranked)
	}

	// --- Unfriend revokes the grants by cascade; re-friending resurrects
	// nothing ---
	anna.must("DELETE", "/api/v1/friends/"+borisMe.ID, nil, nil, http.StatusNoContent)
	var shareCount int
	if err := pool.QueryRow(ctx, "select count(*) from friend_cashback_share").Scan(&shareCount); err != nil {
		t.Fatal(err)
	}
	if shareCount != 0 {
		t.Fatalf("%d grants survive the unfriend cascade", shareCount)
	}
	boris.must("GET", "/api/v1/cashback/friends", nil, &browse, http.StatusOK)
	for _, f := range browse.Friends {
		if f.Username == "anna" {
			t.Fatal("boris still browses anna after unfriend")
		}
	}
	boris.must("POST", "/api/v1/friends/requests", map[string]any{"username": "Anna"}, &reqStatus, http.StatusCreated)
	anna.must("GET", "/api/v1/friends/requests", nil, &annaReqs, http.StatusOK)
	anna.must("POST", "/api/v1/friends/requests/"+itoa(annaReqs.Incoming[0].ID)+"/accept", nil, nil, http.StatusNoContent)
	boris.must("GET", "/api/v1/cashback/friends", nil, &browse, http.StatusOK)
	if got := browse.find(t, "anna"); len(got.Clients) != 0 {
		t.Fatalf("re-friending resurrected grants: %+v", got.Clients)
	}

	// --- Deleting a shared client succeeds (the grant cascades, no 409) ---
	var vtb programJSON
	for _, p := range programs {
		if p.BankName == "ВТБ" {
			vtb = p
		}
	}
	var annaVtb clientJSON
	anna.must("POST", "/api/v1/bank-clients", map[string]any{"bank_id": vtb.BankID}, &annaVtb, http.StatusCreated)
	anna.must("PUT", "/api/v1/friends/sharing", map[string]any{
		"bank_client_id": annaVtb.ID, "friend_user_id": borisMe.ID, "shared": true,
	}, nil, http.StatusNoContent)
	anna.must("DELETE", fmt.Sprintf("/api/v1/bank-clients/%d", annaVtb.ID), nil, nil, http.StatusNoContent)
	if err := pool.QueryRow(ctx, "select count(*) from friend_cashback_share").Scan(&shareCount); err != nil {
		t.Fatal(err)
	}
	if shareCount != 0 {
		t.Fatalf("%d grants survive the client-delete cascade", shareCount)
	}
}

type friendBrowseOffer struct {
	RawTitle string  `json:"raw_title"`
	Percent  *string `json:"percent"`
	Kind     string  `json:"kind"`
}

type friendBrowsePeriod struct {
	PeriodStart string              `json:"period_start"`
	PeriodEnd   string              `json:"period_end"`
	Selected    []friendBrowseOffer `json:"selected"`
	Granted     []friendBrowseOffer `json:"granted"`
	Menu        []friendBrowseOffer `json:"menu"`
}

type friendBrowseClient struct {
	BankClientID int64                `json:"bank_client_id"`
	BankName     string               `json:"bank_name"`
	HolderLabel  string               `json:"holder_label"`
	Periods      []friendBrowsePeriod `json:"periods"`
}

type friendBrowseEntry struct {
	Username    string               `json:"username"`
	DisplayName string               `json:"display_name"`
	Clients     []friendBrowseClient `json:"clients"`
}

type friendsBrowseJSON struct {
	Friends []friendBrowseEntry `json:"friends"`
}

func (b friendsBrowseJSON) find(t *testing.T, username string) *friendBrowseEntry {
	t.Helper()
	for i := range b.Friends {
		if b.Friends[i].Username == username {
			return &b.Friends[i]
		}
	}
	t.Fatalf("friend %q not in browse payload", username)
	return nil
}

type friendLookupJSON struct {
	Ranked []struct {
		BankName      string  `json:"bank_name"`
		Percent       *string `json:"percent"`
		FriendName    string  `json:"friend_name"`
		CapValue      *string `json:"cap_value"`
		OfferCapValue *string `json:"offer_cap_value"`
	} `json:"ranked"`
	Fallback  []struct{} `json:"fallback"`
	Available []struct{} `json:"available"`
	// A friend's menu row they have NOT picked. Display only: it must name
	// them and their rate, and carry no cap of theirs (invariant 4).
	FriendAvailable []struct {
		BankName      string  `json:"bank_name"`
		RawTitle      string  `json:"raw_title"`
		Percent       *string `json:"percent"`
		FriendName    string  `json:"friend_name"`
		OfferID       int64   `json:"offer_id"`
		CapValue      *string `json:"cap_value"`
		OfferCapValue *string `json:"offer_cap_value"`
	} `json:"friend_available"`
}

// rawGet fetches a path and returns the raw body — for asserting what a
// payload does NOT contain.
func rawGet(t *testing.T, c *client, path string) string {
	t.Helper()
	resp, err := c.http.Get(c.base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d", path, resp.StatusCode)
	}
	return string(data)
}

func itoa(n int64) string {
	return fmt.Sprintf("%d", n)
}
