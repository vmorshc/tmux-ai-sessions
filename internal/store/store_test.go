package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"ccs/internal/session"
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

func TestUpsertInsertThenUpdatePreservesStartedAt(t *testing.T) {
	st, err := Open(tempDBPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	t0 := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	t1 := t0.Add(2 * time.Minute)

	first := sampleSession("s1", t0) // status working, name "demo s1"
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

func ids(ss []session.Session) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.SessionID
	}
	return out
}

// A row with genuine SQL NULLs in nullable columns (e.g. from external tooling or
// a partial insert) must not break List/Get; selectCols COALESCEs them to "".
func TestListAndGetTolerateNullColumns(t *testing.T) {
	st, err := Open(tempDBPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	// Partial insert: only the NOT NULL columns are supplied, so name, cwd,
	// tmux_*, source, model, notification_type, transcript_path, started_at are NULL.
	_, err = st.db.ExecContext(ctx, `INSERT INTO sessions (session_id, agent, status, in_tmux, updated_at)
		VALUES ('n1', 'claude-code', 'idle', false, ?)`, time.Now().UTC())
	if err != nil {
		t.Fatalf("insert with NULLs failed: %v", err)
	}

	got, err := st.List(ctx)
	if err != nil {
		t.Fatalf("List over NULL columns failed: %v", err)
	}
	if len(got) != 1 || got[0].Name != "" || got[0].TmuxPaneID != "" || got[0].Cwd != "" {
		t.Fatalf("expected NULLs coalesced to empty strings, got %+v", got)
	}
	if got[0].StartedAt.IsZero() {
		t.Errorf("started_at should fall back to updated_at, got zero time")
	}

	one, err := st.Get(ctx, "n1")
	if err != nil {
		t.Fatalf("Get over NULL columns failed: %v", err)
	}
	if one.Source != "" || one.Model != "" {
		t.Errorf("expected empty source/model, got %q / %q", one.Source, one.Model)
	}
}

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

func TestStatusCounts(t *testing.T) {
	st, _ := Open(tempDBPath(t))
	defer st.Close()
	ctx := context.Background()
	t0 := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)

	mk := func(id, status, pane string) session.Session {
		s := sampleSession(id, t0)
		s.Status = session.Status(status)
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
