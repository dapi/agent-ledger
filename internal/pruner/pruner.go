// Package pruner checks complete archive copies before removing local files.
package pruner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/dapi/agent-ledger/internal/collector"
	"github.com/dapi/agent-ledger/internal/store"
)

type file struct {
	store.Copy
	info   os.FileInfo
	staged string
}

func read(path string, prior os.FileInfo) (file, error) {
	var out file
	fi, err := os.Lstat(path)
	if err != nil {
		return out, err
	}
	if !fi.Mode().IsRegular() || (prior != nil && !same(prior, fi)) {
		return out, fmt.Errorf("%s: replaced or not regular", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !same(fi, opened) {
		return out, collector.ErrFileChanged
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return out, err
	}
	after, err := os.Lstat(path)
	if err != nil || n != fi.Size() || !same(fi, after) {
		return out, collector.ErrFileChanged
	}
	out.info = fi
	out.Copy = store.Copy{Path: path, SHA: h.Sum(nil), Size: n}
	return out, nil
}

func same(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.ModTime().Equal(b.ModTime()) && a.Size() == b.Size()
}

// Restore by hard link: never replace a new session at the original path.
func (f *file) restore() error {
	if f.staged == "" {
		return nil
	}
	if err := os.Link(f.staged, f.Path); err != nil {
		return fmt.Errorf("recover file from %s: %w", f.staged, err)
	}
	return f.discard()
}

func (f *file) discard() error {
	if err := os.Remove(f.staged); err != nil {
		return err
	}
	return os.Remove(filepath.Dir(f.staged))
}

func (f *file) check(path string) error {
	current, err := read(path, f.info)
	if err != nil {
		return err
	}
	if !bytes.Equal(current.SHA, f.SHA) {
		return collector.ErrFileChanged
	}
	return nil
}

func (f *file) stage() error {
	dir, err := os.MkdirTemp(filepath.Dir(f.Path), ".agent-ledger-prune-")
	if err != nil {
		return err
	}
	target := filepath.Join(dir, filepath.Base(f.Path))
	if err := os.Rename(f.Path, target); err != nil {
		os.Remove(dir)
		return err
	}
	f.staged = target
	return f.check(target)
}

// Process treats all files of a session as one eligibility and verification unit.
func Process(ctx context.Context, c *collector.Collector, e collector.SessionEntry, cutoff time.Time, apply bool) (action string, err error) {
	if apply && cutoff.IsZero() {
		return "skipped", errors.New("missing pruning threshold")
	}
	files := make([]file, len(e.Files))
	copies := make([]store.Copy, len(files))
	for i, entry := range e.Files {
		if !cutoff.IsZero() && !entry.MTime.Before(cutoff) {
			return "recent", nil
		}
		f, err := read(entry.Path, nil)
		if err != nil {
			return "skipped", err
		}
		if !cutoff.IsZero() && !f.info.ModTime().Before(cutoff) {
			return "recent", nil
		}
		files[i], copies[i] = f, f.Copy
	}
	var stage func() error
	if apply {
		stage = func() error {
			for i := range files {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := files[i].stage(); err != nil {
					return err
				}
			}
			return ctx.Err()
		}
	}
	if err = c.Store.CheckCopies(ctx, c.HostID, e.Source.Adapter.Name(), copies, c.RunID, stage); err != nil {
		for i := range files {
			err = errors.Join(err, files[i].restore())
		}
		return "skipped", err
	}
	for i := range files {
		f := &files[i]
		path := f.Path
		if apply {
			path = f.staged
		}
		if check := f.check(path); check != nil {
			err = errors.Join(err, check, f.restore())
		} else if apply {
			err = errors.Join(err, f.discard())
		}
	}
	if err != nil {
		return "failed", err
	}
	if apply {
		return "pruned", nil
	}
	if cutoff.IsZero() {
		return "verified", nil
	}
	return "would_prune", nil
}
