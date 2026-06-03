# ccs (Claude Code Sessions) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build `ccs`, a single Go binary that records Claude Code session lifecycle + tmux location via hooks, lists sessions for an fzf picker, and jumps the tmux client into a chosen session.

**Architecture:** Small focused packages under `internal/` (`paths`, `store`, `tmux`, `render`, `hook`, `cli`) with a thin `main` dispatcher. DuckDB (CGO) is the single-file store; writers use short connections + retry, readers open READ_ONLY + retry. All `tmux`/`fzf` calls shell out behind swappable seams so logic is unit-testable without a live tmux server.

**Tech Stack:** Go 1.26 (CGO mandatory), `github.com/duckdb/duckdb-go/v2` (driver name `"duckdb"`), tmux ≥ 3.2, fzf ≥ 0.38.0. Verified research in `docs/{duckdb,fzf,tmux,claude-code-hooks}.md`; design in `docs/superpowers/specs/2026-06-02-ccs-claude-code-sessions-design.md`.

---

## Conventions for this plan

- **No git commits.** Per the user's global rule, do not `git init`/commit/push unless the user
  asks directly. Each task ends with a **Checkpoint** (run vet + gofmt + tests) instead of a commit.
- **CGO is mandatory.** Always build/test with `CGO_ENABLED=1` (the macOS/Linux default). The
  first build that links DuckDB is slow (~1 min); subsequent builds are cached.
- **Test packages are white-box** (`package X`, same package as the code) so tests can reach the
  `run`/`runForeground` seams and unexported helpers/constants.
- **All times are UTC.** `time.Now().UTC()` everywhere a timestamp is written.
- After each task, expected test output is shown so you know what "green" looks like.

---

## File structure (created by this plan)

| Path | Responsibility |
|---|---|
| `go.mod` / `go.sum` | module `ccs`; adds the DuckDB driver dependency |
| `internal/paths/paths.go` | XDG data-dir + DB-path resolution |
| `internal/paths/paths_test.go` | tests for path resolution |
| `internal/store/session.go` | the `Session` model (JSON contract lives here via struct tags) |
| `internal/store/store.go` | DuckDB open-with-retry, schema, upsert/list/get/remove |
| `internal/store/store_test.go` | store behavior against a real temp DuckDB |
| `internal/tmux/tmux.go` | tmux detection, locate, jump, liveness, capture (exec seams) |
| `internal/tmux/tmux_test.go` | tmux logic against a fake `run` seam |
| `internal/render/render.go` | fzf-line + JSON formatting, icons, path/time helpers, sanitize |
| `internal/render/render_test.go` | render formatting tests |
| `internal/hook/hook.go` | hook payload parsing, event→status mapping, record assembly |
| `internal/hook/hook_test.go` | hook ingestion tolerance + upsert end-to-end |
| `internal/cli/cli.go` | subcommand handlers (`List`, `Jump`, `Show`, `Rm`, `Pick`) + flag parsing |
| `internal/cli/cli_test.go` | list/rm/flag-parse tests against a temp DB |
| `main.go` | CLI dispatch + hook exit-0 wrapper |
| `docs/readme.md` | user docs: hooks, tmux popup, nerd fonts, fzf search |

---

## Task 0: Add the DuckDB dependency and confirm the toolchain

**Files:**
- Modify: `go.mod` (module already `ccs`, `go 1.26.3`)
- Create: `go.sum` (generated)

- [ ] **Step 1: Confirm the toolchain is present**

Run:
```sh
go version && clang --version | head -1 && tmux -V && fzf --version
```
Expected: Go ≥ 1.24 (you have 1.26.3), a clang version line, tmux ≥ 3.2, fzf ≥ 0.60.

- [ ] **Step 2: Add the DuckDB driver**

Run (from the repo root `/Users/viktormorshc/Projects/tmux-ai-sessions`):
```sh
CGO_ENABLED=1 go get github.com/duckdb/duckdb-go/v2@latest
```
Expected: `go.mod` gains a `require github.com/duckdb/duckdb-go/v2 vX.Y.Z` line and `go.sum` is created. (Do not hand-edit `go.sum`.)

- [ ] **Step 3: Sanity-build the (empty) module**

Run:
```sh
CGO_ENABLED=1 go build ./...
```
Expected: no output, exit 0. (No buildable packages yet — this just proves the toolchain + module resolve. First run downloading/linking DuckDB may take ~1 min.)

- [ ] **Step 4: Checkpoint**

Run:
```sh
go vet ./... && gofmt -l .
```
Expected: no output (nothing to vet yet; nothing unformatted).

---

## Task 1: `internal/paths` — DB path resolution

**Files:**
- Create: `internal/paths/paths.go`
- Test: `internal/paths/paths_test.go`

- [ ] **Step 1: Write the failing test**

`internal/paths/paths_test.go`:
```go
package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDBPathHonorsXDGDataHome(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)

	got, err := DBPath()
	if err != nil {
		t.Fatalf("DBPath() error: %v", err)
	}
	want := filepath.Join(tmp, "ccs", "sessions.db")
	if got != want {
		t.Fatalf("DBPath() = %q, want %q", got, want)
	}
	// The directory must have been created.
	if _, err := os.Stat(filepath.Join(tmp, "ccs")); err != nil {
		t.Fatalf("expected ccs dir to be created: %v", err)
	}
}

func TestDBPathFallsBackToHomeLocalShare(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "")
	home := t.TempDir()
	t.Setenv("HOME", home)

	got, err := DBPath()
	if err != nil {
		t.Fatalf("DBPath() error: %v", err)
	}
	want := filepath.Join(home, ".local", "share", "ccs", "sessions.db")
	if got != want {
		t.Fatalf("DBPath() = %q, want %q", got, want)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run:
```sh
CGO_ENABLED=1 go test ./internal/paths/ -run TestDBPath -v
```
Expected: FAIL — build error `undefined: DBPath`.

- [ ] **Step 3: Write the implementation**

`internal/paths/paths.go`:
```go
// Package paths resolves where ccs stores its data, following the XDG spec.
package paths

import (
	"os"
	"path/filepath"
)

// DataDir returns the ccs data directory, honoring $XDG_DATA_HOME and
// defaulting to ~/.local/share/ccs. It creates the directory if missing.
func DataDir() (string, error) {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share")
	}
	dir := filepath.Join(base, "ccs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// DBPath returns the path to the ccs sessions DuckDB file.
func DBPath() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "sessions.db"), nil
}
```

- [ ] **Step 4: Run test to verify it passes**

Run:
```sh
CGO_ENABLED=1 go test ./internal/paths/ -v
```
Expected: PASS (`ok  	ccs/internal/paths`).

- [ ] **Step 5: Checkpoint**

Run:
```sh
go vet ./internal/paths/ && gofmt -l internal/paths/
```
Expected: no output.

---

## Task 2: `internal/store` — model, schema, open-with-retry

**Files:**
- Create: `internal/store/session.go`
- Create: `internal/store/store.go`
- Test: `internal/store/store_test.go`

- [ ] **Step 1: Write the `Session` model**

`internal/store/session.go`:
```go
package store

import "time"

// Session is one tracked agent coding session. The JSON tags define the exact
// `ccs list --format json` contract (snake_case keys; time.Time marshals to
// RFC3339; empty strings for unset fields).
type Session struct {
	SessionID        string    `json:"session_id"`
	Agent            string    `json:"agent"`
	Name             string    `json:"name"`
	Status           string    `json:"status"`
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
```

- [ ] **Step 2: Write the failing test for open + schema**

`internal/store/store_test.go`:
```go
package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func tempDBPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "sessions.db")
}

