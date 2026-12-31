<img src="docs/mark.svg" width="64" alt="">

# Agent Ledger

[Сайт проекта](https://agent-ledger.pismenny.ru/) · [Быстрый старт](#start) · [Схема PostgreSQL](memory-bank/engineering/database-schema.md) · [Apache 2.0](LICENSE)

**Поиск по сессиям Codex с нескольких машин в своей базе PostgreSQL.**
Помните команду или текст ошибки, но забыли, в каком проекте это было?
Agent Ledger найдёт сессию, покажет номер шага и фрагмент с совпадением.

[![Поиск go test в тестовой сессии находит вызов команды на шаге 5](docs/cover.png)](https://agent-ledger.pismenny.ru/#start)

## Как устроен архив

На каждой машине запустите `sync` с общей базой и отдельным именем `--host`.
В PostgreSQL сохраняются исходники, сообщения, вызовы инструментов и сведения о проекте.
Повторный запуск пропускает неизменённые файлы. Локальные файлы остаются на месте.

<img src="docs/archive.svg" width="49%" alt="Сессии с ноутбука и сервера попадают в PostgreSQL, откуда поиск возвращает нужный шаг."> <img src="docs/sync.svg" width="49%" alt="Новые и изменённые файлы записываются в архив, остальные пропускаются.">

<a id="start"></a>
## Быстрый старт

Нужны Go 1.27.1+, отдельная база PostgreSQL 16+ и возможность установить расширение `pg_trgm`.
Задайте строку подключения в `AGENT_LEDGER_DSN` через менеджер секретов.

**Сессии могут содержать пароли и ключи.** Ограничьте доступ к базе и резервным копиям.
Сначала можно [попробовать на тестовой сессии](https://agent-ledger.pismenny.ru/#start).
Команды ниже импортируют вашу историю Codex.

```bash
go install github.com/dapi/agent-ledger/cmd/agent-ledger@latest
agent-ledger migrate
agent-ledger scan
agent-ledger sync
agent-ledger status
```

## Как найти сессию

```bash
agent-ledger search billing                       # название, ID, дата или путь
agent-ledger search --text '"connection refused"' # фраза в содержимом шага
agent-ledger search --substring 'go test'         # часть команды
agent-ledger search --project api --errors-only   # сбои инструментов в проекте
```

Для скриптов добавьте `--json`. Для внешних инструментов есть SQL-представления
[`ledger_api`](internal/store/migrations/001_init.sql).

## Состояние проекта

Ранняя версия CLI. Работают импорт Codex, поиск и статистика по машинам.
В [плане первой версии](memory-bank/prd/PRD-001-session-ledger.md) остаются проверка копий
(`verify`), безопасная очистка (`prune`), периодический сбор (`run`) и адаптеры Claude Code, pi и Kimi.
[Смысловой поиск](memory-bank/epics/EP-001-vector-search/README.md) запланирован отдельно.

[Сборка и тесты](memory-bank/ops/development.md) · [Документация](memory-bank/README.md)
