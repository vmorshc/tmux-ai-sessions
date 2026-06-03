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
