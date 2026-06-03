# Claude Code Hooks

Research grounding for `ccs` (Claude Code Sessions). All field names, matcher rules, and exit-code semantics below were verified against the current official docs (June 2026):

- Reference: <https://code.claude.com/docs/en/hooks> (canonical; `docs.claude.com/en/docs/claude-code/hooks` 301-redirects here)
- Guide: <https://code.claude.com/docs/en/hooks-guide>

> Note: the docs domain moved from `docs.claude.com/en/docs/claude-code/*` to `code.claude.com/docs/en/*`. Use the new URLs.

Hooks are user-defined commands that Claude Code spawns at lifecycle points. Each hook **runs in the user's shell environment** (it inherits the env of the Claude Code process, which is the tmux pane the user launched Claude in). Claude Code passes event data as **JSON on the hook's stdin**, and the hook communicates back via **exit code + stdout/stderr**. This is exactly the integration surface `ccs` needs.

---

## 1. Validating the proposed `ccs` hook config

Proposed config:

| Event | Proposed matcher | Verdict |
|---|---|---|
| `SessionStart` | `"startup\|resume"` | Works, but see below |
| `UserPromptSubmit` | (none) | Correct — no matcher support |
| `PreToolUse` | `"Bash"` | Correct |
| `Stop` | (none) | Correct — no matcher support |

### SessionStart matcher

- Valid matcher values: **`startup`, `resume`, `clear`, `compact`** (these match the `source` field).
- Matcher evaluation rule (from the reference):
  - Matcher containing **only letters, digits, `_`, and `|`** → treated as an exact string or a `|`-separated list (literal alternation), **not** a regex.
  - Matcher containing any other character → treated as a JavaScript regex.
- `"startup|resume"` contains only letters and `|`, so Claude Code treats it as the **literal alternation list** `startup` OR `resume`. This is correct and fires on new sessions and resumes. It is **not** evaluated as a regex (the `|` is the documented list separator).
- Recommendation for `ccs`: **drop the matcher entirely** (or use `""`) on `SessionStart`. `ccs` wants to (re)assert presence on `clear` and `compact` too — e.g. after `/clear` the session continues in the same pane and should stay tracked. Capturing all four `source` values and recording them is more robust than filtering to two. The `source` value is available in the stdin JSON regardless.

### PreToolUse "Bash" matcher

- Correct. `PreToolUse` (and `PostToolUse`, `PostToolUseFailure`, `PermissionRequest`, `PermissionDenied`) match against the **`tool_name`** field.
- `"Bash"` is letters-only → exact string match against `tool_name == "Bash"`. Good.
- Pipe alternation works the same way: `"Edit|Write"` is a literal list. Regex only kicks in with non-word characters, e.g. `"^Notebook"` or `"mcp__github__.*"`.
- For `ccs` this matcher is **optional** (status nicety only). If used purely to flag "running a tool", consider matching all tools (`""` / omit) so any tool, not just Bash, marks the session as busy. Matching only `Bash` undercounts tool activity.

### UserPromptSubmit / Stop matchers

- Confirmed: **both take no matcher** ("always fires on every occurrence"). Including a `matcher` key is harmless if empty, but the field is meaningless for these events. Use `""` or omit.

---

## 2. The stdin JSON payload

### Common fields (every event)

```json
{
  "session_id": "abc123",
  "transcript_path": "/Users/you/.claude/projects/<proj>/<id>.jsonl",
  "cwd": "/Users/you/myproject",
  "permission_mode": "default",
  "hook_event_name": "PreToolUse"
}
```

| Field | Meaning | `ccs` use |
|---|---|---|
| `session_id` | Stable per-session ID | **Primary key** for a tracked agent session |
| `transcript_path` | Path to the conversation `.jsonl` | Optional: store for later inspection |
| `cwd` | Working dir when the hook fired | **Session PATH** (project the agent is in) |
| `permission_mode` | `default` / `plan` / `acceptEdits` / `auto` / `dontAsk` / `bypassPermissions` (not all events send it) | Optional status detail |
| `hook_event_name` | The event that fired | (unused — `ccs hook <status>` is passed a status, not an event name) |

