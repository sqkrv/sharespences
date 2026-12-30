package mcc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sqkrv/sharespences/internal/db"
)

// ErrChainNotFound — no chain has this id.
var ErrChainNotFound = errors.New("сеть не найдена")

// Chain is one shop brand with its codes, the ones to expect first.
type Chain struct {
	db.ListChainsByIDRow
	Codes    []db.ListChainCodesRow
	BankRows []db.ListChainBankRowsRow
	// ExcludedBanks are the banks that pay nothing in this shop.
	ExcludedBanks []string
}

// Places lists where the codes differ by place, for the switch a client
// offers; empty when the place changes nothing. A code without a place holds
// everywhere, so next to a single placed code it needs the other side named:
// «онлайн 5641, иначе 5945» is a choice between онлайн and офлайн.
func (c Chain) Places() []string {
	var out []string
	anywhere := false
	for _, code := range c.Codes {
		switch {
		case !code.ShownFirst || code.PaymentMethod != "":
		case code.Place == "":
			anywhere = true
		case !slices.Contains(out, code.Place):
			out = append(out, code.Place)
		}
	}
	if len(out) == 1 {
		if !anywhere {
			return nil
		}
		if out[0] == "offline" {
			return append(out, "online")
		}
		return append([]string{"offline"}, out...)
	}
	return out
}

// ShopResult is one row of the shop search: a chain, or a point of no chain.
type ShopResult struct {
	Chain *Chain
	Point *db.ListPointsByIDRow
}

// SearchShops is SearchMerchants with one row per known chain.
func (s *Service) SearchShops(ctx context.Context, userID uuid.UUID, query, posType string, limit, offset int32) ([]ShopResult, int64, error) {
	if host := LinkHost(query); host != "" {
		if found, total, err := s.shopByHost(ctx, host); err != nil || total > 0 {
			return found, total, err
		}
		query = host // the points may still carry the address as their name
	}
	patterns := SearchPatterns(query)
	if len(patterns) == 0 {
		return nil, 0, nil
	}
	found, err := s.Q.SearchShops(ctx, db.SearchShopsParams{
		UserID: userID, Query: query, Site: siteStart(query), Head: patterns[0], Patterns: patterns,
		PosType: posType, MaxRows: limit, SkipRows: offset,
	})
	if err != nil || len(found) == 0 {
		return nil, 0, err
	}
	var chainIDs []int64
	var pointIDs []uuid.UUID
	for _, f := range found {
		if f.ChainID != 0 {
			chainIDs = append(chainIDs, f.ChainID)
		} else {
			pointIDs = append(pointIDs, f.PointID)
		}
	}
	chains, err := s.Chains(ctx, chainIDs)
	if err != nil {
		return nil, 0, err
	}
	points := map[uuid.UUID]*db.ListPointsByIDRow{}
	if len(pointIDs) > 0 {
		rows, err := s.Q.ListPointsByID(ctx, pointIDs)
		if err != nil {
			return nil, 0, err
		}
		for i := range rows {
			points[rows[i].ID] = &rows[i]
		}
	}
	out := make([]ShopResult, 0, len(found))
	for _, f := range found {
		r := ShopResult{Chain: chains[f.ChainID], Point: points[f.PointID]}
		// Deleted between the two reads.
		if r.Chain == nil && r.Point == nil {
			continue
		}
		out = append(out, r)
	}
	return out, found[0].TotalRows, nil
}

// shopByHost answers with the one chain whose site the host is, if any.
func (s *Service) shopByHost(ctx context.Context, host string) ([]ShopResult, int64, error) {
	id, err := s.Q.FindChainByHost(ctx, host)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	chain, err := s.Chain(ctx, id)
	if err != nil {
		return nil, 0, err
	}
	return []ShopResult{{Chain: &chain}}, 1, nil
}

