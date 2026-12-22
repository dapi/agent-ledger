---
title: "EP-001: Vector Search Proposal"
doc_kind: epic
doc_function: proposal
purpose: "Epic Intake proposal: векторный (смысловой) поиск по содержимому сессий поверх первой версии agent-ledger."
derived_from:
  - ../../flows/epic.md
  - ../../prd/PRD-001-session-ledger.md
  - ../../adr/ADR-002-embedding-model.md
status: draft
proposal_status: parked
audience: humans_and_agents
must_not_define:
  - roadmap_waves
  - accepted_subissues
  - risk_controls
  - feature_acceptance_contracts
  - implementation_sequence
---

# EP-001: Vector Search Proposal

## Intake

| Field | Value |
| --- | --- |
| Source / trigger | Решение владельца 2026-12-21: векторизация — отдельный эпик, первая версия ищет как ccbox |
| Proposal owner | product owner |
| Decision owner | product owner |
| Created | 2026-12-21 |

## Problem

Поиск первой версии ([cli.md](../../engineering/cli.md#поиск)) находит
сессию по метаданным и по словам и подстрокам в содержимом шагов. Найти
сессию по смыслу разговора, другими словами («где мы чинили миграцию
биллинга»), нельзя.

## Observable Outcome

`agent-ledger search` находит сессию по содержимому шагов в режимах
векторного и гибридного (вместе с полнотекстовым) поиска и возвращает
сессию и диапазон шагов.

## Why Epic

Нужны несколько связанных слайсов: схема фрагментов, нарезка шагов,
вычисление эмбеддингов, поиск, проверка качества и размещение сервера модели
в инфраструктуре.

## Rough Scope

- `BR-REQ-01` Таблица фрагментов `chunks` и производная от `events` нарезка.
- `BR-REQ-02` Команда `index [--rebuild] [--limit n]` и шаг `index` в `run`.
- `BR-REQ-03` Режимы `search --vector q` и гибридный поверх существующего
  `--text`.
- `BR-REQ-04` Функция `ledger_api.search_vector`; гибридный режим — в
  `ledger_api.find_sessions`.
- `BR-REQ-05` Проверка качества по ADR-002 (recall@10 на 30–50 запросах).

## Rough Non-Scope

- `BR-NS-01` Сводки и извлечение выводов из сессий.

## Candidate Delivery Slices

| Candidate | Outcome | Dependency / shared concern | Evidence |
| --- | --- | --- | --- |
| Фрагменты и эмбеддинги | `chunks` с векторами `vector(1024)` | сервер модели, ADR-002 | — |
| Гибридный поиск | объединение текстового и векторного ранжирования | оба слайса выше | — |

Это candidates, а не accepted subissues или delivery feature packages.

## Перенесённая схема индекса

Из первой версии перенесена таблица `chunks` (схема `ledger`):

| Колонка | Тип | Смысл |
| --- | --- | --- |
| `id` | `bigserial` PK | |
| `session_id`, `seq_from`, `seq_to` | | диапазон шагов |
| `text` | `text` | обычно ход: сообщение пользователя и ответ; длинные выводы инструментов режутся; строится из `events.raw` через `ledger.search_doc` |
| `embedding` | `vector(1024)` null | HNSW, косинусная мера; требует `pgvector` |
| `embedding_model` | `text` | точное имя и версия модели |
| `created_at` | `timestamptz` | |

Конфигурация эмбеддингов (секция `[embeddings]`: OpenAI-совместимый endpoint,
модель, размерность, переменная с ключом) — по
[ADR-002](../../adr/ADR-002-embedding-model.md).

## Evidence and Open Questions

### Available Evidence

| Evidence | Supports | Confidence / freshness |
| --- | --- | --- |
| [ADR-002](../../adr/ADR-002-embedding-model.md) | модель и размерность | публичные бенчмарки, 2026-12-21 |

### Open Questions

| Question | Blocks | Owner | Resolution evidence |
| --- | --- | --- | --- |
| Где размещается сервер модели эмбеддингов | слайс эмбеддингов | владелец инфраструктуры | запись в runbook инфраструктуры |

## Disposition

| Field | Value |
| --- | --- |
| Proposal status | `parked` |
| Decision | `parked` |
| Decision owner | product owner |
| Decision reference | решение 2026-12-21 |
| Rationale | первая версия ищет как ccbox по метаданным и полнотекстово по содержимому ([FT-002](../../features/FT-002-content-search/README.md)); векторизация — отдельная инициатива |
| Target route or review trigger | после выпуска первой версии с адаптерами Codex, Claude, pi и Kimi |
