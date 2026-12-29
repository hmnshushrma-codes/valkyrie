// Package muninn is Valkyrie's memory: the file types it has seen, the
// rules the user confirmed, and a history of every verified copy.
//
// The database is versioned with PRAGMA user_version and marked with an
// application id. Muninn never recreates or overwrites a database it cannot
// read: a corrupt, foreign or newer database is reported and left alone.
package muninn

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// SchemaVersion is the schema this build understands.
const SchemaVersion = 2

// appID marks the file as Valkyrie's ("VKYR").
const appID = 0x564b5952

// FileName is the database's name inside the data folder.
const FileName = "muninn.db"

var (
	// ErrCorrupt means the file is damaged or not a database. It was not changed.
	ErrCorrupt = errors.New("the Muninn database is damaged")
	// ErrTooNew means a newer Valkyrie wrote the database. It was not changed.
	ErrTooNew = errors.New("the Muninn database was written by a newer Valkyrie")
	// ErrNotOurs means the file is some other program's SQLite database.
	ErrNotOurs = errors.New("the file is not a Valkyrie database")
)

// migration upgrades the schema from version-1 to version.
type migration struct {
	version int
	sql     string
}

var migrations = []migration{
	{1, `
CREATE TABLE file_types (
	ext        TEXT PRIMARY KEY,
	category   TEXT NOT NULL,
	origin     TEXT NOT NULL CHECK (origin IN ('builtin', 'rule', 'seen')),
	last_seen  TEXT
);
CREATE TABLE user_rules (
	id           INTEGER PRIMARY KEY,
	kind         TEXT NOT NULL CHECK (kind IN ('ext', 'glob')),
	pattern      TEXT NOT NULL,
	category     TEXT NOT NULL,
	confirmed_at TEXT NOT NULL,
	note         TEXT NOT NULL DEFAULT '',
	UNIQUE (kind, pattern)
);
CREATE TABLE runs (
	id           TEXT PRIMARY KEY,
	started_at   TEXT NOT NULL,
	updated_at   TEXT NOT NULL,
	source       TEXT NOT NULL,
	dest         TEXT NOT NULL,
	manifest_sha TEXT NOT NULL,
	status       TEXT NOT NULL CHECK (status IN ('running', 'finished', 'interrupted', 'undone')),
	copied       INTEGER NOT NULL DEFAULT 0,
	failed       INTEGER NOT NULL DEFAULT 0,
	skipped      INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE history (
	id         INTEGER PRIMARY KEY,
	run_id     TEXT NOT NULL REFERENCES runs (id),
	source     TEXT NOT NULL,
	dest       TEXT NOT NULL,
	hash       TEXT NOT NULL,
	size       INTEGER NOT NULL,
	state      TEXT NOT NULL CHECK (state IN ('present', 'removed', 'changed')),
	copied_at  TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	UNIQUE (run_id, dest)
);
CREATE INDEX history_by_hash ON history (hash) WHERE state = 'present';
`},
	// 2: many more built-in file types (see seedSQL, run after every
	// migration that changes the built-in list).
	{2, `SELECT 1`},
}

// seededAt lists the schema versions after which the built-in file types are
// (re)written.
var seededAt = map[int]bool{1: true, 2: true}

// DB is an open Muninn database.
type DB struct {
	db   *sql.DB
	path string
	now  func() time.Time
}

// Open opens the database at path, creating it only if no file exists there.
// An existing file is checked before anything is written to it.
func Open(path string) (*DB, error) {
	return open(path, migrations)
}

func open(path string, migs []migration) (*DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	info, statErr := os.Stat(path)
	creating := errors.Is(statErr, fs.ErrNotExist)
	switch {
	case statErr != nil && !creating:
		return nil, statErr
	case !creating && !info.Mode().IsRegular():
		return nil, fmt.Errorf("%s is not a file", path)
	case !creating && info.Size() == 0:
		return nil, fmt.Errorf("%w: %s is empty. Move it aside to start a new memory", ErrCorrupt, path)
	}
	if creating {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
	}
	mode := "rw"
	if creating {
		mode = "rwc"
	}
	db, err := sql.Open("sqlite", dsn(path, mode))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	m := &DB{db: db, path: path, now: time.Now}
	if err := m.check(creating, migs); err != nil {
		db.Close()
		return nil, err
	}
	return m, nil
}

// dsn builds a SQLite URI. mode=rw never creates a file.
func dsn(path, mode string) string {
	p := filepath.ToSlash(path)
	p = strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // Windows drive paths: file:///C:/...
	}
	return "file://" + p + "?mode=" + mode + "&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
}

func (m *DB) check(creating bool, migs []migration) error {
	ctx := context.Background()
	if !creating {
		var res string
		if err := m.db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&res); err != nil {
			return fmt.Errorf("%w: %s: %v. It was left as it is; move it aside to start a new memory", ErrCorrupt, m.path, err)
		}
		if res != "ok" {
			return fmt.Errorf("%w: %s: %s. It was left as it is; move it aside to start a new memory", ErrCorrupt, m.path, res)
		}
	}
	var version, id int
	if err := m.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if err := m.db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&id); err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	latest := 0
	for _, mg := range migs {
		latest = max(latest, mg.version)
	}
	switch {
	case id != appID && !(creating && id == 0 && version == 0):
		return fmt.Errorf("%w: %s", ErrNotOurs, m.path)
	case version > latest:
		return fmt.Errorf("%w: %s has schema %d, this Valkyrie knows up to %d. Update Valkyrie; the file was not changed", ErrTooNew, m.path, version, latest)
	case version == latest:
		return nil
	}
	if !creating {
		if err := m.backup(version); err != nil {
			return fmt.Errorf("backing up before upgrade: %w", err)
		}
	}
	return m.migrate(ctx, version, migs)
}

// backup copies the database before an upgrade, never replacing an earlier backup.
func (m *DB) backup(version int) error {
	src, err := os.Open(m.path)
	if err != nil {
		return err
	}
	defer src.Close()
	name := fmt.Sprintf("%s.v%d.bak", m.path, version)
	dst, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		os.Remove(name)
		return err
	}
	if err := dst.Sync(); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}

// migrate applies each step in its own transaction, together with the
// version bump, so a failed step leaves the previous version intact.
func (m *DB) migrate(ctx context.Context, from int, migs []migration) error {
	for _, mg := range migs {
		if mg.version <= from {
			continue
		}
		tx, err := m.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		stmts := []string{mg.sql, fmt.Sprintf("PRAGMA user_version = %d", mg.version), fmt.Sprintf("PRAGMA application_id = %d", appID)}
		if seededAt[mg.version] {
			stmts = append(stmts, seedSQL())
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				tx.Rollback()
				return fmt.Errorf("upgrading the Muninn database to schema %d: %w", mg.version, err)
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database.
func (m *DB) Close() error { return m.db.Close() }

// Path returns the database file.
func (m *DB) Path() string { return m.path }

// Version returns the schema version on disk.
func (m *DB) Version() (int, error) {
	var v int
	err := m.db.QueryRow("PRAGMA user_version").Scan(&v)
	return v, err
}

func (m *DB) stamp() string { return m.now().UTC().Format(time.RFC3339) }
