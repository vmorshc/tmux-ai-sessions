# ccs Improvements — Design Spec

- **Status:** Approved for planning
- **Date:** 2026-06-03
- **Module:** `ccs` (Go 1.26, CGO required)
- **Supersedes:** sections §4, §5, §7, §8, §13 of `docs/superpowers/specs/2026-06-02-ccs-claude-code-sessions-design.md` (the rest of that spec still stands)
- **Source of truth:** `docs/requirements.md` + `docs/{duckdb,fzf,tmux,tmux-status,claude-code-hooks}.md` (verified research)

---

## 1. Overview

A focused improvements round on the existing `ccs` binary. Six changes, all building on the
shipped phase-1 implementation:

1. **Typed status + a `session` domain package** — replace the bare `string` status with a
   `session.Status` type, and move the `Session` model, `Payload`, and session-assembly logic
   out of `internal/hook` into a new `internal/session` package.
2. **Hooks throw statuses directly** — `ccs hook <status>`; delete all Claude Code event-name
   strings from Go. The event→status mapping lives entirely in `settings.json`.
3. **tmux-centered identity** — one tracked session per pane: a new session in a reused pane
   evicts the previous occupant instead of stacking a stale duplicate.
4. **`ccs status-bar`** — a tmux status-line badge showing the count of `waiting` sessions,
   plus a `refresh-client -S` nudge from the hook path for sub-second updates.
5. **fzf layout** — remove the `--header`; preview on top, then the search line, then the list.
6. **Docs** — bring `readme.md`, `fzf.md`, `requirements.md`, and the hooks doc into lockstep.

Phase-1 goals (G1 capture, G2 list, G3 navigate, G4 agent-agnostic) are all preserved; G4 is
**improved** — moving the CC-event→status mapping into `settings.json` removes the only place
Claude-specific event names lived in the core.

### Verification record

Every non-obvious claim below was adversarially verified before this spec was written
(workflow `verify-ccs-design`, 4 parallel verifiers, 2026-06-03), grounded in the actual code,
the Go 1.26.3 stdlib source, live `fzf` 0.73.1, and the bundled DuckDB 1.5.3:

- `database/sql` **can** `Scan` a `VARCHAR` into a `*session.Status` (named string type) — it
  falls through `convertAssignRows`' reflect tail (`reflect.String` branch, added for
  user-defined types) regardless of whether the driver returns `string` or `[]byte`. The write
  direction works too (`driver.defaultConverter` handles `reflect.String`).
- `json.Marshal` of a named string type emits the **bare string** — the `list --format json`
  contract is byte-identical.
- The proposed import graph is **acyclic** (topo order: `paths, tmux, session, store, render, cli, hook, main`).
- `--preview-window='up,…'` + `--layout=reverse` renders **preview / prompt / list**
  top-to-bottom; `border-bottom` is a valid token on fzf 0.73.1.
- A `BeginTx` → `DELETE` → `INSERT … ON CONFLICT` → `Commit` is **atomic on one connection**;
  DuckDB's pre-1.2.0 over-eager-constraint bug does not apply (we bundle 1.5.3).
- `OpenReadOnly` **hard-fails** (not queues) while a writer holds the lock, so `status-bar`
  must swallow errors to an empty line.

---

## 2. Package architecture: `internal/session` + typed status

### New package `internal/session`

Owns the domain types and the assembly logic. **No import cycle**: `session` imports only
`tmux` (for `Loc`); `store`, `render`, and `hook` import `session`.

**`internal/session/status.go`**

```go
package session

type Status string

const (
	Active  Status = "active"
	Working Status = "working"
	Idle    Status = "idle"
	Waiting Status = "waiting"
	Ended   Status = "ended"
)

// ParseStatus validates a thrown status string. Unknown → ("", false) → caller no-ops.
func ParseStatus(s string) (Status, bool) {
	switch Status(s) {
	case Active, Working, Idle, Waiting, Ended:
		return Status(s), true
	}
	return "", false
}
```

