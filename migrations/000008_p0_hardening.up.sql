-- +goose Up
-- P0 Enterprise Hardening:
-- 1. Project monthly budget quota column
-- 2. Prompt caching token pricing overrides on model_prices
-- 3. Declarative monthly range partitioning for usage_events & request_audit_logs

ALTER TABLE projects
    ADD COLUMN IF NOT EXISTS monthly_budget_usd NUMERIC(20, 10) CHECK (monthly_budget_usd IS NULL OR monthly_budget_usd >= 0);

ALTER TABLE model_prices
    ADD COLUMN IF NOT EXISTS cache_read_input_price NUMERIC(20, 10) CHECK (cache_read_input_price IS NULL OR cache_read_input_price >= 0),
    ADD COLUMN IF NOT EXISTS cache_creation_input_price NUMERIC(20, 10) CHECK (cache_creation_input_price IS NULL OR cache_creation_input_price >= 0);

-- Convert usage_events into a partitioned table if it is still a regular unpartitioned table ('r').
DO $$
DECLARE
    kind "char";
    m_offset integer;
    p_start date;
    p_end date;
    p_name text;
BEGIN
    SELECT c.relkind INTO kind
    FROM pg_class c
    JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE n.nspname = 'public' AND c.relname = 'usage_events';

    IF kind = 'r' THEN
        DROP INDEX IF EXISTS usage_events_request_id_idx;
        DROP INDEX IF EXISTS usage_events_organization_id_idx;
        DROP INDEX IF EXISTS usage_events_created_at_idx;
        DROP INDEX IF EXISTS usage_events_provider_id_idx;
        DROP INDEX IF EXISTS usage_events_model_id_idx;
        DROP INDEX IF EXISTS usage_events_api_key_id_idx;
        DROP INDEX IF EXISTS usage_events_application_id_idx;
        DROP INDEX IF EXISTS usage_events_user_id_idx;
        DROP INDEX IF EXISTS usage_events_project_id_idx;

        ALTER TABLE usage_events RENAME TO usage_events_unpartitioned;

        CREATE TABLE usage_events (
            id                    UUID          NOT NULL DEFAULT gen_random_uuid(),
            request_id            TEXT          NOT NULL,
            organization_id       UUID          NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
            api_key_id            UUID          REFERENCES api_keys (id) ON DELETE SET NULL,
            application_id        UUID          REFERENCES applications (id) ON DELETE SET NULL,
            project_id            UUID          REFERENCES projects (id) ON DELETE SET NULL,
            user_id               UUID,
            provider_id           UUID          REFERENCES providers (id) ON DELETE SET NULL,
            model_id              TEXT,
            input_tokens          INTEGER       NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
            output_tokens         INTEGER       NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
            total_tokens          INTEGER       NOT NULL DEFAULT 0 CHECK (total_tokens >= 0),
            cached_input_tokens   INTEGER       NOT NULL DEFAULT 0 CHECK (cached_input_tokens >= 0),
            cache_creation_tokens INTEGER       NOT NULL DEFAULT 0 CHECK (cache_creation_tokens >= 0),
            usage_available       BOOLEAN       NOT NULL DEFAULT false,
            estimated_cost        NUMERIC(20, 10),
            currency              TEXT          NOT NULL DEFAULT 'USD',
            latency_ms            INTEGER,
            status                TEXT          NOT NULL,
            error_code            TEXT,
            metadata              JSONB         NOT NULL DEFAULT '{}'::jsonb,
            created_at            TIMESTAMPTZ   NOT NULL DEFAULT now(),
            PRIMARY KEY (id, created_at)
        ) PARTITION BY RANGE (created_at);

        CREATE TABLE IF NOT EXISTS usage_events_default PARTITION OF usage_events DEFAULT;

        FOR m_offset IN -1..3 LOOP
            p_start := (date_trunc('month', now()) + (m_offset || ' months')::interval)::date;
            p_end   := (p_start + interval '1 month')::date;
            p_name  := format('usage_events_%s', to_char(p_start, 'YYYY_MM'));
            EXECUTE format(
                'CREATE TABLE IF NOT EXISTS %I PARTITION OF usage_events FOR VALUES FROM (%L) TO (%L)',
                p_name, p_start::timestamptz, p_end::timestamptz
            );
        END LOOP;

        INSERT INTO usage_events (
            id, request_id, organization_id, api_key_id, application_id, project_id, user_id,
            provider_id, model_id, input_tokens, output_tokens, total_tokens,
            cached_input_tokens, cache_creation_tokens, usage_available, estimated_cost,
            currency, latency_ms, status, error_code, metadata, created_at
        )
        SELECT
            u.id, u.request_id, u.organization_id, u.api_key_id, u.application_id, k.project_id, u.user_id,
            u.provider_id, u.model_id, u.input_tokens, u.output_tokens, u.total_tokens,
            0, 0, u.usage_available, u.estimated_cost,
            u.currency, u.latency_ms, u.status, u.error_code, u.metadata, u.created_at
        FROM usage_events_unpartitioned u
        LEFT JOIN api_keys k ON k.id = u.api_key_id;

        DROP TABLE usage_events_unpartitioned;
    ELSIF kind = 'p' THEN
        ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS project_id UUID REFERENCES projects (id) ON DELETE SET NULL;
        ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS cached_input_tokens INTEGER NOT NULL DEFAULT 0 CHECK (cached_input_tokens >= 0);
        ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS cache_creation_tokens INTEGER NOT NULL DEFAULT 0 CHECK (cache_creation_tokens >= 0);
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS usage_events_request_id_idx ON usage_events (request_id);
CREATE INDEX IF NOT EXISTS usage_events_organization_id_idx ON usage_events (organization_id);
CREATE INDEX IF NOT EXISTS usage_events_created_at_idx ON usage_events (created_at DESC);
CREATE INDEX IF NOT EXISTS usage_events_provider_id_idx ON usage_events (provider_id);
CREATE INDEX IF NOT EXISTS usage_events_model_id_idx ON usage_events (model_id);
CREATE INDEX IF NOT EXISTS usage_events_api_key_id_idx ON usage_events (api_key_id);
CREATE INDEX IF NOT EXISTS usage_events_application_id_idx ON usage_events (application_id);
CREATE INDEX IF NOT EXISTS usage_events_project_id_idx ON usage_events (project_id) WHERE project_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS usage_events_user_id_idx ON usage_events (user_id) WHERE user_id IS NOT NULL;

