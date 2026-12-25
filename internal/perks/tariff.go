package perks

// Perk tariffs (the `perk-tariffs-import` subcommand): what a bank allows on
// each of its service levels, read from a local JSON file. The data stays out
// of the repo and enters each deployment at run time, like the merchant base.
//
//	{"banks": [{
//	    "bank": "Банк", "as_of": "2026-01-01", "source": "https://…",
//	    "month_shared": false,
//	    "tariffs": [{"level": "Премиум", "condition": "Остатки от 1 млн ₽",
//	                 "name": "Такси", "month_limit": 1, "year_limit": 10}]
//	}]}
//
// `as_of` and `source` are for whoever keeps the file; they are required there
// and are not stored. `month_shared` says that the bank gives one monthly count
// for all its perks together. A bank in the file has all its rows replaced, a bank
// missing from it is left alone.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sqkrv/sharespences/internal/db"
)

// Tariff is one row: a perk on one service level.
type Tariff struct {
	Level      string  `json:"level"`
	Condition  *string `json:"condition"`
	Name       string  `json:"name"`
	MonthLimit *int    `json:"month_limit"`
	MonthDay   int     `json:"month_start_day"`
	YearLimit  *int    `json:"year_limit"`
	YearMonth  int     `json:"year_start_month"`
	YearDay    int     `json:"year_start_day"`
	Note       *string `json:"note"`
}

// BankTariffs is one bank's part of the file.
type BankTariffs struct {
	Bank   string `json:"bank"`
	AsOf   string `json:"as_of"`
	Source string `json:"source"`
	// MonthShared: the monthly count is one for all perks of a client.
	MonthShared bool     `json:"month_shared"`
	Tariffs     []Tariff `json:"tariffs"`
}

func (t Tariff) schedule() Schedule {
	return Schedule{
		MonthLimit: t.MonthLimit, MonthDay: t.MonthDay,
		YearLimit: t.YearLimit, YearMonth: time.Month(t.YearMonth), YearDay: t.YearDay,
	}
}

// ParseTariffs reads and checks a whole file. One bad row rejects all of it: a
// wrong limit does more harm than a missing one.
func ParseTariffs(data []byte) ([]BankTariffs, error) {
	var file struct {
		Banks []BankTariffs `json:"banks"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	// A misspelled "year_limit" would otherwise load as «no yearly limit».
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return nil, err
	}
	if len(file.Banks) == 0 {
		return nil, errors.New("no banks in the file")
	}
	seenBank := map[string]bool{}
	for i := range file.Banks {
		b := &file.Banks[i]
		if b.Bank == "" || seenBank[b.Bank] {
			return nil, fmt.Errorf("bank %d: name %q is empty or repeated", i+1, b.Bank)
		}
		seenBank[b.Bank] = true
		if _, err := time.Parse(dateFmt, b.AsOf); err != nil || b.Source == "" {
			return nil, fmt.Errorf("%s: as_of (YYYY-MM-DD) and source are required", b.Bank)
		}
		seenRow := map[string]bool{}
		for j := range b.Tariffs {
			t := &b.Tariffs[j]
			t.Level, t.Name = strings.TrimSpace(t.Level), NormalizeName(t.Name)
			for _, d := range []*int{&t.MonthDay, &t.YearMonth, &t.YearDay} {
				if *d == 0 {
					*d = 1
				}
			}
			key := fmt.Sprintf("%s|%s|%s", t.Level, deref(t.Condition), t.Name)
			err := firstErr(ValidatePerk(t.Name, "раз"), ValidateSchedule(t.schedule()))
			switch {
			case err != nil:
			case t.Level == "":
				err = errors.New("level is required")
			case t.MonthLimit == nil && t.YearLimit == nil:
				err = ErrLimitRequired
			case seenRow[key]:
				err = errors.New("repeated row")
			}
			if err != nil {
				return nil, fmt.Errorf("%s, row %d (%s): %w", b.Bank, j+1, t.Name, err)
			}
			seenRow[key] = true
		}
	}
	return file.Banks, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ImportTariffs replaces the rows of every bank in the file, in one
// transaction. A dry run does the same work and rolls it back.
func ImportTariffs(ctx context.Context, pool *pgxpool.Pool, data []byte, dryRun bool, logf func(format string, args ...any)) error {
	banks, err := ParseTariffs(data)
	if err != nil {
		return err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	for _, b := range banks {
		var bankID int32
		err := tx.QueryRow(ctx, `select id from bank where name = $1`, b.Bank).Scan(&bankID)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("unknown bank %q", b.Bank)
		}
		if err != nil {
			return err
		}
		removed, err := q.DeletePerkTariffs(ctx, bankID)
		if err != nil {
			return err
		}
		for _, t := range b.Tariffs {
			if err := q.CreatePerkTariff(ctx, db.CreatePerkTariffParams{
				BankID: bankID, Level: t.Level, Condition: t.Condition, Name: t.Name,
				MonthLimit: toInt32(t.MonthLimit), MonthStartDay: int32(t.MonthDay),
				YearLimit: toInt32(t.YearLimit), YearStartMonth: int32(t.YearMonth), YearStartDay: int32(t.YearDay),
				Note: t.Note, MonthShared: b.MonthShared,
			}); err != nil {
				return fmt.Errorf("%s, %s: %w", b.Bank, t.Name, err)
			}
		}
		logf("%s (as of %s): %d rows, replacing %d", b.Bank, b.AsOf, len(b.Tariffs), removed)
	}
	if dryRun {
		logf("dry run: nothing written")
		return nil
	}
	return tx.Commit(ctx)
}
