# ccs — Claude Code Sessions: Design Spec

- **Status:** Approved for planning
- **Date:** 2026-06-02
- **Module:** `ccs` (Go 1.26, CGO required)
- **Source of truth:** `docs/requirements.md` (spec) + `docs/{duckdb,fzf,tmux,claude-code-hooks}.md` (verified research)
- **Superseded in part:** §4, §5, §7, §8, §13 are superseded by `2026-06-03-ccs-improvements-design.md`.

---

## 1. Overview

`ccs` (Claude Code Sessions) is a single-binary Go CLI that tracks AI-agent coding
sessions and the tmux pane they run in, lists them for an `fzf` picker, and jumps the
current tmux client into a chosen session.

Three runtime modes:

1. **Hook entrypoint** — `ccs hook <Event>` is called from Claude Code hooks, reads the
   event JSON on stdin, and records the session's status + tmux location.
2. **List/query** — `ccs list` collects stored sessions and emits `fzf`-friendly text or JSON.
3. **Jump** — `ccs jump <target>` switches the current tmux client into a session's pane.

### Goals (from `requirements.md`)

- **G1 Capture** agent session lifecycle events + tmux session/window/pane.
- **G2 List** sessions for `ccs | fzf`, or JSON for scripting.
- **G3 Navigate** the current tmux client into a selected session's session/window/pane.
- **G4 Agent-agnostic** — Claude Code today; keep an `agent` discriminator so other agents
  can feed the same pipeline later. Never hard-code Claude-specific assumptions into the core.

### Phase boundary (explicitly deferred to a later phase)

These are **out of scope for this implementation** and intentionally deferred:

- Auto-pruning / hiding ended sessions (phase 1 **shows all**, newest first, ended dimmed).
- Per-tool tracking hooks (`PreToolUse`/`PostToolUse`) and a `running-tool` status.
- A long-lived write daemon over a Unix socket (only if measured contention demands it).
- An `install-hooks` convenience command (README documents manual config instead).
- A git-branch column in the picker.
- Killing the actual tmux pane or agent process from the picker (`ccs rm` only removes the
  registry row).

---

## 2. Architecture & packages

A single binary built from small, focused, independently-testable packages. Each unit has
one responsibility, a narrow interface, and explicit dependencies.

| Package | Responsibility | Key surface |
|---|---|---|
| `main` (root) | CLI dispatch: arg → subcommand handler. Thin; no business logic. | dispatch for `hook`, `list`, `jump`, `show`, `rm`, `pick` |
| `internal/paths` | XDG data-dir + DB-path resolution; creates the dir. | `DBPath() (string, error)` |
| `internal/store` | DuckDB open-with-retry, schema bootstrap, upsert/list/get/remove. Owns the `Session` model. | `Open`, `OpenReadOnly`, `Upsert`, `List`, `Get`, `Remove`, `Close` |
| `internal/tmux` | Shell out to `tmux`: locate calling pane, jump, liveness, capture. All `exec` behind a swappable runner var for tests. | `Locate`, `Jump`, `PaneAlive`, `Capture`, `InsideTmux`, `CurrentPaneID` |
| `internal/hook` | Parse stdin JSON, map event→status, assemble a `store.Session`, upsert. Agent-neutral. | `Run(event string) error`, `StatusFor(event string, p *Payload) string` |
| `internal/render` | fzf-line + JSON formatting, status→icon/color, `~`-abbrev, relative time, field sanitization. | `FZFLine`, `JSON`, `Icon`, `AbbrevPath`, `RelTime`, `Sanitize` |
| `internal/cli` | Subcommand handlers wiring the packages together (`list`, `jump`, `show`, `rm`, `pick`). | one handler func per subcommand |

### Key design decisions (with the alternative considered)

