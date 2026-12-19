CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS memories (
    id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL,
    agent_id UUID,
    namespace TEXT,
    memory_type TEXT NOT NULL,
    content TEXT NOT NULL,
    importance FLOAT,
    confidence FLOAT,
    metadata JSONB,
    version BIGINT NOT NULL DEFAULT 1,
    last_event_id BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_memories_tenant_type ON memories (tenant_id, memory_type);
CREATE INDEX IF NOT EXISTS idx_memories_content_tsv ON memories USING GIN (to_tsvector('english', content));

CREATE TABLE IF NOT EXISTS memory_embeddings (
    memory_id UUID NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    model_id TEXT NOT NULL,
    dimensions INT NOT NULL,
    metric TEXT NOT NULL,
    embedding VECTOR,
    version BIGINT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (memory_id, model_id)
);

CREATE TABLE IF NOT EXISTS history_events (
    event_id BIGSERIAL PRIMARY KEY,
    memory_id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    event_type TEXT NOT NULL,
    version BIGINT NOT NULL,
    payload JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_history_events_tenant_event ON history_events (tenant_id, event_id);
CREATE INDEX IF NOT EXISTS idx_history_events_memory_version ON history_events (memory_id, version);

CREATE TABLE IF NOT EXISTS task_queues (
    task_id UUID PRIMARY KEY,
    queue_name TEXT NOT NULL,
    status TEXT NOT NULL,
    payload JSONB NOT NULL,
    retry_count INT NOT NULL DEFAULT 0,
    available_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_task_queues_poll ON task_queues (queue_name, status, available_at);

CREATE TABLE IF NOT EXISTS memory_versions (
    id UUID PRIMARY KEY,
    memory_id UUID NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    version BIGINT NOT NULL,
    old_content TEXT,
    new_content TEXT,
    reason TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS memory_links (
    tenant_id UUID NOT NULL,
    memory_id UUID NOT NULL,
    related_memory_id UUID NOT NULL,
    relation_type TEXT NOT NULL,
    PRIMARY KEY (tenant_id, memory_id, related_memory_id, relation_type)
);

CREATE TABLE IF NOT EXISTS storage_profiles (
    name TEXT PRIMARY KEY,
    config JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS projection_checkpoints (
    profile_name TEXT NOT NULL,
    tenant_id UUID NOT NULL,
    last_event_id BIGINT NOT NULL DEFAULT 0,
    status TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (profile_name, tenant_id)
);
