package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nulad/taskagent/internal/logging"
	"github.com/nulad/taskagent/internal/model"
)

func (s *Store) statusExists(ctx context.Context, name string) (bool, error) {
	var exists bool
	err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM statuses WHERE name = ?)", name).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists, nil
}

var ErrCreateKey = errors.New("create key already used for different or unavailable work in this project")

func (s *Store) CreateTask(ctx context.Context, task *model.Task) error {
	if task == nil || task.ProjectID == "" || task.Title == "" {
		return ErrInvalidInput
	}

	currTimestamp := time.Now().UTC().Format(time.RFC3339)
	task.ID = uuid.New().String()
	task.Owner = ""
	task.CreatedAt = currTimestamp
	task.UpdatedAt = currTimestamp
	if task.Status == "" {
		task.Status = "backlog"
	}
	ok, err := s.statusExists(ctx, task.Status.String())
	if err != nil {
		logging.LogWithError(ctx, s.logger, "failed to check status existence", err, slog.String("status", task.Status.String()))
		return err
	}
	if !ok {
		return ErrInvalidInput
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if task.CreateKey != nil {
		key := *task.CreateKey
		task.CreateKey = nil
		if key == "" || len(key) > 256 || strings.TrimSpace(key) != key || strings.ContainsRune(key, 0) {
			return ErrInvalidInput
		}
		// Compare the original request, not the task after subsequent edits.
		body, err := json.Marshal(model.Task{Title: task.Title, Description: task.Description, Status: task.Status, Tags: task.Tags})
		if err != nil {
			return err
		}
		hash := sha256.Sum256(body)
		var id string
		err = tx.QueryRowContext(ctx, `INSERT INTO task_create_keys(project_uuid,create_key,task_uuid,request_hash)
			VALUES (?,?,?,?) ON CONFLICT DO NOTHING RETURNING task_uuid`, task.ProjectID, key, task.ID, hash[:]).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			err = tx.QueryRowContext(ctx, `SELECT task_uuid FROM task_create_keys WHERE project_uuid=? AND create_key=? AND request_hash=?`, task.ProjectID, key, hash[:]).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrCreateKey
			}
			if err != nil {
				return err
			}
			current, err := getTask(ctx, tx, id)
			if errors.Is(err, ErrNotFound) || err == nil && current.ProjectID != task.ProjectID {
				return ErrCreateKey
			}
			*task = current
			return err
		}
		if err != nil {
			return err
		}
	}
	if err := insertTask(ctx, tx, task); err != nil {
		return err
	}
	return tx.Commit()
}

func insertTask(ctx context.Context, tx *sql.Tx, task *model.Task) error {
	tagsJSON, err := json.Marshal(task.Tags)
	if err != nil {
		return err
	}

	query := `
		INSERT INTO tasks (uuid, project_uuid, name, description, status_id, tags, version, created_at, updated_at, owner)
		VALUES (?, ?, ?, ?, (SELECT id FROM statuses WHERE name = ?), ?, 1, ?, ?, NULLIF(?,''))
		`

	_, err = tx.ExecContext(
		ctx,
		query,
		task.ID,
		task.ProjectID,
		task.Title,
		task.Description,
		task.Status,
		string(tagsJSON),
		task.CreatedAt,
		task.UpdatedAt,
		task.Owner,
	)
	if err != nil {
		return err
	}
	task.Version = 1
	return insertTaskEvent(ctx, tx, task.ID, task.ProjectID, 1, model.EventCreated, nil, task.CreatedAt)
}

