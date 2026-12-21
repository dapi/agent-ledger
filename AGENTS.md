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
