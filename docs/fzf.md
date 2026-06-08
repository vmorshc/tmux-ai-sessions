# fzf Output Format

How `ccs list --format=fzf` should emit lines, and how `ccs` reads the chosen line back to jump into a tmux target.

> Verified against the fzf man page and `CHANGELOG.md` at `junegunn/fzf` master. Latest release is **0.73.1**. Key version facts used below:
> - `--accept-nth` and template (curly-brace) support in `--with-nth`/`--accept-nth` landed in **0.60.0**.
> - A trailing-delimiter trim regression in `--accept-nth` was fixed in **0.60.1** (so require >= 0.60.1).
> - `become(...)` (replace fzf via `execve(2)`) landed in **0.38.0**.
> - `--nth` / `--with-nth` accept comma-separated field index expressions **and ranges** (`1`, `-1`, `3..5`, `2..`, `..-3`, `..`) — long-standing.

---

## 1. The column model

Emit **one tab-separated line per session**. Tabs are the delimiter; no column may contain a literal tab.

fzf separates three concerns, all driven off the same delimited line:

| Flag | Controls | Operates on |
|------|----------|-------------|
| `--delimiter=STR` | the field separator (regex; default is AWK-style runs of whitespace) | input lines |
| `--with-nth=N[,..]` | which fields are **displayed** | input lines |
| `--nth=N[,..]` | which fields are **searched/matched** | the lines *after* `--with-nth` transforms them |

Important nuance from the man page: when `--nth` is used together with `--with-nth`, "the field index expressions are calculated against the transformed lines." So `--nth` indexes into the *displayed* projection, not the raw line. Plan your numbering accordingly.

### Setting the delimiter to a real tab

fzf's `--delimiter` is a regex. A literal tab works:

```sh
fzf --delimiter='\t' ...
```

`\t` is understood by fzf's regex engine. (If you ever hit shell-quoting trouble, a literal tab byte also works; `--delimiter='\t'` is the portable form.)

### Carrying a hidden machine key

The trick that makes this ergonomic: put human-facing columns first, and append **machine keys as trailing fields that you exclude from `--with-nth`**. They stay on the line (so the selected line carries them) but never render.

```
<status>\t<session>\t<path>\t<branch>\t<reltime>\t<TMUX_TARGET>\t<SESSION_ID>
   1         2         3        4         5            6              7
```

With `--with-nth=1,2,3,4,5` (or `--with-nth=..-3` to mean "all but the last two"), fields 6 and 7 are hidden but travel with the line. On selection you re-parse field 6 (the tmux target) to jump, and field 7 (stable session id) for any follow-up command.

Using a range like `--with-nth=..-3` is robust if you later add display columns — it always hides exactly the last two machine fields regardless of how many display columns precede them.

---

## 2. Reading the selection back

By default fzf prints the **entire chosen line** (raw, untransformed) to stdout on accept. So the simplest contract is:

- `ccs` runs fzf, captures stdout.
- The captured line is the full tab-separated record, including hidden fields.
- `ccs` splits on `\t` and reads the tmux-target field.

### Option A (recommended for ccs): `become(...)` — fzf jumps directly, no stdout round-trip

Since `ccs` ultimately wants to run a tmux command for the chosen line, the cleanest path is to never return to Go at all. Bind `enter` to `become(...)` and let fzf `execve` straight into the switch command. `{n}` placeholders are expanded against the *current line*; `{6}` is the 6th field (1-based) of that line.

```sh
ccs list --format=fzf \
  | fzf --delimiter='\t' \
        --with-nth=1,2,3,4,5 \
        --nth=2,3,4 \
        --ansi \
        --bind 'enter:become(ccs jump {6})'
```

Here fzf substitutes `{6}` with the single-quoted hidden tmux target, then replaces itself with `ccs jump <target>`. `ccs jump` does the `tmux switch-client` / `select-window` / `select-pane`. No parsing in Go, no ambiguity about quoting. `become` requires fzf >= 0.38.0.

> Note `{6}` is the 6th **field**; the zero-based *item ordinal* placeholder is `{n}` (and `{+n}` for multi-select). Don't confuse them — use field indices (`{6}`) to pull your hidden columns.

### Option B: `--accept-nth` — print only the key field(s) to stdout (fzf >= 0.60.1)

If you prefer `ccs` to do the jump in Go (e.g. richer error handling, logging), have fzf print *only* the machine key instead of the whole line:

```sh
target=$(
  ccs list --format=fzf \
    | fzf --delimiter='\t' \
          --with-nth=1,2,3,4,5 \
          --nth=2,3,4 \
          --ansi \
          --accept-nth=6
)
# $target is exactly the tmux target, nothing to parse out
ccs jump "$target"
```

