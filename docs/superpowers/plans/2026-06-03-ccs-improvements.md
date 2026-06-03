# ccs Improvements Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a typed `session.Status`, a new `internal/session` domain package, direct-throw hooks (`ccs hook <status>`), one-tracked-session-per-pane eviction, a `ccs status-bar` tmux badge, and a preview-on-top fzf layout — then bring the docs into lockstep.

**Architecture:** A new `internal/session` package owns the `Session`/`Payload` domain types and assembly logic (`Build`), plus a typed `Status`. The import graph stays acyclic (`paths → tmux → session → store → render → cli → hook → main`). Because Go cannot move a type that four packages depend on without touching them together, Task 4 is a single atomic type-migration (no behavior change, existing tests prove it); every later task layers one behavior change and stays green.

**Tech Stack:** Go 1.26 (CGO mandatory — `CGO_ENABLED=1`), DuckDB via `github.com/duckdb/duckdb-go/v2` (`database/sql`), tmux CLI via `os/exec`, fzf ≥ 0.60.1.

---

## Build & test commands (used throughout)

```sh
CGO_ENABLED=1 go build ./...     # whole-repo build (CGO is mandatory)
go test ./...                    # all tests
go test ./internal/session       # one package
go vet ./... && gofmt -l .       # vet + format (gofmt -l must print nothing)
```

> The first build links the bundled DuckDB static library (~1 min); later builds are cached. `gofmt -l .` printing a filename means that file needs `gofmt -w`.

---

## File Structure

| File | Responsibility | Change |
|---|---|---|
| `internal/session/status.go` | `type Status string` + 5 constants + `ParseStatus` | **Create** (Task 2) |
| `internal/session/status_test.go` | `ParseStatus` table test | **Create** (Task 2) |
| `internal/session/session.go` | `Session` struct (moved from store), `Payload` (moved from hook), `Build` assembly + name helpers | **Create** (Task 3) |
| `internal/session/session_test.go` | `Build` tests | **Create** (Task 3) |
| `internal/store/session.go` | (old home of `Session`) | **Delete** (Task 4) |
| `internal/store/store.go` | DuckDB persistence; `Upsert` gains pane-eviction transaction | Modify (Tasks 4, 5) |
| `internal/store/store_test.go` | store tests; pane-eviction tests | Modify (Tasks 4, 5) |
| `internal/render/render.go` | fzf/JSON formatting; typed-status params; `WaitingBadge` | Modify (Tasks 4, 6) |
| `internal/render/render_test.go` | render tests; `WaitingBadge` tests | Modify (Tasks 4, 6) |
| `internal/hook/hook.go` | hook entrypoint; direct-throw rewrite + `idle_prompt` demotion + status nudge | Modify (Tasks 4, 7) |
| `internal/hook/hook_test.go` | hook tests rewritten for status args | Modify (Tasks 4, 7) |
| `internal/tmux/tmux.go` | tmux CLI wrapper; `RefreshStatus` | Modify (Task 1) |
| `internal/tmux/tmux_test.go` | tmux tests; `RefreshStatus` tests | Modify (Task 1) |
| `internal/cli/cli.go` | subcommand handlers; `StatusBar` + new `Pick` layout | Modify (Tasks 8, 9) |
| `internal/cli/cli_test.go` | cli tests; `StatusBar`/`pickScript` tests | Modify (Tasks 4, 8, 9) |
| `main.go` | command dispatch; `status-bar` case + arg rename | Modify (Task 10) |
| `docs/{readme,fzf,requirements,claude-code-hooks}.md`, prior spec | docs in lockstep | Modify (Task 11) |

**Why this is the order:** the typed-status change makes `Session.Status` a `session.Status`. Inside `render.FZFLine` the call `Icon(s.Status, …)` then passes a `session.Status` to whatever `Icon` accepts, so `store` (producer) and `render` (consumer) **must** flip together — that is Task 4. Tasks 1–3 are independent new code done first; Tasks 5–10 each add one isolated behavior on the green base.

---

## Task 1: `tmux.RefreshStatus`

A best-effort status-line nudge so the badge updates within ≤1s instead of waiting for `status-interval`. Independent of all other tasks (no `session` dependency).

**Files:**
- Modify: `internal/tmux/tmux.go`
- Test: `internal/tmux/tmux_test.go`

- [ ] **Step 1: Write the failing tests**

Append to `internal/tmux/tmux_test.go` (the file already imports `fmt`, `reflect`, `testing` and defines `fakeRun`):

```go
func TestRefreshStatusInsideTmux(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-501/default,1,0")
	restore, calls := fakeRun(map[string]string{"refresh-client": ""})
	defer restore()
	RefreshStatus()
	want := []string{"refresh-client", "-S"}
	if len(*calls) != 1 || !reflect.DeepEqual((*calls)[0], want) {
		t.Fatalf("RefreshStatus calls = %v, want exactly one %v", *calls, want)
	}
}

func TestRefreshStatusOutsideTmuxNoOp(t *testing.T) {
	t.Setenv("TMUX", "")
	restore, calls := fakeRun(map[string]string{})
	defer restore()
	RefreshStatus()
	if len(*calls) != 0 {
		t.Fatalf("RefreshStatus outside tmux made calls: %v", *calls)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/tmux -run TestRefreshStatus`
Expected: FAIL — `undefined: RefreshStatus`.

- [ ] **Step 3: Implement `RefreshStatus`**

Append to `internal/tmux/tmux.go`:

```go
// RefreshStatus best-effort nudges the current client's status line. In-tmux only;
// errors ignored (refresh-client -S exits 1 when detached, which is harmless). Only
// the current client updates; other clients on the same session catch up on the next
// status-interval tick.
func RefreshStatus() {
	if !InsideTmux() {
		return
	}
	_, _ = run("refresh-client", "-S")
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/tmux`
Expected: PASS (all tmux tests).

- [ ] **Step 5: Commit**

```bash
git add internal/tmux/tmux.go internal/tmux/tmux_test.go
git commit -m "feat(tmux): add RefreshStatus status-line nudge"
```

---

## Task 2: `session.Status` + `ParseStatus`

New package, no dependencies broken. Replaces the old `hook.StatusFor` string-mapping test (removed in Task 7).

**Files:**
- Create: `internal/session/status.go`
- Test: `internal/session/status_test.go`

- [ ] **Step 1: Write the failing test**

Create `internal/session/status_test.go`:

```go
package session

import "testing"

func TestParseStatusValid(t *testing.T) {
	for _, s := range []string{"active", "working", "idle", "waiting", "ended"} {
		got, ok := ParseStatus(s)
		if !ok || string(got) != s {
			t.Errorf("ParseStatus(%q) = (%q, %v), want (%q, true)", s, got, ok, s)
		}
	}
}

func TestParseStatusInvalid(t *testing.T) {
	for _, s := range []string{"", "bogus", "Active", "PreToolUse"} {
		if got, ok := ParseStatus(s); ok || got != "" {
			t.Errorf("ParseStatus(%q) = (%q, %v), want (\"\", false)", s, got, ok)
		}
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/session`
Expected: FAIL — package/`ParseStatus` not defined (build error).

- [ ] **Step 3: Implement `status.go`**

