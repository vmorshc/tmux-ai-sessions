# Design: 3-status model, delete-on-end, and waiting-first sort

**Date:** 2026-06-08
**Status:** Approved (pending written-spec review)
**Topic:** Collapse the session status set, delete on session end, pin waiting sessions to the top of the picker.

## Summary

Three behavior changes to `ccs`, plus the cleanups they imply:

1. **Drop the `active` status.** Stop tracking a session on `SessionStart`; a row is first created when the session starts *working* (or idle/waiting). The `SessionStart` hook wiring goes away.
2. **Drop the `ended` status; delete on `SessionEnd` instead.** The `SessionEnd` event keeps firing `ccs hook ended`, but that now **removes** the session row from the DB rather than storing a terminal status.
3. **Pin `waiting` sessions to the top** of `ccs pick` / `ccs list` / JSON, then order everything else by most-recent activity.

The lifecycle collapses from five statuses to **three — `working`, `idle`, `waiting`** — plus a delete action triggered by `SessionEnd`.

## Motivation

- `active` carried no useful signal: a session that has started but not yet been prompted isn't something the user needs to see or jump to. Tracking from the first real activity is cleaner.
- `ended` rows accumulated as dim tombstones the user had to prune by hand. Deleting on `SessionEnd` makes the DB self-cleaning for the common exit path.
- The picker's whole job is to surface sessions that need attention; `waiting` sessions are exactly those, so they belong at the top.

A secondary, user-requested simplification rides along: **remove the 30-minute `waiting` staleness window entirely.** The user prunes dead sessions by hand (`Ctrl-d` / `ccs rm`); the badge and the sort treat all rows uniformly regardless of age.

## Goals

- Lifecycle = `working` / `idle` / `waiting`; `SessionEnd` deletes the row.
- `waiting` sessions sort first everywhere `List()` feeds (pick, list, json), tiebroken by `updated_at DESC`.
- Status-bar counts come from a dedicated DB aggregate, not a full-row scan.
- Picker icon colors agree with the status-bar badge backgrounds: `idle` → green, `waiting` → yellow.
- Stay agent-agnostic: the `ended`→delete mapping is a hook-boundary adapter detail, like the existing `idle_prompt` refinement.

## Non-goals

- No richer status tiering in the sort (e.g. `working` above `idle`). Only `waiting` is pinned; the rest is pure recency. Easy to add later if wanted.
- No change to the `Upsert` pane-eviction logic, tmux jump path, preview, or fzf keybinds.
- No auto-removal of legacy `active`/`ended` rows already in the DB (see Migration).

## Current behavior (baseline)

- Hooks throw a status directly: `SessionStart→active`, `UserPromptSubmit→working`, `PostToolUse→working`, `ElicitationResult→working`, `Stop→idle`, `Notification→waiting` (demoted to `idle` when `notification_type=idle_prompt`), `SessionEnd→ended`.
- `store.List` orders `COALESCE(started_at, updated_at) DESC`; `ccs pick` runs fzf with `--no-sort`, inheriting that order.
- `cli.StatusBar` loads every row via `List()` and counts `waiting` (only if `updated_at` is within 30 min) and `idle` (no aging) in a Go loop.
- Picker icon colors: `active`→green, `working`→yellow, `waiting`→bold-yellow, `idle`/`ended`→dim grey. Status-bar badges: waiting block `bg=yellow`, idle block `bg=green`.

---

## Design

### A. Status model — `internal/session/status.go`

Remove the `Active` and `Ended` constants. `ParseStatus` accepts exactly three values:

```go
const (
	Working Status = "working"
	Idle    Status = "idle"
	Waiting Status = "waiting"
)

func ParseStatus(s string) (Status, bool) {
	switch Status(s) {
	case Working, Idle, Waiting:
		return Status(s), true
	}
	return "", false
}
```

`"ended"` is no longer a `Status`; it is handled as a delete action in the hook layer (Section B). `"active"` disappears: an un-migrated `SessionStart` hook still throwing `active` hits `ParseStatus → false → silent no-op`, so stale configs degrade gracefully instead of erroring.

### B. Hook layer — `internal/hook/hook.go`

`SessionEnd` keeps its wiring (`ccs hook ended`) but deletes the row. Define the keyword and branch in `run` before the status path. Both paths need `SessionID`, so read the payload once.

