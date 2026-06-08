package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"ccs/internal/paths"
	"ccs/internal/session"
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
	st.Upsert(context.Background(), session.Session{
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
	format, noColor := ParseListFlags([]string{"--format", "json", "--no-color"})
	if format != "json" || !noColor {
		t.Fatalf("got format=%q noColor=%v", format, noColor)
	}
	f2, nc2 := ParseListFlags(nil)
	if f2 != "fzf" || nc2 {
		t.Fatalf("defaults wrong: format=%q noColor=%v", f2, nc2)
	}
	f3, _ := ParseListFlags([]string{"--format=json"})
	if f3 != "json" {
		t.Fatalf("--format=json not parsed: %q", f3)
	}
}

func TestJumpEmptyTargetErrors(t *testing.T) {
	if err := Jump(""); err == nil {
		t.Fatal("expected error for empty jump target")
	}
}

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
	statusBar(&buf, []session.Session{{SessionID: "x", Status: session.Working, UpdatedAt: now}}, now)
	if strings.TrimSpace(buf.String()) != "" {
		t.Fatalf("statusBar with nothing to show = %q, want empty", buf.String())
	}
}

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
