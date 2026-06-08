# ccs Batch UX Updates Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a green `idle` badge to the tmux status bar, make the picker preview show only the last lines that fit the pane, and move the picker's remove key from `Ctrl-x` to `Ctrl-d`.

**Architecture:** Three orthogonal changes across `internal/render` (badge strings), `internal/cli` (status counting, preview sizing/tail, fzf picker script), and `internal/tmux` (pane capture). Pure string/logic helpers are unit-tested; the fzf picker script is asserted structurally. Tasks are ordered so each commit compiles and `go test ./...` passes.

**Tech Stack:** Go 1.26, DuckDB via CGO (`CGO_ENABLED=1`, on by default), tmux ≥ 3.2, fzf ≥ 0.60. Spec: `docs/superpowers/specs/2026-06-08-ccs-batch-ux-updates-design.md`.

**Conventions:**
- Build: `CGO_ENABLED=1 go build -o ccs .` (CGO is mandatory; it's the default).
- Tests: `go test ./...` (the `cli`/`store` packages link DuckDB, so CGO must stay on).
- Commit messages: no Claude co-author line (repo convention). Do **not** push.

---

## File-by-file map

| File | Responsibility | Change |
|---|---|---|
| `internal/render/render.go` | badge/format strings | add `IdleBadge`, `StatusBadges` |
| `internal/render/render_test.go` | render tests | add idle/badge-join tests |
| `internal/cli/cli.go` | subcommand handlers | `statusBar` counts idle (no aging); `previewBody`+`lastLines` helpers; `Show` tails; `pickScript` no-wrap+resize+ctrl-d; import `strconv`,`strings` |
| `internal/cli/cli_test.go` | cli tests | fix `TestStatusBarZeroIsEmptyLine`; add idle/combined/`lastLines`/`previewBody` tests; update `TestPickScriptLayout` |
| `internal/tmux/tmux.go` | tmux CLI wrapper | `Capture` → `CaptureVisible` (visible screen only) |
| `internal/tmux/tmux_test.go` | tmux tests | rewrite `TestCaptureBuildsArgs` |
| `README.md` | user docs | §2 keybind/preview, §3 status badge, §4 legend, §5 fields |
| `docs/fzf.md` | fzf research | preview sizing env vars, resize bind, ctrl-d default |
| `docs/tmux.md` | tmux research | capture-pane frame + visible-screen tail |
| `docs/tmux-status.md` | status-bar research | green idle badge variant + no-aging |

---

## Task 1: Idle badge strings (`render.IdleBadge`, `render.StatusBadges`)

**Files:**
- Modify: `internal/render/render.go` (add after `WaitingBadge`, ~line 159)
- Test: `internal/render/render_test.go` (add after `TestWaitingBadgeNonZero`, ~line 169)

- [ ] **Step 1: Write the failing tests**

Append to `internal/render/render_test.go`:

```go
func TestIdleBadgeZeroIsEmpty(t *testing.T) {
	if got := IdleBadge(0); got != "" {
		t.Errorf("IdleBadge(0) = %q, want empty", got)
	}
	if got := IdleBadge(-1); got != "" {
		t.Errorf("IdleBadge(-1) = %q, want empty", got)
	}
}

func TestIdleBadgeNonZero(t *testing.T) {
	got := IdleBadge(2)
	if !strings.Contains(got, "2 idle") || !strings.Contains(got, glyphIdle) {
		t.Fatalf("IdleBadge(2) = %q, want the pause glyph and '2 idle'", got)
	}
	if !strings.Contains(got, "bg=green") {
		t.Fatalf("IdleBadge(2) = %q, want a green background block", got)
	}
}

func TestStatusBadges(t *testing.T) {
	if got := StatusBadges("", ""); got != "" {
		t.Errorf("StatusBadges(empties) = %q, want empty", got)
	}
	if got := StatusBadges("", "X"); got != "X" {
		t.Errorf(`StatusBadges("","X") = %q, want "X"`, got)
	}
	if got := StatusBadges("A", "B"); got != "A B" {
		t.Errorf(`StatusBadges("A","B") = %q, want "A B"`, got)
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/render/ -run 'TestIdleBadge|TestStatusBadges' -v`
Expected: build/compile failure — `undefined: IdleBadge`, `undefined: StatusBadges`.

- [ ] **Step 3: Implement the badges**

In `internal/render/render.go`, add immediately after the `WaitingBadge` function (after line 159):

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

// StatusBadges joins non-empty status fragments with a single space, in the order
// given (waiting before idle). Returns "" when every fragment is empty, so the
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

(`fmt` and `strings` are already imported in render.go; `glyphIdle` already exists.)

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./internal/render/ -run 'TestIdleBadge|TestStatusBadges' -v`
Expected: PASS (3 tests).

- [ ] **Step 5: Commit**

```bash
git add internal/render/render.go internal/render/render_test.go
git commit -m "feat(render): green idle badge and StatusBadges joiner"
```

---

## Task 2: Count idle in the status bar (no aging)

**Files:**
- Modify: `internal/cli/cli.go` (`statusBar` + its doc comment, lines 201-213)
- Test: `internal/cli/cli_test.go` (fix `TestStatusBarZeroIsEmptyLine` line 123; add two tests)

- [ ] **Step 1: Update and add the failing tests**

In `internal/cli/cli_test.go`, replace `TestStatusBarZeroIsEmptyLine` (lines 123-130) — its fixture is currently `session.Idle`, which now counts, so switch it to a status that produces no badge:

```go
func TestStatusBarZeroIsEmptyLine(t *testing.T) {
	now := time.Now()
	var buf bytes.Buffer
	statusBar(&buf, []session.Session{{SessionID: "x", Status: session.Working, UpdatedAt: now}}, now)
	if strings.TrimSpace(buf.String()) != "" {
		t.Fatalf("statusBar with nothing to show = %q, want empty", buf.String())
	}
}
```

Then append these two new tests:

```go
func TestStatusBarCountsIdleNoAging(t *testing.T) {
	now := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)
	sessions := []session.Session{
		{SessionID: "a", Status: session.Idle, UpdatedAt: now.Add(-1 * time.Minute)},
		{SessionID: "b", Status: session.Idle, UpdatedAt: now.Add(-5 * time.Hour)}, // old, still counted
		{SessionID: "c", Status: session.Working, UpdatedAt: now},                  // not idle
	}
	var buf bytes.Buffer
	statusBar(&buf, sessions, now)
	if out := buf.String(); !strings.Contains(out, "2 idle") {
		t.Fatalf("statusBar = %q, want '2 idle' (idle never ages off)", out)
	}
}