```go
// removeKeyword is the hook arg that deletes a session instead of setting a
// status. It is the CC-adapter mapping for SessionEnd (kept as "ended" so existing
// settings.json needs no edit on that line), confined to this boundary like the
// idle_prompt refinement below.
const removeKeyword = "ended"

func run(statusArg string, stdin io.Reader, dbPath string, now time.Time) error {
	remove := statusArg == removeKeyword
	status, ok := session.ParseStatus(statusArg)
	if !remove && !ok {
		return nil // unknown arg: silent no-op (still exit 0)
	}

	b, _ := io.ReadAll(stdin)
	var p session.Payload
	_ = json.Unmarshal(b, &p)
	if p.SessionID == "" {
		return nil // nothing to key on
	}

	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	if remove {
		if err := st.Remove(context.Background(), p.SessionID); err != nil {
			return err
		}
		tmux.RefreshStatus() // badge clears promptly
		return nil
	}

	// idle_prompt refinement (unchanged): a "waiting" Notification that is really
	// "Claude is idle, type your next prompt" demotes to idle.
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
	if err := st.Upsert(context.Background(), s); err != nil {
		return err
	}
	tmux.RefreshStatus()
	return nil
}
```

`Store.Remove` already exists and is used by `ccs rm`; no store change needed for the delete path. The pane-eviction inside `Upsert` is untouched — the first `working` event for a session in a pane still evicts the prior occupant, exactly as `active` used to.

### C. Sort — `internal/store/store.go`

`List` pins `waiting` first, then orders by most-recent activity. `updated_at` is `NOT NULL`, so no `COALESCE`.

```go
// List returns all sessions: waiting first, then most-recently-updated.
func (s *Store) List(ctx context.Context) ([]session.Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+selectCols+`
		FROM sessions ORDER BY (status = ?) DESC, updated_at DESC`, string(session.Waiting))
	...
}
```

`(status = ?)` is a boolean; `DESC` puts `TRUE` (the waiting rows) first, then `updated_at DESC` within each group — so the freshest waiting session sits at the very top, and non-waiting rows follow in recency order. Applies uniformly to `ccs pick`, plain `ccs list`, and `--format json` (all share `List`).

> Contingency: if the duckdb driver rejects a bound parameter inside `ORDER BY`, inline the constant via `fmt.Sprintf("... ORDER BY (status = '%s') DESC, updated_at DESC", session.Waiting)`. The value is a compile-time constant, never user input, so there is no injection concern either way.

### D. Status bar — `internal/store/store.go` + `internal/cli/cli.go`

The status bar needs two integers, not every row. With staleness gone there is no per-row, time-dependent predicate left, so push the count into SQL.

Add to the store:

