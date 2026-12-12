-- Only explicitly selected tasks without a source issue join a frozen batch.
CREATE TABLE linear_restricted_tasks (
    task_uuid TEXT PRIMARY KEY NOT NULL REFERENCES tasks(uuid),
    batch_id TEXT NOT NULL REFERENCES linear_batches(id)
);

CREATE VIEW linear_members AS
    SELECT task_uuid, batch_id FROM linear_issues
    UNION ALL SELECT task_uuid, batch_id FROM linear_restricted_tasks;

CREATE TRIGGER protect_restricted_update BEFORE UPDATE ON tasks
WHEN EXISTS (SELECT 1 FROM linear_restricted_tasks WHERE task_uuid=OLD.uuid)
BEGIN SELECT RAISE(IGNORE); END;

CREATE TRIGGER protect_restricted_delete BEFORE DELETE ON tasks
WHEN EXISTS (SELECT 1 FROM linear_restricted_tasks WHERE task_uuid=OLD.uuid)
BEGIN SELECT RAISE(IGNORE); END;
