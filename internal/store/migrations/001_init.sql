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

-- One searchable document per step part (ADR-003). Keep each tsvector
-- below 1 MB. Part n > 0 includes the last 200 characters of part n - 1.
CREATE TABLE ledger.event_docs (
    session_id uuid NOT NULL,
    seq        int NOT NULL,
    part       int NOT NULL,
    doc        text NOT NULL,
    -- GIN rechecks candidates against this value. Keep doc for excerpts.
    folded     text GENERATED ALWAYS AS (lower(doc)) STORED NOT NULL,
    tsv        tsvector GENERATED ALWAYS AS (to_tsvector('russian'::regconfig, doc)) STORED NOT NULL,
    PRIMARY KEY (session_id, seq, part),
    FOREIGN KEY (session_id, seq) REFERENCES ledger.events (session_id, seq) ON DELETE CASCADE
);
CREATE INDEX event_docs_fts ON ledger.event_docs USING gin (tsv);
CREATE INDEX event_docs_trgm ON ledger.event_docs USING gin (folded gin_trgm_ops);

-- Ingest replaces the session's events (cascading to their documents)
-- before calling this function. Extract the JSON text only once per step.
CREATE FUNCTION ledger.fill_event_docs(sid uuid) RETURNS void
LANGUAGE sql VOLATILE AS $$
  WITH docs AS MATERIALIZED (
    SELECT seq, ledger.search_doc_full(raw) AS doc
      FROM ledger.events
     WHERE session_id = sid AND raw IS NOT NULL
       AND kind IN ('user', 'assistant', 'thinking', 'tool_call', 'tool_output', 'note')
  )
  INSERT INTO ledger.event_docs (session_id, seq, part, doc)
  SELECT sid, seq, n, CASE WHEN n = 0 THEN left(doc, 100000)
                           ELSE substr(doc, n * 100000 - 199, 100200) END
    FROM docs
    CROSS JOIN LATERAL generate_series(0, (length(doc) - 1) / 100000) AS n
$$;

-- Restore the exact substring context at a part boundary, without reading raw.
CREATE FUNCTION ledger.step_doc(sid uuid, sq int) RETURNS text
LANGUAGE sql STABLE PARALLEL SAFE AS $$
  SELECT string_agg(CASE WHEN part = 0 THEN doc ELSE substr(doc, 201) END, '' ORDER BY part)
    FROM ledger.event_docs
   WHERE session_id = sid AND seq = sq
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
-- step contents; contains is a case-insensitive substring of step contents.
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
    sql := sql || $q$,
    matched AS ($q$;
    IF coalesce(content, '') <> '' THEN
      sql := sql || $q$
      SELECT session_id, seq FROM ledger.event_docs
       WHERE tsv @@ websearch_to_tsquery('russian', $2)$q$;
      IF coalesce(contains, '') <> '' THEN
        -- The two predicates can match different parts of the same step.
        sql := sql || ' INTERSECT ';
      END IF;
    END IF;
    IF coalesce(contains, '') <> '' THEN
      sql := sql || $q$
      (SELECT session_id, seq FROM ledger.event_docs
        WHERE folded LIKE '%' || ledger_api.like_escape(lower($3)) || '%'
       UNION ALL
       -- Needles longer than the overlap can span several parts. Check
       -- those steps once, identified by the presence of part 1.
       SELECT session_id, seq FROM ledger.event_docs
        WHERE length($3) > 200 AND part = 1
          AND lower(ledger.step_doc(session_id, seq)) LIKE '%' || ledger_api.like_escape(lower($3)) || '%')$q$;
    END IF;
    sql := sql || $q$),
    hit AS (
      SELECT session_id, count(DISTINCT seq) AS hits, max(seq) AS hit_seq
        FROM matched
       WHERE session_id IN (SELECT id FROM cand)
       GROUP BY session_id),
    page AS (
      SELECT row_number() OVER (ORDER BY c.last_event_at DESC NULLS LAST, c.agent, c.native_id)::int AS ord,
             c.id, hit.hits, hit.hit_seq
        FROM cand c JOIN hit ON hit.session_id = c.id
       ORDER BY 1 LIMIT $8 OFFSET $9)
    SELECT p.ord, p.id, p.hits, p.hit_seq,
           CASE WHEN $2 <> '' THEN ledger_api.content_snippet(p.id, p.hit_seq, $2)
                ELSE ledger_api.excerpt(ledger.step_doc(p.id, p.hit_seq), $3) END
      FROM page p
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

-- Highlight the first matching part of the selected step.
CREATE FUNCTION ledger_api.content_snippet(sid uuid, sq int, query text) RETURNS text
LANGUAGE sql STABLE AS $$
  SELECT ts_headline('russian', doc, websearch_to_tsquery('russian', query),
                     'MaxWords=24, MinWords=10, MaxFragments=1, StartSel=«, StopSel=»')
    FROM ledger.event_docs
   WHERE session_id = sid AND seq = sq AND tsv @@ websearch_to_tsquery('russian', query)
   ORDER BY part LIMIT 1
$$;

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
