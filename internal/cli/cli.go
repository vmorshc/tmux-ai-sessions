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
	"time"

	"ccs/internal/paths"
	"ccs/internal/render"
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
		if out, err := tmux.Capture(s.TmuxPaneID, 200); err == nil {
			fmt.Fprint(w, out)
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

const fzfHeader = "  ST  SESSION                PATH                          TMUX          AGE"

// Pick runs the self-contained fzf picker (preview + keybinds + jump on enter).
func Pick() error {
	if _, err := exec.LookPath("fzf"); err != nil {
		return fmt.Errorf("fzf not found on PATH; install it from https://github.com/junegunn/fzf")
	}
	self, err := os.Executable()
	if err != nil || self == "" {
		self = "ccs"
	}
	script := fmt.Sprintf(
		`%[1]s list --format fzf | fzf `+
			`--delimiter='\t' --with-nth=1,2,3,4,5 --nth=2,3,4 --ansi `+
			`--layout=reverse --no-sort --prompt='ccs> ' `+
			`--header=%[2]q `+
			`--preview '%[1]s show {7}' --preview-window='right,55%%,border-left,wrap' `+
			`--bind 'ctrl-x:execute-silent(%[1]s rm {7})+reload(%[1]s list --format fzf)' `+
			`--bind 'ctrl-r:reload(%[1]s list --format fzf)' `+
			`--bind 'enter:become(%[1]s jump {6})'`,
		self, fzfHeader)
	cmd := exec.Command("sh", "-c", script)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
