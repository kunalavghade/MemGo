package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"
)

type envReader struct {
	errs []error
}

func (e *envReader) err() error {
	return errors.Join(e.errs...)
}

func (e *envReader) text(key string, fallback string) string {
	if raw := os.Getenv(key); raw != "" {
		return raw
	}
	return fallback
}

func (e *envReader) duration(key string, fallback time.Duration) time.Duration {
	return readEnv(e, key, fallback, time.ParseDuration)
}

func (e *envReader) integer(key string, fallback int) int {
	return readEnv(e, key, fallback, strconv.Atoi)
}

func (e *envReader) integer64(key string, fallback int64) int64 {
	return readEnv(e, key, fallback, func(raw string) (int64, error) { return strconv.ParseInt(raw, 10, 64) })
}

func (e *envReader) boolean(key string, fallback bool) bool {
	return readEnv(e, key, fallback, strconv.ParseBool)
}

func readEnv[T any](e *envReader, key string, fallback T, parse func(string) (T, error)) T {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	value, err := parse(raw)
	if err != nil {
		e.errs = append(e.errs, fmt.Errorf("parsing %s: %w", key, err))
		return fallback
	}
	return value
}
