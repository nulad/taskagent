package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/nulad/taskagent/internal/model"
)

var ErrLinked = errors.New("remove incoming dependencies first; transfers also require an empty handoff plan")

// Match the authorized task revision so a concurrent transfer cannot expose
// another project's records. The inverse relation is derived, never edited.
func (s *Store) Handoff(ctx context.Context, task model.Task) (model.Handoff, error) {
	h := model.Handoff{Task: task}
	var plan, blocks, records string
	err := s.DB.QueryRowContext(ctx, `SELECT t.plan,
  (SELECT json_group_array(d.uuid ORDER BY d.uuid) FROM tasks d, json_each(d.plan,'$.depends_on') dep
   WHERE d.project_uuid=t.project_uuid AND dep.value=t.uuid),
  (SELECT json_group_array(json_extract(e.changes,'$.record.to') ORDER BY e.id) FROM task_events e
   WHERE e.task_uuid=t.uuid AND e.project_uuid=t.project_uuid AND e.action='record')
  FROM tasks t WHERE t.uuid=? AND t.version=? AND t.project_uuid=?`, task.ID, task.Version, task.ProjectID).Scan(&plan, &blocks, &records)
	if errors.Is(err, sql.ErrNoRows) {
		return h, ErrConflict
	}
	if err != nil {
		return h, err
	}
	if err = json.Unmarshal([]byte(plan), &h.Plan); err != nil {
		return h, err
	}
	if err = json.Unmarshal([]byte(blocks), &h.Blocks); err != nil {
		return h, err
	}
	err = json.Unmarshal([]byte(records), &h.Records)
	return h, err
}

// Run after the conditional write, while SQLite holds the writer lock.
func savePlan(ctx context.Context, tx *sql.Tx, task *model.Task, plan any) error {
	data, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE tasks SET plan=? WHERE uuid=?`, string(data), task.ID); err != nil {
		return err
	}
	var invalid bool
	err = tx.QueryRowContext(ctx, `WITH RECURSIVE prerequisites(id) AS (
  SELECT value FROM json_each(?,'$.depends_on')
  UNION
  SELECT dep.value FROM prerequisites p JOIN tasks t ON t.uuid=p.id, json_each(t.plan,'$.depends_on') dep
  WHERE t.project_uuid=?
 ) SELECT EXISTS(SELECT 1 FROM prerequisites p LEFT JOIN tasks t ON t.uuid=p.id
   WHERE p.id=? OR t.uuid IS NULL OR t.project_uuid<>?)`, string(data), task.ProjectID, task.ID, task.ProjectID).Scan(&invalid)
	if err != nil {
		return err
	}
	if invalid {
		return ErrInvalidInput
	}
	return nil
}

func checkDependents(ctx context.Context, tx *sql.Tx, id string) error {
	var linked bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks t,json_each(t.plan,'$.depends_on') dep WHERE dep.value=?)`, id).Scan(&linked)
	if err != nil {
		return err
	}
	if linked {
		return ErrLinked
	}
	return nil
}