Create `internal/session/status.go`:

```go
// Package session owns the ccs domain types: the typed Status, the Session model,
// the hook Payload, and the Build assembly logic. It imports only tmux (for Loc).
package session

// Status is a ccs session lifecycle status. It is a named string so it stays
// byte-identical to the DuckDB VARCHAR and the `list --format json` contract.
type Status string

const (
	Active  Status = "active"
	Working Status = "working"
	Idle    Status = "idle"
	Waiting Status = "waiting"
	Ended   Status = "ended"
)

// ParseStatus validates a thrown status string. Unknown -> ("", false) -> caller no-ops.
func ParseStatus(s string) (Status, bool) {
	switch Status(s) {
	case Active, Working, Idle, Waiting, Ended:
		return Status(s), true
	}
	return "", false
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/session`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/session/status.go internal/session/status_test.go
git commit -m "feat(session): add typed Status and ParseStatus"
```

---

## Task 3: `session.Session` + `Payload` + `Build`

Create the new home for the domain model. At this point `session.Session` and the old `store.Session` are **distinct types** that coexist — nothing references `session.Session` yet, so the whole repo still builds. The name logic is **field-first** (`prompt` beats `session_title`), a deliberate change from the old event-keyed `hook.nameCandidate`.

**Files:**
- Create: `internal/session/session.go`
- Test: `internal/session/session_test.go`

- [ ] **Step 1: Write the failing tests**

Create `internal/session/session_test.go`:

```go
package session

import (
	"strings"
	"testing"
	"time"

	"ccs/internal/tmux"
)

func TestBuildNonTmux(t *testing.T) {
	now := time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)
	s := Build(Working, Payload{SessionID: "s1", Cwd: "/tmp/p", Prompt: "do the thing"}, nil, now)
	if s.SessionID != "s1" || s.Status != Working || s.Agent != "claude-code" {
		t.Errorf("unexpected base fields: %+v", s)
	}
	if s.Name != "do the thing" {
		t.Errorf("name = %q, want 'do the thing'", s.Name)
	}
	if s.InTmux || s.TmuxPaneID != "" {
		t.Errorf("non-tmux build set tmux fields: InTmux=%v pane=%q", s.InTmux, s.TmuxPaneID)
	}
	if !s.StartedAt.Equal(now) || !s.UpdatedAt.Equal(now) {
		t.Errorf("timestamps = %v/%v, want both %v", s.StartedAt, s.UpdatedAt, now)
	}
}

func TestBuildNamePrefersPromptThenTitle(t *testing.T) {
	now := time.Now()
	s := Build(Active, Payload{SessionID: "s", Prompt: "the prompt", SessionTitle: "the title"}, nil, now)
	if s.Name != "the prompt" {
		t.Errorf("name = %q, want 'the prompt' (prompt beats title)", s.Name)
	}
	s = Build(Active, Payload{SessionID: "s", SessionTitle: "the title"}, nil, now)
	if s.Name != "the title" {
		t.Errorf("name = %q, want 'the title' (fallback to title)", s.Name)
	}
	s = Build(Active, Payload{SessionID: "s"}, nil, now)
	if s.Name != "" {
		t.Errorf("name = %q, want empty when neither present", s.Name)
	}
}

func TestBuildTruncatesNameTo80Runes(t *testing.T) {
	s := Build(Working, Payload{SessionID: "s", Prompt: strings.Repeat("x", 200)}, nil, time.Now())
	if n := len([]rune(s.Name)); n != 80 {
		t.Errorf("name length = %d runes, want 80", n)
	}
}

func TestBuildOneLinesName(t *testing.T) {
	s := Build(Working, Payload{SessionID: "s", Prompt: "line1\nline2\ttab\rcr"}, nil, time.Now())
	if strings.ContainsAny(s.Name, "\n\t\r") {
		t.Errorf("name not one-lined: %q", s.Name)
	}
}

