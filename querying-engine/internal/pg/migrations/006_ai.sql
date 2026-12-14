-- Asking questions in plain language, answered by an AI model with the installation's own API key.
-- Owners and admins manage the AI connections, and can let other people manage them too.
ALTER TABLE users ADD COLUMN can_manage_ai boolean NOT NULL DEFAULT false;

-- An AI provider account. The key is encrypted (AES-256-GCM, with a key derived from SECRETS_KEY or
-- ADMIN_SECRET) and is never sent back to the dashboard; key_hint is what people see ("sk-ant-…9f3c").
CREATE TABLE ai_connections (
    id             text PRIMARY KEY,
    name           text NOT NULL,
    provider       text NOT NULL CHECK (provider IN ('anthropic', 'openai')),
    model          text NOT NULL,
    base_url       text NOT NULL DEFAULT '',        -- OpenAI-compatible endpoints only
    key_ciphertext bytea,                           -- NULL: no key (a local endpoint that needs none)
    key_hint       text NOT NULL DEFAULT '',
    share_results  boolean NOT NULL DEFAULT true,   -- false: the model never sees report numbers
    is_default     boolean NOT NULL DEFAULT false,
    created_by     text REFERENCES users (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ai_connections_one_default ON ai_connections (is_default) WHERE is_default;

-- One row per question: who asked, through which connection, and what it cost in tokens. The question itself
-- is not kept.
CREATE TABLE ai_usage (
    id            bigserial PRIMARY KEY,
    user_id       text REFERENCES users (id) ON DELETE SET NULL,
    project_id    text REFERENCES projects (id) ON DELETE CASCADE,
    connection_id text REFERENCES ai_connections (id) ON DELETE SET NULL,
    input_tokens  bigint NOT NULL DEFAULT 0,
    output_tokens bigint NOT NULL DEFAULT 0,
    tool_calls    int NOT NULL DEFAULT 0,
    ok            boolean NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ai_usage_user ON ai_usage (user_id, created_at DESC);
CREATE INDEX ai_usage_connection ON ai_usage (connection_id, created_at DESC);
