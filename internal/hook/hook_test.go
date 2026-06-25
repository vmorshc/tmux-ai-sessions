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

func TestRunRecordsAgentFromPayload(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	path := openSeededDB(t)
	now := time.Date(2026, 6, 14, 10, 5, 0, 0, time.UTC)
	in := strings.NewReader(`{"session_id":"pi1","agent":"pi","cwd":"/tmp/pi","prompt":"track pi"}`)

	if err := run("working", in, path, now); err != nil {
		t.Fatalf("run() error: %v", err)
	}

	st, _ := store.OpenReadOnly(path)
	defer st.Close()
	got, err := st.Get(context.Background(), "pi1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Agent != "pi" {
		t.Fatalf("agent = %q, want pi", got.Agent)
	}
	if got.Status != "working" || got.Name != "track pi" || got.Cwd != "/tmp/pi" {
		t.Fatalf("unexpected stored session: %+v", got)
	}
}

func TestRunEndedOnAbsentSessionIsNoOp(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	path := openSeededDB(t)
	now := time.Now().UTC()

	// A real session that must survive an unrelated SessionEnd.
	if err := run("working", strings.NewReader(`{"session_id":"survivor","prompt":"hi"}`), path, now); err != nil {
		t.Fatal(err)
	}
	// Ending a session that was never tracked must be a clean no-op.
	if err := run("ended", strings.NewReader(`{"session_id":"ghost"}`), path, now); err != nil {
		t.Fatalf("run(ended) on absent session errored: %v", err)
	}

	st, _ := store.OpenReadOnly(path)
	defer st.Close()
	got, _ := st.List(context.Background())
	if len(got) != 1 || got[0].SessionID != "survivor" {
		t.Fatalf("List has %d rows, want exactly [survivor] (ghost removal must not touch other rows)", len(got))
	}
}