- **Write concurrency:** short-lived writer connection (`open → upsert → Close()`) with
  `db.SetMaxOpenConns(1)` and **retry-with-backoff on open** (5 attempts, 20–100 ms jittered).
  Readers open with `?access_mode=READ_ONLY`. *Alternative:* a long-lived daemon owning the
  single writer — deferred; start simple, add only if contention is measured. (See `duckdb.md §4`.)
- **fzf jump path:** `enter:become(ccs jump {6})` — fzf `execve`s straight into the jump
  command; no stdout round-trip, no quoting ambiguity. Phase 1 standardizes on `become` (fzf
  ≥ 0.38.0); the `--accept-nth` + Go-side-jump alternative is **not built** (only a one-line
  README note for users on older fzf). (See `fzf.md §2`.)
- **tmux exec seam:** every `tmux` call goes through a package-level `run` function variable
  (`var run = exec.Command`) so tests can substitute a fake without a live tmux server.

---

## 3. Data model

DuckDB single embedded file at `$XDG_DATA_HOME/ccs/sessions.db` (default
`~/.local/share/ccs/sessions.db`). One table, `session_id` as primary key.

```sql
CREATE TABLE IF NOT EXISTS sessions (
    session_id        VARCHAR PRIMARY KEY,   -- Claude Code session_id (agent-neutral key)
    agent             VARCHAR NOT NULL,      -- "claude-code" today; future-agent discriminator
    name              VARCHAR,               -- first UserPromptSubmit.prompt (sticky); session_title fallback
    status            VARCHAR NOT NULL,      -- active | working | idle | waiting | ended
    cwd               VARCHAR,               -- session path
    tmux_session_id   VARCHAR,               -- $N (stable)
    tmux_session_name VARCHAR,               -- mutable; display + search
    tmux_window_id    VARCHAR,               -- @N (stable)
    tmux_window_index VARCHAR,               -- mutable; display
    tmux_window_name  VARCHAR,               -- mutable; display
    tmux_pane_id      VARCHAR,               -- %N (stable) = canonical jump target
    tmux_pane_index   VARCHAR,               -- mutable; display
    in_tmux           BOOLEAN NOT NULL,      -- false when $TMUX_PANE empty at hook time
    source            VARCHAR,               -- SessionStart source (startup|resume|clear|compact)
    model             VARCHAR,               -- optional detail
    notification_type VARCHAR,               -- Notification sub-state (permission_prompt|idle_prompt|…)
    transcript_path   VARCHAR,               -- optional
    started_at        TIMESTAMP,             -- first seen (sticky)
    updated_at        TIMESTAMP NOT NULL     -- bumped every event; drives relative-time column
);
```

> `model` is stored verbatim from `SessionStart.model` for forward use and is **not displayed**
> in phase 1; `transcript_path` is likewise stored but not displayed.

### Upsert semantics

Write path = `INSERT … ON CONFLICT (session_id) DO UPDATE SET …` (preserves untouched
columns). Every column falls into exactly one of three update categories, with the exact SQL:

- **(a) Sticky / first-value-wins** — `name`, `started_at`, `agent`:
  `col = COALESCE(sessions.col, excluded.col)`. The first non-null value sticks; later events
  cannot change it. Implements "session name = first prompt, stable afterward."
