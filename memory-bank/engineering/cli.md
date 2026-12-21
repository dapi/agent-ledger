---
title: CLI Contract
doc_kind: engineering
doc_function: canonical
purpose: "Каноничная спецификация команд, флагов, конфигурации и кодов выхода agent-ledger."
derived_from:
  - ../prd/PRD-001-session-ledger.md
  - database-schema.md
status: active
audience: humans_and_agents
---

# CLI Contract

## Глобальные флаги

| Флаг | Переменная | По умолчанию | Смысл |
| --- | --- | --- | --- |
| `--config` | `AGENT_LEDGER_CONFIG` | `~/.config/agent-ledger/config.toml` | файл конфигурации |
| `--dsn` | `AGENT_LEDGER_DSN` | из конфига | строка подключения PostgreSQL |
| `--host` | `AGENT_LEDGER_HOST` | hostname | имя машины в базе |
| `--json` | | выкл. | машиночитаемый вывод |
| `-v`, `--verbose` | | выкл. | подробный журнал в stderr |

Приоритет: флаг → переменная окружения → конфиг → значение по умолчанию.

## Команды

| Команда | Смысл |
| --- | --- |
| `migrate` | создать или обновить схему (роль owner) |
| `agents` | адаптеры, их версии и где они ищут сессии на этой машине |
| `scan [--agent a,b]` | найти локальные сессии: размер, состояние `new`, `changed`, `stored`, `pruned` |
| `sync [--agent] [--since 7d] [--dry-run]` | загрузить новые и изменившиеся файлы; повторный запуск ничего не меняет |
| `verify [--agent]` | сравнить хеши локальных файлов с базой |
| `prune [--older-than 1mo] [--min-idle 24h] [--agent] [--dry-run] [--yes]` | удалить локальные файлы с проверенной копией |
| `run [--interval 1h] [--prune]` | `sync`, `index` и (с `--prune`) `prune` в цикле, для launchd или systemd |
| `reindex [--agent] [--session id]` | пересобрать `sessions`, `events`, `chunks` из сохранённых байтов |
| `index [--rebuild] [--limit n]` | посчитать эмбеддинги для фрагментов без них |
| `search <query> [--agent] [--host] [--project] [--since] [--limit 10] [--mode hybrid\|text\|vector]` | поиск по сессиям |
| `status` | покрытие по машинам и агентам, объём, освобождённое место |

## Правила `prune`

- Порог возраста по умолчанию — **1 месяц** (`--older-than 1mo`), считается от
  `mtime` файла по календарю.
- Файл, менявшийся меньше `--min-idle` назад (по умолчанию 24 часа), не
  трогается: это защита активных сессий.
- Файл удаляется, только если его текущий sha256 совпадает с последним
  снимком в базе и снимок читается из базы целиком. Иначе файл пропускается с
  предупреждением.
- Без `--yes` команда показывает план и ничего не удаляет; `--dry-run` всегда
  только показывает план.
- Каждое удаление пишется в `prune_log`.

## Конфигурация

```toml
dsn = "postgres://agent_ledger_writer@db.example:5432/agent_ledger?sslmode=verify-full"
host = "laptop-1"

[prune]
older_than = "1mo"
min_idle = "24h"

[embeddings]
# OpenAI-совместимый endpoint своей установки; по умолчанию — локальный
# (ADR-002: немаскированные сессии не уходят к сторонним провайдерам).
endpoint = "http://localhost:11434/v1"
model = "qwen3-embedding:0.6b"
dimensions = 1024
api_key_env = "AGENT_LEDGER_EMBEDDINGS_KEY"

[agents.codex]
enabled = true
roots = ["~/.codex/sessions", "~/.codex/archived_sessions"]

[agents.claude]
enabled = true
```

Секреты в конфиг не пишутся: пароль базы — через `~/.pgpass` или переменную
окружения, ключ эмбеддингов — через переменную из `api_key_env`.

## Коды выхода

| Код | Смысл |
| --- | --- |
| `0` | успех |
| `1` | ошибка выполнения |
| `2` | неверные аргументы или конфиг |
| `3` | частичный успех: часть файлов пропущена или не прошла проверку |
