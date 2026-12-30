package llm

import (
	"context"
	"strings"
)

type Purpose string

const (
	PurposeDocument Purpose = "document"
	PurposeQuery    Purpose = "query"
)

type promptPair struct {
	query    string
	document string
}

var promptsByModel = []struct {
	name    string
	prompts promptPair
}{
	{"nomic-embed-text", promptPair{query: "search_query: ", document: "search_document: "}},
	{"mxbai-embed-large", promptPair{query: "Represent this sentence for searching relevant passages: "}},
	{"snowflake-arctic-embed", promptPair{query: "Represent this sentence for searching relevant passages: "}},
	{"qwen3-embedding", promptPair{query: "Instruct: Given a question, retrieve memories that answer it\nQuery: "}},
	{"e5-", promptPair{query: "query: ", document: "passage: "}},
}

type promptedEmbedder struct {
	Embedder
	prompt string
}

func WithPurpose(inner Embedder, purpose Purpose) Embedder {
	prompt := promptFor(inner.ModelID(), purpose)
	if prompt == "" {
		return inner
	}
	return &promptedEmbedder{Embedder: inner, prompt: prompt}
}

func (p *promptedEmbedder) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	prompted := make([]string, len(texts))
	for i, text := range texts {
		prompted[i] = p.prompt + text
	}
	return p.Embedder.EmbedBatch(ctx, prompted)
}

func promptFor(modelID string, purpose Purpose) string {
	name := strings.ToLower(modelID)
	for _, known := range promptsByModel {
		if !strings.Contains(name, known.name) {
			continue
		}
		if purpose == PurposeQuery {
			return known.prompts.query
		}
		return known.prompts.document
	}
	return ""
}
