// Command ccs tracks Claude Code sessions and jumps the tmux client between them.
package main

import (
	"fmt"
	"os"

	"ccs/internal/cli"
	"ccs/internal/hook"
)

// version is the ccs build version, set at release time via
// -ldflags "-X main.version=<tag>". Defaults to "dev" for local builds.
var version = "dev"

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		// Bare `ccs` defaults to the fzf-format listing.
		if err := cli.List("fzf", false, os.Stdout); err != nil {
			fail(err)
		}
		return
	}

	switch args[0] {
	case "hook":
		dispatchHook(arg(args, 1))
	case "list":
		format, noColor := cli.ParseListFlags(args[1:])
		if err := cli.List(format, noColor, os.Stdout); err != nil {
			fail(err)
		}
	case "jump":
		if err := cli.Jump(arg(args, 1)); err != nil {
			fail(err)
		}
	case "show":
		if err := cli.Show(arg(args, 1), os.Stdout); err != nil {
			fail(err)
		}
	case "rm":
		if err := cli.Rm(arg(args, 1)); err != nil {
			fail(err)
		}
	case "pick":
		if err := cli.Pick(); err != nil {
			fail(err)
		}
	case "status-bar":
		_ = cli.StatusBar(os.Stdout)
	case "version", "--version", "-v":
		fmt.Printf("ccs %s\n", version)
	default:
		fmt.Fprintf(os.Stderr, "ccs: unknown command %q\n", args[0])
		os.Exit(1)
	}
}

// dispatchHook runs a hook and ALWAYS exits 0, even on panic or error, so it can
// never disrupt the agent. The first arg is a ccs status (e.g. "working"). stdout
// stays silent.
func dispatchHook(statusArg string) {
	defer func() {
		_ = recover()
		os.Exit(0)
	}()
	if err := hook.Run(statusArg); err != nil && os.Getenv("CCS_DEBUG") != "" {
		fmt.Fprintln(os.Stderr, "ccs hook error:", err)
	}
	os.Exit(0)
}

func arg(args []string, i int) string {
	if i < len(args) {
		return args[i]
	}
	return ""
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "ccs:", err)
	os.Exit(1)
}
