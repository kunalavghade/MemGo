package models

// MemoryChange is one history event together with the memory row it produces.
type MemoryChange struct {
	Event       HistoryEvent
	Memory      Memory
	IndexTaskID string
}

// Commit groups everything that must become durable together.
type Commit struct {
	Changes []MemoryChange
	Tasks   []Task
	// CompletesTaskID marks the task that produced this commit as done, so a crash right after cannot replay it.
	CompletesTaskID string
}

func (c MemoryChange) WithEventID(eventID int64) MemoryChange {
	c.Event.EventID = eventID
	c.Memory.LastEventID = eventID
	return c
}

// IndexTask returns the projection task for the change, or false when none was requested.
func (c MemoryChange) IndexTask() (Task, bool) {
	if c.IndexTaskID == "" {
		return Task{}, false
	}
	return Task{
		ID:        c.IndexTaskID,
		QueueName: QueueIndexing,
		Payload: map[string]any{
			"tenant_id":   c.Memory.TenantID,
			"memory_id":   c.Memory.ID,
			"memory_type": c.Memory.MemoryType,
			"event_type":  c.Event.EventType,
			"version":     c.Event.Version,
			"event_id":    c.Event.EventID,
		},
	}.WithDefaults(c.Event.CreatedAt), true
}
