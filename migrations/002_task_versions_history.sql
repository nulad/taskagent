ALTER TABLE tasks ADD COLUMN version INTEGER NOT NULL DEFAULT 1;

-- History outlives the task row on purpose, so deletes stay auditable.
CREATE TABLE IF NOT EXISTS task_events (
    id INTEGER PRIMARY KEY,
    task_uuid TEXT NOT NULL,
    version INTEGER NOT NULL,
    action TEXT NOT NULL,
    actor_user_id INTEGER,
    actor_name TEXT,
    changes TEXT,
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_task_events_task ON task_events(task_uuid, id);
