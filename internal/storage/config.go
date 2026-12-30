package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/kunalavghade/MemGo/internal/models"
)

const maxStorageConfigBytes = 4 << 20

type FileConfig struct {
	DefaultProfile string      `json:"default_profile"`
	Profiles       []Profile   `json:"storage_profiles"`
	Rules          []RouteRule `json:"routing_rules"`
}

func LoadRouterFromFile(path string, modelID string, dimensions int) (*Router, []Profile, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, fmt.Errorf("stat storage config %q: %w", path, err)
	}
	if info.Size() > maxStorageConfigBytes {
		return nil, nil, fmt.Errorf("storage config %q exceeds %d bytes: %w", path, maxStorageConfigBytes, models.ErrInvalidInput)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("reading storage config %q: %w", path, err)
	}
	return ParseRouterConfig(raw, modelID, dimensions)
}

func ParseRouterConfig(raw []byte, modelID string, dimensions int) (*Router, []Profile, error) {
	var cfg FileConfig
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, nil, fmt.Errorf("decoding storage config: %w", models.ErrInvalidInput)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, nil, fmt.Errorf("storage config must contain a single JSON object: %w", models.ErrInvalidInput)
	}

	for i, profile := range cfg.Profiles {
		cfg.Profiles[i] = profile.WithVectorDefaults(modelID, dimensions)
	}
	router, err := NewRouter(cfg.DefaultProfile, cfg.Profiles, cfg.Rules)
	if err != nil {
		return nil, nil, err
	}
	return router, cfg.Profiles, nil
}
