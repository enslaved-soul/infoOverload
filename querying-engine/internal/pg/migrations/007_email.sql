-- Email: invites, password resets, alerts and digests can be sent by email (SMTP_* settings). Messages wait in this
-- outbox and a background loop sends them, retrying failures with backoff; replicas claim them with SKIP LOCKED.
CREATE TABLE emails (
    id              bigserial PRIMARY KEY,
    kind            text NOT NULL,                  -- invite | reset | alert | digest | test
    to_addr         text NOT NULL,
    subject         text NOT NULL,
    text_body       text NOT NULL,
    html_body       text NOT NULL DEFAULT '',
    status          text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'failed')),
    attempts        int NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    last_error      text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    sent_at         timestamptz
);
CREATE INDEX emails_due ON emails (next_attempt_at) WHERE status = 'pending';
CREATE INDEX emails_created ON emails (created_at);

-- Alerts and digests can email people as well as (or instead of) calling a webhook. Recipients must have an
-- account in this installation, so the server can't be used to mail strangers.
ALTER TABLE alerts ADD COLUMN emails text[] NOT NULL DEFAULT '{}';
ALTER TABLE digests ADD COLUMN emails text[] NOT NULL DEFAULT '{}';
