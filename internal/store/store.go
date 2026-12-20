package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("not found")
var ErrConflict = errors.New("conflict")

type Store struct {
	db   *sql.DB
	path string
}

const schemaV1 = `
CREATE TABLE IF NOT EXISTS schema_migration (
  version INTEGER PRIMARY KEY,
  applied_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS single_task (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  mode TEXT NOT NULL CHECK (mode IN ('visual', 'source')),
  revision INTEGER NOT NULL DEFAULT 1,
  visual_json TEXT,
  source_path TEXT,
  source_content TEXT,
  archived INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  CHECK ((mode = 'visual' AND visual_json IS NOT NULL AND source_path IS NULL)
      OR (mode = 'source' AND source_path IS NOT NULL AND visual_json IS NULL))
);

CREATE TABLE IF NOT EXISTS plan (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('daily', 'weekly')),
  name TEXT NOT NULL,
  revision INTEGER NOT NULL DEFAULT 1,
  updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS plan_entry (
  id TEXT PRIMARY KEY,
  plan_id TEXT NOT NULL REFERENCES plan(id) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  task_id TEXT REFERENCES single_task(id),
  daily_plan_id TEXT REFERENCES plan(id),
  weekday INTEGER CHECK (weekday IS NULL OR (weekday BETWEEN 0 AND 6)),
  local_time TEXT,
  CHECK ((task_id IS NOT NULL AND daily_plan_id IS NULL)
      OR (task_id IS NULL AND daily_plan_id IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS idx_plan_entry_plan ON plan_entry(plan_id,position,id);

CREATE TABLE IF NOT EXISTS schedule (
  id TEXT PRIMARY KEY,
  plan_id TEXT NOT NULL UNIQUE REFERENCES plan(id) ON DELETE CASCADE,
  enabled INTEGER NOT NULL DEFAULT 1,
  timezone TEXT NOT NULL DEFAULT 'Asia/Shanghai',
  catchup_sec INTEGER NOT NULL DEFAULT 7200,
  last_expanded_at INTEGER NOT NULL,
  revision INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS run (
  id TEXT PRIMARY KEY,
  origin TEXT NOT NULL CHECK (origin IN ('schedule', 'manual', 'overview_ephemeral', 'extra')),
  schedule_id TEXT REFERENCES schedule(id) ON DELETE SET NULL,
  entry_path TEXT,
  scheduled_at INTEGER,
  expires_at INTEGER,
  request_key TEXT,
  snapshot_json TEXT NOT NULL,
  snapshot_hash TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled', 'expired')),
  available_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  finished_at INTEGER
);

CREATE INDEX IF NOT EXISTS run_finished_at ON run(finished_at);

CREATE TABLE IF NOT EXISTS attempt (
  id TEXT PRIMARY KEY,
  run_id TEXT NOT NULL REFERENCES run(id) ON DELETE CASCADE,
  attempt_no INTEGER NOT NULL,
  bundle_id TEXT NOT NULL,
  operation_id TEXT NOT NULL,
  phase TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('preparing', 'running', 'cancelling', 'succeeded', 'failed', 'interrupted', 'cancelled')),
  started_at INTEGER NOT NULL,
  finished_at INTEGER,
  exit_code INTEGER,
  failure_class TEXT,
  evidence_path TEXT
);

CREATE TABLE IF NOT EXISTS step_result (
  attempt_id TEXT NOT NULL REFERENCES attempt(id) ON DELETE CASCADE,
  ordinal INTEGER NOT NULL,
  step_instance_id TEXT NOT NULL,
  task_type TEXT NOT NULL,
  display_name TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('pending', 'running', 'succeeded', 'failed', 'stopped', 'unknown')),
  confidence TEXT NOT NULL CHECK (confidence IN ('high', 'degraded')),
  started_at INTEGER,
  finished_at INTEGER,
  result_json TEXT,
  PRIMARY KEY (attempt_id, ordinal)
);

CREATE TABLE IF NOT EXISTS intervention (
  id TEXT PRIMARY KEY,
  attempt_id TEXT REFERENCES attempt(id) ON DELETE SET NULL,
  ordinal INTEGER,
  kind TEXT NOT NULL,
  occurred_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS incident (
  id TEXT PRIMARY KEY,
  attempt_id TEXT REFERENCES attempt(id) ON DELETE SET NULL,
  update_id TEXT,
  category TEXT NOT NULL,
  severity TEXT NOT NULL,
  summary TEXT NOT NULL,
  evidence_path TEXT,
  created_at INTEGER NOT NULL,
  resolved_at INTEGER
);

CREATE TABLE IF NOT EXISTS device_state (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  state_version INTEGER NOT NULL DEFAULT 1,
  device_state TEXT NOT NULL,
  operation TEXT NOT NULL,
  operation_id TEXT,
  active_attempt_id TEXT,
  keep_alive INTEGER NOT NULL DEFAULT 0,
  grace_until INTEGER,
  reconnect_until INTEGER,
  updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS update_candidate (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('maa', 'apk')),
  identity_hash TEXT NOT NULL,
  manifest_json TEXT NOT NULL,
  first_seen_at INTEGER NOT NULL,
  eligible_at INTEGER NOT NULL,
  status TEXT NOT NULL,
  previous_id TEXT,
  error TEXT,
  updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS setting (
  key TEXT PRIMARY KEY,
  value_json TEXT NOT NULL,
  revision INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS session (
  token_hash TEXT PRIMARY KEY,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  revoked_at INTEGER
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_run_occurrence ON run(schedule_id, entry_path, scheduled_at) WHERE schedule_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_run_request    ON run(request_key) WHERE request_key IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_attempt_no     ON attempt(run_id, attempt_no);
CREATE UNIQUE INDEX IF NOT EXISTS idx_single_active  ON attempt((1)) WHERE status IN ('preparing', 'running', 'cancelling');
CREATE UNIQUE INDEX IF NOT EXISTS idx_update_id      ON update_candidate(kind, identity_hash);
CREATE INDEX IF NOT EXISTS idx_runnable_queue        ON run(status, available_at, expires_at);
CREATE INDEX IF NOT EXISTS idx_active_incidents      ON incident(resolved_at, created_at);
`

