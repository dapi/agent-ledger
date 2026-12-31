package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/dapi/agent-ledger/internal/store"
)

// These tests need a disposable database: AGENT_LEDGER_TEST_DSN. They drop
// and recreate the ledger schemas.
func testDSN(t *testing.T) string {
	dsn := os.Getenv("AGENT_LEDGER_TEST_DSN")
	if dsn == "" {
		t.Skip("AGENT_LEDGER_TEST_DSN is not set")
	}
	return dsn
}

const fixture = "../adapters/codex/testdata/rollout-2026-01-02T03-04-05-11111111-2222-3333-4444-555555555555.jsonl"

type env struct {
	t      *testing.T
	dsn    string
	root   string
	config string
	s      *store.Store
}

func setup(t *testing.T) *env {
	dsn := testDSN(t)
	ctx := context.Background()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if _, err := s.Pool.Exec(ctx, `DROP SCHEMA IF EXISTS ledger_api CASCADE; DROP SCHEMA IF EXISTS ledger CASCADE`); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", dir)
	for _, key := range []string{"CLAUDE_CONFIG_DIR", "PI_CODING_AGENT_DIR", "KIMI_SHARE_DIR", "KIMI_CODE_HOME", "CODEX_HOME", "AGENT_LEDGER_HOST"} {
		t.Setenv(key, "")
	}
	root := filepath.Join(dir, "sessions")
	os.MkdirAll(filepath.Join(root, "2026", "01", "02"), 0o700)
	cfg := filepath.Join(dir, "config.toml")
	os.WriteFile(cfg, []byte(fmt.Sprintf("host = \"test-host\"\n[agents.codex]\nroots = [%q]\n", root)), 0o600)
	return &env{t: t, dsn: dsn, root: root, config: cfg, s: s}
}

func (e *env) run(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	full := append([]string{"--config", e.config, "--dsn", e.dsn}, args...)
	code := Run(context.Background(), full, &out, &errb)
	return code, out.String(), errb.String()
}

