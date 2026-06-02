# DuckDB in Go

Storage engine notes for **ccs** (Claude Code Sessions). Covers the Go driver, install,
usage patterns for the session-tracking workload, the single-writer concurrency model and how it
interacts with short-lived hook processes, and where to put the DB file on Unix.

> All version/API facts below were verified against current docs/source on 2026-06-02.

---

## 1. Go driver choice

**Use `github.com/duckdb/duckdb-go/v2`** — this is the current, canonical driver.

### The repo moved — do not use the old import path for new code

The widely-referenced driver `github.com/marcboeker/go-duckdb` **moved to
`github.com/duckdb/duckdb-go` starting with `v2.5.0`** (it is now the official DuckDB-org driver).
The old module is explicitly deprecated — its `go.mod` header reads:

```
// Deprecated: This module has moved to github.com/duckdb/duckdb-go.
// See https://github.com/duckdb/duckdb-go for migration instructions.
module github.com/marcboeker/go-duckdb/v2
```

The old module is frozen at `v2.4.0`; all newer releases ship under the new path. The task brief
asked to confirm `marcboeker/go-duckdb/v2` — that path still resolves and the API is identical, but
**ccs should depend on `github.com/duckdb/duckdb-go/v2`** to keep getting updates. (If you ever pull
the old path, migrate with `gofmt -w -r '"github.com/marcboeker/go-duckdb/v2" -> "github.com/duckdb/duckdb-go/v2"' .`)

### Confirmed facts

