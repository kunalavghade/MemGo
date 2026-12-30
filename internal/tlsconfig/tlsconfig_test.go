package tlsconfig_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/grpcapi"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/internal/tlsconfig"
)

type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newAuthority(t *testing.T, dir string, name string) (authority, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	raw, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(raw)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+".pem")
	writePEM(t, path, "CERTIFICATE", raw)
	return authority{cert: cert, key: key}, path
}

func (a authority) issue(t *testing.T, dir string, name string, serial int64) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	raw, err := x509.CreateCertificate(rand.Reader, template, a.cert, key.Public(), a.key)
	if err != nil {
		t.Fatal(err)
	}
	encodedKey, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath := filepath.Join(dir, name+".crt"), filepath.Join(dir, name+".key")
	writePEM(t, certPath, "CERTIFICATE", raw)
	writePEM(t, keyPath, "EC PRIVATE KEY", encodedKey)
	return certPath, keyPath
}

func writePEM(t *testing.T, path string, kind string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: raw}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestClientCertificateIsRequiredForTheAPIOnly(t *testing.T) {
	dir := t.TempDir()
	trusted, trustedPath := newAuthority(t, dir, "trusted")
	stranger, _ := newAuthority(t, dir, "stranger")
	serverCert, serverKey := trusted.issue(t, dir, "server", 2)
	config, err := tlsconfig.Load(tlsconfig.Files{Cert: serverCert, Key: serverKey, ClientCA: trustedPath})
	if err != nil {
		t.Fatal(err)
	}
	api := frontend.NewServer(frontend.Dependencies{Metadata: memory.NewStore(), RequireClientCert: true})
	defer api.Close()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", config)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: api.Handler(), ReadHeaderTimeout: time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Close() }()

	grpcServer := grpcapi.NewGRPCServer(api.Handler(), 5*time.Second, grpc.Creds(credentials.NewTLS(config)))
	defer grpcServer.Stop()
	grpcListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = grpcServer.Serve(grpcListener) }()

	client := func(certificates ...tls.Certificate) *http.Client {
		roots := x509.NewCertPool()
		roots.AddCert(trusted.cert)
		return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, Certificates: certificates}, DisableKeepAlives: true}}
	}
	pair := func(issuer authority, name string) tls.Certificate {
		cert, key := issuer.issue(t, dir, name, 3)
		loaded, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			t.Fatal(err)
		}
		return loaded
	}
	httpStatus := func(client *http.Client, path string) int {
		req, err := http.NewRequest(http.MethodGet, "https://"+listener.Addr().String()+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Tenant-ID", "t-1")
		resp, err := client.Do(req)
		if err != nil {
			return 0
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	if got := httpStatus(client(), "/healthz"); got != http.StatusOK {
		t.Errorf("health check without certificate: got %d want 200", got)
	}
	if got := httpStatus(client(), "/v1/memories/m"); got != http.StatusUnauthorized {
		t.Errorf("api without certificate: got %d want 401", got)
	}
	if got := httpStatus(client(pair(trusted, "client")), "/v1/memories/m"); got != http.StatusNotFound {
		t.Errorf("api with trusted certificate: got %d want 404", got)
	}
	if got := httpStatus(client(pair(stranger, "intruder")), "/v1/memories/m"); got == http.StatusNotFound {
		t.Error("api accepted a certificate from an unknown authority")
	}

	roots := x509.NewCertPool()
	roots.AddCert(trusted.cert)
	if got := grpcCode(t, grpcListener.Addr().String(), &tls.Config{RootCAs: roots}); got != codes.Unauthenticated {
		t.Errorf("grpc without certificate: got %s want Unauthenticated", got)
	}
	if got := grpcCode(t, grpcListener.Addr().String(), &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{pair(trusted, "grpc-client")}}); got != codes.NotFound {
		t.Errorf("grpc with trusted certificate: got %s want NotFound", got)
	}
}

func grpcCode(t *testing.T, addr string, config *tls.Config) codes.Code {
	t.Helper()
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(credentials.NewTLS(config)), grpc.WithDefaultCallOptions(grpc.CallContentSubtype("json")))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	return status.Code(conn.Invoke(ctx, "/"+grpcapi.ServiceName+"/GetMemory", &grpcapi.GetMemoryRequest{TenantID: "t-1", ID: "m"}, &grpcapi.Memory{}))
}

func TestRenewedCertificateIsPickedUp(t *testing.T) {
	dir := t.TempDir()
	issuer, _ := newAuthority(t, dir, "ca")
	cert, key := issuer.issue(t, dir, "server", 2)
	config, err := tlsconfig.Load(tlsconfig.Files{Cert: cert, Key: key})
	if err != nil {
		t.Fatal(err)
	}
	issuer.issue(t, dir, "server", 99)
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(cert, later, later); err != nil {
		t.Fatal(err)
	}
	served, err := config.GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := served.Leaf.SerialNumber.Int64(); got != 99 {
		t.Fatalf("got serial %d want 99", got)
	}
}
