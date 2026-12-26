// R-001. Run against an isolated, idle FT-004 database with AGENT_LEDGER_TEST_DSN.
// Only temporary objects are created. Results contain aggregates, never source text.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const baseline = `
SELECT ord, session_id::text, hits, hit_seq, snippet
FROM ledger_api.find_sessions(content => $1, contains => $2, lim => $3, off => $4)
ORDER BY ord`

// Order sessions before the correlated aggregate so LIMIT can stop the loop.
// Do not apply LIMIT to the sessions until empty matches have been discarded.
const early = `
WITH page AS MATERIALIZED (
  SELECT s.id, s.last_event_at, s.agent, s.native_id, h.hits, h.hit_seq
  FROM (SELECT id, last_event_at, agent, native_id FROM ledger.sessions
        ORDER BY last_event_at DESC NULLS LAST, agent, native_id OFFSET 0) s
  CROSS JOIN LATERAL (
    SELECT count(DISTINCT d.seq) AS hits, max(d.seq) AS hit_seq
    FROM %s d
    WHERE d.session_id = s.id AND %s
    HAVING count(*) > 0
  ) h
  ORDER BY s.last_event_at DESC NULLS LAST, s.agent, s.native_id LIMIT $2 OFFSET $3
)
SELECT (row_number() OVER w + $3)::int, id::text, hits, hit_seq,
       ledger_api.excerpt(ledger.step_doc(id, hit_seq), $1)