**`internal/session/session.go`** — the `Session` struct (moved verbatim from
`internal/store/session.go`, JSON tags unchanged; the `Status` field becomes `Status` type),
the `Payload` struct (moved from `internal/hook`), and the assembly logic:

```go
// Payload holds the documented hook stdin fields ccs reads. Agent-neutral; absent fields
// stay zero. NotificationType is read so the hook adapter can refine idle_prompt (see §3).
type Payload struct {
	SessionID        string `json:"session_id"`
	TranscriptPath   string `json:"transcript_path"`
	Cwd              string `json:"cwd"`
	Source           string `json:"source"`
	Model            string `json:"model"`
	SessionTitle     string `json:"session_title"`
	Prompt           string `json:"prompt"`
	NotificationType string `json:"notification_type"`
}

// Build assembles a Session from a resolved status, payload, and optional tmux location.
// loc == nil → non-tmux (InTmux=false, tmux_* empty).
func Build(status Status, p Payload, loc *tmux.Loc, now time.Time) Session
```

- **Name candidate is field-first** (was event-keyed): `prompt` if non-empty, else
  `session_title`; one-lined and truncated to **80 runes**. Sticky in the store, so a
  `working` event with no prompt/title (e.g. `PostToolUse`) keeps the existing name via
  `name = COALESCE(NULLIF(sessions.name,''), excluded.name)`.
- `agent` stays the constant `"claude-code"` (sticky on first insert).
- **Stickiness consequence (intended):** if `SessionStart`(active) lands first with a
  `session_title`, that title sticks and a later first prompt does not override it. Documented,
  not a bug.

### Deletions / signature changes elsewhere

- `internal/hook`: delete `StatusFor`, the CC event-name strings, `Payload`, and the
  `nameCandidate`/`oneLine`/`truncateRunes` helpers (all moved to `session`). The
  `hook_event_name` field is dead (never read as a guard) and is dropped.
- `internal/store`: `Session` moves out; `store` imports `session` and its `Upsert`/`List`/
  `Get` use `session.Session`. The `selectCols`/`upsertSQL` SQL strings and the scan code are
  unchanged (scanning into `*session.Status` is verified safe); only the `Upsert` **method body**
  changes — it gains the pane-eviction transaction path (§4).
- `internal/render`: `glyphFor`, `colorFor`, and `Icon` change their parameter from `string`
  to `session.Status`, and `FZFLine` takes `session.Session`. **This is mandatory** — a named
  type is not assignable to a `string` parameter, so leaving these as `string` is a compile
  error at the `Icon(s.Status, …)` call site. The `switch` bodies compare against the typed
  constants. `fmt`-based usage (`Fprintf("%s", s.Status)`) is unaffected.
- `internal/cli`: imports `session` for the `status-bar` count; otherwise wiring-only.

---

## 3. Direct-throw hooks (`ccs hook <status>`)

The CLI argument **is a ccs status**, not a Claude Code event name. The event→status mapping
lives in `settings.json`.

### Hook flow (`internal/hook`)

```go
func run(statusArg string, stdin io.Reader, dbPath string, now time.Time) error {
	status, ok := session.ParseStatus(statusArg)
	if !ok {
		return nil // unknown status: silent no-op (still exit 0)
	}
	b, _ := io.ReadAll(stdin)
	var p session.Payload
	_ = json.Unmarshal(b, &p) // tolerate partial/empty/garbage stdin
	if p.SessionID == "" {
		return nil
	}

	// CC-adapter refinement (the ONE Claude-specific literal, confined to the hook boundary):
	// a "waiting" Notification whose notification_type is idle_prompt means "Claude is idle,
	// type your next prompt" — not attention-needed — so demote it to idle.
	if status == session.Waiting && p.NotificationType == "idle_prompt" {
		status = session.Idle
	}

	var loc *tmux.Loc
	if paneID := tmux.CurrentPaneID(); paneID != "" {
		if l, err := tmux.Locate(paneID); err == nil {
			loc = &l
		}
	}

	s := session.Build(status, p, loc, now)
	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Upsert(context.Background(), s); err != nil {
		return err
	}
	tmux.RefreshStatus() // best-effort status-line nudge (§5)
	return nil
}
```

