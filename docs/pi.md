# Pi Extension Integration

Research grounding for Pi support in `ccs`.

Pi extensions are TypeScript modules that export a default factory function receiving `ExtensionAPI`. Pi auto-discovers global extensions from `~/.pi/agent/extensions/*.ts` and project extensions from `.pi/extensions/*.ts`. Auto-discovered extensions can be hot-reloaded with `/reload`.

`ccs` uses a copyable extension file at `pi/ccs.ts`. The extension is intentionally small: it listens to Pi lifecycle events and shells out to the existing `ccs hook` entrypoint.

## Install

Build or install `ccs`, then make sure the `ccs` binary is on the `PATH` used to launch Pi.

Copy the extension into Pi's global extension directory:

```sh
mkdir -p ~/.pi/agent/extensions
cp pi/ccs.ts ~/.pi/agent/extensions/ccs.ts
```

Restart Pi or run `/reload` in an existing Pi session.

For a one-off test without copying:

```sh
pi -e ./pi/ccs.ts
```

## Event mapping

| Pi event | `ccs` invocation | Meaning |
|---|---|---|
| `before_agent_start` | `ccs hook working` | User submitted a prompt and the agent is starting work. |
| `agent_end` | `ccs hook idle` | The agent finished the turn and is waiting for the next prompt. |
| `session_shutdown` except `reload` | `ccs hook ended` | Pi is quitting or replacing the session; remove the row. |
| `session_shutdown` with `reason: "reload"` | no call | Keep the row while Pi reloads extensions. |

## Payload

The extension sends JSON on stdin to `ccs hook`:

```json
{
  "agent": "pi",
  "session_id": "<pi session id>",
  "transcript_path": "<pi session file path, when persisted>",
  "cwd": "<project directory>",
  "source": "before_agent_start",
  "model": "<provider/model when available>",
  "prompt": "<submitted user prompt, on working events>"
}
```

`ccs` captures tmux identity from the subprocess environment, not from this JSON. Launch Pi inside tmux so `TMUX_PANE` is present.

## Smoke test

Inside tmux:

```sh
pi -e ./pi/ccs.ts
```

Submit a prompt. In another shell, run:

```sh
ccs list --format json
```

Expected: one row has:

- `"agent": "pi"`
- `"status": "working"` while Pi is processing, then `"idle"` after the turn ends
- `"in_tmux": true` and tmux pane fields when Pi was launched inside tmux

Quit Pi or switch sessions, then run:

```sh
ccs list --format json
```

Expected: the Pi row is removed. Running `/reload` should not remove the row by itself.

## Troubleshooting

- If no Pi row appears, verify `ccs` is on the same `PATH` used to launch Pi:
  ```sh
  command -v ccs
  ```
- If `in_tmux` is false, launch Pi from inside tmux and verify:
  ```sh
  echo "$TMUX_PANE"
  ```
- The extension is silent by design. A missing or failing `ccs` command must not disrupt Pi.
- Pi-specific waiting-for-input states are not tracked in this version. Pi sessions move between `working`, `idle`, and removed.
