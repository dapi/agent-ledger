package store

import (
	"context"
	"time"
)

// StatusRow is the coverage of one host and agent.
type StatusRow struct {
	Host        string     `json:"host"`
	Agent       string     `json:"agent"`
	Sessions    int64      `json:"sessions"`
	Files       int64      `json:"files"`
	StoredBytes int64      `json:"stored_bytes"`
	PrunedFiles int64      `json:"pruned_files"`
	PrunedBytes int64      `json:"pruned_bytes"`
	LastSync    *time.Time `json:"last_sync"`
}

// Status returns coverage per host and agent.
func (s *Store) Status(ctx context.Context) ([]StatusRow, error) {
	rows, err := s.Pool.Query(ctx, `
		WITH latest AS (
			SELECT DISTINCT ON (source_file_id) source_file_id, size_bytes
			  FROM ledger.file_snapshots ORDER BY source_file_id, collected_at DESC, id DESC),
		files AS (
			SELECT sf.host_id, sf.agent,
			       count(*) AS files,
			       coalesce(sum(l.size_bytes), 0) AS stored_bytes,
			       count(*) FILTER (WHERE sf.local_state = 'pruned') AS pruned_files,
			       coalesce(sum(l.size_bytes) FILTER (WHERE sf.local_state = 'pruned'), 0) AS pruned_bytes,
			       max(sf.last_seen_at) AS last_sync
			  FROM ledger.source_files sf LEFT JOIN latest l ON l.source_file_id = sf.id
			 GROUP BY sf.host_id, sf.agent),
		sess AS (
			SELECT host_id, agent, count(*) AS sessions FROM ledger.sessions GROUP BY host_id, agent)
		SELECT h.name, f.agent, coalesce(s.sessions, 0), f.files, f.stored_bytes, f.pruned_files, f.pruned_bytes, f.last_sync
		  FROM files f JOIN ledger.hosts h ON h.id = f.host_id
		  LEFT JOIN sess s ON s.host_id = f.host_id AND s.agent = f.agent
		 ORDER BY h.name, f.agent`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StatusRow
	for rows.Next() {
		var r StatusRow
		if err := rows.Scan(&r.Host, &r.Agent, &r.Sessions, &r.Files, &r.StoredBytes, &r.PrunedFiles, &r.PrunedBytes, &r.LastSync); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
