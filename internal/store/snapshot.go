package store

import (
	"database/sql"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"

	"github.com/nulad/taskagent/migrations"
)

// Backup reads a consistent SQLite snapshot including committed WAL frames.
// Do not use NewStore here: a typo must not create or migrate a database.
func Backup(source, destination string) error {
	path, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	return publishDatabase(destination, func(f *os.File) error {
		_, err := db.Exec("VACUUM INTO ?", f.Name())
		return err
	})
}

// Restore accepts a standalone backup, never a live WAL database.
func Restore(snapshot, destination string) error {
	if err := checkSidecars(snapshot); err != nil {
		return err
	}
	src, err := os.Open(snapshot)
	if err != nil {
		return err
	}
	defer src.Close()
	return publishDatabase(destination, func(f *os.File) error {
		_, err := io.Copy(f, src)
		return err
	})
}

func checkSidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); err == nil {
			return fmt.Errorf("SQLite sidecar exists: %s%s", path, suffix)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func publishDatabase(destination string, fill func(*os.File) error) error {
	path, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	if err := checkSidecars(path); err != nil {
		return err
	}
	return publishPrivate(path, func(f *os.File) error {
		if err := fill(f); err != nil {
			return err
		}
		if err := verifySnapshot(f.Name()); err != nil {
			return fmt.Errorf("invalid Taskagent snapshot: %w", err)
		}
		return nil
	})
}

// Stage on the destination filesystem. Linking publishes a complete, private
// file atomically and fails if another process already created the target.
func publishPrivate(path string, fill func(*os.File) error) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("destination %s: %w", path, os.ErrExist)
	} else if !os.IsNotExist(err) {
		return err
	}
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".taskagent-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := fill(f); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := os.Link(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func verifySnapshot(path string) error {
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("SQLite integrity check failed")
	}
	var broken bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&broken); err != nil {
		return err
	}
	if broken {
		return fmt.Errorf("foreign key check failed")
	}
	// Require a complete snapshot from the same schema generation. Recover
	// with the matching server before upgrading to a newer release.
	files, err := migrations.FS.ReadDir(".")
	if err != nil {
		return err
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM _migrations").Scan(&count); err != nil {
		return err
	}
	if count != len(files) {
		return fmt.Errorf("schema mismatch: use the matching server release")
	}
	for _, file := range files {
		var applied bool
		if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM _migrations WHERE name=?)", file.Name()).Scan(&applied); err != nil {
			return err
		}
		if !applied {
			return fmt.Errorf("missing migration %s", file.Name())
		}
	}
	for _, table := range []string{"projects", "tasks", "statuses", "users", "api_keys", "user_project_permissions", "task_events", "linear_batches", "linear_issues", "linear_restricted_tasks"} {
		var exists bool
		if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?)", table).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("missing table %s", table)
		}
	}
	return nil
}
