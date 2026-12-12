-- Keep reservations after a move or deletion so a late retry cannot recreate work.
CREATE TABLE task_create_keys (
    project_uuid TEXT NOT NULL,
    create_key TEXT NOT NULL,
    task_uuid TEXT NOT NULL,
    request_hash BLOB NOT NULL,
    PRIMARY KEY (project_uuid, create_key)
);