func TestBuildWithTmuxLoc(t *testing.T) {
	loc := &tmux.Loc{
		SessionID: "$0", SessionName: "work",
		WindowID: "@1", WindowIndex: "1", WindowName: "claude",
		PaneID: "%3", PaneIndex: "0", PanePath: "/tmp/p",
	}
	s := Build(Active, Payload{SessionID: "s"}, loc, time.Now())
	if !s.InTmux || s.TmuxPaneID != "%3" || s.TmuxSessionName != "work" || s.TmuxWindowIndex != "1" {
		t.Errorf("tmux fields not mapped from loc: %+v", s)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/session -run TestBuild`
Expected: FAIL — `undefined: Build` / `undefined: Payload` / `undefined: Session`.

- [ ] **Step 3: Implement `session.go`**

Create `internal/session/session.go`:

```go
package session

import (
	"strings"
	"time"
	"unicode/utf8"

	"ccs/internal/tmux"
)

// Session is one tracked agent coding session. The JSON tags define the exact
// `ccs list --format json` contract (snake_case keys; time.Time marshals to
// RFC3339; empty strings for unset fields). Status is a named string type, which
// json.Marshal emits as the bare string — byte-identical to the prior contract.
type Session struct {
	SessionID        string    `json:"session_id"`
	Agent            string    `json:"agent"`
	Name             string    `json:"name"`
	Status           Status    `json:"status"`
	Cwd              string    `json:"cwd"`
	TmuxSessionID    string    `json:"tmux_session_id"`
	TmuxSessionName  string    `json:"tmux_session_name"`
	TmuxWindowID     string    `json:"tmux_window_id"`
	TmuxWindowIndex  string    `json:"tmux_window_index"`
	TmuxWindowName   string    `json:"tmux_window_name"`
	TmuxPaneID       string    `json:"tmux_pane_id"`
	TmuxPaneIndex    string    `json:"tmux_pane_index"`
	InTmux           bool      `json:"in_tmux"`
	Source           string    `json:"source"`
	Model            string    `json:"model"`
	NotificationType string    `json:"notification_type"`
	TranscriptPath   string    `json:"transcript_path"`
	StartedAt        time.Time `json:"started_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// Payload holds the documented hook stdin fields ccs reads. Agent-neutral; absent
// fields stay zero. NotificationType is read so the hook adapter can refine an
// idle_prompt waiting event to idle (see hook.run).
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

func oneLine(s string) string {
	return strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(s)
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// nameCandidate is field-first: prompt beats session_title; one-lined, <=80 runes.
func nameCandidate(p Payload) string {
	raw := p.Prompt
	if raw == "" {
		raw = p.SessionTitle
	}
	return truncateRunes(oneLine(raw), 80)
}

// Build assembles a Session from a resolved status, payload, and optional tmux
// location. loc == nil -> non-tmux (InTmux=false, tmux_* empty). agent is the
// constant "claude-code" (sticky on first insert in the store).
func Build(status Status, p Payload, loc *tmux.Loc, now time.Time) Session {
	s := Session{
		SessionID:        p.SessionID,
		Agent:            "claude-code",
		Name:             nameCandidate(p),
		Status:           status,
		Cwd:              p.Cwd,
		Source:           p.Source,
		Model:            p.Model,
		NotificationType: p.NotificationType,
		TranscriptPath:   p.TranscriptPath,
		StartedAt:        now,
		UpdatedAt:        now,
	}
	if loc != nil {
		s.TmuxSessionID = loc.SessionID
		s.TmuxSessionName = loc.SessionName
		s.TmuxWindowID = loc.WindowID
		s.TmuxWindowIndex = loc.WindowIndex
		s.TmuxWindowName = loc.WindowName
		s.TmuxPaneID = loc.PaneID
		s.TmuxPaneIndex = loc.PaneIndex
		s.InTmux = true
	}
	return s
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/session`
Expected: PASS.

- [ ] **Step 5: Verify the whole repo still builds**

Run: `CGO_ENABLED=1 go build ./... && go test ./...`
Expected: PASS — `session.Session` is unused by other packages, so nothing breaks yet.

- [ ] **Step 6: Commit**

```bash
git add internal/session/session.go internal/session/session_test.go
git commit -m "feat(session): add Session model, Payload, and Build assembly"
```

---

## Task 4: Type migration — store/render/hook adopt `session.Session` & `session.Status`

This is the **one atomic task** that flips the producer (`store`) and its consumers (`render`, `hook`) and their tests together, then deletes the old `store/session.go`. **No behavior change** — the existing tests are the safety net and must still pass. The repo is green only at the end of this task (intermediate single-file edits will not compile on their own).

Key Go facts that keep churn small:
- An **untyped string constant** like `"working"` is assignable to a `session.Status` field/parameter, so literals (`Status: "working"`, `Icon("active", …)`) and comparisons (`got.Status != "idle"`) keep compiling unchanged.
- Only **type names** (`store.Session` → `session.Session`) and the now-typed `Status` field passed into functions need edits.

**Files:**
- Delete: `internal/store/session.go`
- Modify: `internal/store/store.go`, `internal/store/store_test.go`
- Modify: `internal/render/render.go`, `internal/render/render_test.go`
- Modify: `internal/hook/hook.go`
- Modify: `internal/cli/cli_test.go`

- [ ] **Step 1: Delete the old Session home**

```bash
git rm internal/store/session.go
```

- [ ] **Step 2: Update `internal/store/store.go` to use `session.Session`**

Add the import (the block currently imports `context`, `database/sql`, `math/rand`, `time`, and the duckdb driver):

```go
import (
	"context"
	"database/sql"
	"math/rand"
	"time"

	"ccs/internal/session"

	_ "github.com/duckdb/duckdb-go/v2" // registers the "duckdb" driver
)
```

Change the four signatures that name the type. `scanSession`:

```go
func scanSession(sc rowScanner) (session.Session, error) {
	var s session.Session
	err := sc.Scan(
		&s.SessionID, &s.Agent, &s.Name, &s.Status, &s.Cwd,
		&s.TmuxSessionID, &s.TmuxSessionName, &s.TmuxWindowID, &s.TmuxWindowIndex, &s.TmuxWindowName,
		&s.TmuxPaneID, &s.TmuxPaneIndex, &s.InTmux,
		&s.Source, &s.Model, &s.NotificationType, &s.TranscriptPath,
		&s.StartedAt, &s.UpdatedAt,
	)
	return s, err
}
```

> Scanning the `status` VARCHAR into `&s.Status` (a `*session.Status`) is verified safe: `database/sql` falls through to its `reflect.String` branch for named string types.

`List` — change the return type and the slice element type:

```go
func (s *Store) List(ctx context.Context) ([]session.Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+selectCols+`
		FROM sessions ORDER BY COALESCE(started_at, updated_at) DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []session.Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}
```

`Upsert` — change the parameter type only (body unchanged this task):

```go
func (s *Store) Upsert(ctx context.Context, x session.Session) error {
	_, err := s.db.ExecContext(ctx, upsertSQL,
		x.SessionID, x.Agent, x.Name, x.Status, x.Cwd,
		x.TmuxSessionID, x.TmuxSessionName, x.TmuxWindowID, x.TmuxWindowIndex, x.TmuxWindowName,
		x.TmuxPaneID, x.TmuxPaneIndex, x.InTmux,
		x.Source, x.Model, x.NotificationType, x.TranscriptPath,
		x.StartedAt, x.UpdatedAt,
	)
	return err
}
```

`Get` — change the return type:

```go
func (s *Store) Get(ctx context.Context, id string) (session.Session, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+selectCols+` FROM sessions WHERE session_id = ?`, id)
	return scanSession(row)
}
```

> Passing `x.Status` (a `session.Status`) as an `ExecContext` arg is verified safe: `driver.defaultConverter` handles `reflect.String`.

- [ ] **Step 3: Update `internal/store/store_test.go`**

Add `"ccs/internal/session"` to its imports (currently `context`, `path/filepath`, `testing`, `time`). Change the `sampleSession` helper and `ids` to the new type (string-literal statuses stay as-is — untyped constants):

```go
func sampleSession(id string, started time.Time) session.Session {
	return session.Session{
		SessionID:       id,
		Agent:           "claude-code",
		Name:            "demo " + id,
		Status:          "active",
		Cwd:             "/tmp/proj",
		TmuxSessionName: "work",
		TmuxWindowIndex: "1",
		TmuxPaneID:      "%3",
		InTmux:          true,
		StartedAt:       started,
		UpdatedAt:       started,
	}
}
```

```go
func ids(ss []session.Session) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.SessionID
	}
	return out
}
```

(No other edits: `second.Status = "working"`, `noTmux.Status = "idle"`, `got.Status != "working"` etc. all keep compiling because the right-hand sides are untyped constants.)

- [ ] **Step 4: Update `internal/render/render.go` to typed params**

Replace the `store` import with `session` (the block currently imports `encoding/json`, `fmt`, `os`, `strings`, `time`, `unicode/utf8`, `ccs/internal/store`):

```go
import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"ccs/internal/session"
)
```

Change `glyphFor`, `colorFor`, `Icon`, `FZFLine`, and `JSON` to the typed signatures (switch bodies compare against the typed constants):

```go
func glyphFor(status session.Status) string {
	switch status {
	case session.Active:
		return glyphActive
	case session.Working:
		return glyphWorking
	case session.Idle:
		return glyphIdle
	case session.Waiting:
		return glyphWaiting
	case session.Ended:
		return glyphEnded
	default:
		return glyphIdle
	}
}

func colorFor(status session.Status) string {
	switch status {
	case session.Active:
		return ansiGreen
	case session.Working:
		return ansiYellow
	case session.Waiting:
		return ansiBoldYellow
	default: // idle, ended, unknown
		return ansiDim
	}
}

// Icon returns field-1 content: "<glyph> " (glyph + trailing space). When color
// is true the glyph is ANSI-wrapped; non-tmux sessions are forced dim grey.
func Icon(status session.Status, inTmux, color bool) string {
	g := glyphFor(status)
	if !color {
		return g + " "
	}
	c := colorFor(status)
	if !inTmux {
		c = ansiDim
	}
	return c + g + " " + ansiReset
}
```

```go
// FZFLine emits the 7-field tab-separated picker line for a session.
func FZFLine(s session.Session, now time.Time, color bool) string {
	tmuxLabel := "-"
	if s.InTmux {
		tmuxLabel = Sanitize(s.TmuxSessionName + ":" + s.TmuxWindowIndex)
	}
	fields := []string{
		Icon(s.Status, s.InTmux, color),
		padRight(Sanitize(s.Name), 22),
		padRight(Sanitize(AbbrevPath(s.Cwd)), 28),
		padRight(tmuxLabel, 12),
		RelTime(now, s.UpdatedAt),
		s.TmuxPaneID,
		s.SessionID,
	}
	return strings.Join(fields, "\t")
}

