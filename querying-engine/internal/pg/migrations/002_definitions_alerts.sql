-- Data hygiene: descriptions, hidden events and merged event names, per project.
CREATE TABLE definitions (
    project_id  text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    kind        text NOT NULL CHECK (kind IN ('event', 'property')),
    name        text NOT NULL,
    description text NOT NULL DEFAULT '',
    hidden      boolean NOT NULL DEFAULT false,
    merged_into text NOT NULL DEFAULT '',          -- events only: reports read this event as merged_into
    updated_at  timestamptz NOT NULL DEFAULT now(),
    updated_by  text REFERENCES users (id) ON DELETE SET NULL,
    PRIMARY KEY (project_id, kind, name)
);

-- Alerts: a metric checked on a schedule; a webhook is called when it starts and stops breaching.
CREATE TABLE alerts (
    id            text PRIMARY KEY,
    project_id    text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name          text NOT NULL,
    definition    jsonb NOT NULL,
    webhook_url   text NOT NULL,
    enabled       boolean NOT NULL DEFAULT true,
    state         text NOT NULL DEFAULT 'ok' CHECK (state IN ('ok', 'firing')),
    last_value    double precision,
    last_baseline double precision,
    last_error    text NOT NULL DEFAULT '',
    checked_at    timestamptz,
    next_check_at timestamptz NOT NULL DEFAULT now(),
    created_by    text REFERENCES users (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX alerts_due ON alerts (next_check_at) WHERE enabled;

CREATE TABLE alert_events (
    id         bigserial PRIMARY KEY,
    alert_id   text NOT NULL REFERENCES alerts (id) ON DELETE CASCADE,
    at         timestamptz NOT NULL DEFAULT now(),
    state      text NOT NULL,          -- firing | resolved | test
    value      double precision,
    baseline   double precision,
    delivered  boolean NOT NULL,
    error      text NOT NULL DEFAULT ''
);
CREATE INDEX alert_events_alert ON alert_events (alert_id, at DESC);
