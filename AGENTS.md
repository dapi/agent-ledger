<!-- personal-flotilla:begin -->
## Участник Repository Fleet

Этот репозиторий входит в Repository Fleet Данила. В начале каждой новой
рабочей сессии, до первой содержательной задачи, полностью прочитай
`~/code/hq/FLOTILLA.md`: он безусловно даёт общий control plane
`personal-governance` и действующие межрепозиторные маршруты. Полный состав
находится в `~/code/hq/governance/repository-fleet.tsv`, модель флота — в
`~/code/hq/governance/repository-fleet.md`. Не копируй эти карты сюда.

Затем следуй локальным правилам репозитория. Общий control plane не меняет его
основную флотилию, клиентскую границу или локальные полномочия. Перед работой в
другом контуре прочитай правила его владельца. Факты и результаты оставляй в
каноническом SSOT; между репозиториями передавай ссылки, контекст или производные
представления, а не копии.
<!-- personal-flotilla:end -->

# agent-ledger: agent instructions

Before any work read, without copying their content here:

1. [`memory-bank/README.md`](memory-bank/README.md)
2. [`memory-bank/dna/README.md`](memory-bank/dna/README.md)
3. [`memory-bank/flows/routing.md`](memory-bank/flows/routing.md)

Product intent lives in
[`memory-bank/product/context.md`](memory-bank/product/context.md) and
[`memory-bank/prd/`](memory-bank/prd/README.md).

## Repository rules

- This repository is public. Never commit real agent sessions, exports,
  database dumps, credentials, host names or machine-specific paths. Tests and
  examples use synthetic sessions only.
- The tool is written in Go.
- Local deletion of session files is the riskiest operation of the product: any
  change to it needs tests proving that nothing is deleted without a verified
  copy in the database.
