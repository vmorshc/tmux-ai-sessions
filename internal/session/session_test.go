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
	s := Build(Working, Payload{SessionID: "s", Prompt: "the prompt", SessionTitle: "the title"}, nil, now)
	if s.Name != "the prompt" {
		t.Errorf("name = %q, want 'the prompt' (prompt beats title)", s.Name)
	}
	s = Build(Working, Payload{SessionID: "s", SessionTitle: "the title"}, nil, now)
	if s.Name != "the title" {
		t.Errorf("name = %q, want 'the title' (fallback to title)", s.Name)
	}
	s = Build(Working, Payload{SessionID: "s"}, nil, now)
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
	s := Build(Working, Payload{SessionID: "s"}, loc, time.Now())
	if !s.InTmux || s.TmuxPaneID != "%3" || s.TmuxSessionName != "work" || s.TmuxWindowIndex != "1" {
		t.Errorf("tmux fields not mapped from loc: %+v", s)
	}
}

func TestBuildUsesPayloadAgent(t *testing.T) {
	now := time.Date(2026, 6, 14, 10, 0, 0, 0, time.UTC)
	s := Build(Working, Payload{SessionID: "pi-session", Agent: "pi", Cwd: "/tmp/p", Prompt: "build pi support"}, nil, now)
	if s.Agent != "pi" {
		t.Fatalf("agent = %q, want pi", s.Agent)
	}
	if s.SessionID != "pi-session" || s.Name != "build pi support" || s.Status != Working {
		t.Fatalf("unexpected session fields: %+v", s)
	}
}
