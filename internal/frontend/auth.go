package frontend

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

type Authenticator struct {
	globalKey    string
	keysByTenant map[string]string
}

func NewAuthenticator(globalKey string, rawTenantKeys string) *Authenticator {
	keysByTenant := make(map[string]string)
	for _, pair := range strings.Split(rawTenantKeys, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		tenant, key, ok := strings.Cut(pair, ":")
		if !ok {
			continue
		}
		tenant = strings.TrimSpace(tenant)
		key = strings.TrimSpace(key)
		if tenant != "" && key != "" {
			keysByTenant[tenant] = key
		}
	}
	return &Authenticator{
		globalKey:    strings.TrimSpace(globalKey),
		keysByTenant: keysByTenant,
	}
}

func (a *Authenticator) Enabled() bool {
	return a != nil && (a.globalKey != "" || len(a.keysByTenant) > 0)
}

func (a *Authenticator) Check(r *http.Request) int {
	if !a.Enabled() || !strings.HasPrefix(r.URL.Path, "/v1/") {
		return http.StatusOK
	}
	provided := extractAPIKey(r)
	if provided == "" {
		return http.StatusUnauthorized
	}
	if a.globalKey != "" && constantEqual(provided, a.globalKey) {
		return http.StatusOK
	}
	if len(a.keysByTenant) == 0 {
		return http.StatusUnauthorized
	}

	requestedTenant := strings.TrimSpace(r.Header.Get(headerTenantID))
	matchedTenant := ""
	for tenant, key := range a.keysByTenant {
		if constantEqual(provided, key) {
			matchedTenant = tenant
			break
		}
	}
	if matchedTenant == "" {
		return http.StatusUnauthorized
	}
	if requestedTenant != "" && requestedTenant != matchedTenant {
		return http.StatusForbidden
	}
	return http.StatusOK
}

func extractAPIKey(r *http.Request) string {
	if key := strings.TrimSpace(r.Header.Get(headerAPIKey)); key != "" {
		return key
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	return ""
}

func constantEqual(a string, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
