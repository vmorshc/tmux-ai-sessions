package tmux

import (
	"fmt"
	"reflect"
	"testing"
)

// fakeRun installs a fake tmux runner that records calls and returns canned
// output keyed by the tmux subcommand (args[0]). Returns a restore func and a
// pointer to the recorded calls.
func fakeRun(responses map[string]string) (restore func(), calls *[][]string) {
	var recorded [][]string
	origRun := run
	run = func(args ...string) ([]byte, error) {
		recorded = append(recorded, args)
		if out, ok := responses[args[0]]; ok {
			return []byte(out), nil
		}
		return nil, fmt.Errorf("fakeRun: no response for %v", args)
	}
	return func() { run = origRun }, &recorded
}

func TestLocateParsesEightFields(t *testing.T) {
	restore, _ := fakeRun(map[string]string{
		"display-message": "$0\twork\t@1\t1\tclaude\t%3\t0\t/tmp/proj\n",
	})
	defer restore()

	loc, err := Locate("%3")
	if err != nil {
		t.Fatal(err)
	}
	want := Loc{
		SessionID: "$0", SessionName: "work",
		WindowID: "@1", WindowIndex: "1", WindowName: "claude",
		PaneID: "%3", PaneIndex: "0", PanePath: "/tmp/proj",
	}
	if loc != want {
		t.Fatalf("Locate() = %+v, want %+v", loc, want)
	}
}

func TestLocateRejectsShortOutput(t *testing.T) {
	restore, _ := fakeRun(map[string]string{"display-message": "$0\twork\n"})
	defer restore()
	if _, err := Locate("%3"); err == nil {
		t.Fatal("expected error on short tmux output")
	}
}

func TestPaneAliveMembership(t *testing.T) {
	restore, _ := fakeRun(map[string]string{"list-panes": "%1\n%3\n%7\n"})
	defer restore()
	if !PaneAlive("%3") {
		t.Error("PaneAlive(%3) = false, want true")
	}
	if PaneAlive("%9") {
		t.Error("PaneAlive(%9) = true, want false")
	}
}

func TestJumpInsideTmuxUsesSwitchClient(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-501/default,1,0")
	restore, calls := fakeRun(map[string]string{
		"list-panes":    "%3\n",
		"switch-client": "",
	})
	defer restore()

	if err := Jump("%3"); err != nil {
		t.Fatal(err)
	}
	want := []string{"switch-client", "-t", "%3"}
	found := false
	for _, c := range *calls {
		if reflect.DeepEqual(c, want) {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a switch-client call, got %v", *calls)
	}
}

func TestJumpFailsWhenPaneDead(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-501/default,1,0")
	restore, _ := fakeRun(map[string]string{"list-panes": "%1\n%2\n"})
	defer restore()
	if err := Jump("%3"); err == nil {
		t.Fatal("expected error jumping to a dead pane")
	}
}

func TestCaptureVisibleBuildsArgs(t *testing.T) {
	restore, calls := fakeRun(map[string]string{"capture-pane": "hello\nworld\n"})
	defer restore()

	out, err := CaptureVisible("%3")
	if err != nil {
		t.Fatal(err)
	}
	if out != "hello\nworld\n" {
		t.Fatalf("CaptureVisible output = %q", out)
	}
	want := []string{"capture-pane", "-p", "-e", "-t", "%3"}
	if !reflect.DeepEqual((*calls)[0], want) {
		t.Fatalf("capture args = %v, want %v", (*calls)[0], want)
	}
}

func TestRefreshStatusInsideTmux(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-501/default,1,0")
	restore, calls := fakeRun(map[string]string{"refresh-client": ""})
	defer restore()
	RefreshStatus()
	want := []string{"refresh-client", "-S"}
	if len(*calls) != 1 || !reflect.DeepEqual((*calls)[0], want) {
		t.Fatalf("RefreshStatus calls = %v, want exactly one %v", *calls, want)
	}
}

func TestRefreshStatusOutsideTmuxNoOp(t *testing.T) {
	t.Setenv("TMUX", "")
	restore, calls := fakeRun(map[string]string{})
	defer restore()
	RefreshStatus()
	if len(*calls) != 0 {
		t.Fatalf("RefreshStatus outside tmux made calls: %v", *calls)
	}
}
