package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/kunalavghade/MemGo/internal/auth"
	"github.com/kunalavghade/MemGo/internal/config"
	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/grpcapi"
	"github.com/kunalavghade/MemGo/internal/redact"
	"github.com/kunalavghade/MemGo/internal/tlsconfig"
)

const readHeaderTimeout = 5 * time.Second

func (s *service) startAPI(ctx context.Context, group *errgroup.Group) (func(), error) {
	serverTLS, err := tlsconfig.Load(tlsconfig.Files{Cert: s.cfg.TLSCertFile, Key: s.cfg.TLSKeyFile, ClientCA: s.cfg.TLSClientCAFile})
	if err != nil {
		return nil, err
	}
	api, err := s.newAPI(ctx)
	if err != nil {
		return nil, err
	}
	if s.cfg.GRPCAddr != "" {
		if err := s.startGRPC(ctx, group, api.Handler(), serverTLS); err != nil {
			api.Close()
			return nil, err
		}
	}
	s.logger.Info("memgo listening", "role", s.cfg.Role, "addr", s.cfg.HTTPAddr, "tls", serverTLS != nil, "vector_provider", s.deps.profile.Vector.Provider)
	s.serveHTTP(ctx, group, s.cfg.HTTPAddr, api.Handler(), serverTLS)
	if s.deps.queryEmbedder != nil {
		group.Go(func() error {
			warmEmbedder(ctx, s.deps.queryEmbedder, s.logger)
			return nil
		})
	}
	return api.Close, nil
}

func (s *service) newAPI(ctx context.Context) (*frontend.Server, error) {
	authenticator, err := newAuthenticator(ctx, s.cfg)
	if err != nil {
		return nil, err
	}
	reranker, err := newReranker(s.cfg)
	if err != nil {
		return nil, err
	}
	var masker *redact.Masker
	if s.cfg.MaskPII {
		masker = redact.NewMasker()
	}
	return frontend.NewServer(frontend.Dependencies{
		Metadata:          s.deps.metadata,
		Vector:            s.deps.vector,
		VectorPool:        s.routing.pool,
		Lexical:           s.deps.lexical,
		Graph:             s.deps.graph,
		Embedder:          s.deps.queryEmbedder,
		Reranker:          reranker,
		History:           s.history,
		Matching:          s.matching,
		Checkpoints:       s.deps.checkpoints,
		Router:            s.routing.router,
		Metrics:           s.metrics,
		Masker:            masker,
		Ready:             s.deps.ping,
		Auth:              authenticator,
		RequireClientCert: s.cfg.TLSClientCAFile != "",
		RateLimitRPS:      s.cfg.RateLimitRPS,
		StoreTimeout:      s.cfg.StoreTimeout,
		EmbedTimeout:      s.cfg.QueryEmbedTimeout,
		RequestTimeout:    s.cfg.RequestTimeout,
		MaxBodyBytes:      s.cfg.MaxBodyBytes,
		Logger:            s.logger,
	}), nil
}

func newAuthenticator(ctx context.Context, cfg config.Config) (*auth.Authenticator, error) {
	if cfg.OIDCIssuer == "" {
		return auth.New(cfg.APIKey, cfg.TenantAPIKeys, nil)
	}
	verifier, err := auth.NewOIDCVerifier(ctx, auth.OIDCConfig{
		Issuer:         cfg.OIDCIssuer,
		Audience:       cfg.OIDCAudience,
		TenantClaim:    cfg.OIDCTenantClaim,
		RoleClaim:      cfg.OIDCRoleClaim,
		AgentClaim:     cfg.OIDCAgentClaim,
		NamespaceClaim: cfg.OIDCNamespaceClaim,
	})
	if err != nil {
		return nil, err
	}
	return auth.New(cfg.APIKey, cfg.TenantAPIKeys, verifier)
}

func newReranker(cfg config.Config) (frontend.Reranker, error) {
	if cfg.RerankURL == "" {
		return nil, nil
	}
	reranker, err := frontend.NewHTTPReranker(frontend.HTTPRerankerConfig{
		BaseURL: cfg.RerankURL,
		Model:   cfg.RerankModel,
		APIKey:  cfg.RerankAPIKey,
		Timeout: cfg.StoreTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("initializing reranker: %w", err)
	}
	return reranker, nil
}

func (s *service) startMetrics(ctx context.Context, group *errgroup.Group) {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", s.metrics.Handler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	s.logger.Info("memgo metrics listening", "addr", s.cfg.MetricsAddr)
	s.serveHTTP(ctx, group, s.cfg.MetricsAddr, mux, nil)
}

func (s *service) serveHTTP(ctx context.Context, group *errgroup.Group, addr string, handler http.Handler, serverTLS *tls.Config) {
	server := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: readHeaderTimeout, TLSConfig: serverTLS}
	group.Go(func() error {
		serve := server.ListenAndServe
		if serverTLS != nil {
			serve = func() error { return server.ListenAndServeTLS("", "") }
		}
		if err := serve(); !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("http server on %s failed: %w", addr, err)
		}
		return nil
	})
	group.Go(func() error {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			s.logger.Error("http shutdown failed", "addr", addr, "error", err)
		}
		return nil
	})
}

func (s *service) startGRPC(ctx context.Context, group *errgroup.Group, handler http.Handler, serverTLS *tls.Config) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", s.cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("listening grpc on %s: %w", s.cfg.GRPCAddr, err)
	}
	var options []grpc.ServerOption
	if serverTLS != nil {
		options = append(options, grpc.Creds(credentials.NewTLS(serverTLS)))
	}
	server := grpcapi.NewGRPCServer(handler, s.cfg.RequestTimeout, options...)
	group.Go(func() error {
		s.logger.Info("memgo grpc listening", "role", s.cfg.Role, "addr", s.cfg.GRPCAddr)
		if err := server.Serve(listener); err != nil {
			return fmt.Errorf("grpc server failed: %w", err)
		}
		return nil
	})
	group.Go(func() error {
		<-ctx.Done()
		server.GracefulStop()
		return nil
	})
	return nil
}