func sqliteDSN(dbPath string, readOnly bool) (string, error) {
	if dbPath == ":memory:" {
		return dbPath, nil
	}
	var u *url.URL
	if strings.HasPrefix(dbPath, "file:") {
		parsed, err := url.Parse(dbPath)
		if err != nil {
			return "", err
		}
		u = parsed
	} else {
		abs, err := filepath.Abs(dbPath)
		if err != nil {
			return "", err
		}
		u = &url.URL{Scheme: "file", Path: abs}
	}
	if readOnly {
		// query_only would also prevent VACUUM INTO writing the destination.
		q := u.Query()
		q.Set("mode", "ro")
		q.Add("_pragma", "busy_timeout(5000)")
		u.RawQuery = q.Encode()
	} else if u.RawQuery == "" {
		u.RawQuery = "_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	}
	return u.String(), nil
}

func Open(dbPath string) (*Store, error) {
	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file:") {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o750); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}

	dsn, err := sqliteDSN(dbPath, false)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single writer pool prevents SQLITE_BUSY under concurrent goroutines while supporting WAL reads.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for _, pragma := range []string{
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
	} {
		if _, err := db.ExecContext(ctx, pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("apply pragma %s: %w", pragma, err)
		}
	}
	if dbPath != ":memory:" {
		if _, err := db.ExecContext(ctx, "PRAGMA journal_mode = WAL; PRAGMA synchronous = NORMAL;"); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("enable wal: %w", err)
		}
	}

	s := &Store{db: db, path: dbPath}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.WithTx(ctx, func(tx *sql.Tx) error { return detachAllShallowReferencesTx(ctx, tx) }); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("detach legacy class references: %w", err)
	}
	return s, nil
}

// OpenForBackup opens an existing SQLite database read-only for online VACUUM INTO backups
// without running migrations, legacy rewrites, or ephemeral snapshot GC against a live daemon.
func OpenForBackup(dbPath string) (*Store, error) {
	dsn, err := sqliteDSN(dbPath, true)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite for backup: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	return &Store{db: db, path: dbPath}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) DB() *sql.DB {
	return s.db
}

