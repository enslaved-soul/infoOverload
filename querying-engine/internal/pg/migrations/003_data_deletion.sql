-- Deleting data in bulk is an owner's call: owners always may, and they can let other people do it.
-- Those people still need to be admins of the project they delete from.
ALTER TABLE users ADD COLUMN can_delete_data boolean NOT NULL DEFAULT false;

-- Bulk deletions of a project's events (all of them, a time range, some events, or both). They run in the
-- background; this is their record and status.
CREATE TABLE data_deletions (
    id           text PRIMARY KEY,
    project_id   text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    from_ts      timestamptz,                         -- NULL: from the beginning
    to_ts        timestamptz,                         -- NULL: up to the moment it ran
    events       text[] NOT NULL DEFAULT '{}',        -- stored event names; empty = every event
    estimated    bigint NOT NULL DEFAULT 0,           -- events matched when it was requested
    status       text NOT NULL CHECK (status IN ('running', 'done', 'failed')),
    error        text NOT NULL DEFAULT '',
    requested_by text REFERENCES users (id) ON DELETE SET NULL,
    requester    text NOT NULL DEFAULT '',            -- email at the time, kept if the account goes
    created_at   timestamptz NOT NULL DEFAULT now(),
    finished_at  timestamptz
);
CREATE INDEX data_deletions_project ON data_deletions (project_id, created_at DESC);
-- One deletion at a time per project.
CREATE UNIQUE INDEX data_deletions_one_running ON data_deletions (project_id) WHERE status = 'running';
