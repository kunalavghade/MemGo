package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/kunalavghade/MemGo/pkg/sdk"
)

type fakeMemories struct {
	MemoryClient
	created sdk.CreateRequest
}

func (f *fakeMemories) Create(_ context.Context, req sdk.CreateRequest) (sdk.CreateResponse, error) {
	f.created = req
	return sdk.CreateResponse{Memory: sdk.Memory{ID: "m-1", Content: req.Content, MemoryType: req.MemoryType}}, nil
}

func (f *fakeMemories) Delete(context.Context, string) (sdk.DeleteResponse, error) {
	return sdk.DeleteResponse{}, sdk.ErrNotFound
}

func exchange(t *testing.T, memories MemoryClient, messages ...string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	server := NewServer(memories, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := server.Serve(context.Background(), strings.NewReader(strings.Join(messages, "\n")), &out); err != nil {
		t.Fatal(err)
	}
	var replies []map[string]any
	decoder := json.NewDecoder(&out)
	for decoder.More() {
		var reply map[string]any
		if err := decoder.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		replies = append(replies, reply)
	}
	return replies
}

func TestServerHandshakeAndToolList(t *testing.T) {
	replies := exchange(t, &fakeMemories{},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	)
	if len(replies) != 2 {
		t.Fatalf("got %d replies want 2, notifications must not be answered", len(replies))
	}
	if got := replies[0]["result"].(map[string]any)["protocolVersion"]; got != "2024-11-05" {
		t.Fatalf("got protocol %v", got)
	}
	if got := len(replies[1]["result"].(map[string]any)["tools"].([]any)); got != 6 {
		t.Fatalf("got %d tools want 6", got)
	}
}

func TestServerSavesMemory(t *testing.T) {
	memories := &fakeMemories{}
	replies := exchange(t, memories,
		`{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"save_memory","arguments":{"content":"likes tea","session_id":"s-1"}}}`)
	if memories.created.Content != "likes tea" || memories.created.SessionID != "s-1" || memories.created.MemoryType != sdk.MemoryTypeSemantic {
		t.Fatalf("unexpected create request %+v", memories.created)
	}
	if replies[0]["result"].(map[string]any)["isError"] != false {
		t.Fatalf("unexpected reply %v", replies[0])
	}
}

func TestServerReportsFailures(t *testing.T) {
	replies := exchange(t, &fakeMemories{},
		`not json`,
		`{"jsonrpc":"2.0","id":1,"method":"nope"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"save_memory","arguments":{"content":" "}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"forget_memory","arguments":{"memory_id":"x"}}}`,
	)
	if code := replies[0]["error"].(map[string]any)["code"]; code != float64(codeParseError) {
		t.Fatalf("got code %v", code)
	}
	if code := replies[1]["error"].(map[string]any)["code"]; code != float64(codeMethodNotFound) {
		t.Fatalf("got code %v", code)
	}
	for _, reply := range replies[2:] {
		if reply["result"].(map[string]any)["isError"] != true {
			t.Fatalf("tool failure should be flagged, got %v", reply)
		}
	}
}
