package storage

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/kunalavghade/MemGo/internal/models"
)

type VectorFactory func(ctx context.Context, cfg map[string]any) (VectorStore, error)
type LexicalFactory func(ctx context.Context, cfg map[string]any) (LexicalStore, error)
type GraphFactory func(ctx context.Context, cfg map[string]any) (GraphStore, error)

type Registry struct {
	mu             sync.RWMutex
	vectorDrivers  map[string]VectorFactory
	lexicalDrivers map[string]LexicalFactory
	graphDrivers   map[string]GraphFactory
}

func NewRegistry() *Registry {
	return &Registry{
		vectorDrivers:  make(map[string]VectorFactory),
		lexicalDrivers: make(map[string]LexicalFactory),
		graphDrivers:   make(map[string]GraphFactory),
	}
}

var defaultRegistry = NewRegistry()

func DefaultRegistry() *Registry {
	return defaultRegistry
}

func RegisterVectorDriver(name string, factory VectorFactory) {
	defaultRegistry.RegisterVector(name, factory)
}

func RegisterLexicalDriver(name string, factory LexicalFactory) {
	defaultRegistry.RegisterLexical(name, factory)
}

func RegisterGraphDriver(name string, factory GraphFactory) {
	defaultRegistry.RegisterGraph(name, factory)
}

func (r *Registry) RegisterVector(name string, factory VectorFactory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.vectorDrivers[name] = factory
}

func (r *Registry) RegisterLexical(name string, factory LexicalFactory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lexicalDrivers[name] = factory
}

func (r *Registry) RegisterGraph(name string, factory GraphFactory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.graphDrivers[name] = factory
}

func (r *Registry) OpenVector(ctx context.Context, name string, cfg map[string]any) (VectorStore, error) {
	r.mu.RLock()
	factory, ok := r.vectorDrivers[name]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("vector driver %q: %w", name, models.ErrUnsupportedDriver)
	}
	return factory(ctx, cfg)
}

func (r *Registry) OpenLexical(ctx context.Context, name string, cfg map[string]any) (LexicalStore, error) {
	r.mu.RLock()
	factory, ok := r.lexicalDrivers[name]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("lexical driver %q: %w", name, models.ErrUnsupportedDriver)
	}
	return factory(ctx, cfg)
}

func (r *Registry) OpenGraph(ctx context.Context, name string, cfg map[string]any) (GraphStore, error) {
	r.mu.RLock()
	factory, ok := r.graphDrivers[name]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("graph driver %q: %w", name, models.ErrUnsupportedDriver)
	}
	return factory(ctx, cfg)
}

func (r *Registry) VectorDrivers() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return sortedKeys(r.vectorDrivers)
}

func (r *Registry) LexicalDrivers() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return sortedKeys(r.lexicalDrivers)
}

func (r *Registry) GraphDrivers() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return sortedKeys(r.graphDrivers)
}

func sortedKeys[V any](items map[string]V) []string {
	keys := make([]string, 0, len(items))
	for k := range items {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
