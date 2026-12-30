package auth_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/kunalavghade/MemGo/internal/auth"
)

func newIssuer(t *testing.T, key *rsa.PrivateKey) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	issuer := httptest.NewServer(mux)
	t.Cleanup(issuer.Close)
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": issuer.URL, "jwks_uri": issuer.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "k", Algorithm: "RS256", Use: "sig"}}})
	})
	return issuer
}

func signToken(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := signer.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	token, err := signed.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestOIDCVerifier(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	issuer := newIssuer(t, key)
	verifier, err := auth.NewOIDCVerifier(context.Background(), auth.OIDCConfig{
		Issuer: issuer.URL, Audience: "memgo", TenantClaim: "tenant_id", RoleClaim: "role", AgentClaim: "agent_id", NamespaceClaim: "namespace",
	})
	if err != nil {
		t.Fatal(err)
	}
	claims := func(changes map[string]any) map[string]any {
		merged := map[string]any{"iss": issuer.URL, "aud": "memgo", "exp": time.Now().Add(time.Hour).Unix(), "tenant_id": "t-1"}
		for name, value := range changes {
			merged[name] = value
		}
		return merged
	}

	got, err := verifier.Verify(context.Background(), signToken(t, key, claims(map[string]any{"role": "writer", "namespace": "team-a"})))
	if err != nil || got != (auth.Principal{TenantID: "t-1", Namespace: "team-a", Role: auth.RoleWriter}) {
		t.Fatalf("got %+v err=%v", got, err)
	}
	if got, err := verifier.Verify(context.Background(), signToken(t, key, claims(nil))); err != nil || got.Role != auth.RoleReader {
		t.Fatalf("a token without a role should only read, got %+v err=%v", got, err)
	}

	for name, token := range map[string]string{
		"expired":        signToken(t, key, claims(map[string]any{"exp": time.Now().Add(-time.Hour).Unix()})),
		"wrong audience": signToken(t, key, claims(map[string]any{"aud": "other"})),
		"wrong issuer":   signToken(t, key, claims(map[string]any{"iss": "https://evil.example"})),
		"wrong key":      signToken(t, otherKey, claims(nil)),
		"no tenant":      signToken(t, key, claims(map[string]any{"tenant_id": ""})),
		"unknown role":   signToken(t, key, claims(map[string]any{"role": "root"})),
		"bad namespace":  signToken(t, key, claims(map[string]any{"namespace": 7})),
		"garbage":        "a.b.c",
	} {
		if _, err := verifier.Verify(context.Background(), token); err == nil {
			t.Errorf("%s token should be rejected", name)
		}
	}
}
