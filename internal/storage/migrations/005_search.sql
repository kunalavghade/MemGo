CREATE EXTENSION IF NOT EXISTS btree_gin;

DO $$
BEGIN
    IF to_regtype('halfvec') IS NULL THEN
        ALTER EXTENSION vector UPDATE;
    END IF;
END
$$;

ALTER TABLE memories
    ADD COLUMN IF NOT EXISTS session_id TEXT,
    ADD COLUMN IF NOT EXISTS feedback_score FLOAT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_accessed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS content_tsv TSVECTOR GENERATED ALWAYS AS (to_tsvector('english', content)) STORED;

DROP INDEX IF EXISTS idx_memories_content_tsv;
CREATE INDEX IF NOT EXISTS idx_memories_tenant_tsv ON memories USING GIN (tenant_id, content_tsv);
CREATE INDEX IF NOT EXISTS idx_memories_session ON memories (tenant_id, session_id, created_at, id) WHERE session_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_memories_expiry ON memories (expires_at) WHERE expires_at IS NOT NULL;

ALTER TABLE memory_embeddings ADD COLUMN IF NOT EXISTS tenant_id UUID;
UPDATE memory_embeddings AS e
SET tenant_id = m.tenant_id
FROM memories AS m
WHERE m.id = e.memory_id AND e.tenant_id IS NULL;
ALTER TABLE memory_embeddings ALTER COLUMN tenant_id SET NOT NULL;

DO $$
DECLARE
    old_index RECORD;
BEGIN
    FOR old_index IN
        SELECT indexname FROM pg_indexes
        WHERE schemaname = current_schema() AND tablename = 'memory_embeddings' AND indexname LIKE 'idx_mem_emb_hnsw_%'
    LOOP
        EXECUTE format('DROP INDEX %I', old_index.indexname);
    END LOOP;
END
$$;
ALTER TABLE memory_embeddings ALTER COLUMN embedding TYPE HALFVEC USING embedding::halfvec;
CREATE INDEX IF NOT EXISTS idx_memory_embeddings_tenant ON memory_embeddings (tenant_id, model_id);

CREATE INDEX IF NOT EXISTS idx_memory_links_reverse ON memory_links (tenant_id, related_memory_id);

CREATE INDEX IF NOT EXISTS idx_task_queues_unfinished_index ON task_queues ((payload->>'tenant_id'))
    WHERE queue_name = 'indexing_queue' AND status IN ('PENDING', 'RUNNING');
CREATE INDEX IF NOT EXISTS idx_task_queues_completed ON task_queues (created_at) WHERE status = 'COMPLETED';
