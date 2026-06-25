# 3-Status Model, Delete-on-End, and Waiting-First Sort — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Collapse `ccs` to three statuses (`working`/`idle`/`waiting`), delete a session on `SessionEnd`, and pin `waiting` sessions to the top of every listing.

**Architecture:** Six focused code changes across the `session`/`store`/`hook`/`cli`/`render` packages, sequenced so every intermediate commit compiles and all tests pass, followed by documentation sync. Each code change is test-first.

**Tech Stack:** Go 1.26, DuckDB via `github.com/duckdb/duckdb-go/v2` (CGO required — every `go build`/`go test` is prefixed `CGO_ENABLED=1`), tmux CLI, fzf.

**Design source:** `docs/superpowers/specs/2026-06-08-status-model-and-waiting-sort-design.md`.

---

## File structure

Code (one responsibility each — no new files):

| File | Change |
|---|---|
| `internal/store/store.go` | `List` ORDER BY waiting-first; add `StatusCounts` |
| `internal/cli/cli.go` | `StatusBar` uses `StatusCounts`; delete `statusBar` + `waitingStale`; drop unused `session` import |
| `internal/hook/hook.go` | `removeKeyword="ended"`; `SessionEnd` deletes via `Store.Remove` |
| `internal/render/render.go` | idle icon → green; remove `glyphActive`/`glyphEnded` + their cases |
| `internal/session/status.go` | remove `Active`/`Ended`; `ParseStatus` → 3 values |

**No change to `main.go`** — `dispatchHook` passes the arg through untouched; `"ended"` and the three statuses all flow to `hook.Run` unchanged.

Tests touched: `store_test.go`, `cli_test.go`, `hook_test.go`, `render_test.go`, `session_test.go`, `session/status_test.go`.

Docs: `README.md`, `CLAUDE.md`, `docs/requirements.md`, `docs/tmux-status.md`, `docs/claude-code-hooks.md`.

**Ordering matters.** Tasks 1–6 are sequenced so each leaves a green build: the `Active`/`Ended` Go constants are only removed in Task 6, *after* the last code references to them (in `render.go` and `cli_test.go`) are gone (Tasks 3 and 5). Do the tasks in order.

**Scope note on docs:** `README.md`, `CLAUDE.md`, and `docs/requirements.md` (the authoritative docs + the spec) get full precise edits. `docs/claude-code-hooks.md` and `docs/tmux-status.md` are per-topic research artifacts; we surgically fix only the lines that state the *current* status contract (mapping rows, status enumerations, example-config `SessionStart` block, the "aged off" notes) and intentionally leave the deeper research narrative.

---

## Task 1: Pin `waiting` sessions first in `store.List`

**Files:**
- Modify: `internal/store/store.go` (the `List` method, ~L121-138; and the `sampleSession` status string is in the test file)
- Test: `internal/store/store_test.go` (replace `TestListOrdersNewestStartedFirst`, ~L143-160; and `sampleSession` ~L36-50)

- [ ] **Step 1: Change the `sampleSession` default status to a valid one**

In `internal/store/store_test.go`, the helper currently sets `Status: "active"`. Change that one field to `"working"` (no test asserts the initial value; this avoids seeding a now-invalid status):

```go
func sampleSession(id string, started time.Time) session.Session {
	return session.Session{
		SessionID:       id,
		Agent:           "claude-code",
		Name:            "demo " + id,
		Status:          "working",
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

- [ ] **Step 2: Replace the ordering test with the waiting-first contract**

Delete `TestListOrdersNewestStartedFirst` (~L143-160) entirely and add this in its place. Fixtures are chosen so the *current* `started_at DESC` ordering produces a different, deterministic order than the new one (the waiting row has the oldest timestamp), guaranteeing the test fails before the change:

```go
func TestListOrdersWaitingFirstThenRecent(t *testing.T) {
	st, _ := Open(tempDBPath(t))
	defer st.Close()
	ctx := context.Background()
	t0 := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)

	// waitingOld has the OLDEST timestamp but is waiting -> must be pinned first.
	waitingOld := sampleSession("waiting-old", t0)
	waitingOld.Status = "waiting"
	waitingOld.TmuxPaneID = "%1"
	// idleMid: middle timestamp.
	idleMid := sampleSession("idle-mid", t0.Add(time.Hour))
	idleMid.Status = "idle"
	idleMid.TmuxPaneID = "%3"
	// workNew: newest timestamp, not waiting.
	workNew := sampleSession("work-new", t0.Add(2*time.Hour))
	workNew.Status = "working"
	workNew.TmuxPaneID = "%2"

	st.Upsert(ctx, waitingOld)
	st.Upsert(ctx, idleMid)
	st.Upsert(ctx, workNew)

	got, _ := st.List(ctx)
	want := []string{"waiting-old", "work-new", "idle-mid"}
	if len(got) != 3 || got[0].SessionID != want[0] || got[1].SessionID != want[1] || got[2].SessionID != want[2] {
		t.Fatalf("List order = %v, want %v", ids(got), want)
	}
}
```

- [ ] **Step 3: Run the test to verify it fails**

Run: `CGO_ENABLED=1 go test ./internal/store/ -run TestListOrdersWaitingFirstThenRecent -v`
Expected: FAIL — current order is `[work-new idle-mid waiting-old]` (by `started_at DESC`), not the waiting-pinned order.

- [ ] **Step 4: Change the `List` ORDER BY**

In `internal/store/store.go`, update `List` (the doc comment and the query). Pass `session.Waiting` as a bound parameter:

```go
// List returns all sessions: waiting first, then most-recently-updated.
func (s *Store) List(ctx context.Context) ([]session.Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+selectCols+`
		FROM sessions ORDER BY (status = ?) DESC, updated_at DESC`, string(session.Waiting))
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