`main.dispatchHook` passes `args[1]` as `statusArg`; it still **always exits 0** via the
deferred `recover()`/`os.Exit(0)`. stdout stays silent.

> **Design note on the demotion:** per the design decision, the badge accuracy is worth one
> CC-specific string (`"idle_prompt"`). It lives in the `hook` adapter — the Claude Code
> integration boundary — so the `session` domain package stays CC-free. It also keeps the
> `notification_type` column meaningful (it is now read, not dead weight).

### Recommended `settings.json` (exec form)

| Claude Code hook | matcher | command | resulting status |
|---|---|---|---|
| `SessionStart` | `""` | `ccs hook active` | active |
| `UserPromptSubmit` | — | `ccs hook working` | working |
| `Stop` | — | `ccs hook idle` | idle |
| `SessionEnd` | — | `ccs hook ended` | ended |
| `Notification` | `""` | `ccs hook waiting` | waiting *(idle_prompt→idle, see above)* |
| `PostToolUse` | `""` | `ccs hook working` | working — **clears `waiting`** after a granted permission |
| `ElicitationResult` | `""` | `ccs hook working` | working — **clears `waiting`** after an elicitation answer |

`PostToolUse` + `ElicitationResult` are in the **default** set (decision: instant
`waiting`→`working`). They fire on every tool call / elicitation, so each is a fast local
upsert + `refresh-client`. This is the direct fix for "sessions stack in `waiting`": granting a
permission fires `PostToolUse`→working immediately, instead of waiting for the next `Stop`.

Because the mapping is pure config, it is retunable without rebuilding `ccs` (e.g. a user who
wants a permission-only badge can instead wire `PermissionRequest`/`Elicitation`→`waiting`).

> **Trade-off (accepted, documented):** direct-throw discards the `hook_event_name` sanity
> cross-check — a mis-wired `settings.json` (wrong status on a hook) is silently recorded.
> Document that the mapping is authoritative; optionally log `hook_event_name` under
> `CCS_DEBUG`.

---

## 4. tmux-centered identity: one session per pane

`store.Upsert` becomes pane-aware. When the incoming session is in tmux **with a non-empty
pane id**, it evicts any other session bound to that pane inside one transaction; otherwise it
is the existing single-statement upsert.

```go
func (s *Store) Upsert(ctx context.Context, x session.Session) error {
	if x.InTmux && x.TmuxPaneID != "" {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback() // no-op after Commit
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM sessions WHERE tmux_pane_id = ? AND session_id <> ?`,
			x.TmuxPaneID, x.SessionID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, upsertSQL, args(x)...); err != nil {
			return err
		}
		return tx.Commit()
	}
	_, err := s.db.ExecContext(ctx, upsertSQL, args(x)...)
	return err
}
```

- **The Go gate `x.InTmux && x.TmuxPaneID != ""` is load-bearing**, not cosmetic. Non-tmux rows
  store `tmux_pane_id = ''` (empty string, never NULL), so an ungated `DELETE … WHERE
  tmux_pane_id = '' …` would mass-delete every other non-tmux session. (Reproduced in
  verification.) Do **not** rely on a SQL predicate alone.
- The `session_id <> ?` clause makes a same-session re-fire in the same pane a **no-op** (the
  row being upserted is excluded from the delete) and only evicts a *different* session_id that
  was occupying the pane — i.e. "newest session per pane wins."
- The transaction prevents a window where a concurrent reader sees the pane with zero rows.
  `SetMaxOpenConns(1)` is satisfied: a `Tx` pins one connection, so DELETE + upsert run on it;
  the deferred `Rollback` guards against a forgotten path deadlocking the single connection.

This is what removes the stale-duplicate rows when you start a fresh Claude session in a pane
that already had one.

---

## 5. tmux status bar: `ccs status-bar`

### Subcommand

`cli.StatusBar(w)` opens the store **read-only**, counts `waiting` sessions within a freshness
window, and prints a styled tmux fragment or an **empty line** — and **never errors** (any
failure → empty line, so the status bar never spams or breaks).

```go
const waitingStale = 30 * time.Minute

