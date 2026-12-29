package cert

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"os"
	"testing"

	parallax "github.com/Voyrox/Parallax/sdk/go"
)

func TestLiveCARotation(t *testing.T) {
	m := New(t.TempDir())
	if err := m.Init([]string{"127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	client := func() *http.Client {
		t.Helper()
		bundle, err := os.ReadFile(m.CAPath())
		if err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(bundle) {
			t.Fatal("invalid trust bundle")
		}
		return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, DisableKeepAlives: true}}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/me" {
			if _, err := w.Write([]byte(`{"role":"local","sub":"local"}`)); err != nil {
				t.Errorf("write identity: %v", err)
			}
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	config, err := m.Config()
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, TLSConfig: config}
	done := make(chan error, 1)
	go func() { done <- server.ServeTLS(listener, "", "") }()
	defer func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	url := "https://" + listener.Addr().String()
	sdk := parallax.NewClient(url, parallax.WithCAFile(m.CAPath()))
	checkSDK := func() {
		t.Helper()
		if _, err := sdk.Whoami(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	check := func(c *http.Client, want bool) *x509.Certificate {
		t.Helper()
		res, err := c.Get(url)
		if err != nil {
			if want {
				t.Fatal(err)
			}
			return nil
		}
		defer res.Body.Close()
		if !want || res.StatusCode != http.StatusNoContent {
			t.Fatalf("unexpected TLS response: %d", res.StatusCode)
		}
		return res.TLS.PeerCertificates[0]
	}
	oldOnly := client()
	oldLeaf := check(oldOnly, true)
	checkSDK()
	if err = m.StageCA(); err != nil {
		t.Fatal(err)
	}
	overlap := client()
	if leaf := check(overlap, true); !leaf.Equal(oldLeaf) {
		t.Fatal("staging changed the served certificate")
	}
	check(oldOnly, true)
	checkSDK()
	if err = m.RetireCA(); err == nil {
		t.Fatal("retired CA before activation")
	}
	if err = m.ActivateCA(); err != nil {
		t.Fatal(err)
	}
	check(oldOnly, false)
	checkSDK()
	if leaf := check(overlap, true); leaf.Equal(oldLeaf) {
		t.Fatal("new certificate was not loaded")
	}
	if err = m.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err = m.RetireCA(); err != nil {
		t.Fatal(err)
	}
	newOnly := client()
	check(newOnly, true)
	checkSDK()
	roots := newOnly.Transport.(*http.Transport).TLSClientConfig.RootCAs
	if _, err = oldLeaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "127.0.0.1"}); err == nil {
		t.Fatal("pruned bundle still trusts the old root")
	}
}
