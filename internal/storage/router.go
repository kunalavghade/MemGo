package storage

import (
	"fmt"

	"github.com/kunalavghade/MemGo/internal/models"
)

type BackendConfig struct {
	Provider       string         `json:"provider"`
	URL            string         `json:"url,omitempty"`
	EmbeddingModel string         `json:"embedding_model,omitempty"`
	Dimensions     int            `json:"dimensions,omitempty"`
	Metric         DistanceMetric `json:"metric,omitempty"`
	Options        map[string]any `json:"options,omitempty"`
}

type Profile struct {
	Name      string        `json:"name"`
	Vector    BackendConfig `json:"vector"`
	Lexical   BackendConfig `json:"lexical"`
	Graph     BackendConfig `json:"graph"`
	Isolation IsolationMode `json:"isolation"`
}

func (p Profile) WithVectorDefaults(modelID string, dimensions int) Profile {
	if p.Vector.EmbeddingModel == "" {
		p.Vector.EmbeddingModel = modelID
	}
	if p.Vector.Dimensions <= 0 {
		p.Vector.Dimensions = dimensions
	}
	return p
}

func (p Profile) IndexSpec(tenantID string) IndexSpec {
	metric := p.Vector.Metric
	if metric == "" {
		metric = MetricCosine
	}
	return IndexSpec{
		Profile:    p.Name,
		TenantID:   tenantID,
		ModelID:    p.Vector.EmbeddingModel,
		Dimensions: p.Vector.Dimensions,
		Metric:     metric,
		Isolation:  p.Isolation,
	}
}

type RouteMatch struct {
	TenantID   string            `json:"tenant_id,omitempty"`
	MemoryType models.MemoryType `json:"memory_type,omitempty"`
}

type RouteRule struct {
	Match   RouteMatch `json:"match"`
	Profile string     `json:"profile"`
}

type Router struct {
	defaultProfile string
	profilesByName map[string]Profile
	rules          []RouteRule
}

func NewRouter(defaultProfile string, profiles []Profile, rules []RouteRule) (*Router, error) {
	profilesByName := make(map[string]Profile, len(profiles))
	for _, p := range profiles {
		if p.Name == "" {
			return nil, fmt.Errorf("profile name is required: %w", models.ErrInvalidInput)
		}
		profilesByName[p.Name] = p
	}
	if _, ok := profilesByName[defaultProfile]; !ok {
		return nil, fmt.Errorf("default profile %q not found: %w", defaultProfile, models.ErrInvalidInput)
	}
	for _, r := range rules {
		if _, ok := profilesByName[r.Profile]; !ok {
			return nil, fmt.Errorf("rule profile %q not found: %w", r.Profile, models.ErrInvalidInput)
		}
	}
	return &Router{
		defaultProfile: defaultProfile,
		profilesByName: profilesByName,
		rules:          append([]RouteRule(nil), rules...),
	}, nil
}

func (r *Router) Resolve(tenantID string, memoryType models.MemoryType) Profile {
	for _, rule := range r.rules {
		if rule.Match.TenantID != "" && rule.Match.TenantID != tenantID {
			continue
		}
		if rule.Match.MemoryType != "" && rule.Match.MemoryType != memoryType {
			continue
		}
		return r.profilesByName[rule.Profile]
	}
	return r.profilesByName[r.defaultProfile]
}