const schemaV2 = `
CREATE TABLE IF NOT EXISTS active_sequence (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  revision INTEGER NOT NULL DEFAULT 1,
  timezone TEXT NOT NULL DEFAULT 'Asia/Shanghai',
  repeat_mode TEXT NOT NULL DEFAULT 'loop' CHECK (repeat_mode IN ('loop', 'once', 'once_remove')),
  last_expanded_at INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS sequence_block (
  id TEXT PRIMARY KEY,
  position INTEGER NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('single', 'daily', 'weekly', 'date_schedule')),
  ref_id TEXT NOT NULL,
  name TEXT NOT NULL,
  repeat_mode TEXT NOT NULL DEFAULT 'loop' CHECK (repeat_mode IN ('loop', 'once', 'once_remove')),
  start_date TEXT,
  end_date TEXT,
  local_time TEXT,
  weekday INTEGER CHECK (weekday IS NULL OR (weekday BETWEEN 0 AND 6)),
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'active', 'completed')),
  override_json TEXT,
  color_ratio REAL NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS date_schedule_instance (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  start_date TEXT NOT NULL,
  end_date TEXT NOT NULL,
  entries_json TEXT NOT NULL,
  consumed INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_run_sequence_occ ON run(entry_path, scheduled_at) WHERE origin = 'schedule' AND schedule_id IS NULL AND entry_path IS NOT NULL AND scheduled_at IS NOT NULL;
`

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, schemaV1); err != nil {
		return fmt.Errorf("apply schema v1: %w", err)
	}
	now := time.Now().UTC().UnixMilli()
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migration(version, applied_at) VALUES (1, ?)`, now); err != nil {
		return fmt.Errorf("record schema migration: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO device_state(id, state_version, device_state, operation, keep_alive, updated_at)
		VALUES (1, 1, 'off', 'none', 0, ?)
	`, now); err != nil {
		return fmt.Errorf("seed device_state: %w", err)
	}

	// Schema v2 additive migrations (active sequence, default_local_time, plan_entry overrides, date schedules).
	if _, err := s.db.ExecContext(ctx, schemaV2); err != nil {
		return fmt.Errorf("apply schema v2: %w", err)
	}
	for _, alter := range []string{
		`ALTER TABLE active_sequence ADD COLUMN legacy_repeat INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE single_task ADD COLUMN ephemeral INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE plan ADD COLUMN ephemeral INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE single_task ADD COLUMN draft_until INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE plan ADD COLUMN draft_until INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE single_task ADD COLUMN default_local_time TEXT NOT NULL DEFAULT '00:00'`,
		`ALTER TABLE plan_entry ADD COLUMN override_json TEXT`,
		`ALTER TABLE active_sequence ADD COLUMN repeat_mode TEXT NOT NULL DEFAULT 'loop'`,
	} {
		if _, err := s.db.ExecContext(ctx, alter); err != nil && !strings.Contains(err.Error(), "duplicate column name") {
			return fmt.Errorf("apply schema v2 alter (%s): %w", alter, err)
		}
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO active_sequence(id, revision, timezone, last_expanded_at, updated_at)
		VALUES (1, 1, 'Asia/Shanghai', ?, ?)
	`, now, now); err != nil {
		return fmt.Errorf("seed active_sequence: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migration(version, applied_at) VALUES (2, ?)`, now); err != nil {
		return fmt.Errorf("record schema migration v2: %w", err)
	}
	return nil
}

// WithTx executes fn inside a serialized SQLite write transaction.
func (s *Store) WithTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// BackupOnline creates a consistent point-in-time SQLite backup safe under WAL mode.
func (s *Store) BackupOnline(ctx context.Context, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o750); err != nil {
		return err
	}
	if _, err := os.Lstat(destPath); err == nil {
		return fmt.Errorf("backup destination already exists: %s", destPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(destPath), ".backup-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Close(); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", tmp.Name()); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	// Publish atomically without overwriting a concurrent backup.
	return os.Link(tmp.Name(), destPath)
}

func isUniqueErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "constraint failed: UNIQUE")
}