| Property | Value |
|---|---|
| Import path / module | `github.com/duckdb/duckdb-go/v2` |
| Major version | `v2` |
| Latest release (2026-06-02) | `v2.10503.0` (2026-05-21), bundles **DuckDB v1.5.3** |
| `database/sql` driver name | `"duckdb"` |
| Implements `database/sql`? | **Yes** — "The DuckDB driver conforms to the built-in `database/sql` interface." |
| Minimum Go version | **Go 1.24.0** (from the module's `go.mod`: `go 1.24.0`) |
| CGO | **Required** — `CGO_ENABLED=1` and a C toolchain |
| DuckDB native lib | **Precompiled, statically linked** into your binary |

### CGO / toolchain reality (plan for this in CI and docs)

- **`CGO_ENABLED=1` is mandatory.** The driver is C bindings around DuckDB. With CGO off you get an
  `undefined: conn` build error.
- **A C toolchain must be present** (gcc/clang). On Ubuntu CI:
  `sudo apt-get update && sudo apt-get install build-essential`. On macOS the Xcode Command Line
  Tools (`xcode-select --install`) provide clang.
- **Static lib is bundled — no separate DuckDB install needed.** Prebuilt libraries are vendored as
  indirect modules (`github.com/duckdb/duckdb-go-bindings/lib/<os>-<arch>`) and statically linked,
  so the final binary has no runtime DuckDB dependency.
- **Bundled platforms:** `darwin/amd64`, `darwin/arm64`, `linux/amd64`, `linux/arm64`,
  `windows/amd64`. (FreeBSD prebuilts were dropped in v2 — you'd build the static lib yourself.)
  For ccs this is fine: a tmux-based dev tool targets exactly macOS + Linux on amd64/arm64.
- **Cross-compilation caveat:** the Go compiler **auto-disables CGO when cross-compiling**. To
  cross-compile you must supply a cross C compiler:
  `CC=<cross-cc> CGO_ENABLED=1 go build ...`. **Recommendation: build ccs natively per target**
  (native macОS runner + native Linux runners) rather than cross-compiling, to avoid CGO toolchain pain.
- **First builds are slow.** The bundled DuckDB static archive is large, so the first `go build`
  that compiles/links it can take on the order of a minute (cached afterward). Expect slow cold CI
  builds and cache the Go build cache.

---

## 2. Install

```sh
go get github.com/duckdb/duckdb-go/v2
```

Register the driver with `database/sql` via a blank import, then `sql.Open("duckdb", <path>)`:

```go
import (
    "database/sql"

    _ "github.com/duckdb/duckdb-go/v2" // registers the "duckdb" driver
)

// File-backed DB (created if absent). Empty string => in-memory.
db, err := sql.Open("duckdb", "/home/user/.local/share/ccs/sessions.db")
```

You can append DuckDB config as a query string, e.g.
`sql.Open("duckdb", "/path/sessions.db?access_mode=READ_WRITE&threads=2")`.

For the **direct (non-`database/sql`) connector** used by the Appender, import without the blank
underscore and use `duckdb.NewConnector(...)` (see §3).

---

## 3. Usage patterns for ccs

ccs has two very different access shapes:

1. **Hook process (writer):** very short-lived. On every Claude Code lifecycle event it does
   `open → one INSERT/UPSERT → close`. Latency-sensitive, runs frequently, possibly concurrently.
2. **List/jump command (reader):** short-lived, reads all rows, optionally formats as JSON/fzf text.

### Open a file-backed DB and create the schema

```go
db, err := sql.Open("duckdb", dbPath) // dbPath from §4
if err != nil {
    return err
}
defer db.Close()

// Optional but recommended for the short-lived writer: cap pool churn.
db.SetMaxOpenConns(1)

_, err = db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS sessions (
    session_id   VARCHAR PRIMARY KEY,   -- agent session id (Claude Code session_id today)
    agent        VARCHAR NOT NULL,      -- agent kind; keep generic ("claude-code", future agents)
    status       VARCHAR NOT NULL,      -- e.g. "running", "idle", "ended"
    tmux_session VARCHAR,
    tmux_window  VARCHAR,
    tmux_pane    VARCHAR,
    cwd          VARCHAR,
    started_at   TIMESTAMP,
    updated_at   TIMESTAMP NOT NULL
)`)
```

> Keep columns agent-agnostic (the `agent` column discriminates Claude Code vs future agents).
> DuckDB enforces `PRIMARY KEY` uniqueness, which is what makes the UPSERT below work.

### INSERT / UPSERT (the hook write path)

DuckDB supports standard `INSERT ... ON CONFLICT ... DO UPDATE` (Postgres-style upsert). This is the
right tool for the hook: a status event should create the row if new, or update the existing row.

```go
const upsert = `
INSERT INTO sessions
    (session_id, agent, status, tmux_session, tmux_window, tmux_pane, cwd, started_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (session_id) DO UPDATE SET
    status       = excluded.status,
    tmux_session = excluded.tmux_session,
    tmux_window  = excluded.tmux_window,
    tmux_pane    = excluded.tmux_pane,
    cwd          = excluded.cwd,
    updated_at   = excluded.updated_at`

_, err = db.ExecContext(ctx, upsert,
    sessionID, agent, status, tmuxSession, tmuxWindow, tmuxPane, cwd, startedAt, time.Now().UTC())
```

Alternatives DuckDB also accepts: `INSERT OR REPLACE INTO sessions VALUES (...)` (simpler, but
replaces the whole row so you lose `started_at` unless you re-supply it) and `MERGE INTO` (overkill
here). **Recommendation: `INSERT ... ON CONFLICT DO UPDATE`** — it preserves untouched columns and
maps cleanly onto "create-or-update on each hook event."

### SELECT (the list path)

```go
rows, err := db.QueryContext(ctx, `
    SELECT session_id, agent, status, tmux_session, tmux_window, tmux_pane, cwd, updated_at
    FROM sessions
    ORDER BY updated_at DESC`)
if err != nil {
    return err
}
defer rows.Close()

for rows.Next() {
    var s Session
    if err := rows.Scan(&s.SessionID, &s.Agent, &s.Status, &s.TmuxSession,
        &s.TmuxWindow, &s.TmuxPane, &s.Cwd, &s.UpdatedAt); err != nil {
        return err
    }
    // ... format for fzf / append to JSON slice
}
return rows.Err()
```

### Prepared statements

For a single write per process there's little benefit, but if a hook ever batches writes, prepare
once and reuse:

```go
stmt, err := db.PrepareContext(ctx, upsert)
if err != nil {
    return err
}
defer stmt.Close()
for _, e := range events {
    if _, err := stmt.ExecContext(ctx, /* args... */); err != nil {
        return err
    }
}
```

### Appender API (fast bulk insert) — probably **not needed** for ccs

DuckDB's Appender is the fast path for bulk loading and is much faster than per-row `INSERT`.
**It is not relevant to ccs's one-row-per-hook write pattern, and it does not do upserts** (it only
appends). Documented here for completeness:

```go
import "github.com/duckdb/duckdb-go/v2"

connector, err := duckdb.NewConnector("/path/sessions.db", nil)
if err != nil { /* ... */ }
defer connector.Close()

conn, err := connector.Connect(context.Background())
if err != nil { /* ... */ }
defer conn.Close()

appender, err := duckdb.NewAppenderFromConn(conn, "" /* schema */, "sessions")
if err != nil { /* ... */ }
for _, r := range batch {
    if err := appender.AppendRow(r.ID, r.Agent /* , ... */); err != nil { /* ... */ }
}
if err := appender.Close(); err != nil { /* ... */ } // Close() flushes — must be called
```

### Closing — always close everything

`database/sql` cleanup: `defer db.Close()`, `defer rows.Close()` (or drain `rows.Next()` to
`false`), `defer stmt.Close()`. For the Appender path: `appender.Close()` **flushes** buffered rows
and must be called, plus `conn.Close()` and `connector.Close()`. Leaks here can keep the file lock
held — see below.

---

## 4. Concurrency model — the important part for ccs

DuckDB is **single-process, single-writer** and coordinates cross-process access with **OS file
locks**. From the DuckDB docs:

- In read-write mode, **"one process can both read and write to the database."**
- In read-only mode, **"multiple processes can read from the database, but no processes can write."**
- **"DuckDB handles concurrent database access requests using file locks. Exercise extra caution
  when accessing a DuckDB database file in a shared directory."**
- Within a single process, conflicting transactions fail: *"any transactions that modify the same
  rows at the same time will cause a transaction conflict error"* — the recommended workaround is to
  **rerun the transaction**.

### What this means for the hook write path (open → write → close)

This is the real risk for ccs: **multiple Claude Code agents fire hooks concurrently**, each
spawning a short-lived ccs process that wants to open the *same* `sessions.db` in read-write mode.
Because the writer takes an exclusive file lock, a second writer that arrives while the first holds
the lock will **fail to open** (lock conflict), not queue.

**Recommended pattern for ccs:**

1. **Keep writer connections as short as possible.** `open → upsert → Close()` immediately, so the
   exclusive lock is held for milliseconds. Set `db.SetMaxOpenConns(1)`.
2. **Retry on lock contention with backoff.** Wrap `sql.Open`/`db.Ping`/first `Exec` in a small
   retry loop (e.g. 5 attempts, 20–100 ms jittered backoff). This is the same "rerun the
   transaction" guidance applied at the process-open level and is the simplest robust fix for two
   hooks racing.

   ```go
   func openWithRetry(ctx context.Context, path string) (*sql.DB, error) {
       var lastErr error
       for i := 0; i < 5; i++ {
           db, err := sql.Open("duckdb", path)
           if err == nil {
               if pingErr := db.PingContext(ctx); pingErr == nil {
                   return db, nil
               } else {
                   db.Close()
                   lastErr = pingErr
               }
           } else {
               lastErr = err
           }
           time.Sleep(time.Duration(20+rand.Intn(80)) * time.Millisecond)
       }
       return nil, lastErr
   }
   ```

3. **Readers can use read-only mode** to avoid taking the write lock at all:
   `sql.Open("duckdb", path+"?access_mode=READ_ONLY")`. Multiple readers coexist; a reader will not
   block on (or block) the writer's lock the way a second writer would. Use this for the
   `ccs list`/jump path.
4. **Checkpoint/WAL:** DuckDB writes a `<db>.wal` alongside the file and checkpoints into the main
   file automatically (notably on clean shutdown / `Close()`). Because each hook process closes
   immediately, the WAL stays small and gets folded in on close — no manual `CHECKPOINT` needed for
   ccs's tiny workload. (You *can* call `CHECKPOINT;` explicitly if you ever want to force it.)

> **If lock contention proves painful** (many agents, very chatty hooks), the cleanest alternative
> is to funnel all writes through **one long-lived ccs daemon** that owns the single writer
> connection, with hooks talking to it over a Unix socket. Start simple (short connections + retry);
> only add the daemon if measurements show contention.

---

## 5. Storage location (Unix-native)

**Recommendation: put the persistent DB at `$XDG_DATA_HOME/ccs/sessions.db`, defaulting to
`~/.local/share/ccs/sessions.db`.** Follow the
[XDG Base Directory Specification](https://specifications.freedesktop.org/basedir-spec/latest/).

### Why `data`, and the `data` vs `state` debate

XDG defines four user dirs (verified defaults and purposes):

| Var | Default | Purpose (per spec) |
|---|---|---|
| `XDG_DATA_HOME` | `$HOME/.local/share` | "user-specific **data files**" |
| `XDG_STATE_HOME` | `$HOME/.local/state` | "user-specific **state files**" — *history/logs, recently-used, app state that survives restart but isn't portable/important* |
| `XDG_CONFIG_HOME` | `$HOME/.config` | "user-specific **configuration** files" |
| `XDG_CACHE_HOME` | `$HOME/.cache` | "user-specific **non-essential (cached)** data files" |

- **Not config** (`$XDG_CONFIG_HOME`): the DB is generated runtime content, not hand-editable
  settings. ccs config (e.g. preferred keybinding) would go in `~/.config/ccs/`.
- **Not cache** (`$XDG_CACHE_HOME`): cache may be deleted at any time; losing the session registry
  would be annoying and lose history. The DB is not regenerable from elsewhere.
- **`data` vs `state`:** This is a genuine judgement call. By the strict reading of the spec, a
  registry of "actions history / recently used / current app state that survives restart" matches
  **`XDG_STATE_HOME`** (`~/.local/state`) quite well — ccs's `sessions.db` is essentially live
  session state plus history. Either is defensible.
  **Recommendation: use `XDG_DATA_HOME` (`~/.local/share/ccs/`).** Reasons: (a) `data` is far more
  widely supported by tooling and user expectation, (b) Go's stdlib has no `state` helper so you'd
  hand-roll the path anyway, (c) the registry is the application's primary persistent artifact, not
  a throwaway. If you want to be a purist, `~/.local/state/ccs/sessions.db` is acceptable — just
  pick one and document it.

### Resolving the path in Go

Go's `os` package has **no `UserDataDir`/`UserStateDir`** — only `UserConfigDir`, `UserCacheDir`,
`UserHomeDir`. And `os.UserConfigDir()` returns `$XDG_CONFIG_HOME` (config, not data) on Linux and
`$HOME/Library/Application Support` on macOS — **not what we want** for a data DB. So resolve
`XDG_DATA_HOME` manually:

```go
// dataDir returns the ccs data directory, honoring XDG_DATA_HOME,
// defaulting to ~/.local/share/ccs. Creates it if missing.
func dataDir() (string, error) {
    base := os.Getenv("XDG_DATA_HOME")
    if base == "" {
        home, err := os.UserHomeDir() // $HOME on Unix incl. macOS
        if err != nil {
            return "", err
        }
        base = filepath.Join(home, ".local", "share")
    }
    dir := filepath.Join(base, "ccs")
    if err := os.MkdirAll(dir, 0o755); err != nil { // ensure dir exists
        return "", err
    }
    return dir, nil
}

func dbPath() (string, error) {
    dir, err := dataDir()
    if err != nil {
        return "", err
    }
    return filepath.Join(dir, "sessions.db"), nil
}
```

Notes:
- **Always honor `$XDG_DATA_HOME` first**, fall back to `~/.local/share`. (If you choose `state`
  instead, swap to `os.Getenv("XDG_STATE_HOME")` with `~/.local/state` fallback — same shape.)
- **`os.UserHomeDir()`** returns `$HOME` on both Linux and macOS — correct for the fallback.
- **`os.MkdirAll(dir, 0o755)`** — create the directory tree; `0o755` (user rwx, others rx) is the
  conventional perm for a user data dir. `MkdirAll` is a no-op if it already exists.
- **macOS reality:** macOS has no XDG by default, and `os.UserConfigDir`/`UserCacheDir` point at
  `~/Library/...`. But **following XDG on macOS anyway is common and totally fine for a
  Unix-flavored CLI** (ripgrep, neovim, gh-style tools do it). For a tmux-centric dev tool, putting
  the DB at `~/.local/share/ccs/sessions.db` on macOS too keeps behavior uniform and discoverable;
  if `XDG_DATA_HOME` is set (some macOS users do set it), you'll honor it automatically.
