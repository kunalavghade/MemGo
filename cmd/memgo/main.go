package main

import (
	"log/slog"
	"os"
)

const version = "0.3.0"

type command func(args []string, logger *slog.Logger) error

var commands = map[string]command{
	"start":    runStart,
	"backfill": runBackfill,
	"repair":   runRepair,
	"mcp":      runMCP,
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(os.Args[1:], logger); err != nil {
		logger.Error("memgo exited with error", "error", err)
		os.Exit(1)
	}
}

func run(args []string, logger *slog.Logger) error {
	if len(args) == 0 {
		return runStart(nil, logger)
	}
	if selected, ok := commands[args[0]]; ok {
		return selected(args[1:], logger)
	}
	return runStart(args, logger)
}
