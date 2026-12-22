// Package store owns all SQL of agent-ledger.
package store

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dapi/agent-ledger/internal/adapter"
)

// ChunkSize is the maximum size of one blob chunk; tests lower it.
var ChunkSize = 16 << 20

// MaxRawBytes is the largest record stored in events.raw.
const MaxRawBytes = 128 << 20

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Store is a connection pool to the ledger database.
type Store struct {
	Pool *pgxpool.Pool
}

// Open connects to PostgreSQL.
func Open(ctx context.Context, dsn string) (*Store, error) {
	if dsn == "" {
		return nil, errors.New("database DSN is not set (--dsn, AGENT_LEDGER_DSN or config)")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{Pool: pool}, nil
}

func (s *Store) Close() { s.Pool.Close() }

// Migrate applies pending migrations and returns the versions it applied.
func (s *Store) Migrate(ctx context.Context) ([]int, error) {
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext('agent-ledger-migrate'))`); err != nil {
		return nil, err
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock(hashtext('agent-ledger-migrate'))`)

	if _, err := conn.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS ledger;
		CREATE TABLE IF NOT EXISTS ledger.schema_migrations (version int PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return nil, err
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var applied []int
	for _, e := range entries {
		v, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if err != nil {
			return applied, fmt.Errorf("bad migration name %s", e.Name())
		}
		var done bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ledger.schema_migrations WHERE version = $1)`, v).Scan(&done); err != nil {
			return applied, err
		}
		if done {
			continue
		}
		sql, err := migrationsFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return applied, err
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return applied, err
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			tx.Rollback(ctx)
			return applied, fmt.Errorf("migration %s: %w", e.Name(), err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ledger.schema_migrations (version) VALUES ($1)`, v); err != nil {
			tx.Rollback(ctx)
			return applied, err
		}
		if err := tx.Commit(ctx); err != nil {
			return applied, err
		}
		applied = append(applied, v)
	}
	return applied, nil
}

// UpsertHost records the machine and returns its id.
func (s *Store) UpsertHost(ctx context.Context, name, goos, arch string) (int64, error) {
	var id int64
	err := s.Pool.QueryRow(ctx, `INSERT INTO ledger.hosts (name, os, arch) VALUES ($1, $2, $3)
		ON CONFLICT (name) DO UPDATE SET os = EXCLUDED.os, arch = EXCLUDED.arch, last_seen_at = now()
		RETURNING id`, name, goos, arch).Scan(&id)
	return id, err
}

// StartRun opens an ingest_runs record.
func (s *Store) StartRun(ctx context.Context, hostID int64, version, command string, args any) (int64, error) {
	var id int64
	err := s.Pool.QueryRow(ctx, `INSERT INTO ledger.ingest_runs (host_id, version, command, args) VALUES ($1, $2, $3, $4) RETURNING id`,
		hostID, version, command, args).Scan(&id)
	return id, err
}

// FinishRun closes an ingest_runs record.
func (s *Store) FinishRun(ctx context.Context, id int64, stats any, errs []string) error {
	if errs == nil {
		errs = []string{}
	}
	_, err := s.Pool.Exec(ctx, `UPDATE ledger.ingest_runs SET finished_at = now(), stats = $2, errors = $3 WHERE id = $1`, id, stats, errs)
	return err
}

// Snapshot is the stored state of a file.
type Snapshot struct {
	ID     int64
	SHA256 []byte
	Size   int64
	MTime  time.Time
}

// LatestSnapshot returns the newest snapshot of a file, or nil.
func (s *Store) LatestSnapshot(ctx context.Context, hostID int64, agent, path string) (*Snapshot, error) {
	var sn Snapshot
	err := s.Pool.QueryRow(ctx, `SELECT fs.id, fs.blob_sha256, fs.size_bytes, fs.mtime
		  FROM ledger.source_files sf JOIN ledger.file_snapshots fs ON fs.source_file_id = sf.id
		 WHERE sf.host_id = $1 AND sf.agent = $2 AND sf.path = $3
		 ORDER BY fs.collected_at DESC, fs.id DESC LIMIT 1`, hostID, agent, path).Scan(&sn.ID, &sn.SHA256, &sn.Size, &sn.MTime)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &sn, nil
}

