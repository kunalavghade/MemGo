package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

const issuerTimeout = 10 * time.Second

type OIDCConfig struct {
	Issuer         string
	Audience       string
	TenantClaim    string
	RoleClaim      string
	AgentClaim     string
	NamespaceClaim string
}

type OIDCVerifier struct {
	tokens *oidc.IDTokenVerifier
	cfg    OIDCConfig
}

func NewOIDCVerifier(ctx context.Context, cfg OIDCConfig) (*OIDCVerifier, error) {
	if cfg.Issuer == "" || cfg.Audience == "" || cfg.TenantClaim == "" {
		return nil, errors.New("oidc issuer, audience and tenant claim are required")
	}
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, &http.Client{Timeout: issuerTimeout}), cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("discovering oidc issuer %s: %w", cfg.Issuer, err)
	}
	return &OIDCVerifier{tokens: provider.Verifier(&oidc.Config{ClientID: cfg.Audience}), cfg: cfg}, nil
}

func (v *OIDCVerifier) Verify(ctx context.Context, token string) (Principal, error) {
	verified, err := v.tokens.Verify(ctx, token)
	if err != nil {
		return Principal{}, fmt.Errorf("verifying token: %w", err)
	}
	var claims map[string]any
	if err := verified.Claims(&claims); err != nil {
		return Principal{}, fmt.Errorf("reading token claims: %w", err)
	}
	return v.principal(claims)
}

func (v *OIDCVerifier) principal(claims map[string]any) (Principal, error) {
	principal := Principal{Role: RoleReader}
	for name, target := range map[string]*string{
		v.cfg.TenantClaim:    &principal.TenantID,
		v.cfg.AgentClaim:     &principal.AgentID,
		v.cfg.NamespaceClaim: &principal.Namespace,
	} {
		value, exists := claims[name]
		if name == "" || !exists {
			continue
		}
		text, ok := value.(string)
		if !ok || text == "" {
			return Principal{}, fmt.Errorf("claim %q must be a non-empty string", name)
		}
		*target = text
	}
	if principal.TenantID == "" {
		return Principal{}, fmt.Errorf("claim %q is required", v.cfg.TenantClaim)
	}
	if role, exists := claims[v.cfg.RoleClaim]; exists {
		name, _ := role.(string)
		parsed, err := ParseRole(name)
		if err != nil {
			return Principal{}, err
		}
		principal.Role = parsed
	}
	return principal, nil
}
