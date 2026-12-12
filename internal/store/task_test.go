package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nulad/taskagent/internal/model"
)

func TestTaskStore_FullCRUDCycle(t *testing.T) {
	s := newTestStore(t)
	ctx := model.WithActor(t.Context(), model.Actor{IsAdmin: true})

	projectID, err := s.CreateProject(ctx, &model.Project{Name: "Task CRUD Project"})
	if err != nil {
		t.Fatalf("CreateProject() error = %v", err)
	}

	task := &model.Task{
		ProjectID:   projectID,
		Title:       "Initial title",
		Description: "Initial description",
		Status:      "todo",
		Tags:        []string{"backend", "priority-high"},
	}

	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatalf("CreateTask() error = %v", err)
	}
	if task.ID == "" {
		t.Fatal("expected task ID to be set")
	}
	if task.CreatedAt == "" || task.UpdatedAt == "" {
		t.Fatal("expected timestamps to be set")
	}

	got, err := s.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("GetTask() error = %v", err)
	}
	if got.ProjectID != projectID || got.Title != "Initial title" || got.Status != "todo" {
		t.Fatalf("unexpected task after create: %+v", got)
	}
	if len(got.Tags) != 2 || got.Tags[0] != "backend" || got.Tags[1] != "priority-high" {
		t.Fatalf("unexpected tags after create: %+v", got.Tags)
	}

	task.Title = "Updated title"
	task.Description = "Updated description"
	task.Status = "in-progress"
	task.Tags = []string{"backend", "updated"}
	if err := s.UpdateTask(ctx, task, 1, model.EventUpdated, nil); err != nil {
		t.Fatalf("UpdateTask() error = %v", err)
	}

	updated, err := s.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("GetTask() after update error = %v", err)
	}
	if updated.Title != "Updated title" || updated.Description != "Updated description" || updated.Status != "in-progress" {
		t.Fatalf("unexpected task after update: %+v", updated)
	}
	if len(updated.Tags) != 2 || updated.Tags[1] != "updated" {
		t.Fatalf("unexpected tags after update: %+v", updated.Tags)
	}

	if err := s.DeleteTask(ctx, task.ID, updated.Version); err != nil {
		t.Fatalf("DeleteTask() error = %v", err)
	}

	_, err = s.GetTask(ctx, task.ID)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetTask() after delete error = %v, want %v", err, ErrNotFound)
	}
}

func TestTaskStore_ListTasks_WithFilters(t *testing.T) {
	s := newTestStore(t)
	ctx := model.WithActor(t.Context(), model.Actor{IsAdmin: true})

	projectA, err := s.CreateProject(ctx, &model.Project{Name: "List Project A"})
	if err != nil {
		t.Fatalf("CreateProject(A) error = %v", err)
	}
	projectB, err := s.CreateProject(ctx, &model.Project{Name: "List Project B"})
	if err != nil {
		t.Fatalf("CreateProject(B) error = %v", err)
	}

	fixtures := []model.Task{
		{ProjectID: projectA, Title: "A-backlog", Tags: []string{"a", "backlog"}}, // defaults to backlog
		{ProjectID: projectA, Title: "A-todo", Status: "todo", Tags: []string{"a", "todo"}},
		{ProjectID: projectA, Title: "A-done", Status: "done", Tags: []string{"a", "done"}},
		{ProjectID: projectB, Title: "B-review", Status: "review", Tags: []string{"b", "review"}},
	}
	for i := range fixtures {
		if err := s.CreateTask(ctx, &fixtures[i]); err != nil {
			t.Fatalf("CreateTask(fixture %d) error = %v", i, err)
		}
	}

	todo := model.StatusTodo
	review := model.StatusReview
	projectAFilter := projectA

	tests := []struct {
		name        string
		filter      model.TaskFilter
		wantLen     int
		wantProject *string
		wantStatus  *model.TaskStatus
	}{
		{
			name:    "no filters",
			filter:  model.TaskFilter{},
			wantLen: 4,
		},
		{
			name:        "filter by project",
			filter:      model.TaskFilter{ProjectID: &projectAFilter},
			wantLen:     3,
			wantProject: &projectAFilter,
		},
		{
			name:       "filter by status",
			filter:     model.TaskFilter{Status: &review},
			wantLen:    1,
			wantStatus: &review,
		},
		{
			name:        "filter by project and status",
			filter:      model.TaskFilter{ProjectID: &projectAFilter, Status: &todo},
			wantLen:     1,
			wantProject: &projectAFilter,
			wantStatus:  &todo,
		},
		{
			name:    "limit and offset",
			filter:  model.TaskFilter{Limit: 2, Offset: 1},
			wantLen: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.ListTasks(ctx, tt.filter)
			if err != nil {
				t.Fatalf("ListTasks() error = %v", err)
			}
			if len(got) != tt.wantLen {
				t.Fatalf("len(ListTasks()) = %d, want %d", len(got), tt.wantLen)
			}

			for _, task := range got {
				if tt.wantProject != nil && task.ProjectID != *tt.wantProject {
					t.Fatalf("task project = %q, want %q", task.ProjectID, *tt.wantProject)
				}
				if tt.wantStatus != nil && task.Status != *tt.wantStatus {
					t.Fatalf("task status = %q, want %q", task.Status, *tt.wantStatus)
				}
			}
		})
	}
}

