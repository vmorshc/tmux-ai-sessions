# ccs — Claude Code Sessions

`ccs` tracks your Claude Code agent sessions and the tmux pane each one runs in,
lists them in a floating fzf picker, and jumps your tmux client straight to the
session you choose.

## Build

`ccs` uses DuckDB via CGO, so a C toolchain is required (Xcode CLT on macOS,
`build-essential` on Linux). CGO must be on (it is by default).

```sh
CGO_ENABLED=1 go build -o ccs .
# put it on your PATH, e.g.:
install -m 0755 ccs ~/.local/bin/ccs   # ensure ~/.local/bin is on $PATH
```

> The first build links the bundled DuckDB static library and can take ~1 minute;
> later builds are cached. Do not cross-compile (Go disables CGO when cross-compiling).

## 1. Configure Claude Code hooks

`ccs` records session lifecycle events from Claude Code hooks. Add this to
`~/.claude/settings.json` (global) or a project's `.claude/settings.json`. The
exec form (`"command"` + `"args"`) avoids shell-profile output corrupting the hook.

```json
{
  "hooks": {
    "SessionStart": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "SessionStart"] } ] }
    ],
    "UserPromptSubmit": [
      { "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "UserPromptSubmit"] } ] }
    ],
    "Stop": [
      { "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "Stop"] } ] }
    ],
    "SessionEnd": [
      { "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "SessionEnd"] } ] }
    ],
    "Notification": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "Notification"] } ] }
    ]
  }
}
```

If `ccs` is not on the hook's PATH, use its absolute path as `"command"`.

Test a hook manually (must print nothing and exit 0):

```sh
echo '{"session_id":"t1","cwd":"'"$PWD"'","hook_event_name":"SessionStart","source":"startup"}' | ccs hook SessionStart
echo $?   # -> 0
ccs list --format json
```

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
| `Ctrl-x` | remove the highlighted session from the ccs registry (does **not** kill the pane/agent) |
| `Ctrl-r` | reload the list |
| type | fuzzy-search (see below) |

The right-hand preview shows the session's recent pane output, cwd, status, and age.

## 3. Nerd Font icons

The status column uses [Nerd Font](https://www.nerdfonts.com) glyphs, so set your
terminal font to a patched Nerd Font (e.g. "JetBrainsMono Nerd Font"). Legend:

| Status | Icon | Meaning | Color |
|---|---|---|---|
| active | 󰐊 | session started/resumed, ready | green |
| working | 󰓦 | processing your prompt | yellow |
| idle | 󰏤 | turn finished, awaiting you | grey |
| waiting | 󰂞 | needs your attention (permission/idle prompt) | bold yellow |
| ended | 󰈼 | session closed | grey |

Sessions not attached to a tmux pane show their status icon dimmed. If you don't
have a Nerd Font, the glyphs will render as tofu boxes; everything else still works.
Set `NO_COLOR=1` (or `ccs list --no-color`) to disable ANSI colors.

## 4. fzf search

Typing in the picker fuzzy-matches across three columns:

- **session name** (your first prompt for that session)
- **path** (the project directory)
- **tmux session** (`session:window`, e.g. `work:1`)

The pane id and ccs session id travel on each line but are hidden from display and
search — they power Enter (jump) and Ctrl-x (remove).

## Storage

Sessions live in a single DuckDB file at `~/.local/share/ccs/sessions.db`
(or `$XDG_DATA_HOME/ccs/sessions.db`). Delete it to reset all tracking.

## Older fzf

The picker uses fzf `become(...)` (fzf ≥ 0.38.0). On a very old fzf you would need
to swap the `enter:become(...)` bind for an `--accept-nth=6` + `ccs jump` wrapper;
modern fzf (≥ 0.60) needs no changes.
