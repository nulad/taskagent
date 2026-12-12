package service

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/nulad/taskagent/internal/logging"
	"github.com/nulad/taskagent/internal/model"
	"github.com/nulad/taskagent/internal/store"
)

type TaskService struct {
	store  *store.Store
	logger *slog.Logger
}

func NewTaskService(store *store.Store, logger *slog.Logger) *TaskService {
	return &TaskService{store: store, logger: logger}
}

type InvalidTransitionError struct {
	From model.TaskStatus
	To   model.TaskStatus
}

func (e *InvalidTransitionError) Error() string {
	return "invalid status transition from " + string(e.From) + " to " + string(e.To)
}

var validStatusFlows = map[model.TaskStatus][]model.TaskStatus{
	model.StatusBacklog:    {model.StatusTodo, model.StatusClosed},
	model.StatusTodo:       {model.StatusBacklog, model.StatusInProgress, model.StatusClosed},
	model.StatusInProgress: {model.StatusTodo, model.StatusReview, model.StatusClosed},
	model.StatusReview:     {model.StatusInProgress, model.StatusDone, model.StatusClosed},
	model.StatusDone:       {model.StatusClosed},
}

func isValidStatusTransition(current, nextStatus model.TaskStatus) bool {
	allowedNextStatuses, exists := validStatusFlows[current]
	if !exists {
		return false
	}
	for _, allowed := range allowedNextStatuses {
		if nextStatus == allowed {
			return true
		}
	}
	return false
}

func (s *TaskService) MoveTask(ctx context.Context, id string, newStatus model.TaskStatus, version int64) (model.Task, error) {
	return s.UpdateTask(ctx, id, model.TaskPatch{Status: &newStatus, Version: version})
}

func (s *TaskService) CreateTask(ctx context.Context, task *model.Task) error {
	if err := s.store.RequireProject(ctx, task.ProjectID, store.Write); err != nil {
		return err
	}
	_, err := s.store.GetProject(ctx, task.ProjectID)
	if err != nil {
		logging.LogWithError(ctx, s.logger, "failed to get project for task", err, slog.String("project_id", task.ProjectID))
		return err
	}

	err = s.store.CreateTask(ctx, task)
	if err != nil {
		logging.LogWithError(ctx, s.logger, "failed to create task", err, slog.String("project_id", task.ProjectID))
		return err
	}
	return nil
}
func (s *TaskService) GetTask(ctx context.Context, id string) (model.Task, error) {
	return s.taskFor(ctx, id, store.Read)
}

func (s *TaskService) taskFor(ctx context.Context, id string, role store.Role) (model.Task, error) {
	task, err := s.store.GetTask(ctx, id)
	if err != nil {
		logging.LogWithError(ctx, s.logger, "failed to get task", err, slog.String("task_id", id))
		return model.Task{}, err
	}
	if err := s.store.RequireProject(ctx, task.ProjectID, role); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

func (s *TaskService) ListTasks(ctx context.Context, filter model.TaskFilter) ([]model.Task, error) {
	if len(filter.Query) > 2048 || strings.ContainsRune(filter.Query, 0) || len(strings.Fields(filter.Query)) > 64 {
		return nil, store.ErrInvalidInput
	}
	tasks, err := s.store.ListTasks(ctx, filter)
	if err != nil {
		logging.LogWithError(ctx, s.logger, "failed to list tasks", err)
		return nil, err
	}
	return tasks, nil
}

var ErrVersionRequired = errors.New("positive version required")

// UpdateTask applies the supplied fields only at the revision the caller read.
func (s *TaskService) UpdateTask(ctx context.Context, id string, patch model.TaskPatch) (model.Task, error) {
	current, err := s.taskFor(ctx, id, store.Write)
	if err != nil {
		return model.Task{}, err
	}
	if patch.Version < 1 {
		return model.Task{}, ErrVersionRequired
	}
	if patch.Version != current.Version {
		return model.Task{}, store.ErrConflict
	}

	next := current
	changes := map[string]model.FieldChange{}
	if patch.ProjectID != nil && *patch.ProjectID != current.ProjectID {
		if err := s.store.RequireProject(ctx, *patch.ProjectID, store.Write); err != nil {
			return model.Task{}, err
		}
		if _, err := s.store.GetProject(ctx, *patch.ProjectID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return model.Task{}, store.ErrInvalidInput
			}
			return model.Task{}, err
		}
		next.ProjectID = *patch.ProjectID
		changes["project_id"] = model.FieldChange{From: current.ProjectID, To: next.ProjectID}
		if current.Owner != "" {
			next.Owner = ""
			changes["owner"] = model.FieldChange{From: current.Owner, To: nil}
		}
	}
	if patch.Title != nil && *patch.Title != current.Title {
		next.Title = *patch.Title
		changes["title"] = model.FieldChange{From: current.Title, To: next.Title}
	}
	if patch.Description != nil && *patch.Description != current.Description {
		next.Description = *patch.Description
		changes["description"] = model.FieldChange{From: current.Description, To: next.Description}
	}
	if patch.Tags != nil && !slices.Equal(*patch.Tags, current.Tags) {
		next.Tags = *patch.Tags
		changes["tags"] = model.FieldChange{From: current.Tags, To: next.Tags}
	}
	action := model.EventUpdated
	if patch.Status != nil && *patch.Status != current.Status {
		if !isValidStatusTransition(current.Status, *patch.Status) {
			return model.Task{}, &InvalidTransitionError{From: current.Status, To: *patch.Status}
		}
		next.Status = *patch.Status
		changes["status"] = model.FieldChange{From: current.Status, To: next.Status}
		if len(changes) == 1 {
			action = model.EventMoved
		}
	}

	if len(changes) == 0 {
		return current, nil
	}
	if err := s.store.UpdateTask(ctx, &next, patch.Version, action, changes); err != nil {
		logging.LogWithError(ctx, s.logger, "failed to update task", err, slog.String("task_id", id))
		return model.Task{}, err
	}
	return next, nil
}

