---
title: Database Schema
doc_kind: engineering
doc_function: canonical
purpose: "Каноничная спецификация схемы PostgreSQL agent-ledger, контракта чтения для внешних инструментов и поискового индекса."
derived_from:
  - ../prd/PRD-001-session-ledger.md
  - ../adr/ADR-001-session-step-storage.md
  - ccbox-integration.md
  - ../adr/ADR-002-embedding-model.md
status: active
audience: humans_and_agents
---

# Database Schema

Требования: PostgreSQL 16+ с расширением `pgvector`. Схема создаётся командой
`agent-ledger migrate`. Решение о хранении шагов — в
[ADR-001](../adr/ADR-001-session-step-storage.md).

Источник правды — точные байты файлов (`blobs`, `blob_chunks`). Таблицы
`sessions`, `events` и `chunks` — производные и пересобираются командой
`reindex`.

## Схема `ledger`: хранение

### `hosts` — машины

| Колонка | Тип | Смысл |
| --- | --- | --- |
| `id` | `bigserial` PK | |
| `name` | `text` unique | имя машины (`--host` или hostname) |
| `os`, `arch` | `text` | ОС и архитектура при последнем запуске |
| `first_seen_at`, `last_seen_at` | `timestamptz` | |

### `blobs`, `blob_chunks` — точные байты файлов

| Колонка | Тип | Смысл |
| --- | --- | --- |
| `blobs.sha256` | `bytea` PK | хеш всего файла |
| `blobs.size_bytes` | `bigint` | размер всего файла |
| `blobs.chunk_count` | `int` | |
| `blobs.content_encoding` | `text` | как файл хранит сам агент: `identity`, `zstd`, … |
| `blob_chunks.(sha256, n)` | PK | номер части с нуля |
| `blob_chunks.data` | `bytea` | часть до 16 МиБ, TOAST `lz4` |

Одинаковые файлы хранятся один раз.

### `source_files` — файл на машине

| Колонка | Тип | Смысл |
| --- | --- | --- |
| `id` | `bigserial` PK | |
| `host_id`, `agent`, `path` | unique | откуда файл; путь абсолютный |
| `local_state` | `text` | `present`, `pruned`, `missing` |
| `first_seen_at`, `last_seen_at`, `pruned_at` | `timestamptz` | |

### `file_snapshots` — версии файла

Файл активной сессии растёт; каждая собранная версия — отдельная запись.

| Колонка | Тип | Смысл |
| --- | --- | --- |
| `id` | `bigserial` PK | |
| `source_file_id`, `blob_sha256` | unique вместе | |
| `size_bytes` | `bigint` | |
| `mtime`, `ctime`, `btime` | `timestamptz` | даты файла; `btime` — время создания, если ОС его отдаёт |
| `inode`, `mode` | `bigint`, `int` | |
| `collected_at`, `ingest_run_id` | | когда и каким запуском собрано |

### `sessions` — сессия агента

| Колонка | Тип | Смысл |
| --- | --- | --- |
| `id` | `uuid` PK | |
| `agent`, `host_id`, `native_id` | unique вместе | идентификатор сессии у агента |
| `agent_version` | `text` | версия агента, если есть в логе |
| `title` | `text` | |
| `cwd`, `project_path` | `text` | рабочая папка и корень проекта |
| `git_branch`, `git_commit`, `git_remote` | `text` | если есть в логе |
| `model` | `text` | основная модель |
| `parent_session_id` | `uuid` null | форк, resume или сабагент |
| `parent_kind` | `text` null | `fork`, `resume`, `subagent` |
| `started_at`, `ended_at`, `last_event_at` | `timestamptz` | |
| `event_count` | `int` | |
| `input_tokens`, `output_tokens`, `total_tokens` | `bigint` | |
| `tool_calls_total`, `tool_calls_error` | `int` | |
| `parser`, `parser_version` | `text`, `int` | каким адаптером разобрано |
| `meta` | `jsonb` | прочие метаданные, специфичные для агента |
| `updated_at` | `timestamptz` | |

### `session_files` — из каких файлов состоит сессия

| Колонка | Тип | Смысл |
| --- | --- | --- |
| `session_id`, `source_file_id` | PK | |
| `role` | `text` | `main`, `subagent`, `attachment`, `index` |

