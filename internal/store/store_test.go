package store

import (
	"database/sql"
	"io"
	"io/fs"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/nulad/taskagent/internal/model"
	"github.com/nulad/taskagent/migrations"
)

func TestSearchBackfillsExistingTasks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	previous, err := fs.Glob(migrations.FS, "00[1-5]_*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range previous {
		migration, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(migration)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO _migrations(name,applied_at) VALUES (?,CURRENT_TIMESTAMP)`, name); err != nil {
			t.Fatal(err)
		}
	}
	_, err = db.Exec(`INSERT INTO projects(uuid,name,created_at) VALUES ('p','pilot',CURRENT_TIMESTAMP);
	 INSERT INTO tasks(uuid,project_uuid,name,status_id,version,created_at) VALUES ('t','p','Preview',6,2,CURRENT_TIMESTAMP);
	 INSERT INTO task_events(task_uuid,project_uuid,version,action,changes,created_at)
	 VALUES ('t','p',2,'evidence','{"text":{"to":"Fixture"}}',CURRENT_TIMESTAMP)`)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(path, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := model.WithActor(t.Context(), model.Actor{IsAdmin: true})
	got, err := s.ListTasks(ctx, model.TaskFilter{Query: "fixture preview"})
	if err != nil || len(got) != 1 || got[0].ID != "t" || got[0].Version != 2 {
		t.Fatalf("backfill: %v, %v", got, err)
	}
}

func TestNewStore_AppliesMigrations(t *testing.T) {
	s, err := NewStore(":memory:", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewStore() error = %v", err)
	}
	t.Cleanup(func() {
		_ = s.Close()
	})

	// Core tables expected from 001_initial.sql + runner bootstrap.
	expectedTables := []string{
		"projects",
		"statuses",
		"tasks",
		"users",
		"api_keys",
		"user_project_permissions",
		"_migrations",
	}
	for _, table := range expectedTables {
		assertTableExists(t, s, table)
	}

	// Seeded statuses should exist.
	var statusCount int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM statuses`).Scan(&statusCount); err != nil {
		t.Fatalf("query statuses count: %v", err)
	}
	if statusCount != 6 {
		t.Fatalf("expected 6 statuses, got %d", statusCount)
	}

	// Initial migration should be recorded.
	var migrationCount int
	if err := s.DB.QueryRow(
		`SELECT COUNT(*) FROM _migrations WHERE name = ?`,
		"001_initial.sql",
	).Scan(&migrationCount); err != nil {
		t.Fatalf("query _migrations: %v", err)
	}
	if migrationCount != 1 {
		t.Fatalf("expected 001_initial.sql recorded once, got %d", migrationCount)
	}
}

func TestRunMigrations_Idempotent(t *testing.T) {
	s, err := NewStore(":memory:", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewStore() error = %v", err)
	}
	t.Cleanup(func() {
		_ = s.Close()
	})

	var before int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM _migrations`).Scan(&before); err != nil {
		t.Fatalf("count _migrations before rerun: %v", err)
	}

	// Re-running should not fail and should not duplicate migration records.
	if err := s.runMigrations(); err != nil {
		t.Fatalf("runMigrations() second run error = %v", err)
	}

	var after int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM _migrations`).Scan(&after); err != nil {
		t.Fatalf("count _migrations after rerun: %v", err)
	}

	if after != before {
		t.Fatalf("expected migration count to remain %d, got %d", before, after)
	}
}

func assertTableExists(t *testing.T, s *Store, table string) {
	t.Helper()

	var name string
	err := s.DB.QueryRow(
		`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`,
		table,
	).Scan(&name)
	if err != nil {
		t.Fatalf("table %q not found: %v", table, err)
	}
}