// FindSnapshot returns the snapshot of a file with the given content, or nil.
func (s *Store) FindSnapshot(ctx context.Context, hostID int64, agent, path string, sha []byte) (*Snapshot, error) {
	var sn Snapshot
	err := s.Pool.QueryRow(ctx, `SELECT fs.id, fs.blob_sha256, fs.size_bytes, fs.mtime
		  FROM ledger.source_files sf JOIN ledger.file_snapshots fs ON fs.source_file_id = sf.id
		 WHERE sf.host_id = $1 AND sf.agent = $2 AND sf.path = $3 AND fs.blob_sha256 = $4`, hostID, agent, path, sha).
		Scan(&sn.ID, &sn.SHA256, &sn.Size, &sn.MTime)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &sn, nil
}

// RefreshSnapshot records that a file with unchanged content was seen with a
// new mtime (for example after touch), so scan reports it as stored.
func (s *Store) RefreshSnapshot(ctx context.Context, snapshotID int64, st FileStat) error {
	_, err := s.Pool.Exec(ctx, `WITH u AS (
			UPDATE ledger.file_snapshots SET mtime = $2, ctime = $3, collected_at = now() WHERE id = $1 RETURNING source_file_id)
		UPDATE ledger.source_files SET last_seen_at = now(), local_state = 'present' WHERE id = (SELECT source_file_id FROM u)`,
		snapshotID, st.MTime, st.CTime)
	return err
}

