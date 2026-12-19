package storage

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	defaultCircuitThreshold = 5
	defaultCircuitCooldown  = 30 * time.Second
)

type Pool struct {
	registry     *Registry
	defaultStore VectorStore
	mu           sync.RWMutex
	storesByName map[string]VectorStore
	owned        []VectorStore
}

func NewPool(registry *Registry, defaultStore VectorStore) *Pool {
	if registry == nil {
		registry = DefaultRegistry()
	}
	return &Pool{
		registry:     registry,
		defaultStore: defaultStore,
		storesByName: make(map[string]VectorStore),
	}
}

func (p *Pool) Register(profileName string, store VectorStore) {
	if profileName == "" || store == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.storesByName[profileName] = store
}

func (p *Pool) OpenProfiles(ctx context.Context, profiles []Profile) error {
	var opened []VectorStore
	for _, profile := range profiles {
		p.mu.RLock()
		_, exists := p.storesByName[profile.Name]
		p.mu.RUnlock()
		if exists {
			continue
		}
		provider := profile.Vector.Provider
		if provider == "" {
			continue
		}
		if p.defaultStore != nil && provider == p.defaultStore.Name() {
			p.Register(profile.Name, p.defaultStore)
			continue
		}

		cfg := make(map[string]any, len(profile.Vector.Options)+1)
		for k, v := range profile.Vector.Options {
			cfg[k] = v
		}
		if profile.Vector.URL != "" {
			cfg["url"] = profile.Vector.URL
		}

		store, err := p.registry.OpenVector(ctx, provider, cfg)
		if err != nil {
			for _, s := range opened {
				_ = s.Close()
			}
			return fmt.Errorf("opening vector store %q for profile %q: %w", provider, profile.Name, err)
		}
		wrapped := NewCircuitVectorStore(store, defaultCircuitThreshold, defaultCircuitCooldown)
		opened = append(opened, wrapped)
		p.mu.Lock()
		p.storesByName[profile.Name] = wrapped
		p.owned = append(p.owned, wrapped)
		p.mu.Unlock()
	}
	return nil
}

func (p *Pool) Vector(profileName string) VectorStore {
	p.mu.RLock()
	store, ok := p.storesByName[profileName]
	p.mu.RUnlock()
	if ok {
		return store
	}
	return p.defaultStore
}

func (p *Pool) Close() error {
	p.mu.Lock()
	owned := p.owned
	p.owned = nil
	p.mu.Unlock()

	var errs []error
	for _, store := range owned {
		if err := store.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
