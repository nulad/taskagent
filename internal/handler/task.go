package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/nulad/taskagent/internal/model"
	"github.com/nulad/taskagent/internal/service"
	"github.com/nulad/taskagent/internal/store"
)

type TaskHandler struct {
	service *service.TaskService
	logger  *slog.Logger
}

func NewTaskHandler(service *service.TaskService, logger *slog.Logger) *TaskHandler {
	return &TaskHandler{service: service, logger: logger}
}

func RegisterTaskRoutes(mux *http.ServeMux, handler *TaskHandler) {
	mux.HandleFunc("POST /tasks", handler.handleCreate)
	mux.HandleFunc("GET /tasks/{id}", handler.handleGet)
	mux.HandleFunc("PUT /tasks/{id}", handler.handleUpdate)
	mux.HandleFunc("PATCH /tasks/{id}/move", handler.handleMove)
	mux.HandleFunc("DELETE /tasks/{id}", handler.handleDelete)
	mux.HandleFunc("GET /tasks/{id}/history", handler.handleHistory)
	mux.HandleFunc("GET /tasks/{id}/handoff", handler.handleHandoff)
	mux.HandleFunc("PUT /tasks/{id}/handoff", handler.handleHandoff)
	mux.HandleFunc("POST /tasks/{id}/claim", handler.handleClaim)
	mux.HandleFunc("POST /tasks/{id}/transfer", handler.handleTransfer)
	mux.HandleFunc("GET /tasks", handler.handleList)
}