- **(b) Refresh-when-present** — `cwd`, all `tmux_*`, `source`, `model`, `notification_type`:
  `col = COALESCE(excluded.col, sessions.col)`. A non-null value from the current event
  overwrites; a `NULL` (the event didn't carry that field) **preserves** the prior value. This
  refreshes tmux IDs/names when a pane moves, while a tmux-less event (NULL `tmux_*`) leaves the
  previously recorded pane intact.
- **(c) Unconditional overwrite** — `status`, `updated_at`: `col = excluded.col`.
- **`in_tmux` (special):** `in_tmux = sessions.in_tmux OR excluded.in_tmux` — set true only
  when a pane is captured, and **never downgraded to false** by a later tmux-less event, so the
  canonical jump target (`tmux_pane_id`) is never lost.

**Status concurrency:** last-write-wins on `status` keyed on write time is acceptable for
phase 1 — a single agent fires its own hooks in order. The `seq`/timestamp-guarded precedence
described in `claude-code-hooks.md §3` is a noted future refinement, not required now.

### Ordering — "newest at top"

`ccs list` orders **`ORDER BY started_at DESC`** (most-recently-*started* session first).
Combined with fzf `--layout=reverse`, the newest session renders at the visual top.

> **Decision flag for spec review:** "newest" is interpreted as *most recently started*
> (`started_at DESC`), not *most recently active* (`updated_at DESC`). Trivial to flip if the
> user prefers last-activity ordering.

### `Session` Go model

`store.Session` mirrors the columns (exported fields, `time.Time` for timestamps, `bool` for
`in_tmux`). `List` returns `[]Session` already ordered; `render` turns each into an fzf line
or JSON object. Keep the struct in `internal/store` and import it where needed.

---

## 4. Status vocabulary & Nerd Font icons

Phase 1 has exactly **5** statuses: `active`, `working`, `idle`, `waiting`, `ended`. All
codepoints verified against Nerd Fonts **v3.4.0** `glyphnames.json`.

| Status | Hook source | Glyph | Codepoint | NF class | ANSI color |
|---|---|---|---|---|---|
| `active` | `SessionStart` | 󰐊 | U+F040A | `nf-md-play` | green (`\x1b[32m`) |
| `working` | `UserPromptSubmit` | 󰓦 | U+F04E6 | `nf-md-sync` | yellow (`\x1b[33m`) |
| `idle` | `Stop` | 󰏤 | U+F03E4 | `nf-md-pause` | dim grey (`\x1b[90m`) |
| `waiting` | `Notification` | 󰂞 | U+F009E | `nf-md-bell_ring` | bold yellow (`\x1b[1;33m`) |
| `ended` | `SessionEnd` | 󰈼 | U+F023C | `nf-md-flag_checkered` | dim grey (`\x1b[90m`) |

- Color is the primary signal, glyph the confirmation. `waiting` (needs the human) gets the
  loud bell + **bold** color so it stands out.
- `ended` renders dimmed so it recedes (consistent with "show all, prune later").
- **Non-tmux sessions** (`in_tmux=false`) render their **real status icon, dimmed (grey)** — the
  status column is never overloaded with a substitute glyph. (The `nf-md-lan_disconnect` glyph
  U+F0319 and an `error` status from a future `StopFailure` hook are **phase-2 backlog**; see §13.)
- Field 1's exact content is `<glyph><space>` — one status glyph plus one trailing space, no
  leading space (Nerd Font padding columns mean never place two glyphs adjacent). ANSI codes are
  emitted **only** in field 1, which is excluded from `--nth`.
- Color gating: honor the standard `NO_COLOR` (disabled when set to any non-empty value) and a
  `--no-color` flag. `ccs pick` inherits the same gating (no override). JSON output never
  contains ANSI.

### Relative-time buckets (`render.RelTime`)

Computed from `now - updated_at`, floored to the single largest unit:

| delta | output |
|---|---|
| < 60s | `Ns` |
| < 60m | `Nm` |
| < 24h | `Nh` |
| < 7d | `Nd` |
| ≥ 7d | `Nw` (capped at weeks) |

Rounding is floor; negative/future deltas (possible under multi-process clock skew) clamp to
`0s`. This is exactly what §11's "RelTime buckets" test asserts.

---

## 5. Hook entrypoint (`ccs hook <Event>`)

### Flow

1. `defer func() { _ = recover(); os.Exit(0) }()` — **always exit 0**, even on panic/error.
2. Read all of stdin; `json.Unmarshal` into a tolerant `Payload` struct (partial/empty stdin OK).
3. Resolve tmux location from **env** (`$TMUX_PANE`, `$TMUX`) — never from the JSON. If
   `$TMUX_PANE` is set, run one `tmux display-message -p -t "$TMUX_PANE" -F <fmt>` to capture
   stable IDs + names and set `in_tmux=true`. If empty, the hook passes `NULL` for all `tmux_*`
   fields and `in_tmux=false`; per the refresh-when-present and `in_tmux OR` upsert rules (§3)
   this preserves any previously recorded pane and never downgrades `in_tmux`.
4. Derive status via `StatusFor(event, payload)`.
5. Assemble a `store.Session` and `Upsert` (open-with-retry, single conn).
6. Print **nothing** to stdout (stdout from `SessionStart`/`UserPromptSubmit` is injected into
   the agent's context). Never `exit 2`.

### Payload struct (only documented fields — do not invent)

```go
type Payload struct {
    SessionID        string `json:"session_id"`
    TranscriptPath   string `json:"transcript_path"`
    Cwd              string `json:"cwd"`
    HookEventName    string `json:"hook_event_name"`
    Source           string `json:"source"`            // SessionStart
    Model            string `json:"model"`             // SessionStart
    SessionTitle     string `json:"session_title"`     // SessionStart (optional)
    Prompt           string `json:"prompt"`            // UserPromptSubmit
    StopReason       string `json:"stop_reason"`       // Stop
    Reason           string `json:"reason"`            // SessionEnd (parsed, not persisted in phase 1)
    Message          string `json:"message"`           // Notification
    NotificationType string `json:"notification_type"` // Notification
}
```

### Event → status mapping (`StatusFor`)

| Event | Status | Notes |
|---|---|---|
| `SessionStart` | `active` | sets `started_at` (sticky), `source`, `model`; name candidate = `session_title` |
| `UserPromptSubmit` | `working` | name candidate = `prompt` (sticky, see below) |
| `Stop` | `idle` | turn finished, awaiting user (not "task done") |
| `Notification` | `waiting` | store `notification_type` for sub-state |
| `SessionEnd` | `ended` | terminal; `reason` is parsed but **not persisted** in phase 1 (do not reuse `source`) |
| *(unknown event)* | — | **skip the write entirely** (true no-op; do not bump `updated_at`) |

Every hook upsert also sets `agent = "claude-code"` (the agent discriminator, constant for this
phase, stored sticky on first insert).

`name` is **sticky**: `name = COALESCE(sessions.name, excluded.name)`. The candidate is the
truncated prompt for `UserPromptSubmit` and `session_title` for `SessionStart`; whichever
non-null value arrives **first** sticks and is never replaced. (Consequence: if `SessionStart`
carries a `session_title`, it becomes the name and the first prompt does not override it.) The
candidate is truncated to **80 runes** (rune-based, not byte-based), newlines→spaces, no
ellipsis — a hard limit so `render`/`store` tests are deterministic.

### tmux capture format (one call)

```
#{session_id}\t#{session_name}\t#{window_id}\t#{window_index}\t#{window_name}\t#{pane_id}\t#{pane_index}\t#{pane_current_path}
```

Parse with `SplitN(…, "\t", 8)`; require 8 fields. The 8th field (`pane_current_path`) is
captured only as an optional debug cross-check against `cwd` and is **not persisted** — `cwd`
from the payload is authoritative and no action is taken on mismatch. `tmux.Loc` carries the 7
stored tmux columns (`tmux_session_id`/`name`, `tmux_window_id`/`index`/`name`,
`tmux_pane_id`/`index`) plus the discarded path.

---

## 6. tmux integration

- **Detect:** `InsideTmux()` = `$TMUX != ""`; `CurrentPaneID()` = `$TMUX_PANE`.
- **Locate(paneID):** one `display-message -p -t <paneID> -F <fmt>` → `Loc{}` (parsed fields).
- **Jump(paneID):**
  - Probe liveness first via `PaneAlive` (`list-panes -a -F '#{pane_id}'`, membership test).
    If gone → return a clear error (the picker shows it; nothing crashes).
  - **Inside tmux:** `tmux switch-client -t <paneID>` — one call moves session+window+pane.
  - **Outside tmux:** `select-window -t <paneID>` + `select-pane -t <paneID>` (server-side,
    headless-safe) then `attach-session -t <paneID>` (tmux resolves the pane's containing
    session; blocks, lands on the selected pane).
- **Capture(paneID, lines):** `tmux capture-pane -ep -t <paneID>` (optionally `-S -<lines>`)
  powers the user-selected live preview. If the pane is dead/empty, `ccs show` degrades
  gracefully to the stored columns (name + cwd + status + age) instead of crashing.

`ccs jump` accepts exactly one argument — a tmux **pane id** (`%N`). It resolves all other tmux
coordinates (session/window) by querying tmux; it does **not** accept an agent DB `session_id`.

All commands route through the swappable `run` seam for unit testing; one optional
integration test runs only when `$TMUX` is set (skipped otherwise).

---

## 7. fzf integration

### Column model (tab-separated, one line per session, newest-first)

| # | Field | Displayed | Searched | Notes |
|---|---|---|---|---|
| 1 | status icon | yes | **no** | `<glyph><space>`, ANSI-colored; excluded from `--nth` |
| 2 | session name | yes | **yes** | first prompt / title |
| 3 | path (`~`-abbrev) | yes | **yes** | `cwd` |
| 4 | tmux target label | yes | **yes** | composed `tmux_session_name + ":" + tmux_window_index` (e.g. `work:1`); literal `-` when `in_tmux=false`. Searching this covers the tmux session name the user required. |
| 5 | relative time | yes | no | from `updated_at` (see §4 buckets) |
| 6 | `%paneid` (tmux target) | on line, not in `--with-nth` | no | `become(ccs jump {6})` |
| 7 | `session_id` | on line, not in `--with-nth` | no | `ccs show {7}`, `ccs rm {7}` |

Flags: `--delimiter='\t' --with-nth=1,2,3,4,5 --nth=2,3,4 --ansi --layout=reverse --no-sort`
(`--no-sort` preserves the pre-sorted newest-first order until a query is typed).

Search covers exactly **name (2), path (3), composed tmux `session:window_index` (4)** — the
three the user required. Fields 6–7 are **always written to the line** (`--with-nth` only hides
them from display) so `{6}`/`{7}` resolve for actions.

### Emission invariants

- No tabs/newlines/CRs inside any field — `render.Sanitize` replaces them with a space.
- Always emit **all 7 tab-separated fields** to stdout, even empty ones, so indices stay stable;
  `--with-nth` merely hides 6–7 from display, they still travel on the line for actions.
- ANSI only in field 1.
- `become` (the jump path) needs fzf ≥ 0.38.0; installed version is 0.73.1. The `--accept-nth`
  fallback is **cut from phase 1** — standardize on `become`; a one-line README note covers older fzf.
- AGE (field 5) reflects last activity (`updated_at`), independent of the `started_at DESC` sort,
  so it is **not** expected to be monotonic down the list.
- Column alignment is best-effort: `render.FZFLine` pads fields 2–4 to sensible min-widths so the
  `--header` row roughly lines up; the header is decorative, not a hard layout contract.

### Mockup

```
ccs>
 󰓦 refactor auth flow   ~/proj/api   work:1   2m
 󰂞 fix flaky test       ~/proj/web   work:2   5m
 󰏤 update deps          ~/proj/cli   ops:0    1h
 󰈼 old migration        ~/proj/db    ops:1    2d   (dim)
```

---

## 8. CLI surface

| Command | Input | Behavior | Output |
|---|---|---|---|
| `ccs hook <Event>` | stdin JSON; tmux from env | upsert session record; **always exit 0**, silent | none |
| `ccs` / `ccs list [--format fzf\|json]` | — | read all sessions (READ_ONLY), newest-first | fzf text (default) or JSON array |
| `ccs jump <%paneid>` | a pane id | liveness probe → switch/attach; graceful if gone | none (or error to stderr) |
| `ccs show <session_id>` | a session id | render preview: `capture-pane` tail + name + cwd + status + last-seen time | text for fzf `--preview` |
| `ccs rm <session_id>` | a session id | **delete the registry row** (does not kill pane/agent) | none |
| `ccs pick` | — | self-contained: run `list \| fzf` with preview + keybinds wired | jumps via `become` |

`ccs pick` constructs the fzf invocation:

```
ccs list --format fzf | fzf \
  --delimiter='\t' --with-nth=1,2,3,4,5 --nth=2,3,4 --ansi \
  --layout=reverse --no-sort --prompt='ccs> ' \
  --header='  STATUS  SESSION              PATH               TMUX      AGE' \
  --preview 'ccs show {7}' --preview-window='right,55%,border-left,wrap' \
  --bind 'ctrl-x:execute-silent(ccs rm {7})+reload(ccs list --format fzf)' \
  --bind 'ctrl-r:reload(ccs list --format fzf)' \
  --bind 'enter:become(ccs jump {6})'
```

If fzf is missing, `ccs pick` exits with a clear "fzf not found" message and the install hint.

### `ccs list --format json` contract

Emits a JSON **array** of objects, one per session, newest-first. Keys are the **raw stored
columns** in snake_case (no ANSI, no render-derived fields like icon / relative-time /
abbreviated-path). Timestamps are RFC3339 strings; unset VARCHARs are the **empty string** (not
`null`); `in_tmux` is a bool. Example:

```json
[
  {
    "session_id": "abc123",
    "agent": "claude-code",
    "name": "refactor auth flow",
    "status": "working",
    "cwd": "/Users/me/proj/api",
    "tmux_session_id": "$0",
    "tmux_session_name": "work",
    "tmux_window_id": "@1",
    "tmux_window_index": "1",
    "tmux_window_name": "claude",
    "tmux_pane_id": "%3",
    "tmux_pane_index": "0",
    "in_tmux": true,
    "source": "startup",
    "model": "claude-opus-4-8",
    "notification_type": "",
    "transcript_path": "/Users/me/.claude/projects/proj/abc123.jsonl",
    "started_at": "2026-06-02T09:00:00Z",
    "updated_at": "2026-06-02T09:02:00Z"
  }
]
```

This exact shape is the contract §11's JSON test asserts.

### Notes

- **Registry is the source of truth.** `requirements.md` FR2 ("collect all tmux sessions and
  match them with stored agent state") is satisfied by listing the registry, which already holds
  the tmux coordinates captured at hook time. Live tmux enumeration / liveness cross-check is
  deferred (§13).
- **Popup path:** the `display-popup` runs `ccs pick` with `$TMUX` set, so `enter:become(ccs
  jump …)` takes the `switch-client` branch and moves the **outer** client — the supported flow.

---

## 9. Storage, concurrency, paths

- **Path:** `internal/paths.DBPath()` honors `$XDG_DATA_HOME`, falls back to
  `~/.local/share/ccs`, `MkdirAll(dir, 0o755)`, returns `<dir>/sessions.db`.
- **Writer:** `store.Open` = open-with-retry (5×, 20–100 ms jittered backoff on
  `Open`/`Ping`), `SetMaxOpenConns(1)`, schema `CREATE TABLE IF NOT EXISTS` on first use.
- **Reader:** `store.OpenReadOnly` appends `?access_mode=READ_ONLY` so `list`/`show` do not take
  the write lock and coexist with **other readers**. A reader can still lose the open race
  against a hook briefly holding the read-write lock, so `OpenReadOnly` uses the **same
  retry-with-backoff** as the writer; if it ultimately fails, `ccs list` surfaces a readable error.
- **WAL:** each process closes immediately; the WAL folds in on `Close()` — no manual checkpoint.
- **Build:** `CGO_ENABLED=1` mandatory; no cross-compile. Driver
  `github.com/duckdb/duckdb-go/v2`, registered via blank import, driver name `"duckdb"`.

---

## 10. Error handling

- **Hooks:** swallow every error; optional debug log to a ccs-owned file only when
  `CCS_DEBUG` is set; **never** write to stdout, **always** exit 0.
- **list/show/jump/rm:** real CLI commands — print errors to stderr, non-zero exit on hard
  failure, but jump/show degrade gracefully (dead pane → message, not crash).
- **DuckDB lock contention:** handled by retry; if it ultimately fails in a hook, swallow
  (exit 0). For `list`, surface a readable error.

---

## 11. Testing strategy (TDD)

Write tests first for each unit; red → green → refactor.

- **`render` (pure, table tests):** `FZFLine` field order/sanitization, `Icon` mapping +
  ANSI gating, `AbbrevPath` (`$HOME`→`~`), `RelTime` buckets, `JSON` shape, `NO_COLOR` honoring.
- **`hook.StatusFor` (pure, table tests):** every event → expected status; unknown event safe.
- **`hook` payload parsing:** partial/empty/garbage stdin never panics; name stickiness logic.
- **`tmux` (faked `run` seam):** `Locate` parsing (8 fields, short output error), `Jump`
  command construction inside vs outside tmux, `PaneAlive` membership, `Capture` args. Plus one
  integration test gated on `$TMUX` (skipped when absent).
- **`store` (real DuckDB, `t.TempDir()`):** schema bootstrap; upsert category behavior
  (sticky `name`/`started_at`; refresh-when-present `tmux_*` where a NULL preserves the prior
  value; `in_tmux` never downgraded by a tmux-less event); status transitions; `List` ordering
  (newest-first by `started_at`); JSON contract shape (snake_case keys, RFC3339 timestamps,
  empty-string for unset VARCHARs); `Remove`; `Get`; READ_ONLY reader **and its retry path**;
  concurrent-writer retry (N goroutines upserting, all succeed eventually).
- **Hook end-to-end:** feed JSON to `hook.Run` with a temp DB + faked tmux env; assert the row
  and that the process would exit 0 on bad input.
- **Commands:** `go vet ./...`, `gofmt -l .`, `go test ./...` all green.

---

## 12. README (`docs/readme.md`)

Sections to write:

1. **What ccs is** + one-line value prop.
2. **Install / build** — `CGO_ENABLED=1 go build -o ccs .`, C-toolchain note, where to put the
   binary (on `$PATH`).
3. **Claude Code hooks** — copy-paste `~/.claude/settings.json` block for the core set
   (`SessionStart`, `UserPromptSubmit`, `Stop`, `SessionEnd`, `Notification`), using exec form
   (`"command": "ccs", "args": ["hook", "<Event>"]`), plus the manual test one-liner + `echo $?`.
4. **tmux popup** — `bind C-j display-popup -E -w 80% -h 60% -T ' ccs ' 'ccs pick'`, plus the
   explicit inline fzf form as an alternative; note `-EE` to keep the popup open on Esc.
5. **Nerd Font requirement** + the status icon legend (the table from §4).
6. **fzf search** — what's searchable (session name, path, tmux session), keybinds
   (enter=jump, ctrl-x=remove, ctrl-r=reload), preview pane.
7. **Storage location** — `~/.local/share/ccs/sessions.db` (XDG).

---

## 13. Phase-2 backlog (not now)

- Auto-prune/hide ended + dead-pane sessions (with a `--all` flag to still see them).
- `PreToolUse`/`PostToolUse` tracking + `running-tool` status (gated behind a config flag).
- `StopFailure` → `error` status.
- `ccs install-hooks` (merge into `settings.json`).
- Write daemon if contention is measured.
- Liveness-based dimming in `list` (cross-check `list-panes -a` once per list).
