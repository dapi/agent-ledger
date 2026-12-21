-- Schema per memory-bank/engineering/database-schema.md.
CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE SCHEMA IF NOT EXISTS ledger;
CREATE SCHEMA IF NOT EXISTS ledger_api;

CREATE TABLE ledger.hosts (
    id            bigserial PRIMARY KEY,
    name          text NOT NULL UNIQUE,
    os            text,
    arch          text,
    first_seen_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE ledger.ingest_runs (
    id          bigserial PRIMARY KEY,
    host_id     bigint NOT NULL REFERENCES ledger.hosts(id),
    version     text NOT NULL,
    command     text NOT NULL,
    args        jsonb NOT NULL DEFAULT '{}',
    started_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    stats       jsonb NOT NULL DEFAULT '{}',
    errors      jsonb NOT NULL DEFAULT '[]'
);

-- The blobs row is written after all of its chunks: its presence means the
-- bytes are complete.
CREATE TABLE ledger.blobs (
    sha256           bytea PRIMARY KEY,
    size_bytes       bigint NOT NULL,
    chunk_count      int NOT NULL,
    content_encoding text NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE ledger.blob_chunks (
    sha256 bytea NOT NULL,
    n      int NOT NULL,
    data   bytea NOT NULL,
    PRIMARY KEY (sha256, n)
);
ALTER TABLE ledger.blob_chunks ALTER COLUMN data SET COMPRESSION lz4;

CREATE TABLE ledger.source_files (
    id            bigserial PRIMARY KEY,
    host_id       bigint NOT NULL REFERENCES ledger.hosts(id),
    agent         text NOT NULL,
    path          text NOT NULL,
    local_state   text NOT NULL DEFAULT 'present' CHECK (local_state IN ('present', 'pruned', 'missing')),
    first_seen_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at  timestamptz NOT NULL DEFAULT now(),
    pruned_at     timestamptz,
    UNIQUE (host_id, agent, path)
);

CREATE TABLE ledger.file_snapshots (
    id             bigserial PRIMARY KEY,
    source_file_id bigint NOT NULL REFERENCES ledger.source_files(id),
    blob_sha256    bytea NOT NULL REFERENCES ledger.blobs(sha256),
    size_bytes     bigint NOT NULL,
    mtime          timestamptz NOT NULL,
    ctime          timestamptz,
    btime          timestamptz,
    inode          bigint,
    mode           int,
    collected_at   timestamptz NOT NULL DEFAULT now(),
    ingest_run_id  bigint REFERENCES ledger.ingest_runs(id),
    UNIQUE (source_file_id, blob_sha256)
);

CREATE TABLE ledger.sessions (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    agent             text NOT NULL,
    host_id           bigint NOT NULL REFERENCES ledger.hosts(id),
    native_id         text NOT NULL,
    agent_version     text,
    title             text,
    cwd               text,
    project_path      text,
    git_branch        text,
    git_commit        text,
    git_remote        text,
    model             text,
    parent_session_id uuid REFERENCES ledger.sessions(id),
    parent_kind       text CHECK (parent_kind IN ('fork', 'resume', 'subagent')),
    started_at        timestamptz,
    ended_at          timestamptz,
    last_event_at     timestamptz,
    event_count       int NOT NULL DEFAULT 0,
    input_tokens      bigint,
    output_tokens     bigint,
    total_tokens      bigint,
    tool_calls_total  int NOT NULL DEFAULT 0,
    tool_calls_error  int NOT NULL DEFAULT 0,
    parser            text NOT NULL,
    parser_version    int NOT NULL,
    meta              jsonb NOT NULL DEFAULT '{}',
    search_text       text NOT NULL DEFAULT '',
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (agent, host_id, native_id)
);
CREATE INDEX sessions_search_trgm ON ledger.sessions USING gin (search_text gin_trgm_ops);
CREATE INDEX sessions_last_event ON ledger.sessions (last_event_at DESC);

CREATE TABLE ledger.session_files (
    session_id     uuid NOT NULL REFERENCES ledger.sessions(id) ON DELETE CASCADE,
    source_file_id bigint NOT NULL REFERENCES ledger.source_files(id),
    role           text NOT NULL CHECK (role IN ('main', 'subagent', 'attachment', 'index')),
    PRIMARY KEY (session_id, source_file_id)
);

CREATE TABLE ledger.events (
    session_id     uuid NOT NULL REFERENCES ledger.sessions(id) ON DELETE CASCADE,
    seq            int NOT NULL,
    source_file_id bigint NOT NULL REFERENCES ledger.source_files(id),
    source_line_no int,
    ts             timestamptz,
    kind           text NOT NULL CHECK (kind IN ('turn', 'user', 'assistant', 'thinking', 'tool_call', 'tool_output', 'token_count', 'note', 'meta')),
    turn_id        text,
    call_id        text,
    tool_name      text,
    is_error       boolean,
    summary        text NOT NULL DEFAULT '',
    text           text NOT NULL DEFAULT '',
    raw            jsonb,
    PRIMARY KEY (session_id, seq)
);
ALTER TABLE ledger.events ALTER COLUMN raw SET COMPRESSION lz4;
ALTER TABLE ledger.events ALTER COLUMN text SET COMPRESSION lz4;

CREATE TABLE ledger.prune_log (
    id             bigserial PRIMARY KEY,
    source_file_id bigint NOT NULL REFERENCES ledger.source_files(id),
    snapshot_id    bigint NOT NULL REFERENCES ledger.file_snapshots(id),
    sha256         bytea NOT NULL,
    size_bytes     bigint NOT NULL,
    pruned_at      timestamptz NOT NULL DEFAULT now(),
    ingest_run_id  bigint REFERENCES ledger.ingest_runs(id)
);

-- Read contract for external tools (ccbox and others).
CREATE VIEW ledger_api.sessions AS
SELECT s.id AS session_id,
       s.agent AS engine,
       s.native_id,
       h.name AS host,
       s.project_path,
       s.cwd,
       s.title,
       s.model,
       s.agent_version,
       s.git_branch,
       s.git_commit,
       s.git_remote,
       s.started_at AS started_ts,
       s.last_event_at AS last_event_ts,
       s.parent_session_id,
       s.parent_kind,
       s.event_count,
       s.input_tokens,
       s.output_tokens,
       s.total_tokens,
       s.tool_calls_total,
       s.tool_calls_error,
       f.size_bytes,
       f.file_modified,
       f.source_paths,
       f.local_state
  FROM ledger.sessions s
  JOIN ledger.hosts h ON h.id = s.host_id
  LEFT JOIN LATERAL (
        SELECT sum(fs.size_bytes)::bigint AS size_bytes,
               max(fs.mtime) AS file_modified,
               array_agg(sf.path ORDER BY sf.path) AS source_paths,
               min(sf.local_state) AS local_state
          FROM ledger.session_files x
          JOIN ledger.source_files sf ON sf.id = x.source_file_id
          LEFT JOIN LATERAL (
                SELECT size_bytes, mtime FROM ledger.file_snapshots
                 WHERE source_file_id = sf.id ORDER BY collected_at DESC, id DESC LIMIT 1
          ) fs ON true
         WHERE x.session_id = s.id
  ) f ON true;

CREATE VIEW ledger_api.timeline AS
SELECT e.session_id,
       e.seq AS "index",
       e.kind,
       e.summary,
       e.text AS detail,
       e.ts AS "timestamp",
       e.is_error AS error,
       e.turn_id,
       e.call_id,
       e.tool_name,
       e.source_line_no
  FROM ledger.events e;

CREATE VIEW ledger_api.session_log AS
SELECT e.session_id,
       sf.path AS source_path,
       e.source_line_no AS line_no,
       coalesce(e.raw::text, e.text) AS line
  FROM ledger.events e
  JOIN ledger.source_files sf ON sf.id = e.source_file_id;

CREATE VIEW ledger_api.blob_chunks AS
SELECT b.sha256, b.size_bytes, b.content_encoding, c.n, c.data
  FROM ledger.blobs b
  JOIN ledger.blob_chunks c ON c.sha256 = b.sha256;
