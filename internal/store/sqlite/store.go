// Package sqlite stores everything the server knows in one file.
package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	// MaxSeriesPerAgent bounds the metrics of one agent; container names are chosen by others.
	MaxSeriesPerAgent = 2000
	readers           = 4
	dirMode           = 0o700
	fileMode          = 0o600
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store implements the server's storage ports. All writes go through one connection, because SQLite
// allows one writer at a time.
type Store struct {
	write *sql.DB
	read  *sql.DB
}

// Open opens or creates the database at path and brings it up to date.
func Open(ctx context.Context, path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	if err := createPrivate(path); err != nil {
		return nil, err
	}
	// auto_vacuum must come before the first table, or the file can never shrink. synchronous=FULL,
	// because the agent deletes its copy as soon as a batch is confirmed.
	write, err := open(path, "auto_vacuum(INCREMENTAL)", "journal_mode(WAL)", "synchronous(FULL)")
	if err != nil {
		return nil, err
	}
	write.SetMaxOpenConns(1)
	// Large queries need temporary files, and in a container only the data directory is writable. The
	// setting is valid for the whole process and must not change while other connections are in use.
	if _, err := write.ExecContext(ctx, "PRAGMA temp_store_directory = "+quote(filepath.Dir(path))); err != nil {
		return nil, errors.Join(fmt.Errorf("set the directory for temporary files: %w", err), write.Close())
	}
	if err := migrate(ctx, write); err != nil {
		return nil, errors.Join(err, write.Close())
	}
	read, err := open(path, "query_only(1)")
	if err != nil {
		return nil, errors.Join(err, write.Close())
	}
	read.SetMaxOpenConns(readers)
	return &Store{write: write, read: read}, nil
}

func (s *Store) Close() error { return errors.Join(s.read.Close(), s.write.Close()) }

// createPrivate makes sure that only the owner can read a new database.
func createPrivate(path string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, fileMode)
	if err != nil {
		return fmt.Errorf("create database: %w", err)
	}
	return file.Close()
}

func open(path string, pragmas ...string) (*sql.DB, error) {
	query := url.Values{"_pragma": append([]string{"busy_timeout(10000)", "foreign_keys(1)"}, pragmas...), "_txlock": {"immediate"}}
	escaped := (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath()
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Opaque: escaped, RawQuery: query.Encode()}).String())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	return db, nil
}

// quote writes a text for a pragma, which takes no parameters.
func quote(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }

func migrate(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		name TEXT PRIMARY KEY, checksum TEXT NOT NULL, applied_at INTEGER NOT NULL)`)
	if err != nil {
		return fmt.Errorf("prepare migrations: %w", err)
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return fmt.Errorf("list migrations: %w", err)
	}
	for _, name := range names { // Glob returns them in order
		if err := applyMigration(ctx, db, name); err != nil {
			return fmt.Errorf("migration %s: %w", filepath.Base(name), err)
		}
	}
	return nil
}

func applyMigration(ctx context.Context, db *sql.DB, name string) error {
	content, err := migrations.ReadFile(name)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(content)
	checksum := hex.EncodeToString(sum[:])

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var applied string
	err = tx.QueryRowContext(ctx, `SELECT checksum FROM schema_migrations WHERE name = ?`, name).Scan(&applied)
	if err == nil {
		if applied != checksum {
			return errors.New("was changed after it had been applied")
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.ExecContext(ctx, string(content)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (name, checksum, applied_at) VALUES (?, ?, ?)`,
		name, checksum, time.Now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func isUniqueViolation(err error) bool {
	failure, ok := errors.AsType[*sqlite.Error](err)
	return ok && failure.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE
}

func seconds(d time.Duration) int64 { return int64(d / time.Second) }

// fromMillis reads an optional time column.
func fromMillis(ms sql.NullInt64) time.Time {
	if !ms.Valid {
		return time.Time{}
	}
	return time.UnixMilli(ms.Int64).UTC()
}

// toMillis writes the zero time as NULL.
func toMillis(t time.Time) sql.NullInt64 {
	return sql.NullInt64{Int64: t.UnixMilli(), Valid: !t.IsZero()}
}
