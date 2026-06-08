# tmux Integration

How `ccs` talks to tmux: detect where a hook is running, jump a client to a stored
location, and present a floating picker. All command behavior below was verified
against **tmux 3.6b** (the locally installed version) and the tmux 3.6 man page.
`display-popup` and `display-menu` have been available since tmux **3.2**, so the
3.6 target is safe.

Key facts that drive every design decision:

- **Stable IDs never change for the life of the object.** From the man page:
  *"Sessions, window and panes are each numbered with a unique ID; session IDs are
  prefixed with a `$`, windows with a `@`, and panes with a `%`. These are unique
  and are unchanged for the life of the session, window or pane in the tmux
  server."* Names and indexes DO change (rename, renumber, `move-window`,
  `renumber-windows`). **Store the stable IDs as the jump target; store names only
  for display.**
- A single pane id like `%57` is a complete jump target: `switch-client -t %57`
  changes session, window, and pane in one call.

---

## 1. Detect the current session / window / pane from a hook

### 1.1 Am I inside tmux?

tmux sets two environment variables in every pane's child process:

| Variable    | Set when            | Example value                              | Meaning |
|-------------|---------------------|--------------------------------------------|---------|
| `$TMUX`     | inside tmux         | `/private/tmp/tmux-501/default,2526,4`     | `socket_path,server_pid,session_index` |
| `$TMUX_PANE`| inside tmux         | `%57`                                       | the **stable pane id** of the calling pane |

Man page wording for `TMUX_PANE`: *"The pane ID is passed to the child process of
the pane in the `TMUX_PANE` environment variable."* (Verified live: a fresh pane
reported `TMUX=/private/tmp/tmux-501/ccs-research-20026,20030,0` and
`TMUX_PANE=%0`.)

Detection rule for ccs:

```go
// InsideTmux reports whether the process is running inside a tmux pane.
func InsideTmux() bool {
    return os.Getenv("TMUX") != "" // most reliable single signal
}

// CurrentPaneID returns the stable pane id of the calling pane, or "".
func CurrentPaneID() string {
    return os.Getenv("TMUX_PANE") // e.g. "%57"
}
```

Notes:
- `$TMUX` is the canonical "are we inside tmux" signal. `$TMUX_PANE` is also present
  but `$TMUX` is what tmux itself checks to refuse nesting.
- The three comma-separated fields of `$TMUX` are
  `socket_path,server_pid,session_index`. ccs generally does **not** need to parse
  these — prefer `$TMUX_PANE` plus a `display-message` call — but the socket path
  is occasionally useful if you must target a non-default server (see `tmux -S`).

### 1.2 Read everything ccs needs in ONE call

Hooks may not run in the *active* pane, so always pass `-t "$TMUX_PANE"` to pin the
lookup to the pane that invoked the hook. From the `display-message` man page:
*"information is taken from target-pane if `-t` is given, otherwise the active
pane."* `-p` prints to stdout instead of the status line.

Use a delimiter the formats can't contain. A single newline-free record with a
chosen separator is easiest to parse in Go:

```sh
# Run by the hook. -t $TMUX_PANE pins the lookup to the calling pane.
tmux display-message -p -t "$TMUX_PANE" -F \
  '#{session_id}	#{session_name}	#{window_id}	#{window_index}	#{window_name}	#{pane_id}	#{pane_index}	#{pane_current_path}'
```

Verified output (tab-separated, one line):

```
$0	probe	@0	1	zsh	%0	1	/Users/viktormorshc/Projects/tmux-ai-sessions
```

Field reference (man page FORMATS):

| Format                  | Stability | Use in ccs |
|-------------------------|-----------|------------|
| `#{session_id}` (`$N`)  | **stable**| store + jump |
| `#{window_id}` (`@N`)   | **stable**| store + jump |
| `#{pane_id}` (`%N`)     | **stable**| store + jump (the primary target) |
| `#{session_name}`       | mutable   | display only |
| `#{window_index}`       | mutable   | display only |
| `#{window_name}`        | mutable   | display only |
| `#{pane_index}`         | mutable   | display only |
| `#{pane_current_path}`  | mutable   | display / dedupe |