// StatusBar prints a tmux status fragment: a bell badge when sessions wait, else empty line.
func StatusBar(w io.Writer) error { /* uses time.Now(); delegates to a testable core */ }

// core (testable): count session.Waiting with UpdatedAt within the freshness window.
func statusBar(w io.Writer, sessions []session.Session, now time.Time) {
	n := 0
	cutoff := now.Add(-waitingStale)
	for _, s := range sessions {
		if s.Status == session.Waiting && s.UpdatedAt.After(cutoff) {
			n++
		}
	}
	fmt.Fprintln(w, render.WaitingBadge(n))
}
```

```go
// render.WaitingBadge returns the tmux badge for n waiting sessions, or "" when n == 0.
func WaitingBadge(n int) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf("#[fg=black,bg=yellow,bold] %s %d waiting #[default]", glyphWaiting, n)
}
```

- **The freshness window is mandatory, not optional.** Without it the badge gets *permanently
  stuck*: a session that was `waiting` when its agent was killed (no `SessionEnd`) and whose
  pane is never reused (so pane-eviction never clears it) — or any non-tmux waiting row — would
  be counted forever. `updated_at >= now − 30m` ages these off. (`ended` is naturally excluded;
  the cutoff covers the killed-agent and non-tmux cases.)
- Reuses the same `waiting` bell glyph (`U+F009E`) and bold-yellow language as the picker.
- Wired into `main.go`'s switch: `case "status-bar": cli.StatusBar(os.Stdout)`.

### Instant updates — `tmux.RefreshStatus`

```go
// RefreshStatus best-effort nudges the current client's status line. In-tmux only; errors
// ignored (refresh-client -S exits 1 when detached, which is harmless).
func RefreshStatus() {
	if !InsideTmux() {
		return
	}
	_, _ = run("refresh-client", "-S")
}
```

Called from `hook.run` after a successful upsert (§3). Turns the status bar from a poll into a
push: the badge appears/clears within ≤1s instead of up to `status-interval` seconds.
*Limitation (documented in the func comment):* updates only the current client; other clients
attached to the same session catch up on the next `status-interval` tick.

### `.tmux.conf` (documented in README)

```tmux
set -g status-interval 5
set -g status-right-length 100
set -g status-right '#(ccs status-bar) #[fg=cyan]%H:%M#[default] '
```

---

## 6. fzf layout

`cli.Pick` drops the `fzfHeader` constant and the `--header=` flag. New preview/layout:

```
ccs list --format fzf | fzf \
  --delimiter='\t' --with-nth=1,2,3,4,5 --nth=2,3,4 --ansi \
  --layout=reverse --no-sort --prompt='ccs> ' \
  --preview 'ccs show {7}' --preview-window='up,65%,border-bottom,wrap' \
  --bind 'ctrl-x:execute-silent(ccs rm {7})+reload(ccs list --format fzf)' \
  --bind 'ctrl-r:reload(ccs list --format fzf)' \
  --bind 'enter:become(ccs jump {6})'