`--accept-nth=N[,..]` "define which fields to print on accept." You can print several: `--accept-nth=6,7` yields target and session-id joined by the delimiter (the man page notes "the last delimiter is stripped from the output" — the 0.60.1 fix). Require **>= 0.60.1** to avoid the trailing-trim regression. If you must support older fzf, fall back to printing the whole line and splitting in Go.

### Option C: whole-line parse in Go (works on any fzf)

No special flags. Capture stdout, split on `\t`, take the field by index. Most portable, slightly more code:

```go
line := strings.TrimRight(out, "\n")
fields := strings.Split(line, "\t")
target := fields[5]   // 0-based: 6th column
sessionID := fields[6]
```

### `--expect` and `--print-query`

- `--expect=KEY[,..]`: lets keys other than Enter accept, and fzf prints **the pressed key name as the first output line** (second line if `--print-query` is also set). Useful if `ccs` wants e.g. `ctrl-x` = kill session, `enter` = jump:
  ```sh
  out=$(... | fzf --delimiter='\t' --with-nth=..-3 \
              --expect=ctrl-x,ctrl-k --accept-nth=6)
  # first line of $out = key name; second line = the field(s) from --accept-nth
  ```
  `--expect` is incompatible with `become(...)` for that key (become exits before printing), so use the `--expect` + stdout pattern when you need multiple actions decided in Go. You can still mix: bind `enter` to `become(ccs jump {6})` and reserve `--expect` keys for other actions handled via stdout.
- `--print-query`: prints the typed query as the first line. Rarely needed for ccs; skip unless you want to support "create new session from typed name."

### NUL-safety (`--read0` / `--print0`)

Tab-delimited is fine because tabs are rare in session names and paths. But if a path could contain a newline (pathological, but possible on macOS/Linux), the line model breaks. fzf supports `--read0` (input delimited by NUL) and `--print0` (output delimited by NUL). For ccs, **keep newline-delimited records but guarantee no tabs/newlines inside fields** by sanitizing in Go (replace `\t`,`\n` with a space when emitting). That avoids needing `--read0`. Document the sanitization invariant.

---

## 3. Useful flags for this UI

- `--ansi` — process ANSI color codes. Let `ccs list --format=fzf` colorize the status column (green = active, yellow = waiting/needs-input, dim = ended). The man page confirms ANSI codes in `--header` are processed even without `--ansi`, but you still want `--ansi` for the body.
- `--header=STR` / `--header-lines=N`:
  - `--header` prints a sticky, non-selectable header you control (e.g. column titles). It is **not** affected by `--with-nth`, so you can label your *displayed* columns: `--header='  STATUS  SESSION            PATH                     BRANCH    AGE'`.
  - `--header-lines=N` instead treats the first N input lines as the header. With `--header-lines`, those lines *are* transformed by `--with-nth`. Prefer plain `--header` for a fixed title row so it doesn't get column-projected or matched.
- `--preview=COMMAND` — run a command per highlighted line, output into the preview pane. `{}` = single-quoted current line; `{6}`/`{7}` = specific hidden fields. Drive it off the stable session id:
  ```sh
  --preview='ccs show {7}' --preview-window='right,55%,border-left'
  ```
  ```sh
  --preview='ccs show {7}' --preview-window='up,65%,border-bottom,wrap' --layout=reverse
  ```
  > With `--preview-window='up,…'` + `--layout=reverse` the panes render **preview / `ccs>` prompt / list** top-to-bottom. `border-bottom` draws the separator under the preview (`border-line` is the idiomatic synonym if the preview ever moves back to the side). This is the layout `ccs pick` ships.

  `ccs show <id>` can render recent pane activity (`tmux capture-pane`), cwd, git status, last status event, and timestamps.
- `--prompt=STR` — set the prompt, e.g. `--prompt='session> '`.
- `--bind=BINDINGS` — comma-separated key/event bindings. Use for the jump (`enter:become(...)`), preview scrolling (`ctrl-d:preview-half-page-down`), reload (`ctrl-r:reload(ccs list --format=fzf)`), etc.
- `--no-sort` (`+s`) vs sorting: by default fzf sorts matches by its own relevance score. For a session picker you usually want to **preserve ccs's ordering** (most-recent-first). Two ways:
  - `--no-sort` keeps your input order but **only after a query is typed** matching reorders; with no query it shows input order. Combine with a relevance-neutral feel.
  - Emit already-sorted (newest first) and pass `--no-sort` so the initial list matches your intent.
- `--tac` — reverse input order. If `ccs` emits oldest-first but you want newest at the top near the prompt (default fzf layout puts the first line at the bottom), `--tac` flips it. Simpler: emit in the order you want and pick layout with `--layout=reverse` (prompt on top, first item directly under it).

### Complete example

