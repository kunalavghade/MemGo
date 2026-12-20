package frontend

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAuthenticatorTenantIsolation(t *testing.T) {
	auth := NewAuthenticator("admin-key", "tenant-a:key-a,tenant-b:key-b")

	cases := []struct {
		name     string
		path     string
		tenant   string
		header   string
		value    string
		wantCode int
	}{
		{name: "healthz stays open", path: "/healthz", wantCode: http.StatusOK},
		{name: "missing key", path: "/v1/memories", tenant: "tenant-a", wantCode: http.StatusUnauthorized},
		{name: "wrong key", path: "/v1/memories", tenant: "tenant-a", header: "X-API-Key", value: "bad", wantCode: http.StatusUnauthorized},
		{name: "global key allows any tenant", path: "/v1/memories", tenant: "tenant-z", header: "Authorization", value: "Bearer admin-key", wantCode: http.StatusOK},
		{name: "tenant key matches tenant", path: "/v1/memories", tenant: "tenant-a", header: "X-API-Key", value: "key-a", wantCode: http.StatusOK},
		{name: "tenant key blocks spoofed tenant", path: "/v1/memories", tenant: "tenant-b", header: "X-API-Key", value: "key-a", wantCode: http.StatusForbidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			if tc.tenant != "" {
				req.Header.Set("X-Tenant-ID", tc.tenant)
			}
			if tc.header != "" {
				req.Header.Set(tc.header, tc.value)
			}
			if got := auth.Check(req); got != tc.wantCode {
				t.Fatalf("got status %d want %d", got, tc.wantCode)
			}
		})
	}
}