var ErrClaimed = errors.New("task already claimed")

func (s *TaskService) ClaimTask(ctx context.Context, id string, version int64) (model.Task, error) {
	task, err := s.taskFor(ctx, id, store.Write)
	if err != nil {
		return model.Task{}, err
	}
	if task.Version != version {
		return model.Task{}, store.ErrConflict
	}
	if task.Owner != "" {
		return model.Task{}, ErrClaimed
	}
	actor, _ := model.ActorFrom(ctx)
	task.Owner = actor.Name
	changes := map[string]model.FieldChange{"owner": {To: actor.Name}}
	err = s.store.UpdateTask(ctx, &task, version, model.EventClaimed, changes)
	return task, err
}

var ErrOwnerRequired = errors.New("only the current owner or a project admin can transfer a claim")

func (s *TaskService) TransferTask(ctx context.Context, id string, version int64, owner string) (model.Task, error) {
	task, err := s.taskFor(ctx, id, store.Write)
	if err != nil {
		return model.Task{}, err
	}
	if version < 1 || strings.TrimSpace(owner) == "" {
		return model.Task{}, store.ErrInvalidInput
	}
	if version != task.Version {
		return model.Task{}, store.ErrConflict
	}
	if task.Owner == "" || task.Owner == owner {
		return model.Task{}, store.ErrInvalidInput
	}
	actor, _ := model.ActorFrom(ctx)
	if actor.Name != task.Owner {
		if err := s.store.RequireProject(ctx, task.ProjectID, store.Admin); err != nil {
			if errors.Is(err, store.ErrPermissionDenied) {
				return model.Task{}, ErrOwnerRequired
			}
			return model.Task{}, err
		}
	}
	changes := map[string]model.FieldChange{"owner": {From: task.Owner, To: owner}}
	task.Owner = owner
	err = s.store.UpdateTask(ctx, &task, version, model.EventTransferred, changes)
	return task, err
}

// Notes append to history without replacing a task's description. The version
// check and event insert share the same transaction as ordinary edits.
func (s *TaskService) AddNote(ctx context.Context, id string, version int64, kind, text, source string) (model.Task, error) {
	if (kind != model.EventEvidence && kind != model.EventDecision) || strings.TrimSpace(text) == "" || strings.TrimSpace(source) == "" || len(text) > 5000 || len(source) > 2048 {
		return model.Task{}, store.ErrInvalidInput
	}
	task, err := s.taskFor(ctx, id, store.Write)
	if err != nil {
		return model.Task{}, err
	}
	changes := map[string]model.FieldChange{"text": {To: text}, "source": {To: source}}
	err = s.store.UpdateTask(ctx, &task, version, kind, changes)
	return task, err
}

func (s *TaskService) ListTaskEvents(ctx context.Context, id string) ([]model.TaskEvent, error) {
	events, err := s.store.ListTaskEvents(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, store.ErrNotFound
	}
	return events, nil
}

func (s *TaskService) DeleteTask(ctx context.Context, id string, version int64) error {
	if _, err := s.taskFor(ctx, id, store.Write); err != nil {
		return err
	}
	err := s.store.DeleteTask(ctx, id, version)
	if err != nil {
		logging.LogWithError(ctx, s.logger, "failed to delete task", err, slog.String("task_id", id))
		return err
	}
	return nil
}
