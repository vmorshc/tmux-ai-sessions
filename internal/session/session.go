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
// fields stay zero. Agent defaults to claude-code when omitted for backward
// compatibility with existing Claude Code hook configs. NotificationType is read
// so the hook adapter can refine an idle_prompt waiting event to idle (see hook.run).
type Payload struct {
	SessionID        string `json:"session_id"`
	Agent            string `json:"agent"`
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

func agentCandidate(p Payload) string {
	if p.Agent != "" {
		return p.Agent
	}
	return "claude-code"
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
// location. loc == nil -> non-tmux (InTmux=false, tmux_* empty). agent comes from
// the payload, defaulting to "claude-code" when omitted (sticky on first insert in
// the store).
func Build(status Status, p Payload, loc *tmux.Loc, now time.Time) Session {
	s := Session{
		SessionID:        p.SessionID,
		Agent:            agentCandidate(p),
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