func insertTaskEvent(ctx context.Context, tx *sql.Tx, taskID, projectID string, version int64, action string, changes map[string]model.FieldChange, at string) error {
	var actorID sql.NullInt64
	var actorName sql.NullString
	if a, ok := model.ActorFrom(ctx); ok {
		actorID = sql.NullInt64{Int64: a.ID, Valid: true}
		actorName = sql.NullString{String: a.Name, Valid: true}
	}
	var changesJSON sql.NullString
	if len(changes) > 0 {
		b, err := json.Marshal(changes)
		if err != nil {
			return err
		}
		changesJSON = sql.NullString{String: string(b), Valid: true}
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO task_events (task_uuid, project_uuid, version, action, actor_user_id, actor_name, changes, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(project_uuid, json_extract(changes, '$.record.to.key'))
		WHERE action='record' AND json_extract(changes, '$.record.to.kind')='linear' DO NOTHING`,
		taskID, projectID, version, action, actorID, actorName, changesJSON, at,
	)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrLinearIdentity
	}
	return nil
}

func (s *Store) GetTask(ctx context.Context, id string) (model.Task, error) {
	return getTask(ctx, s.DB, id)
}

func getTask(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string) (model.Task, error) {
	if id == "" {
		return model.Task{}, ErrInvalidInput
	}

	var tagsJSON string

	query := `
		SELECT
			t.uuid,
			t.project_uuid,
			t.name,
			COALESCE(t.description, ''),
			s.name,
			COALESCE(t.tags, '[]'),
			COALESCE(t.owner, ''),
			t.version,
			t.created_at,
			COALESCE(t.updated_at, '')
		FROM tasks t	
		JOIN statuses s ON s.id = t.status_id
		WHERE t.uuid = ?
		`

	var task model.Task
	err := db.QueryRowContext(ctx, query, id).Scan(
		&task.ID,
		&task.ProjectID,
		&task.Title,
		&task.Description,
		&task.Status,
		&tagsJSON,
		&task.Owner,
		&task.Version,
		&task.CreatedAt,
		&task.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return model.Task{}, ErrNotFound
		}
		return model.Task{}, err
	}
	if err := json.Unmarshal([]byte(tagsJSON), &task.Tags); err != nil {
		return model.Task{}, err
	}

	return task, nil
}

func (s *Store) ListTasks(ctx context.Context, filter model.TaskFilter) ([]model.Task, error) {
	tasks := []model.Task{}

	query := `
		SELECT
			t.uuid,
			t.project_uuid,
			t.name,
			COALESCE(t.description, ''),
			s.name,
			COALESCE(t.tags, '[]'),
			COALESCE(t.owner, ''),
			t.version,
			t.created_at,
			COALESCE(t.updated_at, '')
		FROM tasks t	
		JOIN statuses s ON s.id = t.status_id
		`

	var conditions []string
	var args []any
	if actor, _ := model.ActorFrom(ctx); !actor.IsAdmin {
		conditions = append(conditions, "t.project_uuid IN "+readableProjects)
		args = append(args, actor.ID)
	}

	if filter.ProjectID != nil {
		conditions = append(conditions, "t.project_uuid = ?")
		args = append(args, *filter.ProjectID)
	}
	if text := strings.TrimSpace(filter.Query); text != "" {
		condition, values := searchCondition(text)
		conditions = append(conditions, condition)
		args = append(args, values...)
	}

	if filter.Status != nil {
		conditions = append(conditions, "s.name = ?")
		args = append(args, *filter.Status)
	}

	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}

	query += " ORDER BY t.created_at DESC, t.uuid"

	if filter.Limit > 0 {
		query += " LIMIT ?"
		args = append(args, filter.Limit)
	}

	if filter.Offset > 0 {
		query += " OFFSET ?"
		args = append(args, filter.Offset)
	}

	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		logging.LogWithError(ctx, s.logger, "failed to list tasks", err)
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var tagsJSON string
		var task model.Task

		err := rows.Scan(
			&task.ID,
			&task.ProjectID,
			&task.Title,
			&task.Description,
			&task.Status,
			&tagsJSON,
			&task.Owner,
			&task.Version,
			&task.CreatedAt,
			&task.UpdatedAt,
		)
		if err != nil {
			logging.LogWithError(ctx, s.logger, "failed to scan task", err)
			return nil, err
		}

		if err := json.Unmarshal([]byte(tagsJSON), &task.Tags); err != nil {
			logging.LogWithError(ctx, s.logger, "failed to unmarshal task tags", err)
			return nil, err
		}
		tasks = append(tasks, task)
	}
	if err := rows.Err(); err != nil {
		logging.LogWithError(ctx, s.logger, "failed to iterate tasks", err)
		return nil, err
	}

	return tasks, nil
}

// UpdateTask saves task only if the stored row is still at expectedVersion,
// bumps the version, and records an event with the given action and changes
// in the same transaction. It returns ErrConflict when another write landed
// first, and ErrNotFound when the task does not exist.
func (s *Store) UpdateTask(ctx context.Context, task *model.Task, expectedVersion int64, action string, changes map[string]model.FieldChange) error {
	if task == nil || task.ID == "" || task.Title == "" || task.ProjectID == "" || task.Status == "" {
		return ErrInvalidInput
	}

	ok, err := s.statusExists(ctx, task.Status.String())
	if err != nil {
		logging.LogWithError(ctx, s.logger, "failed to check status existence", err, slog.String("status", task.Status.String()))
		return err
	}
	if !ok {
		return ErrInvalidInput
	}

	currTimestamp := time.Now().UTC().Format(time.RFC3339)
	tagsJSON, err := json.Marshal(task.Tags)
	if err != nil {
		logging.LogWithError(ctx, s.logger, "failed to marshal task tags", err, slog.String("task_id", task.ID))
		return err
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	query := `
		UPDATE tasks
		SET
			project_uuid = ?,
			name = ?,
			description = ?,
			status_id = (SELECT id FROM statuses WHERE name = ?),
			tags = ?,
			owner = NULLIF(?, ''),
			version = version + 1,
			updated_at = ?
		WHERE uuid = ? AND version = ?
		`

	result, err := tx.ExecContext(
		ctx,
		query,
		task.ProjectID,
		task.Title,
		task.Description,
		task.Status,
		string(tagsJSON),
		task.Owner,
		currTimestamp,
		task.ID,
		expectedVersion,
	)
	if err != nil {
		logging.LogWithError(ctx, s.logger, "failed to update task", err, slog.String("task_id", task.ID))
		return err
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		logging.LogWithError(ctx, s.logger, "failed to get rows affected", err)
		return err
	}
	if rowsAffected == 0 {
		return taskWriteMiss(ctx, tx, task.ID, task.ProjectID)
	}

	// Check the recipient while holding the write lock so revocation cannot
	// slip between the permission check and the ownership change.
	if action == model.EventTransferred {
		var eligible bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM users u WHERE u.name=? AND u.active AND (u.is_admin OR EXISTS(
				SELECT 1 FROM user_project_permissions p WHERE p.user_id=u.id
				AND p.project_uuid=? AND p.can_read AND p.can_write)))`, task.Owner, task.ProjectID).Scan(&eligible)
		if err != nil {
			return err
		}
		if !eligible {
			return ErrInvalidInput
		}
	}
	if _, moving := changes["project_id"]; moving {
		if err := checkDependents(ctx, tx, task.ID); err != nil {
			return err
		}
		var plan string
		if err := tx.QueryRowContext(ctx, `SELECT plan FROM tasks WHERE uuid=?`, task.ID).Scan(&plan); err != nil {
			return err
		}
		if plan != "{}" {
			return ErrLinked
		}
	}
	if change, ok := changes["plan"]; ok {
		if err := savePlan(ctx, tx, task, change.To); err != nil {
			return err
		}
		// Every changed edge must be recoverable from one batch's mapping.
		var crossesBatch bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM tasks t, json_each(t.plan,'$.depends_on') dep
			WHERE t.uuid=? AND (SELECT batch_id FROM linear_members WHERE task_uuid=t.uuid)
			IS NOT (SELECT batch_id FROM linear_members WHERE task_uuid=dep.value))`, task.ID).Scan(&crossesBatch)
		if err != nil {
			return err
		}
		if crossesBatch {
			return ErrInvalidInput
		}
	}
	task.Version = expectedVersion + 1
	task.UpdatedAt = currTimestamp
	if err := insertTaskEvent(ctx, tx, task.ID, task.ProjectID, task.Version, action, changes, currTimestamp); err != nil {
		logging.LogWithError(ctx, s.logger, "failed to record task event", err, slog.String("task_id", task.ID))
		return err
	}
	return tx.Commit()
}

func taskWriteMiss(ctx context.Context, tx *sql.Tx, id, project string) error {
	if err := checkImport(ctx, tx, id, project); err != nil {
		return err
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM tasks WHERE uuid = ?)", id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return ErrConflict
}

func (s *Store) DeleteTask(ctx context.Context, id string, expectedVersion int64) error {
	if id == "" || expectedVersion < 1 {
		return ErrInvalidInput
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var version int64
	var project string
	query := "DELETE FROM tasks WHERE uuid = ? AND version = ?"
	args := []any{id, expectedVersion}
	if actor, _ := model.ActorFrom(ctx); !actor.IsAdmin {
		query += ` AND project_uuid IN (SELECT project_uuid FROM user_project_permissions WHERE user_id = ? AND can_read AND can_write)`
		args = append(args, actor.ID)
	}
	err = tx.QueryRowContext(ctx, query+" RETURNING version, project_uuid", args...).Scan(&version, &project)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return taskWriteMiss(ctx, tx, id, "")
		}
		logging.LogWithError(ctx, s.logger, "failed to delete task", err, slog.String("task_id", id))
		return err
	}

	if err := checkDependents(ctx, tx, id); err != nil {
		return err
	}
	currTimestamp := time.Now().UTC().Format(time.RFC3339)
	if err := insertTaskEvent(ctx, tx, id, project, version+1, model.EventDeleted, nil, currTimestamp); err != nil {
		logging.LogWithError(ctx, s.logger, "failed to record task event", err, slog.String("task_id", id))
		return err
	}
	return tx.Commit()
}

// ListTaskEvents returns a task's history, oldest first. It also returns the
// history of deleted tasks.
func (s *Store) ListTaskEvents(ctx context.Context, taskID string) ([]model.TaskEvent, error) {
	query := `
		SELECT id, task_uuid, version, action, actor_user_id, COALESCE(actor_name, ''), changes, created_at
		FROM task_events
		WHERE task_uuid = ?`
	args := []any{taskID}
	if actor, _ := model.ActorFrom(ctx); !actor.IsAdmin {
		// A transfer event may include old field values from both projects.
		query = `WITH visible AS ` + readableProjects + query + `
			AND (SELECT project_uuid FROM task_events WHERE task_uuid = ? ORDER BY id DESC LIMIT 1) IN visible
			AND project_uuid IN visible
			AND COALESCE(json_extract(changes, '$.project_id.from'),project_uuid) IN visible`
		args = []any{actor.ID, taskID, taskID}
	}
	rows, err := s.DB.QueryContext(ctx, query+" ORDER BY id", args...)
	if err != nil {
		logging.LogWithError(ctx, s.logger, "failed to list task events", err, slog.String("task_id", taskID))
		return nil, err
	}
	defer rows.Close()

	return scanEvents(rows)
}

func scanEvents(rows *sql.Rows) ([]model.TaskEvent, error) {
	events := []model.TaskEvent{}
	for rows.Next() {
		var e model.TaskEvent
		var actorID sql.NullInt64
		var changes sql.NullString
		if err := rows.Scan(&e.ID, &e.TaskID, &e.Version, &e.Action, &actorID, &e.ActorName, &changes, &e.CreatedAt); err != nil {
			return nil, err
		}
		if actorID.Valid {
			e.ActorID = &actorID.Int64
		}
		if changes.Valid {
			if err := json.Unmarshal([]byte(changes.String), &e.Changes); err != nil {
				return nil, err
			}
		}
		events = append(events, e)
	}
	return events, rows.Err()
}