func TestOpenCreatesSchemaAndCloses(t *testing.T) {
	st, err := Open(tempDBPath(t))
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	// List on a fresh DB must succeed and return no rows.
	got, err := st.List(context.Background())
	if err != nil {
		t.Fatalf("List() error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("List() = %d rows, want 0", len(got))
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
}

// sampleSession is a helper reused by later tests.
func sampleSession(id string, started time.Time) Session {
	return Session{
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

- [ ] **Step 3: Run test to verify it fails**

Run:
```sh
CGO_ENABLED=1 go test ./internal/store/ -run TestOpenCreatesSchema -v
```
Expected: FAIL — build error `undefined: Open` / `undefined: (Store).List`.

- [ ] **Step 4: Write the store open + schema + retry**

`internal/store/store.go`:
```go
// Package store persists tracked sessions in a single DuckDB file.
package store

import (
	"context"
	"database/sql"
	"math/rand"
	"time"

	_ "github.com/duckdb/duckdb-go/v2" // registers the "duckdb" driver
)

const maxOpenRetries = 5

// Store wraps a DuckDB connection for the ccs sessions table.
type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
	session_id        VARCHAR PRIMARY KEY,
	agent             VARCHAR NOT NULL,
	name              VARCHAR,
	status            VARCHAR NOT NULL,
	cwd               VARCHAR,
	tmux_session_id   VARCHAR,
	tmux_session_name VARCHAR,
	tmux_window_id    VARCHAR,
	tmux_window_index VARCHAR,
	tmux_window_name  VARCHAR,
	tmux_pane_id      VARCHAR,
	tmux_pane_index   VARCHAR,
	in_tmux           BOOLEAN NOT NULL,
	source            VARCHAR,
	model             VARCHAR,
	notification_type VARCHAR,
	transcript_path   VARCHAR,
	started_at        TIMESTAMP,
	updated_at        TIMESTAMP NOT NULL
)`

// Open opens the DB read-write (creating the file + schema), with retry to
// survive lock contention between concurrent hook processes.
func Open(path string) (*Store, error) {
	db, err := openWithRetry(path, false)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// OpenReadOnly opens the DB read-only (for list/show). Readers coexist with
// other readers but can still lose the open race against a writing hook, so
// the same retry-with-backoff is used.
func OpenReadOnly(path string) (*Store, error) {
	db, err := openWithRetry(path, true)
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func openWithRetry(path string, readOnly bool) (*sql.DB, error) {
	dsn := path
	if readOnly {
		dsn = path + "?access_mode=READ_ONLY"
	}
	var lastErr error
	for i := 0; i < maxOpenRetries; i++ {
		db, err := sql.Open("duckdb", dsn)
		if err == nil {
			db.SetMaxOpenConns(1)
			if pingErr := db.Ping(); pingErr == nil {
				return db, nil
			} else {
				db.Close()
				lastErr = pingErr
			}
		} else {
			lastErr = err
		}
		time.Sleep(time.Duration(20+rand.Intn(80)) * time.Millisecond)
	}
	return nil, lastErr
}

// Close releases the connection (and the DuckDB file lock).
func (s *Store) Close() error { return s.db.Close() }

const selectCols = `session_id, agent, name, status, cwd,
	tmux_session_id, tmux_session_name, tmux_window_id, tmux_window_index, tmux_window_name,
	tmux_pane_id, tmux_pane_index, in_tmux,
	source, model, notification_type, transcript_path,
	COALESCE(started_at, updated_at), updated_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanSession(sc rowScanner) (Session, error) {
	var s Session
	err := sc.Scan(
		&s.SessionID, &s.Agent, &s.Name, &s.Status, &s.Cwd,
		&s.TmuxSessionID, &s.TmuxSessionName, &s.TmuxWindowID, &s.TmuxWindowIndex, &s.TmuxWindowName,
		&s.TmuxPaneID, &s.TmuxPaneIndex, &s.InTmux,
		&s.Source, &s.Model, &s.NotificationType, &s.TranscriptPath,
		&s.StartedAt, &s.UpdatedAt,
	)
	return s, err
}

// List returns all sessions, newest-started first.
func (s *Store) List(ctx context.Context) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+selectCols+`
		FROM sessions ORDER BY COALESCE(started_at, updated_at) DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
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

- [ ] **Step 5: Run test to verify it passes**

Run:
```sh
CGO_ENABLED=1 go test ./internal/store/ -run TestOpenCreatesSchema -v
```
Expected: PASS.

- [ ] **Step 6: Checkpoint**

Run:
```sh
go vet ./internal/store/ && gofmt -l internal/store/
```
Expected: no output.

---

## Task 3: `internal/store` — upsert, get, remove

**Files:**
- Modify: `internal/store/store.go` (add `Upsert`, `Get`, `Remove`)
- Modify: `internal/store/store_test.go` (add behavior tests)

- [ ] **Step 1: Write the failing tests**

Append to `internal/store/store_test.go`:
```go
func TestUpsertInsertThenUpdatePreservesStartedAt(t *testing.T) {
	st, err := Open(tempDBPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	t0 := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	t1 := t0.Add(2 * time.Minute)

	first := sampleSession("s1", t0) // status active, name "demo s1"
	if err := st.Upsert(ctx, first); err != nil {
		t.Fatal(err)
	}
	// A later UserPromptSubmit-like event: new status + new updated_at.
	second := first
	second.Status = "working"
	second.Name = "first prompt"
	second.UpdatedAt = t1
	second.StartedAt = t1 // candidate; must NOT override the stored started_at
	if err := st.Upsert(ctx, second); err != nil {
		t.Fatal(err)
	}

	got, err := st.Get(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "working" {
		t.Errorf("status = %q, want working", got.Status)
	}
	if !got.StartedAt.Equal(t0) {
		t.Errorf("started_at = %v, want %v (sticky)", got.StartedAt, t0)
	}
	if !got.UpdatedAt.Equal(t1) {
		t.Errorf("updated_at = %v, want %v", got.UpdatedAt, t1)
	}
}

func TestUpsertNameIsSticky(t *testing.T) {
	st, _ := Open(tempDBPath(t))
	defer st.Close()
	ctx := context.Background()
	t0 := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)

	a := sampleSession("s1", t0)
	a.Name = "first"
	st.Upsert(ctx, a)

	b := sampleSession("s1", t0)
	b.Name = "second"
	st.Upsert(ctx, b)

	got, _ := st.Get(ctx, "s1")
	if got.Name != "first" {
		t.Fatalf("name = %q, want first (sticky)", got.Name)
	}
}

func TestUpsertDoesNotDowngradeTmux(t *testing.T) {
	st, _ := Open(tempDBPath(t))
	defer st.Close()
	ctx := context.Background()
	t0 := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)

	withPane := sampleSession("s1", t0) // pane %3, in_tmux true
	st.Upsert(ctx, withPane)

	// A later event fired from a non-tmux process: empty tmux fields.
	noTmux := sampleSession("s1", t0)
	noTmux.TmuxSessionName = ""
	noTmux.TmuxWindowIndex = ""
	noTmux.TmuxPaneID = ""
	noTmux.InTmux = false
	noTmux.Status = "idle"
	noTmux.UpdatedAt = t0.Add(time.Minute)
	st.Upsert(ctx, noTmux)

	got, _ := st.Get(ctx, "s1")
	if got.TmuxPaneID != "%3" {
		t.Errorf("tmux_pane_id = %q, want %%3 (preserved)", got.TmuxPaneID)
	}
	if !got.InTmux {
		t.Errorf("in_tmux = false, want true (never downgraded)")
	}
	if got.Status != "idle" {
		t.Errorf("status = %q, want idle", got.Status)
	}
}

func TestListOrdersNewestStartedFirst(t *testing.T) {
	st, _ := Open(tempDBPath(t))
	defer st.Close()
	ctx := context.Background()
	t0 := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)

	st.Upsert(ctx, sampleSession("old", t0))
	st.Upsert(ctx, sampleSession("new", t0.Add(time.Hour)))

	got, _ := st.List(ctx)
	if len(got) != 2 || got[0].SessionID != "new" || got[1].SessionID != "old" {
		t.Fatalf("List order = %v, want [new old]", ids(got))
	}
}

func TestRemove(t *testing.T) {
	st, _ := Open(tempDBPath(t))
	defer st.Close()
	ctx := context.Background()
	st.Upsert(ctx, sampleSession("s1", time.Now().UTC()))
	if err := st.Remove(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	got, _ := st.List(ctx)
	if len(got) != 0 {
		t.Fatalf("after Remove, List = %d rows, want 0", len(got))
	}
}

func ids(ss []Session) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.SessionID
	}
	return out
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run:
```sh
CGO_ENABLED=1 go test ./internal/store/ -run 'TestUpsert|TestList|TestRemove' -v
```
Expected: FAIL — build error `undefined: (Store).Upsert` / `(Store).Get` / `(Store).Remove`.

- [ ] **Step 3: Implement `Upsert`, `Get`, `Remove`**

Append to `internal/store/store.go`:
```go
// upsertSQL implements the three update categories from the design spec:
//   - sticky (first non-empty wins): agent, name  -> COALESCE(NULLIF(existing,''), new)
//   - refresh-when-present (NULL/'' preserves):    -> COALESCE(NULLIF(new,''), existing)
//   - unconditional overwrite: status, updated_at
//   - in_tmux: OR (never downgraded)
//   - started_at: sticky via plain COALESCE (timestamps are never empty strings)
const upsertSQL = `
INSERT INTO sessions (
	session_id, agent, name, status, cwd,
	tmux_session_id, tmux_session_name, tmux_window_id, tmux_window_index, tmux_window_name,
	tmux_pane_id, tmux_pane_index, in_tmux,
	source, model, notification_type, transcript_path,
	started_at, updated_at
) VALUES (?,?,?,?,?, ?,?,?,?,?, ?,?,?, ?,?,?,?, ?,?)
ON CONFLICT (session_id) DO UPDATE SET
	agent             = COALESCE(NULLIF(sessions.agent,''), excluded.agent),
	name              = COALESCE(NULLIF(sessions.name,''), excluded.name),
	status            = excluded.status,
	cwd               = COALESCE(NULLIF(excluded.cwd,''), sessions.cwd),
	tmux_session_id   = COALESCE(NULLIF(excluded.tmux_session_id,''), sessions.tmux_session_id),
	tmux_session_name = COALESCE(NULLIF(excluded.tmux_session_name,''), sessions.tmux_session_name),
	tmux_window_id    = COALESCE(NULLIF(excluded.tmux_window_id,''), sessions.tmux_window_id),
	tmux_window_index = COALESCE(NULLIF(excluded.tmux_window_index,''), sessions.tmux_window_index),
	tmux_window_name  = COALESCE(NULLIF(excluded.tmux_window_name,''), sessions.tmux_window_name),
	tmux_pane_id      = COALESCE(NULLIF(excluded.tmux_pane_id,''), sessions.tmux_pane_id),
	tmux_pane_index   = COALESCE(NULLIF(excluded.tmux_pane_index,''), sessions.tmux_pane_index),
	in_tmux           = sessions.in_tmux OR excluded.in_tmux,
	source            = COALESCE(NULLIF(excluded.source,''), sessions.source),
	model             = COALESCE(NULLIF(excluded.model,''), sessions.model),
	notification_type = COALESCE(NULLIF(excluded.notification_type,''), sessions.notification_type),
	transcript_path   = COALESCE(NULLIF(excluded.transcript_path,''), sessions.transcript_path),
	started_at        = COALESCE(sessions.started_at, excluded.started_at),
	updated_at        = excluded.updated_at`

// Upsert inserts a new session or updates an existing one per the category rules.
func (s *Store) Upsert(ctx context.Context, x Session) error {
	_, err := s.db.ExecContext(ctx, upsertSQL,
		x.SessionID, x.Agent, x.Name, x.Status, x.Cwd,
		x.TmuxSessionID, x.TmuxSessionName, x.TmuxWindowID, x.TmuxWindowIndex, x.TmuxWindowName,
		x.TmuxPaneID, x.TmuxPaneIndex, x.InTmux,
		x.Source, x.Model, x.NotificationType, x.TranscriptPath,
		x.StartedAt, x.UpdatedAt,
	)
	return err
}

// Get returns one session by id.
func (s *Store) Get(ctx context.Context, id string) (Session, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+selectCols+` FROM sessions WHERE session_id = ?`, id)
	return scanSession(row)
}

// Remove deletes a session from the registry (does not affect tmux/agent).
func (s *Store) Remove(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE session_id = ?`, id)
	return err
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run:
```sh
CGO_ENABLED=1 go test ./internal/store/ -run 'TestUpsert|TestList|TestRemove|TestOpen' -v
```
Expected: PASS for all listed tests.

- [ ] **Step 5: Checkpoint**

Run:
```sh
go vet ./internal/store/ && gofmt -l internal/store/
```
Expected: no output.

---

## Task 4: `internal/store` — read-only + concurrency retry

**Files:**
- Modify: `internal/store/store_test.go` (add reader + retry tests)

- [ ] **Step 1: Write the failing tests**

Append to `internal/store/store_test.go`:
```go
func TestOpenReadOnlySeesWrittenRows(t *testing.T) {
	path := tempDBPath(t)
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	w.Upsert(context.Background(), sampleSession("s1", time.Now().UTC()))
	w.Close() // release the write lock before opening read-only

	r, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("OpenReadOnly() error: %v", err)
	}
	defer r.Close()
	got, err := r.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].SessionID != "s1" {
		t.Fatalf("read-only List = %v, want [s1]", ids(got))
	}
}

func TestOpenRetriesUntilLockReleased(t *testing.T) {
	path := tempDBPath(t)
	holder, err := Open(path) // holds the read-write file lock
	if err != nil {
		t.Fatal(err)
	}
	// Release the lock shortly, while a second Open is mid-retry.
	go func() {
		time.Sleep(60 * time.Millisecond)
		holder.Close()
	}()

	st, err := Open(path) // must retry past the contended window, then succeed
	if err != nil {
		t.Fatalf("Open() under contention error: %v", err)
	}
	st.Close()
}
```

- [ ] **Step 2: Run tests to verify they fail/pass appropriately**

Run:
```sh
CGO_ENABLED=1 go test ./internal/store/ -run 'TestOpenReadOnly|TestOpenRetries' -v
```
Expected: these compile (the API exists from Task 2). They should PASS already. If `TestOpenRetries` is flaky on a slow machine, that signals the retry budget is too small — see Step 3.

- [ ] **Step 3: (Only if `TestOpenRetries` flaked) widen the retry budget**

If and only if the retry test failed due to timing, bump the budget in `internal/store/store.go`:
```go
const maxOpenRetries = 8
```
Then re-run Step 2. Expected: PASS. (No change needed if it already passed.)

- [ ] **Step 4: Run the whole store package**

Run:
```sh
CGO_ENABLED=1 go test ./internal/store/ -v
```
Expected: PASS (all store tests).

- [ ] **Step 5: Checkpoint**

Run:
```sh
go vet ./internal/store/ && gofmt -l internal/store/
```
Expected: no output.

---

## Task 5: `internal/tmux` — detection, locate, jump, liveness, capture

**Files:**
- Create: `internal/tmux/tmux.go`
- Test: `internal/tmux/tmux_test.go`

- [ ] **Step 1: Write the failing tests**

`internal/tmux/tmux_test.go`:
```go
package tmux

import (
	"fmt"
	"reflect"
	"testing"
)

// fakeRun installs a fake tmux runner that records calls and returns canned
// output keyed by the tmux subcommand (args[0]). Returns a restore func and a
// pointer to the recorded calls.
func fakeRun(responses map[string]string) (restore func(), calls *[][]string) {
	var recorded [][]string
	origRun := run
	run = func(args ...string) ([]byte, error) {
		recorded = append(recorded, args)
		if out, ok := responses[args[0]]; ok {
			return []byte(out), nil
		}
		return nil, fmt.Errorf("fakeRun: no response for %v", args)
	}
	return func() { run = origRun }, &recorded
}

func TestLocateParsesEightFields(t *testing.T) {
	restore, _ := fakeRun(map[string]string{
		"display-message": "$0\twork\t@1\t1\tclaude\t%3\t0\t/tmp/proj\n",
	})
	defer restore()

	loc, err := Locate("%3")
	if err != nil {
		t.Fatal(err)
	}
	want := Loc{
		SessionID: "$0", SessionName: "work",
		WindowID: "@1", WindowIndex: "1", WindowName: "claude",
		PaneID: "%3", PaneIndex: "0", PanePath: "/tmp/proj",
	}
	if loc != want {
		t.Fatalf("Locate() = %+v, want %+v", loc, want)
	}
}

func TestLocateRejectsShortOutput(t *testing.T) {
	restore, _ := fakeRun(map[string]string{"display-message": "$0\twork\n"})
	defer restore()
	if _, err := Locate("%3"); err == nil {
		t.Fatal("expected error on short tmux output")
	}
}

func TestPaneAliveMembership(t *testing.T) {
	restore, _ := fakeRun(map[string]string{"list-panes": "%1\n%3\n%7\n"})
	defer restore()
	if !PaneAlive("%3") {
		t.Error("PaneAlive(%3) = false, want true")
	}
	if PaneAlive("%9") {
		t.Error("PaneAlive(%9) = true, want false")
	}
}

func TestJumpInsideTmuxUsesSwitchClient(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-501/default,1,0")
	restore, calls := fakeRun(map[string]string{
		"list-panes":    "%3\n",
		"switch-client": "",
	})
	defer restore()

	if err := Jump("%3"); err != nil {
		t.Fatal(err)
	}
	want := []string{"switch-client", "-t", "%3"}
	found := false
	for _, c := range *calls {
		if reflect.DeepEqual(c, want) {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a switch-client call, got %v", *calls)
	}
}

func TestJumpFailsWhenPaneDead(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-501/default,1,0")
	restore, _ := fakeRun(map[string]string{"list-panes": "%1\n%2\n"})
	defer restore()
	if err := Jump("%3"); err == nil {
		t.Fatal("expected error jumping to a dead pane")
	}
}

func TestCaptureBuildsArgs(t *testing.T) {
	restore, calls := fakeRun(map[string]string{"capture-pane": "hello\nworld\n"})
	defer restore()

	out, err := Capture("%3", 50)
	if err != nil {
		t.Fatal(err)
	}
	if out != "hello\nworld\n" {
		t.Fatalf("Capture output = %q", out)
	}
	want := []string{"capture-pane", "-p", "-e", "-t", "%3", "-S", "-50"}
	if !reflect.DeepEqual((*calls)[0], want) {
		t.Fatalf("capture args = %v, want %v", (*calls)[0], want)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run:
```sh
CGO_ENABLED=1 go test ./internal/tmux/ -v
```
Expected: FAIL — build error `undefined: run` / `Locate` / `Loc` / `PaneAlive` / `Jump` / `Capture`.

- [ ] **Step 3: Write the implementation**

`internal/tmux/tmux.go`:
```go
// Package tmux wraps the tmux CLI: detect the calling pane, jump a client to a
// stored pane, probe liveness, and capture pane content. All exec calls go
// through the run/runForeground seams so logic is unit-testable.
package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// run executes a non-interactive tmux command and returns its stdout.
var run = func(args ...string) ([]byte, error) {
	return exec.Command("tmux", args...).Output()
}

// runForeground runs an interactive tmux command attached to the terminal.
var runForeground = func(args ...string) error {
	cmd := exec.Command("tmux", args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// InsideTmux reports whether this process runs inside a tmux pane.
func InsideTmux() bool { return os.Getenv("TMUX") != "" }

// CurrentPaneID returns the stable pane id of the calling pane, or "".
func CurrentPaneID() string { return os.Getenv("TMUX_PANE") }

// Loc holds the tmux coordinates of a pane. PanePath is captured only as a
// debug cross-check against cwd and is not persisted.
type Loc struct {
	SessionID, SessionName            string
	WindowID, WindowIndex, WindowName string
	PaneID, PaneIndex                 string
	PanePath                          string
}

const fmtSpec = "#{session_id}\t#{session_name}\t#{window_id}\t" +
	"#{window_index}\t#{window_name}\t#{pane_id}\t#{pane_index}\t#{pane_current_path}"

// Locate resolves the coordinates of paneID in one tmux call.
func Locate(paneID string) (Loc, error) {
	out, err := run("display-message", "-p", "-t", paneID, "-F", fmtSpec)
	if err != nil {
		return Loc{}, err
	}
	f := strings.SplitN(strings.TrimRight(string(out), "\n"), "\t", 8)
	if len(f) < 8 {
		return Loc{}, fmt.Errorf("unexpected tmux output: %q", out)
	}
	return Loc{
		SessionID: f[0], SessionName: f[1],
		WindowID: f[2], WindowIndex: f[3], WindowName: f[4],
		PaneID: f[5], PaneIndex: f[6], PanePath: f[7],
	}, nil
}

// PaneAlive reports whether paneID still exists on the server.
func PaneAlive(paneID string) bool {
	out, err := run("list-panes", "-a", "-F", "#{pane_id}")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == paneID {
			return true
		}
	}
	return false
}

// Jump moves the caller's tmux context to paneID. It accepts exactly one pane
// id (%N) and resolves the containing session/window itself.
func Jump(paneID string) error {
	if !PaneAlive(paneID) {
		return fmt.Errorf("target pane %s no longer exists", paneID)
	}
	if InsideTmux() {
		_, err := run("switch-client", "-t", paneID)
		return err
	}
	// Outside tmux: select the window+pane server-side, then attach.
	if _, err := run("select-window", "-t", paneID); err != nil {
		return err
	}
	if _, err := run("select-pane", "-t", paneID); err != nil {
		return err
	}
	return runForeground("attach-session", "-t", paneID)
}

// Capture returns the recent content of paneID (last `lines` rows if > 0).
func Capture(paneID string, lines int) (string, error) {
	args := []string{"capture-pane", "-p", "-e", "-t", paneID}
	if lines > 0 {
		args = append(args, "-S", fmt.Sprintf("-%d", lines))
	}
	out, err := run(args...)
	return string(out), err
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run:
```sh
CGO_ENABLED=1 go test ./internal/tmux/ -v
```
Expected: PASS (all tmux tests).

- [ ] **Step 5: Checkpoint**

Run:
```sh
go vet ./internal/tmux/ && gofmt -l internal/tmux/
```
Expected: no output.

---

## Task 6: `internal/render` — sanitize, path, time, icons, fzf line, JSON

**Files:**
- Create: `internal/render/render.go`
- Test: `internal/render/render_test.go`

- [ ] **Step 1: Write the failing tests**

`internal/render/render_test.go`:
```go
package render

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"ccs/internal/store"
)

func TestSanitizeStripsTabsAndNewlines(t *testing.T) {
	if got := Sanitize("a\tb\nc\rd"); got != "a b c d" {
		t.Fatalf("Sanitize = %q, want %q", got, "a b c d")
	}
}

func TestAbbrevPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cases := map[string]string{
		home:                "~",
		home + "/proj/api":  "~/proj/api",
		"/etc/hosts":        "/etc/hosts",
	}
	for in, want := range cases {
		if got := AbbrevPath(in); got != want {
			t.Errorf("AbbrevPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRelTimeBuckets(t *testing.T) {
	now := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		ago  time.Duration
		want string
	}{
		{5 * time.Second, "5s"},
		{90 * time.Second, "1m"},
		{3 * time.Hour, "3h"},
		{50 * time.Hour, "2d"},
		{20 * 24 * time.Hour, "2w"},
		{-5 * time.Second, "0s"}, // future clamps to 0s
	}
	for _, c := range cases {
		if got := RelTime(now, now.Add(-c.ago)); got != c.want {
			t.Errorf("RelTime(-%v) = %q, want %q", c.ago, got, c.want)
		}
	}
}

func TestIconColoredActive(t *testing.T) {
	got := Icon("active", true, true)
	want := "\x1b[32m\U000F040A \x1b[0m"
	if got != want {
		t.Fatalf("Icon active = %q, want %q", got, want)
	}
}

func TestIconNonTmuxIsDimmed(t *testing.T) {
	got := Icon("active", false, true) // not in tmux -> dim grey
	if !strings.HasPrefix(got, "\x1b[90m") {
		t.Fatalf("non-tmux icon = %q, want dim-grey prefix", got)
	}
}

func TestIconNoColor(t *testing.T) {
	if got := Icon("working", true, false); got != "\U000F04E6 " {
		t.Fatalf("Icon no-color = %q, want glyph+space only", got)
	}
}

func TestFZFLineFields(t *testing.T) {
	now := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	s := store.Session{
		SessionID:       "id-1",
		Name:            "refactor\tauth",
		Status:          "working",
		Cwd:             "/tmp/proj",
		TmuxSessionName: "work",
		TmuxWindowIndex: "1",
		TmuxPaneID:      "%3",
		InTmux:          true,
		UpdatedAt:       now.Add(-2 * time.Minute),
	}
	line := FZFLine(s, now, false)
	fields := strings.Split(line, "\t")
	if len(fields) != 7 {
		t.Fatalf("want 7 tab fields, got %d: %q", len(fields), line)
	}
	if strings.TrimSpace(fields[1]) != "refactor auth" { // sanitized + padded
		t.Errorf("field 2 (name) = %q", fields[1])
	}
	if strings.TrimSpace(fields[3]) != "work:1" {
		t.Errorf("field 4 (tmux) = %q, want work:1", fields[3])
	}
	if strings.TrimSpace(fields[4]) != "2m" {
		t.Errorf("field 5 (age) = %q, want 2m", fields[4])
	}
	if fields[5] != "%3" {
		t.Errorf("field 6 (pane id) = %q, want %%3", fields[5])
	}
	if fields[6] != "id-1" {
		t.Errorf("field 7 (session id) = %q, want id-1", fields[6])
	}
}

func TestFZFLineNonTmuxLabel(t *testing.T) {
	now := time.Now()
	s := store.Session{SessionID: "x", Status: "ended", InTmux: false, UpdatedAt: now}
	fields := strings.Split(FZFLine(s, now, false), "\t")
	if strings.TrimSpace(fields[3]) != "-" {
		t.Fatalf("non-tmux field 4 = %q, want -", fields[3])
	}
}

func TestJSONContract(t *testing.T) {
	started := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	s := store.Session{
		SessionID: "abc123", Agent: "claude-code", Name: "demo",
		Status: "working", Cwd: "/tmp", InTmux: true,
		StartedAt: started, UpdatedAt: started.Add(time.Minute),
	}
	b, err := JSON([]store.Session{s})
	if err != nil {
		t.Fatal(err)
	}
	var arr []map[string]any
	if err := json.Unmarshal(b, &arr); err != nil {
		t.Fatalf("output is not valid JSON array: %v", err)
	}
	if len(arr) != 1 {
		t.Fatalf("want 1 object, got %d", len(arr))
	}
	o := arr[0]
	if o["session_id"] != "abc123" || o["agent"] != "claude-code" || o["in_tmux"] != true {
		t.Errorf("unexpected object: %v", o)
	}
	if o["started_at"] != "2026-06-02T09:00:00Z" {
		t.Errorf("started_at = %v, want RFC3339 2026-06-02T09:00:00Z", o["started_at"])
	}
	if _, ok := o["notification_type"]; !ok {
		t.Errorf("expected notification_type key present (empty string, not omitted)")
	}
}

func TestJSONEmptyIsArray(t *testing.T) {
	b, _ := JSON(nil)
	if strings.TrimSpace(string(b)) != "[]" {
		t.Fatalf("JSON(nil) = %q, want []", string(b))
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run:
```sh
CGO_ENABLED=1 go test ./internal/render/ -v
```
Expected: FAIL — build error `undefined: Sanitize` / `AbbrevPath` / `RelTime` / `Icon` / `FZFLine` / `JSON`.

- [ ] **Step 3: Write the implementation**

`internal/render/render.go`:
```go
// Package render formats sessions for the fzf picker and JSON output.
package render

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"ccs/internal/store"
)

// Nerd Font status glyphs (verified against glyphnames.json v3.4.0).
const (
	glyphActive  = "\U000F040A" // nf-md-play
	glyphWorking = "\U000F04E6" // nf-md-sync
	glyphIdle    = "\U000F03E4" // nf-md-pause
	glyphWaiting = "\U000F009E" // nf-md-bell_ring
	glyphEnded   = "\U000F023C" // nf-md-flag_checkered
)

const (
	ansiReset      = "\x1b[0m"
	ansiGreen      = "\x1b[32m"
	ansiYellow     = "\x1b[33m"
	ansiBoldYellow = "\x1b[1;33m"
	ansiDim        = "\x1b[90m"
)

var sanitizer = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ")

// Sanitize removes tabs/newlines so a value is safe in a tab-delimited line.
func Sanitize(s string) string { return sanitizer.Replace(s) }

// AbbrevPath replaces the home-dir prefix with "~".
func AbbrevPath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + p[len(home):]
	}
	return p
}

// RelTime renders now-t as a single largest unit (floored). Future clamps to 0s.
func RelTime(now, t time.Time) string {
	d := now.Sub(t)
	if d < 0 {
		return "0s"
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	default:
		return fmt.Sprintf("%dw", int(d.Hours()/(24*7)))
	}
}

func glyphFor(status string) string {
	switch status {
	case "active":
		return glyphActive
	case "working":
		return glyphWorking
	case "idle":
		return glyphIdle
	case "waiting":
		return glyphWaiting
	case "ended":
		return glyphEnded
	default:
		return glyphIdle
	}
}

func colorFor(status string) string {
	switch status {
	case "active":
		return ansiGreen
	case "working":
		return ansiYellow
	case "waiting":
		return ansiBoldYellow
	default: // idle, ended, unknown
		return ansiDim
	}
}

// Icon returns field-1 content: "<glyph> " (glyph + trailing space). When color
// is true the glyph is ANSI-wrapped; non-tmux sessions are forced dim grey.
func Icon(status string, inTmux, color bool) string {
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

// ColorEnabled reports whether ANSI should be emitted (honors NO_COLOR + flag).
func ColorEnabled(noColorFlag bool) bool {
	if noColorFlag {
		return false
	}
	return os.Getenv("NO_COLOR") == ""
}

func padRight(s string, n int) string {
	w := utf8.RuneCountInString(s)
	if w >= n {
		return s
	}
	return s + strings.Repeat(" ", n-w)
}

// FZFLine emits the 7-field tab-separated picker line for a session.
// Fields: icon, name, path, tmux(session:window), age, pane_id, session_id.
// Fields 6-7 are always present (fzf --with-nth hides them from display).
func FZFLine(s store.Session, now time.Time, color bool) string {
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
func JSON(sessions []store.Session) ([]byte, error) {
	if sessions == nil {
		sessions = []store.Session{}
	}
	return json.MarshalIndent(sessions, "", "  ")
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run:
```sh
CGO_ENABLED=1 go test ./internal/render/ -v
```
Expected: PASS (all render tests).

- [ ] **Step 5: Checkpoint**

Run:
```sh
go vet ./internal/render/ && gofmt -l internal/render/
```
Expected: no output.

---

## Task 7: `internal/hook` — payload parsing, status mapping, ingestion

**Files:**
- Create: `internal/hook/hook.go`
- Test: `internal/hook/hook_test.go`

- [ ] **Step 1: Write the failing tests**

`internal/hook/hook_test.go`:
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

func TestStatusForMapping(t *testing.T) {
	cases := map[string]string{
		"SessionStart":     "active",
		"UserPromptSubmit": "working",
		"Stop":             "idle",
		"Notification":     "waiting",
		"SessionEnd":       "ended",
		"PreToolUse":       "", // unhandled -> skip
		"bogus":            "",
	}
	for event, want := range cases {
		if got := StatusFor(event); got != want {
			t.Errorf("StatusFor(%q) = %q, want %q", event, got, want)
		}
	}
}

func openSeededDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sessions.db")
	return path
}

func TestRunRecordsUserPromptSubmit(t *testing.T) {
	t.Setenv("TMUX_PANE", "") // force the non-tmux path
	path := openSeededDB(t)
	now := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	in := strings.NewReader(`{"session_id":"s1","cwd":"/tmp/p","prompt":"do the thing"}`)

	if err := run("UserPromptSubmit", in, path, now); err != nil {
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

func TestRunTruncatesNameTo80Runes(t *testing.T) {
	t.Setenv("TMUX_PANE", "")
	path := openSeededDB(t)
	long := strings.Repeat("x", 200)
	in := strings.NewReader(`{"session_id":"s1","prompt":"` + long + `"}`)
	if err := run("UserPromptSubmit", in, path, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	st, _ := store.OpenReadOnly(path)
	defer st.Close()
	got, _ := st.Get(context.Background(), "s1")
	if n := len([]rune(got.Name)); n != 80 {
		t.Fatalf("name length = %d runes, want 80", n)
	}
}

func TestRunUnknownEventIsNoOp(t *testing.T) {
	t.Setenv("TMUX_PANE", "")
	path := openSeededDB(t)
	in := strings.NewReader(`{"session_id":"s1"}`)
	if err := run("PreToolUse", in, path, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	// The DB file should not even exist (no write happened).
	st, err := store.OpenReadOnly(path)
	if err == nil {
		got, _ := st.List(context.Background())
		st.Close()
		if len(got) != 0 {
			t.Fatalf("unknown event wrote %d rows, want 0", len(got))
		}
	}
}

func TestRunToleratesGarbageStdin(t *testing.T) {
	t.Setenv("TMUX_PANE", "")
	path := openSeededDB(t)
	in := strings.NewReader(`}{ not json`)
	// Must not panic and must not error out the caller.
	if err := run("Stop", in, path, time.Now().UTC()); err != nil {
		t.Fatalf("run() on garbage returned error: %v", err)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run:
```sh
CGO_ENABLED=1 go test ./internal/hook/ -v
```
Expected: FAIL — build error `undefined: StatusFor` / `run`.

- [ ] **Step 3: Write the implementation**

`internal/hook/hook.go`:
```go
// Package hook ingests Claude Code lifecycle events and records sessions.
package hook

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"ccs/internal/paths"
	"ccs/internal/store"
	"ccs/internal/tmux"
)

// Payload holds the documented hook stdin fields ccs cares about. Unknown
// fields are ignored; absent fields stay zero. Do not invent fields.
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
	Reason           string `json:"reason"`            // SessionEnd (parsed, not persisted)
	Message          string `json:"message"`           // Notification
	NotificationType string `json:"notification_type"` // Notification
}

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

func oneLine(s string) string {
	return strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(s)
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func nameCandidate(event string, p *Payload) string {
	switch event {
	case "UserPromptSubmit":
		return truncateRunes(oneLine(p.Prompt), 80)
	case "SessionStart":
		return truncateRunes(oneLine(p.SessionTitle), 80)
	}
	return ""
}

// Run is the public hook entrypoint: it reads os.Stdin and uses the default DB
// path. Errors are returned for the caller to swallow (the process always exits 0).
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
	var p Payload
	_ = json.Unmarshal(b, &p) // tolerate partial/empty/garbage stdin

	if p.SessionID == "" {
		return nil // nothing to key on
	}

	s := store.Session{
		SessionID:        p.SessionID,
		Agent:            "claude-code",
		Name:             nameCandidate(event, &p),
		Status:           status,
		Cwd:              p.Cwd,
		Source:           p.Source,
		Model:            p.Model,
		NotificationType: p.NotificationType,
		TranscriptPath:   p.TranscriptPath,
		StartedAt:        now,
		UpdatedAt:        now,
	}

	if paneID := tmux.CurrentPaneID(); paneID != "" {
		if loc, err := tmux.Locate(paneID); err == nil {
			s.TmuxSessionID = loc.SessionID
			s.TmuxSessionName = loc.SessionName
			s.TmuxWindowID = loc.WindowID
			s.TmuxWindowIndex = loc.WindowIndex
			s.TmuxWindowName = loc.WindowName
			s.TmuxPaneID = loc.PaneID
			s.TmuxPaneIndex = loc.PaneIndex
			s.InTmux = true
		}
	}

	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	return st.Upsert(context.Background(), s)
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run:
```sh
CGO_ENABLED=1 go test ./internal/hook/ -v
```
Expected: PASS (all hook tests).

- [ ] **Step 5: Checkpoint**

Run:
```sh
go vet ./internal/hook/ && gofmt -l internal/hook/
```
Expected: no output.

---

## Task 8: `internal/cli` — list, jump, show, rm, pick, flag parsing

**Files:**
- Create: `internal/cli/cli.go`
- Test: `internal/cli/cli_test.go`

- [ ] **Step 1: Write the failing tests**

`internal/cli/cli_test.go`:
```go
package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"ccs/internal/paths"
	"ccs/internal/store"
)

// seedDB points XDG_DATA_HOME at a temp dir and writes one session, so the
// cli (which resolves the DB via paths.DBPath) reads from the same temp DB.
func seedDB(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	path, err := paths.DBPath() // creates the ccs dir and returns the db path
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.Upsert(context.Background(), store.Session{
		SessionID: "s1", Agent: "claude-code", Name: "demo",
		Status: "working", Cwd: "/tmp/p", TmuxSessionName: "work",
		TmuxWindowIndex: "1", TmuxPaneID: "%3", InTmux: true,
		StartedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	})
}

func TestListFZFOutput(t *testing.T) {
	seedDB(t)
	var buf bytes.Buffer
	if err := List("fzf", true, &buf); err != nil {
		t.Fatal(err)
	}
	fields := strings.Split(strings.TrimRight(buf.String(), "\n"), "\t")
	if len(fields) != 7 {
		t.Fatalf("want 7 fields, got %d: %q", len(fields), buf.String())
	}
	if fields[6] != "s1" {
		t.Errorf("session id field = %q, want s1", fields[6])
	}
}

func TestListJSONOutput(t *testing.T) {
	seedDB(t)
	var buf bytes.Buffer
	if err := List("json", true, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"session_id": "s1"`) {
		t.Fatalf("json missing session: %s", buf.String())
	}
}

func TestListNoDBIsEmpty(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir()) // no DB file written
	var buf bytes.Buffer
	if err := List("json", true, &buf); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buf.String()) != "[]" {
		t.Fatalf("List with no DB = %q, want []", buf.String())
	}
}

func TestRmDeletesSession(t *testing.T) {
	seedDB(t)
	if err := Rm("s1"); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	List("json", true, &buf)
	if strings.TrimSpace(buf.String()) != "[]" {
		t.Fatalf("after Rm, list = %q, want []", buf.String())
	}
}

func TestParseListFlags(t *testing.T) {
	format, noColor := parseListFlags([]string{"--format", "json", "--no-color"})
	if format != "json" || !noColor {
		t.Fatalf("got format=%q noColor=%v", format, noColor)
	}
	f2, nc2 := parseListFlags(nil)
	if f2 != "fzf" || nc2 {
		t.Fatalf("defaults wrong: format=%q noColor=%v", f2, nc2)
	}
	f3, _ := parseListFlags([]string{"--format=json"})
	if f3 != "json" {
		t.Fatalf("--format=json not parsed: %q", f3)
	}
}

func TestJumpEmptyTargetErrors(t *testing.T) {
	if err := Jump(""); err == nil {
		t.Fatal("expected error for empty jump target")
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run:
```sh
CGO_ENABLED=1 go test ./internal/cli/ -v
```
Expected: FAIL — build error `undefined: List` / `Rm` / `parseListFlags` / `Jump`.

- [ ] **Step 3: Write the implementation**

`internal/cli/cli.go`:
```go
// Package cli implements the ccs subcommand handlers.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"ccs/internal/paths"
	"ccs/internal/render"
	"ccs/internal/store"
	"ccs/internal/tmux"
)

// parseListFlags reads `--format fzf|json` (and `--format=json`) plus `--no-color`.
func parseListFlags(args []string) (format string, noColor bool) {
	format = "fzf"
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--no-color":
			noColor = true
		case a == "--format" && i+1 < len(args):
			format = args[i+1]
			i++
		case len(a) > 9 && a[:9] == "--format=":
			format = a[9:]
		}
	}
	return format, noColor
}

// List prints all sessions as fzf text (default) or JSON.
func List(format string, noColor bool, w io.Writer) error {
	dbPath, err := paths.DBPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		if format == "json" {
			fmt.Fprintln(w, "[]")
		}
		return nil
	}
	st, err := store.OpenReadOnly(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	sessions, err := st.List(context.Background())
	if err != nil {
		return err
	}
	if format == "json" {
		b, err := render.JSON(sessions)
		if err != nil {
			return err
		}
		fmt.Fprintln(w, string(b))
		return nil
	}
	color := render.ColorEnabled(noColor)
	now := time.Now()
	for _, s := range sessions {
		fmt.Fprintln(w, render.FZFLine(s, now, color))
	}
	return nil
}

// Jump switches the tmux client into the given pane id (%N).
func Jump(target string) error {
	if target == "" {
		return fmt.Errorf("usage: ccs jump <%%paneid>")
	}
	return tmux.Jump(target)
}

// Show renders a preview for one session (used by fzf --preview).
func Show(id string, w io.Writer) error {
	if id == "" {
		return fmt.Errorf("usage: ccs show <session_id>")
	}
	dbPath, err := paths.DBPath()
	if err != nil {
		return err
	}
	st, err := store.OpenReadOnly(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	s, err := st.Get(context.Background(), id)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "%s\n%s\nstatus: %s    age: %s\n\n",
		s.Name, s.Cwd, s.Status, render.RelTime(time.Now(), s.UpdatedAt))
	if s.InTmux && tmux.PaneAlive(s.TmuxPaneID) {
		if out, err := tmux.Capture(s.TmuxPaneID, 200); err == nil {
			fmt.Fprint(w, out)
			return nil
		}
	}
	fmt.Fprintln(w, "(pane unavailable)")
	return nil
}

// Rm removes a session from the registry (does not kill the pane/agent).
func Rm(id string) error {
	if id == "" {
		return fmt.Errorf("usage: ccs rm <session_id>")
	}
	dbPath, err := paths.DBPath()
	if err != nil {
		return err
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	return st.Remove(context.Background(), id)
}

const fzfHeader = "  ST  SESSION                PATH                          TMUX          AGE"

// Pick runs the self-contained fzf picker (preview + keybinds + jump on enter).
func Pick() error {
	if _, err := exec.LookPath("fzf"); err != nil {
		return fmt.Errorf("fzf not found on PATH; install it from https://github.com/junegunn/fzf")
	}
	self, err := os.Executable()
	if err != nil || self == "" {
		self = "ccs"
	}
	script := fmt.Sprintf(
		`%[1]s list --format fzf | fzf `+
			`--delimiter='\t' --with-nth=1,2,3,4,5 --nth=2,3,4 --ansi `+
			`--layout=reverse --no-sort --prompt='ccs> ' `+
			`--header=%[2]q `+
			`--preview '%[1]s show {7}' --preview-window='right,55%%,border-left,wrap' `+
			`--bind 'ctrl-x:execute-silent(%[1]s rm {7})+reload(%[1]s list --format fzf)' `+
			`--bind 'ctrl-r:reload(%[1]s list --format fzf)' `+
			`--bind 'enter:become(%[1]s jump {6})'`,
		self, fzfHeader)
	cmd := exec.Command("sh", "-c", script)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run:
```sh
CGO_ENABLED=1 go test ./internal/cli/ -v
```
Expected: PASS (all cli tests).

- [ ] **Step 5: Checkpoint**

Run:
```sh
go vet ./internal/cli/ && gofmt -l internal/cli/
```
Expected: no output.

---

## Task 9: `main.go` — dispatch + hook exit-0 wrapper

**Files:**
- Create: `main.go`

- [ ] **Step 1: Write the implementation**

(`main` is a thin dispatcher; its logic is exercised by the cli/hook tests and the
end-to-end smoke test in Task 10. No separate unit test file.)

`main.go`:
```go
// Command ccs tracks Claude Code sessions and jumps the tmux client between them.
package main

import (
	"fmt"
	"os"

	"ccs/internal/cli"
	"ccs/internal/hook"
)

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		// Bare `ccs` defaults to the fzf-format listing.
		if err := cli.List("fzf", false, os.Stdout); err != nil {
			fail(err)
		}
		return
	}

	switch args[0] {
	case "hook":
		dispatchHook(arg(args, 1))
	case "list":
		format, noColor := parseList(args[1:])
		if err := cli.List(format, noColor, os.Stdout); err != nil {
			fail(err)
		}
	case "jump":
		if err := cli.Jump(arg(args, 1)); err != nil {
			fail(err)
		}
	case "show":
		if err := cli.Show(arg(args, 1), os.Stdout); err != nil {
			fail(err)
		}
	case "rm":
		if err := cli.Rm(arg(args, 1)); err != nil {
			fail(err)
		}
	case "pick":
		if err := cli.Pick(); err != nil {
			fail(err)
		}
	default:
		fmt.Fprintf(os.Stderr, "ccs: unknown command %q\n", args[0])
		os.Exit(1)
	}
}

// dispatchHook runs a hook and ALWAYS exits 0, even on panic or error, so it
// can never disrupt the agent. stdout stays silent.
func dispatchHook(event string) {
	defer func() {
		_ = recover()
		os.Exit(0)
	}()
	if err := hook.Run(event); err != nil && os.Getenv("CCS_DEBUG") != "" {
		fmt.Fprintln(os.Stderr, "ccs hook error:", err)
	}
	os.Exit(0)
}

func parseList(args []string) (format string, noColor bool) {
	format = "fzf"
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--no-color":
			noColor = true
		case a == "--format" && i+1 < len(args):
			format = args[i+1]
			i++
		case len(a) > 9 && a[:9] == "--format=":
			format = a[9:]
		}
	}
	return format, noColor
}

func arg(args []string, i int) string {
	if i < len(args) {
		return args[i]
	}
	return ""
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "ccs:", err)
	os.Exit(1)
}
```

> Note: `parseList` duplicates `cli.parseListFlags` because `main` cannot import an
> unexported function. This is intentional and tiny; both are covered (cli's by a
> unit test, main's by the Task 10 smoke test). If you prefer strict DRY, export
> `cli.ParseListFlags` and call it from both — optional.

- [ ] **Step 2: Build the binary**

Run:
```sh
CGO_ENABLED=1 go build -o ccs .
```
Expected: a `ccs` binary appears in the repo root, exit 0.

- [ ] **Step 3: Checkpoint**

Run:
```sh
go vet ./... && gofmt -l .
```
Expected: no output.

---

## Task 10: README + full verification + smoke test

**Files:**
- Create: `docs/readme.md`

- [ ] **Step 1: Write the README**

`docs/readme.md`:
````markdown
# ccs — Claude Code Sessions

`ccs` tracks your Claude Code agent sessions and the tmux pane each one runs in,
lists them in a floating fzf picker, and jumps your tmux client straight to the
session you choose.

## Build

`ccs` uses DuckDB via CGO, so a C toolchain is required (Xcode CLT on macOS,
`build-essential` on Linux). CGO must be on (it is by default).

```sh
CGO_ENABLED=1 go build -o ccs .
# put it on your PATH, e.g.:
install -m 0755 ccs ~/.local/bin/ccs   # ensure ~/.local/bin is on $PATH
```

> The first build links the bundled DuckDB static library and can take ~1 minute;
> later builds are cached. Do not cross-compile (Go disables CGO when cross-compiling).

## 1. Configure Claude Code hooks

`ccs` records session lifecycle events from Claude Code hooks. Add this to
`~/.claude/settings.json` (global) or a project's `.claude/settings.json`. The
exec form (`"command"` + `"args"`) avoids shell-profile output corrupting the hook.

```json
{
  "hooks": {
    "SessionStart": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "SessionStart"] } ] }
    ],
    "UserPromptSubmit": [
      { "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "UserPromptSubmit"] } ] }
    ],
    "Stop": [
      { "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "Stop"] } ] }
    ],
    "SessionEnd": [
      { "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "SessionEnd"] } ] }
    ],
    "Notification": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "Notification"] } ] }
    ]
  }
}
```

If `ccs` is not on the hook's PATH, use its absolute path as `"command"`.

Test a hook manually (must print nothing and exit 0):

```sh
echo '{"session_id":"t1","cwd":"'"$PWD"'","hook_event_name":"SessionStart","source":"startup"}' | ccs hook SessionStart
echo $?   # -> 0
ccs list --format json
```

## 2. Configure the tmux floating picker

Add to `~/.tmux.conf` (tmux ≥ 3.2), then reload with `tmux source-file ~/.tmux.conf`:

```tmux
# Prefix + C-j opens a floating ccs picker; Enter jumps the client to the session.
bind C-j display-popup -E -w 80% -h 60% -T ' ccs ' 'ccs pick'
```

- `display-popup -E` closes the popup when `ccs pick` exits. Use `-EE` instead if
  you want the popup to stay open when you press Esc in fzf.
- The popup runs inside tmux, so selecting a session moves your **outer** client.

Inside the picker:

| Key | Action |
|---|---|
| `Enter` | jump the tmux client to the highlighted session's pane |
| `Ctrl-x` | remove the highlighted session from the ccs registry (does **not** kill the pane/agent) |
| `Ctrl-r` | reload the list |
| type | fuzzy-search (see below) |

The right-hand preview shows the session's recent pane output, cwd, status, and age.

## 3. Nerd Font icons

The status column uses [Nerd Font](https://www.nerdfonts.com) glyphs, so set your
terminal font to a patched Nerd Font (e.g. "JetBrainsMono Nerd Font"). Legend:

| Status | Icon | Meaning | Color |
|---|---|---|---|
| active | 󰐊 | session started/resumed, ready | green |
| working | 󰓦 | processing your prompt | yellow |
| idle | 󰏤 | turn finished, awaiting you | grey |
| waiting | 󰂞 | needs your attention (permission/idle prompt) | bold yellow |
| ended | 󰈼 | session closed | grey |

Sessions not attached to a tmux pane show their status icon dimmed. If you don't
have a Nerd Font, the glyphs will render as tofu boxes; everything else still works.
Set `NO_COLOR=1` (or `ccs list --no-color`) to disable ANSI colors.

## 4. fzf search

Typing in the picker fuzzy-matches across three columns:

- **session name** (your first prompt for that session)
- **path** (the project directory)
- **tmux session** (`session:window`, e.g. `work:1`)

The pane id and ccs session id travel on each line but are hidden from display and
search — they power Enter (jump) and Ctrl-x (remove).

## Storage

Sessions live in a single DuckDB file at `~/.local/share/ccs/sessions.db`
(or `$XDG_DATA_HOME/ccs/sessions.db`). Delete it to reset all tracking.

## Older fzf

The picker uses fzf `become(...)` (fzf ≥ 0.38.0). On a very old fzf you would need
to swap the `enter:become(...)` bind for an `--accept-nth=6` + `ccs jump` wrapper;
modern fzf (≥ 0.60) needs no changes.
````

- [ ] **Step 2: Run the full test suite**

Run:
```sh
CGO_ENABLED=1 go test ./...
```
Expected: PASS for every package:
```
ok  	ccs/internal/cli
ok  	ccs/internal/hook
ok  	ccs/internal/paths
ok  	ccs/internal/render
ok  	ccs/internal/store
ok  	ccs/internal/tmux
```

- [ ] **Step 3: Vet + format check the whole module**

Run:
```sh
go vet ./... && gofmt -l .
```
Expected: no output.

- [ ] **Step 4: End-to-end smoke test (hook → list → jump path)**

Run from inside a tmux session (so tmux fields populate):
```sh
CGO_ENABLED=1 go build -o ccs .
echo '{"session_id":"smoke1","cwd":"'"$PWD"'","prompt":"smoke test session"}' | ./ccs hook UserPromptSubmit
echo "exit=$?"            # -> exit=0
./ccs list --format json  # -> array containing "session_id": "smoke1", in_tmux true, a %pane id
./ccs list                # -> a tab/colored line; status icon = working glyph
```
Expected: hook exits 0 and is silent; `smoke1` appears with `status":"working"`,
`in_tmux":true`, and a non-empty `tmux_pane_id`.

