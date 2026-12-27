package e2e_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

type codesJSON struct {
	Codes []struct {
		MCC      string   `json:"mcc"`
		Name     string   `json:"name"`
		State    string   `json:"state"`
		PaidWith []string `json:"paid_with"`
		People   int64    `json:"people"`
		Last     string   `json:"last"`
	} `json:"codes"`
	Reports []struct {
		MCC      string   `json:"mcc"`
		Place    string   `json:"place"`
		PaidWith []string `json:"paid_with"`
		People   int64    `json:"people"`
		Mine     bool     `json:"mine"`
	} `json:"reports"`
	Mark *struct {
		ID       string `json:"id"`
		MCC      string `json:"mcc"`
		PaidWith string `json:"paid_with"`
	} `json:"mark"`
	PaidWith   string `json:"paid_with"`
	CountsFrom string `json:"counts_from"`
}

func (c codesJSON) String() string {
	var out []string
	for _, r := range c.Codes {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s %s", r.MCC, r.State, strings.Join(r.PaidWith, "+"))))
	}
	for _, r := range c.Reports {
		out = append(out, fmt.Sprintf("%s %s %s %d", r.MCC, r.Place, strings.Join(r.PaidWith, "+"), r.People))
	}
	return strings.Join(out, ", ")
}

func TestMCCMarksE2E(t *testing.T) {
	pool, base := startApp(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	point := uuid.NewString()
	exec(`insert into point_of_sale (id, name, mcc_code, type, confirmations, last_confirmed_at, origin)
		values ($1, 'Пекарня Хлебник', 5462, 'offline', 6, now() - interval '3 months', 'mcc_codes')`, point)
	codes := "/api/v1/mcc/points-of-sale/" + point + "/codes"

	anna, boris, vera := newWallet(t, base, "anna"), newWallet(t, base, "boris"), newWallet(t, base, "vera")
	age := func(username string, days int) {
		t.Helper()
		exec(`update "user" set created_at = now() - make_interval(days => $2) where username = $1`, username, days)
	}
	age("anna", 40)
	age("boris", 40)
	age("vera", 40)
	see := func(w *wallet, want string) codesJSON {
		t.Helper()
		var got codesJSON
		w.must("GET", codes, nil, &got, http.StatusOK)
		if got.String() != want {
			t.Fatalf("codes = %q, want %q", got, want)
		}
		return got
	}
	mark := func(w *wallet, code, paidWith string) (got codesJSON) {
		t.Helper()
		w.must("POST", codes, map[string]any{"mcc": code, "paid_with": paidWith}, &got, http.StatusOK)
		return got
	}

	// anna pays at two codes' worth of categories with a Мир and a Visa card.
	link := func(bank, title string, code int) {
		exec(`insert into bank_category_mcc (bank_category_id, mcc_code)
			select bc.id, $3 from bank_category bc join bank b on b.id = bc.bank_id
			where b.name = $1 and bc.title = $2 and bc.created_by is null on conflict do nothing`, bank, title, code)
	}
	exec(`delete from bank_category_mcc where mcc_code in (5462, 5814)`)
	link("ВТБ", "Супермаркеты", 5462)
	link("Альфа-Банк", "Продукты", 5462)
	link("ВТБ", "Кафе и рестораны", 5814)
	board := func(w *wallet) string {
		t.Helper()
		var got struct {
			Ranked []struct {
				rankedJSON
				Codes []string `json:"codes"`
			} `json:"ranked"`
		}
		w.must("GET", "/api/v1/cashback/mcc-board?code=5462&date=2026-07-15&point="+point, nil, &got, http.StatusOK)
		var out []string
		for _, r := range got.Ranked {
			out = append(out, strings.TrimSpace(r.BankName+" "+r.RawTitle+" "+strings.Join(r.Codes, "/")))
		}
		return strings.Join(out, ", ")
	}
	vtb, alfa := anna.month("ВТБ"), anna.month("Альфа-Банк")
	anna.offer(vtb, "ВТБ", "Супермаркеты", "5", "regular", true)
	anna.offer(vtb, "ВТБ", "Кафе и рестораны", "4", "regular", true)
	anna.offer(alfa, "Альфа-Банк", "Продукты", "3", "regular", true)
	for bank, system := range map[string]string{"ВТБ": "mir", "Альфа-Банк": "visa"} {
		exec(`insert into bank_card (bank_client_id, last_4_digits, payment_system)
			select bc.id, 1234, $3::payment_system from bank_client bc join "user" u on u.id = bc.user_id
			where u.username = $1 and bc.bank_id = $2`, "anna", anna.banks[bank], system)
	}
	if got := board(anna); got != "ВТБ Супермаркеты, Альфа-Банк Продукты" {
		t.Fatalf("before any mark the board = %q", got)
	}

	first := see(anna, "5462 main")
	if first.Mark != nil || first.PaidWith != "" || first.Codes[0].People != 6 || first.Codes[0].Name == "" {
		t.Fatalf("untouched точка = %+v", first)
	}

	// Her report is hers at once: the Мир card by the new code, Visa by the old.
	own := mark(anna, "5814", "mir")
	if own.String() != "5814 mine mir, 5462 rest" || own.Mark == nil || own.PaidWith != "mir" || len(own.Codes[0].Last) != 10 {
		t.Fatalf("after the report anna gets %+v", own)
	}
	if got := board(anna); got != "ВТБ Кафе и рестораны, Альфа-Банк Продукты" {
		t.Fatalf("anna's board = %q, want the Мир card judged by 5814", got)
	}
	for _, r := range see(boris, "5462 main, 5814 maybe mir").Codes {
		if r.MCC == "5814" && len(r.Last) != 7 {
			t.Fatalf("a stranger learns %q, want only the month", r.Last)
		}
	}

	// Two people replace the code for everybody with such a card.
	theirs := mark(boris, "5814", "mir")
	see(vera, "5814 cards mir, 5462 others")

	// A mark belongs to its author and to its day.
	path := "/api/v1/mcc/marks/" + theirs.Mark.ID
	anna.must("DELETE", path, nil, nil, http.StatusConflict)
	anna.must("PATCH", path, map[string]any{"paid_with": "visa"}, nil, http.StatusConflict)
	boris.must("PATCH", path, map[string]any{"paid_with": "sbp"}, nil, http.StatusNoContent)
	see(vera, "5462 main, 5814 maybe mir, 5814 sbp sbp")
	boris.must("DELETE", path, nil, nil, http.StatusNoContent)
	see(vera, "5462 main, 5814 maybe mir")
	exec(`update mcc_mark set marked_on = marked_on - 1, marked_at = marked_at - interval '1 day'`)
	anna.must("DELETE", "/api/v1/mcc/marks/"+own.Mark.ID, nil, nil, http.StatusConflict)
	if got := see(anna, "5814 mine mir, 5462 rest"); got.Mark != nil || got.PaidWith != "mir" {
		t.Fatalf("the next day anna gets %+v, want no open mark and Мир remembered", got)
	}

	// A second answer of the day corrects the first.
	mark(vera, "5411", "visa")
	if got := mark(vera, "5462", "visa"); got.Codes[0].People != 7 {
		t.Fatalf("5462 has %d people, want the scrape's 6 and vera", got.Codes[0].People)
	}
	var stored int
	if err := pool.QueryRow(ctx, `select count(*) from mcc_mark`).Scan(&stored); err != nil || stored != 2 {
		t.Fatalf("%d marks stored (%v), want anna's and one of vera's", stored, err)
	}

	// What cannot be marked.
	vera.must("POST", codes, map[string]any{"mcc": "0001", "paid_with": "mir"}, nil, http.StatusNotFound)
	vera.must("POST", codes, map[string]any{"mcc": "5462"}, nil, http.StatusUnprocessableEntity)
	vera.must("POST", codes, map[string]any{"mcc": "5462", "paid_with": "cash"}, nil, http.StatusUnprocessableEntity)
	vera.must("GET", "/api/v1/mcc/points-of-sale/"+uuid.NewString()+"/codes", nil, nil, http.StatusNotFound)
	exec(`update point_of_sale set status = 'rejected' where id = $1`, point)
	vera.must("POST", codes, map[string]any{"mcc": "5462", "paid_with": "mir"}, nil, http.StatusNotFound)
	exec(`update point_of_sale set status = 'approved' where id = $1`, point)

	t.Run("a new account", func(t *testing.T) {
		gleb := newWallet(t, base, "gleb")
		fresh := uuid.NewString()
		exec(`insert into point_of_sale (id, name, mcc_code, type, confirmations, last_confirmed_at, origin)
			values ($1, 'Старая запись', 5462, 'offline', 6, now() - interval '3 years', 'mcc_codes')`, fresh)
		path := "/api/v1/mcc/points-of-sale/" + fresh + "/codes"
		sees := func(w *wallet, want string) {
			t.Helper()
			var got codesJSON
			w.must("GET", path, nil, &got, http.StatusOK)
			if got.String() != want {
				t.Fatalf("codes = %q, want %q", got, want)
			}
			if (got.CountsFrom != "") != (w == gleb && want == "5814 mine mir, 5462 rest") {
				t.Fatalf("counts_from = %q beside %q", got.CountsFrom, want)
			}
		}
		gleb.must("POST", path, map[string]any{"mcc": "5814", "paid_with": "mir"}, nil, http.StatusOK)
		sees(gleb, "5814 mine mir, 5462 rest")
		sees(vera, "5462 main")
		age("gleb", 8)
		sees(vera, "5462 main, 5814 maybe mir")
		age("gleb", 31)
		sees(vera, "5814 cards mir, 5462 others")
		sees(gleb, "5814 cards mir, 5462 others")
		exec(`delete from "user" where username = 'gleb'`)
	})

	t.Run("daily limit", func(t *testing.T) {
		dina := newWallet(t, base, "dina")
		var wg sync.WaitGroup
		var saved, refused atomic.Int64
		paths := make([]string, 30)
		for i := range paths {
			id := uuid.NewString()
			exec(`insert into point_of_sale (id, name, mcc_code, type, origin) values ($1, $2, 5462, 'offline', 'mcc_codes')`, id, fmt.Sprintf("Киоск %d", i))
			paths[i] = "/api/v1/mcc/points-of-sale/" + id + "/codes"
		}
		body := map[string]any{"mcc": "5814", "paid_with": "mir"}
		for _, p := range paths {
			wg.Go(func() {
				switch status := dina.do("POST", p, body, nil); status {
				case http.StatusOK:
					saved.Add(1)
				case http.StatusTooManyRequests:
					refused.Add(1)
				default:
					t.Errorf("status %d", status)
				}
			})
		}
		wg.Wait()
		if saved.Load() != 20 || refused.Load() != 10 {
			t.Fatalf("%d saved and %d refused of a burst of 30, want 20 and 10", saved.Load(), refused.Load())
		}
		// A correction is not one more answer.
		for _, p := range paths {
			var got codesJSON
			dina.must("GET", p, nil, &got, http.StatusOK)
			if got.Mark != nil {
				dina.must("POST", p, map[string]any{"mcc": "5411", "paid_with": "mir"}, nil, http.StatusOK)
				break
			}
		}
		exec(`delete from "user" where username = 'dina'`)
	})

	t.Run("chain", func(t *testing.T) {
		var id int64
		if err := pool.QueryRow(ctx, `insert into chain (name, kind) values ('Яблоко', 'Красота') returning id`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		path := fmt.Sprintf("/api/v1/mcc/chains/%d/reports", id)
		var got codesJSON
		anna.must("POST", path, map[string]any{"mcc": "5977", "paid_with": "mir"}, nil, http.StatusUnprocessableEntity)
		anna.must("POST", path, map[string]any{"mcc": "5977", "paid_with": "mir", "place": "offline"}, nil, http.StatusOK)
		boris.must("POST", path, map[string]any{"mcc": "5977", "paid_with": "visa", "place": "offline"}, nil, http.StatusOK)
		boris.must("POST", path, map[string]any{"mcc": "5311", "paid_with": "visa", "place": "online"}, &got, http.StatusOK)
		if got.String() != "5977 offline mir+visa 2, 5311 online visa 1" || !got.Reports[0].Mine || got.Mark == nil {
			t.Fatalf("reports = %+v", got)
		}
	})

	t.Run("moderation", func(t *testing.T) {
		anna.must("GET", "/api/v1/moderation/marks", nil, nil, http.StatusForbidden)
		exec(`update "user" set role = 'moderator' where username = 'vera'`)
		resp, err := vera.http.Get(base + "/api/v1/moderation/marks")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || !strings.Contains(string(raw), "Пекарня Хлебник") {
			t.Fatalf("the list misses the точка: %s (%v)", raw, err)
		}
		var annaID string
		if err := pool.QueryRow(ctx, `select id::text from "user" where username = 'anna'`).Scan(&annaID); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), annaID) || strings.Contains(string(raw), "anna") {
			t.Fatalf("the list names the author: %s", raw)
		}
		mute := "/api/v1/moderation/marks/" + own.Mark.ID + "/mute-author"
		anna.must("DELETE", mute, nil, nil, http.StatusForbidden)
		boris.must("POST", mute, nil, nil, http.StatusForbidden)
		see(boris, "5462 main, 5814 maybe mir")
		vera.must("POST", mute, nil, nil, http.StatusNoContent)
		see(boris, "5462 main")
		see(anna, "5814 mine mir, 5462 rest")
		var list struct {
			Items []struct {
				Shop     string `json:"shop"`
				ByAuthor int64  `json:"by_author"`
			} `json:"items"`
		}
		vera.must("GET", "/api/v1/moderation/marks", nil, &list, http.StatusOK)
		for _, m := range list.Items {
			if m.ByAuthor < 1 || m.Shop == "Яблоко" && m.ByAuthor != 2 {
				t.Fatalf("after muting anna the list is %+v, want boris's two", list.Items)
			}
		}
		vera.must("DELETE", mute, nil, nil, http.StatusNoContent)
		vera.must("DELETE", mute, nil, nil, http.StatusNotFound)
		see(boris, "5462 main, 5814 maybe mir")

		hide := "/api/v1/moderation/marks/" + own.Mark.ID + "/hide"
		boris.must("POST", hide, nil, nil, http.StatusForbidden)
		vera.must("POST", hide, nil, nil, http.StatusNoContent)
		vera.must("POST", hide, nil, nil, http.StatusNotFound)
		see(boris, "5462 main")
	})

	t.Run("a deleted account takes its marks along", func(t *testing.T) {
		exec(`delete from mcc_mark where user_id <> (select id from "user" where username = 'boris')`)
		var userID uuid.UUID
		if err := pool.QueryRow(ctx, `insert into "user" (username, display_name, email, password_hash, created_at) values ('egor', 'Егор', 'egor@example.com', 'x', now() - interval '40 days') returning id`).Scan(&userID); err != nil {
			t.Fatal(err)
		}
		exec(`insert into mcc_mark (user_id, point_of_sale_id, mcc_code, paid_with, marked_on) values ($1, $2, 5814, 'mir', current_date)`, userID, point)
		see(vera, "5462 main, 5814 maybe mir")
		exec(`insert into mcc_mark_mute (user_id) values ($1)`, userID)
		exec(`delete from "user" where id = $1`, userID)
		see(vera, "5462 main")
	})
}