// HasBlob reports whether the complete bytes of a file are stored.
func (s *Store) HasBlob(ctx context.Context, sha []byte) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ledger.blobs WHERE sha256 = $1)`, sha).Scan(&ok)
	return ok, err
}

// PutBlob stores r in chunks and then the blobs row. The caller passes the
// expected sha256 and size; r must produce exactly those bytes.
func (s *Store) PutBlob(ctx context.Context, sha []byte, size int64, encoding string, r io.Reader, verify func() []byte) error {
	buf := make([]byte, ChunkSize)
	n := 0
	var total int64
	for {
		k, err := io.ReadFull(r, buf)
		if k > 0 {
			if _, e := s.Pool.Exec(ctx, `INSERT INTO ledger.blob_chunks (sha256, n, data) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
				sha, n, buf[:k]); e != nil {
				return e
			}
			n++
			total += int64(k)
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if total != size || !bytes.Equal(verify(), sha) {
		return errors.New("file changed while it was being stored")
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO ledger.blobs (sha256, size_bytes, chunk_count, content_encoding) VALUES ($1, $2, $3, $4)
		ON CONFLICT DO NOTHING`, sha, size, n, encoding)
	return err
}

// ReadBlob streams the stored bytes of a blob to w.
func (s *Store) ReadBlob(ctx context.Context, sha []byte, w io.Writer) error {
	var count int
	if err := s.Pool.QueryRow(ctx, `SELECT chunk_count FROM ledger.blobs WHERE sha256 = $1`, sha).Scan(&count); err != nil {
		return err
	}
	for n := 0; n < count; n++ {
		var data []byte
		if err := s.Pool.QueryRow(ctx, `SELECT data FROM ledger.blob_chunks WHERE sha256 = $1 AND n = $2`, sha, n).Scan(&data); err != nil {
			return fmt.Errorf("chunk %d: %w", n, err)
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	return nil
}

// FileStat is the file metadata recorded with a snapshot.
type FileStat struct {
	Size  int64
	MTime time.Time
	CTime *time.Time
	BTime *time.Time
	Inode *int64
	Mode  *int32
}

// IngestFile is one file of a session being ingested.
type IngestFile struct {
	Path   string
	Role   string
	SHA256 []byte
	Stat   FileStat
}

// IngestInput is one parsed session.
type IngestInput struct {
	HostID        int64
	RunID         int64
	Agent         string
	Parser        string
	ParserVersion int
	Files         []IngestFile
	Parsed        adapter.Parsed
	// ExtractMedia moves inline base64 images from raw to ledger.media.
	ExtractMedia bool
}

// IngestResult summarizes an ingested session.
type IngestResult struct {
	SessionID string
	Events    int
}

// Ingest stores snapshots, the session and its events in one transaction.
// Re-ingesting a session replaces its events.
func (s *Store) Ingest(ctx context.Context, in IngestInput) (IngestResult, error) {
	var res IngestResult
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(context.Background())

	fileIDs := map[string]int64{}
	for _, f := range in.Files {
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO ledger.source_files (host_id, agent, path) VALUES ($1, $2, $3)
			ON CONFLICT (host_id, agent, path) DO UPDATE SET last_seen_at = now(), local_state = 'present'
			RETURNING id`, in.HostID, in.Agent, f.Path).Scan(&id); err != nil {
			return res, err
		}
		fileIDs[f.Path] = id
		if _, err := tx.Exec(ctx, `INSERT INTO ledger.file_snapshots
			(source_file_id, blob_sha256, size_bytes, mtime, ctime, btime, inode, mode, ingest_run_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (source_file_id, blob_sha256) DO UPDATE SET mtime = EXCLUDED.mtime, collected_at = now()`,
			id, f.SHA256, f.Stat.Size, f.Stat.MTime, f.Stat.CTime, f.Stat.BTime, f.Stat.Inode, f.Stat.Mode, nullID(in.RunID)); err != nil {
			return res, err
		}
	}

	// Events go to a temporary table first: the session key is known only
	// after the whole stream has been parsed.
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE tmp_events (
			seq int, source_file_id bigint, source_line_no int, ts timestamptz, kind text,
			turn_id text, call_id text, tool_name text, is_error boolean, summary text, preview text, text_size int, raw jsonb, line text, has_media boolean
		) ON COMMIT DROP`); err != nil {
		return res, err
	}
	src := &eventSource{ctx: ctx, fileIDs: fileIDs}
	if in.ExtractMedia {
		src.media = &mediaWriter{pool: s.Pool, seen: map[[32]byte]bool{}}
	}
	src.next, src.stop = iter.Pull2(in.Parsed.Events)
	defer src.stop()
	n, err := tx.CopyFrom(ctx, pgx.Identifier{"tmp_events"},
		[]string{"seq", "source_file_id", "source_line_no", "ts", "kind", "turn_id", "call_id", "tool_name", "is_error", "summary", "preview", "text_size", "raw", "line", "has_media"}, src)
	if err != nil {
		return res, err
	}
	if src.err != nil {
		return res, src.err
	}
	src.stop()
	info := in.Parsed.Info()
	if info.NativeID == "" {
		return res, errors.New("adapter returned no session id")
	}

	meta, _ := json.Marshal(info.Meta)
	paths := make([]string, 0, len(in.Files))
	for _, f := range in.Files {
		paths = append(paths, f.Path)
	}
	search := SearchText(info, paths)
	err = tx.QueryRow(ctx, `INSERT INTO ledger.sessions (agent, host_id, native_id, agent_version, title, cwd, project_path,
			git_branch, git_commit, git_remote, model, parent_kind, started_at, ended_at, last_event_at, event_count,
			input_tokens, output_tokens, total_tokens, tool_calls_total, tool_calls_error, parser, parser_version, meta, search_text)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25)
		ON CONFLICT (agent, host_id, native_id) DO UPDATE SET
			agent_version = EXCLUDED.agent_version, title = EXCLUDED.title, cwd = EXCLUDED.cwd,
			project_path = EXCLUDED.project_path, git_branch = EXCLUDED.git_branch, git_commit = EXCLUDED.git_commit,
			git_remote = EXCLUDED.git_remote, model = EXCLUDED.model, parent_kind = EXCLUDED.parent_kind,
			started_at = EXCLUDED.started_at, ended_at = EXCLUDED.ended_at, last_event_at = EXCLUDED.last_event_at,
			event_count = EXCLUDED.event_count, input_tokens = EXCLUDED.input_tokens, output_tokens = EXCLUDED.output_tokens,
			total_tokens = EXCLUDED.total_tokens, tool_calls_total = EXCLUDED.tool_calls_total,
			tool_calls_error = EXCLUDED.tool_calls_error, parser = EXCLUDED.parser, parser_version = EXCLUDED.parser_version,
			meta = EXCLUDED.meta, search_text = EXCLUDED.search_text, updated_at = now()
		RETURNING id::text`,
		in.Agent, in.HostID, clean(info.NativeID), nullStr(info.AgentVersion), nullStr(info.Title), nullStr(info.Cwd),
		nullStr(info.ProjectPath), nullStr(info.GitBranch), nullStr(info.GitCommit), nullStr(info.GitRemote),
		nullStr(info.Model), nullStr(info.ParentKind), info.StartedAt, info.EndedAt, info.EndedAt, int(n),
		nullInt(info.InputTokens), nullInt(info.OutputTokens), nullInt(info.TotalTokens), info.ToolCalls, info.ToolErrors,
		in.Parser, in.ParserVersion, meta, search).Scan(&res.SessionID)
	if err != nil {
		return res, err
	}
	for _, f := range in.Files {
		if _, err := tx.Exec(ctx, `INSERT INTO ledger.session_files (session_id, source_file_id, role) VALUES ($1, $2, $3)
			ON CONFLICT (session_id, source_file_id) DO UPDATE SET role = EXCLUDED.role`, res.SessionID, fileIDs[f.Path], f.Role); err != nil {
			return res, err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM ledger.events WHERE session_id = $1`, res.SessionID); err != nil {
		return res, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ledger.events (session_id, seq, source_file_id, source_line_no, ts, kind,
			turn_id, call_id, tool_name, is_error, summary, preview, text_size, raw, line, has_media)
		SELECT $1, seq, source_file_id, source_line_no, ts, kind, turn_id, call_id, tool_name, is_error, summary,
		       preview, text_size, raw, line, has_media
		  FROM tmp_events`, res.SessionID); err != nil {
		return res, err
	}
	if len(src.long) > 0 {
		if _, err := tx.Exec(ctx, `SELECT ledger.fill_event_parts($1, $2)`, res.SessionID, src.long); err != nil {
			return res, err
		}
	}
	res.Events = int(n)
	return res, tx.Commit(ctx)
}

// SearchText builds the lower-cased haystack used by session search; the
// fields follow ccbox (title, id, start time, paths) plus cwd and project.
func SearchText(info adapter.SessionInfo, paths []string) string {
	parts := []string{info.Title, info.NativeID}
	if info.StartedAt != nil {
		parts = append(parts, info.StartedAt.UTC().Format(time.RFC3339))
	}
	parts = append(parts, paths...)
	parts = append(parts, info.Cwd, info.ProjectPath)
	return clean(strings.ToLower(strings.Join(parts, "\n")))
}

type eventSource struct {
	ctx     context.Context
	media   *mediaWriter
	fileIDs map[string]int64
	long    []int32 // seq of records that may need event_parts
	next    func() (adapter.Event, error, bool)
	stop    func()
	seq     int
	row     []any
	err     error
}

func (e *eventSource) Next() bool {
	ev, err, ok := e.next()
	if !ok {
		return false
	}
	if err != nil {
		e.err = err
		return false
	}
	var raw, line any
	hasMedia := false
	switch {
	case ev.Raw == nil:
		// Not JSON: the line itself is the record.
		line = clean(ev.Text)
	case len(ev.Raw) <= MaxRawBytes:
		rec := cleanJSON(ev.Raw)
		if e.media != nil {
			if rec, hasMedia, err = e.media.extract(e.ctx, rec); err != nil {
				e.err = err
				return false
			}
		}
		raw = string(rec)
		// A document is never longer than its JSON record.
		if len(rec) > PartChars {
			e.long = append(e.long, int32(e.seq))
		}
	}
	// jsonb values are limited to ~255 MB; oversized records keep only their
	// exact bytes in the blob.
	text := clean(ev.Text)
	e.row = []any{e.seq, e.fileIDs[ev.FilePath], ev.SourceLineNo, ev.TS, ev.Kind, nullStr(ev.TurnID), nullStr(ev.CallID),
		nullStr(ev.ToolName), ev.IsError, clean(ev.Summary), Preview(text), len(text), raw, line, hasMedia}
	e.seq++
	return true
}

func (e *eventSource) Values() ([]any, error) { return e.row, nil }
func (e *eventSource) Err() error             { return e.err }

// PartChars is the length of a content-search part (ledger.part_text).
const PartChars = 100000

// PreviewRunes is the length of events.preview; the full content stays in
// raw (or line) and in the blob.
const PreviewRunes = 4096

// Preview cuts text to PreviewRunes runes.
func Preview(s string) string {
	n := 0
	for i := range s {
		if n == PreviewRunes {
			return s[:i]
		}
		n++
	}
	return s
}

// clean makes text storable in a PostgreSQL text column.
func clean(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	return strings.ReplaceAll(s, "\x00", "")
}

// cleanJSON makes a JSON record storable as jsonb, which rejects \u0000 and
// invalid UTF-8. The exact bytes always remain in the blob.
func cleanJSON(b []byte) []byte {
	if !utf8.Valid(b) {
		b = bytes.ToValidUTF8(b, []byte("\uFFFD"))
	}
	return bytes.ReplaceAll(b, []byte(`\u0000`), []byte(`\uFFFD`))
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return clean(s)
}

func nullInt(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

func nullID(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

// IsUniqueViolation reports a unique constraint error.
func IsUniqueViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}