func (h *TaskHandler) handleHandoff(w http.ResponseWriter, r *http.Request) {
	id := pathParam(r, "id")
	var result any
	var err error
	if r.Method == http.MethodPut {
		var change model.HandoffChange
		if readJSON(r, &change) != nil {
			writeError(w, http.StatusBadRequest, "invalid handoff")
			return
		}
		result, err = h.service.UpdateHandoff(r.Context(), id, change)
	} else {
		result, err = h.service.GetHandoff(r.Context(), id)
	}
	if err != nil {
		h.writeTaskWriteError(w, r, id, err, "failed to process handoff")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *TaskHandler) handleClaim(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Version int64 `json:"version"`
	}
	if readJSON(r, &in) != nil || in.Version < 1 {
		writeError(w, http.StatusBadRequest, "positive version required")
		return
	}
	id := pathParam(r, "id")
	task, err := h.service.ClaimTask(r.Context(), id, in.Version)
	if err != nil {
		h.writeTaskWriteError(w, r, id, err, "failed to claim task")
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (h *TaskHandler) handleTransfer(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Version int64  `json:"version"`
		Owner   string `json:"owner"`
	}
	if readJSON(r, &in) != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	id := pathParam(r, "id")
	task, err := h.service.TransferTask(r.Context(), id, in.Version, in.Owner)
	if err != nil {
		h.writeTaskWriteError(w, r, id, err, "failed to transfer task")
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (h *TaskHandler) handleCreate(w http.ResponseWriter, r *http.Request) {
	var task model.Task
	err := readJSON(r, &task)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	verrs := validateTaskCreate(&task)
	if verrs.hasErrors() {
		writeValidationErrors(w, verrs)
		return
	}

	err = h.service.CreateTask(r.Context(), &task)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		h.writeTaskWriteError(w, r, task.ID, err, "failed to create task")
		return
	}

	writeJSON(w, http.StatusCreated, task)

}

func (h *TaskHandler) handleGet(w http.ResponseWriter, r *http.Request) {
	var taskID = pathParam(r, "id")
	if taskID == "" {
		writeError(w, http.StatusBadRequest, "task ID is required")
		return
	}

	task, err := h.service.GetTask(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to retrieve task",
			"error", err,
			"task_id", taskID,
		)
		writeError(w, http.StatusInternalServerError, "failed to retrieve task")
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (h *TaskHandler) handleUpdate(w http.ResponseWriter, r *http.Request) {
	var taskID = pathParam(r, "id")
	if taskID == "" {
		writeError(w, http.StatusBadRequest, "task ID is required")
		return
	}

	var patch model.TaskPatch
	err := readJSON(r, &patch)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	verrs := validateTaskUpdate(&patch)
	if verrs.hasErrors() {
		writeValidationErrors(w, verrs)
		return
	}

	task, err := h.service.UpdateTask(r.Context(), taskID, patch)
	if err != nil {
		h.writeTaskWriteError(w, r, taskID, err, "failed to update task")
		return
	}
	writeJSON(w, http.StatusOK, task)
}

type moveRequest struct {
	Status  model.TaskStatus `json:"status"`
	Version int64            `json:"version"`
}

func (h *TaskHandler) handleMove(w http.ResponseWriter, r *http.Request) {
	var taskID = pathParam(r, "id")
	if taskID == "" {
		writeError(w, http.StatusBadRequest, "task ID is required")
		return
	}

	var moveStatus moveRequest
	err := readJSON(r, &moveStatus)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if moveStatus.Status == "" {
		writeError(w, http.StatusBadRequest, "status is required")
		return
	}

	if !model.ValidStatus(string(moveStatus.Status)) {
		writeError(w, http.StatusBadRequest, "invalid status")
		return
	}

	task, err := h.service.MoveTask(r.Context(), taskID, moveStatus.Status, moveStatus.Version)
	if err != nil {
		h.writeTaskWriteError(w, r, taskID, err, "failed to move task")
		return
	}
	writeJSON(w, http.StatusOK, task)
}

// writeTaskWriteError maps errors from task updates and moves to responses.
// A version conflict returns 409 with the task's current state, so the
// caller can re-read the latest decision before retrying.
func (h *TaskHandler) writeTaskWriteError(w http.ResponseWriter, r *http.Request, taskID string, err error, message string) {
	var transition *service.InvalidTransitionError
	switch {
	case errors.Is(err, service.ErrOwnerRequired):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, service.ErrVersionRequired):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrPermissionDenied):
		writeError(w, http.StatusForbidden, "project write access required")
	case errors.As(err, &transition):
		writeError(w, http.StatusUnprocessableEntity, transition.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "task not found")
	case errors.Is(err, store.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid task data")
	case errors.Is(err, store.ErrImportProtected):
		writeError(w, http.StatusConflict, store.ErrImportProtected.Error())
	case errors.Is(err, store.ErrCreateKey), errors.Is(err, service.ErrRecordKey), errors.Is(err, service.ErrClaimed), errors.Is(err, store.ErrLinked), errors.Is(err, store.ErrLinearIdentity):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrConflict):
		current, getErr := h.service.GetTask(r.Context(), taskID)
		if getErr != nil {
			writeError(w, http.StatusConflict, "task changed since the given version; re-read it and retry")
			return
		}
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":   "task changed since the given version; re-read it and retry",
			"current": current,
		})
	default:
		h.logger.ErrorContext(r.Context(), message, "error", err, "task_id", taskID)
		writeError(w, http.StatusInternalServerError, message)
	}
}

func (h *TaskHandler) handleHistory(w http.ResponseWriter, r *http.Request) {
	taskID := pathParam(r, "id")
	events, err := h.service.ListTaskEvents(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to list task history", "error", err, "task_id", taskID)
		writeError(w, http.StatusInternalServerError, "failed to list task history")
		return
	}
	writeJSON(w, http.StatusOK, events)
}

func (h *TaskHandler) handleDelete(w http.ResponseWriter, r *http.Request) {
	var taskID = pathParam(r, "id")
	if taskID == "" {
		writeError(w, http.StatusBadRequest, "task ID is required")
		return
	}

	version, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
	if err != nil || version < 1 {
		writeError(w, http.StatusBadRequest, service.ErrVersionRequired.Error())
		return
	}
	err = h.service.DeleteTask(r.Context(), taskID, version)
	if err != nil {
		h.writeTaskWriteError(w, r, taskID, err, "failed to delete task")
		return
	}

	w.WriteHeader(http.StatusNoContent)

}