```go
// StatusCounts returns how many sessions are waiting and idle — the only two
// numbers the status bar needs (no full-row scan like List()).
func (s *Store) StatusCounts(ctx context.Context) (waiting, idle int, err error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE status = ?),
			COUNT(*) FILTER (WHERE status = ?)
		FROM sessions`, string(session.Waiting), string(session.Idle))
	err = row.Scan(&waiting, &idle)
	return
}
```

`COUNT(*) FILTER (WHERE …)` is DuckDB-native and never returns NULL (empty table → 0). `cli.StatusBar` calls it instead of `List`, keeping its never-error contract (any failure prints an empty line and returns nil):

```go
func StatusBar(w io.Writer) error {
	// ... dbPath resolve / stat-exists / OpenReadOnly: each failure prints "" + returns nil ...
	waiting, idle, err := st.StatusCounts(context.Background())
	if err != nil {
		fmt.Fprintln(w)
		return nil
	}
	fmt.Fprintln(w, render.StatusBadges(render.WaitingBadge(waiting), render.IdleBadge(idle)))
	return nil
}
```

Delete `const waitingStale` and the pure `statusBar(w, sessions, now)` helper. After this, `cli.List` is the only `List()` caller — `List` becomes purely the full-row read path for pick/list/json.

### E. Render — `internal/render/render.go`

Picker icon colors are mapped to the status-bar badge **backgrounds**, so the two UIs agree:

| status  | pick icon            | status-bar block |
|---------|----------------------|------------------|
| working | yellow *(unchanged)* | *(no badge)*     |
| waiting | bold-yellow *(unchanged)* | `bg=yellow` |
| idle    | **green** *(was dim grey)* | `bg=green` |

- Remove `glyphActive` and `glyphEnded` and their cases in `glyphFor`/`colorFor` (`glyphFor` default stays `glyphIdle`).
- Keep all five ANSI color constants — `ansiGreen` is now used by the `idle` icon, not deleted.
- Add `case session.Idle: return ansiGreen` to `colorFor` (previously `idle` fell through to dim).

```go
func colorFor(status session.Status) string {
	switch status {
	case session.Working:
		return ansiYellow
	case session.Waiting:
		return ansiBoldYellow
	case session.Idle:
		return ansiGreen
	default: // unknown / legacy
		return ansiDim
	}
}
```

`waiting` stays bold-yellow (not plain yellow) deliberately: `working` keeps its current plain yellow, so a plain-yellow `waiting` would be indistinguishable from it in the picker — defeating the point of pinning waiting to the top. Bold-yellow reads as the same yellow as the badge while staying distinct from working.

`Icon()` still forces dim for non-tmux rows, so a detached idle session renders grey (the separate "not attached" signal), not green — unchanged. With `active` gone, **green now uniquely means idle** in both the picker and the status bar.

### F. Documentation & settings migration

User-facing / authoritative (in scope):

- **`README.md`**
  - Hooks JSON: delete the `SessionStart` block. Keep the `SessionEnd` block (`["hook","ended"]`) and explain in prose that it removes the row.
  - Smoke test: `ccs hook active` → `ccs hook working`.
  - Aging paragraph (~L140–142): rewrite — badges count all `waiting`/`idle` regardless of age; prune dead rows manually (`Ctrl-d` / `ccs rm`); `SessionEnd` self-cleans the common case.
  - Legend table (~L160–166): remove the `active` and `ended` rows; set the Color column to working=yellow / waiting=bold-yellow / idle=green.
  - Delete the now-obsolete note that the idle badge is green "in the status bar … not grey" — picker and bar agree now.
- **`CLAUDE.md`**: update the lifecycle list (L19) and the Status-mapping bullet (L67–68) — drop `active`, map `SessionStart` to "not tracked," map `SessionEnd` to "delete row."

Research/spec docs (sync the status enumerations and the event→status mapping tables to the 3-status + delete model; historical rationale that is now moot may be trimmed):

- **`docs/requirements.md`** (status list L24; hooks JSON L62–63 `SessionStart`, L71–72 `SessionEnd`).
- **`docs/claude-code-hooks.md`** (§3 mapping table rows for `SessionStart`/`SessionEnd`, the `active/working/idle/waiting/ended` enumerations, the `ended` terminal-override note, example configs).
- **`docs/tmux-status.md`** (status enumeration L194; the "aged off after 30 min" notes L265/L316/L368).

The only edit a user must make to their own `settings.json` is deleting the `SessionStart` entry; the `SessionEnd` line is unchanged.

---

## Migration / backward compatibility

- **Legacy rows** already stored as `active` or `ended` are not auto-deleted (deletion only fires on a fresh `SessionEnd`). They render dim (`glyphFor`/`colorFor` defaults) and sort into the recency pile, until the user prunes them — consistent with "I handle these myself."
- **Un-migrated `settings.json`:** an old `SessionStart→active` hook becomes a harmless no-op (unknown status); an old `SessionEnd→ended` hook already does the new delete (keyword unchanged). So the change is forward-compatible without a forced config edit.

## Test plan

- **`internal/session/status_test.go`** — valid set becomes `{working, idle, waiting}`; `"active"` and `"ended"` move to the invalid/no-op set.
- **`internal/session/session_test.go`** — `Build(Active, …)` → `Build(Working, …)` (assertions are status-agnostic).
- **`internal/render/render_test.go`** — drop `active`/`ended` glyph+color expectations; assert `idle` icon is now green (in-tmux), `waiting` bold-yellow, `working` yellow; non-tmux still dim.
- **`internal/store/store_test.go`** — fixture `Status:"active"` → a valid status; **add** a `List` ordering test (mixed statuses + `updated_at`; assert waiting-first then `updated_at DESC`); **add** a `StatusCounts` test (insert waiting/idle/working rows; assert `(waiting, idle)`; empty table → `(0,0)`).
- **`internal/cli/cli_test.go`** — delete the pure-`statusBar` staleness test (function removed); the `session.Ended` fixture (L113) goes away with it.
- **`internal/hook/hook_test.go`** — **add**: `ccs hook ended` deletes an existing row and no-ops when the session is absent; update/remove any `active` test.

Commands: `CGO_ENABLED=1 go build -o ccs .`, `go test ./...`, `go vet ./... && gofmt -l .`.

## Touch-point checklist

| File | Change |
|---|---|
| `internal/session/status.go` | remove `Active`/`Ended`; `ParseStatus` → 3 values |
| `internal/hook/hook.go` | `removeKeyword="ended"`; delete branch via `Store.Remove`; restructure `run` |
| `internal/store/store.go` | `List` ORDER BY waiting-first; add `StatusCounts` |
| `internal/cli/cli.go` | `StatusBar` uses `StatusCounts`; remove `waitingStale` + pure `statusBar` |
| `internal/render/render.go` | remove `glyphActive`/`glyphEnded` + cases; `idle`→green |
| `README.md` | hooks JSON, smoke test, aging paragraph, legend table, idle-green note |
| `CLAUDE.md` | lifecycle list + status-mapping bullet |
| `docs/requirements.md`, `docs/claude-code-hooks.md`, `docs/tmux-status.md` | sync status enums + mapping |
| `*_test.go` (5 files) | per Test plan |
