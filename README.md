# ccs — Claude Code Sessions

[![Latest release](https://img.shields.io/github/v/release/vmorshc/tmux-ai-sessions?sort=semver)](https://github.com/vmorshc/tmux-ai-sessions/releases/latest)
[![Go version](https://img.shields.io/github/go-mod/go-version/vmorshc/tmux-ai-sessions)](go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

`ccs` tracks AI-agent coding sessions and the tmux pane each one runs in,
lists them in a floating fzf picker, and jumps your tmux client straight to the
session you choose. It supports Claude Code through hooks and Pi through a
copyable extension.

## Install

### Prebuilt macOS binary (recommended)

Grab the latest build from the [Releases page](https://github.com/vmorshc/tmux-ai-sessions/releases/latest)
and pick the asset for your CPU:

| Mac | Asset |
|---|---|
| Apple Silicon (M-series) | `ccs-darwin-arm64` |
| Intel | `ccs-darwin-amd64` |

Install with `curl` — unlike a browser download, `curl` does **not** set the macOS
quarantine flag, so Gatekeeper won't block the unsigned binary:

```sh
# Apple Silicon (for Intel, swap arm64 → amd64):
curl -fL https://github.com/vmorshc/tmux-ai-sessions/releases/latest/download/ccs-darwin-arm64 -o ccs
chmod +x ccs
install -m 0755 ccs ~/.local/bin/ccs   # ensure ~/.local/bin is on $PATH
ccs version
```

Optionally verify the checksum (each binary ships a matching `.sha256`):

```sh
curl -fL https://github.com/vmorshc/tmux-ai-sessions/releases/latest/download/ccs-darwin-arm64.sha256 -o ccs.sha256
shasum -a 256 -c ccs.sha256   # run in the directory holding the downloaded binary
```

> Downloaded with a browser instead? Clear the quarantine flag with
> `xattr -d com.apple.quarantine ccs` (the binary is unsigned).

### Build from source

`ccs` uses DuckDB via CGO, so a C toolchain is required (Xcode CLT on macOS,
`build-essential` on Linux). CGO must be on (it is by default).

```sh
make build                              # or: CGO_ENABLED=1 go build -o ccs .
install -m 0755 ccs ~/.local/bin/ccs    # ensure ~/.local/bin is on $PATH
```

> The first build links the bundled DuckDB static library and can take ~1 minute;
> later builds are cached. Do not cross-compile (Go disables CGO when cross-compiling).

## 1. Configure an agent event source

### Claude Code hooks

`ccs` records session lifecycle events from Claude Code hooks. Add this to
`~/.claude/settings.json` (global) or a project's `.claude/settings.json`. The
exec form (`"command"` + `"args"`) avoids shell-profile output corrupting the hook.

```json
{
  "hooks": {
    "UserPromptSubmit": [
      { "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "working"] } ] }
    ],
    "Stop": [
      { "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "idle"] } ] }
    ],
    "SessionEnd": [
      { "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "ended"] } ] }
    ],
    "Notification": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "waiting"] } ] }
    ],
    "PostToolUse": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "working"] } ] }
    ],
    "ElicitationResult": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "working"] } ] }
    ]
  }
}
```

> The hook argument **is the ccs status**, not the Claude Code event name — the event→status mapping lives entirely here in `settings.json` and is retunable without rebuilding `ccs`. `PostToolUse` and `ElicitationResult` both throw `working`, which **clears a `waiting` badge the instant** a permission is granted or an elicitation is answered (instead of waiting for the next `Stop`). A `waiting` `Notification` whose `notification_type` is `idle_prompt` ("Claude is idle, type your next prompt") is demoted to `idle` so it doesn't raise the badge. Because the mapping is authoritative and unchecked, a mis-wired status is recorded as-is — set `CCS_DEBUG=1` to log hook errors to stderr. The `SessionEnd` hook throws `ended`, which **removes** the session from the registry rather than recording a status — a finished session shouldn't linger.

If `ccs` is not on the hook's PATH, use its absolute path as `"command"`.

Test a hook manually (must print nothing and exit 0):

```sh
echo '{"session_id":"t1","cwd":"'"$PWD"'","prompt":"hello"}' | ccs hook working
echo $?   # -> 0
ccs list --format json
```

### Pi extension

Pi support is a copyable TypeScript extension. It listens to Pi lifecycle events
and calls the same `ccs hook` entrypoint used by Claude Code. Make sure `ccs` is
on the `PATH` used to launch Pi, then copy the extension:

```sh
mkdir -p ~/.pi/agent/extensions
cp pi/ccs.ts ~/.pi/agent/extensions/ccs.ts
```

Restart Pi or run `/reload`.

For a one-off test without copying:

```sh
pi -e ./pi/ccs.ts
```

The extension records Pi sessions as `agent: "pi"`, marks them `working` when a
prompt starts, `idle` when the turn ends, and removes them when Pi exits or
switches sessions. A Pi `/reload` does not remove the session row.

See [`docs/pi.md`](docs/pi.md) for the event mapping and smoke-test steps.

## 2. Configure the tmux floating picker

Add to `~/.tmux.conf` (tmux ≥ 3.2), then reload with `tmux source-file ~/.tmux.conf`:

```tmux
# Prefix + C-j opens a floating ccs picker; Enter jumps the client to the session.
bind C-j display-popup -E -w 80% -h 60% -T ' ccs ' 'ccs pick'
```

- `display-popup -E` closes the popup when `ccs pick` exits. Use `-EE` instead if
  you want the popup to stay open when you press Esc in fzf.
- The popup runs inside tmux, so selecting a session moves your **outer** client.

Inside the picker:

| Key | Action |
|---|---|
| `Enter` | jump the tmux client to the highlighted session's pane |
| `Ctrl-d` | remove the highlighted session from the ccs registry (does **not** kill the pane/agent) |
| `Ctrl-r` | reload the list |
| type | fuzzy-search (see below) |

The preview (top pane, 65% height) shows the session's last lines of pane output —
sized to the preview height, long lines truncated, no scrolling — plus its cwd,
status, and age.

> `Ctrl-d` overrides fzf's default delete-char/eof binding; `Esc` / `Ctrl-c` still
> close the picker.

> **One tracked session per pane.** Starting a fresh Claude session in a pane that already had one evicts the previous occupant, so the list never stacks stale duplicates for a reused pane.

## 3. tmux status-bar badge

`ccs status-bar` prints two badges for your `~/.tmux.conf`: a **bold-yellow** badge
with the count of sessions currently `waiting` for you (permission prompts,
elicitations), and a **green** badge with the count of `idle` sessions (the agent
finished its turn — your move). Each badge appears only when its count is non-zero;
with neither, the line is empty. Both badges count **every** matching session
regardless of age — `ccs` does no aging. A finished session is removed on
`SessionEnd`; prune any that linger (a killed agent, a crash) yourself with
`Ctrl-d` in the picker or `ccs rm`.
Wire it into `~/.tmux.conf`:

```tmux
set -g status-interval 5
set -g status-right-length 100
set -g status-right '#(ccs status-bar) #[fg=cyan]%H:%M#[default] '
```

The hook path also fires `tmux refresh-client -S` after each update, so the badge
appears or clears within ≤1s on the current client (other attached clients catch up
on the next `status-interval` tick).

## 4. Nerd Font icons

The status column uses [Nerd Font](https://www.nerdfonts.com) glyphs, so set your
terminal font to a patched Nerd Font (e.g. "JetBrainsMono Nerd Font"). Legend:

| Status | Icon | Meaning | Color |
|---|---|---|---|
| working | 󰓦 | processing your prompt | yellow |
| idle | 󰏤 | turn finished, awaiting you | green |
| waiting | 󰂞 | needs your attention (permission/idle prompt) | bold yellow |

> The **Color** column is the *picker icon* color, and it matches the **status bar**
> badge backgrounds: `idle` is green (a positive "your turn" cue) and `waiting` is
> yellow in both places.

Sessions not attached to a tmux pane show their status icon dimmed. If you don't
have a Nerd Font, the glyphs will render as tofu boxes; everything else still works.
Set `NO_COLOR=1` (or `ccs list --no-color`) to disable ANSI colors.

## 5. fzf search

Typing in the picker fuzzy-matches across three columns:

- **session name** (your first prompt for that session)
- **path** (the project directory)
- **tmux session** (`session:window`, e.g. `work:1`)

The pane id and ccs session id travel on each line but are hidden from display and
search — they power Enter (jump) and Ctrl-d (remove).

## Storage

Tracked agent sessions live in a single DuckDB file at `~/.local/share/ccs/sessions.db`
(or `$XDG_DATA_HOME/ccs/sessions.db`). Delete it to reset all tracking.

## Older fzf

The picker uses fzf `become(...)` (fzf ≥ 0.38.0). On a very old fzf you would need
to swap the `enter:become(...)` bind for an `--accept-nth=6` + `ccs jump` wrapper;
modern fzf (≥ 0.60) needs no changes.

## Releasing

Releases are built by [`.github/workflows/release.yml`](.github/workflows/release.yml).
Tag a commit and push the tag — CI builds native macOS binaries (arm64 on
`macos-15`, amd64 on `macos-15-intel`), stamps the tag into `ccs version`, and
attaches the binaries plus `.sha256` checksums to a GitHub Release:

```sh
git tag v0.1.0
git push origin v0.1.0
```

You can also run it from the **Actions** tab (workflow_dispatch) against an existing
tag. CGO blocks cross-compiling, so each architecture is built on a native runner; if
GitHub retires the Intel macOS runner (expected ~2027), drop the `amd64` matrix leg.

## License

[MIT](LICENSE) © viktormorshc
