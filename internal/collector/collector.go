// Package collector finds local session files and loads them into the ledger.
// It knows nothing about agent formats: those belong to adapters.
package collector

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"strings"
	"time"

	"github.com/dapi/agent-ledger/internal/adapter"
	"github.com/dapi/agent-ledger/internal/store"
)

// File states reported by scan.
const (
	StateNew     = "new"
	StateChanged = "changed"
	StateStored  = "stored"
)

// Source is one agent with the roots to search.
type Source struct {
	Adapter adapter.Adapter
	Roots   []string
}

// FileEntry is one local file and its state relative to the ledger.
type FileEntry struct {
	Agent string    `json:"agent"`
	Path  string    `json:"path"`
	Size  int64     `json:"size_bytes"`
	MTime time.Time `json:"mtime"`
	State string    `json:"state"`
}

// SessionEntry groups the files of one discovered session.
type SessionEntry struct {
	Source  Source
	Session adapter.SessionSource
	Files   []FileEntry
}

// NeedsSync reports whether any file of the session is new or changed.
func (s SessionEntry) NeedsSync() bool {
	for _, f := range s.Files {
		if f.State != StateStored {
			return true
		}
	}
	return false
}

// Collector works for one host.
type Collector struct {
	Store  *store.Store
	HostID int64
	RunID  int64
	// Since skips files whose mtime is older; zero means no limit.
	Since time.Time
	// ExtractMedia moves inline images to ledger.media.
	ExtractMedia bool
}

// Scan discovers sessions and compares their files with the ledger.
func (c *Collector) Scan(ctx context.Context, sources []Source, onErr func(error)) ([]SessionEntry, error) {
	var out []SessionEntry
	for _, src := range sources {
		for ss, err := range src.Adapter.Discover(ctx, src.Roots) {
			if err != nil {
				if ctx.Err() != nil {
					return out, ctx.Err()
				}
				onErr(fmt.Errorf("%s: %w", src.Adapter.Name(), err))
				continue
			}
			entry := SessionEntry{Source: src, Session: ss}
			skip := false
			for _, f := range ss.Files {
				fi, err := os.Stat(f.Path)
				if err != nil {
					onErr(err)
					skip = true
					break
				}
				fe := FileEntry{Agent: src.Adapter.Name(), Path: f.Path, Size: fi.Size(), MTime: fi.ModTime()}
				sn, err := c.Store.LatestSnapshot(ctx, c.HostID, fe.Agent, fe.Path)
				if err != nil {
					return out, err
				}
				switch {
				case sn == nil:
					fe.State = StateNew
				case sn.Present && sn.Size == fe.Size && sameTime(sn.MTime, fe.MTime):
					fe.State = StateStored
				default:
					fe.State = StateChanged
				}
				entry.Files = append(entry.Files, fe)
			}
			if skip {
				continue
			}
			if !c.Since.IsZero() && newest(entry.Files).Before(c.Since) {
				continue
			}
			out = append(out, entry)
		}
	}
	return out, nil
}

func newest(fs []FileEntry) time.Time {
	var t time.Time
	for _, f := range fs {
		if f.MTime.After(t) {
			t = f.MTime
		}
	}
	return t
}

// sameTime compares at the microsecond precision of timestamptz.
func sameTime(a, b time.Time) bool {
	return a.Truncate(time.Microsecond).Equal(b.Truncate(time.Microsecond))
}

// SyncResult reports what happened to one session.
type SyncResult struct {
	Agent      string `json:"agent"`
	Key        string `json:"key"`
	Action     string `json:"action"` // stored, refreshed, unchanged
	SessionID  string `json:"session_id,omitempty"`
	Events     int    `json:"events,omitempty"`
	BytesAdded int64  `json:"bytes_added,omitempty"`
}

// ErrFileChanged means a file changed while it was being read.
var ErrFileChanged = errors.New("file changed while being read; will retry on the next run")

// SyncSession stores one discovered session. It is idempotent.
func (c *Collector) SyncSession(ctx context.Context, e SessionEntry) (SyncResult, error) {
	a := e.Source.Adapter
	res := SyncResult{Agent: a.Name(), Key: e.Session.Key, Action: "unchanged"}
	if !e.NeedsSync() {
		return res, nil
	}
	var files []store.IngestFile
	contentChanged := false
	for i, f := range e.Session.Files {
		sum, st, err := hashFile(f.Path)
		if err != nil {
			return res, err
		}
		existing, err := c.Store.FindSnapshot(ctx, c.HostID, a.Name(), f.Path, sum)
		if err != nil {
			return res, err
		}
		if existing == nil {
			contentChanged = true
			has, err := c.Store.HasBlob(ctx, sum)
			if err != nil {
				return res, err
			}
			if !has {
				if err := c.putBlob(ctx, f.Path, sum, st.Size); err != nil {
					return res, err
				}
				res.BytesAdded += st.Size
			}
		} else if e.Files[i].State != StateStored {
			// Same content, new mtime: only refresh the snapshot.
			if err := c.Store.RefreshSnapshot(ctx, existing.ID, st); err != nil {
				return res, err
			}
		}
		files = append(files, store.IngestFile{Path: f.Path, Role: f.Role, SHA256: sum, Stat: st})
	}
	if !contentChanged {
		res.Action = "refreshed"
		return res, nil
	}
	parsed := a.Parse(ctx, e.Session, openDisk)
	r, err := c.Store.Ingest(ctx, store.IngestInput{
		HostID: c.HostID, RunID: c.RunID, Agent: a.Name(), Parser: a.Name(), ParserVersion: a.Version(),
		Files: files, Parsed: parsed, ExtractMedia: c.ExtractMedia,
	})
	if err != nil {
		return res, err
	}
	res.Action, res.SessionID, res.Events = "stored", r.SessionID, r.Events
	return res, nil
}

func openDisk(path string) (io.ReadCloser, error) { return os.Open(path) }

// hashFile returns the sha256 and metadata of a file, failing if the file
// changed while it was read.
func hashFile(path string) ([]byte, store.FileStat, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, store.FileStat{}, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return nil, store.FileStat{}, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, store.FileStat{}, err
	}
	after, err := os.Stat(path)
	if err != nil {
		return nil, store.FileStat{}, err
	}
	if before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return nil, store.FileStat{}, ErrFileChanged
	}
	return h.Sum(nil), fileStat(after), nil
}

// putBlob streams the file into the ledger and verifies the hash of what was
// actually sent.
func (c *Collector) putBlob(ctx context.Context, path string, sum []byte, size int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	tee := io.TeeReader(f, h)
	err = c.Store.PutBlob(ctx, sum, size, encodingOf(path), tee, func() []byte { return sumOf(h) })
	if err != nil && strings.Contains(err.Error(), "changed while") {
		return ErrFileChanged
	}
	return err
}

func sumOf(h hash.Hash) []byte { return h.Sum(nil) }

func encodingOf(path string) string {
	if strings.HasSuffix(path, ".zst") {
		return "zstd"
	}
	return "identity"
}

// VerifyBlob checks that the stored bytes of a blob hash to sum.
func VerifyBlob(ctx context.Context, s *store.Store, sum []byte) error {
	h := sha256.New()
	if err := s.ReadBlob(ctx, sum, h); err != nil {
		return err
	}
	if !bytes.Equal(h.Sum(nil), sum) {
		return errors.New("stored bytes do not match their sha256")
	}
	return nil
}
