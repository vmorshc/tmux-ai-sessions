// Package hook ingests Claude Code lifecycle events and records sessions.
package hook

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"time"

	"ccs/internal/paths"
	"ccs/internal/session"
	"ccs/internal/store"
	"ccs/internal/tmux"
)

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

// Run is the public hook entrypoint: it reads os.Stdin and uses the default DB path.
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
	var p session.Payload
	_ = json.Unmarshal(b, &p) // tolerate partial/empty/garbage stdin
	if p.SessionID == "" {
		return nil // nothing to key on
	}

	var loc *tmux.Loc
	if paneID := tmux.CurrentPaneID(); paneID != "" {
		if l, err := tmux.Locate(paneID); err == nil {
			loc = &l
		}
	}

	s := session.Build(session.Status(status), p, loc, now)
	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	return st.Upsert(context.Background(), s)
}
