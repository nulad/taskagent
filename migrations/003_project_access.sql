ALTER TABLE user_project_permissions ADD COLUMN can_admin BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TRIGGER remove_project_grants BEFORE DELETE ON projects
BEGIN
    DELETE FROM user_project_permissions WHERE project_uuid = OLD.uuid;
END;

-- Keep the last project available for authorization after task deletion.
-- Already deleted tasks have no reliable project and remain server-admin only.
ALTER TABLE task_events ADD COLUMN project_uuid TEXT;
-- The next transfer records which project owned each earlier event.
UPDATE task_events AS event SET project_uuid = COALESCE(
    (SELECT json_extract(next.changes, '$.project_id.from')
     FROM task_events AS next
     WHERE next.task_uuid = event.task_uuid AND next.id > event.id
       AND json_extract(next.changes, '$.project_id.from') IS NOT NULL
     ORDER BY next.id LIMIT 1),
    (SELECT project_uuid FROM tasks WHERE uuid = event.task_uuid)
);