// JSON marshals sessions as the documented array contract.
func JSON(sessions []session.Session) ([]byte, error) {
	if sessions == nil {
		sessions = []session.Session{}
	}
	return json.MarshalIndent(sessions, "", "  ")
}
```

- [ ] **Step 5: Update `internal/render/render_test.go`**

Replace the `store` import with `session` (imports are `encoding/json`, `strings`, `testing`, `time`, `ccs/internal/store`). Change the three `store.Session{…}` literals to `session.Session{…}` (in `TestFZFLineFields`, `TestFZFLineNonTmuxLabel`, `TestJSONContract` and the `JSON([]store.Session{s})` call → `JSON([]session.Session{s})`). The `Icon("active", …)` / `Icon("working", …)` calls and `Status: "working"` literals stay unchanged.

- [ ] **Step 6: Update `internal/hook/hook.go` to assemble via `session.Build`**

Replace the manual struct assembly with `session.Build`, deleting the now-unused `Payload`, `nameCandidate`, `oneLine`, `truncateRunes` (they live in `session` now). **Keep `StatusFor` and the event-name argument for this task** — the direct-throw rewrite is Task 7. New imports (drop `strings`, `unicode/utf8`; add `session`):

```go
package hook

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"time"

	"ccs/internal/paths"
	"ccs/internal/session"
	"ccs/internal/store"
	"ccs/internal/tmux"
)

// StatusFor maps an event name to a ccs status, or "" for unhandled events.
func StatusFor(event string) string {
	switch event {
	case "SessionStart":
		return "active"
	case "UserPromptSubmit":
		return "working"
	case "Stop":
		return "idle"
	case "Notification":
		return "waiting"
	case "SessionEnd":
		return "ended"
	default:
		return ""
	}
}

// Run is the public hook entrypoint: it reads os.Stdin and uses the default DB path.
func Run(event string) error {
	dbPath, err := paths.DBPath()
	if err != nil {
		return err
	}
	return run(event, os.Stdin, dbPath, time.Now().UTC())
}

// run is the testable core: explicit stdin, db path, and clock.
func run(event string, stdin io.Reader, dbPath string, now time.Time) error {
	status := StatusFor(event)
	if status == "" {
		return nil // unhandled event: true no-op (no write, no timestamp bump)
	}
	b, _ := io.ReadAll(stdin)
	var p session.Payload
	_ = json.Unmarshal(b, &p) // tolerate partial/empty/garbage stdin
	if p.SessionID == "" {
		return nil // nothing to key on
	}

	var loc *tmux.Loc
	if paneID := tmux.CurrentPaneID(); paneID != "" {
		if l, err := tmux.Locate(paneID); err == nil {
			loc = &l
		}
	}

	s := session.Build(session.Status(status), p, loc, now)
	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	return st.Upsert(context.Background(), s)
}
```

> `hook_test.go` is **not** edited this task: the existing tests call `run("UserPromptSubmit", …)` etc. and still pass (the prompt-based name path matches `Build`'s field-first rule, and `got.Status != "working"` compares against an untyped constant).

- [ ] **Step 7: Update `internal/cli/cli_test.go`**

Add `"ccs/internal/session"` to its imports (currently `bytes`, `context`, `strings`, `testing`, `time`, `ccs/internal/paths`, `ccs/internal/store`). In `seedDB`, change the `store.Session{…}` literal to `session.Session{…}` (keep `store.Open` — `store` is still imported and used).

- [ ] **Step 8: Build and run the full suite**

Run: `CGO_ENABLED=1 go build ./... && go test ./...`
Expected: PASS — every package green, no behavior change. (If `go vet ./...` flags an unused `store`/`session` import, remove or add it as the error indicates.)

- [ ] **Step 9: Format check + commit**

Run: `gofmt -l . && go vet ./...` (gofmt must print nothing).

```bash
git add -A internal/store internal/render internal/hook internal/cli
git commit -m "refactor: move Session/Payload to internal/session with typed Status"
```

---

## Task 5: Pane-eviction in `store.Upsert`

One tracked session per pane: an in-tmux upsert evicts any *other* session bound to the same pane, inside one transaction. The Go gate `x.InTmux && x.TmuxPaneID != ""` is load-bearing — without it an ungated `DELETE … WHERE tmux_pane_id = ''` would mass-delete every non-tmux row.

**Files:**
- Modify: `internal/store/store.go`
- Test: `internal/store/store_test.go`

- [ ] **Step 1: Write the failing tests**

Append to `internal/store/store_test.go`:

```go
func TestUpsertEvictsPaneOccupant(t *testing.T) {
	st, _ := Open(tempDBPath(t))
	defer st.Close()
	ctx := context.Background()
	t0 := time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)

	st.Upsert(ctx, sampleSession("old", t0)) // pane %3
	newer := sampleSession("new", t0.Add(time.Minute))
	newer.TmuxPaneID = "%3" // same pane, different session_id
	st.Upsert(ctx, newer)

	got, _ := st.List(ctx)
	if len(got) != 1 || got[0].SessionID != "new" {
		t.Fatalf("pane eviction: got %v, want exactly [new]", ids(got))
	}
}

func TestUpsertNonTmuxRowsCoexist(t *testing.T) {
	st, _ := Open(tempDBPath(t))
	defer st.Close()
	ctx := context.Background()
	t0 := time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)

	for _, id := range []string{"a", "b"} {
		s := sampleSession(id, t0)
		s.InTmux = false
		s.TmuxPaneID = "" // empty pane id (the non-tmux case)
		st.Upsert(ctx, s)
	}

	got, _ := st.List(ctx)
	if len(got) != 2 {
		t.Fatalf("non-tmux coexist: got %d rows, want 2 (the Go gate must skip the DELETE)", len(got))
	}
}

func TestUpsertSamePaneSameSessionIsNoOp(t *testing.T) {
	st, _ := Open(tempDBPath(t))
	defer st.Close()
	ctx := context.Background()
	t0 := time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)

	st.Upsert(ctx, sampleSession("s1", t0)) // pane %3
	again := sampleSession("s1", t0)
	again.Status = "idle"
	again.UpdatedAt = t0.Add(time.Minute)
	st.Upsert(ctx, again)

	got, _ := st.List(ctx)
	if len(got) != 1 || got[0].SessionID != "s1" {
		t.Fatalf("same-session re-fire: got %v, want [s1]", ids(got))
	}
	if got[0].Status != "idle" {
		t.Errorf("status = %q, want idle (re-fire still updates the row)", got[0].Status)
	}
}
```

- [ ] **Step 2: Run tests to verify the new eviction test fails**

Run: `go test ./internal/store -run TestUpsert`
Expected: `TestUpsertEvictsPaneOccupant` FAILS (current code keeps both rows → 2). The coexist and no-op tests already pass (current code never deletes), but they guard the gate and the `session_id <> ?` clause once implemented.

- [ ] **Step 3: Implement the eviction transaction**

In `internal/store/store.go`, extract the arg list into a helper and rewrite `Upsert`:

```go
// args returns the positional arguments for upsertSQL in column order.
func args(x session.Session) []any {
	return []any{
		x.SessionID, x.Agent, x.Name, x.Status, x.Cwd,
		x.TmuxSessionID, x.TmuxSessionName, x.TmuxWindowID, x.TmuxWindowIndex, x.TmuxWindowName,
		x.TmuxPaneID, x.TmuxPaneIndex, x.InTmux,
		x.Source, x.Model, x.NotificationType, x.TranscriptPath,
		x.StartedAt, x.UpdatedAt,
	}
}

