// Package tmux wraps the tmux CLI: detect the calling pane, jump a client to a
// stored pane, probe liveness, and capture pane content. All exec calls go
// through the run/runForeground seams so logic is unit-testable.
package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// run executes a non-interactive tmux command and returns its stdout.
var run = func(args ...string) ([]byte, error) {
	return exec.Command("tmux", args...).Output()
}

// runForeground runs an interactive tmux command attached to the terminal.
var runForeground = func(args ...string) error {
	cmd := exec.Command("tmux", args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// InsideTmux reports whether this process runs inside a tmux pane.
func InsideTmux() bool { return os.Getenv("TMUX") != "" }

// CurrentPaneID returns the stable pane id of the calling pane, or "".
func CurrentPaneID() string { return os.Getenv("TMUX_PANE") }

// Loc holds the tmux coordinates of a pane. PanePath is captured only as a
// debug cross-check against cwd and is not persisted.
type Loc struct {
	SessionID, SessionName            string
	WindowID, WindowIndex, WindowName string
	PaneID, PaneIndex                 string
	PanePath                          string
}

const fmtSpec = "#{session_id}\t#{session_name}\t#{window_id}\t" +
	"#{window_index}\t#{window_name}\t#{pane_id}\t#{pane_index}\t#{pane_current_path}"

// Locate resolves the coordinates of paneID in one tmux call.
func Locate(paneID string) (Loc, error) {
	out, err := run("display-message", "-p", "-t", paneID, "-F", fmtSpec)
	if err != nil {
		return Loc{}, err
	}
	f := strings.SplitN(strings.TrimRight(string(out), "\n"), "\t", 8)
	if len(f) < 8 {
		return Loc{}, fmt.Errorf("unexpected tmux output: %q", out)
	}
	return Loc{
		SessionID: f[0], SessionName: f[1],
		WindowID: f[2], WindowIndex: f[3], WindowName: f[4],
		PaneID: f[5], PaneIndex: f[6], PanePath: f[7],
	}, nil
}

// PaneAlive reports whether paneID still exists on the server.
func PaneAlive(paneID string) bool {
	out, err := run("list-panes", "-a", "-F", "#{pane_id}")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == paneID {
			return true
		}
	}
	return false
}

// Jump moves the caller's tmux context to paneID. It accepts exactly one pane
// id (%N) and resolves the containing session/window itself.
func Jump(paneID string) error {
	if !PaneAlive(paneID) {
		return fmt.Errorf("target pane %s no longer exists", paneID)
	}
	if InsideTmux() {
		_, err := run("switch-client", "-t", paneID)
		return err
	}
	// Outside tmux: select the window+pane server-side, then attach.
	if _, err := run("select-window", "-t", paneID); err != nil {
		return err
	}
	if _, err := run("select-pane", "-t", paneID); err != nil {
		return err
	}
	return runForeground("attach-session", "-t", paneID)
}

// CaptureVisible returns the currently visible content of paneID with color escapes
// (-e), from the live screen only (no scrollback, so nothing to scroll). Trailing
// blank rows are included verbatim; the caller trims and tails them.
func CaptureVisible(paneID string) (string, error) {
	out, err := run("capture-pane", "-p", "-e", "-t", paneID)
	return string(out), err
}

// RefreshStatus best-effort nudges the current client's status line. In-tmux only;
// errors ignored (refresh-client -S exits 1 when detached, which is harmless). Only
// the current client updates; other clients on the same session catch up on the next
// status-interval tick.
func RefreshStatus() {
	if !InsideTmux() {
		return
	}
	_, _ = run("refresh-client", "-S")
}