> Contingency: if the driver rejects a bound parameter inside `ORDER BY`, inline the compile-time constant instead — `ORDER BY (status = '`+string(session.Waiting)+`') DESC, updated_at DESC` (no user input, so no injection concern).

- [ ] **Step 5: Run the test to verify it passes**

Run: `CGO_ENABLED=1 go test ./internal/store/ -run TestListOrdersWaitingFirstThenRecent -v`
Expected: PASS.

- [ ] **Step 6: Run the whole store package**

Run: `CGO_ENABLED=1 go test ./internal/store/`
Expected: ok (all store tests pass — the `sampleSession` status change is inert for the others).

- [ ] **Step 7: Commit**

```bash
git add internal/store/store.go internal/store/store_test.go
git commit -m "feat(store): pin waiting sessions first in List ordering"
```

---

## Task 2: Add `store.StatusCounts`

**Files:**
- Modify: `internal/store/store.go` (add a method near `Get`/`Remove`, ~L211-221)
- Test: `internal/store/store_test.go` (append two tests)

- [ ] **Step 1: Write the failing tests**

Append to `internal/store/store_test.go`:

```go
func TestStatusCounts(t *testing.T) {
	st, _ := Open(tempDBPath(t))
	defer st.Close()
	ctx := context.Background()
	t0 := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)

	mk := func(id, status, pane string) session.Session {
		s := sampleSession(id, t0)
		s.Status = status
		s.TmuxPaneID = pane
		return s
	}
	st.Upsert(ctx, mk("w1", "waiting", "%1"))
	st.Upsert(ctx, mk("w2", "waiting", "%2"))
	st.Upsert(ctx, mk("i1", "idle", "%3"))
	st.Upsert(ctx, mk("k1", "working", "%4"))

	waiting, idle, err := st.StatusCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if waiting != 2 || idle != 1 {
		t.Fatalf("StatusCounts = (%d waiting, %d idle), want (2, 1)", waiting, idle)
	}
}

func TestStatusCountsEmpty(t *testing.T) {
	st, _ := Open(tempDBPath(t))
	defer st.Close()
	w, i, err := st.StatusCounts(context.Background())
	if err != nil || w != 0 || i != 0 {
		t.Fatalf("StatusCounts(empty) = (%d, %d, %v), want (0, 0, nil)", w, i, err)
	}
}
```

- [ ] **Step 2: Run to verify it fails (does not compile)**

Run: `CGO_ENABLED=1 go test ./internal/store/ -run TestStatusCounts -v`
Expected: FAIL — `st.StatusCounts undefined`.

- [ ] **Step 3: Implement `StatusCounts`**

In `internal/store/store.go`, add after `Remove` (end of file):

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

> Contingency: if the driver rejects `FILTER (WHERE …)`, use the portable equivalent `SUM(CASE WHEN status = ? THEN 1 ELSE 0 END)` for each column.

- [ ] **Step 4: Run to verify it passes**

Run: `CGO_ENABLED=1 go test ./internal/store/ -run TestStatusCounts -v`
Expected: PASS (both `TestStatusCounts` and `TestStatusCountsEmpty`).

- [ ] **Step 5: Commit**

```bash
git add internal/store/store.go internal/store/store_test.go
git commit -m "feat(store): add StatusCounts aggregate for the status bar"
```

---

## Task 3: Status bar counts via `StatusCounts`; remove 30-min aging

**Files:**
- Modify: `internal/cli/cli.go` (rewrite `StatusBar` ~L215-238; delete `statusBar` ~L240-258 and `const waitingStale` ~L210; remove the `session` import ~L18)
- Test: `internal/cli/cli_test.go` (delete four `statusBar` unit tests ~L107-163; add one integration test)

