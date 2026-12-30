CREATE INDEX IF NOT EXISTS idx_task_queues_open ON task_queues (queue_name, status) WHERE status <> 'COMPLETED';