// Chains returns the chains with these ids and their codes; an unknown id is
// absent.
func (s *Service) Chains(ctx context.Context, ids []int64) (map[int64]*Chain, error) {
	out := make(map[int64]*Chain, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.Q.ListChainsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ID] = &Chain{ListChainsByIDRow: r}
	}
	codes, err := s.Q.ListChainCodes(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, c := range codes {
		if chain := out[c.ChainID]; chain != nil {
			chain.Codes = append(chain.Codes, c)
		}
	}
	bankRows, err := s.Q.ListChainBankRows(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range bankRows {
		if chain := out[r.ChainID]; chain != nil {
			chain.BankRows = append(chain.BankRows, r)
		}
	}
	excluded, err := s.Q.ListChainExcludedBanks(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range excluded {
		if chain := out[r.ChainID]; chain != nil {
			chain.ExcludedBanks = append(chain.ExcludedBanks, r.BankName)
		}
	}
	return out, nil
}

// ChainsByCode returns the chains expected to charge under the code, the best
// evidenced first.
func (s *Service) ChainsByCode(ctx context.Context, code int16) ([]Chain, error) {
	ids, err := s.Q.ListChainIDsByCode(ctx, code)
	if err != nil {
		return nil, err
	}
	chains, err := s.Chains(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Chain, 0, len(ids))
	for _, id := range ids {
		if c := chains[id]; c != nil {
			out = append(out, *c)
		}
	}
	return out, nil
}

// Chain returns one chain with its codes.
func (s *Service) Chain(ctx context.Context, id int64) (Chain, error) {
	chains, err := s.Chains(ctx, []int64{id})
	if err != nil {
		return Chain{}, err
	}
	if chains[id] == nil {
		return Chain{}, ErrChainNotFound
	}
	return *chains[id], nil
}

// ChainLogo returns the chain's picture; ErrChainNotFound when it has none.
func (s *Service) ChainLogo(ctx context.Context, id int64) ([]byte, error) {
	image, err := s.Q.GetChainLogo(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrChainNotFound
	}
	return image, err
}

// A logo is drawn at 40 px; anything near this size is not one.
const maxLogoBytes = 64 << 10

// LogoType is the media type of a logo, empty for what may not be one. SVG is
// out on purpose: it can carry a script.
func LogoType(image []byte) string {
	switch t := http.DetectContentType(image); t {
	case "image/png", "image/jpeg", "image/webp":
		return t
	}
	return ""
}

// ChainPoints pages through one chain's places; an empty query lists them all.
func (s *Service) ChainPoints(ctx context.Context, id int64, query string, limit, offset int32) ([]db.ListChainPointsRow, int64, error) {
	rows, err := s.Q.ListChainPoints(ctx, db.ListChainPointsParams{
		ChainID: id, Patterns: SearchPatterns(query), MaxRows: limit, SkipRows: offset,
	})
	if err != nil || len(rows) == 0 {
		return nil, 0, err
	}
	return rows, rows[0].TotalRows, nil
}

// chainsFile is the format of `import-chains`.
type chainsFile struct {
	SchemaVersion int `json:"schema_version"`
	Chains        []struct {
		Name        string           `json:"name"`
		Kind        string           `json:"kind"`
		Confidence  *string          `json:"confidence"`
		Websites    []string         `json:"websites"` // hosts without www, the one to show first
		RecentCount int32            `json:"recent_count"`
		LastSeen    *string          `json:"last_seen"` // YYYY-MM-DD
		Spellings   []string         `json:"spellings"` // the name itself is always one
		Logo        []byte           `json:"logo"`      // base64; a square PNG, JPEG or WebP
		Codes       []chainsFileCode `json:"codes"`
		BankRows    []chainsFileRow  `json:"bank_rows"`
	} `json:"chains"`
}

// chainsFileRow is a shared catalog row a bank has for the chain by name.
type chainsFileRow struct {
	Bank    string  `json:"bank"`
	Title   string  `json:"title"`
	Limited bool    `json:"limited"`
	Note    *string `json:"note"`
}

type chainsFileCode struct {
	MCC           string  `json:"mcc"`
	ShownFirst    bool    `json:"shown_first"`
	Place         *string `json:"place"`
	PaymentSystem *string `json:"payment_system"`
	PaymentMethod *string `json:"payment_method"`
	Note          *string `json:"note"`
	RecentCount   int32   `json:"recent_count"`
}

// ImportChains makes the database's chains those of the file, in one
// transaction: known names keep their ids, absent ones are deleted, spellings
// and codes are replaced. Anything wrong with the file changes nothing.
func ImportChains(ctx context.Context, pool *pgxpool.Pool, data []byte, logf func(format string, args ...any)) error {
	var f chainsFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return fmt.Errorf("import chains: %w", err)
	}
	if f.SchemaVersion != 1 {
		return fmt.Errorf("import chains: schema_version %d, want 1", f.SchemaVersion)
	}
	// An empty list would delete every chain; that is a broken file, not a wish.
	if len(f.Chains) == 0 {
		return errors.New("import chains: the file has no chains")
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("import chains: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	names := make([]string, len(f.Chains))
	for i, c := range f.Chains {
		if slices.Contains(names[:i], c.Name) {
			return fmt.Errorf("import chains: %q is listed twice", c.Name)
		}
		names[i] = c.Name
	}
	gone, err := tx.Exec(ctx, `delete from chain where name <> all ($1)`, names)
	if err != nil {
		return fmt.Errorf("import chains: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from chain_spelling`); err != nil {
		return fmt.Errorf("import chains: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from chain_code`); err != nil {
		return fmt.Errorf("import chains: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from chain_logo`); err != nil {
		return fmt.Errorf("import chains: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from chain_bank_category`); err != nil {
		return fmt.Errorf("import chains: %w", err)
	}
	var unknownRows []string
	siteOf := map[string]string{}
	for _, c := range f.Chains {
		if !slices.ContainsFunc(c.Codes, func(code chainsFileCode) bool {
			return code.ShownFirst
		}) {
			return fmt.Errorf("import chains: %q has no code to show first", c.Name)
		}
		for _, site := range c.Websites {
			if LinkHost(site) != site {
				return fmt.Errorf("import chains: %q: website %q, want a bare host like «example.ru»", c.Name, site)
			}
			if other, ok := siteOf[site]; ok {
				return fmt.Errorf("import chains: website %q belongs to both %q and %q", site, other, c.Name)
			}
			siteOf[site] = c.Name
		}
		var lastSeen *time.Time
		if c.LastSeen != nil {
			d, err := time.Parse(time.DateOnly, *c.LastSeen)
			if err != nil {
				return fmt.Errorf("import chains: %q: %w", c.Name, err)
			}
			lastSeen = &d
		}
		var id int64
		if err := tx.QueryRow(ctx, `
			insert into chain (name, kind, confidence, recent_count, last_seen, websites)
			values ($1, $2, $3, $4, $5, coalesce($6::text[], '{}'))
			on conflict (name) do update set
				kind = excluded.kind, confidence = excluded.confidence,
				recent_count = excluded.recent_count, last_seen = excluded.last_seen,
				websites = excluded.websites, updated_at = now()
			returning id`, c.Name, c.Kind, c.Confidence, c.RecentCount, lastSeen, c.Websites).Scan(&id); err != nil {
			return fmt.Errorf("import chains: %q: %w", c.Name, err)
		}
		// Two chains claiming one spelling fail on the primary key: which of
		// them a point belongs to is a decision for the file.
		if _, err := tx.Exec(ctx, `
			insert into chain_spelling (spelling, chain_id)
			select distinct shop_name_key(s), $1::bigint from unnest($2::text[]) s`,
			id, append(slices.Clone(c.Spellings), c.Name)); err != nil {
			return fmt.Errorf("import chains: spellings of %q: %w", c.Name, err)
		}
		if len(c.Logo) > 0 {
			if LogoType(c.Logo) == "" || len(c.Logo) > maxLogoBytes {
				return fmt.Errorf("import chains: logo of %q: want a PNG, JPEG or WebP of at most %d bytes", c.Name, maxLogoBytes)
			}
			if _, err := tx.Exec(ctx, `insert into chain_logo (chain_id, image) values ($1, $2)`, id, c.Logo); err != nil {
				return fmt.Errorf("import chains: logo of %q: %w", c.Name, err)
			}
		}
		for i, code := range c.Codes {
			mcc, err := ParseCode(code.MCC)
			if err != nil {
				return fmt.Errorf("import chains: %q: %q: %w", c.Name, code.MCC, err)
			}
			if _, err := tx.Exec(ctx, `
				insert into chain_code (chain_id, position, mcc_code, shown_first, place, payment_system, payment_method, note, recent_count)
				values ($1, $2, $3, $4, $5, $6::text::payment_system, $7, $8, $9)`,
				id, i, mcc, code.ShownFirst, code.Place, code.PaymentSystem, code.PaymentMethod, code.Note, code.RecentCount); err != nil {
				return fmt.Errorf("import chains: %q, code %s: %w", c.Name, code.MCC, err)
			}
		}
		for _, row := range c.BankRows {
			tag, err := tx.Exec(ctx, `
				insert into chain_bank_category (chain_id, bank_category_id, limited, note)
				select $1, bc.id, $4, $5
				from bank_category bc join bank b on b.id = bc.bank_id
				where b.name = $2 and bc.title = $3 and bc.created_by is null`,
				id, row.Bank, row.Title, row.Limited, row.Note)
			if err != nil {
				return fmt.Errorf("import chains: %q, %s «%s»: %w", c.Name, row.Bank, row.Title, err)
			}
			// The file can be newer than the catalog; a row it does not have
			// yet costs that one link and not the import.
			if tag.RowsAffected() == 0 {
				unknownRows = append(unknownRows, row.Bank+" «"+row.Title+"»")
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("import chains: commit: %w", err)
	}
	if logf != nil {
		logf("chains: %d in the file, %d deleted", len(f.Chains), gone.RowsAffected())
		if len(unknownRows) > 0 {
			logf("chains: no such rows in the banks' catalogs, left out: %s", strings.Join(unknownRows, ", "))
		}
	}
	return nil
}