```sh
ccs list --format=fzf \
  | fzf \
      --delimiter='\t' \
      --with-nth=1,2,3,4,5 \
      --nth=2,3,4 \
      --ansi \
      --no-sort \
      --layout=reverse \
      --prompt='ccs> ' \
      --header='  ●  SESSION              PATH                      BRANCH     AGE' \
      --preview='ccs show {7}' \
      --preview-window='right,55%,border-left,wrap' \
      --bind='ctrl-r:reload(ccs list --format=fzf)' \
      --bind='ctrl-d:execute-silent(ccs rm {7})+reload(ccs list --format=fzf)' \
      --bind='enter:become(ccs jump {6})'
```

What happens on `enter`: fzf substitutes `{6}` (the hidden tmux target of the highlighted line, single-quoted), then `execve`s into `ccs jump '<target>'`, which performs:

```
tmux switch-client -t <session>            # if attached elsewhere
tmux select-window -t <session>:<window>
tmux select-pane   -t <session>:<window>.<pane>
```

A `%paneid` (unique pane id, e.g. `%37`) is the most robust single token for the hidden target because `tmux` resolves it without needing session/window context: `tmux switch-client` + `tmux select-window -t %37` + `tmux select-pane -t %37`. Store `%paneid` in field 6.

---

### Sizing a preview to the pane (`FZF_PREVIEW_LINES`)

When fzf runs a `--preview` command it exports the preview pane's size as
**`FZF_PREVIEW_LINES`** and **`FZF_PREVIEW_COLUMNS`** (since fzf **0.18.0**). These
count the content area *inside* the preview — they **exclude** any border drawn by
`--preview-window border-bottom`/`border-left`. So a command can size its output to
fit exactly: `body = FZF_PREVIEW_LINES - <header lines>`. (`FZF_LINES`/`FZF_COLUMNS`
describe the whole finder, not the preview; `LINES`/`COLUMNS` are set too but may be
reset by the shell — prefer the `FZF_PREVIEW_*` ones.)

> **fzf does not re-run the preview on resize** by default — only on selection/focus
> change. To re-fit after a popup/terminal resize, bind the `resize` event:
> `--bind 'resize:refresh-preview'`. ccs uses this so `ccs show` recomputes its tail
> at the new `FZF_PREVIEW_LINES`.

### Default key bindings worth knowing

`ctrl-x` has **no** default binding in core fzf. `ctrl-d` defaults to `delete-char/eof`
(and aborts fzf when the query is empty). A plain `--bind 'ctrl-d:…'` **fully
replaces** the default (no leftover EOF): `KEY:ACTION` replaces, `KEY:+ACTION`
appends. `esc`/`ctrl-c`/`ctrl-g`/`ctrl-q` stay bound to `abort`. ccs binds `ctrl-d`
to remove a session, so its default delete-char/eof is gone in the picker.

## 4. Recommended field layout for ccs

Emit exactly these tab-separated columns, newline per record, newest-first, ANSI-colored status:

| # | Field | Displayed? | Searched? | Notes |
|---|-------|-----------|-----------|-------|
| 1 | status icon/glyph | yes (`--with-nth`) | no | ANSI-colored: `●` active / `◐` waiting / `○` ended. Keep out of `--nth` so color codes don't pollute matching. |
| 2 | session name | yes | **yes** | the tmux/agent session label users recognize |
| 3 | path (cwd, `~`-abbreviated) | yes | **yes** | project directory |
| 4 | git branch | yes | **yes** | empty string if not a repo (still emit the tab) |
| 5 | relative time (e.g. `2m`, `1h`) | yes | no | last activity / last status event |
| 6 | **tmux target** (`%paneid`) | **hidden** | no | the jump key — `become(ccs jump {6})` |
| 7 | **ccs session id** (stable UUID/ULID) | **hidden** | no | for `ccs show {7}`, `ccs end {7}`, JSON correlation |

Corresponding flags: `--delimiter='\t' --with-nth=1,2,3,4,5 --nth=2,3,4`.

Equivalently `--with-nth=..-3` (display all but the last two) future-proofs the display projection if you add columns.

### Emission invariants ccs must uphold
- **No tabs or newlines inside any field.** Sanitize in Go before joining: `strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(field)`.
- **Always emit all 7 fields**, even when empty (e.g. no branch) — emit the empty string so column indices stay stable.
- Put ANSI codes **only** in displayed, non-searched columns (status). Then you don't need `--nth` exclusions to keep escape sequences out of the match text. (Alternatively rely on `--ansi` stripping codes from match text — fzf matches against the stripped text — but keeping color out of searched fields is simpler to reason about.)
- Require **fzf >= 0.60.1** if you use `--accept-nth`; otherwise the `become(...)` (>= 0.38.0) or whole-line-split paths work on older fzf.
