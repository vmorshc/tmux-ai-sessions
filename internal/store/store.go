// Package store persists tracked sessions in a single DuckDB file.
package store

import (
	"context"
	"database/sql"
	"math/rand"
	"time"

	"ccs/internal/session"

	_ "github.com/duckdb/duckdb-go/v2" // registers the "duckdb" driver
)

const maxOpenRetries = 5

// Store wraps a DuckDB connection for the ccs sessions table.
type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
	session_id        VARCHAR PRIMARY KEY,
	agent             VARCHAR NOT NULL,
	name              VARCHAR,
	status            VARCHAR NOT NULL,
	cwd               VARCHAR,
	tmux_session_id   VARCHAR,
	tmux_session_name VARCHAR,
	tmux_window_id    VARCHAR,
	tmux_window_index VARCHAR,
	tmux_window_name  VARCHAR,
	tmux_pane_id      VARCHAR,
	tmux_pane_index   VARCHAR,
	in_tmux           BOOLEAN NOT NULL,
	source            VARCHAR,
	model             VARCHAR,
	notification_type VARCHAR,
	transcript_path   VARCHAR,
	started_at        TIMESTAMP,
	updated_at        TIMESTAMP NOT NULL
)`

// Open opens the DB read-write (creating the file + schema), with retry to
// survive lock contention between concurrent hook processes.
func Open(path string) (*Store, error) {
	db, err := openWithRetry(path, false)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// OpenReadOnly opens the DB read-only (for list/show). Readers coexist with
// other readers but can still lose the open race against a writing hook, so
// the same retry-with-backoff is used.
func OpenReadOnly(path string) (*Store, error) {
	db, err := openWithRetry(path, true)
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func openWithRetry(path string, readOnly bool) (*sql.DB, error) {
	dsn := path
	if readOnly {
		dsn = path + "?access_mode=READ_ONLY"
	}
	var lastErr error
	for i := 0; i < maxOpenRetries; i++ {
		db, err := sql.Open("duckdb", dsn)
		if err == nil {
			db.SetMaxOpenConns(1)
			if pingErr := db.Ping(); pingErr == nil {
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

// Close releases the connection (and the DuckDB file lock).
func (s *Store) Close() error { return s.db.Close() }

// selectCols COALESCEs every nullable column to a non-NULL value so scanning into
// plain Go scalars never fails, even if a genuine SQL NULL ever lands in a row
// (external tooling, migrations); the happy path stores empty strings, not NULL.
const selectCols = `session_id, agent,
	COALESCE(name,''), status, COALESCE(cwd,''),
	COALESCE(tmux_session_id,''), COALESCE(tmux_session_name,''), COALESCE(tmux_window_id,''), COALESCE(tmux_window_index,''), COALESCE(tmux_window_name,''),
	COALESCE(tmux_pane_id,''), COALESCE(tmux_pane_index,''), in_tmux,
	COALESCE(source,''), COALESCE(model,''), COALESCE(notification_type,''), COALESCE(transcript_path,''),
	COALESCE(started_at, updated_at), updated_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanSession(sc rowScanner) (session.Session, error) {
	var s session.Session
	err := sc.Scan(
		&s.SessionID, &s.Agent, &s.Name, &s.Status, &s.Cwd,
		&s.TmuxSessionID, &s.TmuxSessionName, &s.TmuxWindowID, &s.TmuxWindowIndex, &s.TmuxWindowName,
		&s.TmuxPaneID, &s.TmuxPaneIndex, &s.InTmux,
		&s.Source, &s.Model, &s.NotificationType, &s.TranscriptPath,
		&s.StartedAt, &s.UpdatedAt,
	)
	return s, err
}

// List returns all sessions: waiting first, then most-recently-updated.
func (s *Store) List(ctx context.Context) ([]session.Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+selectCols+`
		FROM sessions ORDER BY (status = ?) DESC, updated_at DESC`, string(session.Waiting))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []session.Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// upsertSQL implements the three update categories from the design spec:
//   - sticky (first non-empty value wins): agent, name
//   - refresh-when-present (an empty or NULL incoming value preserves the prior one)
//   - unconditional overwrite: status, updated_at
//   - in_tmux: OR (never downgraded once true)
//   - started_at: sticky via plain COALESCE (timestamps are never empty)
const upsertSQL = `
INSERT INTO sessions (
	session_id, agent, name, status, cwd,
	tmux_session_id, tmux_session_name, tmux_window_id, tmux_window_index, tmux_window_name,
	tmux_pane_id, tmux_pane_index, in_tmux,
	source, model, notification_type, transcript_path,
	started_at, updated_at
) VALUES (?,?,?,?,?, ?,?,?,?,?, ?,?,?, ?,?,?,?, ?,?)
ON CONFLICT (session_id) DO UPDATE SET
	agent             = COALESCE(NULLIF(sessions.agent,''), excluded.agent),
	name              = COALESCE(NULLIF(sessions.name,''), excluded.name),
	status            = excluded.status,
	cwd               = COALESCE(NULLIF(excluded.cwd,''), sessions.cwd),
	tmux_session_id   = COALESCE(NULLIF(excluded.tmux_session_id,''), sessions.tmux_session_id),
	tmux_session_name = COALESCE(NULLIF(excluded.tmux_session_name,''), sessions.tmux_session_name),
	tmux_window_id    = COALESCE(NULLIF(excluded.tmux_window_id,''), sessions.tmux_window_id),
	tmux_window_index = COALESCE(NULLIF(excluded.tmux_window_index,''), sessions.tmux_window_index),
	tmux_window_name  = COALESCE(NULLIF(excluded.tmux_window_name,''), sessions.tmux_window_name),
	tmux_pane_id      = COALESCE(NULLIF(excluded.tmux_pane_id,''), sessions.tmux_pane_id),
	tmux_pane_index   = COALESCE(NULLIF(excluded.tmux_pane_index,''), sessions.tmux_pane_index),
	in_tmux           = sessions.in_tmux OR excluded.in_tmux,
	source            = COALESCE(NULLIF(excluded.source,''), sessions.source),
	model             = COALESCE(NULLIF(excluded.model,''), sessions.model),
	notification_type = COALESCE(NULLIF(excluded.notification_type,''), sessions.notification_type),
	transcript_path   = COALESCE(NULLIF(excluded.transcript_path,''), sessions.transcript_path),
	started_at        = COALESCE(sessions.started_at, excluded.started_at),
	updated_at        = excluded.updated_at`

// args returns the positional arguments for upsertSQL in column order.
func args(x session.Session) []any {
	return []any{
		x.SessionID, x.Agent, x.Name, x.Status, x.Cwd,
		x.TmuxSessionID, x.TmuxSessionName, x.TmuxWindowID, x.TmuxWindowIndex, x.TmuxWindowName,
		x.TmuxPaneID, x.TmuxPaneIndex, x.InTmux,
		x.Source, x.Model, x.NotificationType, x.TranscriptPath,
		x.StartedAt, x.UpdatedAt,
	}
}

// Upsert inserts or updates a session. When the session is in tmux with a non-empty
// pane id, it first evicts any other session bound to that pane (newest-per-pane
// wins) inside one transaction; otherwise it is the plain single-statement upsert.
// The Go gate is load-bearing: non-tmux rows store an empty (never NULL) pane id, so
// an ungated DELETE keyed on tmux_pane_id would wipe every other non-tmux row.
func (s *Store) Upsert(ctx context.Context, x session.Session) error {
	if x.InTmux && x.TmuxPaneID != "" {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback() // no-op after Commit
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM sessions WHERE tmux_pane_id = ? AND session_id <> ?`,
			x.TmuxPaneID, x.SessionID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, upsertSQL, args(x)...); err != nil {
			return err
		}
		return tx.Commit()
	}
	_, err := s.db.ExecContext(ctx, upsertSQL, args(x)...)
	return err
}

// Get returns one session by id.
func (s *Store) Get(ctx context.Context, id string) (session.Session, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+selectCols+` FROM sessions WHERE session_id = ?`, id)
	return scanSession(row)
}

// Remove deletes a session from the registry (does not affect tmux/agent).
func (s *Store) Remove(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE session_id = ?`, id)
	return err
}

// StatusCounts returns how many sessions are waiting and idle — the only two
// numbers the status bar needs (no full-row scan like List()).
func (s *Store) StatusCounts(ctx context.Context) (waiting, idle int, err error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE status = ?),
			COUNT(*) FILTER (WHERE status = ?)
		FROM sessions`, string(session.Waiting), string(session.Idle))
	err = row.Scan(&waiting, &idle)
	return
}
