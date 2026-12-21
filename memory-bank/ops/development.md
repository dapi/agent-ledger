---
title: Development Environment
doc_kind: ops
doc_function: canonical
purpose: Шаблон документа для локальной разработки. Читать при адаптации setup, dev-команд и browser/database workflow под проект.
derived_from:
  - ../dna/governance.md
status: active
audience: humans_and_agents
---

# Development Environment

## Setup

Нужны Go (версия — в `go.mod`) и PostgreSQL 16+ с расширением `pg_trgm`
(входит в стандартный contrib).

```bash
go build -o agent-ledger ./cmd/agent-ledger
```

## Tests

Unit-тесты не требуют базы:

```bash
go test ./...
```

Integration-тесты запускаются только с `AGENT_LEDGER_TEST_DSN`. Они удаляют и
заново создают схемы `ledger` и `ledger_api`, поэтому нужна отдельная
одноразовая база. Пример временного кластера, слушающего только Unix-сокет:

```bash
PG=$(brew --prefix postgresql@17)/bin   # или путь к своей установке
D=$(mktemp -d)
$PG/initdb -D $D/data -U ledger --auth=trust -E UTF8
$PG/pg_ctl -D $D/data -o "-p 55432 -k $D -c listen_addresses=''" -l $D/log -w start
$PG/createdb -h $D -p 55432 -U ledger ledger_test
AGENT_LEDGER_TEST_DSN="postgres://ledger@/ledger_test?host=$D&port=55432" go test -p 1 ./...
$PG/pg_ctl -D $D/data stop
```

Тесты используют только синтетические сессии из `internal/adapters/*/testdata`.
