---
title: "FT-003: Images and Long Steps"
doc_kind: feature
doc_function: canonical
purpose: "Canonical brief среза: необязательный вынос картинок из записей в ledger.media и поиск по длинным шагам целиком."
derived_from:
  - ../../flows/feature.md
  - ../../flows/feature-requirements.md
  - ../../prd/PRD-001-session-ledger.md
  - ../../engineering/database-schema.md
  - ../FT-002-content-search/brief.md
status: active
delivery_status: done
audience: humans_and_agents
must_not_define:
  - implementation_sequence
  - solution_space
---

# FT-003: Images and Long Steps

## What

### Requirements

| Requirement ID | Class | Normative statement | Source | Verification method |
| --- | --- | --- | --- | --- |
| `REQ-01` | functional | С `[storage] extract_images = true` каждая встроенная картинка base64 хранится один раз в `ledger.media`, а в `raw` остаётся ссылка; по умолчанию настройка выключена | решение владельца 2026-12-22 | integration test |
| `REQ-02` | functional | `ledger_api.session_log` отдаёт одинаковый текст при включённой и выключенной настройке | PRD-001 `BR-01`, [ccbox-integration.md](../../engineering/ccbox-integration.md) | integration test, замер |
| `REQ-03` | functional | Картинка с неканоническим base64 и запись, уже содержащая текст вида ссылки, остаются как есть | [database-schema.md](../../engineering/database-schema.md#картинки) | integration test |
| `REQ-04` | functional | `search --text` находит слова и фразы в любой части шага, в том числе на стыке частей по 100 000 символов | решение владельца 2026-12-22 | integration test |
| `REQ-05` | functional | `search --substring` ищет по шагу целиком | решение владельца 2026-12-22 | integration test |
| `REQ-06` | functional | Повторная загрузка изменившейся сессии заменяет её части в `event_parts` | PRD-001 `BR-02` | integration test |
| `CON-01` | constraint | Тесты используют только синтетические сессии | `AGENTS.md` | inspection |

### Problem

Картинки в base64 занимали больше половины таблицы шагов и повторялись в
сжатой истории. Поиск по содержимому видел только первые 100 000 символов
шага.

### Scope

- Таблица `ledger.media`, колонка `events.has_media`, функция
  `ledger.inline_media`, представление `ledger_api.media`, настройка
  `[storage] extract_images`.
- Таблица `ledger.event_parts`, функции `ledger.search_doc_full`,
  `ledger.part_text`, `ledger.fill_event_parts`,
  `ledger_api.content_snippet`.

### Non-Scope

- Вынос картинок из уже загруженных сессий: это сделает будущая команда
  `reindex`.
- Индекс для поиска подстроки.

## Design Requirement Decision

| Decision | Reason | Downstream owner |
| --- | --- | --- |
| `Design required: no` | Схема описана в [database-schema.md](../../engineering/database-schema.md) | none |

## Evidence

- `EVID-01` `go test ./...` с `AGENT_LEDGER_TEST_DSN`: `TestExtractImages`
  (оба значения настройки) и `TestSearchLongSteps` в
  `internal/cli/cli_integration_test.go`.
- `EVID-02` Замер на выборке реальных сессий Codex (2026-12-22, временная
  локальная база, данные не покидали машину): 66 файлов, 1,2 ГиБ, 167 423
  шага.

  | | Картинки в записях | Картинки вынесены |
  | --- | --- | --- |
  | База | 3,46 ГБ | 2,69 ГБ |
  | `events` с индексами | 2,17 ГБ | 0,49 ГБ |
  | `media` | — | 0,91 ГБ, 1616 картинок |
  | Объём к исходникам | 2,9 | 2,2 |
  | `sync` | 112 с | 65 с |

  `session_log` в обоих вариантах совпал построчно (md5 всех 167 423 строк).
  После выноса в записях не осталось ни одной встроенной картинки.
- `EVID-03` Длинных шагов мало: до вырезания картинок длиннее 100 000
  символов было 532 записи в 13 сессиях, после — один шаг, ему понадобилась
  одна дополнительная часть.
- `EVID-04` Время `search` на той же выборке с вынесенными картинками: по
  словам 70 мс, фраза 0,4 с, по метаданным 19 мс, подстрока по всей выборке
  2,5–2,9 с (раньше 1,2 с по первым 100 000 символов шага). Для 12 ГБ сессий
  Codex одной машины подстрока оценочно занимает около 25 с.

## Validation Profile Decision

Integration-тесты против временного кластера PostgreSQL
(`AGENT_LEDGER_TEST_DSN`); без DSN они пропускаются.