// Upsert inserts or updates a session. When the session is in tmux with a non-empty
// pane id, it first evicts any other session bound to that pane (newest-per-pane
// wins) inside one transaction; otherwise it is the plain single-statement upsert.
// The Go gate is load-bearing: non-tmux rows store an empty (never NULL) pane id, so
// an ungated DELETE keyed on tmux_pane_id would wipe every other non-tmux row.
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

Then fix the one pre-existing test that eviction necessarily breaks. `TestListOrdersNewestStartedFirst` upserts two *different* sessions via `sampleSession`, which defaults `TmuxPaneID:"%3", InTmux:true` — so once eviction lands, the second upsert evicts the first and the list drops to one row. Give the two sessions distinct pane ids so the test exercises ordering, not eviction (this is the **only** pre-existing test affected — every other multi-`Upsert` test reuses the same `session_id`, which the `session_id <> ?` clause makes a no-op):

```go
func TestListOrdersNewestStartedFirst(t *testing.T) {
	st, _ := Open(tempDBPath(t))
	defer st.Close()
	ctx := context.Background()
	t0 := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)

	old := sampleSession("old", t0)
	old.TmuxPaneID = "%1"
	newer := sampleSession("new", t0.Add(time.Hour))
	newer.TmuxPaneID = "%2" // distinct pane so eviction doesn't delete "old"
	st.Upsert(ctx, old)
	st.Upsert(ctx, newer)

	got, _ := st.List(ctx)
	if len(got) != 2 || got[0].SessionID != "new" || got[1].SessionID != "old" {
		t.Fatalf("List order = %v, want [new old]", ids(got))
	}
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/store`
Expected: PASS — all store tests, including the three new eviction tests and the updated ordering test.

- [ ] **Step 5: Commit**

```bash
git add internal/store/store.go internal/store/store_test.go
git commit -m "feat(store): evict prior session per tmux pane on upsert"
```

---

## Task 6: `render.WaitingBadge`

The tmux status fragment for N waiting sessions (empty string when zero). Reuses the picker's bell glyph and bold-yellow language.

**Files:**
- Modify: `internal/render/render.go`
- Test: `internal/render/render_test.go`

- [ ] **Step 1: Write the failing tests**

Append to `internal/render/render_test.go` (it already imports `strings`):

```go
func TestWaitingBadgeZeroIsEmpty(t *testing.T) {
	if got := WaitingBadge(0); got != "" {
		t.Errorf("WaitingBadge(0) = %q, want empty", got)
	}
	if got := WaitingBadge(-1); got != "" {
		t.Errorf("WaitingBadge(-1) = %q, want empty", got)
	}
}

func TestWaitingBadgeNonZero(t *testing.T) {
	got := WaitingBadge(3)
	if !strings.Contains(got, "3 waiting") || !strings.Contains(got, glyphWaiting) {
		t.Fatalf("WaitingBadge(3) = %q, want the bell glyph and '3 waiting'", got)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/render -run TestWaitingBadge`
Expected: FAIL — `undefined: WaitingBadge`.

- [ ] **Step 3: Implement `WaitingBadge`**

Append to `internal/render/render.go`:

```go
// WaitingBadge returns the tmux status fragment for n waiting sessions, or "" when
// n <= 0. Uses the same bell glyph and bold-yellow language as the picker.
func WaitingBadge(n int) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf("#[fg=black,bg=yellow,bold] %s %d waiting #[default]", glyphWaiting, n)
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/render`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/render/render.go internal/render/render_test.go
git commit -m "feat(render): add WaitingBadge tmux status fragment"
```

---

## Task 7: Direct-throw hook rewrite + `idle_prompt` demotion + status nudge

The CLI argument **is a ccs status** now, not an event name. Delete `StatusFor` and its test, swap in `session.ParseStatus`, add the one Claude-specific refinement (`idle_prompt` waiting → idle), and nudge the status bar after a successful upsert.

**Files:**
- Modify: `internal/hook/hook.go`
- Test: `internal/hook/hook_test.go` (rewrite)

- [ ] **Step 1: Rewrite the hook tests for status arguments**

Replace the entire body of `internal/hook/hook_test.go` (drop `TestStatusForMapping`; `run` now takes a status string). Imports: `context`, `path/filepath`, `strings`, `testing`, `time`, `ccs/internal/store`.

```go
package hook

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ccs/internal/store"
)

func openSeededDB(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "sessions.db")
}

func TestRunRecordsWorkingFromPrompt(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "") // force the non-tmux path
	path := openSeededDB(t)
	now := time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)
	in := strings.NewReader(`{"session_id":"s1","cwd":"/tmp/p","prompt":"do the thing"}`)

	if err := run("working", in, path, now); err != nil {
		t.Fatalf("run() error: %v", err)
	}

	st, _ := store.OpenReadOnly(path)
	defer st.Close()
	got, err := st.Get(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "working" {
		t.Errorf("status = %q, want working", got.Status)
	}
	if got.Name != "do the thing" {
		t.Errorf("name = %q, want 'do the thing'", got.Name)
	}
	if got.Agent != "claude-code" {
		t.Errorf("agent = %q, want claude-code", got.Agent)
	}
	if got.InTmux {
		t.Errorf("in_tmux = true, want false (non-tmux path)")
	}
}

