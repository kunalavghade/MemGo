package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadFromEnvDefaults(t *testing.T) {
	t.Setenv("MEMGO_ROLE", "")
	t.Setenv("MEMGO_HTTP_ADDR", "")
	t.Setenv("MEMGO_REQUEST_TIMEOUT", "")
	t.Setenv("MEMGO_STORE_TIMEOUT", "")
	t.Setenv("MEMGO_WORKER_CONCURRENCY", "")

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Role != RoleAll {
		t.Fatalf("got role %q want %q", cfg.Role, RoleAll)
	}
	if cfg.HTTPAddr != ":8080" {
		t.Fatalf("got addr %q want :8080", cfg.HTTPAddr)
	}
	if cfg.WorkerConcurrency != 8 {
		t.Fatalf("got concurrency %d want 8", cfg.WorkerConcurrency)
	}
}

func TestConfigValidate(t *testing.T) {
	cases := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{
			name: "valid config",
			cfg: Config{
				Role:              RoleFrontend,
				HTTPAddr:          ":8080",
				RequestTimeout:    5 * time.Second,
				StoreTimeout:      250 * time.Millisecond,
				TaskLease:         time.Minute,
				WorkerConcurrency: 4,
				MaxBatchSize:      100,
				MaxRetries:        2,
				MaxBodyBytes:      1024,
			},
			wantErr: false,
		},
		{
			name: "task lease too short",
			cfg: Config{
				Role:              RoleWorker,
				HTTPAddr:          ":8080",
				RequestTimeout:    5 * time.Second,
				StoreTimeout:      250 * time.Millisecond,
				TaskLease:         time.Second,
				WorkerConcurrency: 4,
				MaxBatchSize:      100,
				MaxBodyBytes:      1024,
			},
			wantErr: true,
		},
		{
			name: "invalid role",
			cfg: Config{
				Role:              "unknown",
				HTTPAddr:          ":8080",
				RequestTimeout:    5 * time.Second,
				StoreTimeout:      250 * time.Millisecond,
				WorkerConcurrency: 4,
				MaxBatchSize:      100,
				MaxBodyBytes:      1024,
			},
			wantErr: true,
		},
		{
			name: "store timeout exceeds request timeout",
			cfg: Config{
				Role:              RoleAll,
				HTTPAddr:          ":8080",
				RequestTimeout:    1 * time.Second,
				StoreTimeout:      2 * time.Second,
				WorkerConcurrency: 4,
				MaxBatchSize:      100,
				MaxBodyBytes:      1024,
			},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestLoadFromEnvReportsEveryBadValue(t *testing.T) {
	bad := map[string]string{
		"MEMGO_TASK_RECHECK_INTERVAL": "soon",
		"MEMGO_MAX_RETRIES":           "many",
		"MEMGO_MASK_PII":              "perhaps",
		"MEMGO_TENANT_MEMORY_QUOTAS":  "tenant-without-limit",
		"MEMGO_OIDC_ISSUER":           "https://issuer.example",
		"MEMGO_TLS_CLIENT_CA_FILE":    "ca.pem",
	}
	for key, value := range bad {
		t.Setenv(key, value)
	}
	_, err := LoadFromEnv()
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"MEMGO_TASK_RECHECK_INTERVAL", "MEMGO_MAX_RETRIES", "MEMGO_MASK_PII", "tenant-without-limit", "MEMGO_OIDC_AUDIENCE", "MEMGO_TLS_CLIENT_CA_FILE"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s: %v", want, err)
		}
	}
}
