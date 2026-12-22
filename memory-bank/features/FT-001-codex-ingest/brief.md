---
title: "FT-001: Codex Ingest Walking Skeleton"
doc_kind: feature
doc_function: canonical
purpose: "Canonical brief первого среза: каркас Go CLI, миграция схемы, адаптер Codex и команды agents, scan, sync, status."
derived_from:
  - ../../flows/feature.md
  - ../../flows/feature-requirements.md
  - ../../prd/PRD-001-session-ledger.md
  - ../../engineering/cli.md
  - ../../engineering/database-schema.md
  - ../../engineering/architecture.md
status: active
delivery_status: done
audience: humans_and_agents
must_not_define:
  - implementation_sequence
  - solution_space
---

# FT-001: Codex Ingest Walking Skeleton

## What

### Requirements

| Requirement ID | Class | Normative statement | Source | Verification method |
| --- | --- | --- | --- | --- |
| `REQ-01` | functional | `migrate` создаёт схему `ledger` и представления `ledger_api` по [database-schema.md](../../engineering/database-schema.md); повторный запуск ничего не меняет | PRD-001 `G-04` | integration test |
| `REQ-02` | functional | Адаптер Codex находит `*.jsonl` и `*.jsonl.zst` в корнях по умолчанию и разбирает их в общую модель | PRD-001 `G-03`, `G-05` | unit test на синтетической сессии |
| `REQ-03` | functional | `sync` сохраняет точные байты файла, снимок с метаданными файла, сессию и шаги; sha256 восстановленных из базы байтов равен sha256 файла | PRD-001 `G-01`, `G-07`, `BR-01` | integration test |
| `REQ-04` | functional | Повторный `sync` без изменений файлов не меняет базу | PRD-001 `BR-02` | integration test |
| `REQ-05` | functional | `scan` показывает для каждого файла состояние `new`, `changed` или `stored`; `status` — сводку по машинам и агентам | [cli.md](../../engineering/cli.md) | integration test |
| `REQ-06` | functional | Запись, которую адаптер не классифицировал, сохраняется шагом вида `meta` | [ADR-001](../../adr/ADR-001-session-step-storage.md) | unit test |
| `CON-01` | constraint | Тесты используют только синтетические сессии | `AGENTS.md` | inspection |

### Problem

Нужен первый работающий путь «файл сессии → PostgreSQL», на котором проверяются
схема, идемпотентность и сверка байтов. Codex выбран первым как самый большой
по объёму источник.

### Outcome

| Metric ID | Metric | Baseline | Target | Measurement method |
| --- | --- | --- | --- | --- |
| `MET-01` | Сессии Codex с одной машины в базе | 0 | все найденные файлы | `status` после `sync` |

### Scope

- Go-модуль, CLI с глобальными флагами и конфигом.
- Команды `migrate`, `agents`, `scan`, `sync`, `status`.
- Интерфейс и реестр адаптеров, адаптер `codex`.

### Non-Scope

- Адаптеры Claude, pi и Kimi; команды `verify`, `prune`, `run`, `reindex`
  — следующие срезы; `search` — [FT-002](../FT-002-content-search/README.md).
- Создание ролей базы: это действие администратора кластера.

## Design Requirement Decision

| Decision | Reason | Downstream owner |
| --- | --- | --- |
| `Design required: no` | Схема, CLI и архитектура уже зафиксированы в `engineering/` | none |

## Evidence

- `EVID-01` `go test ./...` с `AGENT_LEDGER_TEST_DSN`: `REQ-01`–`REQ-06`
  покрыты `internal/adapters/codex/codex_test.go` и
  `internal/cli/cli_integration_test.go`.
- `EVID-02` Прогон на выборке реальных сессий Codex (2026-12-21, временная
  локальная база, данные не покидали машину): 63 файла с 2025-09 по 2026-12,
  включая файл 0,75 ГБ; 63 сохранено, 0 ошибок, 162 608 шагов, 158 с,
  пик памяти 371 МБ; sha256 собранного из частей крупнейшего файла совпал с
  файлом; повторный `sync` ничего не изменил.

## Validation Profile Decision

Unit-тесты адаптера и integration-тесты против временного кластера
PostgreSQL (`AGENT_LEDGER_TEST_DSN`); без DSN integration-тесты пропускаются.
