package store

import "time"

// Session is one tracked agent coding session. The JSON tags define the exact
// `ccs list --format json` contract (snake_case keys; time.Time marshals to
// RFC3339; empty strings for unset fields).
type Session struct {
	SessionID        string    `json:"session_id"`
	Agent            string    `json:"agent"`
	Name             string    `json:"name"`
	Status           string    `json:"status"`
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
