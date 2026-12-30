package tlsconfig

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
)

type Files struct {
	Cert     string
	Key      string
	ClientCA string
}

type certificateLoader struct {
	files Files

	mu         sync.Mutex
	modifiedAt time.Time
	current    *tls.Certificate
}

func Load(files Files) (*tls.Config, error) {
	if files.Cert == "" {
		return nil, nil
	}
	loader := &certificateLoader{files: files}
	if err := loader.reload(); err != nil {
		return nil, err
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: loader.certificate}
	if files.ClientCA == "" {
		return config, nil
	}
	pem, err := os.ReadFile(files.ClientCA)
	if err != nil {
		return nil, fmt.Errorf("reading client ca: %w", err)
	}
	config.ClientCAs = x509.NewCertPool()
	if !config.ClientCAs.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("client ca %s has no usable certificates", files.ClientCA)
	}
	config.ClientAuth = tls.VerifyClientCertIfGiven
	return config, nil
}

func (l *certificateLoader) certificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.reload(); err != nil {
		slog.Warn("keeping the previous tls certificate", "error", err)
	}
	return l.current, nil
}

func (l *certificateLoader) reload() error {
	info, err := os.Stat(l.files.Cert)
	if err != nil {
		return fmt.Errorf("checking tls certificate: %w", err)
	}
	if l.current != nil && info.ModTime().Equal(l.modifiedAt) {
		return nil
	}
	pair, err := tls.LoadX509KeyPair(l.files.Cert, l.files.Key)
	if err != nil {
		return fmt.Errorf("loading tls certificate: %w", err)
	}
	l.current, l.modifiedAt = &pair, info.ModTime()
	return nil
}
