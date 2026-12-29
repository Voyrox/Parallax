package cert

import (
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestManagedRenewalAndReload(t *testing.T) {
	m := New(t.TempDir())
	if err := m.Init([]string{"localhost", "127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	before, err := m.Status()
	if err != nil {
		t.Fatal(err)
	}
	config, err := m.Config()
	if err != nil {
		t.Fatal(err)
	}
	first, err := config.GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := os.ReadFile(before.CAPath)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("invalid CA")
	}
	if _, err = first.Leaf.Verify(x509.VerifyOptions{DNSName: "localhost", Roots: roots}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }), TLSConfig: config}
	go server.ServeTLS(ln, "", "")
	defer server.Close()
	url := "https://" + ln.Addr().String()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, DisableKeepAlives: true}}
	response, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if err = m.Renew(nil); err != nil {
		t.Fatal(err)
	}
	second, err := config.GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.Leaf.SerialNumber.Cmp(second.Leaf.SerialNumber) == 0 {
		t.Fatal("unchanged certificate")
	}
	response, err = client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.TLS.PeerCertificates[0].SerialNumber.Cmp(second.Leaf.SerialNumber) != 0 {
		t.Fatal("server did not reload")
	}
	if err = os.WriteFile(m.serverPath(), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	retained, err := config.GetCertificate(nil)
	if err != nil || retained.Leaf.SerialNumber.Cmp(second.Leaf.SerialNumber) != 0 {
		t.Fatal("last valid certificate not retained")
	}
}

func TestEnsureRenewsNearExpiry(t *testing.T) {
	m := New(t.TempDir())
	if err := m.Init([]string{"localhost"}); err != nil {
		t.Fatal(err)
	}
	authority, ca, err := loadPair(m.authorityPath())
	if err != nil {
		t.Fatal(err)
	}
	id, err := serial()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	leaf := &x509.Certificate{SerialNumber: id, DNSNames: []string{"localhost"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	pair, err := makePair(leaf, ca, authority.PrivateKey.(*ecdsa.PrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	if err = atomicWrite(m.serverPath(), pair, 0600); err != nil {
		t.Fatal(err)
	}
	if err = m.Ensure(); err != nil {
		t.Fatal(err)
	}
	status, err := m.Status()
	if err != nil || !status.ExpiresAt.After(now.Add(80*24*time.Hour)) {
		t.Fatalf("not renewed: %+v %v", status, err)
	}
}
