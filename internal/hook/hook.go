// Package hook ingests a thrown ccs status on stdin's session payload and records it.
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

// removeKeyword is the hook arg that deletes a session instead of recording a
// status. It is the Claude-Code adapter mapping for SessionEnd (kept as "ended"
// so existing settings.json needs no edit on that line) — a hook-boundary detail,
// like the idle_prompt refinement below.
const removeKeyword = "ended"

// Run is the public hook entrypoint: it reads os.Stdin and uses the default DB path.
func Run(statusArg string) error {
	dbPath, err := paths.DBPath()
	if err != nil {
		return err
	}
	return run(statusArg, os.Stdin, dbPath, time.Now().UTC())
}

// run is the testable core: explicit status arg, stdin, db path, and clock.
func run(statusArg string, stdin io.Reader, dbPath string, now time.Time) error {
	remove := statusArg == removeKeyword
	status, ok := session.ParseStatus(statusArg)
	if !remove && !ok {
		return nil // unknown status: silent no-op (still exit 0)
	}
	b, _ := io.ReadAll(stdin)
	var p session.Payload
	_ = json.Unmarshal(b, &p) // tolerate partial/empty/garbage stdin
	if p.SessionID == "" {
		return nil // nothing to key on
	}

	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	if remove {
		if err := st.Remove(context.Background(), p.SessionID); err != nil {
			return err
		}
		tmux.RefreshStatus() // badge clears promptly
		return nil
	}

	// CC-adapter refinement (the ONE Claude-specific literal, confined to the hook
	// boundary): a "waiting" Notification whose notification_type is idle_prompt means
	// "Claude is idle, type your next prompt" — not attention-needed — so demote to idle.
	if status == session.Waiting && p.NotificationType == "idle_prompt" {
		status = session.Idle
	}

	var loc *tmux.Loc
	if paneID := tmux.CurrentPaneID(); paneID != "" {
		if l, err := tmux.Locate(paneID); err == nil {
			loc = &l
		}
	}

	s := session.Build(status, p, loc, now)
	if err := st.Upsert(context.Background(), s); err != nil {
		return err
	}
	tmux.RefreshStatus() // best-effort status-line nudge
	return nil
}
