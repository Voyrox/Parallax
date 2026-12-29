package integration

import (
	"context"
	"encoding/binary"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	parallax "github.com/Voyrox/Parallax/sdk/go"
	"github.com/Voyrox/Parallax/src/api"
	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/store"
	"github.com/Voyrox/Parallax/src/worker"
)

func TestDrainWorker(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	server := httptest.NewServer(api.New(s))
	defer server.Close()
	c := parallax.NewClient(server.URL)
	workerCtx, shutdown := context.WithCancel(ctx)
	defer shutdown()
	receiverCtx, stop := context.WithCancel(ctx)
	defer stop()
	source := worker.Worker{ID: "a", Client: c, Interval: 8 * time.Millisecond, StepTimeout: time.Second, DrainTimeout: 3 * time.Second}
	target := worker.Worker{ID: "b", Client: c, Interval: 8 * time.Millisecond, StepTimeout: time.Second}
	sourceDone, targetDone := make(chan error, 1), make(chan error, 1)
	go func() { sourceDone <- source.Run(workerCtx) }()
	sourceJoined := false
	defer func() {
		shutdown()
		if !sourceJoined {
			select {
			case <-sourceDone:
			case <-time.After(4 * time.Second):
				t.Error("source did not stop")
			}
		}
	}()
	go func() { targetDone <- target.Run(receiverCtx) }()
	defer func() {
		stop()
		select {
		case <-targetDone:
		case <-time.After(2 * time.Second):
			t.Error("target did not stop")
		}
	}()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	wait := func(check func() bool) {
		t.Helper()
		for !check() {
			select {
			case <-ctx.Done():
				t.Fatal("timed out")
			case <-ticker.C:
			}
		}
	}
	wait(func() bool { nodes, err := c.Nodes(ctx); return err == nil && len(nodes) == 2 })
	raw, err := os.ReadFile("../examples/batch/batch.wasm")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Deploy(ctx, "batch", raw); err != nil {
		t.Fatal(err)
	}
	job, err := c.Submit(ctx, core.SubmitRequest{Module: "batch", Input: input(5000), Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	wait(func() bool { j, err := c.Job(ctx, job.ID); return err == nil && j.Sequence >= 1 })
	shutdown()
	wait(func() bool {
		if _, err := s.Schedule(); err != nil {
			t.Fatal(err)
		}
		j, err := c.Job(ctx, job.ID)
		return err == nil && j.Owner == "b"
	})
	select {
	case err = <-sourceDone:
		sourceJoined = true
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("source did not drain")
	}
	j, err := c.Wait(ctx, job.ID, 10*time.Millisecond)
	if err != nil || j.Status != core.Completed || j.Generation != 2 || binary.LittleEndian.Uint64(j.Result) != 12502500 {
		t.Fatalf("bad completion: %+v %v", j, err)
	}
}
