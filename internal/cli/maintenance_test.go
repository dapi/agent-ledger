package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func (e *env) expect(code int, args ...string) string {
	e.t.Helper()
	got, out, errs := e.run(args...)
	if code != got {
		e.t.Fatalf("%v: exit %d, want %d: %s %s", args, got, code, out, errs)
	}
	return out
}

func old(t *testing.T, p string) {
	t.Helper()
	then := time.Now().AddDate(0, -2, 0)
	if err := os.Chtimes(p, then, then); err != nil {
		t.Fatal(err)
	}
}

func present(t *testing.T, p string, want []byte) {
	t.Helper()
	if b, err := os.ReadFile(p); err != nil || !bytes.Equal(b, want) {
		t.Fatalf("%s changed or missing: %v", p, err)
	}
}

func TestArchiveRequired(t *testing.T) {
	for _, tc := range []struct{ name, sql string }{
		{"missing", "DELETE FROM ledger.blob_chunks"},
		{"corrupt", "UPDATE ledger.blob_chunks SET data=set_byte(data,0,0)"},
		{"count", "UPDATE ledger.blobs SET chunk_count=0"},
		{"size", "UPDATE ledger.blobs SET size_bytes=0"},
		{"audit", "DROP TABLE ledger.prune_log"},
		{"changed", ""}, {"new", ""}, {"wrong-host", ""}, {"older-snapshot", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t)
			e.expect(0, "migrate")
			p, _ := e.writeSessions()
			old(t, p)
			b, _ := os.ReadFile(p)
			if tc.name != "new" {
				e.expect(0, "sync")
			}
			if tc.sql != "" {
				if _, err := e.s.Pool.Exec(t.Context(), tc.sql); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "changed" || tc.name == "older-snapshot" {
				changed := bytes.Replace(b, []byte("go test"), []byte("go list"), 1)
				if err := os.WriteFile(p, changed, 0600); err != nil {
					t.Fatal(err)
				}
				if tc.name == "older-snapshot" {
					e.expect(0, "sync")
					if err := os.WriteFile(p, b, 0600); err != nil {
						t.Fatal(err)
					}
				} else {
					b = changed
				}
				old(t, p)
			}
			extra := []string{}
			if tc.name == "wrong-host" {
				extra = []string{"--host", "other"}
			}
			if tc.name != "audit" {
				e.expect(3, append([]string{"verify"}, extra...)...)
			}
			e.expect(3, append([]string{"prune", "--yes"}, extra...)...)
			present(t, p, b)
			if e.count("SELECT count(*) FROM ledger.source_files WHERE local_state='pruned'") != 0 {
				t.Fatal("marked pruned")
			}
		})
	}
}

func TestPrune(t *testing.T) {
	e := setup(t)
	e.expect(0, "migrate")
	p, z := e.writeSessions()
	old(t, p)
	original, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	compressed, _ := os.ReadFile(z)
	e.expect(0, "sync")
	e.expect(0, "verify")
	e.expect(0, "prune")
	e.expect(0, "prune", "--yes", "--dry-run")
	e.expect(0, "prune", "--yes", "--min-idle", "1y")
	e.expect(2, "prune", "--yes", "--older-than", "invalid")
	e.expect(2, "prune", "--yes", "--older-than", "99999999999999999999999mo")
	present(t, p, b)
	present(t, z, compressed)
	if e.count("SELECT count(*) FROM ledger.prune_log") != 0 {
		t.Fatal("premature audit")
	}
	e.expect(0, "prune", "--yes", "--older-than", "0d")
	present(t, z, compressed)
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("old file retained")
	}
	if e.count("SELECT count(*) FROM ledger.prune_log l JOIN ledger.source_files s ON s.id=l.source_file_id WHERE s.local_state='pruned' AND l.size_bytes=$1", len(b)) != 1 {
		t.Fatal("missing audit")
	}
	old(t, z)
	e.expect(0, "prune", "--yes")
	if _, err := os.Stat(z); !os.IsNotExist(err) {
		t.Fatal("zstd retained")
	}
	e.expect(0, "prune", "--yes")
	if e.count("SELECT count(*) FROM ledger.prune_log") != 2 {
		t.Fatal("duplicate audit")
	}
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, original.ModTime(), original.ModTime()); err != nil {
		t.Fatal(err)
	}
	e.expect(0, "sync")
	if e.count("SELECT count(*) FROM ledger.source_files WHERE path=$1 AND local_state='present' AND pruned_at IS NULL", p) != 1 {
		t.Fatal("restored session still marked pruned")
	}
}

func TestRunCycles(t *testing.T) {
	for _, prune := range []bool{false, true} {
		e := setup(t)
		e.expect(0, "migrate")
		p, _ := e.writeSessions()
		old(t, p)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		args := []string{"--config", e.config, "--dsn", e.dsn, "run", "--interval", "30ms", "--agent", "codex"}
		if prune {
			args = append(args, "--prune")
		}
		done := make(chan int, 1)
		go func() { done <- Run(ctx, args, &bytes.Buffer{}, &bytes.Buffer{}) }()
		for ctx.Err() == nil && e.count("SELECT count(*) FROM ledger.ingest_runs WHERE command='sync' AND finished_at IS NOT NULL") < 2 {
			time.Sleep(10 * time.Millisecond)
		}
		if ctx.Err() != nil {
			cancel()
			t.Fatal("no second sync")
		}
		e.expect(1, "sync")
		cancel()
		if code := <-done; code != 0 {
			t.Fatal(code)
		}
		if _, err := os.Stat(p); os.IsNotExist(err) != prune {
			t.Fatalf("prune=%t err=%v", prune, err)
		}
		e.expect(2, "run", "--interval", "0s")
	}
}

