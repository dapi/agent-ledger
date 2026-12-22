---
title: "FT-002: Session Search"
doc_kind: feature
doc_function: canonical
purpose: "Canonical brief среза поиска: поиск по метаданным как в ccbox, полнотекстовый поиск и поиск подстроки по содержимому шагов прямо по events.raw, preview вместо полного текста шага."
derived_from:
  - ../../flows/feature.md
  - ../../flows/feature-requirements.md
  - ../../prd/PRD-001-session-ledger.md
  - ../../engineering/cli.md
  - ../../engineering/database-schema.md
  - ../../adr/ADR-001-session-step-storage.md
status: active
delivery_status: done
audience: humans_and_agents
must_not_define:
  - implementation_sequence
  - solution_space
---

# FT-002: Session Search

## What

### Requirements

| Requirement ID | Class | Normative statement | Source | Verification method |
| --- | --- | --- | --- | --- |
| `REQ-01` | functional | `search [query]` ищет подстроку без учёта регистра в названии, идентификаторе, времени начала и путях, с фильтрами `--agent`, `--host`, `--project`, `--errors-only`, порядком по последнему событию и страницами `--limit`/`--offset` | PRD-001 `G-06`, [cli.md](../../engineering/cli.md#поиск) | integration test |
| `REQ-02` | functional | `search --text` находит сессии по словам в содержимом шагов с учётом русских словоформ, фраз, исключений и `or` и показывает число совпавших шагов и выдержку | PRD-001 `G-06`, решение владельца 2026-12-22 | integration test |
| `REQ-03` | functional | `search --substring` находит подстроку без учёта регистра в содержимом шагов, в том числе за пределами `preview`; символы `%` и `_` ищутся буквально | решение владельца 2026-12-22 | integration test |
| `REQ-04` | functional | Зашифрованные рассуждения, встроенные картинки `data:…` и записи вида `meta` не находятся поиском по содержимому | [database-schema.md](../../engineering/database-schema.md#поиск-по-содержимому) | integration test |
| `REQ-05` | functional | Шаг хранит `preview` до 4096 символов и `text_size`; полный текст остаётся в `raw`, не-JSON строка — в `line` | решение владельца 2026-12-22 | integration test |
| `REQ-06` | functional | CLI и внешние инструменты получают одинаковый результат через `ledger_api.find_sessions` | PRD-001 `G-04` | inspection |
| `CON-01` | constraint | Тесты используют только синтетические сессии | `AGENTS.md` | inspection |

### Problem

Отдельная колонка с полным текстом шага дублировала содержимое `raw` и
занимала около четверти базы. Владельцу важен нормальный поиск по содержимому
сессий уже в первой версии, а векторный поиск остаётся отдельным эпиком.

### Outcome

| Metric ID | Metric | Baseline | Target | Measurement method |
| --- | --- | --- | --- | --- |
| `MET-01` | Объём базы к объёму исходников | 3,6 | меньше 3 | замер на выборке |
| `MET-02` | Время полнотекстового поиска на выборке | — | меньше 100 мс | замер на выборке |

### Scope

- Колонки `events.preview`, `events.text_size`, `events.line` вместо
  `events.text`.
- Функции `ledger.search_doc`, `ledger.search_tsv`, индекс
  `events_content_fts`.
- Функция `ledger_api.find_sessions` и команда `search`.

### Non-Scope

- Векторный и гибридный поиск — [EP-001](../../epics/EP-001-vector-search/README.md).
- Ранжирование по релевантности: порядок — по последнему событию, как в ccbox.
- Отдельное хранение картинок из сессий.

## Design Requirement Decision

| Decision | Reason | Downstream owner |
| --- | --- | --- |
| `Design required: no` | Схема и правила поиска зафиксированы в `engineering/` | none |

## Evidence

- `EVID-01` `go test ./...` с `AGENT_LEDGER_TEST_DSN`: `REQ-01`–`REQ-05`
  покрыты `TestSearch` в `internal/cli/cli_integration_test.go`.
- `EVID-02` Замер на выборке реальных сессий Codex (2026-12-22, временная
  локальная база, данные не покидали машину): 66 файлов, 1,2 ГиБ, 167 423
  шага.

  | | С полным `text` | С `preview` |
  | --- | --- | --- |
  | База | 4,58 ГБ | 3,46 ГБ |
  | `events` с индексами | 3,28 ГБ | 2,17 ГБ |
  | Индекс поиска по содержимому | — | 45 МБ |
  | Объём к исходникам | 3,6 | 2,9 |

  Время ответа `search` (CLI, включая запуск): по словам 19–30 мс, точная фраза
  0,4 с, подстрока по всей выборке 1,2 с, по метаданным 14 мс. Подстрока по
  всем 12 ГБ сессий Codex одной машины оценочно — около 15 с.
- `EVID-03` Тот же замер показал шум, исключённый из поиска: около 1,7 ГБ
  картинок в base64 внутри записей (с повторами в `compacted`) и 85 МБ
  зашифрованных рассуждений.

## Validation Profile Decision

Integration-тесты против временного кластера PostgreSQL
(`AGENT_LEDGER_TEST_DSN`); без DSN они пропускаются.
