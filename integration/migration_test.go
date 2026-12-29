package integration

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	parallax "github.com/Voyrox/Parallax/sdk/go"
	"github.com/Voyrox/Parallax/src/api"
	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/store"
	"github.com/Voyrox/Parallax/src/wasm"
)

func input(n uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, n)
	return b
}

func deploy(t *testing.T, ctx context.Context, c *parallax.Client) {
	t.Helper()
	code, err := os.ReadFile("../examples/batch/batch.wasm")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Deploy(ctx, "batch", code); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err = c.Register(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
}

func step(t *testing.T, ctx context.Context, r *wasm.Runtime, c *parallax.Client, node string) (core.Job, core.CommitRequest) {
	t.Helper()
	a, err := c.Assignment(ctx, node)
	if err != nil || a == nil {
		t.Fatalf("assignment: %v", err)
	}
	req, err := r.Step(ctx, *a)
	if err != nil {
		t.Fatal(err)
	}
	j, err := c.Commit(ctx, a.Job.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	return j, req
}

func TestMigration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(api.New(s))
	c := parallax.NewClient(server.URL)
	deploy(t, ctx, c)
	j, err := c.Submit(ctx, parallax.SubmitRequest{Module: "batch", Input: input(1000), Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	a := wasm.New(ctx)
	b := wasm.New(ctx)
	defer a.Close(ctx)
	defer b.Close(ctx)
	first, _ := step(t, ctx, a, c, "a")
	if first.Sequence != 1 || binary.LittleEndian.Uint32(first.State) != 100 {
		t.Fatalf("bad checkpoint: %+v", first)
	}
	if _, err = c.Migrate(ctx, j.ID, "b"); err != nil {
		t.Fatal(err)
	}
	moved, stale := step(t, ctx, a, c, "a")
	if moved.Owner != "a" || moved.Generation != 1 || moved.Sequence != 2 || binary.LittleEndian.Uint32(moved.State) != 200 {
		t.Fatalf("bad handoff: %+v", moved)
	}
	for _, node := range []string{"a", "b"} {
		if assignment, err := c.Assignment(ctx, node); err != nil || assignment != nil {
			t.Fatalf("assignment during preparation: %v %v", assignment, err)
		}
	}
	prep, err := c.Preparation(ctx, "b")
	if err != nil || prep == nil {
		t.Fatalf("preparation: %v %v", prep, err)
	}
	if err = b.Prepare(ctx, prep.Assignment); err != nil {
		t.Fatal(err)
	}
	ack := core.PreparedRequest{Node: "b", Generation: prep.Migration.Generation, Sequence: prep.Migration.Sequence, StateDigest: prep.Migration.StateDigest}
	if _, err = c.Prepared(ctx, prep.Migration.ID, ack); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Prepared(ctx, prep.Migration.ID, ack); err != nil {
		t.Fatal(err)
	}
	moved, err = c.Job(ctx, j.ID)
	if err != nil || moved.Owner != "b" || moved.Generation != 2 {
		t.Fatalf("transfer: %+v %v", moved, err)
	}
	if _, err = c.Commit(ctx, j.ID, stale); err == nil {
		t.Fatal("stale commit accepted")
	} else {
		var e *parallax.APIError
		if !errors.As(err, &e) || e.Status != http.StatusConflict {
			t.Fatal(err)
		}
	}
	if old, err := c.Assignment(ctx, "a"); err != nil || old != nil {
		t.Fatalf("old owner assignment: %v %v", old, err)
	}
	server.Close()
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	server = httptest.NewServer(api.New(s))
	defer server.Close()
	c = parallax.NewClient(server.URL)
	if err = c.Register(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	for moved.Status == core.Running {
		moved, _ = step(t, ctx, b, c, "b")
	}
	if moved.Status != core.Completed || moved.Sequence != 10 || binary.LittleEndian.Uint64(moved.Result) != 500500 {
		t.Fatalf("incorrect result: %+v", moved)
	}
}

func TestLostResponseAndConflictingSequence(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	server := httptest.NewServer(api.New(s))
	defer server.Close()
	c := parallax.NewClient(server.URL)
	deploy(t, ctx, c)
	j, err := c.Submit(ctx, parallax.SubmitRequest{Module: "batch", Input: input(1000), Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	r := wasm.New(ctx)
	defer r.Close(ctx)
	first, req := step(t, ctx, r, c, "a")
	if _, err = c.Commit(ctx, j.ID, req); err == nil {
		t.Fatal("duplicate checkpoint accepted")
	}
	current, err := c.Job(ctx, j.ID)
	if err != nil || current.Sequence != first.Sequence {
		t.Fatalf("sequence changed: %v", err)
	}
}

func TestCorruptState(t *testing.T) {
	ctx := context.Background()
	r := wasm.New(ctx)
	defer r.Close(ctx)
	code, err := os.ReadFile("../examples/batch/batch.wasm")
	if err != nil {
		t.Fatal(err)
	}
	a := core.Assignment{Module: core.Module{Code: code, Digest: core.Digest(code)}, Job: core.Job{Input: input(100), InputDigest: core.Digest(input(100)), Sequence: 1, State: make([]byte, 12), StateDigest: "bad"}}
	if _, err = r.Step(ctx, a); err == nil {
		t.Fatal("corrupt state accepted")
	}
}

func TestDirectoryLock(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if second, err := store.Open(dir); err == nil {
		second.Close()
		t.Fatal("two coordinators opened the same state")
	}
}

func BenchmarkWasmStep(b *testing.B) {
	ctx := context.Background()
	r := wasm.New(ctx)
	defer r.Close(ctx)
	code, err := os.ReadFile("../examples/batch/batch.wasm")
	if err != nil {
		b.Fatal(err)
	}
	a := core.Assignment{Module: core.Module{Code: code, Digest: core.Digest(code)}, Job: core.Job{Input: input(100), InputDigest: core.Digest(input(100))}}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err = r.Step(ctx, a); err != nil {
			b.Fatal(err)
		}
	}
}
