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