### Event-specific fields (the ones `ccs` cares about)

| Event | Extra fields | Notes |
|---|---|---|
| `SessionStart` | `source` (`startup`/`resume`/`clear`/`compact`), `model`, optional `session_title`, optional `agent_type` | `source` tells you why the session (re)started |
| `UserPromptSubmit` | `prompt` (the submitted text) | First-prompt text is the best human label for a session |
| `PreToolUse` | `tool_name`, `tool_input` (object; for Bash → `tool_input.command`) | — |
| `PostToolUse` | `tool_name`, `tool_input`, `tool_result` | — |
| `Stop` | `stop_reason` (e.g. `end_turn`, `max_tokens`), `stop_hook_active` (bool) | `stop_hook_active=true` means a Stop hook is already looping — see §4 |
| `SessionEnd` | `reason` (`clear` / `resume` / `logout` / `prompt_input_exit` / `bypass_permissions_disabled` / `other`) | Maps to "ended" |
| `Notification` | `message` (text), `notification_type` (`permission_prompt` / `idle_prompt` / `auth_success` / `elicitation_dialog` / `elicitation_complete` / `elicitation_response`) | `notification_type` distinguishes "waiting for permission" vs "idle/waiting for prompt" |
| `SubagentStop` | `agent_type`, `subagent_id` | Optional |
| `PreCompact` | (matcher `manual`/`auto`; minimal fields) | Optional |
| `Elicitation` | (matcher = MCP server name); fires when an MCP server requests user input during a tool call | Marks an elicitation **wait** (user is being asked for info) |
| `ElicitationResult` | (matcher = MCP server name); `action` (`accept`/`decline`/`cancel`), `content` (field values) | Fires **after the user responds**, before the answer goes back to the server — **clears** the elicitation wait. See §5 |

> Do **not** invent fields. There is no `tmux_pane`, `window`, or `host` in the JSON. There is no human "name" field either — `UserPromptSubmit.prompt` (first prompt) or `SessionStart.session_title` are the closest things.

### How `ccs` maps payload → its data model

- **Session NAME (human-facing label):** Claude Code does not provide a name field. Best source is the **first `UserPromptSubmit.prompt`** (truncated), with **`SessionStart.session_title`** as a fallback when present. Store the name on first prompt; keep it stable afterward.
- **Session PATH:** use **`cwd`** from any event's common fields.
- **Session identity:** use **`session_id`**.
- **tmux location (session/window/pane): MUST come from the hook process ENV, not the JSON.** The hook runs inside the user's shell in the pane where `claude` was launched, so the standard tmux env vars are present:
  - `$TMUX` — set when inside tmux; format is `<socket-path>,<server-pid>,<session-id-number>`. Presence alone confirms "inside tmux".
  - `$TMUX_PANE` — the pane id, e.g. `%3`. This is the reliable anchor.
  - For session name / window index / pane index, resolve from the pane id at hook time, e.g.:
    ```sh
    tmux display-message -p -t "$TMUX_PANE" \
      '#{session_name}\t#{window_index}\t#{pane_index}\t#{window_id}\t#{pane_id}'
    ```
    Capturing both the **stable ids** (`#{session_id}`/`#{window_id}`/`#{pane_id}`) and the **human indices/names** lets `ccs` survive renames and re-numbering. `ccs` should record this at `SessionStart` (and refresh on later events, since panes can move).
  - Claude Code also injects `CLAUDE_PROJECT_DIR` (project root) and `CLAUDE_PLUGIN_ROOT`/`CLAUDE_PLUGIN_DATA` (if `ccs` ships as a plugin) into the hook process env. These are useful but secondary to the tmux vars.

---

## 3. Recommended hook set + status mapping