```

- Visual order top→bottom: **preview (65%) / `ccs>` search / session list** — verified against
  fzf 0.73.1. `border-bottom` draws the separator line under the preview (`border-line` is the
  idiomatic synonym if the preview ever moves).
- Field indices, `--with-nth`/`--nth`, and `become(ccs jump {6})` are unchanged, so all actions
  still resolve. Column padding in `FZFLine` stays (keeps columns aligned without a header).
- Removing the header drops the only column legend; acceptable (the colored status glyph is
  self-evident, and `ccs show` describes the row).

---

## 7. Data model

**No schema change.** The `sessions` table is unchanged. Notes:

- `status` is still stored/serialized as the same lowercase strings; `session.Status` is a
  `type Status string` over those exact values, so the DuckDB column and the JSON contract are
  byte-identical.
- `notification_type` is **now read** (the idle_prompt demotion, §3) — no longer forward-only
  dead weight. Still stored and serialized as before.
- `model` and `transcript_path` remain stored-but-not-displayed forward-compat fields.

---

## 8. Testing strategy (TDD)

Existing tests **will not compile/pass** without the updates below; treat them as part of the change.

**New / rewritten:**

- `session.ParseStatus` — table test: the 5 valid statuses → `(status, true)`; unknown/empty →
  `("", false)`. (Replaces `TestStatusForMapping`.)
- `session.Build` — status + payload + loc → assembled `Session`; name field-first
  (`prompt` beats `session_title`; falls back to title; empty when neither); 80-rune
  truncation; `loc == nil` → `InTmux=false` and empty `tmux_*`.
- `hook.run` — args are now **statuses** (`"working"`, `"idle"`, …) not event names; add
  `TestRunDemotesIdlePrompt` (`waiting` + `notification_type:"idle_prompt"` → stored `idle`);
  keep unknown-status no-op (rename from the old `PreToolUse` case) and garbage-stdin tolerance.
- `store` — pane-eviction: two distinct `session_id`s sharing pane `%3` → newest upsert leaves
  exactly one row; non-tmux coexist: two empty-`pane_id` rows survive a co-upsert (the Go gate
  works); same-session re-fire in the same pane is a no-op.
- `render.WaitingBadge` — `0 → ""`; `n>0 →` styled fragment containing the bell glyph and `n`.
- `render` — `Icon`/`glyphFor`/`colorFor`/`FZFLine` updated to `session.Status`/`session.Session`.
- `cli.StatusBar` — waiting count within the freshness window; `ended` and stale (`updated_at`
  older than 30m) excluded; empty line when zero or when the DB is missing; never returns an
  error. `Pick` no longer emits `--header`.
- `tmux.RefreshStatus` — via the `run` seam: asserts `refresh-client -S`; no-op when
  `InsideTmux()` is false.

**Type rename:** every `store.Session` reference in `render_test.go`/`cli_test.go`/
`store_test.go` becomes `session.Session`.

`go vet ./...`, `gofmt -l .`, `go test ./...` must be green (CGO_ENABLED=1).

---

## 9. Documentation updates (in lockstep)

- **`docs/readme.md`** — rewrite: direct-throw `settings.json` block (full 7-hook set, exec
  form), the `PostToolUse`/`ElicitationResult` "clears waiting" note, the `idle_prompt`→idle
  behavior, the new fzf layout/keybinds (no header, preview-up), a `ccs status-bar` +
  `.tmux.conf` section, the one-session-per-pane behavior, and the
  "mapping is authoritative/unchecked" caveat. Manual-test one-liner becomes
  `… | ccs hook active`.
- **`docs/fzf.md`** — add the `up,65%,border-bottom,wrap` + `--layout=reverse` example and the
  preview/prompt/list visual order (it currently only documents the old `right,55%` preview).
- **`docs/requirements.md`** — replace the proposed-hooks block with the final direct-throw
  `settings.json`.
- **`docs/claude-code-hooks.md`** — drop the "gate `PostToolUse`/`ElicitationResult` behind a
  flag / phase-2" framing in §3/§5; they are now in the default set.
- **`docs/superpowers/specs/2026-06-02-…md`** — add a one-line "superseded by 2026-06-03 for
  §4/§5/§7/§8/§13" pointer (do not rewrite history).

---

## 10. Out of scope (unchanged from the original spec)

Auto-prune of ended sessions beyond the status-bar freshness window; `StopFailure`→`error`
status; `ccs install-hooks`; a write daemon; multi-client `refresh-client` fan-out;
liveness-based dimming in `list`. A configurable freshness window / reader-specific retry
budget are noted as possible later tweaks, not built now.
