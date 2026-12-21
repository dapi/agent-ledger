package codex

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/dapi/agent-ledger/internal/adapter"
)

const fixture = "testdata/rollout-2026-01-02T03-04-05-11111111-2222-3333-4444-555555555555.jsonl"

func openDisk(path string) (io.ReadCloser, error) { return os.Open(path) }

func parseAll(t *testing.T, src adapter.SessionSource) ([]adapter.Event, adapter.SessionInfo) {
	t.Helper()
	p := Adapter{}.Parse(context.Background(), src, openDisk)
	var evs []adapter.Event
	for ev, err := range p.Events {
		if err != nil {
			t.Fatal(err)
		}
		evs = append(evs, ev)
	}
	return evs, p.Info()
}

func checkParsed(t *testing.T, evs []adapter.Event, info adapter.SessionInfo) {
	t.Helper()
	if len(evs) != 16 {
		t.Fatalf("events = %d, want 16 (one per line)", len(evs))
	}
	wantKinds := []string{"meta", "turn", "note", "user", "thinking", "tool_call", "tool_output", "tool_call", "tool_output", "token_count", "assistant", "tool_call", "tool_output", "note", "meta", "meta"}
	for i, k := range wantKinds {
		if evs[i].Kind != k {
			t.Errorf("event %d kind = %q, want %q", i, evs[i].Kind, k)
		}
		if evs[i].SourceLineNo != i+1 {
			t.Errorf("event %d line = %d", i, evs[i].SourceLineNo)
		}
	}
	if evs[15].Raw != nil || evs[15].Text != "not a json line" {
		t.Errorf("invalid JSON line must have nil Raw")
	}
	if evs[6].IsError == nil || !*evs[6].IsError {
		t.Errorf("exit code 1 must be an error")
	}
	if evs[8].IsError == nil || *evs[8].IsError {
		t.Errorf("exit code 0 must not be an error")
	}
	if evs[5].ToolName != "exec_command" || evs[5].CallID != "c1" || evs[5].TurnID != "t1" {
		t.Errorf("tool call fields: %+v", evs[5])
	}
	if info.NativeID != "11111111-2222-3333-4444-555555555555" {
		t.Errorf("native id = %q", info.NativeID)
	}
	if info.Title != "Почини тест миграции" {
		t.Errorf("title = %q", info.Title)
	}
	if info.Cwd != "/work/demo" || info.GitBranch != "main" || info.GitCommit != "abc123" || info.AgentVersion != "0.99.0" {
		t.Errorf("meta: %+v", info)
	}
	if info.Model != "gpt-test" || info.TotalTokens != 120 || info.InputTokens != 100 || info.OutputTokens != 20 {
		t.Errorf("model/tokens: %+v", info)
	}
	if evs[11].ToolName != "tool_search" || evs[11].Text != `{"query":"git"}` || evs[13].Text != "worker → lead: subtask done" {
		t.Errorf("new item types: %+v / %+v", evs[11], evs[13])
	}
	if info.ToolCalls != 3 || info.ToolErrors != 1 {
		t.Errorf("tool calls = %d errors = %d", info.ToolCalls, info.ToolErrors)
	}
	if info.StartedAt == nil || info.EndedAt == nil || !info.EndedAt.After(*info.StartedAt) {
		t.Errorf("times: %v %v", info.StartedAt, info.EndedAt)
	}
}

func TestParsePlain(t *testing.T) {
	evs, info := parseAll(t, adapter.SessionSource{Key: fixture, Files: []adapter.SourceFile{{Path: fixture, Role: adapter.RoleMain}}})
	checkParsed(t, evs, info)
}

func TestParseZstd(t *testing.T) {
	plain, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	enc, _ := zstd.NewWriter(&buf)
	enc.Write(plain)
	enc.Close()
	path := filepath.Join(t.TempDir(), filepath.Base(fixture)+".zst")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	evs, info := parseAll(t, adapter.SessionSource{Key: path, Files: []adapter.SourceFile{{Path: path, Role: adapter.RoleMain}}})
	checkParsed(t, evs, info)
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	day := filepath.Join(root, "2026", "01", "02")
	os.MkdirAll(day, 0o700)
	for _, n := range []string{"a.jsonl", "b.jsonl.zst", "notes.txt"} {
		os.WriteFile(filepath.Join(day, n), []byte("{}\n"), 0o600)
	}
	var got []string
	for src, err := range (Adapter{}).Discover(context.Background(), []string{root, filepath.Join(root, "missing")}) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, filepath.Base(src.Files[0].Path))
	}
	if len(got) != 2 || got[0] != "a.jsonl" || got[1] != "b.jsonl.zst" {
		t.Fatalf("discovered %v", got)
	}
}

func TestNativeIDFallsBackToFileName(t *testing.T) {
	if got := nativeIDFromName("/x/rollout-2026-01-02T03-04-05-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee.jsonl.zst"); got != "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" {
		t.Fatalf("got %q", got)
	}
}
