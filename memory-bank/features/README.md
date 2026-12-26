---
title: Feature Packages Index
doc_kind: feature
doc_function: index
purpose: Навигация по instantiated feature packages. Читать, чтобы найти существующую delivery-единицу или понять, где создавать новую.
derived_from:
  - ../dna/governance.md
  - ../flows/feature.md
  - ../flows/feature-artifact-catalog.md
status: active
audience: humans_and_agents
---

# Feature Packages Index

Каталог `memory-bank/features/` хранит instantiated feature packages вида `FT-XXX/`.

## Rules

- Каждый package создается по правилам из [`../flows/feature.md`](../flows/feature.md).
- Optional problem, solution, execution и review artifacts выбираются по [`../flows/feature-artifact-catalog.md`](../flows/feature-artifact-catalog.md); каталог является меню, а не checklist.
- Bootstrap package начинается с `README.md` и `brief.md`; после `Problem Ready` в него добавляется `design.md`, если `brief.md` фиксирует `Design required: yes`; `implementation-plan.md` появляется после готовности нужных upstream owners.
- Для bootstrap и downstream-документов используй шаблоны из [`../flows/templates/feature/`](../flows/templates/feature/).
- Если работа требует roadmap, risk register и нескольких delivery subissues, сначала создай или обнови epic package в [`../epics/README.md`](../epics/README.md).
- По умолчанию feature ссылается на общий product context из [`../product/context.md`](../product/context.md), а при изменении предметных правил также на соответствующие документы из [`../domain/README.md`](../domain/README.md).
- Если feature реализует или существенно меняет устойчивый сценарий проекта, она должна ссылаться на соответствующий `UC-*` из [`../use-cases/README.md`](../use-cases/README.md).
- Для observable behavior применяй [`Behavior Specification Practice`](../flows/behavior-specification.md): canonical examples остаются `SC-*` / `NEG-*` в `brief.md`, automation связывается через `CHK-*` / `EVID-*`, а BDD не создаёт отдельный route или owner.
- В шаблонном репозитории этот каталог может быть пустым. Это нормально.

## Instantiated Features

- [FT-001: Codex Ingest Walking Skeleton](FT-001-codex-ingest/README.md) — каркас CLI, схема базы, адаптер Codex (`done`).
- [FT-002: Session Search](FT-002-content-search/README.md) — поиск по метаданным как в ccbox и по содержимому шагов, `preview` вместо полного текста (`done`).
- [FT-003: Images and Long Steps](FT-003-media-long-steps/README.md) — необязательный вынос картинок в `ledger.media`, поиск по длинным шагам целиком (`done`).
- [FT-004: Хранение текста для поиска](FT-004-content-search-storage/README.md) — сохранённые части шагов, индексы для слов и подстрок, замеры ADR-003 (`done`, цели замера превышены).
- [FT-005: Поиск по тексту в нижнем регистре](FT-005-folded-substring/README.md) — хранимый `lower(doc)` и повторный замер на штатной схеме (`done`, часть целей ADR не достигнута).

## Naming

- Базовый формат: `FT-XXX/`
- Вместо `XXX` используй идентификатор, принятый в проекте: issue id, ticket id или другой стабильный ключ
- Один package = одна delivery-единица
