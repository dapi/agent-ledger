package store

import (
	"context"
	"time"
)

// SearchParams selects sessions; empty fields are ignored. See
// ledger_api.find_sessions for the matching rules.
type SearchParams struct {
	Query      string // metadata substring, like ccbox
	Content    string // full-text query over step contents
	Contains   string // substring of step contents (no index)
	Agent      string
	Host       string
	Project    string
	ErrorsOnly bool
	Limit      int
	Offset     int
}

// SearchHit is one found session.
type SearchHit struct {
	SessionID   string     `json:"session_id"`
	Agent       string     `json:"engine"`
	NativeID    string     `json:"native_id"`
	Host        string     `json:"host"`
	ProjectPath *string    `json:"project_path"`
	Cwd         *string    `json:"cwd"`
	Title       *string    `json:"title"`
	StartedAt   *time.Time `json:"started_ts"`
	LastEventAt *time.Time `json:"last_event_ts"`
	SizeBytes   *int64     `json:"size_bytes"`
	LocalState  *string    `json:"local_state"`
	EventCount  int        `json:"event_count"`
	ToolErrors  int        `json:"tool_calls_error"`
	Hits        *int64     `json:"hits,omitempty"`
	HitSeq      *int       `json:"hit_index,omitempty"`
	Snippet     *string    `json:"snippet,omitempty"`
}

// Search runs ledger_api.find_sessions, the same contract external tools use.
func (s *Store) Search(ctx context.Context, p SearchParams) ([]SearchHit, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT s.session_id::text, s.engine, s.native_id, s.host, s.project_path, s.cwd, s.title,
		       s.started_ts, s.last_event_ts, s.size_bytes, s.local_state, s.event_count, s.tool_calls_error,
		       f.hits, f.hit_seq, f.snippet
		  FROM ledger_api.find_sessions($1, $2, $3, $4, $5, $6, $7, $8, $9) f
		  JOIN ledger_api.sessions s USING (session_id)
		 ORDER BY f.ord`,
		p.Query, p.Content, p.Contains, p.Agent, p.Host, p.Project, p.ErrorsOnly, p.Limit, p.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SearchHit{}
	for rows.Next() {
		var h SearchHit
		if err := rows.Scan(&h.SessionID, &h.Agent, &h.NativeID, &h.Host, &h.ProjectPath, &h.Cwd, &h.Title,
			&h.StartedAt, &h.LastEventAt, &h.SizeBytes, &h.LocalState, &h.EventCount, &h.ToolErrors,
			&h.Hits, &h.HitSeq, &h.Snippet); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
