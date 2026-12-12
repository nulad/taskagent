package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nulad/taskagent/internal/model"
)

var ErrImportProtected = errors.New("imported tasks cannot be deleted or transferred; rolled-back batches are read-only")

type LinearBatch struct {
	ID      string        `json:"batch"`
	Project string        `json:"project_id"`
	Issues  []LinearIssue `json:"issues"`
}

type LinearIssue struct {
	ID          string           `json:"id"`
	Identifier  string           `json:"identifier"`
	URL         string           `json:"url"`
	Title       string           `json:"title"`
	Description string           `json:"description,omitempty"`
	State       string           `json:"state"`
	Status      model.TaskStatus `json:"status"`
	Assignee    string           `json:"assignee,omitempty"`
	Owner       string           `json:"owner,omitempty"`
	DependsOn   []string         `json:"depends_on,omitempty"`
	Decisions   []LinearDecision `json:"decisions,omitempty"`
	Evidence    []LinearEvidence `json:"evidence,omitempty"`
}

type LinearEvidence struct {
	ID      string `json:"id"`
	URL     string `json:"url"`
	Text    string `json:"text"`
	Date    string `json:"date"`
	Locator string `json:"locator"`
	Format  string `json:"format"`
}

type LinearDecision struct {
	ID        string `json:"id"`
	Author    string `json:"author"`
	CreatedAt string `json:"created_at"`
	Text      string `json:"text"`
	URL       string `json:"url"`
}

type LinearMapping struct {
	SourceID   string `json:"source_id"`
	Identifier string `json:"identifier"`
	TaskID     string `json:"task_id"`
	Baseline   int64  `json:"baseline"`
}

type LinearReport struct {
	Batch      string            `json:"batch"`
	Project    string            `json:"project_id"`
	FrozenAt   string            `json:"frozen_at,omitempty"`
	Mapping    []LinearMapping   `json:"mapping"`
	Changes    []model.TaskEvent `json:"changes,omitempty"`
	Restricted []RestrictedTask  `json:"restricted_tasks,omitempty"`
}

type RestrictedTask struct {
	Task    model.Task        `json:"task"`
	History []model.TaskEvent `json:"history"`
}

