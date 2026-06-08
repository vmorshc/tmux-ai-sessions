# tmux Status Bar — customization & a real-time "sessions waiting" indicator

How to drive the tmux status line from live data, and specifically how to make it
light up when `ccs` has one or more agent sessions in the **`waiting`** status
(needs-your-attention). Companion to [`tmux.md`](./tmux.md) (hooks / jump / popup);
this file is only about the **status line**.

All behavior below was checked against the locally installed **tmux 3.6b** man page
and verified live unless noted. The status-line option set, `#()`, FORMATS and
`refresh-client` have all been available since well before 3.2, so the project's
tmux ≥ 3.2 target is safe.

**Legend for claims:** ✅ = reproduced live on this machine · 📖 = from the tmux 3.6b
man page / official wiki (not separately reproducible headless).

---

## TL;DR — the recommended setup

Two moving parts: (1) a small command that prints a styled badge **only when
something is waiting**, embedded in `status-right` via `#()`; (2) a `refresh-client -S`
nudge from the ccs hooks so the badge appears the instant a session starts waiting
instead of up to `status-interval` seconds later.

```tmux
# ~/.tmux.conf
set -g status-interval 5            # periodic refresh fallback (default is 15s)
set -g status-right-length 100      # IMPORTANT: default is only 40 — badge gets truncated otherwise
set -g status-right '#(ccs status-bar) #[fg=cyan]%H:%M#[default] '
```

`ccs status-bar` (proposed subcommand, §4) prints e.g.
`#[fg=black,bg=yellow,bold] 󰂞 2 waiting #[default]` when two sessions wait, and
**nothing** when none do — so the badge simply vanishes when there's nothing to see.

For instant (sub-second) updates, have every ccs hook run `tmux refresh-client -S`
after it writes (§3). Without a rebuild you can do the same thing today with a jq
one-liner instead of the subcommand (§4, Option B).

---

## 1. Anatomy of the status line

The default status line is one row: **`status-left`** + a **window list** in the
middle + **`status-right`**. Each piece is a FORMATS string, re-expanded on every
redraw. The options that control it (📖, defaults verified against tmux 3.6b):

| Option | Default | What it does |
|---|---|---|
| `status` | `on` | `on`/`off`, or `2`–`5` for a multi-row status line. |
| `status-format[]` | (builds the line) | Raw per-row format; override only for advanced layouts. |
| `status-interval` | **15** | Redraw the status line every N seconds. `0` disables interval redraws. |
| `status-justify` | `left` | Where the window list sits (`left`/`centre`/`right`/`absolute-centre`). |
| `status-position` | `bottom` | `top` or `bottom`. |
| `status-left` | `[#S] ` | Left segment. Passed through `strftime(3)`; FORMATS + STYLES apply. |
| `status-left-length` | **10** | Max width of the left segment — **silently truncates** past this. |
| `status-right` | pane title + date + time | Right segment. Same expansion rules as `status-left`. |
| `status-right-length` | **40** | Max width of the right segment — **silently truncates** past this. |
| `status-left-style` / `status-right-style` / `status-style` | — | Base style for each region (see STYLES, §2.4). |

> **Gotcha — length limits bite first.** `status-right-length` defaults to **40** and
> `status-left-length` to **10**. A `#()` badge appended to a clock easily exceeds 40,
> and the overflow just disappears with no error. Raise the relevant `*-length`
> whenever you add dynamic content. ✅

`set -g` sets the option globally; `set -ag` *appends* to the current value (📖, useful
to tack a badge onto an existing `status-right` without retyping it).

---

## 2. Dynamic content: `#()`, FORMATS and STYLES

### 2.1 `#()` — embed a shell command  ✅📖

> *"the last line of a shell command's output may be inserted using `#()`. … tmux does
> not wait for `#()` commands to finish; instead, the previous result from running the
> same command is used, or a placeholder if the command has not been run before. … the
> status line will not be updated more than once a second. Commands are executed using
> `/bin/sh` and with the tmux global environment set."* — tmux(1)

Consequences that shape the design:

- **Only the *last line* of stdout is used.** Emit exactly one line.
- **It's asynchronous & cached.** The command runs in the background; tmux paints the
  *previous* result and swaps in the new one on a later redraw. First-ever render shows
  the placeholder (empty). ✅ *(Verified: a `#()` that `touch`es a sentinel file did run
  once a live client was attached — the sentinel appeared.)*
- **Re-run cadence = `min(status-interval, 1s floor)`.** Even with `status-interval 1`
  a `#()` updates at most once per second. To beat that latency, force a redraw (§3).
