package main

import (
	"fmt"
	"time"

	"github.com/kunalavghade/MemGo/internal/config"
	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/llm"
	"github.com/kunalavghade/MemGo/internal/worker"
)

const llmTimeout = time.Minute

type llmClients struct {
	documents worker.Embedder
	queries   frontend.QueryEmbedder
	completer worker.LLMCompleter
	close     func()
}

func initLLMClient(cfg config.Config) (llmClients, error) {
	if cfg.EmbeddingURL == "" && cfg.EmbeddingProvider == "" {
		return llmClients{close: func() {}}, nil
	}
	llmCfg := llm.Config{
		Provider:   cfg.EmbeddingProvider,
		BaseURL:    cfg.EmbeddingURL,
		Model:      cfg.EmbeddingModel,
		ChatModel:  cfg.ChatModel,
		Dimensions: cfg.EmbeddingDimensions,
		APIKey:     cfg.EmbeddingAPIKey,
		Timeout:    max(cfg.RequestTimeout, llmTimeout),
	}
	embedder, err := llm.DefaultRegistry().OpenEmbedder(llmCfg)
	if err != nil {
		return llmClients{}, fmt.Errorf("initializing embedding provider %q: %w", cfg.EmbeddingProvider, err)
	}
	queryCfg := llmCfg
	queryCfg.Purpose = llm.PurposeQuery
	queryEmbedder, err := llm.DefaultRegistry().OpenEmbedder(queryCfg)
	if err != nil {
		return llmClients{}, fmt.Errorf("initializing query embedding provider %q: %w", cfg.EmbeddingProvider, err)
	}
	if cfg.EmbeddingCacheSize > 0 {
		embedder = llm.NewCachedEmbedder(embedder, cfg.EmbeddingCacheSize)
		queryEmbedder = llm.NewCachedEmbedder(queryEmbedder, cfg.EmbeddingCacheSize)
	}
	clients := llmClients{
		documents: llm.WithPurpose(embedder, llm.PurposeDocument),
		queries:   llm.WithPurpose(queryEmbedder, llm.PurposeQuery),
		close: func() {
			_ = embedder.Close()
			_ = queryEmbedder.Close()
		},
	}
	chatCfg := llmCfg
	if cfg.ChatURL != "" {
		chatCfg.BaseURL = cfg.ChatURL
	}
	completer, err := llm.OpenCompleter(chatCfg)
	if err != nil {
		return clients, nil
	}
	closeEmbedders := clients.close
	clients.completer = completer
	clients.close = func() {
		closeEmbedders()
		_ = completer.Close()
	}
	return clients, nil
}