func checkImport(ctx context.Context, tx *sql.Tx, id, project string) error {
	var protected bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM linear_members i JOIN linear_batches b ON b.id=i.batch_id
 WHERE i.task_uuid=? AND (b.frozen_at IS NOT NULL OR b.project_uuid<>?))`, id, project).Scan(&protected)
	if err != nil {
		return err
	}
	if protected {
		return ErrImportProtected
	}
	return nil
}

// ImportLinear rehearses all writes in one transaction. A retry reads the
// original mapping without replaying the snapshot over newer work.
func (s *Store) ImportLinear(ctx context.Context, b LinearBatch, apply bool) (LinearReport, error) {
	var empty LinearReport
	if strings.TrimSpace(b.ID) == "" || b.Project == "" || len(b.Issues) == 0 {
		return empty, ErrInvalidInput
	}
	slices.SortFunc(b.Issues, func(a, b LinearIssue) int { return strings.Compare(a.Identifier, b.Identifier) })
	data, err := json.Marshal(b)
	if err != nil {
		return empty, err
	}
	hash := sha256.Sum256(data)
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO linear_batches(id,project_uuid,fingerprint) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING`, b.ID, b.Project, hash[:])
	if err != nil {
		return empty, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return empty, err
	}
	if n == 0 {
		var saved []byte
		if err := tx.QueryRowContext(ctx, `SELECT fingerprint FROM linear_batches WHERE id=?`, b.ID).Scan(&saved); err != nil {
			return empty, err
		}
		if !bytes.Equal(saved, hash[:]) {
			return empty, errors.New("batch already exists with different input")
		}
		return linearReport(ctx, tx, b.ID)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	tasks := make(map[string]*model.Task)
	batchWorkspace, _ := LinearReference(b.Issues[0].URL)
	for index, issue := range b.Issues {
		workspace, number := LinearReference(issue.URL)
		if workspace == "" || workspace != batchWorkspace || number != issue.Identifier || tasks[number] != nil || strings.TrimSpace(issue.ID) == "" {
			return empty, fmt.Errorf("issue %d: expected a unique number and matching Linear URL from the batch workspace", index+1)
		}
		if strings.TrimSpace(issue.State) == "" || !model.ValidStatus(string(issue.Status)) || strings.TrimSpace(issue.Title) == "" || len(issue.Title) > 500 || len(issue.Description) > 65536 {
			return empty, fmt.Errorf("%s: invalid state, status or task text", number)
		}
		task := &model.Task{
			ID:        uuid.NewSHA1(uuid.NameSpaceURL, []byte("linear:"+issue.ID)).String(),
			ProjectID: b.Project, Title: issue.Title, Description: issue.Description,
			Status: issue.Status, Owner: issue.Owner, CreatedAt: now, UpdatedAt: now,
		}
		if issue.Owner != "" {
			var allowed bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE name=? AND active AND (is_admin OR id IN (SELECT user_id FROM user_project_permissions WHERE project_uuid=? AND can_write AND can_read)))`, issue.Owner, b.Project).Scan(&allowed); err != nil {
				return empty, err
			}
			if !allowed {
				return empty, fmt.Errorf("%s: owner must be an existing project writer", number)
			}
		}
		if err := insertTask(ctx, tx, task); err != nil {
			return empty, fmt.Errorf("%s: %w", number, err)
		}
		tasks[number] = task
	}
	// Resolve forward references only after every task exists.
	for _, issue := range b.Issues {
		if err := importDetails(ctx, tx, b.ID, tasks, issue); err != nil {
			return empty, fmt.Errorf("%s: %w", issue.Identifier, err)
		}
	}
	report, err := linearReport(ctx, tx, b.ID)
	if err != nil || !apply {
		return report, err
	}
	return report, tx.Commit()
}

func importDetails(ctx context.Context, tx *sql.Tx, batch string, tasks map[string]*model.Task, issue LinearIssue) error {
	task := tasks[issue.Identifier]
	appendChange := func(action string, value any) error {
		task.Version++
		return insertTaskEvent(ctx, tx, task.ID, task.ProjectID, task.Version, action, map[string]model.FieldChange{action: {To: value}}, task.CreatedAt)
	}
	link := model.Record{Kind: "linear", Key: issue.Identifier, Source: issue.URL, Text: issue.Title, SourceID: issue.ID, SourceStatus: issue.State, SourceOwner: issue.Assignee}
	if err := appendChange("record", link); err != nil {
		return err
	}
	if len(issue.DependsOn) > 0 {
		var plan model.Plan
		for _, ref := range issue.DependsOn {
			dep := tasks[ref]
			if dep == nil {
				return errors.New("missing prerequisite in batch")
			}
			plan.DependsOn = append(plan.DependsOn, dep.ID)
		}
		slices.Sort(plan.DependsOn)
		plan.DependsOn = slices.Compact(plan.DependsOn)
		if err := savePlan(ctx, tx, task, plan); err != nil {
			return err
		}
		if err := appendChange("plan", plan); err != nil {
			return err
		}
	}
	var previous time.Time
	for _, d := range issue.Decisions {
		at, err := time.Parse(time.RFC3339, d.CreatedAt)
		if err != nil || strings.TrimSpace(d.ID) == "" || strings.TrimSpace(d.Author) == "" || strings.TrimSpace(d.Text) == "" || strings.TrimSpace(d.URL) == "" {
			return errors.New("invalid decision provenance")
		}
		if at.Before(previous) {
			return errors.New("list decisions oldest first")
		}
		previous = at
		record := model.Record{Kind: "decision", Key: "linear-comment:" + d.ID, By: d.Author, Text: d.Text, Source: d.URL, Date: at.Format(time.DateOnly), SourceTime: d.CreatedAt, SourceID: d.ID}
		if err := appendChange("record", record); err != nil {
			return err
		}
	}
	for _, e := range issue.Evidence {
		ref, err := url.Parse(e.URL)
		if err != nil || ref.Scheme != "https" || ref.Hostname() == "" || ref.User != nil || ref.RawQuery != "" {
			return errors.New("evidence requires a stable HTTPS link without credentials or query parameters")
		}
		if _, err := time.Parse(time.DateOnly, e.Date); err != nil || strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.ID) != e.ID || strings.TrimSpace(e.Text) == "" || strings.TrimSpace(e.Locator) == "" || (e.Format != "original" && e.Format != "transcript") {
			return errors.New("invalid evidence provenance")
		}
		record := model.Record{Kind: "source", Key: "linear-evidence:" + e.ID, SourceID: e.ID, Source: e.URL, Text: e.Text, Date: e.Date, Locator: e.Locator, Format: e.Format}
		if err := appendChange("record", record); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET version=? WHERE uuid=?`, task.Version, task.ID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO linear_issues(source_id,batch_id,identifier,task_uuid,baseline) VALUES(?,?,?,?,?)`, issue.ID, batch, issue.Identifier, task.ID, task.Version)
	return err
}

func linearReport(ctx context.Context, tx *sql.Tx, batch string) (LinearReport, error) {
	r := LinearReport{Batch: batch}
	err := tx.QueryRowContext(ctx, `SELECT project_uuid,COALESCE(frozen_at,'') FROM linear_batches WHERE id=?`, batch).Scan(&r.Project, &r.FrozenAt)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT source_id,identifier,task_uuid,baseline FROM linear_issues WHERE batch_id=? ORDER BY identifier`, batch)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		var m LinearMapping
		if err := rows.Scan(&m.SourceID, &m.Identifier, &m.TaskID, &m.Baseline); err != nil {
			return r, err
		}
		r.Mapping = append(r.Mapping, m)
	}
	return r, rows.Err()
}

