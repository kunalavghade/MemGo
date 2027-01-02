package frontend

import (
	"maps"
	"time"

	"github.com/kunalavghade/MemGo/internal/reldate"
)

const (
	metadataOccurredAt     = "occurred_at"
	conversationDateLayout = "2 January 2006"
)

func withRealDates(content string, occurredAt *time.Time) string {
	if occurredAt == nil {
		return content
	}
	return reldate.Annotate(content, *occurredAt)
}

func withOccurredAt(metadata map[string]any, occurredAt *time.Time) map[string]any {
	if occurredAt == nil {
		return metadata
	}
	dated := make(map[string]any, len(metadata)+1)
	maps.Copy(dated, metadata)
	dated[metadataOccurredAt] = occurredAt.Format(time.RFC3339)
	return dated
}

func datedConversation(text string, occurredAt *time.Time) string {
	if occurredAt == nil {
		return text
	}
	return "Conversation date: " + occurredAt.Format(conversationDateLayout) + "\n\n" + withRealDates(text, occurredAt)
}
