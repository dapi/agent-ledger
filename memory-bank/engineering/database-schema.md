---
title: Database Schema
doc_kind: engineering
doc_function: canonical
purpose: "Каноничная спецификация схемы PostgreSQL agent-ledger и контракта чтения для внешних инструментов."
derived_from:
  - ../prd/PRD-001-session-ledger.md
  - ../adr/ADR-001-session-step-storage.md
  - ccbox-integration.md
status: active
audience: humans_and_agents
---

# Database Schema

Требования: PostgreSQL 16+ с расширением `pg_trgm`. Схема создаётся командой
`agent-ledger migrate`. Решение о хранении шагов — в
[ADR-001](../adr/ADR-001-session-step-storage.md).

Источник правды — точные байты файлов (`blobs`, `blob_chunks`). Таблицы
`sessions`, `events` и `event_docs` — производные. Загрузка изменившейся
сессии заменяет её шаги и поисковые документы в одной транзакции.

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
| `preview` | `text` | начало текста шага, до 4096 символов: сообщение, аргументы вызова, вывод инструмента |
| `text_size` | `int` | размер полного текста шага в байтах; больше длины `preview` — текст обрезан |
| `raw` | `jsonb` | исходная запись целиком |
| `line` | `text` null | исходная строка, если она не является JSON |
| `has_media` | `bool` | картинки записи вынесены в `media`, см. ниже |

`meta` — запись, которую адаптер не классифицировал; она всё равно хранится.