Go capture (use tab; tabs cannot appear in tmux ids/indexes, and paths almost
never contain tabs — switch to `\x1f` US separator if you want to be bulletproof):

```go
const fmtSpec = "#{session_id}\t#{session_name}\t#{window_id}\t" +
    "#{window_index}\t#{window_name}\t#{pane_id}\t#{pane_index}\t#{pane_current_path}"

func Locate(paneID string) (Loc, error) {
    out, err := exec.Command("tmux",
        "display-message", "-p", "-t", paneID, "-F", fmtSpec).Output()
    if err != nil {
        return Loc{}, err // not inside tmux, or pane gone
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
```

If `$TMUX_PANE` is empty (not inside tmux), skip the tmux lookup entirely and
record the session as "non-tmux". This keeps ccs agent-agnostic and usable outside
tmux.

---

## 2. Navigate / jump to a stored location

The stored target is the **pane id** (`%N`). Because `switch-client -t` accepts a
pane as a special case, a single call does the whole jump.

Man page, `switch-client`:
> `switch-client [-ElnprZ] [-c target-client] [-t target-session] [-T key-table]`
> *Switch the current session for client target-client to target-session. **As a
> special case, `-t` may refer to a pane (a target that contains `:`, `.` or `%`),
> to change session, window and pane.** In that case, `-Z` keeps the window zoomed
> if it was zoomed.*

Man page, `attach-session`:
> *If run from outside tmux, attach to target-session in the current terminal …
> If used from inside, switch the currently attached session to target-session.*

So:

- **Inside tmux** (a client is attached): `tmux switch-client -t %N`. One call
  changes session + window + pane. `select-window`/`select-pane` are only needed if
  you want belt-and-suspenders or to target by name. (Verified: `select-window -t
  %2` and `select-pane -t %2` both accept a pane id and resolve correctly.)
- **Outside tmux** (no client; e.g. a plain shell): `tmux attach-session -t %N`
  attaches the terminal to that session. `attach` resolves the pane's session, but
  it does **not** by itself select the window/pane — follow with `select-window` +
  `select-pane` (see helper below).

### 2.1 Liveness: handle a vanished target gracefully

A stored pane id may no longer exist (pane closed, server restarted). Verified
behaviors:

- `tmux select-pane -t %999` → exit **1**, stderr `can't find pane: %999`.
  **This is the reliable existence probe.**
- `tmux display-message -p -t %999 -F '#{pane_id}'` → exit **0** but **empty**
  stdout. Do NOT rely on exit code here; check for empty output.
- `tmux switch-client -t %0` with no attached client → exit **1**, stderr
  `no current client`.

Cleanest probe — list all panes and look for the id:

```go
// PaneAlive reports whether paneID (e.g. "%57") still exists on the server.
func PaneAlive(paneID string) bool {
    out, err := exec.Command("tmux", "list-panes", "-a", "-F", "#{pane_id}").Output()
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
```

### 2.2 The jump helper

```go
// Jump moves the caller's tmux context to the stored pane.
// Works both inside tmux (switch-client) and from a bare shell (attach).
func Jump(paneID string) error {
    if !PaneAlive(paneID) {
        return fmt.Errorf("target pane %s no longer exists", paneID)
    }
    if os.Getenv("TMUX") != "" {
        // Inside tmux: one call changes session+window+pane.
        return exec.Command("tmux", "switch-client", "-t", paneID).Run()
    }
    // Outside tmux: attach to the pane's session, then select window+pane.
    sess, err := tmuxFmt(paneID, "#{session_id}")
    if err != nil {
        return err
    }
    if err := runForeground("tmux", "attach-session", "-t", sess); err != nil {
        return err
    }
    // (attach blocks until detach; the selects below normally run *before*
    //  attach in practice — see note.)
    return nil
}
```

> Note on ordering when outside tmux: `attach-session` takes over the terminal and
> blocks. To land on the exact window+pane, set the active window/pane *before*
> attaching (the selection is server-side state and persists):
>
> ```sh
> tmux select-window -t %N   # server-side, no client needed
> tmux select-pane   -t %N
> tmux attach-session -t %N  # blocks; lands on the pane just selected
> ```
>
> `select-window`/`select-pane` succeed headless (verified), so this sequence is
> safe from a non-tmux shell.

