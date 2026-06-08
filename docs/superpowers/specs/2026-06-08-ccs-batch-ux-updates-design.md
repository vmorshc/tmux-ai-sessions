# ccs — batch UX updates (status-bar idle badge · preview tail · Ctrl-d remove)

**Date:** 2026-06-08
**Status:** approved design, ready for implementation plan

A batch of three independent, user-facing tweaks to `ccs`:

1. **Idle badge** — show `idle` sessions in the tmux status line, styled like the
   `waiting` badge but green.
2. **Preview tail** — the picker preview shows only the last N lines that fit the
   preview pane (sized to it), instead of a 200-line scrollable buffer.
3. **Remove key** — the picker's remove action moves from `Ctrl-x` to `Ctrl-d`.

These are orthogonal and can be implemented/reviewed independently, but ship together.

---

## Decisions (locked with the user)

| Topic | Decision | Rationale |
|---|---|---|
| Idle badge style | **Green block**, mirroring the waiting badge: `#[fg=black,bg=green,bold] 󰏤 N idle #[default]` | User: "like waiting but green." |
| Idle badge glyph | `glyphIdle` = `\U000F03E4` (nf-md-pause `󰏤`), the same glyph the picker legend uses for idle (README L155) | Consistency with the picker. |
| Idle aging | **None** — count every `idle` row regardless of age | User prunes stale rows manually (Ctrl-d / `ccs rm`). Idle is the normal resting state, not a transient alert. |
| Waiting aging | **Unchanged** — keep the 30-minute `waitingStale` window | A killed `waiting` agent must self-clean so the alert can't get stuck. |
| Badge order | **Waiting first, then idle**, single space between | Waiting is the urgent signal. |
| Picker idle icon | **Unchanged** (stays dim grey via `colorFor`) | Only the *status-bar badge* is green; the picker list is a separate context. |
| Preview long lines | **Truncate** (drop `wrap`) | Guarantees the tail fits with zero scroll, ever. |
| Preview height source | `FZF_PREVIEW_LINES` (content rows, excludes border); default **20** outside fzf | Sizes the tail to the actual preview. |

---

## Research facts this design relies on

Verified via docs + live tests (subagent lookups, 2026-06-08):

- **fzf exports `FZF_PREVIEW_LINES` / `FZF_PREVIEW_COLUMNS`** to the `--preview`
  command (since fzf **0.18.0**). They measure the content area *inside* the preview,
  **excluding** any border drawn by `--preview-window border-bottom`. So
  `content_budget = FZF_PREVIEW_LINES − header_lines` fits exactly.
- **fzf does NOT re-run the preview command on resize** by default (only on
  selection/focus change). To re-run after a popup/terminal resize, bind the `resize`
  event: `--bind 'resize:refresh-preview'`.
- **`ctrl-x` has no default binding** in core fzf; **`ctrl-d` defaults to
  `delete-char/eof`** (aborts fzf when the query is empty). A plain
  `--bind 'ctrl-d:…'` **fully overrides** it — no leftover EOF/abort. `esc`,
  `ctrl-c`, `ctrl-g`, `ctrl-q` remain bound to `abort`.
- **`tmux capture-pane -p -e` with no `-S`** captures the **visible screen only**
  (line 0 = top of visible; negative = scrollback; `-E` default = bottom of visible).
  `-e` keeps color; `-p` writes to stdout. `-N` (pad) and `-C` (octal-escape) would
  hurt a colored preview and must not be used.
- **`capture-pane` emits bottom blank rows and does not strip whole trailing blank
  lines** — the caller must trim them. (Per-line trailing spaces are already stripped
  by default.)

---

## Change 1 — Idle badge in the tmux status bar

### `internal/render/render.go`

Add `IdleBadge`, mirroring the existing `WaitingBadge` but green and using the idle
glyph:

```go
// IdleBadge returns the tmux status fragment for n idle sessions, or "" when
// n <= 0. Same block style as the waiting badge but green — idle is "agent
// finished, your turn". Uses the idle glyph (nf-md-pause), matching the picker.
func IdleBadge(n int) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf("#[fg=black,bg=green,bold] %s %d idle #[default]", glyphIdle, n)
}
```

Add a small joiner so the show/hide logic stays in Go (empty fragments drop out):

```go
// StatusBadges joins non-empty status fragments with a single space, in the order
// given (waiting before idle). Returns "" when all fragments are empty, so the
// status line collapses to nothing when there's neither.
func StatusBadges(fragments ...string) string {
	out := make([]string, 0, len(fragments))
	for _, f := range fragments {
		if f != "" {
			out = append(out, f)
		}
	}
	return strings.Join(out, " ")
}
```

(`strings` is already imported in render.go.)

### `internal/cli/cli.go`

