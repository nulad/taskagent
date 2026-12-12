ALTER TABLE tasks ADD COLUMN plan TEXT NOT NULL DEFAULT '{}';

CREATE UNIQUE INDEX task_record_key ON task_events(
    task_uuid, project_uuid, json_extract(changes, '$.record.to.key')
) WHERE action = 'record';