func TestStatusBarCombinedWaitingAndIdle(t *testing.T) {
	now := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)
	sessions := []session.Session{
		{SessionID: "w", Status: session.Waiting, UpdatedAt: now.Add(-1 * time.Minute)},
		{SessionID: "i", Status: session.Idle, UpdatedAt: now.Add(-1 * time.Minute)},
	}
	var buf bytes.Buffer
	statusBar(&buf, sessions, now)
	out := buf.String()
	wi := strings.Index(out, "1 waiting")
	ii := strings.Index(out, "1 idle")
	if wi < 0 || ii < 0 {
		t.Fatalf("statusBar = %q, want both '1 waiting' and '1 idle'", out)
	}
	if wi > ii {
		t.Fatalf("statusBar = %q, want waiting before idle", out)
	}
}
```

(`TestStatusBarCountsFreshWaiting` is unchanged — its assertion is `Contains("2 waiting")`, still true even though its idle row now also yields "1 idle".)

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/cli/ -run TestStatusBar -v`
Expected: FAIL on `TestStatusBarCountsIdleNoAging` and `TestStatusBarCombinedWaitingAndIdle` (output has no "idle"); the other two pass.

- [ ] **Step 3: Implement the new counting**

In `internal/cli/cli.go`, replace the comment + body of `statusBar` (lines 201-213) with:

