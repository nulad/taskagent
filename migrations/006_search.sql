-- A Linear identity belongs to one task per project. An ordinary mention
-- in another task's description or evidence does not claim that identity.
CREATE UNIQUE INDEX linear_identity ON task_events(
    project_uuid, json_extract(changes, '$.record.to.key')
) WHERE action = 'record' AND json_extract(changes, '$.record.to.kind') = 'linear';

-- Only the current project's sources may contribute to a search hit.
CREATE VIEW task_documents AS
SELECT t.uuid, t.name, t.description, (
    SELECT group_concat(content, char(10)) FROM (
        SELECT CASE e.action WHEN 'record' THEN
            concat_ws(char(10), json_extract(e.changes, '$.record.to.text'),
                json_extract(e.changes, '$.record.to.source'), json_extract(e.changes, '$.record.to.locator'),
                json_extract(e.changes, '$.record.to.date'), json_extract(e.changes, '$.record.to.key'))
        ELSE concat_ws(char(10), json_extract(e.changes, '$.text.to'), json_extract(e.changes, '$.source.to')) END AS content
        FROM task_events e WHERE e.task_uuid = t.uuid AND e.project_uuid = t.project_uuid
            AND e.action IN ('record', 'decision', 'evidence')
    )
) AS sources FROM tasks t;

CREATE VIRTUAL TABLE task_search USING fts5(uuid UNINDEXED, name, description, sources, tokenize='trigram');
INSERT INTO task_search SELECT * FROM task_documents;

-- Task writes finish by appending an event in the same transaction.
CREATE TRIGGER index_new_task AFTER INSERT ON task_events WHEN NEW.action = 'created'
BEGIN
    INSERT INTO task_search SELECT * FROM task_documents WHERE uuid = NEW.task_uuid;
END;

CREATE TRIGGER refresh_task_search AFTER INSERT ON task_events
WHEN NEW.action IN ('deleted','record','decision','evidence')
    OR json_type(NEW.changes,'$.title') IS NOT NULL
    OR json_type(NEW.changes,'$.description') IS NOT NULL
    OR json_type(NEW.changes,'$.project_id') IS NOT NULL
BEGIN
    DELETE FROM task_search WHERE uuid = NEW.task_uuid;
    INSERT INTO task_search SELECT * FROM task_documents WHERE uuid = NEW.task_uuid;
END;
