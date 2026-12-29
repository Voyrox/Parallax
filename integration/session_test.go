package integration

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	parallax "github.com/Voyrox/Parallax/sdk/go"
	"github.com/Voyrox/Parallax/src/api"
	"github.com/Voyrox/Parallax/src/auth"
	"github.com/Voyrox/Parallax/src/store"
)

func TestRenewableSession(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	signer, err := auth.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer signer.Close()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	session, err := signer.IssueSession(ctx, auth.Worker, "node-a", time.Hour, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	first, err := signer.Verify(session.Token)
	if err != nil {
		t.Fatal(err)
	}
	var exchanges atomic.Int32
	handler := api.New(s, signer)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/renew" {
			exchanges.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	caPath := filepath.Join(dir, "test-ca.crt")
	if err = os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	client := func(option parallax.Option) *parallax.Client {
		return parallax.NewClient(server.URL, parallax.WithCAFile(caPath), option)
	}
	status := func(err error, want int) {
		t.Helper()
		var response *parallax.APIError
		if !errors.As(err, &response) || response.Status != want {
			t.Errorf("expected HTTP %d, got %v", want, err)
		}
	}
	_, err = client(parallax.WithRefreshToken(session.Token)).Whoami(ctx)
	status(err, http.StatusUnauthorized)
	_, err = client(parallax.WithToken(session.RefreshToken)).Whoami(ctx)
	status(err, http.StatusUnauthorized)
	worker := client(parallax.WithRefreshToken(session.RefreshToken))
	var calls sync.WaitGroup
	for range 8 {
		calls.Add(1)
		go func() {
			defer calls.Done()
			id, err := worker.Whoami(ctx)
			if err != nil || id.Role != auth.Worker || id.Subject != "node-a" || id.ID != first.ID {
				t.Errorf("renewed identity: %+v / %v", id, err)
			}
		}()
	}
	calls.Wait()
	if exchanges.Load() != 2 {
		t.Fatalf("expected one rejected exchange and one successful exchange, got %d", exchanges.Load())
	}
	rotator, err := auth.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = rotator.Rotate(ctx, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err = rotator.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = signer.Verify(session.Token); err != nil {
		t.Fatalf("legacy access must still work during overlap: %v", err)
	}
	refreshed, err := signer.Renew(ctx, session.RefreshToken)
	if err != nil || refreshed.RefreshToken != "" || refreshed.Token == session.Token {
		t.Fatalf("session did not renew with the new signing key: %v", err)
	}
	reopened, err := auth.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, err = reopened.Verify(refreshed.Token); err != nil {
		t.Fatal(err)
	}
	if _, err = reopened.Rotate(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = signer.Verify(refreshed.Token); err == nil {
		t.Fatal("retired signing key was accepted")
	}
	if err = reopened.Revoke(first.ID); err != nil {
		t.Fatal(err)
	}
	_, err = worker.Whoami(ctx)
	status(err, http.StatusUnauthorized)
	_, err = client(parallax.WithRefreshToken(session.RefreshToken)).Whoami(ctx)
	status(err, http.StatusUnauthorized)
}