- **It runs under `/bin/sh`, not your login shell.** This project's interactive shell is
  fish, but `#()` snippets must be POSIX `sh`. The tmux *global* environment is used
  (not the pane's), so don't rely on shell rc or pane-local vars — use absolute paths or
  put logic in a script / a `ccs` subcommand.

> **Don't try to unit-test `#()` with `display-message`.** ✅ A one-shot
> `tmux display-message -p '#(some-cmd)'` prints the **empty placeholder**, because tmux
> never blocks on `#()` — the command "has not been run before". `#()` only really
> populates in the live, repeatedly-rendered status line. (Verified: `display-message`
> of a `#(printf 3)` returned empty.)

### 2.2 Format variables `#{...}` and conditionals `#{?...}`  ✅📖

- Variables: `#{session_name}`, `#{client_prefix}`, … (aliases like `#S`). `##` → `#`.
- Conditional: `#{?cond,then,else}` — *"if the variable in the first of the pair exists
  and is not zero, the second is chosen, otherwise…"*. Inside a conditional, literal `,`
  and `}` must be escaped as `#,` and `#}`. ✅ (Verified `#{?1,a#,b,z}` parses `a,b` as the
  true branch.)

> **Gotcha — the condition is a *variable name*, not a literal.** ✅ `#{?1,YES,NO}`
> prints **`NO`**: tmux reads `1` as a variable named "1", which doesn't exist → false.
> So you cannot test a bare number. Use a real variable (`#{client_prefix}`), a
> comparison (`#{==:#{host},myhost}`), or a numeric expression. **For our indicator the
> clean answer is to not branch in tmux at all** — let the command print the styled
> badge *or an empty string* (§4). That sidesteps this entirely.

Other useful FORMATS operators (📖): comparisons `#{==: , }` `!=` `<` `>` `<=` `>=`,
boolean `#{||: }` `#{&&: }` `#{!: }` `#{!!: }`, regex/glob `#{m: }` / `#{m/r: }`,
numeric `#{e|+:2,3}` → `5` ✅, length cap `#{=10:var}` / pad `#{p10:var}` / length
`#{n:var}`, and substitution `#{s/foo/bar/:var}`.

### 2.3 Inline styles `#[...]`  ✅📖

Embed a style mid-string with `#[ ... ]`; it stays in effect until the next `#[...]`
or `#[default]`. Crucially, **`#[...]` emitted by a `#()` command's output is honored**
— that's what lets `ccs status-bar` colour its own badge.

```tmux
set -g status-left 'default #[fg=red]red #[fg=blue]blue#[default]'
set -g status-left '#{?client_prefix,#[bg=red],}P#[default] [#{session_name}] '  # prefix lamp
```

### 2.4 Colours & attributes (STYLES)  📖

`fg=` / `bg=` / `us=` take: `black red green yellow blue magenta cyan white`, their
`bright*` variants, `colour0`–`colour255`, `default`, `terminal`, or hex `#rrggbb`.
Attributes: `bright`(=`bold`) `dim` `underscore` `blink` `reverse` `italics`
`strikethrough` … each prefixable with `no` to unset. Also `align=left|centre|right`,
`fill=colour`, and `push-default`/`pop-default`. Example: `fg=yellow,bold,underscore`.

---

## 3. Real-time updates — beating `status-interval`

Two levers:

1. **Lower `status-interval`.** `set -g status-interval 2` polls every 2s. Simple, but
   it spawns the `#()` process on every tick whether or not anything changed, and still
   lags up to 2s. (Default 15s is too slow for an "attention needed" cue.)

2. **Push a redraw from the event source — the real fix.** ✅📖
   `tmux refresh-client -S` *"only update[s] the client's status line"*. Fire it the
   moment a session's status changes and the badge updates within ≤1s regardless of
   `status-interval`. This turns a *poll* into *push*.

   ```sh
   tmux refresh-client -S      # redraw the status line of the current client now
   ```

   ✅ Verified semantics: with **no attached client** it exits **1** (`no current
   client`) — so it's a no-op when nobody's looking, which is fine. A ccs hook runs
   inside the user's live pane, so a client *is* attached and the redraw lands.

   **Wire it into ccs hooks.** ccs already records every lifecycle event and the hook
   process is inside tmux (`$TMUX`/`$TMUX_PANE`, see [`tmux.md`](./tmux.md) §1). After the
   DB upsert, best-effort nudge the status line — **ignore the exit code** (ccs hooks
   must never fail; see CLAUDE.md):

   ```go
   // in the hook path, after a successful upsert, only when inside tmux:
   if os.Getenv("TMUX") != "" {
       _ = exec.Command("tmux", "refresh-client", "-S").Run() // best-effort; errors ignored
   }
   ```

   This matters most on the `Notification`→`waiting` transition (badge appears) and on
   `UserPromptSubmit`→`working` / `Stop`→`idle` (badge clears). Firing on *every* event
   is cheap and keeps the bar honest.

   Multi-client edge case (📖): `refresh-client` with no `-t` targets the current client
   only. If you attach the same session from several terminals and want all of their bars
   to update, iterate:

   ```sh
   tmux list-clients -F '#{client_name}' | while IFS= read -r c; do
     tmux refresh-client -S -t "$c"
   done
   ```

---

## 4. The ccs "sessions waiting" indicator

**Data source.** `ccs list --format json` emits an array of session objects; each has a
`status` of `active | working | idle | waiting | ended` (see
[`claude-code-hooks.md`](./claude-code-hooks.md) for the mapping). The indicator counts
`status == "waiting"`. ✅ (Verified the JSON contract and the count pipeline against live
data.)

The matching picker icon/colour for `waiting` is the Nerd Font **bell-ring**
`󰂞` (U+F009E, `nf-md-bell_ring`) in **bold yellow** — see `internal/render/render.go`
and the README legend. Reuse them so the bar and the picker speak the same language.

### Option A — a dedicated `ccs status-bar` subcommand  ⟵ recommended

A purpose-built command keeps `.tmux.conf` trivial, needs no `jq`, opens DuckDB
read-only (fast), and can emit the exact glyph + ANSI-free tmux styling. It prints a
**styled badge when `waiting > 0`** and an **empty line otherwise** — so all the
show/hide logic lives in Go, not in fragile tmux conditionals (§2.2).

Sketch, matching the existing `internal/cli` patterns (`store.OpenReadOnly`, `cli.List`):

```go
// StatusBar prints a tmux status-line fragment: a bell badge when any session is
// waiting, otherwise an empty line. Output is meant for `status-right` via #().
func StatusBar(w io.Writer) error {
    dbPath, err := paths.DBPath()
    if err != nil || !fileExists(dbPath) {
        fmt.Fprintln(w) // nothing tracked yet -> empty line
        return nil
    }
    st, err := store.OpenReadOnly(dbPath)
    if err != nil {
        fmt.Fprintln(w) // never break the status line on error
        return nil
    }
    defer st.Close()
    sessions, _ := st.List(context.Background())

    waiting := 0
    for _, s := range sessions {
        if s.Status == "waiting" {
            waiting++
        }
    }
    if waiting == 0 {
        fmt.Fprintln(w) // empty -> badge disappears
        return nil
    }
    // U+F009E = nf-md-bell_ring, same glyph the picker uses for `waiting`.
    fmt.Fprintf(w, "#[fg=black,bg=yellow,bold] \U000F009E %d waiting #[default]\n", waiting)
    return nil
}
```

Wire it into `main.go`'s switch next to `list`/`show`:

```go
case "status-bar":
    if err := cli.StatusBar(os.Stdout); err != nil {
        fail(err)
    }
```

`.tmux.conf`:

```tmux
set -g status-interval 5
set -g status-right-length 100
set -g status-right '#(ccs status-bar) #[fg=cyan]%H:%M#[default] '
```

> Keep it fast and quiet: read-only DuckDB open (`?access_mode=READ_ONLY`, see
> [`duckdb.md`](./duckdb.md)), print exactly one line, and **never** error out — a broken
> `#()` just shows stale/blank, but you don't want log spam every few seconds.
> Optionally ignore `ended` and very old `updated_at` rows so a stale "waiting" can't
> get stuck on the bar.

### Option B — no rebuild: a `jq` one-liner / wrapper script

Works **today** with the existing `ccs list --format json`. Because `#{?...}` can't test
a number (§2.2), let **jq itself** emit the styled-or-empty string — the same "logic in
the command" trick as Option A.

The filter (`~/.config/ccs/waiting.jq`):

```jq
[ .[] | select(.status == "waiting") ] | length as $n
| if $n > 0
  then "#[fg=black,bg=yellow,bold]  \($n) waiting #[default]"
  else "" end
```

✅ Verified with controlled input:

```
$ echo '[{"status":"waiting"},{"status":"waiting"},{"status":"working"}]' | jq -rf waiting.jq
#[fg=black,bg=yellow,bold]  2 waiting #[default]
$ echo '[{"status":"working"},{"status":"idle"}]' | jq -rf waiting.jq
            (empty)
```

Wrap it so `.tmux.conf` stays readable (avoids nesting jq quotes inside the tmux
string), e.g. `~/.local/bin/ccs-waiting`:

```sh
#!/bin/sh
ccs list --format json | jq -rf "$HOME/.config/ccs/waiting.jq"
```

```tmux
set -g status-interval 5
set -g status-right-length 100
set -g status-right '#(ccs-waiting) #[fg=cyan]%H:%M#[default] '
```

> **Glyph caveat for the jq path.** jq's `\uXXXX` is BMP-only (4 hex digits), so it can't
> emit `U+F009E`. Use a BMP Nerd glyph (e.g. the FontAwesome bell ``) or a plain
> `!`/`⚠`. The Go subcommand (Option A) has no such limit and emits the exact picker
> glyph. Also requires `jq` on PATH.

### Variations

- **Idle (green) badge — what ccs ships.** Alongside the yellow `waiting` badge, ccs
  emits a green `idle` badge (`#[fg=black,bg=green,bold]  N idle #[default]`, idle
  glyph `U+F03E4`) for sessions whose agent finished its turn. Unlike `waiting` (aged
  off after 30 min so a killed agent can't stick it on), **`idle` is never aged off** —
  it's a resting state the user prunes by hand. Order in `status-right`: waiting first,
  then idle; each hidden when its count is zero.

- **Multi-status summary.** Show waiting *and* working at a glance. ✅ Verified:

  ```jq
  ( [ .[] | select(.status=="waiting") ] | length ) as $w
  | ( [ .[] | select(.status=="working") ] | length ) as $r
  | ( if $w>0 then "#[fg=black,bg=yellow,bold]  \($w) #[default]" else "" end )
  + ( if $r>0 then "#[fg=yellow] \($r)·working#[default]" else "" end )
  ```
  → `#[fg=black,bg=yellow,bold]  2 #[default]#[fg=yellow] 3·working#[default]`

- **Whole-bar alert (aggressive).** Emit a `#[bg=...]` *without* a closing `#[default]`
  at the very start of `status-right` (or in `status-format[0]`) to tint the rest of the
  bar while anything waits. Order-dependent and easy to get wrong — prefer the contained
  badge unless you really want an unmissable wash of colour.

- **Subtle, picker-matched.** Drop the `bg=` and use `#[fg=yellow,bold]` to match the
  README's "waiting = bold yellow" rather than the high-contrast block.

- **Click to open the picker (bonus).** Wrap the badge in a status mouse range so a click
  launches the popup picker (📖 STYLES `range=user|X` → `Status` mouse key, or the
  `StatusRight` key for `range=right`). E.g. bind the `Status` mouse key to
  `display-popup -E -w 80% -h 60% 'ccs pick'`.

---

## Gotchas (verified)

| # | Gotcha | Fix |
|---|---|---|
| 1 | `status-right-length` default **40** / `status-left-length` **10** silently truncate the badge. ✅ | Raise `status-*-length` (e.g. 100). |
| 2 | `#{?1,…}` treats `1` as a (missing) variable → false; you can't branch on a literal number. ✅ | Emit styled-or-empty from the command; don't branch in tmux. |
| 3 | `#()` is async + cached; `display-message`/first render show the empty placeholder. ✅ | Don't test `#()` via `display-message`; expect it to fill in on a later redraw. |
| 4 | `#()` only uses the **last line** and runs under `/bin/sh` with the tmux *global* env. 📖 | One-line POSIX output; absolute paths / a `ccs` subcommand, not shell-rc state. |
| 5 | `#()` refreshes at most once/second; `status-interval` default 15s is far too slow for an alert. 📖✅ | Lower `status-interval` *and* push `refresh-client -S` from the hooks. |
| 6 | `refresh-client -S` exits 1 (`no current client`) when detached. ✅ | Best-effort from hooks; ignore the exit code (ccs hooks always exit 0). |
| 7 | jq `\uXXXX` is BMP-only — can't emit `U+F009E`. ✅ | Use the Go subcommand for the exact glyph, or a BMP glyph in jq. |

---

## Implementation checklist for ccs

- [ ] Add `ccs status-bar` (Option A): read-only open, count `status=="waiting"`, print
      a styled badge or an empty line; never error. Wire into `main.go`'s switch.
- [ ] In the hook path, after a successful upsert and only when `$TMUX` is set, run
      `tmux refresh-client -S` best-effort (ignore errors) so the badge updates in ≤1s.
- [ ] Document the `.tmux.conf` lines (raise `status-right-length`, set
      `status-interval`, add `#(ccs status-bar)`), plus the `jq` fallback (Option B) for
      users who don't rebuild — add a short section to [`readme.md`](./readme.md).
- [ ] Optionally ignore `ended`/stale rows in the count so the badge can't get stuck.

---

## Sources

- tmux 3.6b man page (local): STATUS LINE, FORMATS, STYLES sections; options
  `status*`, `refresh-client -S`. Quotations above are verbatim from it.
- Official tmux wiki *Getting Started* (via Context7 `/tmux/tmux`): embedded `#()`
  commands, `#[]` styles, `status-left/right` examples.
- Live verification on tmux 3.6b + `ccs` (this repo) + `jq` 1.x, macOS (darwin 25.5).
