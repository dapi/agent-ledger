---
title: "EP-001: Vector Search"
doc_kind: epic
doc_function: index
purpose: "Навигация и текущая lifecycle stage для EP-001: векторный и полнотекстовый поиск по содержимому сессий."
derived_from:
  - ../../flows/epic.md
  - brief.md
status: active
epic_stage: epic_intake
audience: humans_and_agents
---

# EP-001: Vector Search

## Current Stage

- Stage: `epic_intake`
- Owner: product owner
- Source / trigger: решение 2026-12-21 вынести векторизацию из первой версии
- Next gate: `Epic Intake -> Proposal Ready`

## Annotated Index

- [Epic Proposal](brief.md) — проблема, результат, границы, кандидаты слайсов и
  перенесённая из первой версии схема поискового индекса.
- [ADR-002](../../adr/ADR-002-embedding-model.md) — уже принятое решение о
  модели эмбеддингов и размерности 1024; применяется при реализации эпика.

## Handoff

До `Roadmap Ready -> Execution` не создавай delivery `FT-*` packages из этого epic. Следуй gates в `memory-bank/flows/epic.md`.
