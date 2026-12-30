package frontend

import (
	"context"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/kunalavghade/MemGo/internal/auth"
	"github.com/kunalavghade/MemGo/internal/telemetry"
)

const (
	apiPrefix         = "/v1/"
	headerTraceparent = "Traceparent"
)

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (s *Server) withRequestContext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		requestID := r.Header.Get(headerRequestID)
		if requestID == "" {
			requestID = newID()
		}
		w.Header().Set(headerRequestID, requestID)

		ctx, cancel := context.WithTimeout(r.Context(), s.deps.RequestTimeout)
		defer cancel()
		ctx, span := telemetry.Start(telemetry.Continue(ctx, r.Header.Get(headerTraceparent)), r.Method,
			attribute.String("http.request.method", r.Method), attribute.String("memgo.request_id", requestID))
		defer span.End()
		if traceparent := telemetry.Traceparent(ctx); traceparent != "" {
			w.Header().Set(headerTraceparent, traceparent)
		}

		r = r.WithContext(ctx)
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		label := s.serve(rec, r, next)
		s.metrics.RecordRequest(label, rec.status, time.Since(start))
		span.SetName(label)
		span.SetAttributes(attribute.String("http.route", label), attribute.Int("http.response.status_code", rec.status))
		if rec.status >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, http.StatusText(rec.status))
		}
	})
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request, next http.Handler) string {
	if !strings.HasPrefix(r.URL.Path, apiPrefix) {
		next.ServeHTTP(w, r)
		return routeLabel(r)
	}
	if s.deps.RequireClientCert && (r.TLS == nil || len(r.TLS.VerifiedChains) == 0) {
		writeError(w, http.StatusUnauthorized, "a trusted client certificate is required")
		return "unauthorized"
	}
	principal, err := s.deps.Auth.Authenticate(r.Context(), credential(r))
	if err != nil {
		s.deps.Logger.Debug("authentication failed", "request_id", w.Header().Get(headerRequestID), "error", err)
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return "unauthorized"
	}
	tenantID := r.Header.Get(headerTenantID)
	if tenantID == "" {
		tenantID = principal.TenantID
		r.Header.Set(headerTenantID, tenantID)
	}
	if !principal.OwnsTenant(tenantID) {
		writeError(w, http.StatusForbidden, "tenant mismatch")
		return "forbidden"
	}
	if !s.limiter.Allow(tenantID) {
		writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
		return "rate_limited"
	}
	r = r.WithContext(auth.WithPrincipal(r.Context(), principal))
	next.ServeHTTP(w, r)
	return routeLabel(r)
}

func routeLabel(r *http.Request) string {
	if r.Pattern == "" {
		return "unmatched"
	}
	return r.Pattern
}

func (s *Server) requireRole(role auth.Role, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !auth.FromContext(r.Context()).Can(role) {
			writeError(w, http.StatusForbidden, "this credential is not allowed to do that")
			return
		}
		next(w, r)
	}
}

func credential(r *http.Request) string {
	if key := strings.TrimSpace(r.Header.Get(headerAPIKey)); key != "" {
		return key
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return strings.TrimSpace(token)
}