`preview` используется для ленты шагов. Для поиска служит отдельный текст
из выбранных полей `raw`, см. [поиск по содержимому](#поиск-по-содержимому).

`raw` пуст в двух случаях: запись не является JSON (она лежит в `line`) или
длиннее 128 МиБ (jsonb ограничен ~255 МБ). Точные байты в обоих случаях
остаются в `blob_chunks`. При записи в `raw`, `preview` и `line` недопустимые
для PostgreSQL `\u0000` и неверный UTF-8 заменяются на `U+FFFD`.

### Поиск сессий

Колонка `sessions.search_text` (`text`, обновляется вместе с сессией) содержит
в нижнем регистре название, `native_id`, `started_at` в RFC 3339, пути
исходных файлов, `cwd` и `project_path`. Индекс — GIN с `gin_trgm_ops`, чтобы
поиск подстроки (`LIKE '%…%'`) не перебирал все строки. Правила поиска — в
[cli.md](cli.md#поиск).

### Поиск по содержимому

По [ADR-003](../adr/ADR-003-content-search-storage.md) таблица
`ledger.event_docs` хранит по строке на каждую часть индексируемого шага.

| Колонка | Тип | Назначение |
| --- | --- | --- |
| `session_id`, `seq` | `uuid`, `int` | FK на `ledger.events(session_id, seq)` с `ON DELETE CASCADE` |
| `part` | `int` | Номер части с нуля, вместе с `session_id` и `seq` образует первичный ключ |
| `doc` | `text` | Исходный текст части для выдержек и полнотекстового поиска |
| `folded` | `text` | Хранимая вычисляемая колонка `lower(doc)`, GIN `event_docs_trgm` с `gin_trgm_ops` |
| `tsv` | `tsvector` | Хранимая вычисляемая колонка `to_tsvector('russian', doc)`, GIN `event_docs_fts` |

После записи шагов `Store.Ingest` вызывает `ledger.fill_event_docs(session_id)`.
В поиск входят `user`, `assistant`, `thinking`, `tool_call`, `tool_output` и
`note` с `raw IS NOT NULL`. Служебные записи, включая `meta` и сжатую
историю `compacted`, пропускаются. Удаление сессии каскадно удаляет её шаги
и все их части.

`ledger.search_doc_full(raw)` собирает строковые значения записи, исключая
`encrypted_content`, `id`, `call_id`, `type`, `status`, `role` и `timestamp`.
Встроенные данные `data:…` и ссылки на вынесенные картинки удаляются из
текста. Для ограничения размера `tsvector` часть 0 содержит до 100 000
символов. Каждая следующая содержит последние 200 символов предыдущей
и до 100 000 новых. Граница считается в символах, включая кириллицу.

`ledger_api.find_sessions` проверяет `tsv @@ websearch_to_tsquery('russian', …)`
и буквальную подстроку по `folded LIKE '%' || ledger_api.like_escape(lower(contains)) || '%'`.
Колонка и запрос приводятся к нижнему регистру по правилам локали базы.
При перепроверке кандидатов GIN используется готовый `folded`. Если подстрока
длиннее перекрытия, для составных шагов дополнительно проверяется весь текст
после склейки и приведения к нижнему регистру.
`ledger.step_doc` соединяет сохранённые части по порядку, убирая перекрытие.
Эта же функция возвращает контекст для выдержки в исходном регистре.

Оба фильтра должны совпасть в одном шаге, возможно в разных частях.
Шаг учитывается один раз. Для полнотекстовой выдержки последнего совпавшего
шага `ledger_api.content_snippet` берёт первую подходящую часть. Поиск
и выдержки обходятся без чтения `events.raw`.

Таблица фрагментов и векторный индекс — эпик
[EP-001](../epics/EP-001-vector-search/README.md).

### Картинки

Агенты кладут картинки (скриншоты, вложения) прямо в записи строкой
`data:image/…;base64,…`. С настройкой `[storage] extract_images = true` (по
умолчанию выключена) каждая картинка при загрузке сохраняется один раз в
`ledger.media`, а в `raw` на её месте остаётся ссылка
`data:<mime>;ledger-sha256,<hex>`; у шага ставится `has_media`.

| Колонка `media` | Тип | Смысл |
| --- | --- | --- |
| `sha256` | `bytea` PK | хеш декодированных байтов, повторы хранятся один раз |
| `mime` | `text` | `image/png`, `image/jpeg`, … |
| `size_bytes` | `int` | |
| `data` | `bytea` | байты картинки, без сжатия базой (`STORAGE EXTERNAL`) |

- Выносятся только картинки, чей base64 кодируется обратно в тот же текст;
  поэтому `ledger.inline_media` восстанавливает запись в точности. Остальные
  остаются в `raw` как есть.
- Запись, в тексте которой уже есть строка вида ссылки, не трогается, чтобы
  восстановление не изменило её текст.
- Картинки короче 256 символов base64 не выносятся.
- Байты исходного файла в `blob_chunks` от этой настройки не зависят.
- Включение настройки действует на сессии, загруженные после него.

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
| `ledger_api.timeline` | `session_id`, `index` (= `seq`), `kind`, `summary`, `detail` (= `preview`), `detail_size` (= `text_size`), `timestamp`, `error`, `turn_id`, `call_id`, `tool_name`, `source_line_no` |
| `ledger_api.session_log` | `session_id`, `source_path`, `line_no`, `line` (`raw::text` с возвращёнными на место картинками, для не-JSON записей — исходная строка) — текст лога для материализации в кэш клиента |
| `ledger_api.media` | вынесенные картинки: `sha256`, `mime`, `size_bytes`, `data` |
| `ledger_api.blob_chunks` | точные байты файла по частям, для побайтного восстановления |
| `ledger_api.find_sessions(query, content, contains, agent, host, project, errors_only, lim, off)` | поиск сессий по правилам [cli.md](cli.md#поиск): `ord`, `session_id`, `hits`, `hit_seq`, `snippet`; остальные поля — соединением с `ledger_api.sessions` по `session_id` |

Поля `sessions` и `timeline` — надмножество `SessionSummary`, удалённого
`Session` и `TimelineItem` ccbox (см.
[ccbox-integration.md](ccbox-integration.md)).

## Доступ и безопасность

- Сессии хранятся без маскирования. База считается секретной: доступ только по
  отдельным ролям, соединение по TLS.
- Роли: `agent_ledger_owner` (миграции), `agent_ledger_writer` (сбор с машин),
  `agent_ledger_reader` (только `ledger_api`).
