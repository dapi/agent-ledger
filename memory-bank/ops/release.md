---
title: Release And Deployment
doc_kind: ops
doc_function: canonical
purpose: Сборка, проверка и публикация бинарников CLI для macOS и Linux.
derived_from:
  - ../dna/governance.md
status: active
audience: humans_and_agents
---

# Release And Deployment

## Сборка

Версия имеет вид `vX.Y.Z`. Используйте чистый снимок проверенного коммита и
Go из `go.mod`. Перед выпуском выполните `go vet ./...` и `go test -race -p 1 ./...`
с отдельной [одноразовой базой](development.md). Не используйте рабочую базу.

```sh
version=v0.1.0
out=$(mktemp -d)
git archive HEAD | tar -x -C "$out"
(cd "$out" && ./scripts/build-release.sh "$version" dist)
(cd "$out/dist" && shasum -a 256 -c SHA256SUMS)
```

Скрипт создаёт четыре бинарника для Darwin и Linux на amd64 и arm64.
Проверьте `--version`, `agents --json` и пример из README с синтетическими
данными. Публикуйте тег проверенного коммита и содержимое `dist` в GitHub
Releases. Перед публикацией проверьте состав вложений, после неё повторно
скачайте файлы и сравните контрольные суммы с локальными.

## Откат

Остановите `run`, замените только исполняемый файл проверенной предыдущей
версией и сверьте `--version`. При первой установке достаточно убрать бинарник.
Установка не меняет базу и файлы сессий. Перед откатом после миграций отдельно
проверьте совместимость схемы. Откат программы не восстанавливает удалённые файлы.