```go
// statusBar is the testable core. It counts waiting sessions within the freshness
// window (a killed agent with no SessionEnd would otherwise raise the alert forever)
// and idle sessions with NO window (idle is a resting state the user prunes by hand).
// Output: the waiting badge then the idle badge, joined; an empty line when neither.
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

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./internal/cli/ -run TestStatusBar -v`
Expected: PASS (4 tests).

- [ ] **Step 5: Commit**

```bash
git add internal/cli/cli.go internal/cli/cli_test.go
git commit -m "feat(cli): count idle sessions in the status bar (no aging)"
```

---

## Task 3: Preview sizing + tail helpers (`previewBody`, `lastLines`)

These are pure helpers added to `cli.go`. They compile and test standalone; `Show` is wired to them in Task 4 (kept separate so each commit stays green).

**Files:**
- Modify: `internal/cli/cli.go` (import block lines 4-19; add helpers before `func Show`, ~line 84)
- Test: `internal/cli/cli_test.go` (append two tests)

- [ ] **Step 1: Write the failing tests**

Append to `internal/cli/cli_test.go`:

```go
func TestLastLines(t *testing.T) {
	// trailing blank/whitespace lines trimmed, last N kept
	if got := lastLines("a\nb\nc\nd\n\n  \n", 2); got != "c\nd\n" {
		t.Errorf("lastLines(_, 2) = %q, want \"c\\nd\\n\"", got)
	}
	// n larger than content returns all (after trimming)
	if got := lastLines("a\nb\n", 10); got != "a\nb\n" {
		t.Errorf("lastLines(_, 10) = %q, want \"a\\nb\\n\"", got)
	}
	// blank-only input -> empty
	if got := lastLines("\n  \n\n", 5); got != "" {
		t.Errorf("lastLines(blank) = %q, want empty", got)
	}
}

func TestPreviewBody(t *testing.T) {
	t.Setenv("FZF_PREVIEW_LINES", "30")
	if got := previewBody(); got != 30-previewHeaderLines {
		t.Errorf("previewBody() with 30 = %d, want %d", got, 30-previewHeaderLines)
	}
	t.Setenv("FZF_PREVIEW_LINES", "") // unset/empty -> default
	if got := previewBody(); got != previewDefaultBody {
		t.Errorf("previewBody() default = %d, want %d", got, previewDefaultBody)
	}
	t.Setenv("FZF_PREVIEW_LINES", "2") // smaller than header -> clamp to >=1
	if got := previewBody(); got != 1 {
		t.Errorf("previewBody() tiny = %d, want 1 (clamped)", got)
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/cli/ -run 'TestLastLines|TestPreviewBody' -v`
Expected: build/compile failure — `undefined: lastLines`, `undefined: previewBody`, `undefined: previewHeaderLines`, `undefined: previewDefaultBody`.

- [ ] **Step 3: Add the imports and the helpers**

In `internal/cli/cli.go`, update the import block (lines 4-19) to add `strconv` and `strings` (gofmt order shown):

```go
import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"ccs/internal/paths"
	"ccs/internal/render"
	"ccs/internal/session"
	"ccs/internal/store"
	"ccs/internal/tmux"
)
```

Then add the constants and helpers immediately before `func Show` (before line 84):