FROM page WINDOW w AS (ORDER BY last_event_at DESC NULLS LAST, agent, native_id)
ORDER BY 1`

const grouped = `
WITH hits AS (
  SELECT session_id, count(DISTINCT seq) AS hits, max(seq) AS hit_seq
  FROM %s WHERE %s GROUP BY session_id
), page AS MATERIALIZED (
  SELECT row_number() OVER (ORDER BY s.last_event_at DESC NULLS LAST, s.agent, s.native_id)::int AS ord,
         s.id, h.hits, h.hit_seq
  FROM ledger.sessions s JOIN hits h ON s.id = h.session_id
  ORDER BY 1 LIMIT $2 OFFSET $3
)
SELECT ord, id::text, hits, hit_seq, %s FROM page ORDER BY ord`

const setup = `
CREATE TEMP TABLE r001 AS SELECT session_id, seq, doc, lower(doc) AS folded FROM ledger.event_docs;
CREATE INDEX r001_plain ON r001 USING gin(doc gin_trgm_ops);
CREATE INDEX r001_expr ON r001 USING gin(lower(doc) gin_trgm_ops);
CREATE INDEX r001_folded ON r001 USING gin(folded gin_trgm_ops);
ANALYZE r001;`

// The follow-up uses only a folded copy with the same two access paths
// (per-session lookup and global trigram lookup) as the live documents.
const combinedSetup = `
CREATE TEMP TABLE r001 AS SELECT session_id, seq, part, lower(doc) AS folded FROM ledger.event_docs;
CREATE UNIQUE INDEX r001_key ON r001(session_id, seq, part);
CREATE INDEX r001_folded ON r001 USING gin(folded gin_trgm_ops);
ANALYZE r001;`

type query struct {
	label, needle string
	offset        int
}
type hit struct {
	Ord     int
	ID      string
	Hits    int64
	Seq     int
	Snippet *string
}

func read(ctx context.Context, c *pgx.Conn, sql string, args ...any) ([]hit, error) {
	rows, err := c.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[hit])
}

func statement(q query, variant string) (string, []any) {
	const excerpt = `ledger_api.excerpt(ledger.step_doc(id, hit_seq), $1)`
	var sql string
	switch variant {
	case "v3":
		content, substring := "", q.needle
		if strings.HasPrefix(q.label, "fts") {
			content, substring = q.needle, ""
		}
		return baseline, []any{content, substring, 20, q.offset}
	case "early":
		sql = fmt.Sprintf(early, "ledger.event_docs", `d.doc ILIKE '%' || ledger_api.like_escape($1) || '%'`)
	case "combined":
		sql = fmt.Sprintf(early, "pg_temp.r001", `d.folded LIKE '%' || ledger_api.like_escape(lower($1)) || '%'`)
	case "plain":
		sql = fmt.Sprintf(grouped, "pg_temp.r001", `doc ILIKE '%' || ledger_api.like_escape($1) || '%'`, excerpt)
	case "expr":
		sql = fmt.Sprintf(grouped, "pg_temp.r001", `lower(doc) LIKE '%' || ledger_api.like_escape(lower($1)) || '%'`, excerpt)
	case "folded":
		sql = fmt.Sprintf(grouped, "pg_temp.r001", `folded LIKE '%' || ledger_api.like_escape(lower($1)) || '%'`, excerpt)
	case "keys", "one", "four":
		sql = fmt.Sprintf(grouped, "ledger.event_docs", `tsv @@ websearch_to_tsquery('russian',$1)`, "NULL::text")
	}
	return sql, []any{q.needle, 20, q.offset}
}

// Capture access paths without recording query parameters or plan details.
func indexes(ctx context.Context, c *pgx.Conn, q query, variant string) (string, error) {
	sql, args := statement(q, variant)
	rows, err := c.Query(ctx, "EXPLAIN (COSTS OFF) "+sql, args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var used []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return "", err
		}
		for _, name := range []string{"event_docs_pkey", "event_docs_trgm", "r001_key", "r001_plain", "r001_expr", "r001_folded"} {
			if strings.Contains(line, name) {
				used = append(used, name)
			}
		}
	}
	if len(used) == 0 {
		return "none", rows.Err()
	}
	return strings.Join(used, "+"), rows.Err()
}

func run(ctx context.Context, conns []*pgx.Conn, q query, variant string) ([]hit, error) {
	// An exploratory guard, including the cost of EXPLAIN in the timing.
	// Repeating a global trigram lookup for every session can be very slow.
	if variant == "combined" {
		idx, err := indexes(ctx, conns[0], q, variant)
		if err != nil {
			return nil, err
		}
		if !strings.Contains(idx, "r001_key") || !strings.Contains(idx, "r001_folded") {
			variant = "folded"
		}
	}
	sql, args := statement(q, variant)
	page, err := read(ctx, conns[0], sql, args...)
	if err != nil || (variant != "four" && variant != "one") {
		return page, err
	}

	if variant == "one" {
		conns = conns[:1]
	}
	// Each connection processes its own batch. The corpus is fixed for the run.
	var wg sync.WaitGroup
	errs := make([]error, len(conns))
	for i, c := range conns {
		if i >= len(page) {
			break
		}
		wg.Go(func() {
			b := &pgx.Batch{}
			for j := i; j < len(page); j += len(conns) {
				b.Queue(`SELECT ledger_api.content_snippet($1::text::uuid,$2,$3)`, page[j].ID, page[j].Seq, q.needle)
			}
			res := c.SendBatch(ctx, b)
			for j := i; j < len(page); j += len(conns) {
				if err := res.QueryRow().Scan(&page[j].Snippet); err != nil {
					errs[i] = err
					_ = res.Close()
					return
				}
			}
			errs[i] = res.Close()
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return page, nil
}

func experiment(ctx context.Context, conns []*pgx.Conn, combined bool) error {
	c := conns[0]
	prepare := setup
	if combined {
		prepare = combinedSetup
	}
	if _, err := c.Exec(ctx, prepare); err != nil {
		return err
	}
	var n, plain, expr, folded, extra int64
	if err := c.QueryRow(ctx, `SELECT count(*),coalesce(pg_relation_size(to_regclass('pg_temp.r001_plain')),0),
	        coalesce(pg_relation_size(to_regclass('pg_temp.r001_expr')),0),pg_relation_size('r001_folded'),sum(pg_column_size(folded)) FROM pg_temp.r001`).Scan(&n, &plain, &expr, &folded, &extra); err != nil {
		return err
	}
	fmt.Printf("parts=%d plain_index=%d expr_index=%d folded_index=%d folded_column=%d\n", n, plain, expr, folded, extra)
	if n == 0 {
		return fmt.Errorf("empty corpus")
	}
	queries := []query{
		{"common", "error", 0}, {"three", "лог", 0}, {"medium", "авторизац", 0},
		{"punct", "go test ./", 0}, {"rare", "connection refused", 0}, {"absent", "r001-absent-664f2d", 0},
		{"page2", "ERROR", 20},
		{"fts-phrase1", `"connection refused"`, 0}, {"fts-phrase2", `"go test"`, 0},
		{"fts-words", "connection refused", 0}, {"fts-ru", "миграция", 0}, {"fts-page2", "миграция", 20},
	}
	for _, q := range queries {
		modes := []string{"v3", "early", "plain", "expr", "folded"}
		if strings.HasPrefix(q.label, "fts") {
			modes = []string{"v3", "keys", "one", "four"}
		}
		if combined {
			if strings.HasPrefix(q.label, "fts") {
				continue
			}
			modes = []string{"v3", "folded", "combined"}
		}
		var ref []hit
		times := map[string][]float64{}
		const repeats = 5
		for round := 0; round <= repeats; round++ {
			for j := range modes {
				name := modes[(round+j)%len(modes)]
				start := time.Now()
				rows, err := run(ctx, conns, q, name)
				ms := float64(time.Since(start).Microseconds()) / 1000
				if err != nil {
					return fmt.Errorf("%s %s: %w", q.label, name, err)
				}
				if round == 0 && j == 0 {
					ref = rows
				}
				want := ref
				if name == "keys" {
					want = append([]hit{}, ref...)
					for k := range want {
						want[k].Snippet = nil
					}
				}
				if !reflect.DeepEqual(rows, want) {
					return fmt.Errorf("result mismatch: %s %s", q.label, name)
				}
				if round > 0 {
					times[name] = append(times[name], ms)
				}
			}
		}
		fmt.Printf("%s rows=%d", q.label, len(ref))
		for _, m := range modes {
			t := times[m]
			sort.Float64s(t)
			fmt.Printf(" %s=%.2f[%.2f,%.2f]", m, t[repeats/2], t[0], t[repeats-1])
		}
		fmt.Println()
		if !strings.HasPrefix(q.label, "fts") {
			fmt.Print("indexes")
			for _, m := range modes[1:] {
				idx, err := indexes(ctx, c, q, m)
				if err != nil {
					return err
				}
				fmt.Printf(" %s=%s", m, idx)
			}
			fmt.Println()
		}
	}
	return nil
}

func failure(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return "SQLSTATE " + pgErr.Code
	}
	if strings.HasPrefix(err.Error(), "result mismatch:") {
		return err.Error()
	}
	return "check the database and schema"
}

func main() {
	combined := flag.Bool("combined", false, "run the folded/early-stop follow-up")
	flag.Parse()
	dsn := os.Getenv("AGENT_LEDGER_TEST_DSN")
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "AGENT_LEDGER_TEST_DSN is required")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid DSN")
		os.Exit(2)
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
	conns := make([]*pgx.Conn, 4)
	for i := range conns {
		conns[i], err = pgx.ConnectConfig(ctx, cfg.Copy())
		if err != nil {
			fmt.Fprintln(os.Stderr, "connection failed")
			os.Exit(1)
		}
	}
	err = experiment(ctx, conns, *combined)
	for _, c := range conns {
		_ = c.Close(context.Background())
	}
	if err != nil {
		// Database errors can contain source text. Never print those details.
		fmt.Fprintln(os.Stderr, "benchmark failed", failure(err))
		os.Exit(1)
	}
}
