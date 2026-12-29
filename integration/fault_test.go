package integration

import (
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	parallax "github.com/Voyrox/Parallax/sdk/go"
	"github.com/Voyrox/Parallax/src/api"
	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/scheduler"
	"github.com/Voyrox/Parallax/src/store"
	"github.com/Voyrox/Parallax/src/wasm"
)

func TestLostMessages(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var fault atomic.Int32
	handler := api.New(s)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mode := fault.Load()
		drop := mode == 1 && strings.HasSuffix(r.URL.Path, "/prepared") || mode == 2 && strings.HasSuffix(r.URL.Path, "/b/assignment") || mode == 3 && strings.HasSuffix(r.URL.Path, "/commit")
		if !drop {
			handler.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
	}))
	defer server.Close()
	c := parallax.NewClient(server.URL)
	deploy(t, ctx, c)
	r := wasm.New(ctx)
	defer r.Close(ctx)
	j, err := c.Submit(ctx, parallax.SubmitRequest{Module: "batch", Input: input(1000), Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	step(t, ctx, r, c, "a")
	if _, err = c.Migrate(ctx, j.ID, "b"); err != nil {
		t.Fatal(err)
	}
	_, stale := step(t, ctx, r, c, "a")
	p, err := c.Preparation(ctx, "b")
	if err != nil || p == nil {
		t.Fatalf("prepare: %v %v", p, err)
	}
	if err = r.Prepare(ctx, p.Assignment); err != nil {
		t.Fatal(err)
	}
	ack := core.PreparedRequest{Node: "b", Generation: p.Migration.Generation, Sequence: p.Migration.Sequence, StateDigest: p.Migration.StateDigest}
	fault.Store(1)
	if _, err = c.Prepared(ctx, p.Migration.ID, ack); err == nil {
		t.Fatal("response not lost")
	}
	fault.Store(0)
	m, err := c.Prepared(ctx, p.Migration.ID, ack)
	if err != nil || m.Status != core.MigrationCommitted {
		t.Fatalf("ack retry: %+v %v", m, err)
	}
	fault.Store(2)
	if _, err = c.Assignment(ctx, "b"); err == nil {
		t.Fatal("assignment response not lost")
	}
	fault.Store(0)
	a, err := c.Assignment(ctx, "b")
	if err != nil || a == nil || a.Job.Generation != 2 || a.Job.Sequence != 2 {
		t.Fatalf("assignment retry: %+v %v", a, err)
	}
	req, err := r.Step(ctx, *a)
	if err != nil {
		t.Fatal(err)
	}
	fault.Store(3)
	if _, err = c.Commit(ctx, j.ID, req); err == nil {
		t.Fatal("commit response not lost")
	}
	fault.Store(0)
	for _, duplicate := range []core.CommitRequest{req, stale} {
		if _, err = c.Commit(ctx, j.ID, duplicate); err == nil {
			t.Fatal("replay accepted")
		}
	}
	j, err = c.Job(ctx, j.ID)
	if err != nil || j.Sequence != 3 || j.Generation != 2 {
		t.Fatalf("commit replay: %+v %v", j, err)
	}
	for j.Status == core.Running {
		j, _ = step(t, ctx, r, c, "b")
	}
	if j.Status != core.Completed || j.Sequence != 10 || binary.LittleEndian.Uint64(j.Result) != 500500 {
		t.Fatalf("result: %+v", j)
	}
	resp, err := http.Get(server.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"parallax_jobs{status=\"completed\"} 1",
		"parallax_migrations{status=\"completed\"} 1",
		"parallax_commit_requests_total{outcome=\"checkpoint\"} 10",
		"parallax_commit_requests_total{outcome=\"conflict\"} 2",
		"parallax_migration_phase_count{phase=\"prepare_to_commit\"} 1",
		"parallax_worker_online{node=\"b\"} 1",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("missing %s in %s", want, raw)
		}
	}
}

func TestPartition(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	config := scheduler.Default()
	config.PrepareTimeout = time.Second
	config.RequestTimeout = 2 * time.Second
	if err = s.ConfigureScheduler(config); err != nil {
		t.Fatal(err)
	}
	var blocked atomic.Bool
	handler := api.New(s)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if blocked.Load() && (strings.HasSuffix(r.URL.Path, "/prepared") || strings.Contains(r.URL.Path, "/nodes/b")) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	c := parallax.NewClient(server.URL)
	deploy(t, ctx, c)
	r := wasm.New(ctx)
	defer r.Close(ctx)
	j, err := c.Submit(ctx, parallax.SubmitRequest{Module: "batch", Input: input(1000), Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Migrate(ctx, j.ID, "b"); err != nil {
		t.Fatal(err)
	}
	m, err := c.Migration(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Deadline.Sub(m.CreatedAt) != config.RequestTimeout {
		t.Fatal(m.Deadline, m.CreatedAt)
	}
	step(t, ctx, r, c, "a")
	p, err := c.Preparation(ctx, "b")
	if err != nil || p == nil {
		t.Fatalf("prepare: %+v %v", p, err)
	}
	if p.Migration.PreparingAt == nil || p.Migration.Deadline.Sub(*p.Migration.PreparingAt) != config.PrepareTimeout {
		t.Fatal(p.Migration)
	}
	ack := core.PreparedRequest{Node: "b", Generation: p.Migration.Generation, Sequence: p.Migration.Sequence, StateDigest: p.Migration.StateDigest}
	blocked.Store(true)
	if _, err = c.Prepared(ctx, p.Migration.ID, ack); err == nil {
		t.Fatal("partition did not block acknowledgement")
	}
	if a, err := c.Assignment(ctx, "a"); err != nil || a != nil {
		t.Fatalf("source not paused: %+v %v", a, err)
	}
	timer := time.NewTimer(time.Until(p.Migration.Deadline) + 10*time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-timer.C:
	}
	m, err = c.Migration(ctx, j.ID)
	if err != nil || m.Status != core.MigrationAborted {
		t.Fatalf("timeout: %+v %v", m, err)
	}
	blocked.Store(false)
	if _, err = c.Prepared(ctx, p.Migration.ID, ack); err == nil {
		t.Fatal("late acknowledgement accepted")
	}
	j, err = c.Job(ctx, j.ID)
	if err != nil || j.Owner != "a" || j.Generation != 1 || j.Sequence != 1 || j.Target != "" {
		t.Fatalf("owner after partition: %+v %v", j, err)
	}
	for j.Status == core.Running {
		j, _ = step(t, ctx, r, c, "a")
	}
	if j.Status != core.Completed || j.Sequence != 10 || binary.LittleEndian.Uint64(j.Result) != 500500 {
		t.Fatalf("result: %+v", j)
	}
}
