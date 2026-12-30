package weaviate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

const (
	tokensProperty = "filter_tokens"
	tokenBytes     = 16
)

func filterToken(kind string, key string, value any) (string, error) {
	raw, err := json.Marshal([]any{kind, key, value})
	if err != nil {
		return "", fmt.Errorf("encoding filter %q: %w", key, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:tokenBytes]), nil
}

func filterTokens(fields []storage.Field, metadata map[string]any) ([]string, error) {
	scalars := storage.ScalarMetadata(metadata)
	tokens := make([]string, 0, len(fields)+len(scalars))
	for _, field := range fields {
		token, err := filterToken("field", field.Name, field.Value)
		if err != nil {
			return nil, err
		}
		tokens = append(tokens, token)
	}
	for key, value := range scalars {
		token, err := filterToken("metadata", key, value)
		if err != nil {
			return nil, err
		}
		tokens = append(tokens, token)
	}
	return tokens, nil
}

func recordTokens(record storage.VectorRecord) ([]string, error) {
	fields := append(record.ScopeFields(), storage.Field{Name: storage.FieldMemoryType, Value: string(record.MemoryType)})
	return filterTokens(fields, record.Metadata)
}

func scopeTokens(scope models.SearchScope) ([]string, error) {
	return filterTokens(storage.ScopeFilters(scope), scope.Metadata)
}

func whereClause(tenantID string, tokens []string) string {
	tenant := equalClause("tenant_id", tenantID)
	if len(tokens) == 0 {
		return tenant
	}
	operands := []string{tenant}
	for _, token := range tokens {
		operands = append(operands, equalClause(tokensProperty, token))
	}
	return "{operator:And operands:[" + strings.Join(operands, ",") + "]}"
}

func equalClause(property string, value string) string {
	return fmt.Sprintf(`{path:[%q] operator:Equal valueText:%q}`, property, value)
}
