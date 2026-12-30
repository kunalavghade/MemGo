package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"

	"github.com/kunalavghade/MemGo/internal/mcp"
	"github.com/kunalavghade/MemGo/pkg/sdk"
)

const defaultServerURL = "http://localhost:8080"

func runMCP(args []string, _ *slog.Logger) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	serverURL := fs.String("url", envOr("MEMGO_URL", defaultServerURL), "MemGo server URL")
	tenantID := fs.String("tenant", os.Getenv("MEMGO_TENANT_ID"), "tenant UUID that owns the memories")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing mcp flags: %w", err)
	}
	if *tenantID == "" {
		return errors.New("mcp requires --tenant or MEMGO_TENANT_ID")
	}
	client, err := sdk.NewClient(sdk.Options{BaseURL: *serverURL, TenantID: *tenantID, APIKey: os.Getenv("MEMGO_API_KEY")})
	if err != nil {
		return fmt.Errorf("connecting mcp to memgo: %w", err)
	}
	defer func() { _ = client.Close() }()

	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	return mcp.NewServer(client, version, logger).Serve(context.Background(), os.Stdin, os.Stdout)
}

func envOr(key string, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