func (s *Store) RollbackLinear(ctx context.Context, batch, dest string, restricted []string) error {
	frozen := false
	err := publishPrivate(dest, func(f *os.File) error {
		report, err := s.freezeLinear(ctx, batch, restricted)
		if err != nil {
			return err
		}
		frozen = true
		return json.NewEncoder(f).Encode(report)
	})
	if err != nil && frozen {
		return fmt.Errorf("batch frozen; retry rollback with a new output path: %w", err)
	}
	return err
}

// Freeze and capture under the same writer lock. Retrying a failed file
// publication returns the same cutoff without reopening the batch.
func (s *Store) freezeLinear(ctx context.Context, batch string, restricted []string) (LinearReport, error) {
	var empty LinearReport
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE linear_batches SET frozen_at=? WHERE id=? AND frozen_at IS NULL`, time.Now().UTC().Format(time.RFC3339), batch)
	if err != nil {
		return empty, err
	}
	newFreeze, err := result.RowsAffected()
	if err != nil {
		return empty, err
	}
	r, err := linearReport(ctx, tx, batch)
	if err != nil {
		return empty, err
	}
	slices.Sort(restricted)
	if newFreeze == 1 && len(restricted) > 0 {
		// Never export another project's history, even for a task moved here.
		selection, err := json.Marshal(restricted)
		if err != nil {
			return empty, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO linear_restricted_tasks(batch_id,task_uuid)
			SELECT ?,uuid FROM tasks WHERE uuid IN (SELECT value FROM json_each(?)) AND project_uuid=?
			AND uuid NOT IN (SELECT task_uuid FROM linear_members)
			AND NOT EXISTS (SELECT 1 FROM task_events WHERE task_uuid=tasks.uuid AND
			 (project_uuid IS NOT tasks.project_uuid OR json_extract(changes,'$.project_id') IS NOT NULL
			 OR json_extract(changes,'$.record.to.kind')='linear'))`, batch, string(selection), r.Project)
		if err != nil {
			return empty, err
		}
		var split bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM tasks t JOIN json_each(t.plan,'$.depends_on') dep
			LEFT JOIN linear_restricted_tasks a ON a.task_uuid=t.uuid
			LEFT JOIN linear_restricted_tasks b ON b.task_uuid=dep.value
			WHERE t.project_uuid=? AND (a.batch_id IS ?) != (b.batch_id IS ?))`, r.Project, batch, batch).Scan(&split)
		if err != nil {
			return empty, err
		}
		if split {
			return empty, errors.New("artifact selection splits a dependency; include both tasks")
		}
	}
	var ids []string
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT json_group_array(task_uuid ORDER BY task_uuid) FROM linear_restricted_tasks WHERE batch_id=?`, batch).Scan(&raw); err != nil {
		return empty, err
	}
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return empty, err
	}
	if len(restricted) > 0 && !slices.Equal(ids, restricted) {
		if newFreeze == 1 {
			return empty, errors.New("expected distinct unlinked artifact tasks from this project only")
		}
		return empty, errors.New("cannot change artifact selection after freeze")
	}
	for _, id := range ids {
		task, err := getTask(ctx, tx, id)
		if err != nil {
			return empty, err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,task_uuid,version,action,actor_user_id,COALESCE(actor_name,''),changes,created_at FROM task_events WHERE task_uuid=? ORDER BY id`, id)
		if err != nil {
			return empty, err
		}
		history, err := scanEvents(rows)
		rows.Close()
		if err != nil {
			return empty, err
		}
		r.Restricted = append(r.Restricted, RestrictedTask{Task: task, History: history})
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.id,e.task_uuid,e.version,e.action,e.actor_user_id,COALESCE(e.actor_name,''),e.changes,e.created_at
 FROM task_events e JOIN linear_issues i ON i.task_uuid=e.task_uuid WHERE i.batch_id=? AND e.version>i.baseline ORDER BY e.id`, batch)
	if err != nil {
		return empty, err
	}
	defer rows.Close()
	r.Changes, err = scanEvents(rows)
	if err != nil {
		return empty, err
	}
	return r, tx.Commit()
}