Rewrite the testable core `statusBar` to count both statuses — `waiting` keeps the
freshness window, `idle` has none:

```go
func statusBar(w io.Writer, sessions []session.Session, now time.Time) {
	waiting, idle := 0, 0
	cutoff := now.Add(-waitingStale)
	for _, s := range sessions {
		switch s.Status {
		case session.Waiting:
			if s.UpdatedAt.After(cutoff) {
				waiting++
			}
		case session.Idle:
			idle++ // no aging by design — stale idle rows are pruned manually
		}
	}
	fmt.Fprintln(w, render.StatusBadges(render.WaitingBadge(waiting), render.IdleBadge(idle)))
}
```

`StatusBar` (the public wrapper that opens the DB) is unchanged. When both counts are
zero, `StatusBadges` returns `""` and `Fprintln` prints an empty line — identical to
today's "badge vanishes" behavior.

### Behavior note

`status-right-length` of 100 (already in the docs) comfortably fits both badges. The
combined fragment looks like:

```
#[fg=black,bg=yellow,bold] 󰂞 1 waiting #[default] #[fg=black,bg=green,bold] 󰏤 2 idle #[default]
```

---

## Change 2 — Preview shows only the last N lines that fit

### `internal/tmux/tmux.go`

Replace `Capture(paneID string, lines int)` with a visible-screen capture (no
scrollback, so there's nothing to scroll):

```go
// CaptureVisible returns the currently visible content of paneID with color
// escapes (-e), captured from the live screen only (no scrollback). Trailing blank
// rows are included verbatim; the caller trims and tails them.
func CaptureVisible(paneID string) (string, error) {
	out, err := run("capture-pane", "-p", "-e", "-t", paneID)
	return string(out), err
}
```

### `internal/cli/cli.go`

Add `strconv` to imports. Add two helpers and use them in `Show`:

```go
const (
	previewHeaderLines = 4  // Show prints: name, cwd, status/age, blank
	previewDefaultBody = 20 // body lines when not run under fzf
)

// previewBody is how many capture lines to show: the preview content height
// (FZF_PREVIEW_LINES excludes the border) minus the header, or a 20-line default
// outside fzf. Always >= 1.
func previewBody() int {
	body := previewDefaultBody
	if v, err := strconv.Atoi(os.Getenv("FZF_PREVIEW_LINES")); err == nil && v > 0 {
		body = v - previewHeaderLines
	}
	if body < 1 {
		body = 1
	}
	return body
}

// lastLines drops trailing blank/whitespace-only lines, then returns the last n
// lines with a trailing newline. capture-pane emits bottom blank rows and won't
// trim them, so we do. Returns "" when nothing remains.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}
```

In `Show`, the header (`name`, `cwd`, `status/age`, blank) is unchanged. Replace the
capture call:

```go
	if s.InTmux && tmux.PaneAlive(s.TmuxPaneID) {
		if out, err := tmux.CaptureVisible(s.TmuxPaneID); err == nil {
			fmt.Fprint(w, lastLines(out, previewBody()))
			return nil
		}
	}
	fmt.Fprintln(w, "(pane unavailable)")
```

**Known minor limitation:** tailing colored output can drop the opening SGR of a
color that began above the cut, so the first preview line may render in the default
color until the next escape. Acceptable for a glance preview; not worth prepending a
reset.

### `pickScript` (preview-window + resize)

- Drop `,wrap` → `--preview-window='up,65%%,border-bottom'` (truncate long lines).
- Add `--bind 'resize:refresh-preview'` so a popup/terminal resize re-runs
  `ccs show` with the new `FZF_PREVIEW_LINES`.

---

## Change 3 — `Ctrl-d` removes (was `Ctrl-x`)

In `pickScript`, rebind the remove action:

```
--bind 'ctrl-d:execute-silent(%[1]s rm {7})+reload(%[1]s list --format fzf)'
```

(Remove the `ctrl-x` bind entirely.) The plain `--bind` fully overrides fzf's default
`ctrl-d` (`delete-char/eof`); document that `ctrl-d` no longer deletes a char / EOFs,
and that `esc`/`ctrl-c` still abort.

### Resulting `pickScript` (for reference)

```go
func pickScript(self string) string {
	return fmt.Sprintf(
		`%[1]s list --format fzf | fzf `+
			`--delimiter='\t' --with-nth=1,2,3,4,5 --nth=2,3,4 --ansi `+
			`--layout=reverse --no-sort --prompt='ccs> ' `+
			`--preview '%[1]s show {7}' --preview-window='up,65%%,border-bottom' `+
			`--bind 'resize:refresh-preview' `+
			`--bind 'ctrl-d:execute-silent(%[1]s rm {7})+reload(%[1]s list --format fzf)' `+
			`--bind 'ctrl-r:reload(%[1]s list --format fzf)' `+
			`--bind 'enter:become(%[1]s jump {6})'`,
		self)
}
```

---

## Tests

### `internal/tmux/tmux_test.go`

- **`TestCaptureBuildsArgs`** (L96) must be rewritten for `CaptureVisible`: expected
  args become `{"capture-pane", "-p", "-e", "-t", "%3"}` (no `-S`/`-50`), and the call
  becomes `CaptureVisible("%3")`.

### `internal/render/render_test.go`

- Add `TestIdleBadgeZeroIsEmpty` / `TestIdleBadgeNonZero` (mirror the WaitingBadge
  tests; assert `glyphIdle`, `"N idle"`, and the `bg=green` style).
- Add `TestStatusBadges`: empties drop out; order preserved; all-empty → `""`;
  one-present → no surrounding space.

### `internal/cli/cli_test.go`

- **`TestStatusBarZeroIsEmptyLine`** (L123) currently seeds a single `Idle` session
  and expects an empty line. Idle now counts → change the fixture status to
  `session.Working` (or `Ended`) so the "nothing to show" case still holds.
- **`TestStatusBarCountsFreshWaiting`** (L107) still passes (asserts `Contains("2
  waiting")`); note the idle fixture row now also yields `"1 idle"` in the output.
- Add **`TestStatusBarCountsIdleNoAging`**: idle rows both fresh and old (e.g. 2h)
  are all counted.
- Add **`TestStatusBarCombinedWaitingAndIdle`**: output contains both `"X waiting"`
  and `"Y idle"`, with waiting before idle (check via index).
- Add **`TestLastLines`**: trailing blank lines trimmed; last-N slice; `n` larger
  than input returns all; empty/blank-only input → `""`.
- **`TestPickScriptLayout`** (L143): assert `up,65%,border-bottom` present **and**
  `,wrap` absent; assert `ctrl-d:execute-silent` remove bind present and `ctrl-x`
  absent; assert `resize:refresh-preview` present.

All tests run via `go test ./...`; CGO is mandatory (`CGO_ENABLED=1`).

---

## Documentation updates

Fold the verified research into the per-topic docs (repo convention) and update the
user-facing README.

- **`README.md`**
  - §2 keybind table: `Ctrl-x` → `Ctrl-d`; add a one-line note that `Ctrl-d`
    overrides fzf's default delete-char/eof (esc/ctrl-c still abort).
  - §2 preview line: "shows the last N lines that fit the preview (sized to the
    pane; long lines truncated, no scroll)."
  - §3 status-bar badge: document the green `idle` badge alongside the yellow
    `waiting` one; note idle is **not** aged off (prune via Ctrl-d / `ccs rm`), while
    waiting still ages at 30 min.
  - §4 legend: clarify the grey color is the *picker icon*; the *status-bar* idle
    badge is green.
  - §5 search section: "they power Enter (jump) and **Ctrl-d** (remove)."
