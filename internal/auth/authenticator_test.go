package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kunalavghade/MemGo/internal/auth"
)

func TestAuthenticateAPIKeys(t *testing.T) {
	authenticator, err := auth.New("admin-key", "a:key-a, b:key-b:reader ,c:with:colon,d:key-d:writer", nil)
	if err != nil {
		t.Fatal(err)
	}
	for credential, want := range map[string]auth.Principal{
		"admin-key":  {Role: auth.RoleAdmin},
		"key-a":      {TenantID: "a", Role: auth.RoleAdmin},
		"key-b":      {TenantID: "b", Role: auth.RoleReader},
		"with:colon": {TenantID: "c", Role: auth.RoleAdmin},
		"key-d":      {TenantID: "d", Role: auth.RoleWriter},
	} {
		if got, err := authenticator.Authenticate(context.Background(), credential); err != nil || got != want {
			t.Errorf("%s: got %+v err=%v want %+v", credential, got, err, want)
		}
	}
	for _, credential := range []string{"", "wrong", "key-b:reader"} {
		if _, err := authenticator.Authenticate(context.Background(), credential); !errors.Is(err, auth.ErrUnauthenticated) {
			t.Errorf("%q: got %v want ErrUnauthenticated", credential, err)
		}
	}
}

func TestAuthenticateWithoutKeysAllowsEverything(t *testing.T) {
	authenticator, err := auth.New("", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := authenticator.Authenticate(context.Background(), ""); err != nil || !got.Can(auth.RoleAdmin) {
		t.Fatalf("got %+v err=%v", got, err)
	}
}

func TestNewRejectsMalformedTenantKeys(t *testing.T) {
	for _, raw := range []string{"no-separator", ":key", "tenant:"} {
		if _, err := auth.New("", raw, nil); err == nil {
			t.Errorf("%q should be rejected instead of silently disabling auth", raw)
		}
	}
}
