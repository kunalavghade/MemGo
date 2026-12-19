package main

import (
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestRunBackfillValidation(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("missing tenant", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://localhost/memgo")
		err := run([]string{"backfill", "--profile=local-default"}, logger)
		if err == nil || !strings.Contains(err.Error(), "--tenant") {
			t.Fatalf("got err %v want missing --tenant", err)
		}
	})

	t.Run("missing database url", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "")
		err := run([]string{"backfill", "--tenant=00000000-0000-4000-8000-000000000001", "--profile=local-default"}, logger)
		if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
			t.Fatalf("got err %v want missing DATABASE_URL", err)
		}
	})
}