Inside tmux the whole thing collapses to one line — prefer this path:

```sh
tmux switch-client -t %N
```

---

### 2.3 Capture recent pane output (for the preview)

The picker preview shows the **last N lines currently on the pane**. capture-pane's
line frame: **line 0 = top of the visible pane; negative numbers go up into the
scrollback history**; `-E` defaults to the bottom of the visible pane, `-S` to 0. With
**no `-S`/`-E`, capture-pane captures the visible screen only** — exactly what we want
(no scrollback, nothing to scroll).

```sh
tmux capture-pane -p -e -t %N      # visible screen, with color escapes
```

- `-p` writes to stdout (otherwise it fills a paste buffer); `-e` keeps color/attribute
  escapes. **Do not** use `-N` (pads trailing spaces) or `-C` (escapes control bytes as
  literal `\xxx`) — both wreck a colored preview.
- capture-pane **emits the pane's bottom blank rows and does not strip whole trailing
  blank lines** (only per-line trailing spaces, by default). Trim them yourself, then
  keep the last N lines. There's no "N up from the bottom" flag — `-S`/`-E` are
  absolute, so capturing the visible screen and tailing in code is the robust path (no
  `pane_height` lookup, no resize race).

ccs sizes N to the preview via `FZF_PREVIEW_LINES` (see [`fzf.md`](./fzf.md)), falling
back to 20 lines outside fzf. (Earlier ccs captured `-S -200`, a long scrollable
buffer — replaced by this fit-to-pane tail.)

## 3. Floating picker with `display-popup`

### 3.1 `display-popup` synopsis (tmux 3.6b, verbatim)

```
display-popup [-BCEkN] [-b border-lines] [-c target-client] [-d start-directory]
              [-e environment] [-h height] [-s style] [-S border-style]
              [-t target-pane] [-T title] [-w width] [-x position]
              [-y position] [shell-command [argument ...]]
              (alias: popup)
```

Flag meanings (quoted/condensed from the man page):

- **`-E`** — *"closes the popup automatically when shell-command exits."* This is
  what makes the picker dismiss itself after a selection.
- **`-E -E` (`-EE`)** — *"closes the popup only if shell-command exited with
  success."* Use this if you want the popup to stay open on a non-zero exit (e.g.
  user pressed Esc in fzf, which exits 130) so they can retry.
- **`-w` / `-h`** — *"give the width and height — both may be a percentage
  (followed by `%`). If omitted, half of the terminal size is used."* e.g.
  `-w 80% -h 60%`.
- **`-x` / `-y`** — *"give the position of the popup, they have the same meaning as
  for the display-menu command."* Special values include `C` (centre of terminal),
  `R` (right), `P` (bottom-left of pane), `M` (mouse), `S` (line above/below status
  line); plain row/column numbers also work. Default is centred.
- **`-d start-directory`** — working directory the popup command runs in.
- **`-e VARIABLE=value`** — set an env var inside the popup (repeatable).
- **`-T title`** — a FORMATS string for the popup title.
- **`-B`** — no border; **`-b border-lines`** — border character style (see
  `popup-border-lines`); **`-s` / `-S`** — popup / border styles.
- **`-k`** — any key dismisses the popup (not just Esc / C-c).
- **`-C`** — closes any open popup on the client.
- **`-c target-client`** — which client to draw on (defaults to current).

Important semantics: the popup runs `shell-command` as a *child process*. tmux
itself runs on the server. So **any `tmux` command run from inside the popup
operates on the same server and affects the outer client that opened the popup.**
That is the whole trick: the popup picks a target, then runs `tmux switch-client`,
which moves the *outer* client even though the call originates inside the popup.
When the command exits, `-E` tears the popup down and the user is left on the
chosen pane.

### 3.2 ccs as the picker (recommended design)

