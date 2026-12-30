package storage

import (
	"reflect"
	"testing"
)

func TestScalarMetadataDropsValuesSomeDatabasesReject(t *testing.T) {
	got := ScalarMetadata(map[string]any{
		"topic": "tea", "pinned": true, "level": 1.5,
		"note": nil, "tags": []any{"a"}, "source": map[string]any{"channel": "chat"},
	})
	want := map[string]any{"topic": "tea", "pinned": true, "level": 1.5}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
