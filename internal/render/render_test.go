package render

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"ccs/internal/session"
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
		home:               "~",
		home + "/proj/api": "~/proj/api",
		"/etc/hosts":       "/etc/hosts",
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

func TestIconNonTmuxIsDimmed(t *testing.T) {
	got := Icon("idle", false, true) // not in tmux -> dim grey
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
	s := session.Session{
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
	s := session.Session{SessionID: "x", Status: "idle", InTmux: false, UpdatedAt: now}
	fields := strings.Split(FZFLine(s, now, false), "\t")
	if strings.TrimSpace(fields[3]) != "-" {
		t.Fatalf("non-tmux field 4 = %q, want -", fields[3])
	}
}

func TestJSONContract(t *testing.T) {
	started := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	s := session.Session{
		SessionID: "abc123", Agent: "claude-code", Name: "demo",
		Status: "working", Cwd: "/tmp", InTmux: true,
		StartedAt: started, UpdatedAt: started.Add(time.Minute),
	}
	b, err := JSON([]session.Session{s})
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
