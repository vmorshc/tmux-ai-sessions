# ccs — Requirements

> **ccs** (Claude Code Sessions): a Go CLI that tracks AI-agent coding sessions and the
> tmux location they run in, lists/queries them (fzf or JSON), and jumps the current tmux
> client into a chosen session.

## Goals

- **G1 — Capture.** Be invoked from Claude Code hooks to record agent session lifecycle
  events together with their tmux session / window / pane.
- **G2 — List.** Be invoked by the user to collect all tmux sessions, match them with the
  current agent state, and return the result as fzf-friendly text **or** structured JSON.
- **G3 — Navigate.** Toggle / jump the current tmux client into the session, window, and
  pane of a chosen agent session.
- **G4 — Agent-agnostic.** Built around Claude Code today, but designed so other AI agents
  can feed the same pipeline later. The event source must be abstracted, not hard-coded.

## Functional Requirements

### FR1 — Event ingestion (hook entrypoint)

- ccs is registered as a hook **command**; it reads the event payload as JSON on **stdin**.
- On each event it persists a session record containing:
  - **status** — derived from *which* hook fired (started / working / idle / waiting / ended).
  - **session name** — user-facing label to show in the picker.
  - **session path** — directory where the agent runs (`cwd` from the hook payload).
  - **tmux target** — session, window, and pane, captured from the hook process
    **environment** (the hook runs inside the user's pane), not from the JSON.
- Pipeline must be agent-neutral so non-Claude agents can emit equivalent events later.

### FR2 — Listing / querying

- `ccs` (default) collects all tmux sessions and matches them with stored agent state.
- Output formats:
  - **fzf-friendly text** — default, designed for `ccs | fzf`.
  - **JSON** — structured output for scripting / other tools.

### FR3 — Navigation

- Given a selected session, switch the current tmux client into its session → window → pane.
- Works both from inside tmux and (where possible) from outside.

## Storage

- **Engine:** DuckDB (single embedded file).
- **Location:** Unix-native path following the XDG Base Directory spec.
  → see [`duckdb.md`](./duckdb.md) for the resolved path and access pattern.

## Integrations

| Area        | Need                                                                                  | Details                                  |
| ----------- | ------------------------------------------------------------------------------------- | ---------------------------------------- |
| **fzf**     | Comfortable piping format for `ccs \| fzf`; read the selection back to act on it.     | [`fzf.md`](./fzf.md)                     |
| **tmux**    | Detect current session/window/pane in a hook; navigate to a known one; floating picker via popup running `ccs \| fzf`. | [`tmux.md`](./tmux.md) |
| **Claude Code** | Validate the proposed hooks, document payloads, recommend the full useful set.    | [`claude-code-hooks.md`](./claude-code-hooks.md) |

## Hooks — configuration (source of events)

```json
{
  "hooks": {
    "SessionStart": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "active"] } ] }
    ],
    "UserPromptSubmit": [
      { "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "working"] } ] }
    ],
    "Stop": [
      { "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "idle"] } ] }
    ],
    "SessionEnd": [
      { "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "ended"] } ] }
    ],
    "Notification": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "waiting"] } ] }
    ],
    "PostToolUse": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "working"] } ] }
    ],
    "ElicitationResult": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "working"] } ] }
    ]
  }
}
```

→ The event→status mapping is authoritative and lives entirely in `settings.json` (the hook
argument **is** the ccs status). Payload semantics and event details live in
[`claude-code-hooks.md`](./claude-code-hooks.md).

## Non-functional constraints

- **Hooks must be fast and non-blocking** — never delay or interrupt the agent; exit 0 even
  on internal error.
- **Extensible** — adding a new agent type should not require schema or pipeline rewrites.
- **Single self-contained binary** — no runtime services; state lives in the local DuckDB file.