```go
const (
	previewHeaderLines = 4  // Show prints: name, cwd, status/age, blank
	previewDefaultBody = 20 // body lines when not run under fzf
)

// previewBody is how many capture lines the preview should show: the preview content
// height (FZF_PREVIEW_LINES already excludes the border) minus the header, or a
// 20-line default outside fzf. Always >= 1.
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
// lines with a trailing newline. capture-pane emits the pane's bottom blank rows and
// won't trim them, so we do. Returns "" when nothing is left.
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

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./internal/cli/ -run 'TestLastLines|TestPreviewBody' -v`
Expected: PASS (2 tests). (The helpers are not yet called by `Show` — that's Task 4. Unused package-level funcs are legal in Go; the new imports are used by the helpers, so the package still builds.)

- [ ] **Step 5: Commit**

```bash
git add internal/cli/cli.go internal/cli/cli_test.go
git commit -m "feat(cli): preview sizing (previewBody) and tail (lastLines) helpers"
```

---

## Task 4: Capture the visible screen and tail it in `Show`

**Files:**
- Modify: `internal/tmux/tmux.go` (`Capture`, lines 96-104)
- Test: `internal/tmux/tmux_test.go` (`TestCaptureBuildsArgs`, lines 96-111)
- Modify: `internal/cli/cli.go` (`Show`, lines 113-118)

- [ ] **Step 1: Rewrite the tmux capture test**

In `internal/tmux/tmux_test.go`, replace `TestCaptureBuildsArgs` (lines 96-111) with:

```go
func TestCaptureVisibleBuildsArgs(t *testing.T) {
	restore, calls := fakeRun(map[string]string{"capture-pane": "hello\nworld\n"})
	defer restore()

	out, err := CaptureVisible("%3")
	if err != nil {
		t.Fatal(err)
	}
	if out != "hello\nworld\n" {
		t.Fatalf("CaptureVisible output = %q", out)
	}
	want := []string{"capture-pane", "-p", "-e", "-t", "%3"}
	if !reflect.DeepEqual((*calls)[0], want) {
		t.Fatalf("capture args = %v, want %v", (*calls)[0], want)
	}
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/tmux/ -run TestCaptureVisibleBuildsArgs -v`
Expected: build/compile failure — `undefined: CaptureVisible`.

- [ ] **Step 3: Implement `CaptureVisible` and wire `Show`**

In `internal/tmux/tmux.go`, replace the `Capture` function (lines 96-104) with:

```go
// CaptureVisible returns the currently visible content of paneID with color escapes
// (-e), from the live screen only (no scrollback, so nothing to scroll). Trailing
// blank rows are included verbatim; the caller trims and tails them.
func CaptureVisible(paneID string) (string, error) {
	out, err := run("capture-pane", "-p", "-e", "-t", paneID)
	return string(out), err
}
```

In `internal/cli/cli.go`, update the capture block inside `Show` (lines 113-118) from:

```go
	if s.InTmux && tmux.PaneAlive(s.TmuxPaneID) {
		if out, err := tmux.Capture(s.TmuxPaneID, 200); err == nil {
			fmt.Fprint(w, out)
			return nil
		}
	}
```

to:

```go
	if s.InTmux && tmux.PaneAlive(s.TmuxPaneID) {
		if out, err := tmux.CaptureVisible(s.TmuxPaneID); err == nil {
			fmt.Fprint(w, lastLines(out, previewBody()))
			return nil
		}
	}
```

- [ ] **Step 4: Run the full suite to verify everything passes**

Run: `go test ./...`
Expected: `ok` for every package (tmux + cli now compile against `CaptureVisible`).

- [ ] **Step 5: Commit**

```bash
git add internal/tmux/tmux.go internal/tmux/tmux_test.go internal/cli/cli.go
git commit -m "feat: preview shows last lines that fit (capture visible screen + tail)"
```

---

## Task 5: Picker script — no wrap, resize re-fit, Ctrl-d remove

**Files:**
- Modify: `internal/cli/cli.go` (`pickScript`, lines 143-153)
- Test: `internal/cli/cli_test.go` (`TestPickScriptLayout`, lines 143-160)

- [ ] **Step 1: Update the picker layout test**

In `internal/cli/cli_test.go`, replace `TestPickScriptLayout` (lines 143-160) with:

```go
func TestPickScriptLayout(t *testing.T) {
	s := pickScript("ccs")
	if strings.Contains(s, "--header") {
		t.Errorf("pickScript still emits --header: %q", s)
	}
	if !strings.Contains(s, "up,65%,border-bottom") {
		t.Errorf("pickScript missing preview-on-top window: %q", s)
	}
	if strings.Contains(s, ",wrap") {
		t.Errorf("pickScript should not wrap the preview: %q", s)
	}
	if !strings.Contains(s, "resize:refresh-preview") {
		t.Errorf("pickScript missing resize:refresh-preview bind: %q", s)
	}
	if !strings.Contains(s, "--layout=reverse") {
		t.Errorf("pickScript missing --layout=reverse: %q", s)
	}
	if !strings.Contains(s, "--preview 'ccs show {7}'") {
		t.Errorf("pickScript missing preview command: %q", s)
	}
	if !strings.Contains(s, "ctrl-d:execute-silent(ccs rm {7})") {
		t.Errorf("pickScript missing ctrl-d remove bind: %q", s)
	}
	if strings.Contains(s, "ctrl-x") {
		t.Errorf("pickScript should no longer bind ctrl-x: %q", s)
	}
	if !strings.Contains(s, "become(ccs jump {6})") {
		t.Errorf("pickScript missing enter/jump bind: %q", s)
	}
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/cli/ -run TestPickScriptLayout -v`
Expected: FAIL — current script contains `,wrap` and `ctrl-x`, and lacks `resize:refresh-preview` and the `ctrl-d` bind.

- [ ] **Step 3: Implement the new picker script**

In `internal/cli/cli.go`, replace the `pickScript` body (lines 143-153) with:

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

(The `%%` becomes a literal `%` after `Sprintf`; the returned string contains `up,65%,border-bottom`.)

- [ ] **Step 4: Run the test to verify it passes**

Run: `go test ./internal/cli/ -run TestPickScriptLayout -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/cli/cli.go internal/cli/cli_test.go
git commit -m "feat(cli): picker preview no-wrap + resize re-fit; Ctrl-d removes"
```

---

## Task 6: Documentation

No code/tests — prose only. Apply each edit, then commit once at the end.

**Files:** `README.md`, `docs/fzf.md`, `docs/tmux.md`, `docs/tmux-status.md`

- [ ] **Step 1: README — keybind table + preview note (§2)**

In `README.md`, change the `Ctrl-x` table row (line 121):

Old:
```
| `Ctrl-x` | remove the highlighted session from the ccs registry (does **not** kill the pane/agent) |
```
New:
```
| `Ctrl-d` | remove the highlighted session from the ccs registry (does **not** kill the pane/agent) |
```

Then replace the preview sentence (line 125):

Old:
```
The preview (top pane, 65% height) shows the session's recent pane output, cwd, status, and age.
```
New:
```
The preview (top pane, 65% height) shows the session's last lines of pane output —
sized to the preview height, long lines truncated, no scrolling — plus its cwd,
status, and age.

> `Ctrl-d` overrides fzf's default delete-char/eof binding; `Esc` / `Ctrl-c` still
> close the picker.
```

- [ ] **Step 2: README — status-bar badge section (§3)**

Replace the first paragraph of §3 (lines 131-134):

Old:
```
`ccs status-bar` prints a bold-yellow badge with the count of sessions currently
`waiting` for you (permission prompts, elicitations), or an empty line when none.
Sessions that have been `waiting` longer than 30 minutes are aged off so the badge
can't get stuck on a killed agent. Wire it into `~/.tmux.conf`:
```
New:
```
`ccs status-bar` prints two badges for your `~/.tmux.conf`: a **bold-yellow** badge
with the count of sessions currently `waiting` for you (permission prompts,
elicitations), and a **green** badge with the count of `idle` sessions (the agent
finished its turn — your move). Each badge appears only when its count is non-zero;
with neither, the line is empty. `waiting` rows older than 30 minutes are aged off so
the badge can't stick on a killed agent; `idle` rows are **never** aged off (idle is
a resting state — prune stale ones yourself with `Ctrl-d` in the picker or `ccs rm`).
Wire it into `~/.tmux.conf`:
```

- [ ] **Step 3: README — legend note (§4)**

Append a note right after the legend table's `ended` row (line 157). After:
```
| ended | 󰈼 | session closed | grey |
```
add a blank line and:
```
> The **Color** column is the *picker icon* color. In the **status bar**, the `idle`
> badge is green (a positive "your turn" cue), not grey.
```

- [ ] **Step 4: README — fields note (§5)**

Change the last sentence of §5 (line 172):

Old:
```
search — they power Enter (jump) and Ctrl-x (remove).
```
New:
```
search — they power Enter (jump) and Ctrl-d (remove).
```

- [ ] **Step 5: docs/fzf.md — preview env vars, resize, ctrl-d default**

In `docs/fzf.md`, in the "Complete example" block, change the remove bind line (line 163):

Old:
```
      --bind='ctrl-x:execute-silent(ccs end {7})+reload(ccs list --format=fzf)' \
```
New:
```
      --bind='ctrl-d:execute-silent(ccs rm {7})+reload(ccs list --format=fzf)' \
```

Then insert this new subsection at the end of "## 3. Useful flags for this UI" (immediately before "## 4. Recommended field layout for ccs", line 179):

```
### Sizing a preview to the pane (`FZF_PREVIEW_LINES`)

When fzf runs a `--preview` command it exports the preview pane's size as
**`FZF_PREVIEW_LINES`** and **`FZF_PREVIEW_COLUMNS`** (since fzf **0.18.0**). These
count the content area *inside* the preview — they **exclude** any border drawn by
`--preview-window border-bottom`/`border-left`. So a command can size its output to
fit exactly: `body = FZF_PREVIEW_LINES - <header lines>`. (`FZF_LINES`/`FZF_COLUMNS`
describe the whole finder, not the preview; `LINES`/`COLUMNS` are set too but may be
reset by the shell — prefer the `FZF_PREVIEW_*` ones.)

> **fzf does not re-run the preview on resize** by default — only on selection/focus
> change. To re-fit after a popup/terminal resize, bind the `resize` event:
> `--bind 'resize:refresh-preview'`. ccs uses this so `ccs show` recomputes its tail
> at the new `FZF_PREVIEW_LINES`.

### Default key bindings worth knowing

`ctrl-x` has **no** default binding in core fzf. `ctrl-d` defaults to `delete-char/eof`
(and aborts fzf when the query is empty). A plain `--bind 'ctrl-d:…'` **fully
replaces** the default (no leftover EOF): `KEY:ACTION` replaces, `KEY:+ACTION`
appends. `esc`/`ctrl-c`/`ctrl-g`/`ctrl-q` stay bound to `abort`. ccs binds `ctrl-d`
to remove a session, so its default delete-char/eof is gone in the picker.
```

- [ ] **Step 6: docs/tmux.md — capture-pane semantics**

In `docs/tmux.md`, insert a new subsection after §2.2 "The jump helper" (immediately before "## 3. Floating picker with `display-popup`"):

```
### 2.3 Capture recent pane output (for the preview)

The picker preview shows the **last N lines currently on the pane**. capture-pane's
line frame: **line 0 = top of the visible pane; negative numbers go up into the
scrollback history**; `-E` defaults to the bottom of the visible pane, `-S` to 0. With
**no `-S`/`-E`, capture-pane captures the visible screen only** — exactly what we want
(no scrollback, nothing to scroll).

```sh
tmux capture-pane -p -e -t %N      # visible screen, with color escapes
```

- `-p` writes to stdout (otherwise it fills a paste buffer); `-e` keeps color/attribute
  escapes. **Do not** use `-N` (pads trailing spaces) or `-C` (escapes control bytes as
  literal `\xxx`) — both wreck a colored preview.
- capture-pane **emits the pane's bottom blank rows and does not strip whole trailing
  blank lines** (only per-line trailing spaces, by default). Trim them yourself, then
  keep the last N lines. There's no "N up from the bottom" flag — `-S`/`-E` are
  absolute, so capturing the visible screen and tailing in code is the robust path (no
  `pane_height` lookup, no resize race).

ccs sizes N to the preview via `FZF_PREVIEW_LINES` (see [`fzf.md`](./fzf.md)), falling
back to 20 lines outside fzf. (Earlier ccs captured `-S -200`, a long scrollable
buffer — replaced by this fit-to-pane tail.)
```

- [ ] **Step 7: docs/tmux-status.md — green idle badge variant**

In `docs/tmux-status.md`, under "### Variations" (after the "Multi-status summary" bullet, before "Whole-bar alert"), add:

```
- **Idle (green) badge — what ccs ships.** Alongside the yellow `waiting` badge, ccs
  emits a green `idle` badge (`#[fg=black,bg=green,bold]  N idle #[default]`, idle
  glyph `U+F03E4`) for sessions whose agent finished its turn. Unlike `waiting` (aged
  off after 30 min so a killed agent can't stick it on), **`idle` is never aged off** —
  it's a resting state the user prunes by hand. Order in `status-right`: waiting first,
  then idle; each hidden when its count is zero.
```

- [ ] **Step 8: Commit**

```bash
git add README.md docs/fzf.md docs/tmux.md docs/tmux-status.md
git commit -m "docs: idle badge, fit-to-pane preview, Ctrl-d remove"
```

---

## Task 7: Final verification

**Files:** none (verification; only commit if gofmt rewrites something)

- [ ] **Step 1: Format check**

Run: `gofmt -l .`
Expected: no output. If any file is listed, run `gofmt -w .` and re-check.

- [ ] **Step 2: Vet**

Run: `go vet ./...`
Expected: no output (exit 0).

- [ ] **Step 3: Full test suite**

Run: `go test ./...`
Expected: `ok` for every package.

- [ ] **Step 4: Build**

Run: `CGO_ENABLED=1 go build -o ccs .`
Expected: exit 0, a `ccs` binary in the repo root.

- [ ] **Step 5: Manual smoke test (optional — fzf interaction isn't unit-tested)**

With a tmux session tracked (run a hook, e.g. `echo '{"session_id":"t1","cwd":"'"$PWD"'","prompt":"hi"}' | ./ccs hook idle`), then:
- `tmux` status: add `set -g status-right '#(./ccs status-bar)'` and confirm a green ` N idle ` badge appears; trigger a `waiting` and confirm the yellow badge sits before it.
- In the picker (`./ccs pick` inside tmux): confirm the preview shows only the lines that fit (no scroll), `Ctrl-d` removes the highlighted row, and resizing the popup re-fits the preview.

- [ ] **Step 6: Commit only if formatting changed**

```bash
# Only if `gofmt -w .` modified files in Step 1:
git add -A && git commit -m "style: gofmt"
```

---

## Self-review (done while writing)

- **Spec coverage:** idle badge (Tasks 1-2), preview tail/sizing (Tasks 3-4), no-wrap+resize (Task 5), Ctrl-d (Task 5), all test updates named in the spec (Tasks 1-5), all doc updates (Task 6). ✓
- **Type/name consistency:** `IdleBadge`/`StatusBadges` (render) and `previewBody`/`previewHeaderLines`/`previewDefaultBody`/`lastLines`/`CaptureVisible` are used with identical names/signatures across definition (Tasks 1,3,4) and call sites (Tasks 2,4). ✓
- **Green at every commit:** Task 3 adds helpers before their caller (legal unused funcs; imports consumed by the helpers); Task 4 changes `tmux.Capture`→`CaptureVisible` and its `Show` caller together so no package is left referencing a removed symbol. ✓
- **No placeholders:** every code/test/doc step shows the exact content. ✓
```
