package pruner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSwapBeforeStage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(p, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := read(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p, p+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, f.info.ModTime(), f.info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := f.stage(); err == nil {
		t.Fatal("accepted a different inode")
	}
	if err := f.restore(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "new" {
		t.Fatal("replacement lost")
	}
}

func TestNoOverwriteOnRollback(t *testing.T) {
	p := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(p, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := read(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.stage(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.restore(); err == nil {
		t.Fatal("overwrote new session")
	}
	for path, want := range map[string]string{p: "new", f.staged: "old"} {
		if b, err := os.ReadFile(path); err != nil || string(b) != want {
			t.Fatal("session lost")
		}
	}
}
