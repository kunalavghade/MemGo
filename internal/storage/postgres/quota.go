package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/kunalavghade/MemGo/internal/models"
)

func (s *Store) SetQuotas(quotas models.Quotas) {
	s.quotas = quotas
}

func (s *Store) TenantUsage(ctx context.Context, tenantID string) (models.Usage, error) {
	usage := models.Usage{TenantID: tenantID, MemoryLimit: s.quotas.Limit(tenantID)}
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM memories WHERE tenant_id = $1`, tenantID).Scan(&usage.Memories); err != nil {
		return models.Usage{}, fmt.Errorf("counting memories of tenant %s: %w", tenantID, err)
	}
	return usage, nil
}

func (s *Store) enforceQuotas(ctx context.Context, tx pgx.Tx, commit models.Commit) error {
	for tenantID, added := range commit.AddedByTenant() {
		limit := s.quotas.Limit(tenantID)
		if added <= 0 || limit == 0 {
			continue
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('quota:' || $1, 0))`, tenantID); err != nil {
			return fmt.Errorf("locking quota of tenant %s: %w", tenantID, err)
		}
		var stored int
		err := tx.QueryRow(ctx, `
			SELECT COUNT(*) FROM (SELECT 1 FROM memories WHERE tenant_id = $1 LIMIT $2) AS counted
		`, tenantID, limit).Scan(&stored)
		if err != nil {
			return fmt.Errorf("checking quota of tenant %s: %w", tenantID, err)
		}
		if stored+added > limit {
			return fmt.Errorf("tenant %s may store %d memories: %w", tenantID, limit, models.ErrQuotaExceeded)
		}
	}
	return nil
}
