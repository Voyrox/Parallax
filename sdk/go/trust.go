package parallax

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"os"
	"sync"
)

// WithCAFile uses a PEM trust bundle for this client. Replace the file
// atomically to apply staged or retired roots to new requests.
func WithCAFile(path string) Option {
	return func(c *Client) {
		if path != "" {
			c.trust = &trustFile{path: path}
		}
	}
}

type trustFile struct {
	mu   sync.Mutex
	path string
	pem  []byte
	http *http.Client
}

func (t *trustFile) client(base *http.Client) (*http.Client, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	f, err := os.Open(t.path)
	if err != nil {
		return nil, err
	}
	const maxBundle = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(f, maxBundle+1))
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	if t.http != nil && bytes.Equal(raw, t.pem) {
		return t.http, nil
	}
	roots := x509.NewCertPool()
	if len(raw) > maxBundle || !roots.AppendCertsFromPEM(raw) {
		return nil, errors.New("invalid coordinator CA bundle")
	}
	defaultTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("custom default HTTP transport does not support a Parallax CA file")
	}
	transport := defaultTransport.Clone()
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if transport.TLSClientConfig != nil {
		config = transport.TLSClientConfig.Clone()
		config.MinVersion = max(config.MinVersion, tls.VersionTLS12)
	}
	config.RootCAs = roots
	config.InsecureSkipVerify = false
	transport.TLSClientConfig = config
	next := *base
	next.Transport = transport
	if t.http != nil {
		t.http.CloseIdleConnections()
	}
	t.pem, t.http = raw, &next
	return &next, nil
}
