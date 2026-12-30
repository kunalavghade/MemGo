ALTER TABLE task_queues
    ADD COLUMN IF NOT EXISTS lease_expires_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_task_queues_running ON task_queues (lease_expires_at) WHERE status = 'RUNNING';
