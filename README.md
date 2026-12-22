# agent-ledger

**Move old coding-agent sessions off your laptop into PostgreSQL — losslessly, from every agent you use.**

Coding agents (Claude Code, Codex CLI, pi, Kimi CLI, Hermes and others) keep every
session as local files. After a few months those files eat gigabytes on every
machine, each agent stores them in its own format, and there is no single place
to look a past session up.

`agent-ledger` is a small Go command-line tool that:

- periodically collects sessions of different agents on a machine;
- stores the exact source of each session together with a normalized view
  (sessions, messages, tool calls, project, model, timestamps) in PostgreSQL;
- has one pluggable adapter per agent;
- is idempotent: re-running it never creates duplicates;
- frees local disk space by pruning session files older than a month **only after** their copy
  in the database has been verified;
- finds sessions by title, id, date, path or project, like ccbox does,
  and by step contents with full-text or substring search (vector search is
  planned);
- documents its schema and a read-only access contract, so other tools
  (session browsers such as [ccbox](https://github.com/aileron-tech/ccbox), agent memory) can read the ledger instead of
  re-implementing collectors.

`agent-ledger` deliberately ships no UI: it is the storage layer that viewers
build on.

## Status

Early development. Works today: `migrate`, `agents`, `scan`, `sync`, `search`,
`status` and the Codex adapter. Next: Claude, pi and Kimi adapters, `verify`,
`prune`, `run`. See the [initial PRD](memory-bank/prd/PRD-001-session-ledger.md).

## Quick start

```bash
go install github.com/dapi/agent-ledger/cmd/agent-ledger@latest
export AGENT_LEDGER_DSN="postgres://user@db.example:5432/agent_ledger?sslmode=verify-full"
agent-ledger migrate        # create the schema (PostgreSQL 16+, pg_trgm)
agent-ledger scan           # what is on this machine
agent-ledger sync           # store new and changed sessions
agent-ledger status
agent-ledger search billing                      # title, id, date, path
agent-ledger search --text '"connection refused"' # step contents
```

Sessions are stored as is, secrets included: treat the database as secret.

## Documentation

Project knowledge lives in [`memory-bank/`](memory-bank/README.md), installed
from [dapi/memory-bank](https://github.com/dapi/memory-bank).

## License

[Apache License 2.0](LICENSE).
