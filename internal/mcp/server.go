package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
)

const (
	latestProtocolVersion = "2025-06-18"
	maxMessageBytes       = 4 << 20

	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

var supportedProtocolVersions = []string{latestProtocolVersion, "2025-03-26", "2024-11-05"}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type Server struct {
	tools   []tool
	version string
	logger  *slog.Logger
}

func NewServer(memories MemoryClient, version string, logger *slog.Logger) *Server {
	return &Server{tools: memoryTools(memories), version: version, logger: logger}
}

func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 0, 64<<10), maxMessageBytes)
	encoder := json.NewEncoder(out)
	for lines.Scan() {
		if ctx.Err() != nil {
			return nil
		}
		if len(lines.Bytes()) == 0 {
			continue
		}
		reply, ok := s.handle(ctx, lines.Bytes())
		if !ok {
			continue
		}
		if err := encoder.Encode(reply); err != nil {
			return fmt.Errorf("writing mcp response: %w", err)
		}
	}
	if err := lines.Err(); err != nil {
		return fmt.Errorf("reading mcp request: %w", err)
	}
	return nil
}

func (s *Server) handle(ctx context.Context, line []byte) (response, bool) {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		return failure(nil, codeParseError, "message is not valid JSON"), true
	}
	if len(req.ID) == 0 {
		return response{}, false
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return failure(req.ID, codeInvalidRequest, "message is not a JSON-RPC 2.0 request"), true
	}
	switch req.Method {
	case "initialize":
		return success(req.ID, s.initialize(req.Params)), true
	case "ping":
		return success(req.ID, struct{}{}), true
	case "tools/list":
		return success(req.ID, map[string]any{"tools": s.tools}), true
	case "tools/call":
		return s.callTool(ctx, req), true
	default:
		return failure(req.ID, codeMethodNotFound, "unknown method "+req.Method), true
	}
}

func (s *Server) initialize(params json.RawMessage) map[string]any {
	var requested struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	version := latestProtocolVersion
	if err := json.Unmarshal(params, &requested); err == nil && slices.Contains(supportedProtocolVersions, requested.ProtocolVersion) {
		version = requested.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": struct{}{}},
		"serverInfo":      map[string]string{"name": "memgo", "version": s.version},
		"instructions":    "Long-term memory. Search before answering questions about the user or earlier work, and save durable facts as you learn them.",
	}
}

func (s *Server) callTool(ctx context.Context, req request) response {
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &call); err != nil {
		return failure(req.ID, codeInvalidParams, "tool call parameters are invalid")
	}
	at := slices.IndexFunc(s.tools, func(t tool) bool { return t.Name == call.Name })
	if at < 0 {
		return failure(req.ID, codeInvalidParams, "unknown tool "+call.Name)
	}
	if len(call.Arguments) == 0 {
		call.Arguments = json.RawMessage(`{}`)
	}
	output, err := s.tools[at].run(ctx, call.Arguments)
	if errors.Is(err, errInvalidArguments) {
		return success(req.ID, toolResult(err.Error(), true))
	}
	if err != nil {
		s.logger.Error("mcp tool failed", "tool", call.Name, "error", err)
		return success(req.ID, toolResult(err.Error(), true))
	}
	text, err := json.Marshal(output)
	if err != nil {
		return success(req.ID, toolResult("encoding tool result: "+err.Error(), true))
	}
	return success(req.ID, toolResult(string(text), false))
}

func toolResult(text string, isError bool) map[string]any {
	return map[string]any{
		"content": []map[string]string{{"type": "text", "text": text}},
		"isError": isError,
	}
}

func success(id json.RawMessage, result any) response {
	return response{JSONRPC: "2.0", ID: id, Result: result}
}

func failure(id json.RawMessage, code int, message string) response {
	if id == nil {
		id = json.RawMessage("null")
	}
	return response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}}
}
