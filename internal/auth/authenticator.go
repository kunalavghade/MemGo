package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
)

var ErrUnauthenticated = errors.New("unauthenticated")

type TokenVerifier interface {
	Verify(ctx context.Context, token string) (Principal, error)
}

type apiKey struct {
	digest    [sha256.Size]byte
	principal Principal
}

type Authenticator struct {
	keys     []apiKey
	verifier TokenVerifier
}

func New(globalKey string, tenantKeys string, verifier TokenVerifier) (*Authenticator, error) {
	a := &Authenticator{verifier: verifier}
	if key := strings.TrimSpace(globalKey); key != "" {
		a.addKey(key, Principal{Role: RoleAdmin})
	}
	for position, entry := range strings.Split(tenantKeys, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		tenantID, key, role := parseTenantKey(entry)
		if tenantID == "" || key == "" {
			return nil, fmt.Errorf("tenant api key %d must look like tenant:key or tenant:key:role", position+1)
		}
		a.addKey(key, Principal{TenantID: tenantID, Role: role})
	}
	return a, nil
}

func parseTenantKey(entry string) (string, string, Role) {
	tenantID, key, _ := strings.Cut(entry, ":")
	role := RoleAdmin
	if at := strings.LastIndexByte(key, ':'); at >= 0 {
		if parsed, err := ParseRole(key[at+1:]); err == nil {
			key, role = key[:at], parsed
		}
	}
	return strings.TrimSpace(tenantID), strings.TrimSpace(key), role
}

func (a *Authenticator) addKey(key string, principal Principal) {
	a.keys = append(a.keys, apiKey{digest: sha256.Sum256([]byte(key)), principal: principal})
}

func (a *Authenticator) Enabled() bool {
	return len(a.keys) > 0 || a.verifier != nil
}

func (a *Authenticator) Authenticate(ctx context.Context, credential string) (Principal, error) {
	if !a.Enabled() {
		return Principal{Role: RoleAdmin}, nil
	}
	if credential == "" {
		return Principal{}, ErrUnauthenticated
	}
	digest := sha256.Sum256([]byte(credential))
	for _, key := range a.keys {
		if subtle.ConstantTimeCompare(digest[:], key.digest[:]) == 1 {
			return key.principal, nil
		}
	}
	if a.verifier == nil {
		return Principal{}, ErrUnauthenticated
	}
	principal, err := a.verifier.Verify(ctx, credential)
	if err != nil {
		return Principal{}, fmt.Errorf("%w: %w", ErrUnauthenticated, err)
	}
	return principal, nil
}