func (e *env) mustJSON(v any, args ...string) {
	e.t.Helper()
	code, out, errs := e.run(append([]string{"--json"}, args...)...)
	if code != ExitOK {
		e.t.Fatalf("%v: exit %d\n%s\n%s", args, code, out, errs)
	}
	if err := json.Unmarshal([]byte(out), v); err != nil {
		e.t.Fatalf("%v: %v\n%s", args, err, out)
	}
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.s.Pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// writeSessions puts a plain copy of the fixture and a zstd copy with another
// session id into the root.
func (e *env) writeSessions() (plain, zst string) {
	data, err := os.ReadFile(fixture)
	if err != nil {
		e.t.Fatal(err)
	}
	day := filepath.Join(e.root, "2026", "01", "02")
	plain = filepath.Join(day, filepath.Base(fixture))
	os.WriteFile(plain, data, 0o600)
	other := bytes.ReplaceAll(data, []byte("11111111-2222-3333-4444-555555555555"), []byte("99999999-2222-3333-4444-555555555555"))
	var buf bytes.Buffer
	enc, _ := zstd.NewWriter(&buf)
	enc.Write(other)
	enc.Close()
	zst = filepath.Join(day, "rollout-2026-01-02T03-04-05-99999999-2222-3333-4444-555555555555.jsonl.zst")
	os.WriteFile(zst, buf.Bytes(), 0o600)
	return plain, zst
}

type scanOut struct {
	Files []struct {
		Path  string `json:"path"`
		State string `json:"state"`
	} `json:"files"`
}

func (e *env) states() map[string]string {
	var s scanOut
	e.mustJSON(&s, "scan")
	m := map[string]string{}
	for _, f := range s.Files {
		m[filepath.Base(f.Path)] = f.State
	}
	return m
}

type syncOut struct {
	Stats map[string]int64 `json:"stats"`
}

func TestEndToEnd(t *testing.T) {
	store.ChunkSize = 256 // force several chunks per file
	t.Cleanup(func() { store.ChunkSize = 16 << 20 })
	e := setup(t)

	// REQ-01: migrate is idempotent.
	var m1, m2 map[string][]int
	e.mustJSON(&m1, "migrate")
	e.mustJSON(&m2, "migrate")
	if len(m1["applied"]) == 0 || len(m2["applied"]) != 0 {
		t.Fatalf("migrate: first %v, second %v", m1, m2)
	}

	plain, zst := e.writeSessions()

	// REQ-05: scan reports new files.
	for name, st := range e.states() {
		if st != "new" {
			t.Fatalf("%s: state %s, want new", name, st)
		}
	}

	// REQ-03: sync stores bytes, snapshots, sessions and events.
	var s1 syncOut
	e.mustJSON(&s1, "sync")
	if s1.Stats["stored"] != 2 || s1.Stats["events"] != 32 || s1.Stats["failed"] != 0 {
		t.Fatalf("first sync: %v", s1.Stats)
	}
	for _, p := range []string{plain, zst} {
		data, _ := os.ReadFile(p)
		sum := sha256.Sum256(data)
		var got bytes.Buffer
		if err := e.s.ReadBlob(context.Background(), sum[:], &got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Bytes(), data) {
			t.Fatalf("%s: stored bytes differ", p)
		}
		if e.count(`SELECT chunk_count FROM ledger.blobs WHERE sha256 = $1`, sum[:]) < 2 {
			t.Fatalf("%s: expected several chunks", p)
		}
	}
	if n := e.count(`SELECT count(*) FROM ledger.sessions WHERE title = 'Почини тест миграции' AND git_branch = 'main' AND total_tokens = 120 AND tool_calls_error = 1`); n != 2 {
		t.Fatalf("sessions with parsed metadata = %d", n)
	}
	if n := e.count(`SELECT count(*) FROM ledger.file_snapshots WHERE btime IS NOT NULL OR ctime IS NOT NULL`); n != 2 {
		t.Fatalf("snapshots with file dates = %d", n)
	}
	if n := e.count(`SELECT count(*) FROM ledger_api.sessions WHERE host = 'test-host' AND engine = 'codex' AND array_length(source_paths, 1) = 1 AND local_state = 'present'`); n != 2 {
		t.Fatalf("ledger_api.sessions rows = %d", n)
	}
	// REQ-06: unclassified and non-JSON records are kept.
	if n := e.count(`SELECT count(*) FROM ledger_api.session_log WHERE line = 'not a json line'`); n != 2 {
		t.Fatalf("non-JSON lines in session_log = %d", n)
	}
	if n := e.count(`SELECT count(*) FROM ledger_api.timeline WHERE kind = 'meta'`); n != 6 {
		t.Fatalf("meta events = %d", n)
	}

	// REQ-04: a second sync changes nothing.
	snapshots := e.count(`SELECT count(*) FROM ledger.file_snapshots`)
	var s2 syncOut
	e.mustJSON(&s2, "sync")
	if s2.Stats["stored"] != 0 || s2.Stats["refreshed"] != 0 {
		t.Fatalf("second sync: %v", s2.Stats)
	}
	for name, st := range e.states() {
		if st != "stored" {
			t.Fatalf("%s: state %s, want stored", name, st)
		}
	}
	if got := e.count(`SELECT count(*) FROM ledger.file_snapshots`); got != snapshots {
		t.Fatalf("snapshots %d -> %d", snapshots, got)
	}

	// Touch without content change: refreshed, no new snapshot.
	later := time.Now().Add(time.Minute)
	os.Chtimes(plain, later, later)
	if st := e.states()[filepath.Base(plain)]; st != "changed" {
		t.Fatalf("after touch: %s", st)
	}
	var s3 syncOut
	e.mustJSON(&s3, "sync")
	if s3.Stats["refreshed"] != 1 || s3.Stats["stored"] != 0 {
		t.Fatalf("sync after touch: %v", s3.Stats)
	}
	if got := e.count(`SELECT count(*) FROM ledger.file_snapshots`); got != snapshots {
		t.Fatalf("touch created a snapshot")
	}

	// Appended session: new snapshot, events replaced, not duplicated.
	f, _ := os.OpenFile(plain, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"timestamp":"2026-01-02T03:05:00.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"ещё"}]}}` + "\n")
	f.Close()
	var s4 syncOut
	e.mustJSON(&s4, "sync")
	if s4.Stats["stored"] != 1 {
		t.Fatalf("sync after append: %v", s4.Stats)
	}
	if n := e.count(`SELECT count(*) FROM ledger.events e JOIN ledger.sessions s ON s.id = e.session_id WHERE s.native_id = '11111111-2222-3333-4444-555555555555'`); n != 17 {
		t.Fatalf("events after append = %d", n)
	}
	if n := e.count(`SELECT count(*) FROM ledger.file_snapshots`); n != snapshots+1 {
		t.Fatalf("snapshots after append = %d", n)
	}

	// status
	var st []store.StatusRow
	e.mustJSON(&st, "status")
	if len(st) != 1 || st[0].Sessions != 2 || st[0].Files != 2 || st[0].Host != "test-host" {
		t.Fatalf("status: %+v", st)
	}

	// Runs are recorded.
	if n := e.count(`SELECT count(*) FROM ledger.ingest_runs WHERE finished_at IS NOT NULL`); n != 4 {
		t.Fatalf("ingest runs = %d", n)
	}
}

func TestSyncSkipsOldFilesWithSince(t *testing.T) {
	e := setup(t)
	e.mustJSON(&map[string]any{}, "migrate")
	plain, zst := e.writeSessions()
	old := time.Now().AddDate(0, -2, 0)
	os.Chtimes(zst, old, old)
	var s syncOut
	e.mustJSON(&s, "sync", "--since", "1mo")
	if s.Stats["stored"] != 1 {
		t.Fatalf("since: %v (plain %s)", s.Stats, plain)
	}
}

func TestUsageErrors(t *testing.T) {
	var out, errb bytes.Buffer
	if code := Run(context.Background(), []string{"nope"}, &out, &errb); code != ExitUsage {
		t.Fatalf("unknown command exit %d", code)
	}
	if code := Run(context.Background(), []string{"scan", "--agent", "nope", "--dsn", "postgres://x"}, &out, &errb); code != ExitUsage {
		t.Fatalf("unknown agent exit %d: %s", code, errb.String())
	}
	if !strings.Contains(errb.String(), "unknown agent") {
		t.Fatalf("stderr: %s", errb.String())
	}
}

func TestCutoff(t *testing.T) {
	now := time.Date(2026, 3, 31, 12, 0, 0, 0, time.UTC)
	cases := map[string]time.Time{
		"1mo": time.Date(2026, 2, 28, 12, 0, 0, 0, time.UTC),
		"7d":  time.Date(2026, 3, 24, 12, 0, 0, 0, time.UTC),
		"24h": time.Date(2026, 3, 30, 12, 0, 0, 0, time.UTC),
		"1y":  time.Date(2025, 3, 31, 12, 0, 0, 0, time.UTC),
	}
	for in, want := range cases {
		got, err := Cutoff(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("%s: got %v %v, want %v", in, got, err, want)
		}
	}
	if _, err := Cutoff("soon", now); err == nil {
		t.Error("expected error")
	}
}

type hit struct {
	NativeID string  `json:"native_id"`
	Hits     *int64  `json:"hits"`
	HitIndex *int    `json:"hit_index"`
	Snippet  *string `json:"snippet"`
}

func (e *env) search(args ...string) []hit {
	e.t.Helper()
	var hits []hit
	e.mustJSON(&hits, append([]string{"search"}, args...)...)
	return hits
}

func ids(hits []hit) string {
	var s []string
	for _, h := range hits {
		s = append(s, h.NativeID[:8])
	}
	return strings.Join(s, ",")
}

func TestSearch(t *testing.T) {
	e := setup(t)
	e.writeSessions()
	// A third session with noise that must stay out of content search and a
	// tool output longer than the preview.
	long := strings.Repeat("я", store.PreviewRunes+904)
	lines := []string{
		`{"timestamp":"2026-01-03T00:00:00.000Z","type":"session_meta","payload":{"id":"77777777-2222-3333-4444-555555555555","cwd":"/work/other"}}`,
		`{"timestamp":"2026-01-03T00:00:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Разбери логи деплоя"},{"type":"input_image","image_url":"data:image/png;base64,UVVKRFJFVkdSMGc9"}]}}`,
		`{"timestamp":"2026-01-03T00:00:02.000Z","type":"response_item","payload":{"type":"reasoning","summary":[],"encrypted_content":"cipherblobtoken"}}`,
		`{"timestamp":"2026-01-03T00:00:03.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c9","output":"` + long + ` tailmarker"}}`,
		`{"timestamp":"2026-01-03T00:00:04.000Z","type":"world_state","payload":{"note":"metaonlyword"}}`,
	}
	day := filepath.Join(e.root, "2026", "01", "03")
	os.MkdirAll(day, 0o700)
	os.WriteFile(filepath.Join(day, "rollout-2026-01-03T00-00-00-77777777-2222-3333-4444-555555555555.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	e.run("migrate")
	if code, out, errs := e.run("sync"); code != ExitOK {
		t.Fatalf("sync: %d\n%s\n%s", code, out, errs)
	}

	// The preview is cut; the full text stays in raw.
	if n := e.count(`SELECT count(*) FROM ledger.events WHERE kind = 'tool_output' AND length(preview) = $1
		AND text_size = octet_length(raw->'payload'->>'output') AND raw::text LIKE '%tailmarker%'`, store.PreviewRunes); n != 1 {
		t.Fatalf("cut previews = %d", n)
	}

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"metadata, newest first", []string{"ПОЧИНИ"}, "11111111,99999999"},
		{"metadata by id", []string{"99999999"}, "99999999"},
		{"metadata by path", []string{"2026-01-03t00"}, "77777777"},
		{"no query lists all", nil, "77777777,11111111,99999999"},
		{"agent filter", []string{"--agent", "nope"}, ""},
		{"host filter", []string{"--host", "other-host"}, ""},
		{"host filter match", []string{"--host", "test-host", "--limit", "1"}, "77777777"},
		{"project filter", []string{"--project", "OTHER"}, "77777777"},
		{"errors only", []string{"--errors-only"}, "11111111,99999999"},
		{"offset", []string{"--offset", "2"}, "99999999"},
		{"text with morphology", []string{"--text", "миграция"}, "11111111,99999999"},
		{"text in tool output", []string{"--text", "FAIL"}, "11111111,99999999"},
		{"text in tool arguments", []string{"--text", `"go test"`}, "11111111,99999999"},
		{"text and metadata", []string{"99999999", "--text", "миграция"}, "99999999"},
		{"text excludes word", []string{"--text", "логи -деплоя"}, ""},
		{"text or", []string{"--text", "логи or миграция"}, "77777777,11111111,99999999"},
		{"encrypted content is not indexed", []string{"--text", "cipherblobtoken"}, ""},
		{"inline images are not indexed", []string{"--substring", "UVVKRFJFVkdSMGc9"}, ""},
		{"meta records are not searched", []string{"--text", "metaonlyword"}, ""},
		{"substring", []string{"--substring", "GO TEST ./"}, "11111111,99999999"},
		{"substring escapes like", []string{"--substring", "go_test"}, ""},
		{"substring after the preview", []string{"--substring", "tailmarker"}, "77777777"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ids(e.search(c.args...)); got != c.want {
				t.Fatalf("search %q = %q, want %q", c.args, got, c.want)
			}
		})
	}

	hits := e.search("--text", "миграция", "--agent", "codex")
	if len(hits) != 2 || hits[0].Hits == nil || *hits[0].Hits != 1 || hits[0].Snippet == nil || !strings.Contains(*hits[0].Snippet, "«миграции»") {
		t.Fatalf("hit details: %+v", hits)
	}
	if hits := e.search("--substring", "tailmarker"); hits[0].Snippet == nil || !strings.Contains(*hits[0].Snippet, "я tailmarker") {
		t.Fatalf("substring snippet: %+v", hits)
	}
	if hits := e.search("ПОЧИНИ"); hits[0].Hits != nil || hits[0].Snippet != nil {
		t.Fatalf("metadata search has content fields: %+v", hits[0])
	}

	// Text output and usage errors.
	code, out, _ := e.run("search", "--text", "миграция")
	if code != ExitOK || !strings.Contains(out, "HITS") || !strings.Contains(out, "Почини тест миграции") || !strings.Contains(out, "«миграции»") {
		t.Fatalf("text output %d:\n%s", code, out)
	}
	if code, _, _ := e.run("search", "a", "b"); code != ExitUsage {
		t.Fatalf("two queries: exit %d", code)
	}
	if code, _, _ := e.run("search", "--limit", "0"); code != ExitUsage {
		t.Fatalf("zero limit: exit %d", code)
	}
}

// writeSession writes a synthetic Codex session with the given records
// after its session_meta.
func (e *env) writeSession(id string, records ...string) {
	e.t.Helper()
	lines := append([]string{`{"timestamp":"2026-01-04T00:00:00.000Z","type":"session_meta","payload":{"id":"` + id + `","cwd":"/work/long"}}`}, records...)
	day := filepath.Join(e.root, "2026", "01", "04")
	os.MkdirAll(day, 0o700)
	if err := os.WriteFile(filepath.Join(day, "rollout-2026-01-04T00-00-00-"+id+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

func output(seq int, text string) string {
	return fmt.Sprintf(`{"timestamp":"2026-01-04T00:00:%02d.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c%d","output":%q}}`, seq, seq, text)
}

// FT-005: matching ignores case, but preserves literal LIKE characters and
// the original spelling in the excerpt.
func TestSearchFoldedSubstring(t *testing.T) {
	e := setup(t)
	const marker = `ОтЧёТ%_\Build`
	e.writeSession("66666666-2222-3333-4444-555555555555",
		output(1, marker), output(2, `ОтЧёТxx_\Build`), output(3, `ОтЧёТ%x\Build`), output(4, "ОтЧёТ%_Build"))
	e.mustJSON(&map[string][]int{}, "migrate")
	e.mustJSON(&syncOut{}, "sync")

	if n := e.count(`SELECT count(*) FROM ledger.event_docs WHERE doc = $1 AND folded = $2`, marker, strings.ToLower(marker)); n != 1 {
		t.Fatalf("stored folded documents = %d", n)
	}
	hits := e.search("--substring", `оТчЁт%_\BUILD`)
	if len(hits) != 1 || hits[0].Hits == nil || *hits[0].Hits != 1 ||
		hits[0].Snippet == nil || *hits[0].Snippet != marker {
		t.Fatalf("literal case-insensitive substring: %+v", hits)
	}
}

func TestSearchLongSteps(t *testing.T) {
	e := setup(t)
	// The phrase crosses character 100 000; the deep word sits in the third
	// part of a 260 000 character step.
	boundary := strings.Repeat("x ", 49995) + "граничная фраза " + strings.Repeat("y ", 100)
	deep := strings.Repeat("z ", 125000) + "глубинноеслово" + strings.Repeat(" z", 5000)
	e.writeSession("66666666-2222-3333-4444-555555555555", output(1, boundary), output(2, deep))
	e.run("migrate")
	if code, out, errs := e.run("sync"); code != ExitOK {
		t.Fatalf("sync: %d\n%s\n%s", code, out, errs)
	}
	if n := e.count(`SELECT count(*) FROM ledger.event_docs WHERE part > 0`); n != 3 {
		t.Fatalf("event parts = %d, want 1 + 2", n)
	}
	// Neither query matches the indexed first part of its step.
	if n := e.count(`SELECT count(*) FROM ledger.event_docs WHERE part = 0 AND tsv @@ websearch_to_tsquery('russian', '"граничная фраза" or глубинноеслово')`); n != 0 {
		t.Fatalf("first parts match = %d", n)
	}
	for _, q := range []string{`"граничная фраза"`, "глубинноеслово"} {
		hits := e.search("--text", q)
		if len(hits) != 1 || *hits[0].Hits != 1 || !strings.Contains(*hits[0].Snippet, "«") {
			t.Fatalf("--text %s: %+v", q, hits)
		}
	}
	if hits := e.search("--substring", "ГЛУБИННОЕСЛОВО"); len(hits) != 1 || !strings.Contains(*hits[0].Snippet, "глубинноеслово") {
		t.Fatalf("--substring past the first part: %+v", hits)
	}
	// Re-ingesting a changed session replaces its parts.
	e.writeSession("66666666-2222-3333-4444-555555555555", output(1, "Short"))
	if code, _, errs := e.run("sync"); code != ExitOK {
		t.Fatalf("resync: %s", errs)
	}
	if n := e.count(`SELECT count(*) FROM ledger.event_docs WHERE part > 0`); n != 0 {
		t.Fatalf("event parts after resync = %d", n)
	}
	if n := e.count(`SELECT count(*) FROM ledger.event_docs WHERE part = 0 AND doc = 'Short' AND folded = 'short'`); n != 1 {
		t.Fatalf("replacement documents = %d", n)
	}
	if hits := e.search("--substring", "глубинноеслово"); len(hits) != 0 {
		t.Fatalf("stale search result: %+v", hits)
	}
}

// FT-004 SC-01/02 and NEG-02: matching parts still count as one step.
func TestSearchDocumentParts(t *testing.T) {
	e := setup(t)
	const id = "66666666-2222-3333-4444-555555555555"
	// The literal marker sits in both parts. The long needle starts before
	// the overlap and ends after the first part.
	needle := strings.Repeat("я ", 120) + `literal%_\mark` + strings.Repeat("б ", 100)
	doc := "начало " + strings.Repeat("ю ", 49846) + needle +
		" середина " + strings.Repeat("в ", 50000) + " концовка"
	e.writeSession(id, output(1, "отдельный концовка"), output(2, doc))
	e.mustJSON(&map[string][]int{}, "migrate")
	e.mustJSON(&syncOut{}, "sync")

	if n := e.count(`SELECT count(*) FROM ledger.event_docs WHERE seq = 2
		AND length(doc) = CASE part WHEN 0 THEN 100000 WHEN 1 THEN 100200 ELSE $1 END`, len([]rune(doc))-199800); n != 3 {
		t.Fatalf("parts with expected character lengths = %d", n)
	}
	// A match across the boundary must work without the long-needle fallback.
	crossing := string([]rune(doc)[99850:100050])
	for _, q := range []string{"начало", `literal%_\mark`, crossing, needle, "середина", "концовка"} {
		hits := e.search("--substring", strings.ToUpper(q))
		want := int64(1)
		if q == "концовка" {
			want = 2
		}
		if len(hits) != 1 || hits[0].Hits == nil || *hits[0].Hits != want ||
			hits[0].HitIndex == nil || *hits[0].HitIndex != 2 ||
			hits[0].Snippet == nil || !strings.Contains(*hits[0].Snippet, q) {
			t.Fatalf("substring %.20q: %+v", q, hits)
		}
	}
	if hits := e.search("--text", "literal"); len(hits) != 1 || *hits[0].Hits != 1 {
		t.Fatalf("full-text match in overlap: %+v", hits)
	}
	hits := e.search("--text", "начало", "--substring", "концовка")
	if len(hits) != 1 || *hits[0].Hits != 1 || !strings.Contains(*hits[0].Snippet, "«начало»") {
		t.Fatalf("mixed search across parts: %+v", hits)
	}
	if hits := e.search("--text", "отдельный", "--substring", "середина"); len(hits) != 0 {
		t.Fatalf("mixed search across different steps: %+v", hits)
	}
}

// FT-004 NEG-03: a failed document write must roll back the event replacement.
func TestSearchResyncRollback(t *testing.T) {
	e := setup(t)
	const id = "66666666-2222-3333-4444-555555555555"
	e.writeSession(id, output(1, "original"))
	e.mustJSON(&map[string][]int{}, "migrate")
	e.mustJSON(&syncOut{}, "sync")
	if _, err := e.s.Pool.Exec(context.Background(),
		`ALTER TABLE ledger.event_docs ADD CONSTRAINT reject_new CHECK (doc <> 'replacement')`); err != nil {
		t.Fatal(err)
	}
	e.writeSession(id, output(1, "replacement"))
	if code, _, errs := e.run("sync"); code != ExitPartial || !strings.Contains(errs, "reject_new") {
		t.Fatalf("failed resync: %d %s", code, errs)
	}
	if n := e.count(`SELECT count(*) FROM ledger.events JOIN ledger.event_docs USING (session_id, seq)
		WHERE preview = 'original' AND doc = 'original'`); n != 1 {
		t.Fatalf("original events with their documents = %d", n)
	}
}

// FT-004 NEG-01: both levels of cascade are scoped to the deleted session.
func TestDeleteSessionDocuments(t *testing.T) {
	e := setup(t)
	const id = "66666666-2222-3333-4444-555555555555"
	e.writeSession(id, output(1, strings.Repeat("a ", 60000)+"obsolete"))
	e.writeSession("77777777-2222-3333-4444-555555555555", output(1, "retained"))
	e.mustJSON(&map[string][]int{}, "migrate")
	e.mustJSON(&syncOut{}, "sync")
	if n := e.count(`SELECT count(*) FROM ledger.event_docs`); n != 3 {
		t.Fatalf("documents before deletion = %d", n)
	}
	if _, err := e.s.Pool.Exec(context.Background(), `DELETE FROM ledger.sessions WHERE native_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM ledger.event_docs`); n != 1 {
		t.Fatalf("documents after deletion = %d", n)
	}
	if got := ids(e.search("--text", "obsolete or retained")); got != "77777777" {
		t.Fatalf("remaining sessions = %q", got)
	}
}

func TestExtractImages(t *testing.T) {
	img := make([]byte, 600)
	for i := range img {
		img[i] = byte(i * 7)
	}
	b64 := base64.StdEncoding.EncodeToString(img)
	url := "data:image/png;base64," + b64
	fake := "data:image/png;ledger-sha256," + strings.Repeat("ab", 32)
	records := []string{
		`{"timestamp":"2026-01-04T00:00:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"смотри"},{"type":"input_image","image_url":"` + url + `"}]}}`,
		output(2, "screenshot: "+url+" done"),
		// Already holds a reference-like text: left as is.
		output(3, fake+" "+url),
		// Not canonical base64 (missing padding): left inline.
		output(4, "data:image/png;base64,"+strings.TrimRight(base64.StdEncoding.EncodeToString(img[:599]), "=")),
	}

	for _, extract := range []bool{false, true} {
		t.Run(fmt.Sprint("extract=", extract), func(t *testing.T) {
			e := setup(t)
			if extract {
				f, _ := os.OpenFile(e.config, os.O_APPEND|os.O_WRONLY, 0)
				f.WriteString("[storage]\nextract_images = true\n")
				f.Close()
			}
			e.writeSession("55555555-2222-3333-4444-555555555555", records...)
			e.run("migrate")
			if code, out, errs := e.run("sync"); code != ExitOK {
				t.Fatalf("sync: %d\n%s\n%s", code, out, errs)
			}
			wantMedia, wantMoved := 0, 0
			if extract {
				wantMedia, wantMoved = 1, 2
			}
			if n := e.count(`SELECT count(*) FROM ledger.media`); n != wantMedia {
				t.Fatalf("media rows = %d, want %d", n, wantMedia)
			}
			if n := e.count(`SELECT count(*) FROM ledger.events WHERE has_media`); n != wantMoved {
				t.Fatalf("events with media = %d, want %d", n, wantMoved)
			}
			if n := e.count(`SELECT count(*) FROM ledger.events WHERE strpos(raw::text, $1) > 0`, b64); n != 3-wantMoved {
				t.Fatalf("records with inline image = %d", n)
			}
			// The log handed to clients is the same either way.
			if n := e.count(`SELECT count(*) FROM ledger_api.session_log WHERE strpos(line, $1) > 0`, url); n != 3 {
				t.Fatalf("session_log lines with the image = %d", n)
			}
			if n := e.count(`SELECT count(*) FROM ledger_api.session_log WHERE strpos(line, ';ledger-sha256,') > 0`); n != 1 {
				t.Fatalf("session_log lines with a reference = %d", n)
			}
			if hits := e.search("--substring", b64[:40]); len(hits) != 0 {
				t.Fatalf("image found by substring: %+v", hits)
			}
			if hits := e.search("--text", "screenshot"); len(hits) != 1 {
				t.Fatalf("text next to the image: %+v", hits)
			}
		})
	}
}
