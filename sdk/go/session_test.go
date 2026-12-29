package parallax

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSessionRenewalWaitHonorsContext(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	defer close(release)
	c := NewClient(server.URL, WithRefreshToken("unused-test-secret"))
	first := make(chan error, 1)
	go func() {
		_, err := c.Whoami(context.Background())
		first <- err
	}()
	select {
	case <-started:
	case err := <-first:
		t.Fatalf("renewal exited early: %v", err)
	case <-time.After(time.Second):
		t.Fatal("renewal did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.Whoami(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected caller cancellation, got %v", err)
	}
}