- [ ] **Step 1: Replace the four pure-function tests with one integration test**

In `internal/cli/cli_test.go`, delete these four tests entirely: `TestStatusBarCountsFreshWaiting`, `TestStatusBarZeroIsEmptyLine`, `TestStatusBarCountsIdleNoAging`, `TestStatusBarCombinedWaitingAndIdle` (they call the `statusBar` helper being removed, and one asserts the staleness behavior being deleted). Keep `TestStatusBarNoDBIsEmptyNoError`. Add this integration test (it seeds a *stale* waiting row and asserts it is still counted):

```go
func TestStatusBarRendersCountsFromDB(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	path, err := paths.DBPath()
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().UTC()
	mk := func(id, status, pane string, updated time.Time) session.Session {
		return session.Session{
			SessionID: id, Agent: "claude-code", Status: status,
			TmuxPaneID: pane, InTmux: true, StartedAt: updated, UpdatedAt: updated,
		}
	}
	st.Upsert(ctx, mk("w-fresh", "waiting", "%1", now.Add(-1*time.Minute)))
	st.Upsert(ctx, mk("w-stale", "waiting", "%2", now.Add(-2*time.Hour))) // counted now: no aging
	st.Upsert(ctx, mk("i1", "idle", "%3", now))
	st.Close() // release the write lock before StatusBar opens read-only

	var buf bytes.Buffer
	if err := StatusBar(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "2 waiting") {
		t.Fatalf("StatusBar = %q, want '2 waiting' (stale waiting still counted)", out)
	}
	if !strings.Contains(out, "1 idle") {
		t.Fatalf("StatusBar = %q, want '1 idle'", out)
	}
	if strings.Index(out, "waiting") > strings.Index(out, "idle") {
		t.Fatalf("StatusBar = %q, want the waiting badge before the idle badge", out)
	}
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `CGO_ENABLED=1 go test ./internal/cli/ -run TestStatusBarRendersCountsFromDB -v`
Expected: FAIL — the current `StatusBar` ages off the 2-hour-old waiting row, so it prints `1 waiting`, not `2 waiting`.

- [ ] **Step 3: Rewrite `StatusBar`, delete `statusBar` + `waitingStale`, drop the `session` import**

In `internal/cli/cli.go`:

(a) Remove the import line `"ccs/internal/session"` (it becomes unused once `statusBar` is gone).

(b) Delete `const waitingStale = 30 * time.Minute`.

(c) Replace the `StatusBar` body and **delete the entire `statusBar` helper** with:

```go
// StatusBar prints a tmux status fragment: a waiting/idle badge when sessions are
// in those states, else an empty line. It NEVER returns an error — any failure
// (missing DB, a writer holding the lock, a read error) prints an empty line so
// the status bar never breaks. Counts come straight from the DB; ccs does no aging.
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
	waiting, idle, err := st.StatusCounts(context.Background())
	if err != nil {
		fmt.Fprintln(w)
		return nil
	}
	fmt.Fprintln(w, render.StatusBadges(render.WaitingBadge(waiting), render.IdleBadge(idle)))
	return nil
}
```

There is no replacement for `statusBar` — remove it completely.

- [ ] **Step 4: Run the cli package tests**

Run: `CGO_ENABLED=1 go test ./internal/cli/`
Expected: ok — `TestStatusBarRendersCountsFromDB` and `TestStatusBarNoDBIsEmptyNoError` pass; the deleted tests are gone.

- [ ] **Step 5: Confirm the package builds (catches a stray `session`/`time` import)**

Run: `CGO_ENABLED=1 go build ./internal/cli/ && CGO_ENABLED=1 go vet ./internal/cli/`
Expected: no output (success). If `time` is reported unused, leave it — it is still used by `List`/`Show`; only `session` should have been removed.

- [ ] **Step 6: Commit**

```bash
git add internal/cli/cli.go internal/cli/cli_test.go
git commit -m "refactor(cli): status bar counts via StatusCounts; drop 30-min aging"
```

---

## Task 4: `SessionEnd` deletes the session row

**Files:**
- Modify: `internal/hook/hook.go` (add a `removeKeyword` const; restructure `run` ~L26-63)
- Test: `internal/hook/hook_test.go` (append two tests)

- [ ] **Step 1: Write the failing tests**

Append to `internal/hook/hook_test.go`:

```go
func TestRunEndedRemovesSession(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	path := openSeededDB(t)
	now := time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)

	if err := run("working", strings.NewReader(`{"session_id":"s1","prompt":"hi"}`), path, now); err != nil {
		t.Fatal(err)
	}
	if err := run("ended", strings.NewReader(`{"session_id":"s1"}`), path, now); err != nil {
		t.Fatalf("run(ended) error: %v", err)
	}

	st, _ := store.OpenReadOnly(path)
	defer st.Close()
	got, _ := st.List(context.Background())
	if len(got) != 0 {
		t.Fatalf("after ended, List = %d rows, want 0 (session deleted)", len(got))
	}
}