const (
	maxTitleLen  = 500
	maxDescLen   = 65536
	maxTagsCount = 20
)

// validateTaskCreate checks required fields, length limits, tag count, and
// status validity for POST /tasks requests.
// Returns a validationErrors collection so all field issues can be reported
// in a single response.
func validateTaskCreate(t *model.Task) *validationErrors {
	verrs := newValidationErrors()

	if t.ProjectID == "" {
		verrs.add("project_id", "is required")
	}
	if t.Title == "" {
		verrs.add("title", "is required")
	}
	if len(t.Title) > maxTitleLen {
		verrs.add("title", "must be at most 500 characters")
	}
	if len(t.Description) > maxDescLen {
		verrs.add("description", "must be at most 65536 bytes")
	}
	if len(t.Tags) > maxTagsCount {
		verrs.add("tags", "must be at most 20 items")
	}
	if t.Status != "" && !model.ValidStatus(string(t.Status)) {
		verrs.add("status", "must be a valid task status")
	}

	return verrs
}

// validateTaskUpdate applies the same length, tag, and status rules for PUT
// /tasks/{id} requests. The service checks the revision after access checks.
func validateTaskUpdate(p *model.TaskPatch) *validationErrors {
	verrs := newValidationErrors()

	if p.ProjectID != nil && *p.ProjectID == "" {
		verrs.add("project_id", "must not be empty")
	}
	if p.Title != nil {
		if *p.Title == "" {
			verrs.add("title", "must not be empty")
		}
		if len(*p.Title) > maxTitleLen {
			verrs.add("title", "must be at most 500 characters")
		}
	}
	if p.Description != nil && len(*p.Description) > maxDescLen {
		verrs.add("description", "must be at most 65536 bytes")
	}
	if p.Tags != nil && len(*p.Tags) > maxTagsCount {
		verrs.add("tags", "must be at most 20 items")
	}
	if p.Status != nil && !model.ValidStatus(string(*p.Status)) {
		verrs.add("status", "must be a valid task status")
	}

	return verrs
}

func (h *TaskHandler) handleList(w http.ResponseWriter, r *http.Request) {

	var projectID = r.URL.Query().Get("project_id")
	var status = r.URL.Query().Get("status")
	var limit = r.URL.Query().Get("limit")
	var offset = r.URL.Query().Get("offset")

	filter := model.TaskFilter{Query: r.URL.Query().Get("query")}

	if projectID != "" {
		filter.ProjectID = &projectID
	}

	filter.Limit = 50
	if limit != "" {
		lim, err := strconv.Atoi(limit)
		if err != nil || lim <= 0 {
			writeError(w, http.StatusBadRequest, "invalid limit parameter")
			return
		}
		filter.Limit = lim
	}

	filter.Offset = 0
	if offset != "" {
		off, err := strconv.Atoi(offset)
		if err != nil || off < 0 {
			writeError(w, http.StatusBadRequest, "invalid offset parameter")
			return
		}
		filter.Offset = off
	}

	if status != "" {
		if !model.ValidStatus(status) {
			writeError(w, http.StatusBadRequest, "invalid status parameter")
			return
		}
		taskStatus := model.TaskStatus(status)
		filter.Status = &taskStatus
	}

	tasks, err := h.service.ListTasks(r.Context(), filter)
	if errors.Is(err, store.ErrInvalidInput) {
		writeError(w, http.StatusBadRequest, "invalid search query")
		return
	}
	if err != nil {
		h.logger.ErrorContext(r.Context(), "failed to list tasks",
			"error", err,
		)
		writeError(w, http.StatusInternalServerError, "failed to list tasks")
		return
	}
	if len(tasks) == 0 {
		tasks = []model.Task{} // Return an empty array instead of null
	}
	writeJSON(w, http.StatusOK, tasks)
}
