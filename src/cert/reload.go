package cert

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"sync"
	"time"
)

func ReloadingConfig(certPath, keyPath string) (*tls.Config, error) {
	load := func() (*tls.Certificate, error) {
		pair, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err != nil {
			return nil, err
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return nil, err
		}
		now := time.Now()
		if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
			return nil, errors.New("TLS certificate not currently valid")
		}
		pair.Leaf = leaf
		return &pair, nil
	}
	last, err := load()
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		mu.Lock()
		defer mu.Unlock()
		if next, err := load(); err == nil {
			last = next
		}
		if time.Now().Before(last.Leaf.NotBefore) || !time.Now().Before(last.Leaf.NotAfter) {
			return nil, errors.New("no valid TLS certificate")
		}
		return last, nil
	}}, nil
}
