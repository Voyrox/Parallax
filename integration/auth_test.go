package integration

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	parallax "github.com/Voyrox/Parallax/sdk/go"
	"github.com/Voyrox/Parallax/src/api"
	"github.com/Voyrox/Parallax/src/auth"
	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/store"
)

func TestAuthenticatedWorkers(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	signer, err := auth.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	server := httptest.NewServer(api.New(s, signer))
	defer server.Close()
	mint := func(role, subject string) *parallax.Client {
		token, err := signer.Issue(role, subject, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		c, err := parallax.Connect(server.URL, token)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	status := func(err error, want int) {
		t.Helper()
		var e *parallax.APIError
		if !errors.As(err, &e) || e.Status != want {
			t.Fatalf("want HTTP %d, got %v", want, err)
		}
	}
	admin := mint(auth.Operator, "ewen")
	a := mint(auth.Worker, "a")
	b := mint(auth.Worker, "b")
	_, err = parallax.NewClient(server.URL).Nodes(ctx)
	status(err, http.StatusUnauthorized)
	_, err = parallax.NewClient(server.URL, parallax.WithToken("invalid")).Nodes(ctx)
	status(err, http.StatusUnauthorized)
	status(a.Register(ctx, "b"), http.StatusForbidden)
	status(admin.Register(ctx, "a"), http.StatusForbidden)
	if err = a.Register(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if err = b.Register(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	_, err = a.Assignment(ctx, "b")
	status(err, http.StatusForbidden)
	_, err = a.Nodes(ctx)
	status(err, http.StatusForbidden)
	_, err = a.Deploy(ctx, "batch", []byte("module"))
	status(err, http.StatusForbidden)
	if _, err = admin.Deploy(ctx, "batch", []byte("module")); err != nil {
		t.Fatal(err)
	}
	job, err := admin.Submit(ctx, parallax.SubmitRequest{Module: "batch", Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.Commit(ctx, job.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 0, State: []byte("x")})
	status(err, http.StatusForbidden)
	_, err = admin.Commit(ctx, job.ID, core.CommitRequest{Node: "a"})
	status(err, http.StatusForbidden)
	if _, err = admin.Migrate(ctx, job.ID, "b"); err != nil {
		t.Fatal(err)
	}
	job, err = a.Commit(ctx, job.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 0, State: []byte("x")})
	if err != nil || job.Owner != "b" || job.Generation != 2 {
		t.Fatalf("handoff: %+v %v", job, err)
	}
	_, err = a.Commit(ctx, job.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 1})
	status(err, http.StatusConflict)
	job, err = b.Commit(ctx, job.ID, core.CommitRequest{Node: "b", Generation: 2, Sequence: 1, Done: true, Result: []byte("done")})
	if err != nil || job.Status != core.Completed {
		t.Fatalf("completion: %+v %v", job, err)
	}
}

func TestRemoteTokenRequiresTLS(t *testing.T) {
	if _, err := parallax.Connect("http://example.com:8080", "token"); err == nil {
		t.Fatal("accepted cleartext remote coordinator")
	}
}