- **`docs/fzf.md`** — add `FZF_PREVIEW_LINES`/`COLUMNS` (sizing, border-excluded,
  since 0.18.0); no-rerun-on-resize + `resize:refresh-preview`; `ctrl-d` default and
  full override. Update the "complete example" to drop `wrap` and use `ctrl-d`.
- **`docs/tmux.md`** — add the `capture-pane` `-S`/`-E` reference frame, "visible
  screen + tail in Go" recommendation, and trailing-blank trimming; note the change
  from `-S -200` to visible-only.
- **`docs/tmux-status.md`** — extend §4 with the green `idle` badge variant and the
  no-aging decision for idle.

---

## Files touched

| File | Change |
|---|---|
| `internal/render/render.go` | `IdleBadge`, `StatusBadges` |
| `internal/cli/cli.go` | `statusBar` (idle, no aging, join); `Show` (`previewBody` + `lastLines` + `CaptureVisible`); `pickScript` (no wrap, resize bind, ctrl-d); import `strconv` |
| `internal/tmux/tmux.go` | `Capture` → `CaptureVisible` |
| `internal/tmux/tmux_test.go` | rewrite `TestCaptureBuildsArgs` |
| `internal/render/render_test.go` | `IdleBadge` + `StatusBadges` tests |
| `internal/cli/cli_test.go` | fix `TestStatusBarZeroIsEmptyLine`; add idle/combined/lastLines tests; update `TestPickScriptLayout` |
| `README.md` | §2/§3/§4/§5 updates |
| `docs/fzf.md`, `docs/tmux.md`, `docs/tmux-status.md` | fold in research facts |

## Out of scope

- Greening the picker list's idle icon (only the status-bar badge changes).
- Any change to the `waiting` badge, its 30-min window, or the hook→status mapping.
- New preview chrome (scroll keybinds, etc.) — explicitly removed, not added.
