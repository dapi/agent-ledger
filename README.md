<img src="docs/mark.svg" width="64" alt="">

# Agent Ledger

[Сайт проекта](https://agent-ledger.pismenny.ru/) · [Скачать CLI](https://github.com/dapi/agent-ledger/releases/latest) · [Быстрый старт](#start) · [Схема PostgreSQL](memory-bank/engineering/database-schema.md) · [Apache 2.0](LICENSE)

**Поиск по сессиям Codex, Claude Code, pi и Kimi с нескольких машин в своей базе PostgreSQL.**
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

Скачайте [бинарник для macOS или Linux](https://github.com/dapi/agent-ledger/releases/latest),
сверьте SHA-256 с `SHA256SUMS` и установите его в `PATH` под именем `agent-ledger`
с правом исполнения. Альтернатива для Go 1.27.1+ — `go install github.com/dapi/agent-ledger/cmd/agent-ledger@latest`.

Для архива нужны отдельная база PostgreSQL 16+ и возможность установить расширение `pg_trgm`.
Задайте строку подключения в `AGENT_LEDGER_DSN` через менеджер секретов.

**Сессии могут содержать пароли и ключи.** Ограничьте доступ к базе и резервным копиям.
Сначала можно [попробовать на тестовой сессии](https://agent-ledger.pismenny.ru/#start).
Команды ниже импортируют только Codex. Уберите `--agent codex` для сбора всех включённых агентов.

```bash
agent-ledger --version
agent-ledger migrate
agent-ledger agents
agent-ledger scan --agent codex
agent-ledger sync --agent codex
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

## Проверка и очистка

```bash
agent-ledger verify --agent codex    # сверить файлы с последними снимками
agent-ledger prune --agent codex     # показать план без удаления
agent-ledger run --interval 1h       # собирать все включённые агенты без очистки
```

**Удаление включается явно** через `prune --yes` или `run --prune`.
По умолчанию файл должен быть старше календарного месяца и не меняться минимум 24 часа.
Перед удалением CLI вычитывает копию из базы, проверяет размер и SHA-256 и записывает операцию в журнал.
При ошибке синхронизации цикл пропускает очистку.

Ранняя версия CLI для macOS и Linux. Команды восстановления сессии в агенте пока нет.
[Форматы и настройки](memory-bank/engineering/cli.md) · [Сборка и тесты](memory-bank/ops/development.md) · [План](memory-bank/prd/PRD-001-session-ledger.md)
