package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Copy identifies the local bytes, never a caller-selected historical snapshot.
type Copy struct {
	Path string
	Size int64
	SHA  []byte
}

// CheckCopies reads and locks the latest snapshot and every chunk. For a
// prune, prepare stages the local files before the audit transaction commits.
// The caller may unlink staged files only after a successful commit.
func (s *Store) CheckCopies(ctx context.Context, host int64, agent string, files []Copy, run int64, prepare func() error) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	for _, f := range files {
		var source, snapshot, size, blobSize int64
		var sha []byte
		var count int
		err = tx.QueryRow(ctx, `SELECT id FROM ledger.source_files WHERE host_id=$1 AND agent=$2 AND path=$3 FOR UPDATE`, host, agent, f.Path).Scan(&source)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%s: not archived", f.Path)
		}
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT fs.id,fs.blob_sha256,fs.size_bytes,b.size_bytes,b.chunk_count
   FROM ledger.file_snapshots fs JOIN ledger.blobs b ON b.sha256=fs.blob_sha256
   WHERE source_file_id=$1 ORDER BY collected_at DESC,fs.id DESC LIMIT 1 FOR SHARE`, source).Scan(&snapshot, &sha, &size, &blobSize, &count)
		if err != nil {
			return fmt.Errorf("%s: latest snapshot: %w", f.Path, err)
		}
		if size != f.Size || blobSize != size || !bytes.Equal(sha, f.SHA) {
			return fmt.Errorf("%s: latest snapshot mismatch", f.Path)
		}
		rows, err := tx.Query(ctx, `SELECT n,data FROM ledger.blob_chunks WHERE sha256=$1 ORDER BY n FOR SHARE`, sha)
		if err != nil {
			return err
		}
		h := sha256.New()
		var total int64
		i := 0
		for rows.Next() {
			var n int
			var data []byte
			if err := rows.Scan(&n, &data); err != nil {
				rows.Close()
				return err
			}
			if n != i {
				rows.Close()
				return fmt.Errorf("%s: missing chunk %d", f.Path, i)
			}
			h.Write(data)
			total += int64(len(data))
			i++
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if i != count || total != size || !bytes.Equal(h.Sum(nil), sha) {
			return fmt.Errorf("%s: corrupt archive", f.Path)
		}
		if prepare != nil {
			if _, err = tx.Exec(ctx, `INSERT INTO ledger.prune_log(source_file_id,snapshot_id,sha256,size_bytes,ingest_run_id) VALUES($1,$2,$3,$4,$5)`, source, snapshot, sha, size, nullID(run)); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `UPDATE ledger.source_files SET local_state='pruned',pruned_at=now() WHERE id=$1`, source); err != nil {
				return err
			}
		}
	}
	if prepare != nil {
		if err := prepare(); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
