CREATE TABLE linear_batches (
    id TEXT PRIMARY KEY,
    project_uuid TEXT NOT NULL REFERENCES projects(uuid),
    fingerprint BLOB NOT NULL,
    frozen_at TEXT
);

CREATE TABLE linear_issues (
    source_id TEXT PRIMARY KEY,
    batch_id TEXT NOT NULL REFERENCES linear_batches(id),
    identifier TEXT NOT NULL,
    task_uuid TEXT NOT NULL UNIQUE REFERENCES tasks(uuid),
    baseline INTEGER NOT NULL
);
CREATE INDEX linear_batch_members ON linear_issues(batch_id);

-- Enforce the cutover boundary in the same write that checks the version.
CREATE TRIGGER protect_linear_update BEFORE UPDATE ON tasks
WHEN EXISTS (SELECT 1 FROM linear_issues i JOIN linear_batches b ON b.id=i.batch_id
    WHERE i.task_uuid=OLD.uuid AND (b.frozen_at IS NOT NULL OR b.project_uuid<>NEW.project_uuid))
BEGIN SELECT RAISE(IGNORE); END;

CREATE TRIGGER protect_linear_delete BEFORE DELETE ON tasks
WHEN EXISTS (SELECT 1 FROM linear_issues WHERE task_uuid=OLD.uuid)
BEGIN SELECT RAISE(IGNORE); END;