This is the full useful set for lifecycle/status tracking. `ccs` stays agent-agnostic via **direct-throw**: each hook passes a **ccs status** directly (`ccs hook <status>`, one of `active`/`working`/`idle`/`waiting`/`ended`), and the Claude-Code-event→status mapping lives entirely in `settings.json` (see the example config in §4 and the canonical set in `readme.md`). The `` `ccs` status `` column below is the *intent* per event; the concrete arg thrown is the matching one of the five statuses (e.g. `running-tool`/`waiting-for-input` collapse to `working`/`waiting`). `ccs` applies one Claude-specific refinement: a `Notification` with `notification_type: idle_prompt` is demoted from `waiting` to `idle` (see §5).

| Hook | Fires when | `ccs` status | Data captured |
|---|---|---|---|
| `SessionStart` | Session begins / resumes / after `/clear` / after compaction | `active` (started) | `session_id`, `cwd` (path), `source`, `model`; resolve tmux session/window/pane from `$TMUX_PANE` env |
| `UserPromptSubmit` | User submits a prompt, before Claude processes it | `working` (active) | `prompt` → set/refresh session NAME; bump `last_active` timestamp |
| `Stop` | Claude finishes responding (turn done) | `idle` (turn finished, awaiting user) | `stop_reason`, `stop_hook_active`; bump `last_active` |
| `SessionEnd` | Session terminates | `ended` | `reason` (`clear`/`logout`/`prompt_input_exit`/`other`/…); mark session ended/removable |
| `Notification` | Claude needs attention | `waiting-for-input` | `notification_type`: `permission_prompt` → waiting-for-permission; `idle_prompt` → idle/awaiting-prompt; `message` for display |
| `PreToolUse` *(optional)* | Before a tool call | `running-tool` | `tool_name` (+ `tool_input.command` for Bash) |
| `PostToolUse` *(optional)* | After a tool call succeeds | back to `working` (**clears a `permission_prompt` wait** — the tool only runs once the user granted it; see §5) | `tool_name`, `tool_result` size/exit |
| `ElicitationResult` *(optional)* | After the user answers an MCP elicitation | back to `working` (**clears an `elicitation_dialog` wait** — see §5) | `action` (`accept`/`decline`/`cancel`), `content` |
| `PermissionRequest` *(optional)* | A permission dialog **appears** (before the user decides) | `waiting` (redundant with `Notification`→`permission_prompt`) | `tool_name`, `tool_input`, `permission_suggestions` |
| `SubagentStop` *(optional)* | A subagent finishes | (no top-level change) | `agent_type`, `subagent_id` — useful if `ccs` tracks subagents |
| `PreCompact` *(optional)* | Before context compaction | (transient note) | matcher `manual`/`auto` |

> **Moving a session *out* of `waiting`** (the user granted permission or provided the asked-for info) has no dedicated "granted" event — `ccs` infers it from the next lifecycle event. See **§5** for the verified events, ordering, and the extra hooks to subscribe to.

Status precedence guidance (since events can race / run in parallel):

- `ended` (from `SessionEnd`) is terminal and overrides everything.
- `waiting-for-input` (Notification `permission_prompt`) should win over `running-tool`/`working` while pending.
- `Stop` → `idle` should only apply if no newer `UserPromptSubmit` arrived (compare timestamps), because `ccs` writes are async.
- Recommend `ccs` store a monotonically increasing `seq`/timestamp per write and let the latest event win, rather than hard-coding precedence in the hook.

Default set: **`SessionStart` + `UserPromptSubmit` + `Stop` + `SessionEnd` + `Notification` + `PostToolUse` + `ElicitationResult`.** `PostToolUse` and `ElicitationResult` are part of the default set: they flip `waiting`→`working` the instant a permission is granted or an elicitation is answered, instead of waiting for the next `Stop`. `PreToolUse` remains pure polish and is the only optional tool hook.

---

## 4. Implementation notes

### Invocation pattern

Have every hook throw its mapped **ccs status** as the subcommand argument; `ccs` reads the JSON from stdin and resolves tmux from its own env:

```sh
ccs hook active      # mapped from SessionStart; JSON arrives on stdin; tmux from $TMUX_PANE
```

`ccs hook <status>` flow:

1. Validate the status arg (`active`/`working`/`idle`/`waiting`/`ended`); an unknown value is a silent no-op.
2. Read all of stdin (the JSON). Parse `session_id`, `cwd`, plus the fields used for the name (`prompt`/`session_title`) and the idle_prompt refinement (`notification_type`).
3. Read tmux location from env (`$TMUX_PANE`, `$TMUX`) and resolve via `tmux display-message -p -t "$TMUX_PANE" …` if available.
4. Upsert the session record + status into the `ccs` store.
5. **Always `exit 0`** (see below), even on internal error, and produce **no stdout** unless you deliberately want to inject context.

Go skeleton:

```go
func runHook(statusArg string) { // statusArg is a ccs status ("working"…), not an event name
    // Never let a panic or error reach a non-zero exit.
    defer func() { _ = recover(); os.Exit(0) }()

    status, ok := parseStatus(statusArg) // active/working/idle/waiting/ended
    if !ok {
        return // unknown status → silent no-op
    }

    var p struct {
        SessionID      string          `json:"session_id"`
        Cwd            string          `json:"cwd"`
        HookEventName  string          `json:"hook_event_name"`
        Source         string          `json:"source"`          // SessionStart
        Prompt         string          `json:"prompt"`          // UserPromptSubmit
        ToolName       string          `json:"tool_name"`       // Pre/PostToolUse
        ToolInput      json.RawMessage `json:"tool_input"`      // Pre/PostToolUse
        StopReason     string          `json:"stop_reason"`     // Stop
        StopHookActive bool            `json:"stop_hook_active"`// Stop
        Reason         string          `json:"reason"`          // SessionEnd
        Message        string          `json:"message"`         // Notification
        NotificationType string        `json:"notification_type"`
    }
    b, _ := io.ReadAll(os.Stdin)
    _ = json.Unmarshal(b, &p) // tolerate partial/empty stdin

    // The one Claude-specific refinement, confined to the hook boundary:
    if status == "waiting" && p.NotificationType == "idle_prompt" {
        status = "idle"
    }

    loc := resolveTmuxLocation() // reads $TMUX_PANE etc.; ok if empty

    _ = store.Upsert(record{
        ID:     p.SessionID,
        Path:   p.Cwd,
        Status: status,
        Tmux:   loc,
        // set Name from p.Prompt (else p.SessionTitle) on first sight
    })
    // exit 0 via deferred recover/os.Exit
}
```

### Exit-code semantics (verified)

- **Exit 0:** "no objection", action proceeds. For `UserPromptSubmit`, `UserPromptExpansion`, and `SessionStart`, **stdout is injected into Claude's context.** For other events stdout is parsed as structured JSON if it is JSON; otherwise it is shown in the transcript. → `ccs` should **print nothing** to stdout to avoid polluting the agent's context.
- **Exit 2:** "blocking error". **stderr is fed back to Claude** as feedback, stdout/JSON ignored. Effect is per-event: `PreToolUse` blocks the tool, `UserPromptSubmit` rejects the prompt, `Stop` prevents stopping (loops Claude), etc. For `SessionStart`, `SessionEnd`, `Notification` and similar, exit 2 cannot block — it just shows stderr to the user and continues. → `ccs` must **never exit 2**.
- **Any other non-zero (1, 3+):** non-blocking error for most events; the transcript shows a `<hook name> hook error` notice with the first stderr line, full stderr to the debug log. Harmless-ish but noisy. → still avoid.
- **Bottom line:** `ccs` hooks must be fast, side-effect-only, silent on stdout, and **always exit 0**. Swallow internal errors (optionally log to a `ccs`-owned file or stderr only when debugging) so they never interrupt the agent.

### Advanced stdout JSON (optional, not needed for tracking)

On exit 0, a hook may print a JSON object on stdout for structured control. Relevant fields (do not invent others):

- Universal: `continue` (bool; `false` stops Claude), `stopReason` (shown to user when `continue:false`), `suppressOutput` (bool; hide stdout from transcript), `systemMessage` (warning to user).
- `hookSpecificOutput` (must include `hookEventName`):
  - `SessionStart`: `additionalContext` (string added to context), `sessionTitle`, `watchPaths`, `reloadSkills`, `initialUserMessage`.
  - `UserPromptSubmit`: `additionalContext`, `sessionTitle`.
  - `PreToolUse`: `permissionDecision` (`allow`/`deny`/`ask`/`defer`), `permissionDecisionReason`, `updatedInput`.