func TestRunDemotesIdlePrompt(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	path := openSeededDB(t)
	in := strings.NewReader(`{"session_id":"s1","notification_type":"idle_prompt"}`)

	if err := run("waiting", in, path, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	st, _ := store.OpenReadOnly(path)
	defer st.Close()
	got, _ := st.Get(context.Background(), "s1")
	if got.Status != "idle" {
		t.Fatalf("status = %q, want idle (idle_prompt waiting is demoted)", got.Status)
	}
}

func TestRunWaitingWithoutIdlePromptStaysWaiting(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	path := openSeededDB(t)
	in := strings.NewReader(`{"session_id":"s1","notification_type":"permission_prompt"}`)

	if err := run("waiting", in, path, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	st, _ := store.OpenReadOnly(path)
	defer st.Close()
	got, _ := st.Get(context.Background(), "s1")
	if got.Status != "waiting" {
		t.Fatalf("status = %q, want waiting (only idle_prompt is demoted)", got.Status)
	}
}

func TestRunUnknownStatusIsNoOp(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	path := openSeededDB(t)
	in := strings.NewReader(`{"session_id":"s1"}`)
	if err := run("PreToolUse", in, path, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	// No write should have happened (the DB file may not even exist).
	st, err := store.OpenReadOnly(path)
	if err == nil {
		got, _ := st.List(context.Background())
		st.Close()
		if len(got) != 0 {
			t.Fatalf("unknown status wrote %d rows, want 0", len(got))
		}
	}
}

func TestRunToleratesGarbageStdin(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	path := openSeededDB(t)
	in := strings.NewReader(`}{ not json`)
	if err := run("idle", in, path, time.Now().UTC()); err != nil {
		t.Fatalf("run() on garbage returned error: %v", err)
	}
}

func TestRunTruncatesNameTo80Runes(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	path := openSeededDB(t)
	long := strings.Repeat("x", 200)
	in := strings.NewReader(`{"session_id":"s1","prompt":"` + long + `"}`)
	if err := run("working", in, path, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	st, _ := store.OpenReadOnly(path)
	defer st.Close()
	got, _ := st.Get(context.Background(), "s1")
	if n := len([]rune(got.Name)); n != 80 {
		t.Fatalf("name length = %d runes, want 80", n)
	}
}
```

> Each test sets `TMUX=""` so `tmux.RefreshStatus()` is a no-op and the suite has no tmux side effects.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/hook`
Expected: FAIL — `run("working", …)` returns no rows because `StatusFor("working")` is `""` (it still maps event names), so `TestRunRecordsWorkingFromPrompt` and others fail.

- [ ] **Step 3: Rewrite `internal/hook/hook.go` to direct-throw**

Replace the file with the direct-throw version (delete `StatusFor`; rename the argument to `statusArg`):

```go
// Package hook ingests a thrown ccs status on stdin's session payload and records it.
package hook

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"time"

	"ccs/internal/paths"
	"ccs/internal/session"
	"ccs/internal/store"
	"ccs/internal/tmux"
)

// Run is the public hook entrypoint: it reads os.Stdin and uses the default DB path.
func Run(statusArg string) error {
	dbPath, err := paths.DBPath()
	if err != nil {
		return err
	}
	return run(statusArg, os.Stdin, dbPath, time.Now().UTC())
}

// run is the testable core: explicit status arg, stdin, db path, and clock.
func run(statusArg string, stdin io.Reader, dbPath string, now time.Time) error {
	status, ok := session.ParseStatus(statusArg)
	if !ok {
		return nil // unknown status: silent no-op (still exit 0)
	}
	b, _ := io.ReadAll(stdin)
	var p session.Payload
	_ = json.Unmarshal(b, &p) // tolerate partial/empty/garbage stdin
	if p.SessionID == "" {
		return nil // nothing to key on
	}

	// CC-adapter refinement (the ONE Claude-specific literal, confined to the hook
	// boundary): a "waiting" Notification whose notification_type is idle_prompt means
	// "Claude is idle, type your next prompt" — not attention-needed — so demote to idle.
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
	tmux.RefreshStatus() // best-effort status-line nudge
	return nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/hook`
Expected: PASS (all rewritten hook tests).

- [ ] **Step 5: Verify the repo still builds (main still calls `hook.Run` with a string)**

Run: `CGO_ENABLED=1 go build ./...`
Expected: PASS — `hook.Run`'s signature is still `func(string) error`, so `main.go` compiles unchanged.

- [ ] **Step 6: Commit**

```bash
git add internal/hook/hook.go internal/hook/hook_test.go
git commit -m "feat(hook): direct-throw statuses, idle_prompt demotion, status nudge"
```

---

## Task 8: `cli.StatusBar` subcommand

Opens the store read-only, counts `waiting` sessions inside a 30-minute freshness window, and prints `render.WaitingBadge` or an empty line. **Never returns an error** — any failure (missing DB, writer holds the lock) prints an empty line so the tmux status bar never spams or breaks.

**Files:**
- Modify: `internal/cli/cli.go`
- Test: `internal/cli/cli_test.go`

- [ ] **Step 1: Write the failing tests**

Append to `internal/cli/cli_test.go` (it already imports `bytes`, `strings`, `time`, and — after Task 4 — `ccs/internal/session`):

```go
func TestStatusBarCountsFreshWaiting(t *testing.T) {
	now := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)
	sessions := []session.Session{
		{SessionID: "a", Status: session.Waiting, UpdatedAt: now.Add(-1 * time.Minute)},
		{SessionID: "b", Status: session.Waiting, UpdatedAt: now.Add(-2 * time.Hour)}, // stale -> excluded
		{SessionID: "c", Status: session.Idle, UpdatedAt: now},                        // not waiting
		{SessionID: "d", Status: session.Ended, UpdatedAt: now},                       // not waiting
		{SessionID: "e", Status: session.Waiting, UpdatedAt: now.Add(-5 * time.Minute)},
	}
	var buf bytes.Buffer
	statusBar(&buf, sessions, now)
	if out := buf.String(); !strings.Contains(out, "2 waiting") {
		t.Fatalf("statusBar = %q, want '2 waiting' (a + e; b is stale)", out)
	}
}

func TestStatusBarZeroIsEmptyLine(t *testing.T) {
	now := time.Now()
	var buf bytes.Buffer
	statusBar(&buf, []session.Session{{SessionID: "x", Status: session.Idle, UpdatedAt: now}}, now)
	if strings.TrimSpace(buf.String()) != "" {
		t.Fatalf("statusBar with no waiting = %q, want empty", buf.String())
	}
}

func TestStatusBarNoDBIsEmptyNoError(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir()) // no DB file written
	var buf bytes.Buffer
	if err := StatusBar(&buf); err != nil {
		t.Fatalf("StatusBar returned error: %v", err)
	}
	if strings.TrimSpace(buf.String()) != "" {
		t.Fatalf("StatusBar with no DB = %q, want empty line", buf.String())
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/cli -run TestStatusBar`
Expected: FAIL — `undefined: statusBar` / `undefined: StatusBar`.

- [ ] **Step 3: Implement `StatusBar` + `statusBar`**

Add `"ccs/internal/session"` to `internal/cli/cli.go`'s imports (it already imports `context`, `errors`, `fmt`, `io`, `os`, `time`, `ccs/internal/paths`, `ccs/internal/render`, `ccs/internal/store`). Append:

```go
const waitingStale = 30 * time.Minute

// StatusBar prints a tmux status fragment: a bell badge when sessions wait, else an
// empty line. It NEVER returns an error — any failure (missing DB, a writer holding
// the lock, a read error) prints an empty line so the status bar never breaks.
func StatusBar(w io.Writer) error {
	dbPath, err := paths.DBPath()
	if err != nil {
		fmt.Fprintln(w)
		return nil
	}
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(w)
		return nil
	}
	st, err := store.OpenReadOnly(dbPath)
	if err != nil {
		fmt.Fprintln(w)
		return nil
	}
	defer st.Close()
	sessions, err := st.List(context.Background())
	if err != nil {
		fmt.Fprintln(w)
		return nil
	}
	statusBar(w, sessions, time.Now())
	return nil
}

// statusBar is the testable core: count session.Waiting within the freshness window.
// The window is mandatory — a killed agent (no SessionEnd) whose pane is never reused,
// or any non-tmux waiting row, would otherwise be counted forever.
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

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/cli`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/cli/cli.go internal/cli/cli_test.go
git commit -m "feat(cli): add status-bar waiting-count subcommand"
```

---

## Task 9: fzf layout — preview on top, no header

Drop the `--header` column legend and move the preview to the top (`up,65%,border-bottom,wrap`). Extract the script into a testable `pickScript` so the flags can be asserted.

**Files:**
- Modify: `internal/cli/cli.go`
- Test: `internal/cli/cli_test.go`

- [ ] **Step 1: Write the failing test**

Append to `internal/cli/cli_test.go`:

```go
func TestPickScriptLayout(t *testing.T) {
	s := pickScript("ccs")
	if strings.Contains(s, "--header") {
		t.Errorf("pickScript still emits --header: %q", s)
	}
	if !strings.Contains(s, "up,65%,border-bottom,wrap") {
		t.Errorf("pickScript missing preview-on-top window: %q", s)
	}
	if !strings.Contains(s, "--layout=reverse") {
		t.Errorf("pickScript missing --layout=reverse: %q", s)
	}
	if !strings.Contains(s, "--preview 'ccs show {7}'") {
		t.Errorf("pickScript missing preview command: %q", s)
	}
	if !strings.Contains(s, "become(ccs jump {6})") {
		t.Errorf("pickScript missing enter/jump bind: %q", s)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/cli -run TestPickScriptLayout`
Expected: FAIL — `undefined: pickScript`.

- [ ] **Step 3: Extract `pickScript` and drop the header**

In `internal/cli/cli.go`, delete the `fzfHeader` const and replace `Pick` with:

```go
// pickScript builds the fzf picker pipeline. self is the ccs binary path. Visual
// order top->bottom: preview (65%) / 'ccs>' prompt / session list. No header — the
// colored status glyph is self-evident and `ccs show` describes the row.
func pickScript(self string) string {
	return fmt.Sprintf(
		`%[1]s list --format fzf | fzf `+
			`--delimiter='\t' --with-nth=1,2,3,4,5 --nth=2,3,4 --ansi `+
			`--layout=reverse --no-sort --prompt='ccs> ' `+
			`--preview '%[1]s show {7}' --preview-window='up,65%%,border-bottom,wrap' `+
			`--bind 'ctrl-x:execute-silent(%[1]s rm {7})+reload(%[1]s list --format fzf)' `+
			`--bind 'ctrl-r:reload(%[1]s list --format fzf)' `+
			`--bind 'enter:become(%[1]s jump {6})'`,
		self)
}

// Pick runs the self-contained fzf picker (preview + keybinds + jump on enter).
func Pick() error {
	if _, err := exec.LookPath("fzf"); err != nil {
		return fmt.Errorf("fzf not found on PATH; install it from https://github.com/junegunn/fzf")
	}
	self, err := os.Executable()
	if err != nil || self == "" {
		self = "ccs"
	}
	cmd := exec.Command("sh", "-c", pickScript(self))
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/cli`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/cli/cli.go internal/cli/cli_test.go
git commit -m "feat(cli): preview-on-top fzf layout, drop header"
```

---

## Task 10: Wire `status-bar` into `main.go`

Add the `status-bar` command case (ignore its error — it never errors and must not break the status line) and rename the `dispatchHook` argument for clarity now that it carries a status.

**Files:**
- Modify: `main.go`

- [ ] **Step 1: Add the `status-bar` case**

In `main.go`'s `switch`, add a case after `"pick"`:

```go
	case "status-bar":
		_ = cli.StatusBar(os.Stdout)
```

- [ ] **Step 2: Rename the hook argument for clarity**

Replace `dispatchHook` (signature and the doc comment) so the parameter reads as a status:

```go
// dispatchHook runs a hook and ALWAYS exits 0, even on panic or error, so it can
// never disrupt the agent. The first arg is a ccs status (e.g. "working"). stdout
// stays silent.
func dispatchHook(statusArg string) {
	defer func() {
		_ = recover()
		os.Exit(0)
	}()
	if err := hook.Run(statusArg); err != nil && os.Getenv("CCS_DEBUG") != "" {
		fmt.Fprintln(os.Stderr, "ccs hook error:", err)
	}
	os.Exit(0)
}
```

- [ ] **Step 3: Build, vet, format, and run the full suite**

Run: `CGO_ENABLED=1 go build -o ccs . && go vet ./... && gofmt -l . && go test ./...`
Expected: build succeeds, `go vet` clean, `gofmt -l .` prints nothing, all tests PASS.

- [ ] **Step 4: Manual smoke test of the new behaviors**

Run:

Run the whole block in **one** shell invocation so the `export` is in scope for every command (it isolates the smoke test from your real ccs DB):

```sh
export XDG_DATA_HOME=$(mktemp -d)   # isolate from the real ~/.local/share/ccs DB
echo '{"session_id":"smoke1","cwd":"'"$PWD"'","prompt":"hello plan"}' | ./ccs hook working
echo '{"session_id":"smoke1","notification_type":"permission_prompt"}' | ./ccs hook waiting
./ccs status-bar          # -> a bold-yellow "1 waiting" badge fragment
echo '{"session_id":"smoke1"}' | ./ccs hook idle
./ccs status-bar          # -> empty line
echo '{"session_id":"smoke2","notification_type":"idle_prompt"}' | ./ccs hook waiting
./ccs list --format json | grep -A1 smoke2   # -> "status": "idle" (idle_prompt demoted)
```

Expected: the first `status-bar` prints a `… 1 waiting …` fragment; the second prints an empty line; `smoke2` is recorded as `idle`, not `waiting`.

- [ ] **Step 5: Commit**

```bash
git add main.go
git commit -m "feat(main): wire status-bar command and rename hook status arg"
```

---

## Task 11: Documentation in lockstep

Bring the docs to match the shipped behavior. No code; prose + config blocks only.

**Files:**
- Modify: `docs/readme.md`, `docs/fzf.md`, `docs/requirements.md`, `docs/claude-code-hooks.md`, `docs/superpowers/specs/2026-06-02-ccs-claude-code-sessions-design.md`

- [ ] **Step 1: `docs/readme.md` — direct-throw `settings.json` (full 7-hook set)**

Replace the JSON block under "## 1. Configure Claude Code hooks" with the direct-throw mapping:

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

Immediately after the block, add this prose:

> The hook argument **is the ccs status**, not the Claude Code event name — the event→status mapping lives entirely here in `settings.json` and is retunable without rebuilding `ccs`. `PostToolUse` and `ElicitationResult` both throw `working`, which **clears a `waiting` badge the instant** a permission is granted or an elicitation is answered (instead of waiting for the next `Stop`). A `waiting` `Notification` whose `notification_type` is `idle_prompt` ("Claude is idle, type your next prompt") is demoted to `idle` so it doesn't raise the badge. Because the mapping is authoritative and unchecked, a mis-wired status is recorded as-is — set `CCS_DEBUG=1` to log hook errors to stderr.

Update the manual-test one-liner under it to:

```sh
echo '{"session_id":"t1","cwd":"'"$PWD"'","prompt":"hello"}' | ccs hook active
echo $?   # -> 0
ccs list --format json
```

- [ ] **Step 2: `docs/readme.md` — preview-on-top picker + one-session-per-pane**

In "## 2. Configure the tmux floating picker", change the sentence "The right-hand preview shows the session's recent pane output, cwd, status, and age." to:

> The preview (top pane, 65% height) shows the session's recent pane output, cwd, status, and age.

Add this note after the keybind table:

> **One tracked session per pane.** Starting a fresh Claude session in a pane that already had one evicts the previous occupant, so the list never stacks stale duplicates for a reused pane.

- [ ] **Step 3: `docs/readme.md` — new `ccs status-bar` section**

Add a new section after "## 2. Configure the tmux floating picker":

```markdown
## 3. tmux status-bar badge

`ccs status-bar` prints a bold-yellow badge with the count of sessions currently
`waiting` for you (permission prompts, elicitations), or an empty line when none.
Sessions that have been `waiting` longer than 30 minutes are aged off so the badge
can't get stuck on a killed agent. Wire it into `~/.tmux.conf`:

​```tmux
set -g status-interval 5
set -g status-right-length 100
set -g status-right '#(ccs status-bar) #[fg=cyan]%H:%M#[default] '
​```

The hook path also fires `tmux refresh-client -S` after each update, so the badge
appears or clears within ≤1s on the current client (other attached clients catch up
on the next `status-interval` tick).
```

(Renumber the subsequent "## 3. Nerd Font icons" / "## 4. fzf search" headings to `## 4.` / `## 5.` so the document stays sequential.)

- [ ] **Step 4: `docs/fzf.md` — preview-on-top example**

In "## 3. Useful flags for this UI", under the `--preview` bullet, add the new window example alongside the existing `right,55%` one:

```sh
--preview='ccs show {7}' --preview-window='up,65%,border-bottom,wrap' --layout=reverse
```

> With `--preview-window='up,…'` + `--layout=reverse` the panes render **preview / `ccs>` prompt / list** top-to-bottom. `border-bottom` draws the separator under the preview (`border-line` is the idiomatic synonym if the preview ever moves back to the side). This is the layout `ccs pick` ships.

- [ ] **Step 5: `docs/requirements.md` — final hook config**

Replace the "## Hooks — proposed configuration (source of events)" JSON block with the same direct-throw 7-hook block from Step 1, and change the heading to "## Hooks — configuration (source of events)". Update the trailing pointer line to note the mapping is authoritative and lives in `settings.json`.

- [ ] **Step 6: `docs/claude-code-hooks.md` — de-gate PostToolUse/ElicitationResult**

In §3, change the "Minimal viable set" sentence so `PostToolUse`/`ElicitationResult` are part of the **default** set (instant `waiting`→`working`), not gated behind a flag/phase-2. In §5 ("What to add to `ccs`"), drop the "gate these behind a config flag" framing from the closing note — they are now default. Leave the payload tables and event semantics intact.

- [ ] **Step 7: prior spec — supersede pointer**

At the top of `docs/superpowers/specs/2026-06-02-ccs-claude-code-sessions-design.md`, add one line under the `**Source of truth:**` bullet (do not rewrite history):

```markdown
- **Superseded in part:** §4, §5, §7, §8, §13 are superseded by `2026-06-03-ccs-improvements-design.md`.
```

- [ ] **Step 8: Commit**

```bash
git add docs/readme.md docs/fzf.md docs/requirements.md docs/claude-code-hooks.md docs/superpowers/specs/2026-06-02-ccs-claude-code-sessions-design.md
git commit -m "docs: direct-throw hooks, status-bar, preview-on-top, one-pane behavior"
```

---

## Task 12: Final verification

**Files:** none (verification only).

- [ ] **Step 1: Full build + vet + format + tests**

Run: `CGO_ENABLED=1 go build ./... && go vet ./... && gofmt -l . && go test ./...`
Expected: build succeeds, vet clean, `gofmt -l .` prints nothing, **all packages PASS**.

- [ ] **Step 2: Confirm dead code is gone**

Run: `grep -rn "StatusFor\|store.Session\|fzfHeader\|hook_event_name" internal main.go`
Expected: no matches (these were all removed/renamed). If `grep` finds any, it is a leftover to clean up before finishing.

- [ ] **Step 3: Confirm the JSON contract is byte-stable**

Run:

```sh
echo '{"session_id":"jc1","cwd":"/tmp","prompt":"contract check"}' | ./ccs hook working
./ccs list --format json | grep -E '"status"|"notification_type"'
```

Expected: `"status": "working"` (bare lowercase string — the named type marshals identically) and a `"notification_type"` key present (empty string, not omitted).

- [ ] **Step 4: Finish the branch**

Use the superpowers:finishing-a-development-branch skill to choose merge/PR/cleanup. Do not push or open a PR unless the user asks.

---

## Self-Review notes (verification of this plan against the spec)

- **Spec §2 (package + typed status):** Tasks 2–4 create `session.Status`/`ParseStatus`/`Session`/`Payload`/`Build`, flip `store`/`render`/`hook` to the typed forms, and delete `store/session.go`. The deletions called out in §2 (`StatusFor`, CC event strings, `hook.Payload`, name helpers, `hook_event_name`) land in Tasks 4 (helpers/Payload via Build) and 7 (`StatusFor` + event strings).
- **Spec §3 (direct-throw + idle_prompt):** Task 7 (`ParseStatus`, demotion, `RefreshStatus`), Task 10 (`dispatchHook` passes the status arg), Task 11 (`settings.json` mapping incl. `PostToolUse`/`ElicitationResult`).
- **Spec §4 (one session per pane):** Task 5 — the gated DELETE-then-upsert transaction, with the non-tmux-coexist and same-session-no-op guards.
- **Spec §5 (status bar):** Task 1 (`RefreshStatus`), Task 6 (`WaitingBadge`), Task 8 (`StatusBar` + 30-min freshness window, never errors), Task 10 (main wiring), Task 11 (`.tmux.conf`).
- **Spec §6 (fzf layout):** Task 9 — drop header, `up,65%,border-bottom,wrap`, `pickScript` test.
- **Spec §7 (no schema change):** confirmed — no `CREATE TABLE` edits anywhere; `notification_type` is now read in Task 7.
- **Spec §8 (testing):** every rewritten/new test named in §8 is present (ParseStatus, Build, hook status-args + demotes-idle-prompt, store eviction/coexist/no-op, WaitingBadge, StatusBar freshness, RefreshStatus seam, type rename across render/cli/store tests).
- **Spec §9 (docs):** Task 11 covers readme, fzf.md, requirements.md, claude-code-hooks.md, and the supersede pointer.
- **Type consistency check:** `session.Session`, `session.Status`, `session.Payload`, `session.Build`, `session.ParseStatus`, `render.WaitingBadge`, `cli.StatusBar`/`statusBar`, `cli.pickScript`, `tmux.RefreshStatus`, `store.args`/`store.Upsert(ctx, session.Session)` are spelled identically at every definition and call site above.
