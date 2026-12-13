-- Per-project settings: time zone for days and weeks, automatic retention, and ingestion rules.
ALTER TABLE projects ADD COLUMN timezone text NOT NULL DEFAULT 'UTC';
ALTER TABLE projects ADD COLUMN retention_days int CHECK (retention_days IS NULL OR retention_days BETWEEN 30 AND 3650);
ALTER TABLE projects ADD COLUMN retention_ran_at timestamptz;
ALTER TABLE projects ADD COLUMN ingest_paused boolean NOT NULL DEFAULT false;   -- accepted, then dropped
ALTER TABLE projects ADD COLUMN blocked_events text[] NOT NULL DEFAULT '{}';      -- dropped at ingestion

-- Notes on charts ("v2.3 shipped", "spring campaign"), shown on every time chart of the project.
CREATE TABLE annotations (
    id         text PRIMARY KEY,
    project_id text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    at         timestamptz NOT NULL,
    text       text NOT NULL,
    created_by text REFERENCES users (id) ON DELETE SET NULL,
    author     text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX annotations_project ON annotations (project_id, at);

-- Read-only links to one dashboard. The link holds a random token; only its SHA-256 is stored.
CREATE TABLE dashboard_shares (
    id             text PRIMARY KEY,
    dashboard_id   text NOT NULL REFERENCES dashboards (id) ON DELETE CASCADE,
    token_hash     text NOT NULL UNIQUE,
    created_by     text REFERENCES users (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    last_viewed_at timestamptz
);
CREATE INDEX dashboard_shares_dashboard ON dashboard_shares (dashboard_id);

-- A dashboard's numbers posted to Slack (or any webhook) on a schedule, in the project's time zone.
CREATE TABLE digests (
    id           text PRIMARY KEY,
    dashboard_id text NOT NULL REFERENCES dashboards (id) ON DELETE CASCADE,
    webhook_url  text NOT NULL,
    frequency    text NOT NULL CHECK (frequency IN ('daily', 'weekly')),
    hour         int NOT NULL CHECK (hour BETWEEN 0 AND 23),
    weekday      int NOT NULL DEFAULT 1 CHECK (weekday BETWEEN 0 AND 6), -- weekly: 0 = Sunday
    enabled      boolean NOT NULL DEFAULT true,
    next_run_at  timestamptz NOT NULL,
    last_run_at  timestamptz,
    last_error   text NOT NULL DEFAULT '',
    created_by   text REFERENCES users (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX digests_due ON digests (next_run_at) WHERE enabled;

-- Instance settings changed from the control panel; they override the environment's defaults.
CREATE TABLE settings (
    key        text PRIMARY KEY,
    value      jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    updated_by text NOT NULL DEFAULT ''
);
