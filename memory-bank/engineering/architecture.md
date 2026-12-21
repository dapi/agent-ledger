---
title: Engineering Architecture Patterns
doc_kind: engineering
doc_function: canonical
purpose: "Каноничное место для архитектурных правил реализации: code/module boundaries, runtime patterns, concurrency, error handling и configuration ownership."
derived_from:
  - ../dna/governance.md
  - ../domain/context-map.md
status: active
audience: humans_and_agents
---

# Engineering Architecture Patterns

Язык — Go. Утилита — один статический бинарник `agent-ledger`. Схема базы —
[database-schema.md](database-schema.md), команды — [cli.md](cli.md).

## Module Boundaries

| Пакет | Владеет | Не зависит напрямую от |
| --- | --- | --- |
| `cmd/agent-ledger` | разбор аргументов, вывод | SQL и форматов агентов |
| `internal/adapter` | интерфейс адаптера, реестр, общая модель `Session`/`Event` | PostgreSQL |
| `internal/adapters/<agent>` | обнаружение и разбор сессий одного агента | других адаптеров, PostgreSQL |
| `internal/collector` | `scan`, `sync`: снимки, хеши, идемпотентная загрузка | форматов агентов |
| `internal/store` | SQL, миграции, транзакции | форматов агентов |
| `internal/pruner` | проверка копии и удаление файлов | форматов агентов |
| `internal/search` | фрагменты, эмбеддинги, гибридный поиск | форматов агентов |

## Контракт адаптера

Каждый агент — отдельный пакет в `internal/adapters/<agent>`, который
регистрирует себя в реестре. Новый агент подключается добавлением пакета и
одной строки импорта; остальной код не меняется.

```go
type Adapter interface {
    // Name — стабильный идентификатор: "codex", "claude", "pi", "kimi".
    Name() string
    // Version растёт при изменении разбора; от неё зависит reindex.
    Version() int
    // DefaultRoots — каталоги поиска по умолчанию на этой ОС.
    DefaultRoots(env Env) []string
    // Discover находит сессии: одна сессия может состоять из нескольких файлов.
    Discover(ctx context.Context, roots []string) iter.Seq2[SessionSource, error]
    // Parse потоково разбирает файлы сессии в общую модель.
    Parse(ctx context.Context, src SessionSource, open OpenFunc) (SessionInfo, iter.Seq2[Event, error])
}
```

- `SessionSource` — ключ сессии у агента и список файлов с ролями (`main`,
  `subagent`, `attachment`, `index`).
- `OpenFunc` открывает файл из диска или из `blob_chunks`, поэтому `Parse`
  одинаково работает для `sync` и `reindex`. Распаковку форматов вроде `.zst`
  делает адаптер.
- `Event` несёт `kind` из общего набора, `source_line_no` и исходную запись.
  Запись, которую адаптер не понимает, возвращается с видом `meta`, а не
  отбрасывается.
- Адаптер не пишет в базу и не удаляет файлы.
- Источники, которые не являются файлами (например, SQLite-база агента),
  адаптер отдаёт как снимок-файл; правило удаления для них задаётся отдельно.

Каждый адаптер покрыт тестами на синтетических сессиях в
`internal/adapters/<agent>/testdata`.

## Поток данных

1. `scan`: адаптеры находят файлы; коллектор сравнивает размер, `mtime` и хеш со
   снимками в базе.
2. `sync`: новые байты пишутся в `blob_chunks`, затем в одной транзакции
   создаются снимок, сессия и шаги. Повторная загрузка того же sha256 ничего не
   меняет.
3. `index`: новые фрагменты получают эмбеддинги.
4. `prune`: см. правила в [cli.md](cli.md#правила-prune).

## Concurrency And Critical Sections

- Одновременно на машине работает один процесс сбора: блокировка в каталоге
  состояния пользователя.
- Разные машины пишут параллельно; уникальность обеспечивают ключи
  `(host_id, agent, path)` и `(source_file_id, blob_sha256)`.
- Файл, изменившийся во время чтения (хеш до и после не совпал), пропускается
  до следующего запуска.

## Error Handling

Ошибка одного файла не останавливает запуск: она пишется в `ingest_runs`, а
команда завершается кодом `3`.
