package llm

import (
	"context"
	"testing"
)

type recordingEmbedder struct {
	model string
	texts []string
}

func (r *recordingEmbedder) ModelID() string { return r.model }
func (r *recordingEmbedder) Dimensions() int { return 1 }
func (r *recordingEmbedder) Close() error    { return nil }
func (r *recordingEmbedder) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	r.texts = texts
	return make([][]float32, len(texts)), nil
}

func TestWithPurposeAddsModelPrompt(t *testing.T) {
	cases := []struct {
		model   string
		purpose Purpose
		want    string
	}{
		{"nomic-embed-text:latest", PurposeQuery, "search_query: hi"},
		{"nomic-embed-text", PurposeDocument, "search_document: hi"},
		{"intfloat/multilingual-e5-large", PurposeDocument, "passage: hi"},
		{"mxbai-embed-large", PurposeDocument, "hi"},
		{"text-embedding-3-small", PurposeQuery, "hi"},
	}
	for _, tc := range cases {
		t.Run(tc.model+"/"+string(tc.purpose), func(t *testing.T) {
			inner := &recordingEmbedder{model: tc.model}
			if _, err := WithPurpose(inner, tc.purpose).EmbedBatch(context.Background(), []string{"hi"}); err != nil {
				t.Fatal(err)
			}
			if inner.texts[0] != tc.want {
				t.Fatalf("got %q want %q", inner.texts[0], tc.want)
			}
		})
	}
}
