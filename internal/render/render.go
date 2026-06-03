// Package render formats sessions for the fzf picker and JSON output.
package render

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"ccs/internal/store"
)

// Nerd Font status glyphs (verified against glyphnames.json v3.4.0).
const (
	glyphActive  = "\U000F040A" // nf-md-play
	glyphWorking = "\U000F04E6" // nf-md-sync
	glyphIdle    = "\U000F03E4" // nf-md-pause
	glyphWaiting = "\U000F009E" // nf-md-bell_ring
	glyphEnded   = "\U000F023C" // nf-md-flag_checkered
)

const (
	ansiReset      = "\x1b[0m"
	ansiGreen      = "\x1b[32m"
	ansiYellow     = "\x1b[33m"
	ansiBoldYellow = "\x1b[1;33m"
	ansiDim        = "\x1b[90m"
)

var sanitizer = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ")

// Sanitize removes tabs/newlines so a value is safe in a tab-delimited line.
func Sanitize(s string) string { return sanitizer.Replace(s) }

// AbbrevPath replaces the home-dir prefix with "~".
func AbbrevPath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + p[len(home):]
	}
	return p
}

// RelTime renders now-t as a single largest unit (floored). Future clamps to 0s.
func RelTime(now, t time.Time) string {
	d := now.Sub(t)
	if d < 0 {
		return "0s"
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	default:
		return fmt.Sprintf("%dw", int(d.Hours()/(24*7)))
	}
}

func glyphFor(status string) string {
	switch status {
	case "active":
		return glyphActive
	case "working":
		return glyphWorking
	case "idle":
		return glyphIdle
	case "waiting":
		return glyphWaiting
	case "ended":
		return glyphEnded
	default:
		return glyphIdle
	}
}

func colorFor(status string) string {
	switch status {
	case "active":
		return ansiGreen
	case "working":
		return ansiYellow
	case "waiting":
		return ansiBoldYellow
	default: // idle, ended, unknown
		return ansiDim
	}
}

// Icon returns field-1 content: "<glyph> " (glyph + trailing space). When color
// is true the glyph is ANSI-wrapped; non-tmux sessions are forced dim grey.
func Icon(status string, inTmux, color bool) string {
	g := glyphFor(status)
	if !color {
		return g + " "
	}
	c := colorFor(status)
	if !inTmux {
		c = ansiDim
	}
	return c + g + " " + ansiReset
}

// ColorEnabled reports whether ANSI should be emitted (honors NO_COLOR + flag).
func ColorEnabled(noColorFlag bool) bool {
	if noColorFlag {
		return false
	}
	return os.Getenv("NO_COLOR") == ""
}

func padRight(s string, n int) string {
	w := utf8.RuneCountInString(s)
	if w >= n {
		return s
	}
	return s + strings.Repeat(" ", n-w)
}

// FZFLine emits the 7-field tab-separated picker line for a session.
// Fields: icon, name, path, tmux(session:window), age, pane_id, session_id.
// Fields 6-7 are always present (fzf --with-nth hides them from display).
func FZFLine(s store.Session, now time.Time, color bool) string {
	tmuxLabel := "-"
	if s.InTmux {
		tmuxLabel = Sanitize(s.TmuxSessionName + ":" + s.TmuxWindowIndex)
	}
	fields := []string{
		Icon(s.Status, s.InTmux, color),
		padRight(Sanitize(s.Name), 22),
		padRight(Sanitize(AbbrevPath(s.Cwd)), 28),
		padRight(tmuxLabel, 12),
		RelTime(now, s.UpdatedAt),
		s.TmuxPaneID,
		s.SessionID,
	}
	return strings.Join(fields, "\t")
}

// JSON marshals sessions as the documented array contract.
func JSON(sessions []store.Session) ([]byte, error) {
	if sessions == nil {
		sessions = []store.Session{}
	}
	return json.MarshalIndent(sessions, "", "  ")
}
