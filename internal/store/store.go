// Package store is klaigo's local SQLite store.
//
// It holds metadata only (projects, sessions, message timestamps, turn
// durations), the user's own dump text, and an append-only event log.
// Transcript content is never written here.
package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS projects (
  id INTEGER PRIMARY KEY,
  label TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'active',      -- active | parked | killed | done
  note TEXT NOT NULL DEFAULT '',             -- restart condition or kill reason
  state_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  merged_into INTEGER                        -- set when merged into another project
);
CREATE TABLE IF NOT EXISTS project_dirs (
  dir TEXT PRIMARY KEY,
  project_id INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
  harness TEXT NOT NULL,
  session_id TEXT NOT NULL,
  dir TEXT NOT NULL DEFAULT '',
  project_id INTEGER,
  started_at INTEGER NOT NULL,
  last_at INTEGER NOT NULL,
  PRIMARY KEY (harness, session_id)
);
CREATE TABLE IF NOT EXISTS messages (
  harness TEXT NOT NULL,
  uid TEXT NOT NULL,
  session_id TEXT NOT NULL,
  ts INTEGER NOT NULL,
  kind TEXT NOT NULL,                        -- human | agent
  PRIMARY KEY (harness, uid)
);
CREATE INDEX IF NOT EXISTS messages_ts ON messages(ts);
CREATE TABLE IF NOT EXISTS turns (
  harness TEXT NOT NULL,
  uid TEXT NOT NULL,
  session_id TEXT NOT NULL,
  ts INTEGER NOT NULL,
  duration_ms INTEGER NOT NULL,
  PRIMARY KEY (harness, uid)
);
CREATE TABLE IF NOT EXISTS cursors (
  source TEXT PRIMARY KEY,
  pos INTEGER NOT NULL,
  aux TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS claims (
  key TEXT PRIMARY KEY,
  ts INTEGER NOT NULL,
  by TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS events (
  id INTEGER PRIMARY KEY,
  ts INTEGER NOT NULL,
  kind TEXT NOT NULL,
  harness TEXT NOT NULL DEFAULT '',
  session_id TEXT NOT NULL DEFAULT '',
  data TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS events_kind_ts ON events(kind, ts);
CREATE TABLE IF NOT EXISTS dumps (
  id INTEGER PRIMARY KEY,
  night TEXT NOT NULL,
  opened_at INTEGER NOT NULL,
  closed_at INTEGER,
  skipped INTEGER NOT NULL DEFAULT 0,
  body TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS items (
  id INTEGER PRIMARY KEY,
  dump_id INTEGER NOT NULL,
  kind TEXT NOT NULL,                        -- first_step | decision
  text TEXT NOT NULL,
  project_id INTEGER,
  created_at INTEGER NOT NULL,
  resolved_at INTEGER,
  resolution TEXT NOT NULL DEFAULT ''        -- done | dropped
);
`

// columns added after the first schema; each is added when missing.
var columns = []struct{ table, name, decl string }{
	{"projects", "repo_dirty", "INTEGER NOT NULL DEFAULT -1"},     // changed files, -1 = unknown or no repository
	{"projects", "repo_ahead", "INTEGER NOT NULL DEFAULT -1"},     // commits on no remote
	{"projects", "repo_checked_at", "INTEGER NOT NULL DEFAULT 0"},
	{"projects", "repo_worktrees", "INTEGER NOT NULL DEFAULT 0"}, // linked worktrees besides the main one
}

func migrate(db *sql.DB) error {
	for _, c := range columns {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.name).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := db.Exec(`ALTER TABLE ` + c.table + ` ADD COLUMN ` + c.name + ` ` + c.decl); err != nil {
				return err
			}
		}
	}
	return nil
}

type Store struct{ DB *sql.DB }

// Open opens or creates the store. busy bounds how long a write waits for
// another writer; hooks pass a short value so they never stall the harness.
func Open(path string, busy time.Duration) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(%d)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)",
		path, busy.Milliseconds())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	_ = os.Chmod(path, 0o600)
	return &Store{DB: db}, nil
}

func (s *Store) Close() error { return s.DB.Close() }

// Claim records key once. It returns true only for the first caller, which
// is how concurrent sessions agree on "once per night" decisions.
func (s *Store) Claim(key, by string, at time.Time) (bool, error) {
	r, err := s.DB.Exec(`INSERT OR IGNORE INTO claims(key, ts, by) VALUES (?, ?, ?)`, key, at.Unix(), by)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n == 1, nil
}

func (s *Store) HasClaim(key string) bool {
	var one int
	return s.DB.QueryRow(`SELECT 1 FROM claims WHERE key = ?`, key).Scan(&one) == nil
}

// Event appends to the event log.
func (s *Store) Event(at time.Time, kind, harness, session string, data map[string]any) error {
	b, _ := json.Marshal(data)
	if data == nil {
		b = []byte("{}")
	}
	_, err := s.DB.Exec(`INSERT INTO events(ts, kind, harness, session_id, data) VALUES (?, ?, ?, ?, ?)`,
		at.Unix(), kind, harness, session, string(b))
	return err
}

// ProjectForDir returns the project of a directory, creating one labeled
// after the directory's base name when the directory is new. The second
// result is true when the project was created by this call.
func (s *Store) ProjectForDir(dir string, at time.Time) (int64, bool, error) {
	if dir == "" {
		return 0, false, nil
	}
	var id int64
	err := s.DB.QueryRow(`SELECT project_id FROM project_dirs WHERE dir = ?`, dir).Scan(&id)
	if err == nil {
		return s.resolveMerged(id), false, nil
	}
	if err != sql.ErrNoRows {
		return 0, false, err
	}
	label := filepath.Base(dir)
	if label == "." || label == "/" || label == "" {
		label = dir
	}
	r, err := s.DB.Exec(`INSERT INTO projects(label, state, state_at, created_at) VALUES (?, 'active', ?, ?)`,
		label, at.Unix(), at.Unix())
	if err != nil {
		return 0, false, err
	}
	id, _ = r.LastInsertId()
	if _, err := s.DB.Exec(`INSERT OR IGNORE INTO project_dirs(dir, project_id) VALUES (?, ?)`, dir, id); err != nil {
		return 0, false, err
	}
	return id, true, nil
}

func (s *Store) resolveMerged(id int64) int64 {
	for i := 0; i < 8; i++ {
		var into sql.NullInt64
		if s.DB.QueryRow(`SELECT merged_into FROM projects WHERE id = ?`, id).Scan(&into) != nil || !into.Valid {
			return id
		}
		id = into.Int64
	}
	return id
}

// TouchSession records that a session was active in dir at time at.
func (s *Store) TouchSession(harness, session, dir string, at time.Time) error {
	if session == "" {
		return nil
	}
	pid, _, err := s.ProjectForDir(dir, at)
	if err != nil {
		return err
	}
	var p any
	if pid != 0 {
		p = pid
	}
	_, err = s.DB.Exec(`
INSERT INTO sessions(harness, session_id, dir, project_id, started_at, last_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(harness, session_id) DO UPDATE SET
  started_at = MIN(started_at, excluded.started_at),
  last_at    = MAX(last_at, excluded.last_at),
  dir        = CASE WHEN dir = '' THEN excluded.dir ELSE dir END,
  project_id = COALESCE(project_id, excluded.project_id)`,
		harness, session, dir, p, at.Unix(), at.Unix())
	return err
}

// Message records the timestamp of one message; content is never stored.
func (s *Store) Message(harness, uid, session string, at time.Time, kind string) error {
	_, err := s.DB.Exec(`INSERT OR IGNORE INTO messages(harness, uid, session_id, ts, kind) VALUES (?, ?, ?, ?, ?)`,
		harness, uid, session, at.Unix(), kind)
	return err
}

func (s *Store) Turn(harness, uid, session string, at time.Time, d time.Duration) error {
	_, err := s.DB.Exec(`INSERT OR IGNORE INTO turns(harness, uid, session_id, ts, duration_ms) VALUES (?, ?, ?, ?, ?)`,
		harness, uid, session, at.Unix(), d.Milliseconds())
	return err
}

func (s *Store) Cursor(source string) (int64, string) {
	var pos int64
	var aux string
	_ = s.DB.QueryRow(`SELECT pos, aux FROM cursors WHERE source = ?`, source).Scan(&pos, &aux)
	return pos, aux
}

func (s *Store) SetCursor(source string, pos int64, aux string) error {
	_, err := s.DB.Exec(`INSERT INTO cursors(source, pos, aux) VALUES (?, ?, ?)
ON CONFLICT(source) DO UPDATE SET pos = excluded.pos, aux = excluded.aux`, source, pos, aux)
	return err
}

// Tx runs fn inside one transaction; ingestion batches writes this way.
func (s *Store) Tx(fn func(*Store) error) error {
	if _, err := s.DB.Exec(`BEGIN IMMEDIATE`); err != nil {
		return err
	}
	if err := fn(s); err != nil {
		_, _ = s.DB.Exec(`ROLLBACK`)
		return err
	}
	_, err := s.DB.Exec(`COMMIT`)
	return err
}

// GitRoot returns the closest ancestor of dir that holds a .git entry, or
// dir itself. A project is keyed by this directory.
func GitRoot(dir string) string {
	dir = filepath.Clean(dir)
	if dir == "" || dir == "." {
		return ""
	}
	home, _ := os.UserHomeDir()
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			// A linked worktree belongs to the repository that owns it.
			if i := strings.Index(d, string(filepath.Separator)+".claude"+string(filepath.Separator)+"worktrees"+string(filepath.Separator)); i > 0 {
				return d[:i]
			}
			return d
		}
		parent := filepath.Dir(d)
		if parent == d || d == home {
			return dir
		}
		d = parent
	}
}