func TestRunEndedOnAbsentSessionIsNoOp(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	path := openSeededDB(t)
	if err := run("ended", strings.NewReader(`{"session_id":"ghost"}`), path, time.Now().UTC()); err != nil {
		t.Fatalf("run(ended) on absent session errored: %v", err)
	}
	st, _ := store.OpenReadOnly(path)
	defer st.Close()
	got, _ := st.List(context.Background())
	if len(got) != 0 {
		t.Fatalf("List = %d rows, want 0", len(got))
	}
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `CGO_ENABLED=1 go test ./internal/hook/ -run TestRunEnded -v`
Expected: FAIL — today `run("ended", …)` upserts a row with status `"ended"`, so `List` returns 1 row, not 0.

- [ ] **Step 3: Add the remove keyword and the delete branch**

In `internal/hook/hook.go`, add the constant (above `Run`) and rewrite `run`:

```go
// removeKeyword is the hook arg that deletes a session instead of recording a
// status. It is the Claude-Code adapter mapping for SessionEnd (kept as "ended"
// so existing settings.json needs no edit on that line) — a hook-boundary detail,
// like the idle_prompt refinement below.
const removeKeyword = "ended"

// run is the testable core: explicit status arg, stdin, db path, and clock.
func run(statusArg string, stdin io.Reader, dbPath string, now time.Time) error {
	remove := statusArg == removeKeyword
	status, ok := session.ParseStatus(statusArg)
	if !remove && !ok {
		return nil // unknown status: silent no-op (still exit 0)
	}
	b, _ := io.ReadAll(stdin)
	var p session.Payload
	_ = json.Unmarshal(b, &p) // tolerate partial/empty/garbage stdin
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
	if err := st.Upsert(context.Background(), s); err != nil {
		return err
	}
	tmux.RefreshStatus() // best-effort status-line nudge
	return nil
}
```

(The `context`, `json`, `io`, `os`, `time`, `session`, `store`, `tmux` imports are all already present — no import change.)

- [ ] **Step 4: Run to verify it passes**

Run: `CGO_ENABLED=1 go test ./internal/hook/ -v`
Expected: PASS (the two new tests plus all existing hook tests; `TestRunRecordsWorkingFromPrompt`, `TestRunDemotesIdlePrompt`, etc. are unaffected).

- [ ] **Step 5: Commit**

```bash
git add internal/hook/hook.go internal/hook/hook_test.go
git commit -m "feat(hook): SessionEnd removes the session row"
```

---

## Task 5: Idle icon green; remove `active`/`ended` glyphs

**Files:**
- Modify: `internal/render/render.go` (glyph consts ~L16-22; `glyphFor` ~L72-87; `colorFor` ~L89-100)
- Test: `internal/render/render_test.go` (replace `TestIconColoredActive` ~L53-59; edit `TestIconNonTmuxIsDimmed` ~L61-66 and `TestFZFLineNonTmuxLabel` ~L109-116)

- [ ] **Step 1: Update the icon-color tests**

In `internal/render/render_test.go`:

(a) Replace `TestIconColoredActive` (~L53-59) with three tests asserting the new palette (using the package's own unexported consts so the assertions stay readable):

```go
func TestIconColoredIdleIsGreen(t *testing.T) {
	got := Icon("idle", true, true)
	want := ansiGreen + glyphIdle + " " + ansiReset
	if got != want {
		t.Fatalf("Icon idle = %q, want green %q", got, want)
	}
}

func TestIconColoredWorkingIsYellow(t *testing.T) {
	got := Icon("working", true, true)
	want := ansiYellow + glyphWorking + " " + ansiReset
	if got != want {
		t.Fatalf("Icon working = %q, want yellow %q", got, want)
	}
}

func TestIconColoredWaitingIsBoldYellow(t *testing.T) {
	got := Icon("waiting", true, true)
	want := ansiBoldYellow + glyphWaiting + " " + ansiReset
	if got != want {
		t.Fatalf("Icon waiting = %q, want bold-yellow %q", got, want)
	}
}
```

(b) In `TestIconNonTmuxIsDimmed`, change the status literal from `"active"` to `"idle"` (proves non-tmux forces dim even for the now-green idle):

```go
	got := Icon("idle", false, true) // not in tmux -> dim grey
```

(c) In `TestFZFLineNonTmuxLabel`, change `Status: "ended"` to `Status: "idle"` (the test is status-agnostic; `"ended"` is no longer a valid status):

```go
	s := session.Session{SessionID: "x", Status: "idle", InTmux: false, UpdatedAt: now}
```

- [ ] **Step 2: Run to verify it fails**

Run: `CGO_ENABLED=1 go test ./internal/render/ -run TestIconColored -v`
Expected: FAIL on `TestIconColoredIdleIsGreen` — today `idle` falls through `colorFor` to `ansiDim`, not `ansiGreen`. (`Working`/`Waiting` already pass.)

- [ ] **Step 3: Recolor and prune `render.go`**

In `internal/render/render.go`:

(a) Delete the `glyphActive` and `glyphEnded` constants. The block becomes:

```go
// Nerd Font status glyphs (verified against glyphnames.json v3.4.0).
const (
	glyphWorking = "\U000F04E6" // nf-md-sync
	glyphIdle    = "\U000F03E4" // nf-md-pause
	glyphWaiting = "\U000F009E" // nf-md-bell_ring
)
```

(b) Replace `glyphFor` (drop the `Active`/`Ended` cases; default stays idle):

```go
func glyphFor(status session.Status) string {
	switch status {
	case session.Working:
		return glyphWorking
	case session.Idle:
		return glyphIdle
	case session.Waiting:
		return glyphWaiting
	default:
		return glyphIdle
	}
}
```

(c) Replace `colorFor` (drop the `Active` green case; add the `Idle` green case):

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

(Keep all five `ansi*` color constants — `ansiGreen` is now used by `idle`.)

- [ ] **Step 4: Run the render package tests**

Run: `CGO_ENABLED=1 go test ./internal/render/`
Expected: ok (new color tests pass; `TestIdleBadgeNonZero`, which checks the status-bar badge's `bg=green`, is unaffected).

- [ ] **Step 5: Commit**

```bash
git add internal/render/render.go internal/render/render_test.go
git commit -m "feat(render): idle icon green to match the badge; drop active/ended glyphs"
```

---

## Task 6: Remove the `active`/`ended` statuses

By now `render.go` and `cli_test.go` no longer reference the `Active`/`Ended` Go constants; the only remaining references are in `session_test.go`, which this task updates first.

**Files:**
- Modify: `internal/session/status.go` (consts + `ParseStatus`, L9-24)
- Test: `internal/session/session_test.go` (`Build(Active, …)` at ~L30, L34, L38, L64); `internal/session/status_test.go` (both tests)

- [ ] **Step 1: Update `session_test.go` to stop using `Active`**

In `internal/session/session_test.go`, change the four `Build(Active, …)` calls to `Build(Working, …)`. The assertions are status-agnostic, so behavior is unchanged. Affected lines:

```go
// ~L30
	s := Build(Working, Payload{SessionID: "s", Prompt: "the prompt", SessionTitle: "the title"}, nil, now)
// ~L34
	s = Build(Working, Payload{SessionID: "s", SessionTitle: "the title"}, nil, now)
// ~L38
	s = Build(Working, Payload{SessionID: "s"}, nil, now)
// ~L64
	s := Build(Working, Payload{SessionID: "s"}, loc, time.Now())
```

- [ ] **Step 2: Update the `ParseStatus` tests to the 3-status contract**

In `internal/session/status_test.go`, set the valid set to the three statuses and add `"active"`/`"ended"` to the invalid set:

```go
func TestParseStatusValid(t *testing.T) {
	for _, s := range []string{"working", "idle", "waiting"} {
		got, ok := ParseStatus(s)
		if !ok || string(got) != s {
			t.Errorf("ParseStatus(%q) = (%q, %v), want (%q, true)", s, got, ok, s)
		}
	}
}

func TestParseStatusInvalid(t *testing.T) {
	for _, s := range []string{"", "bogus", "Active", "PreToolUse", "active", "ended"} {
		if got, ok := ParseStatus(s); ok || got != "" {
			t.Errorf("ParseStatus(%q) = (%q, %v), want (\"\", false)", s, got, ok)
		}
	}
}
```

- [ ] **Step 3: Run to verify it fails**

Run: `CGO_ENABLED=1 go test ./internal/session/ -run TestParseStatus -v`
Expected: FAIL on `TestParseStatusInvalid` — today `ParseStatus("active")` and `ParseStatus("ended")` still return `(…, true)`.

- [ ] **Step 4: Remove the constants and tighten `ParseStatus`**

In `internal/session/status.go`, replace the const block and `ParseStatus`:

```go
const (
	Working Status = "working"
	Idle    Status = "idle"
	Waiting Status = "waiting"
)

// ParseStatus validates a thrown status string. Unknown -> ("", false) -> caller no-ops.
func ParseStatus(s string) (Status, bool) {
	switch Status(s) {
	case Working, Idle, Waiting:
		return Status(s), true
	}
	return "", false
}
```

- [ ] **Step 5: Run the session package and a full build**

Run: `CGO_ENABLED=1 go test ./internal/session/ && CGO_ENABLED=1 go build ./...`
Expected: ok, and the build succeeds — no remaining references to `session.Active`/`session.Ended` anywhere.

- [ ] **Step 6: Commit**

```bash
git add internal/session/status.go internal/session/session_test.go internal/session/status_test.go
git commit -m "refactor(session): drop active/ended statuses (3-status model)"
```

---

## Task 7: Update `README.md`

**Files:**
- Modify: `README.md` (hooks JSON ~L66-68; status note ~L92; smoke test ~L98; aging paragraph ~L140-142; legend table ~L162-169)

> The legend rows contain multi-byte Nerd Font glyph characters. Read the file first (Edit requires it) and copy the exact glyph bytes from the file — do not retype them.

- [ ] **Step 1: Remove the `SessionStart` hook block**

Replace:

```json
    "SessionStart": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "active"] } ] }
    ],
    "UserPromptSubmit": [
```

with:

```json
    "UserPromptSubmit": [
```

- [ ] **Step 2: Note that `ended` deletes**

In the note paragraph (starts "> The hook argument **is the ccs status**"), replace the trailing sentence:

`set \`CCS_DEBUG=1\` to log hook errors to stderr.`

with:

`set \`CCS_DEBUG=1\` to log hook errors to stderr. The \`SessionEnd\` hook throws \`ended\`, which **removes** the session from the registry rather than recording a status — a finished session shouldn't linger.`

- [ ] **Step 3: Fix the smoke-test command**

Replace `| ccs hook active` with `| ccs hook working` on the `echo '{"session_id":"t1"...` line.

- [ ] **Step 4: Rewrite the aging paragraph**

Replace:

```
with neither, the line is empty. `waiting` rows older than 30 minutes are aged off so
the badge can't stick on a killed agent; `idle` rows are **never** aged off (idle is
a resting state — prune stale ones yourself with `Ctrl-d` in the picker or `ccs rm`).
```

with:

```
with neither, the line is empty. Both badges count **every** matching session
regardless of age — `ccs` does no aging. A finished session is removed on
`SessionEnd`; prune any that linger (a killed agent, a crash) yourself with
`Ctrl-d` in the picker or `ccs rm`.
```

- [ ] **Step 5: Update the legend table + the color note**

Replace the five data rows:

```
| active | 󰐊 | session started/resumed, ready | green |
| working | 󰓦 | processing your prompt | yellow |
| idle | 󰏤 | turn finished, awaiting you | grey |
| waiting | 󰂞 | needs your attention (permission/idle prompt) | bold yellow |
| ended | 󰈼 | session closed | grey |
```

with three rows (keep the working/idle/waiting glyph bytes exactly as they appear in the file):

```
| working | 󰓦 | processing your prompt | yellow |
| idle | 󰏤 | turn finished, awaiting you | green |
| waiting | 󰂞 | needs your attention (permission/idle prompt) | bold yellow |
```

Then replace the color note:

```
> The **Color** column is the *picker icon* color. In the **status bar**, the `idle`
> badge is green (a positive "your turn" cue), not grey.
```

with:

```
> The **Color** column is the *picker icon* color, and it matches the **status bar**
> badge backgrounds: `idle` is green (a positive "your turn" cue) and `waiting` is
> yellow in both places.
```

- [ ] **Step 6: Verify no stale references remain**

Run: `grep -nE '"active"|hook active|\| active \||\| ended \||30 minutes|aged off' README.md`
Expected: no matches. (The kept `SessionEnd` line `["hook", "ended"]` is fine — these patterns don't match it.)

- [ ] **Step 7: Commit**

```bash
git add README.md
git commit -m "docs(readme): 3-status model, delete-on-end, no aging"
```

---

## Task 8: Update `CLAUDE.md`

**Files:**
- Modify: `CLAUDE.md` (lifecycle goal L19; status-mapping bullet L67-69)

- [ ] **Step 1: Update the lifecycle goal**

Replace L19:

```
- Capture agent session lifecycle (started / working / idle / waiting / ended) + tmux target.
```

with:

```
- Capture agent session lifecycle (working / idle / waiting; removed on session end) + tmux target.
```

- [ ] **Step 2: Update the status-mapping bullet**

Replace:

```
- **Status mapping:** `SessionStart`→active, `UserPromptSubmit`→working, `Stop`→idle,
  `SessionEnd`→ended, `Notification`→waiting-for-input. Session **name** = first
  `UserPromptSubmit.prompt`; session **path** = `cwd`.
```

with:

```
- **Status mapping:** `UserPromptSubmit`/`PostToolUse`/`ElicitationResult`→working,
  `Stop`→idle, `Notification`→waiting-for-input. `SessionEnd` **deletes** the session
  row (the `ended` hook arg is a remove action, not a status); `SessionStart` is **not
  tracked** — a session first appears when it starts working. Session **name** = first
  `UserPromptSubmit.prompt`; session **path** = `cwd`.
```

- [ ] **Step 3: Commit**

```bash
git add CLAUDE.md
git commit -m "docs(claude): sync status mapping to 3-status + delete-on-end"
```

---

## Task 9: Sync `docs/requirements.md` and `docs/tmux-status.md`

**Files:**
- Modify: `docs/requirements.md` (status list L24; `SessionStart` block L62-64)
- Modify: `docs/tmux-status.md` (status enum L194; aging notes L265-266, L313-318, L368)

- [ ] **Step 1: `requirements.md` — status list**

Replace L24:

```
  - **status** — derived from *which* hook fired (started / working / idle / waiting / ended).
```

with:

```
  - **status** — derived from *which* hook fired (working / idle / waiting); `SessionEnd` removes the record.
```

- [ ] **Step 2: `requirements.md` — remove the `SessionStart` block**

Replace:

```json
    "SessionStart": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "active"] } ] }
    ],
    "UserPromptSubmit": [
```

with:

```json
    "UserPromptSubmit": [
```

- [ ] **Step 3: `tmux-status.md` — status enumeration**

Replace L194's `\`status\` of \`active | working | idle | waiting | ended\` (see` →

```
`status` of `working | idle | waiting` (see
```

- [ ] **Step 4: `tmux-status.md` — the "optionally ignore ended/stale" note**

Replace:

```
> Optionally ignore `ended` and very old `updated_at` rows so a stale "waiting" can't
> get stuck on the bar.
```

with:

```
> `ccs` does no aging — every `waiting`/`idle` row counts until the session is removed
> (`SessionEnd`) or pruned by hand.
```

- [ ] **Step 5: `tmux-status.md` — the idle-badge "aged off" prose**

Replace:

```
   glyph `U+F03E4`) for sessions whose agent finished its turn. Unlike `waiting` (aged
   off after 30 min so a killed agent can't stick it on), **`idle` is never aged off** —
   it's a resting state the user prunes by hand. Order in `status-right`: waiting first,
```

with:

```
   glyph `U+F03E4`) for sessions whose agent finished its turn. Neither `waiting` nor
   `idle` is aged off — both count until the session is removed on `SessionEnd` or
   pruned by hand. Order in `status-right`: waiting first,
```

- [ ] **Step 6: `tmux-status.md` — the stale-row checklist item**

Replace L368:

```
- [ ] Optionally ignore `ended`/stale rows in the count so the badge can't get stuck.
```

with:

```
- [x] No aging: `SessionEnd` removes finished sessions; the count includes all `waiting`/`idle` rows.
```

- [ ] **Step 7: Commit**

```bash
git add docs/requirements.md docs/tmux-status.md
git commit -m "docs: sync status enumeration in requirements + tmux-status"
```

---

## Task 10: Sync `docs/claude-code-hooks.md`

**Files:**
- Modify: `docs/claude-code-hooks.md` (fields table L78; §3 enumeration L107; mapping rows L111, L114; precedence note L127; default-set line L132; throw example L143; flow validate-step L148; example config `SessionStart` block L228-235; smoke test L291)

- [ ] **Step 1: Fields-table `SessionEnd` row (L78)**

Replace the trailing cell `| Maps to "ended" |` on the `SessionEnd` row with `| Triggers session removal |`.

- [ ] **Step 2: §3 status enumeration (L107)**

In the long paragraph at L107, make two substring replacements:

- `\`ccs hook <status>\`, one of \`active\`/\`working\`/\`idle\`/\`waiting\`/\`ended\`)` → `\`ccs hook <status>\`, one of \`working\`/\`idle\`/\`waiting\`, or \`ended\` to delete the session)`
- `the concrete arg thrown is the matching one of the five statuses` → `the concrete arg thrown is the matching status`

- [ ] **Step 3: `SessionStart` mapping row (L111)**

Replace the row with:

```
| `SessionStart` | Session begins / resumes / after `/clear` / after compaction | *(not tracked — `ccs` starts tracking on the first `working` event)* | — |
```

- [ ] **Step 4: `SessionEnd` mapping row (L114)**

Replace the row with:

```
| `SessionEnd` | Session terminates | **deletes the session row** (`ended` arg = remove action) | `reason` (`clear`/`logout`/`prompt_input_exit`/`other`/…) |
```

- [ ] **Step 5: Precedence note (L127)**

Replace:

```
- `ended` (from `SessionEnd`) is terminal and overrides everything.
```

with:

```
- `SessionEnd` deletes the session row (the `ended` arg is a remove action, not a stored status).
```

- [ ] **Step 6: Default-set line (L132)**

Replace the bolded set `**\`SessionStart\` + \`UserPromptSubmit\` + \`Stop\` + \`SessionEnd\` + \`Notification\` + \`PostToolUse\` + \`ElicitationResult\`.**` with:

```
**`UserPromptSubmit` + `Stop` + `SessionEnd` + `Notification` + `PostToolUse` + `ElicitationResult`.**
```

- [ ] **Step 7: Throw example (L143) and validate step (L148)**

Replace L143:

```sh
ccs hook active      # mapped from SessionStart; JSON arrives on stdin; tmux from $TMUX_PANE
```

with:

```sh
ccs hook working     # mapped from UserPromptSubmit; JSON arrives on stdin; tmux from $TMUX_PANE
```

Replace L148:

```
1. Validate the status arg (`active`/`working`/`idle`/`waiting`/`ended`); an unknown value is a silent no-op.
```

with:

```
1. Validate the status arg (`working`/`idle`/`waiting`, or `ended` to delete); an unknown value is a silent no-op.
```

- [ ] **Step 8: Example config `SessionStart` block (L228-235)**

Replace:

```json
    "SessionStart": [
      {
        "matcher": "",
        "hooks": [
          { "type": "command", "command": "ccs", "args": ["hook", "active"] }
        ]
      }
    ],
    "UserPromptSubmit": [
```

with:

```json
    "UserPromptSubmit": [
```

- [ ] **Step 9: Smoke test (L291)**

Replace:

```sh
  echo '{"session_id":"t1","cwd":"'$PWD'","source":"startup"}' | ccs hook active
```

with:

```sh
  echo '{"session_id":"t1","cwd":"'$PWD'","prompt":"hello"}' | ccs hook working
```

- [ ] **Step 10: Verify and commit**

Run: `grep -nE 'hook active|→active|\(started\)|five statuses|is terminal' docs/claude-code-hooks.md`
Expected: no matches.

```bash
git add docs/claude-code-hooks.md
git commit -m "docs(hooks): sync status mapping to 3-status + delete-on-end"
```

---

## Task 11: Final verification

**Files:** none (verification only).

- [ ] **Step 1: Full test suite**

Run: `CGO_ENABLED=1 go test ./...`
Expected: every package `ok`.

- [ ] **Step 2: Vet + format check**

Run: `CGO_ENABLED=1 go vet ./... && gofmt -l .`
Expected: no output from either (vet clean; `gofmt -l` lists no files). If `gofmt -l` prints a file, run `gofmt -w <file>` and re-commit it.

- [ ] **Step 3: Build the binary**

Run: `CGO_ENABLED=1 go build -o ccs .`
Expected: succeeds; produces `./ccs`.

- [ ] **Step 4: Manual smoke (optional but recommended)**

This repo's shell is `fish`; the snippet below is fish syntax (note `set -x`, not `export`, and no `<<<` here-strings):

```fish
set -x XDG_DATA_HOME (mktemp -d)
echo '{"session_id":"s1","cwd":"'"$PWD"'","prompt":"hello"}' | ./ccs hook working
echo '{"session_id":"s2","notification_type":"permission_prompt"}' | ./ccs hook waiting
./ccs list --format json     # expect s2 (waiting) listed before s1 (working)
echo '{"session_id":"s1"}' | ./ccs hook ended
./ccs list --format json     # expect s1 gone, only s2 remains
```

Expected: waiting `s2` sorts first; after `ended`, `s1` is removed from the listing.

- [ ] **Step 5: Confirm clean tree**

Run: `git status`
Expected: clean (all changes committed across Tasks 1-10). Do **not** push — leave the branch local unless the user asks.

---

## Notes for the implementer

- **CGO is mandatory.** Every `go build`/`go test` needs `CGO_ENABLED=1` and a C toolchain; the first build is slow (links the bundled DuckDB lib) and then caches.
- **Do the tasks in order.** The `Active`/`Ended` constant removal (Task 6) only compiles after Tasks 3 and 5 remove the last code references.
- **Don't re-introduce `active`/`ended` as statuses.** `ended` survives only as the `SessionEnd` hook *arg* that triggers a delete.
- **Commits:** conventional-commit style as shown; no Claude co-authoring trailer; never `git push` unless asked.
