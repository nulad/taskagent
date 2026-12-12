package main

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/nulad/taskagent/internal/model"
	"github.com/nulad/taskagent/internal/service"
	"github.com/nulad/taskagent/internal/store"
)

func TestBackupRestore(t *testing.T) {
	live := filepath.Join(t.TempDir(), "live.db")
	backup := filepath.Join(t.TempDir(), "pilot snapshot.db")
	recovered := filepath.Join(t.TempDir(), "recovered.db")
	t.Setenv("TASKAGENT_DB_PATH", live)
	s, err := store.NewStore(live, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := model.WithActor(t.Context(), model.Actor{ID: 1, Name: "admin", IsAdmin: true})
	if _, err := s.CreateUser(ctx, "admin", true); err != nil {
		t.Fatal(err)
	}
	reader, err := s.CreateUser(ctx, "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := s.CreateApiKey(ctx, "pilot", reader.ID)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, &model.Project{Name: "pilot"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRole(ctx, project, reader.Name, store.Read); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	task := model.Task{ProjectID: project, Title: "Synthetic", Description: "https://example.org/proof", Tags: []string{"pilot"}}
	if err := s.CreateTask(ctx, &task); err != nil {
		t.Fatal(err)
	}
	task, err = service.NewTaskService(s, slog.Default()).MoveTask(ctx, task.ID, model.StatusTodo, task.Version)
	if err != nil {
		t.Fatal(err)
	}
	if wal, err := os.Stat(live + "-wal"); err != nil || wal.Size() == 0 {
		t.Fatal("expected committed WAL data")
	}
	before, err := s.ListTaskEvents(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := run([]string{"backup", backup}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTask(ctx, task.ID, task.Version); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"backup", backup}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("duplicate backup: %v", err)
	}
	t.Setenv("TASKAGENT_DB_PATH", recovered)
	restoreStart := time.Now()
	if err := run([]string{"restore", backup}); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{backup, recovered} {
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("expected private file: %s", file)
		}
	}
	if err := run([]string{"restore", backup}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrite: %v", err)
	}
	r, err := store.NewStore(recovered, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	identity, err := r.ValidateKey(ctx, key)
	if err != nil || identity.UserID != reader.ID || identity.IsAdmin {
		t.Fatal("wrong restored identity")
	}
	asReader := model.WithActor(t.Context(), model.Actor{ID: identity.UserID, Name: identity.UserName})
	tasks, err := r.ListTasks(asReader, model.TaskFilter{})
	if err != nil || !reflect.DeepEqual(tasks, []model.Task{task}) {
		t.Fatal("restored task differs")
	}
	history, err := r.ListTaskEvents(asReader, task.ID)
	if err != nil || len(history) != 2 || !reflect.DeepEqual(history, before) {
		t.Fatal("restored history differs")
	}
	if err := r.RequireProject(asReader, project, store.Write); !errors.Is(err, store.ErrPermissionDenied) {
		t.Fatal("reader can write")
	}
	if err := r.RequireProject(asReader, project, store.Read); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recovered+".other-wal", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.Restore(backup, recovered+".other"); err == nil {
		t.Fatal("accepted stale WAL")
	}
	t.Logf("snapshot age %s, restore and verification %s", time.Since(start), time.Since(restoreStart))
}

func TestSnapshotRefusals(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "absent.db")
	t.Setenv("TASKAGENT_DB_PATH", target)
	bad := filepath.Join(dir, "broken.db")
	if err := os.WriteFile(bad, []byte("truncated"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"backup"}, {"restore"}, {"backup", filepath.Join(dir, "copy.db")}, {"restore", bad}} {
		if err := run(args); err == nil {
			t.Fatalf("unexpected success: %v", args)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 || files[0].Name() != "broken.db" {
		t.Fatal("unexpected files after failed operation")
	}
}