func TestSkipSymlink(t *testing.T) {
	e := setup(t)
	e.expect(0, "migrate")
	p, _ := e.writeSessions()
	old(t, p)
	e.expect(0, "sync")
	dst := filepath.Join(t.TempDir(), "saved")
	if err := os.Rename(p, dst); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dst, p); err != nil {
		t.Fatal(err)
	}
	e.expect(0, "prune", "--yes")
	if _, err := os.Readlink(p); err != nil {
		t.Fatal(err)
	}
}

func TestMultipleAgents(t *testing.T) {
	e := setup(t)
	e.expect(0, "migrate")
	cfg, err := os.OpenFile(e.config, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"claude", "pi", "kimi"} {
		root := filepath.Join(t.TempDir(), name)
		if err := os.CopyFS(root, os.DirFS("../adapters/"+name+"/testdata")); err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprintf(cfg, "[agents.%s]\nroots = [%q]\n", name, root); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Close()
	e.expect(0, "sync", "--agent", "pi,claude")
	if e.count("SELECT count(*) FROM ledger.sessions") != 2 {
		t.Fatal("agent filter")
	}
	e.expect(0, "sync")
	e.expect(0, "verify")
	var out syncOut
	e.mustJSON(&out, "sync")
	if out.Stats["stored"] != 0 || out.Stats["seen"] != 5 {
		t.Fatal(out)
	}
	for _, agent := range []string{"claude", "pi", "kimi"} {
		if hits := e.search("--substring", "demo-failure", "--agent", agent, "--errors-only"); len(hits) != 1 {
			t.Fatalf("%s: %v", agent, hits)
		}
	}
	if len(e.search("--substring", "demo-test")) != 4 {
		t.Fatal("missing command")
	}
	if len(e.search("--text", "migrations")) != 5 {
		t.Fatal("missing prompt")
	}
}

func TestCommitFailureRestoresFiles(t *testing.T) {
	e := setup(t)
	e.expect(0, "migrate")
	p, _ := e.writeSessions()
	old(t, p)
	b, _ := os.ReadFile(p)
	e.expect(0, "sync")
	_, err := e.s.Pool.Exec(t.Context(), `CREATE FUNCTION ledger.reject_prune() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'test rollback'; END $$;
 CREATE CONSTRAINT TRIGGER reject_prune AFTER INSERT ON ledger.prune_log DEFERRABLE INITIALLY DEFERRED
 FOR EACH ROW EXECUTE FUNCTION ledger.reject_prune()`)
	if err != nil {
		t.Fatal(err)
	}
	e.expect(3, "prune", "--yes")
	present(t, p, b)
	if e.count("SELECT count(*) FROM ledger.prune_log") != 0 {
		t.Fatal("rollback failed")
	}
}

func TestRunSkipsPruneOnPartialSync(t *testing.T) {
	e := setup(t)
	e.expect(0, "migrate")
	p, _ := e.writeSessions()
	old(t, p)
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(filepath.Join(e.root, "broken.jsonl.zst"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, []string{"--config", e.config, "--dsn", e.dsn, "run", "--prune", "--interval", "20ms"}, &bytes.Buffer{}, &bytes.Buffer{})
	}()
	for ctx.Err() == nil && e.count("SELECT count(*) FROM ledger.ingest_runs WHERE command='sync' AND finished_at IS NOT NULL AND errors!='[]'::jsonb") < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	timedOut := ctx.Err() != nil
	cancel()
	if <-done != 0 || timedOut {
		t.Fatal("failed to retry partial sync")
	}
	present(t, p, b)
	if e.count("SELECT count(*) FROM ledger.ingest_runs WHERE command='prune'") != 0 {
		t.Fatal("unexpected prune")
	}
}

func TestKimiPruneRequiresBothFiles(t *testing.T) {
	e := setup(t)
	root := filepath.Join(t.TempDir(), "sessions", "legacy")
	if err := os.CopyFS(root, os.DirFS("../adapters/kimi/testdata/legacy")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KIMI_SHARE_DIR", filepath.Dir(filepath.Dir(root)))
	p, w := filepath.Join(root, "context.jsonl"), filepath.Join(root, "wire.jsonl")
	old(t, p)
	b, _ := os.ReadFile(p)
	e.expect(0, "migrate")
	e.expect(0, "sync")
	e.expect(0, "prune", "--yes", "--agent", "kimi")
	present(t, p, b)
	old(t, w)
	if _, err := e.s.Pool.Exec(t.Context(), `DELETE FROM ledger.blob_chunks WHERE sha256 IN
  (SELECT blob_sha256 FROM ledger.file_snapshots fs JOIN ledger.source_files sf ON sf.id=fs.source_file_id WHERE sf.path=$1)`, w); err != nil {
		t.Fatal(err)
	}
	e.expect(3, "prune", "--yes", "--agent", "kimi")
	present(t, p, b)
	if e.count("SELECT count(*) FROM ledger.prune_log") != 0 {
		t.Fatal("partial prune")
	}
}
