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
    preview        text NOT NULL DEFAULT '',
    text_size      int NOT NULL DEFAULT 0,
    raw            jsonb,
    line           text,
    has_media      boolean NOT NULL DEFAULT false,
    PRIMARY KEY (session_id, seq)
);
ALTER TABLE ledger.events ALTER COLUMN raw SET COMPRESSION lz4;
ALTER TABLE ledger.events ALTER COLUMN line SET COMPRESSION lz4;

-- Inline images moved out of raw (optional, [storage] extract_images).
-- In raw each one is replaced with data:<mime>;ledger-sha256,<hex>, and
-- events.has_media is set; ledger.inline_media puts the image back.
CREATE TABLE ledger.media (
    sha256     bytea PRIMARY KEY,
    mime       text NOT NULL,
    size_bytes int NOT NULL,
    data       bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
-- Images are already compressed.
ALTER TABLE ledger.media ALTER COLUMN data SET STORAGE EXTERNAL;

CREATE FUNCTION ledger.inline_media(t text) RETURNS text
LANGUAGE plpgsql STABLE AS $fn$
DECLARE
  m text[];
BEGIN
  FOR m IN SELECT regexp_matches(t, 'data:([A-Za-z0-9.+/-]+);ledger-sha256,([0-9a-f]{64})', 'g') LOOP
    t := replace(t, 'data:' || m[1] || ';ledger-sha256,' || m[2],
                 (SELECT 'data:' || m[1] || ';base64,' || translate(encode(data, 'base64'), E'\n', '')
                    FROM ledger.media WHERE sha256 = decode(m[2], 'hex')));
  END LOOP;
  RETURN t;
END
$fn$;

-- Content search. The document of a step is every string value of raw
-- except encrypted reasoning, structural keys and inline data: URLs
-- (images, whether kept inline or moved to ledger.media).
CREATE FUNCTION ledger.search_doc_full(raw jsonb) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
  SELECT CASE WHEN strpos(d, 'data:') = 0 THEN d
              ELSE regexp_replace(d, 'data:[A-Za-z0-9.+/-]+;(base64|ledger-sha256),[A-Za-z0-9+/=]*', '', 'g') END
    FROM (SELECT coalesce(string_agg(v #>> '{}', E'\n'), '') AS d
            FROM jsonb_path_query(raw,
              'strict $.** ? (@.type() == "object") .keyvalue()
                 ? (@.value.type() == "string"
                    && !(@.key == "encrypted_content" || @.key == "id" || @.key == "call_id"
                         || @.key == "type" || @.key == "status" || @.key == "role" || @.key == "timestamp")).value',
              '{}', true) AS v) x
$$;

-- A tsvector is limited to 1 MB, so the index covers the first part of a
-- step (100 000 characters); longer steps get their other parts in
-- ledger.event_parts.
CREATE FUNCTION ledger.search_doc(raw jsonb) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
  SELECT left(ledger.search_doc_full(raw), 100000)
$$;

-- The russian configuration stems Cyrillic words as Russian and ASCII words
-- as English.
CREATE FUNCTION ledger.search_tsv(raw jsonb) RETURNS tsvector
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
  SELECT to_tsvector('russian'::regconfig, ledger.search_doc(raw))
$$;

-- Kinds whose content is searched; keep in sync with ledger_api.find_sessions.
CREATE INDEX events_content_fts ON ledger.events USING gin (ledger.search_tsv(raw))
 WHERE kind IN ('user', 'assistant', 'thinking', 'tool_call', 'tool_output', 'note');

-- Parts 1.. of steps longer than 100 000 characters (part 0 is in
-- events_content_fts). Part n starts 200 characters before character
-- n * 100 000 so that phrases across a boundary are found.
CREATE TABLE ledger.event_parts (
    session_id uuid NOT NULL,
    seq        int NOT NULL,
    part       int NOT NULL,
    tsv        tsvector NOT NULL,
    PRIMARY KEY (session_id, seq, part),
    FOREIGN KEY (session_id, seq) REFERENCES ledger.events (session_id, seq) ON DELETE CASCADE
);
CREATE INDEX event_parts_fts ON ledger.event_parts USING gin (tsv);

CREATE FUNCTION ledger.part_text(doc text, part int) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
  SELECT CASE WHEN part = 0 THEN left(doc, 100000)
              ELSE substr(doc, part * 100000 - 199, 100200) END
$$;

-- Called after a session's events are written, with the seq of every
-- searchable record longer than 100 000 bytes.
CREATE FUNCTION ledger.fill_event_parts(sid uuid, seqs int[]) RETURNS int
LANGUAGE sql VOLATILE AS $$
  WITH ins AS (
    INSERT INTO ledger.event_parts (session_id, seq, part, tsv)
    SELECT e.session_id, e.seq, n, to_tsvector('russian'::regconfig, ledger.part_text(d.doc, n))
      FROM ledger.events e
      CROSS JOIN LATERAL (SELECT ledger.search_doc_full(e.raw) AS doc) d
      CROSS JOIN LATERAL generate_series(1, (length(d.doc) - 1) / 100000) AS n
     WHERE e.session_id = sid AND e.seq = ANY (seqs)
       AND e.kind IN ('user', 'assistant', 'thinking', 'tool_call', 'tool_output', 'note')
    RETURNING 1)
  SELECT count(*)::int FROM ins
$$;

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
       e.preview AS detail,
       e.text_size AS detail_size,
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
       coalesce(CASE WHEN e.has_media THEN ledger.inline_media(e.raw::text) ELSE e.raw::text END, e.line) AS line
  FROM ledger.events e
  JOIN ledger.source_files sf ON sf.id = e.source_file_id;

CREATE VIEW ledger_api.media AS
SELECT sha256, mime, size_bytes, data FROM ledger.media;

CREATE VIEW ledger_api.blob_chunks AS
SELECT b.sha256, b.size_bytes, b.content_encoding, c.n, c.data
  FROM ledger.blobs b
  JOIN ledger.blob_chunks c ON c.sha256 = b.sha256;

-- Session search for the CLI and external tools. query matches metadata
-- like ccbox (case-insensitive substring of title, id, start time, paths);
-- content is a web-style full-text query (words, "phrase", -word, or) over
-- step contents; contains is a case-insensitive substring of step contents
-- (no index: slow on large archives, best combined with other filters).
-- NULL or empty arguments are ignored. Rows come in result order (ord);
-- join ledger_api.sessions on session_id for the rest of the fields.
CREATE FUNCTION ledger_api.find_sessions(
    query       text DEFAULT NULL,
    content     text DEFAULT NULL,
    contains    text DEFAULT NULL,
    agent       text DEFAULT NULL,
    host        text DEFAULT NULL,
    project     text DEFAULT NULL,
    errors_only boolean DEFAULT false,
    lim         int DEFAULT 20,
    off         int DEFAULT 0)
RETURNS TABLE (ord int, session_id uuid, hits bigint, hit_seq int, snippet text)
LANGUAGE plpgsql STABLE AS $fn$
DECLARE
  by_content boolean := coalesce(content, '') <> '' OR coalesce(contains, '') <> '';
  sql text;
BEGIN
  sql := $q$
    WITH cand AS (
      SELECT s.id, s.last_event_at, s.agent, s.native_id
        FROM ledger.sessions s JOIN ledger.hosts h ON h.id = s.host_id
       WHERE ($1 = '' OR s.search_text LIKE '%' || ledger_api.like_escape(lower($1)) || '%')
         AND ($4 = '' OR s.agent = $4)
         AND ($5 = '' OR h.name = $5)
         AND ($6 = '' OR lower(coalesce(s.project_path, s.cwd, '')) LIKE '%' || ledger_api.like_escape(lower($6)) || '%')
         AND (NOT $7 OR s.tool_calls_error > 0))$q$;
  IF by_content THEN
    IF coalesce(content, '') <> '' THEN
      -- Steps whose first part (expression index) or a later part
      -- (event_parts) matches.
      sql := sql || $q$,
    matched AS (
      SELECT e.session_id, e.seq
        FROM ledger.events e
       WHERE e.session_id IN (SELECT id FROM cand)
         AND e.kind IN ('user', 'assistant', 'thinking', 'tool_call', 'tool_output', 'note')
         AND ledger.search_tsv(e.raw) @@ websearch_to_tsquery('russian', $2)
      UNION
      SELECT p.session_id, p.seq
        FROM ledger.event_parts p
       WHERE p.session_id IN (SELECT id FROM cand)
         AND p.tsv @@ websearch_to_tsquery('russian', $2))$q$;
    END IF;
    sql := sql || $q$,
    hit AS (
      SELECT e.session_id, count(*) AS hits, max(e.seq) AS hit_seq
        FROM ledger.events e$q$;
    IF coalesce(content, '') <> '' THEN
      sql := sql || $q$
        JOIN matched m ON m.session_id = e.session_id AND m.seq = e.seq$q$;
    END IF;
    sql := sql || $q$
       WHERE e.session_id IN (SELECT id FROM cand)
         AND e.kind IN ('user', 'assistant', 'thinking', 'tool_call', 'tool_output', 'note')$q$;
    IF coalesce(contains, '') <> '' THEN
      sql := sql || $q$
         AND ledger.search_doc_full(e.raw) ILIKE '%' || ledger_api.like_escape($3) || '%'$q$;
    END IF;
    sql := sql || $q$
       GROUP BY e.session_id),
    page AS (
      SELECT row_number() OVER (ORDER BY c.last_event_at DESC NULLS LAST, c.agent, c.native_id)::int AS ord,
             c.id, hit.hits, hit.hit_seq
        FROM cand c JOIN hit ON hit.session_id = c.id
       ORDER BY 1 LIMIT $8 OFFSET $9)
    SELECT p.ord, p.id, p.hits, p.hit_seq,
           CASE WHEN $2 <> '' THEN ledger_api.content_snippet(e.raw, e.session_id, e.seq, $2)
                ELSE ledger_api.excerpt(ledger.search_doc_full(e.raw), $3) END
      FROM page p
      JOIN ledger.events e ON e.session_id = p.id AND e.seq = p.hit_seq
     ORDER BY p.ord$q$;
  ELSE
    sql := sql || $q$
    SELECT row_number() OVER (ORDER BY c.last_event_at DESC NULLS LAST, c.agent, c.native_id)::int,
           c.id, NULL::bigint, NULL::int, NULL::text
      FROM cand c
     ORDER BY 1 LIMIT $8 OFFSET $9$q$;
  END IF;
  RETURN QUERY EXECUTE sql USING coalesce(query, ''), coalesce(content, ''), coalesce(contains, ''),
    coalesce(agent, ''), coalesce(host, ''), coalesce(project, ''), coalesce(errors_only, false),
    coalesce(lim, 20), coalesce(off, 0);
END
$fn$;

-- A highlighted fragment of the part of a step where a full-text query
-- matches.
CREATE FUNCTION ledger_api.content_snippet(raw jsonb, sid uuid, sq int, query text) RETURNS text
LANGUAGE plpgsql STABLE AS $fn$
DECLARE
  q   tsquery := websearch_to_tsquery('russian', query);
  doc text := ledger.search_doc_full(raw);
  n   int := 0;
BEGIN
  IF NOT to_tsvector('russian'::regconfig, ledger.part_text(doc, 0)) @@ q THEN
    SELECT min(part) INTO n FROM ledger.event_parts
     WHERE session_id = sid AND seq = sq AND tsv @@ q;
  END IF;
  RETURN ts_headline('russian', ledger.part_text(doc, coalesce(n, 0)), q,
                     'MaxWords=24, MinWords=10, MaxFragments=1, StartSel=«, StopSel=»');
END
$fn$;

CREATE FUNCTION ledger_api.like_escape(s text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
  SELECT replace(replace(replace(s, '\', '\\'), '%', '\%'), '_', '\_')
$$;

-- A one-line excerpt around the first case-insensitive match of needle.
CREATE FUNCTION ledger_api.excerpt(doc text, needle text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
  SELECT regexp_replace(
           substr(doc, greatest(strpos(lower(doc), lower(needle)) - 60, 1), length(needle) + 120),
           '\s+', ' ', 'g')
$$;
