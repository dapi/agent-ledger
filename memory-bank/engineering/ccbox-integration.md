---
title: ccbox Integration Notes
doc_kind: engineering
doc_function: canonical
purpose: "Фиксирует, как устроен ccbox и что из этого следует для контракта чтения agent-ledger. Читать перед изменением схемы чтения или формата событий."
derived_from:
  - ../prd/PRD-001-session-ledger.md
status: draft
audience: humans_and_agents
---

# ccbox Integration Notes

[ccbox](https://github.com/aileron-tech/ccbox) — TUI и CLI на Rust для просмотра
сессий Codex, Claude, Gemini и OpenCode. Наблюдения ниже сделаны по коммиту
`84f5997` (2026-11-19) и версии 0.1.23. Это не контракт ccbox: при изменениях
upstream документ нужно перепроверить.

## Как ccbox видит сессии

- Источники подключаются через trait `SessionProvider`
  (`packages/ccbox/src/infra/providers.rs`): `scan`, `load_timeline`,
  `load_last_output`, `delete_sessions`, `watch_targets`. Набор провайдеров
  жёстко задан в `ProviderRegistry::new_default`; движки — enum
  `SessionEngine { Codex, Claude, Gemini, OpenCode }`.
- Сессия в списке — `SessionSummary` (`domain/types.rs`): `engine`, `id`, `cwd`,
  `started_at_rfc3339`, `log_path`, `title`, `file_size_bytes`,
  `file_modified`. Проекты группируются по `cwd`.
- Источник сессии — `SessionSource::FileLog { path }` или
  `SessionSource::ProviderNative { key }`.
- Таймлайн — список `TimelineItem` (`domain/timeline.rs`): `kind`, `turn_id`,
  `call_id`, `source_line_no` (номер строки JSONL в исходнике), `timestamp`,
  `summary`, `detail`. Виды: `turn`, `user`, `assistant`, `thinking`,
  `tool_call`, `tool_output`, `token_count`, `note`.
- Таймлайн строится собственными парсерами ccbox из исходного JSONL-файла
  агента; нормализованные данные ccbox не хранит.

## Прецедент: источник в базе данных

OpenCode хранит сессии в SQLite. ccbox читает его строки и **материализует**
сессию в JSONL-файл формата Codex в своём кэше `~/.ccbox`
(`infra/opencode.rs`: `prepare_session_log_path`,
`ensure_opencode_session_cache`, `build_codex_jsonl_values`), проверяя свежесть
кэша по времени обновления сессии. Дальше работает обычный парсер Codex.

Тот же путь подходит для agent-ledger: провайдер ccbox читает список сессий из
PostgreSQL и материализует исходный лог из базы в кэш.

## Удалённый режим

`ccbox serve` отдаёт JSON-RPC: `projects.list`, `sessions.list`,
`sessions.listAll`, `sessions.getTimeline { session_id, limit, cursor }`,
`sessions.subscribeTimeline`. Таймлайн отдаётся постранично по курсору; элемент
содержит `index`, `kind`, `summary`, `detail`, `timestamp`, `error`,
`skill_id`. Сессия содержит `session_id`, `engine`, `project_path`, `title`,
`started_ts`, `model`, `cwd`.

## Следствия для agent-ledger

1. **Список сессий** — представление с полями-надмножеством `SessionSummary` и
   удалённого `Session` плюс происхождение (машина, путь, даты файла).
2. **Точный исходный лог** должен читаться из базы обычным SQL, без
   распаковки на стороне клиента, чтобы ccbox мог материализовать его в кэш и
   использовать свои парсеры для Codex, Claude и Gemini.
3. **Нормализованный таймлайн** нужен для агентов, которых ccbox не умеет
   разбирать (pi, Kimi и другие). Виды событий agent-ledger совпадают с видами
   ccbox, а порядок задаётся целым `seq`, пригодным как курсор пагинации.
4. **Поиск** ccbox пока только в планах (`ROADMAP.md`: unified и full-text
   search). agent-ledger даёт полнотекстовый и векторный поиск, и ccbox может
   использовать его вместо собственного индекса.

Сам контракт чтения описан в [database-schema.md](database-schema.md#контракт-чтения-ledger_api).

## Статус интеграции

- Автор ccbox согласен на интеграцию (2026-12-21). Доработка ccbox сейчас не
  входит в работу: agent-ledger обеспечивает только возможность — контракт
  `ledger_api` и `agent-ledger search --json`, достаточные для будущего
  провайдера ccbox.
- Как ccbox покажет движки, которых нет в его enum (`pi`, `kimi`), решает
  ccbox при реализации провайдера; agent-ledger отдаёт для них
  нормализованный таймлайн.