-- Convert request_audit_logs into a partitioned table if it is still a regular unpartitioned table ('r').
DO $$
DECLARE
    kind "char";
    m_offset integer;
    p_start date;
    p_end date;
    p_name text;
BEGIN
    SELECT c.relkind INTO kind
    FROM pg_class c
    JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE n.nspname = 'public' AND c.relname = 'request_audit_logs';

    IF kind = 'r' THEN
        DROP INDEX IF EXISTS request_audit_logs_request_id_idx;
        DROP INDEX IF EXISTS request_audit_logs_org_id_idx;
        DROP INDEX IF EXISTS request_audit_logs_created_at_idx;

        ALTER TABLE request_audit_logs RENAME TO request_audit_logs_unpartitioned;

        CREATE TABLE request_audit_logs (
            id                  UUID        NOT NULL DEFAULT gen_random_uuid(),
            request_id          TEXT        NOT NULL,
            organization_id     UUID        REFERENCES organizations(id) ON DELETE CASCADE,
            application_id      UUID        REFERENCES applications(id) ON DELETE SET NULL,
            api_key_id          UUID        REFERENCES api_keys(id) ON DELETE SET NULL,
            model               TEXT        NOT NULL,
            upstream_model      TEXT,
            provider_id         TEXT,
            status_code         INT         NOT NULL DEFAULT 200,
            prompt_tokens       INT         NOT NULL DEFAULT 0,
            completion_tokens   INT         NOT NULL DEFAULT 0,
            latency_ms          INT         NOT NULL DEFAULT 0,
            anonymized_prompt   TEXT,
            anonymized_response TEXT,
            created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
            PRIMARY KEY (id, created_at)
        ) PARTITION BY RANGE (created_at);

        CREATE TABLE IF NOT EXISTS request_audit_logs_default PARTITION OF request_audit_logs DEFAULT;

        FOR m_offset IN -1..3 LOOP
            p_start := (date_trunc('month', now()) + (m_offset || ' months')::interval)::date;
            p_end   := (p_start + interval '1 month')::date;
            p_name  := format('request_audit_logs_%s', to_char(p_start, 'YYYY_MM'));
            EXECUTE format(
                'CREATE TABLE IF NOT EXISTS %I PARTITION OF request_audit_logs FOR VALUES FROM (%L) TO (%L)',
                p_name, p_start::timestamptz, p_end::timestamptz
            );
        END LOOP;

        INSERT INTO request_audit_logs (
            id, request_id, organization_id, application_id, api_key_id, model,
            upstream_model, provider_id, status_code, prompt_tokens, completion_tokens,
            latency_ms, anonymized_prompt, anonymized_response, created_at
        )
        SELECT
            id, request_id, organization_id, application_id, api_key_id, model,
            upstream_model, provider_id, status_code, prompt_tokens, completion_tokens,
            latency_ms, anonymized_prompt, anonymized_response, created_at
        FROM request_audit_logs_unpartitioned;

        DROP TABLE request_audit_logs_unpartitioned;
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS request_audit_logs_request_id_idx ON request_audit_logs (request_id);
CREATE INDEX IF NOT EXISTS request_audit_logs_org_id_idx     ON request_audit_logs (organization_id);
CREATE INDEX IF NOT EXISTS request_audit_logs_created_at_idx ON request_audit_logs (created_at DESC);