func TestTaskStore_UpdateTask_RejectsStaleVersion(t *testing.T) {
	s := newTestStore(t)
	ctx := model.WithActor(context.Background(), model.Actor{ID: 7, Name: "agent-a", IsAdmin: true})

	projectID, err := s.CreateProject(ctx, &model.Project{Name: "Version Project"})
	if err != nil {
		t.Fatalf("CreateProject() error = %v", err)
	}
	task := &model.Task{ProjectID: projectID, Title: "Original", Status: "todo"}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatalf("CreateTask() error = %v", err)
	}

	first := *task
	first.Title = "First writer"
	if err := s.UpdateTask(ctx, &first, 1, model.EventUpdated, nil); err != nil {
		t.Fatalf("first UpdateTask() error = %v", err)
	}

	// A second writer that also read version 1 must not overwrite the first.
	second := *task
	second.Title = "Stale writer"
	if err := s.UpdateTask(ctx, &second, 1, model.EventUpdated, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale UpdateTask() error = %v, want ErrConflict", err)
	}
	missing := *task
	missing.ID = "missing-id"
	if err := s.UpdateTask(ctx, &missing, 1, model.EventUpdated, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing UpdateTask() error = %v, want ErrNotFound", err)
	}

	got, err := s.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("GetTask() error = %v", err)
	}
	if got.Title != "First writer" || got.Version != 2 {
		t.Fatalf("task = %q v%d, want %q v2", got.Title, got.Version, "First writer")
	}

	if err := s.DeleteTask(ctx, task.ID, 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale delete = %v, want conflict", err)
	}
	if err := s.DeleteTask(ctx, task.ID, got.Version); err != nil {
		t.Fatalf("DeleteTask() error = %v", err)
	}
	events, err := s.ListTaskEvents(ctx, task.ID)
	if err != nil {
		t.Fatalf("ListTaskEvents() error = %v", err)
	}
	var actions []string
	for _, e := range events {
		actions = append(actions, fmt.Sprintf("%s@%d", e.Action, e.Version))
		if e.ActorName != "agent-a" || e.ActorID == nil || *e.ActorID != 7 {
			t.Fatalf("event %+v missing actor agent-a/7", e)
		}
	}
	if got := strings.Join(actions, ","); got != "created@1,updated@2,deleted@3" {
		t.Fatalf("history = %s, want created@1,updated@2,deleted@3", got)
	}
}

func TestTaskStore_CreateTask_NonExistentProject_ReturnsForeignKeyError(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	task := &model.Task{
		ProjectID: "missing-project-id",
		Title:     "orphan task",
	}

	err := s.CreateTask(ctx, task)
	if err == nil {
		t.Fatal("CreateTask() expected foreign key error, got nil")
	}
	if !strings.Contains(strings.ToUpper(err.Error()), "FOREIGN KEY") {
		t.Fatalf("CreateTask() error = %v, want foreign key error", err)
	}
}