### `events` — шаги сессии

Одна строка на запись исходника (для JSONL — на строку). Виды совпадают с
таймлайном ccbox.

| Колонка | Тип | Смысл |
| --- | --- | --- |
| `session_id`, `seq` | PK | `seq` — порядок в сессии с нуля, курсор пагинации |
| `source_file_id`, `source_line_no` | | откуда взята запись; номер строки с 1 |
| `ts` | `timestamptz` null | |
| `kind` | `text` | `turn`, `user`, `assistant`, `thinking`, `tool_call`, `tool_output`, `token_count`, `note`, `meta` |
| `turn_id`, `call_id`, `tool_name` | `text` null | |
| `is_error` | `bool` null | для `tool_output` |
| `summary` | `text` | короткая строка для списка |
| `text` | `text` | полный текст шага |
| `raw` | `jsonb` | исходная запись целиком |

`meta` — запись, которую адаптер не классифицировал; она всё равно хранится.

### `chunks` — поисковый индекс

Фрагменты для поиска. Обычно фрагмент — ход (`turn`): сообщение пользователя и
ответ; длинные выводы инструментов режутся.

| Колонка | Тип | Смысл |
| --- | --- | --- |
| `id` | `bigserial` PK | |
| `session_id`, `seq_from`, `seq_to` | | диапазон шагов |
| `text` | `text` | |
| `tsv` | `tsvector` generated | полнотекстовый поиск, GIN |
| `embedding` | `vector(1024)` null | HNSW, косинусная мера |
| `embedding_model` | `text` | |
| `created_at` | `timestamptz` | |

Размерность 1024 и модель по умолчанию — в
[ADR-002](../adr/ADR-002-embedding-model.md). Смена модели той же размерности
не требует миграции: эмбеддинги пересчитываются `index --rebuild`.

### Служебные таблицы

- `ingest_runs` — запуски: машина, версия, аргументы, время, счётчики, ошибка.
- `prune_log` — удалённые файлы: `source_file_id`, `snapshot_id`, `sha256`,
  `size_bytes`, `pruned_at`, `ingest_run_id`.
- `schema_migrations` — версия схемы.

## Контракт чтения: `ledger_api`

Внешние инструменты читают только схему `ledger_api` под ролью
`agent_ledger_reader`. Представления стабильны: несовместимые изменения
требуют новой версии схемы (`ledger_api_v2`).

| Объект | Что отдаёт |
| --- | --- |
| `ledger_api.sessions` | `session_id`, `engine` (= `agent`), `native_id`, `host`, `project_path`, `cwd`, `title`, `model`, `started_ts`, `last_event_ts`, `parent_session_id`, `size_bytes`, `file_modified`, `source_paths`, `local_state`, счётчики токенов и вызовов |
| `ledger_api.timeline` | `session_id`, `index` (= `seq`), `kind`, `summary`, `detail` (= `text`), `timestamp`, `error`, `turn_id`, `call_id`, `tool_name`, `source_line_no` |
| `ledger_api.session_log` | `session_id`, `source_path`, `line_no`, `line` (`raw::text`) — текст лога для материализации в кэш клиента |
| `ledger_api.blob_chunks` | точные байты файла по частям, для побайтного восстановления |
| `ledger_api.search_text(query, filters)` | полнотекстовый поиск: `session_id`, `seq_from`, `seq_to`, `score`, `snippet` |
| `ledger_api.search_vector(embedding, filters)` | то же по готовому вектору запроса |

Гибридный поиск с эмбеддингом запроса делает `agent-ledger search --json`:
клиенту не нужен доступ к модели эмбеддингов.

Поля `sessions` и `timeline` — надмножество `SessionSummary`, удалённого
`Session` и `TimelineItem` ccbox (см.
[ccbox-integration.md](ccbox-integration.md)).

## Доступ и безопасность

- Сессии хранятся без маскирования. База считается секретной: доступ только по
  отдельным ролям, соединение по TLS.
- Роли: `agent_ledger_owner` (миграции), `agent_ledger_writer` (сбор с машин),
  `agent_ledger_reader` (только `ledger_api`).
