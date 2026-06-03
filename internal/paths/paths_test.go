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
