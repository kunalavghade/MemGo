package models

import (
	"fmt"
	"strconv"
	"strings"
)

var ErrQuotaExceeded = fmt.Errorf("memory quota exceeded: %w", ErrNonRetryable)

type Quotas struct {
	Default  int
	ByTenant map[string]int
}

type Usage struct {
	TenantID    string `json:"tenant_id"`
	Memories    int    `json:"memories"`
	MemoryLimit int    `json:"memory_limit,omitempty"`
}

func ParseQuotas(defaultLimit int, tenantLimits string) (Quotas, error) {
	quotas := Quotas{Default: defaultLimit, ByTenant: make(map[string]int)}
	if defaultLimit < 0 {
		return Quotas{}, fmt.Errorf("default memory quota must not be negative: %w", ErrInvalidInput)
	}
	for _, entry := range strings.Split(tenantLimits, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		tenantID, raw, _ := strings.Cut(entry, ":")
		limit, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || limit < 0 || tenantID == "" {
			return Quotas{}, fmt.Errorf("tenant quota %q must look like tenant:limit: %w", entry, ErrInvalidInput)
		}
		quotas.ByTenant[strings.TrimSpace(tenantID)] = limit
	}
	return quotas, nil
}

func (q Quotas) Limit(tenantID string) int {
	if limit, ok := q.ByTenant[tenantID]; ok {
		return limit
	}
	return q.Default
}

func (c Commit) AddedByTenant() map[string]int {
	added := make(map[string]int, 1)
	for _, change := range c.Changes {
		switch change.Event.EventType {
		case EventMemoryCreated:
			added[change.Memory.TenantID]++
		case EventMemoryDeleted:
			added[change.Memory.TenantID]--
		}
	}
	return added
}
