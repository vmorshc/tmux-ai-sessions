# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

**ccs** (Claude Code Sessions) — a single-binary Go CLI that tracks AI-agent coding sessions
and the tmux pane they run in, lists them for an `fzf` picker, and jumps the current tmux
client into a chosen session.

It works in three modes:
1. **Hook entrypoint** — called from Claude Code hooks (`ccs hook <Event>`), reads the event
   JSON on stdin, and records the session's status + tmux location.
2. **List** — `ccs list` collects sessions and emits `fzf`-friendly text or JSON.
3. **Jump** — `ccs jump <target>` switches the tmux client into a session's pane.

## Goals

- Capture agent session lifecycle (working / idle / waiting; removed on session end) + tmux target.
- List sessions for `ccs | fzf`, or JSON for scripting.
- Jump the current tmux client into a selected session's session/window/pane.
- **Stay agent-agnostic** — Claude Code today, other AI agents later. Keep an `agent`
  discriminator in the schema; never hard-code Claude-specific assumptions into the core.

## Stack

- **Go 1.26** (module `ccs`). The DuckDB driver requires **Go ≥ 1.24** and **`CGO_ENABLED=1`**
  with a C toolchain (clang/gcc) — the DuckDB native lib is statically linked, no runtime dep.
- **Storage:** DuckDB via `github.com/duckdb/duckdb-go/v2` (use the standard `database/sql`
  interface, driver name `"duckdb"`). DB file at `$XDG_DATA_HOME/ccs/sessions.db`
  (default `~/.local/share/ccs/sessions.db`).
- **tmux:** shell out to the `tmux` binary via `os/exec` (no Go SDK). Target tmux ≥ 3.2
  (`display-popup`); verified on 3.6.
- **fzf:** tab-separated output; `become(...)`/`--accept-nth` jump path (fzf ≥ 0.60.1).

## Commands

```sh
CGO_ENABLED=1 go build -o ccs .   # build (CGO is mandatory — do not set CGO_ENABLED=0)
go test ./...                     # all tests
go test ./... -run TestName       # a single test
go vet ./... && gofmt -l .        # vet + format check
go mod tidy                       # sync deps (use the toolchain, never hand-edit go.sum)
```

> First build is slow (compiles/links the bundled DuckDB lib) and the result is cached.
> Don't cross-compile: Go disables CGO when cross-compiling, which breaks the driver. Build
> natively per target.

## Architecture notes

- **Hook writes are short-lived and racy.** Every hook fires its own `ccs` process that does
  open → upsert → `Close()`. DuckDB is single-writer with a file lock, so concurrent agents
  can race: use `SetMaxOpenConns(1)` + retry-with-backoff on open for writers, and
  `?access_mode=READ_ONLY` for readers (`ccs list`/`show`).
- **Upserts** use `INSERT ... ON CONFLICT (session_id) DO UPDATE SET ...` (preserves untouched
  columns). `session_id` is the primary key.
- **tmux identity = stable IDs.** Store `pane_id` (`%N`), `window_id` (`@N`), `session_id`
  (`$N`) — names and indexes change. `pane_id` is the canonical jump target: a single
  `tmux switch-client -t %N` moves session+window+pane. tmux info comes from the hook process
  **env** (`$TMUX_PANE`, `$TMUX`), never from the hook JSON; if `$TMUX_PANE` is empty, record
  the session as non-tmux.
- **Hooks must never disrupt the agent.** Invoke as `ccs hook <Event>` reading stdin JSON;
  keep stdout silent (stdout from `SessionStart`/`UserPromptSubmit` is injected into the
  agent's context); never `exit 2` (it blocks the agent); **always `exit 0`** even on internal
  error (deferred `recover()` → `os.Exit(0)`).
- **Status mapping:** `UserPromptSubmit`/`PostToolUse`/`ElicitationResult`→working,
  `Stop`→idle, `Notification`→waiting-for-input. `SessionEnd` **deletes** the session
  row (the `ended` hook arg is a remove action, not a status); `SessionStart` is **not
  tracked** — a session first appears when it starts working. Session **name** = first
  `UserPromptSubmit.prompt`; session **path** = `cwd`.

## Docs

`docs/requirements.md` is the spec. Per-topic research (versions, APIs, gotchas verified
against current docs) lives in `docs/{duckdb,fzf,tmux,claude-code-hooks}.md` — read the
relevant one before implementing that integration.