Give ccs a single subcommand, `ccs jump`, that does the whole flow inside the
popup: list → fzf → switch. This keeps the tmux config to one line and keeps all
logic in Go/ccs.

```sh
# What `ccs jump` runs internally (or paste directly as the bind):
ccs list --format fzf \
  | fzf --reverse --header 'ccs: jump to agent session' \
        --preview 'tmux capture-pane -ep -t $(echo {} | ccs target-of)' \
  | ccs target-of \
  | xargs -r tmux switch-client -t
```

- `ccs list --format fzf` prints one line per tracked agent session. Put the
  **stable pane id** at a fixed, machine-readable position (e.g. last field, or a
  hidden field fzf can extract). A common pattern: human text + a trailing
  `\t%paneid`, then have fzf carry the whole line and ccs (`ccs target-of`) extract
  the id.
- `tmux switch-client -t %N` runs in the popup but moves the **outer** client.
- `xargs -r` (GNU) / guard against empty (fzf Esc) so you don't call
  `switch-client` with no argument.

Equivalent without a helper subcommand, if ccs emits `id<TAB>label`:

```sh
ccs list --format fzf \
  | fzf --reverse --with-nth=2.. --delimiter='\t' \
        --header 'ccs: jump to agent session' \
        --preview 'tmux capture-pane -ep -t {1}' \
  | cut -f1 \
  | xargs -r tmux switch-client -t
```

`--with-nth=2..` hides the id column from the display while keeping `{1}` available
for the preview and `cut -f1` for the final target.

### 3.3 Ready-to-paste `~/.tmux.conf` bindings

Simplest — let ccs own the entire flow:

```tmux
# Prefix + C-j opens a floating ccs picker; selection switches the client.
bind C-j display-popup -E -w 80% -h 60% -T " ccs " "ccs jump"
```

Self-contained inline version (no extra ccs subcommand), in case you want the
config to be explicit:

```tmux
bind C-j display-popup -E -w 80% -h 60% -T " ccs jump " \
  "ccs list --format fzf | fzf --reverse --with-nth=2.. --delimiter='\\t' \
     --preview 'tmux capture-pane -ep -t {1}' \
   | cut -f1 | xargs -r tmux switch-client -t"
```

Notes for the binding:
- Use `-EE` instead of `-E` if you want the popup to remain open when fzf is
  cancelled (fzf exits 130 on Esc); with plain `-E` the popup just closes, which is
  usually the friendlier behavior.
- `-d` is unnecessary here; add `-d '#{pane_current_path}'` only if ccs needs the
  invoking pane's cwd.
- Because the popup inherits the server, no `-c` is needed — `switch-client` finds
  the current client automatically.

### 3.4 Alternative: native `display-menu` (no fzf dependency)

If you'd rather not depend on fzf, ccs can emit a `display-menu` command line.
`display-menu` items are `name key command` triples and the command runs against
the outer client, so each item can carry a `switch-client -t %N`:

```sh
# ccs builds this and runs it:
tmux display-menu -T " ccs " -x C -y C \
  "alpha · main"  a "switch-client -t %3" \
  "beta · build"  b "switch-client -t %9" \
  "gamma · tests" g "switch-client -t %14"
```

This is keyboard-driveable, dependency-free, and good as a fallback, but fzf scales
better past ~20 sessions and gives fuzzy search + live pane preview. Recommend fzf
in a popup as the primary UX, `display-menu` as a no-fzf fallback.

---

## Implementation checklist for ccs

- Detect tmux via `$TMUX`; read the calling pane via `$TMUX_PANE`.
- On every recorded lifecycle event, run ONE `display-message -p -t "$TMUX_PANE"`
  capturing **stable ids** (`session_id`, `window_id`, `pane_id`) plus names/paths
  for display.
- Persist the **`pane_id`** as the canonical jump target.
- `ccs jump`: probe liveness with `list-panes -a -F '#{pane_id}'`; inside tmux use
  `switch-client -t %N`; outside tmux `select-window`/`select-pane` then
  `attach-session -t %N`.
- Ship a `bind C-j display-popup -E "ccs jump"` snippet; document the inline fzf and
  `display-menu` fallbacks.
