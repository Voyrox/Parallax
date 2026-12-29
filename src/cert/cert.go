package cert

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Voyrox/Parallax/src/db"
)

type Manager struct{ dir string }

type Status struct {
	Hosts       []string  `json:"hosts"`
	NotBefore   time.Time `json:"not_before"`
	ExpiresAt   time.Time `json:"expires_at"`
	CAExpiresAt time.Time `json:"ca_expires_at"`
	CAPath      string    `json:"ca_path"`
}

func New(data string) *Manager           { return &Manager{dir: filepath.Join(data, "managed-tls")} }
func (m *Manager) CAPath() string        { return filepath.Join(m.dir, "ca.crt") }
func (m *Manager) serverPath() string    { return filepath.Join(m.dir, "server.pem") }
func (m *Manager) authorityPath() string { return filepath.Join(m.dir, "authority.pem") }

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".cert-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func serial() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
}

func makePair(template, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	if parent == nil {
		parent = template
		parentKey = key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, parentKey)
	if err != nil {
		return nil, err
	}
	priv, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	result := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return append(result, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv})...), nil
}

func loadPair(path string) (*tls.Certificate, *x509.Certificate, error) {
	pair, err := tls.LoadX509KeyPair(path, path)
	if err != nil {
		return nil, nil, err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, nil, err
	}
	pair.Leaf = leaf
	return &pair, leaf, nil
}

func (m *Manager) locked(fn func() error) error {
	maintenance, err := db.Maintenance(filepath.Dir(m.dir), false)
	if err != nil {
		return err
	}
	defer maintenance.Close()
	if err := os.MkdirAll(m.dir, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(m.dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	return fn()
}

func parseHosts(hosts []string) ([]string, []net.IP, error) {
	dns := []string{}
	ips := []net.IP{}
	seen := map[string]bool{}
	for _, h := range hosts {
		h = strings.TrimSpace(h)
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		if ip := net.ParseIP(h); ip != nil {
			ips = append(ips, ip)
			continue
		}
		if len(h) > 253 || strings.ContainsAny(h, "/:* \t\n") || strings.HasSuffix(h, ".") {
			return nil, nil, fmt.Errorf("invalid TLS host %q", h)
		}
		for _, label := range strings.Split(h, ".") {
			if len(label) == 0 || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
				return nil, nil, fmt.Errorf("invalid DNS host %q", h)
			}
			for _, r := range label {
				if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
					return nil, nil, fmt.Errorf("invalid DNS host %q", h)
				}
			}
		}
		dns = append(dns, h)
	}
	if len(dns)+len(ips) == 0 {
		return nil, nil, errors.New("at least one TLS host is required")
	}
	return dns, ips, nil
}

func hostsOf(leaf *x509.Certificate) []string {
	out := append([]string{}, leaf.DNSNames...)
	for _, ip := range leaf.IPAddresses {
		out = append(out, ip.String())
	}
	return out
}

func createAuthority(path string) error {
	id, err := serial()
	if err != nil {
		return err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: id, Subject: pkix.Name{CommonName: "Parallax private CA"}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(5, 0, 0), IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	pair, err := makePair(template, nil, nil)
	if err != nil {
		return err
	}
	return atomicWrite(path, pair, 0600)
}

func (m *Manager) issue(hosts []string, initialize bool, force bool) error {
	return m.locked(func() error {
		_, _, err := parseHosts(hosts)
		if err != nil && initialize {
			return err
		}
		if _, err = os.Stat(m.authorityPath()); errors.Is(err, os.ErrNotExist) {
			if !initialize {
				return errors.New("initialize managed TLS first")
			}
			if err = createAuthority(m.authorityPath()); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		authority, ca, err := loadPair(m.authorityPath())
		if err != nil {
			return err
		}
		now := time.Now()
		if !ca.IsCA || now.Before(ca.NotBefore) || now.Add(90*24*time.Hour).After(ca.NotAfter) {
			return errors.New("CA missing, invalid or near expiry; provision a new CA and distribute trust")
		}
		if _, err = os.Stat(m.nextAuthorityPath()); errors.Is(err, os.ErrNotExist) {
			if err = atomicWrite(m.CAPath(), certificatePEM(ca), 0644); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		_, leaf, err := loadPair(m.serverPath())
		if err == nil {
			if initialize {
				return errors.New("managed TLS already initialized; use cert renew")
			}
			if len(hosts) == 0 {
				hosts = hostsOf(leaf)
			}
			if !force && now.Add(30*24*time.Hour).Before(leaf.NotAfter) && leaf.CheckSignatureFrom(ca) == nil {
				return nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return m.issueLeaf(hosts, authority, ca, now)
	})
}

func (m *Manager) issueLeaf(hosts []string, authority *tls.Certificate, ca *x509.Certificate, now time.Time) error {
	dns, ips, err := parseHosts(hosts)
	if err != nil {
		return err
	}
	id, err := serial()
	if err != nil {
		return err
	}
	key, ok := authority.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		return errors.New("invalid CA key")
	}
	template := &x509.Certificate{SerialNumber: id, Subject: pkix.Name{CommonName: "Parallax coordinator"}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.Add(90 * 24 * time.Hour), DNSNames: dns, IPAddresses: ips, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	pair, err := makePair(template, ca, key)
	if err != nil {
		return err
	}
	return atomicWrite(m.serverPath(), pair, 0600)
}

func (m *Manager) Init(hosts []string) error  { return m.issue(hosts, true, true) }
func (m *Manager) Renew(hosts []string) error { return m.issue(hosts, false, true) }
func (m *Manager) Ensure() error              { return m.issue(nil, false, false) }

func (m *Manager) Status() (Status, error) {
	_, leaf, err := loadPair(m.serverPath())
	if err != nil {
		return Status{}, err
	}
	_, ca, err := loadPair(m.authorityPath())
	if err != nil {
		return Status{}, err
	}
	return Status{Hosts: hostsOf(leaf), NotBefore: leaf.NotBefore, ExpiresAt: leaf.NotAfter, CAExpiresAt: ca.NotAfter, CAPath: m.CAPath()}, nil
}

func (m *Manager) Config() (*tls.Config, error) {
	return ReloadingConfig(m.serverPath(), m.serverPath())
}