- Top-level `decision: "block"` + `reason`: used by `PostToolUse`, `Stop`, `SubagentStop`, etc.

`ccs` does **not** need any of these for lifecycle tracking. If `ccs` ever wants to inject the tmux location into the agent's context, it could emit `{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"tmux: <sess>:<win>.<pane>"}}` on `SessionStart`/`UserPromptSubmit` — but default to printing nothing.

### Corrected / annotated example config

Place in `~/.claude/settings.json` (global, all projects) or `.claude/settings.json` (per project). Use the absolute path to the `ccs` binary, or rely on `$PATH`. Matchers are letters-only literals here, so no regex surprises.

```json
{
  "hooks": {
    "SessionStart": [
      {
        "matcher": "",
        "hooks": [
          { "type": "command", "command": "ccs", "args": ["hook", "active"] }
        ]
      }
    ],
    "UserPromptSubmit": [
      {
        "hooks": [
          { "type": "command", "command": "ccs", "args": ["hook", "working"] }
        ]
      }
    ],
    "Stop": [
      {
        "hooks": [
          { "type": "command", "command": "ccs", "args": ["hook", "idle"] }
        ]
      }
    ],
    "SessionEnd": [
      {
        "hooks": [
          { "type": "command", "command": "ccs", "args": ["hook", "ended"] }
        ]
      }
    ],
    "Notification": [
      {
        "matcher": "",
        "hooks": [
          { "type": "command", "command": "ccs", "args": ["hook", "waiting"] }
        ]
      }
    ]
  }
}
```

Optional extra granularity — mark the session `working` the moment a tool *starts* (`PostToolUse`→`working` is already in the default set above; matches all tools, not just `Bash`):

```json
{
  "hooks": {
    "PreToolUse": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "working"] } ] }
    ]
  }
}
```

Notes on the config:

- The proposed `SessionStart` matcher `"startup|resume"` is valid but I **broadened it to `""`** so `clear`/`compact` keep the session tracked. `ccs` reads `source` from JSON if it needs to branch.
- The proposed `PreToolUse` matcher `"Bash"` is correct, but I made the optional tool hooks match `""` (all tools) since "running a tool" status shouldn't be Bash-only.
- `type` must be `"command"`. Adding `"args": []` switches to **exec form** (no shell, no profile sourcing) and avoids the documented "JSON validation failed" pitfall where a non-interactive shell profile prints to stdout. Since `ccs` itself reads stdin and is invoked as a bare command, exec form is a safe hardening:
  ```json
  { "type": "command", "command": "ccs", "args": ["hook", "active"] }
  ```
- Test any hook manually before shipping:
  ```sh
  echo '{"session_id":"t1","cwd":"'$PWD'","source":"startup"}' | ccs hook active
  echo $?   # must be 0
  ```
- Default command-hook timeout is 600s, but `UserPromptSubmit` lowers it to 30s. `ccs` hooks should finish in milliseconds, so this is a non-issue as long as the store write is local/fast.

### Gotchas to design around

- Hooks for an event run **in parallel** and duplicate commands are deduped; don't assume ordering between events.
- `Stop` fires on **every turn end**, not only task completion, and does **not** fire on user interrupts (Esc). Treat `idle` as "turn finished", not "task done".
- If `ccs` ever blocks on `Stop` (it should not), respect `stop_hook_active`: exit 0 when it's `true` to avoid the 8-iteration block cap.
- `Notification` `notification_type` is the signal for the "waiting" sub-states; `idle_prompt` ≈ idle/awaiting-prompt, `permission_prompt` ≈ blocked on approval.
- API-error turn ends fire `StopFailure`, not `Stop`. If `ccs` wants to flag errored sessions, add a `StopFailure` hook → status `error`.

---

## 5. Resolving the `waiting` status — permission grants & elicitation responses

