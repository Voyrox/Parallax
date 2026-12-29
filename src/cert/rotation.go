package cert

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"time"
)

func certificatePEM(cert *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
}

func (m *Manager) nextAuthorityPath() string {
	return filepath.Join(m.dir, "next-authority.pem")
}

// StageCA publishes both roots without changing the certificate served to clients.
func (m *Manager) StageCA() error {
	return m.locked(func() error {
		_, current, err := loadPair(m.authorityPath())
		if err != nil {
			return err
		}
		_, next, err := loadPair(m.nextAuthorityPath())
		if errors.Is(err, os.ErrNotExist) {
			if err = createAuthority(m.nextAuthorityPath()); err != nil {
				return err
			}
			_, next, err = loadPair(m.nextAuthorityPath())
		}
		if err != nil {
			return err
		}
		if current.Equal(next) {
			return errors.New("CA already activated; finish retirement before staging another")
		}
		return atomicWrite(m.CAPath(), append(certificatePEM(current), certificatePEM(next)...), 0644)
	})
}

// ActivateCA is called after clients have installed the staged trust bundle.
func (m *Manager) ActivateCA() error {
	return m.locked(func() error {
		_, current, err := loadPair(m.authorityPath())
		if err != nil {
			return err
		}
		pair, next, err := loadPair(m.nextAuthorityPath())
		if err != nil {
			return err
		}
		bundle, err := os.ReadFile(m.CAPath())
		if err != nil {
			return err
		}
		if !bytes.Contains(bundle, certificatePEM(current)) || !bytes.Contains(bundle, certificatePEM(next)) {
			return errors.New("staged trust bundle not published")
		}
		_, leaf, err := loadPair(m.serverPath())
		if err != nil {
			return err
		}
		if !current.Equal(next) {
			raw, err := os.ReadFile(m.nextAuthorityPath())
			if err != nil {
				return err
			}
			if err = atomicWrite(m.authorityPath(), raw, 0600); err != nil {
				return err
			}
		}
		return m.issueLeaf(hostsOf(leaf), pair, next, time.Now())
	})
}

// RetireCA publishes only the current root. Clients must install the pruned bundle.
func (m *Manager) RetireCA() error {
	return m.locked(func() error {
		_, current, err := loadPair(m.authorityPath())
		if err != nil {
			return err
		}
		_, next, err := loadPair(m.nextAuthorityPath())
		if err != nil {
			return err
		}
		_, leaf, err := loadPair(m.serverPath())
		if err != nil {
			return err
		}
		if !current.Equal(next) || leaf.CheckSignatureFrom(current) != nil {
			return errors.New("activate the staged CA before retiring the old root")
		}
		if err = atomicWrite(m.CAPath(), certificatePEM(current), 0644); err != nil {
			return err
		}
		return os.Remove(m.nextAuthorityPath())
	})
}
