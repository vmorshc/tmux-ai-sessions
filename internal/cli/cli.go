// Package cli implements the ccs subcommand handlers.
package cli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"ccs/internal/paths"
	"ccs/internal/render"
	"ccs/internal/session"
	"ccs/internal/store"
	"ccs/internal/tmux"
)

// ParseListFlags reads `--format fzf|json` (and `--format=json`) plus `--no-color`.
func ParseListFlags(args []string) (format string, noColor bool) {
	format = "fzf"
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--no-color":
			noColor = true
		case a == "--format" && i+1 < len(args):
			format = args[i+1]
			i++
		case len(a) > 9 && a[:9] == "--format=":
			format = a[9:]
		}
	}
	return format, noColor
}

// List prints all sessions as fzf text (default) or JSON.
func List(format string, noColor bool, w io.Writer) error {
	dbPath, err := paths.DBPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		if format == "json" {
			fmt.Fprintln(w, "[]")
		}
		return nil
	}
	st, err := store.OpenReadOnly(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	sessions, err := st.List(context.Background())
	if err != nil {
		return err
	}
	if format == "json" {
		b, err := render.JSON(sessions)
		if err != nil {
			return err
		}
		fmt.Fprintln(w, string(b))
		return nil
	}
	color := render.ColorEnabled(noColor)
	now := time.Now()
	for _, s := range sessions {
		fmt.Fprintln(w, render.FZFLine(s, now, color))
	}
	return nil
}

// Jump switches the tmux client into the given pane id (%N).
func Jump(target string) error {
	if target == "" {
		return fmt.Errorf("usage: ccs jump <%%paneid>")
	}
	return tmux.Jump(target)
}

const (
	previewHeaderLines = 4  // Show prints: name, cwd, status/age, blank
	previewDefaultBody = 20 // body lines when not run under fzf
)

// previewBody is how many capture lines the preview should show: the preview content
// height (FZF_PREVIEW_LINES already excludes the border) minus the header, or a
// 20-line default outside fzf. Always >= 1.
func previewBody() int {
	body := previewDefaultBody
	if v, err := strconv.Atoi(os.Getenv("FZF_PREVIEW_LINES")); err == nil && v > 0 {
		body = v - previewHeaderLines
	}
	if body < 1 {
		body = 1
	}
	return body
}

// lastLines drops trailing blank/whitespace-only lines, then returns the last n
// lines with a trailing newline. capture-pane emits the pane's bottom blank rows and
// won't trim them, so we do. Returns "" when nothing is left.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// Show renders a preview for one session (used by fzf --preview).
func Show(id string, w io.Writer) error {
	if id == "" {
		return fmt.Errorf("usage: ccs show <session_id>")
	}
	dbPath, err := paths.DBPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(w, "(session no longer tracked)")
		return nil
	}
	st, err := store.OpenReadOnly(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	s, err := st.Get(context.Background(), id)
	if errors.Is(err, sql.ErrNoRows) {
		// The row was removed (e.g. ctrl-x in the picker re-fires the preview).
		fmt.Fprintln(w, "(session no longer tracked)")
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "%s\n%s\nstatus: %s    age: %s\n\n",
		s.Name, s.Cwd, s.Status, render.RelTime(time.Now(), s.UpdatedAt))
	if s.InTmux && tmux.PaneAlive(s.TmuxPaneID) {
		if out, err := tmux.CaptureVisible(s.TmuxPaneID); err == nil {
			fmt.Fprint(w, lastLines(out, previewBody()))
			return nil
		}
	}
	fmt.Fprintln(w, "(pane unavailable)")
	return nil
}

// Rm removes a session from the registry (does not kill the pane/agent).
func Rm(id string) error {
	if id == "" {
		return fmt.Errorf("usage: ccs rm <session_id>")
	}
	dbPath, err := paths.DBPath()
	if err != nil {
		return err
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	return st.Remove(context.Background(), id)
}

// pickScript builds the fzf picker pipeline. self is the ccs binary path. Visual
// order top->bottom: preview (65%) / 'ccs>' prompt / session list. No header — the
// colored status glyph is self-evident and `ccs show` describes the row.
func pickScript(self string) string {
	return fmt.Sprintf(
		`%[1]s list --format fzf | fzf `+
			`--delimiter='\t' --with-nth=1,2,3,4,5 --nth=2,3,4 --ansi `+
			`--layout=reverse --no-sort --prompt='ccs> ' `+
			`--preview '%[1]s show {7}' --preview-window='up,65%%,border-bottom' `+
			`--bind 'resize:refresh-preview' `+
			`--bind 'ctrl-d:execute-silent(%[1]s rm {7})+reload(%[1]s list --format fzf)' `+
			`--bind 'ctrl-r:reload(%[1]s list --format fzf)' `+
			`--bind 'enter:become(%[1]s jump {6})'`,
		self)
}

// Pick runs the self-contained fzf picker (preview + keybinds + jump on enter).
func Pick() error {
	if _, err := exec.LookPath("fzf"); err != nil {
		return fmt.Errorf("fzf not found on PATH; install it from https://github.com/junegunn/fzf")
	}
	self, err := os.Executable()
	if err != nil || self == "" {
		self = "ccs"
	}
	cmd := exec.Command("sh", "-c", pickScript(self))
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

const waitingStale = 30 * time.Minute

// StatusBar prints a tmux status fragment: a bell badge when sessions wait, else an
// empty line. It NEVER returns an error — any failure (missing DB, a writer holding
// the lock, a read error) prints an empty line so the status bar never breaks.
func StatusBar(w io.Writer) error {
	dbPath, err := paths.DBPath()
	if err != nil {
		fmt.Fprintln(w)
		return nil
	}
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(w)
		return nil
	}
	st, err := store.OpenReadOnly(dbPath)
	if err != nil {
		fmt.Fprintln(w)
		return nil
	}
	defer st.Close()
	sessions, err := st.List(context.Background())
	if err != nil {
		fmt.Fprintln(w)
		return nil
	}
	statusBar(w, sessions, time.Now())
	return nil
}

// statusBar is the testable core. It counts waiting sessions within the freshness
// window (a killed agent with no SessionEnd would otherwise raise the alert forever)
// and idle sessions with NO window (idle is a resting state the user prunes by hand).
// Output: the waiting badge then the idle badge, joined; an empty line when neither.
func statusBar(w io.Writer, sessions []session.Session, now time.Time) {
	waiting, idle := 0, 0
	cutoff := now.Add(-waitingStale)
	for _, s := range sessions {
		switch s.Status {
		case session.Waiting:
			if s.UpdatedAt.After(cutoff) {
				waiting++
			}
		case session.Idle:
			idle++ // no aging by design — stale idle rows are pruned manually
		}
	}
	fmt.Fprintln(w, render.StatusBadges(render.WaitingBadge(waiting), render.IdleBadge(idle)))
}