> Answers: *"Is there a Claude Code hook for when I **granted permission** or **provided the asked-for info**, so I can move a session out of `waiting`?"* All events, field names, and the firing order below were verified against the current reference (June 2026) — they appear in the canonical hooks lifecycle table.

A session enters `waiting` from a `Notification`:

| `notification_type` | What the user is being asked | Also signalled by |
|---|---|---|
| `permission_prompt` | approve/deny a tool call | the `PermissionRequest` event (fires at the same moment) |
| `elicitation_dialog` | fill in input an MCP server requested | the `Elicitation` event |
| `idle_prompt` | nothing pending — type your next prompt | — |

### There is no "permission granted" hook

Claude Code does **not** emit an event when the user clicks *allow*. The only permission-path event is **`PermissionRequest`**, and it fires *"when a permission dialog **appears**"* — i.e. **before the user decides** (its purpose is to let a hook auto-allow/deny). So `PermissionRequest` marks *entering* `waiting`, never leaving it.

Instead, `ccs` infers "the user dealt with it" from the **next lifecycle event** for that session. The verified order around a tool call is:

```
PreToolUse → PermissionRequest (dialog appears = waiting) → [user grants] → PostToolUse / PostToolUseFailure → PostToolBatch
```

So the events that **clear `waiting`** are:

| User action | Hook that fires next | Suggested status |
|---|---|---|
| **Granted permission** (tool then runs) | `PostToolUse` (*"after a tool call succeeds"*), or `PostToolUseFailure` if it errored; `PostToolBatch` after a parallel batch resolves | `working` / `running-tool` |
| **Provided requested info** (MCP elicitation) | `ElicitationResult` — *"after a user responds to an MCP elicitation, before the response is sent back to the server"*; carries `action` = `accept`/`decline`/`cancel` | `working` (tool resumes → `running-tool`) |
| **Answered an `idle_prompt`** with a new message | `UserPromptSubmit` | `working` |
| **Did nothing / Claude finished or was interrupted** | `Stop` (turn ended) | `idle` |

### Caveats

- **`PermissionDenied` is not a manual-deny signal.** It fires *"when a tool call is denied by the **auto mode classifier**"* — i.e. in auto/`dontAsk` modes, **not** when a human clicks "No" in the interactive dialog. A manual deny gives Claude feedback and the turn continues, so the next event is simply whatever Claude does next (another tool, or `Stop`). Don't rely on `PermissionDenied` to detect a human decline.
- `Notification` also emits `elicitation_complete` / `elicitation_response` and `auth_success`. These are Notification-channel signals that the elicitation/auth flow finished — redundant with `ElicitationResult`, but available if you'd rather key off the `Notification` event you already subscribe to.

### What to add to `ccs`

The existing **"latest event wins"** rule (§3) already does the right thing — *provided `ccs` subscribes to the resolving events.* The minimal set (`SessionStart`/`UserPromptSubmit`/`Stop`/`SessionEnd`/`Notification`) clears a `permission_prompt` wait only on the next `Stop` or `UserPromptSubmit`; it can't tell that a tool just resumed. To flip `waiting` → `working` **the moment** permission is granted or info is provided, add:

- **`PostToolUse`** (and optionally `PostToolUseFailure` / `PostToolBatch`) → permission was granted, tool ran → `working`/`running-tool`.
- **`ElicitationResult`** → requested info provided → `working`.

Both are side-effect-only like every other `ccs` hook: read stdin, upsert with a fresh timestamp, print nothing, **always `exit 0`**.

```json
{
  "hooks": {
    "PostToolUse": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "working"] } ] }
    ],
    "ElicitationResult": [
      { "matcher": "", "hooks": [ { "type": "command", "command": "ccs", "args": ["hook", "working"] } ] }
    ]
  }
}
```

> Matcher fields: `PostToolUse` matches on `tool_name`, `ElicitationResult` matches on the **MCP server name**. Omit / `""` = all tools / all servers. Both are part of the **default** hook set (§3) — they give sub-second `waiting`→`working` transitions and the per-tool / per-elicitation overhead is negligible.
