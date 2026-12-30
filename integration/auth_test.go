package integration

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	parallax "github.com/Voyrox/Parallax/sdk/go"
	"github.com/Voyrox/Parallax/src/api"
	"github.com/Voyrox/Parallax/src/auth"
	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/store"
)

func TestAuth(t *testing.T) {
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
		c, err := parallax.Connect(ctx, server.URL, parallax.WithToken(token))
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
	resources := &core.Resources{CPUPercent: 20, MemoryTotal: 100, MemoryAvailable: 60, Scope: "host"}
	status(a.RegisterResources(ctx, "b", nil, resources), http.StatusForbidden)
	bad := *resources
	bad.CPUPercent = 101
	status(a.RegisterResources(ctx, "a", nil, &bad), http.StatusBadRequest)
	if err = a.RegisterResources(ctx, "a", nil, resources); err != nil {
		t.Fatal(err)
	}
	snapshot, err := admin.Nodes(ctx)
	if err != nil || len(snapshot) != 1 || snapshot[0].Resources == nil || snapshot[0].ResourceAt == nil || snapshot[0].Resources.CPUPercent != 20 {
		t.Fatalf("telemetry: %+v %v", snapshot, err)
	}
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
	if err != nil || job.Owner != "a" || job.Generation != 1 {
		t.Fatalf("handoff: %+v %v", job, err)
	}
	_, err = a.Preparation(ctx, "b")
	status(err, http.StatusForbidden)
	prep, err := b.Preparation(ctx, "b")
	if err != nil || prep == nil {
		t.Fatalf("preparation: %v %v", prep, err)
	}
	ack := core.PreparedRequest{Node: "b", Generation: prep.Migration.Generation, Sequence: prep.Migration.Sequence, StateDigest: prep.Migration.StateDigest}
	_, err = a.Prepared(ctx, prep.Migration.ID, ack)
	status(err, http.StatusForbidden)
	if _, err = b.Prepared(ctx, prep.Migration.ID, ack); err != nil {
		t.Fatal(err)
	}
	if _, err = b.Commit(ctx, job.ID, core.CommitRequest{Node: "b", Generation: 2, Sequence: 1, Done: true}); err == nil {
		t.Fatal("unactivated commit accepted")
	}
	if assignment, err := b.Assignment(ctx, "b"); err != nil || assignment == nil {
		t.Fatalf("activation: %v %v", assignment, err)
	}
	_, err = a.Commit(ctx, job.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 1})
	status(err, http.StatusConflict)
	job, err = b.Commit(ctx, job.ID, core.CommitRequest{Node: "b", Generation: 2, Sequence: 1, Done: true, Result: []byte("done")})
	if err != nil || job.Status != core.Completed {
		t.Fatalf("completion: %+v %v", job, err)
	}
	if _, err = a.Drain(ctx, "b"); err == nil {
		t.Fatal("worker drained another node")
	} else {
		status(err, http.StatusForbidden)
	}
	node, err := admin.Drain(ctx, "b")
	if err != nil || !node.ManualDrain {
		t.Fatalf("operator drain: %+v %v", node, err)
	}
	if _, err = b.Resume(ctx, "b"); err == nil {
		t.Fatal("worker resumed operator drain")
	} else {
		status(err, http.StatusForbidden)
	}
	node, err = b.Join(ctx, "b")
	if err != nil || !node.Draining {
		t.Fatalf("join cleared manual drain: %+v %v", node, err)
	}
	if node, err = admin.Resume(ctx, "b"); err != nil || node.Draining {
		t.Fatalf("resume: %+v %v", node, err)
	}
	if node, err = b.Leave(ctx, "b"); err != nil || !node.Draining || node.ManualDrain {
		t.Fatalf("self drain: %+v %v", node, err)
	}
	if node, err = b.Join(ctx, "b"); err != nil || node.Draining {
		t.Fatalf("rejoin: %+v %v", node, err)
	}

}

func TestTLS(t *testing.T) {
	if _, err := parallax.Connect(context.Background(), "http://example.com:8080", parallax.WithToken("token")); err == nil {
		t.Fatal("accepted cleartext remote coordinator")
	}
}

func TestRevocation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	signer, err := auth.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer signer.Close()
	token, err := signer.Issue(auth.Worker, "node-a", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(api.New(s, signer))
	defer server.Close()
	client := parallax.NewClient(server.URL, parallax.WithToken(token))
	if err = client.Register(ctx, "node-a"); err != nil {
		t.Fatal(err)
	}
	identity, err := client.Whoami(ctx)
	if err != nil || identity.ID == "" {
		t.Fatalf("identity: %+v %v", identity, err)
	}
	admin, err := auth.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	if err = admin.Revoke(identity.ID); err != nil {
		t.Fatal(err)
	}
	err = client.Register(ctx, "node-a")
	var apiErr *parallax.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Fatalf("revoked worker accepted: %v", err)
	}
}

func TestMetrics(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	signer, err := auth.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer signer.Close()
	server := httptest.NewServer(api.New(s, signer))
	defer server.Close()
	resp, err := http.Get(server.URL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("readiness %d", resp.StatusCode)
	}
	resp, err = http.Get(server.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated metrics %d", resp.StatusCode)
	}
	token, err := signer.Issue(auth.Operator, "admin", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("GET", server.URL+"/metrics", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("metrics %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil || !strings.Contains(string(raw), "parallax_active_workers 0") {
		t.Fatalf("metrics %s %v", raw, err)
	}
}