- [ ] **Step 5: Smoke-test exit-0 resilience (bad input never disrupts the agent)**

Run:
```sh
echo 'not json at all' | ./ccs hook Stop; echo "exit=$?"   # -> exit=0
printf '' | ./ccs hook SessionStart; echo "exit=$?"        # -> exit=0 (empty stdin)
./ccs hook PreToolUse < /dev/null; echo "exit=$?"          # -> exit=0 (unhandled event)
```
Expected: every line prints `exit=0` and produces no stdout.

- [ ] **Step 6: Clean up the smoke session**

Run:
```sh
./ccs rm smoke1
./ccs list --format json   # -> [] (or no smoke1)
```
Expected: `smoke1` is gone.

- [ ] **Step 7: Final checkpoint**

Run:
```sh
CGO_ENABLED=1 go build -o ccs . && CGO_ENABLED=1 go test ./... && go vet ./... && gofmt -l .
```
Expected: builds, all tests pass, no vet/format output. **Done.**

---

## Self-review notes (for the implementer)

- **Type consistency:** the `Session` struct (Task 2) is the single shared type used by
  `store`, `render`, `hook`, and `cli`. `tmux.Loc` (Task 5) maps field-by-field into `Session`
  in `hook.run` (Task 7). `FZFLine` emits 7 fields; `cli`/`Pick` reference `{6}` (pane id) and
  `{7}` (session id) — matching field positions 6 and 7.
- **Spec coverage:** FR1 ingestion = Task 7 (+store Task 2–3); FR2 list (fzf+JSON) = Tasks 6+8;
  FR3 navigate = Tasks 5+8 (`Jump`/`Pick`); storage/XDG = Tasks 1–2; agent-agnostic `agent`
  column = Tasks 2+7; hook exit-0 = Task 9; README docs = Task 10.
- **No commits** are part of this plan by design (user rule). If the user later asks to version
  it, `git init` and commit per task boundaries.
````
