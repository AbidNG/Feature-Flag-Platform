-- Feature Flag Platform: Initial PostgreSQL Schema
-- Supports multi-project, multi-environment feature flags, targeting rules,
-- prerequisites, version history, audit logs, automated rollback policies/events, and telemetry.

CREATE EXTENSION IF NOT EXISTS "pgcrypto";

CREATE TABLE IF NOT EXISTS projects (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    key TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS environments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    key TEXT NOT NULL,
    name TEXT NOT NULL,
    sdk_key TEXT NOT NULL UNIQUE,
    config_version BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (project_id, key)
);

CREATE INDEX IF NOT EXISTS idx_environments_sdk_key ON environments(sdk_key);

CREATE TABLE IF NOT EXISTS flags (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    key TEXT NOT NULL,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    type TEXT NOT NULL CHECK (type IN ('boolean', 'string', 'number', 'json')),
    owner TEXT NOT NULL DEFAULT 'platform-team',
    tags JSONB NOT NULL DEFAULT '[]'::jsonb,
    variations JSONB NOT NULL DEFAULT '[]'::jsonb,
    default_variation_key TEXT NOT NULL,
    archived BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (project_id, key)
);

CREATE INDEX IF NOT EXISTS idx_flags_project_key ON flags(project_id, key);

CREATE TABLE IF NOT EXISTS flag_configs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    flag_id UUID NOT NULL REFERENCES flags(id) ON DELETE CASCADE,
    environment_id UUID NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    off_variation_key TEXT NOT NULL,
    fallthrough_variation_key TEXT NOT NULL,
    rollout_percentage DOUBLE PRECISION NOT NULL DEFAULT 0 CHECK (rollout_percentage >= 0 AND rollout_percentage <= 100),
    rollout_variation_key TEXT NOT NULL,
    salt TEXT NOT NULL DEFAULT '',
    allowlist JSONB NOT NULL DEFAULT '[]'::jsonb,
    blocklist JSONB NOT NULL DEFAULT '[]'::jsonb,
    prerequisites JSONB NOT NULL DEFAULT '[]'::jsonb,
    targeting_rules JSONB NOT NULL DEFAULT '[]'::jsonb,
    version BIGINT NOT NULL DEFAULT 1,
    updated_by TEXT NOT NULL DEFAULT 'system',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (flag_id, environment_id)
);

CREATE INDEX IF NOT EXISTS idx_flag_configs_env ON flag_configs(environment_id);

CREATE TABLE IF NOT EXISTS flag_versions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    flag_id UUID NOT NULL REFERENCES flags(id) ON DELETE CASCADE,
    environment_id UUID NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    version BIGINT NOT NULL,
    snapshot JSONB NOT NULL,
    change_type TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    changed_by TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_flag_versions_lookup ON flag_versions(flag_id, environment_id, version DESC);

CREATE TABLE IF NOT EXISTS rollback_policies (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    flag_id UUID NOT NULL REFERENCES flags(id) ON DELETE CASCADE,
    environment_id UUID NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    error_rate_threshold DOUBLE PRECISION NOT NULL DEFAULT 0.05 CHECK (error_rate_threshold > 0 AND error_rate_threshold <= 1),
    latency_p95_threshold_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
    window_seconds INT NOT NULL DEFAULT 60 CHECK (window_seconds >= 5),
    min_samples INT NOT NULL DEFAULT 20 CHECK (min_samples >= 1),
    cooldown_seconds INT NOT NULL DEFAULT 300 CHECK (cooldown_seconds >= 0),
    action TEXT NOT NULL DEFAULT 'disable' CHECK (action IN ('disable', 'revert_previous', 'reduce_percentage')),
    reduce_to_percentage DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_consecutive_rollbacks INT NOT NULL DEFAULT 3,
    consecutive_rollbacks INT NOT NULL DEFAULT 0,
    last_rollback_at TIMESTAMPTZ,
    locked_until_ack BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (flag_id, environment_id)
);

CREATE TABLE IF NOT EXISTS rollback_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    environment_id UUID NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    flag_id UUID NOT NULL REFERENCES flags(id) ON DELETE CASCADE,
    flag_key TEXT NOT NULL,
    environment_key TEXT NOT NULL,
    trigger_type TEXT NOT NULL CHECK (trigger_type IN ('auto', 'manual')),
    action_taken TEXT NOT NULL,
    reason TEXT NOT NULL,
    error_rate DOUBLE PRECISION NOT NULL DEFAULT 0,
    threshold DOUBLE PRECISION NOT NULL DEFAULT 0,
    sample_size INT NOT NULL DEFAULT 0,
    p95_latency_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
    previous_config JSONB NOT NULL,
    new_config JSONB NOT NULL,
    triggered_by TEXT NOT NULL,
    acknowledged BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_rollback_events_env ON rollback_events(environment_id, created_at DESC);

CREATE TABLE IF NOT EXISTS audit_logs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id UUID REFERENCES projects(id) ON DELETE SET NULL,
    environment_id UUID REFERENCES environments(id) ON DELETE SET NULL,
    flag_id UUID REFERENCES flags(id) ON DELETE SET NULL,
    flag_key TEXT NOT NULL DEFAULT '',
    environment_key TEXT NOT NULL DEFAULT '',
    actor TEXT NOT NULL,
    actor_type TEXT NOT NULL CHECK (actor_type IN ('user', 'system', 'api_key')),
    action TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    previous_value JSONB,
    current_value JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_audit_logs_created ON audit_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_flag ON audit_logs(flag_key, environment_key, created_at DESC);

CREATE TABLE IF NOT EXISTS telemetry_buckets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id UUID NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    flag_key TEXT NOT NULL,
    window_start TIMESTAMPTZ NOT NULL,
    window_end TIMESTAMPTZ NOT NULL,
    evaluations BIGINT NOT NULL DEFAULT 0,
    errors BIGINT NOT NULL DEFAULT 0,
    total_latency_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
    p95_latency_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_telemetry_buckets_lookup ON telemetry_buckets(environment_id, flag_key, window_end DESC);

CREATE TABLE IF NOT EXISTS users (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('admin', 'editor', 'viewer')),
    password_hash TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
