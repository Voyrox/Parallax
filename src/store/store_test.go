package store

import (
	"errors"
	"testing"
	"time"

	"github.com/Voyrox/Parallax/src/core"
)

func TestRecoverFencesExpiredOwner(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.Deploy(core.Module{Name: "module", Code: []byte("test")}); err != nil {
		t.Fatal(err)
	}
	for _, node := range []string{"a", "b"} {
		if err = s.Register(node); err != nil {
			t.Fatal(err)
		}
	}
	j, err := s.Submit(core.SubmitRequest{Module: "module", Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	j, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 0, State: []byte("checkpoint")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Recover(j.ID, "b"); !errors.Is(err, ErrConflict) {
		t.Fatalf("recovered active owner: %v", err)
	}
	s.mu.Lock()
	s.nodes["a"] = core.Node{ID: "a", LastSeen: time.Now().Add(-time.Minute)}
	s.mu.Unlock()
	j, err = s.Recover(j.ID, "b")
	if err != nil || j.Generation != 1 || j.Sequence != 1 || string(j.State) != "checkpoint" {
		t.Fatalf("recovery: %+v %v", j, err)
	}
	prep, err := s.Preparation("b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Prepared(prep.Migration.ID, core.PreparedRequest{Node: "b", Generation: prep.Migration.Generation, Sequence: prep.Migration.Sequence, StateDigest: prep.Migration.StateDigest}); err != nil {
		t.Fatal(err)
	}
	j, err = s.Job(j.ID)
	if err != nil || j.Generation != 2 || j.Owner != "b" {
		t.Fatalf("transfer: %+v %v", j, err)
	}
	if _, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 1}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale commit: %v", err)
	}
}

func TestMigrationAbortAndRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Deploy(core.Module{Name: "batch", Code: []byte("test")}); err != nil {
		t.Fatal(err)
	}
	for _, node := range []string{"a", "b"} {
		if err = s.Register(node); err != nil {
			t.Fatal(err)
		}
	}
	j, err := s.Submit(core.SubmitRequest{Module: "batch", Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.RequestMigration(j.ID, "b", "request1", false); err != nil {
		t.Fatal(err)
	}
	m, err := s.Migration(j.ID)
	if err != nil || m.Status != core.MigrationRequested {
		t.Fatalf("requested: %+v %v", m, err)
	}
	if _, err = s.RequestMigration(j.ID, "b", "request1", false); err != nil {
		t.Fatal(err)
	}
	j, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 0, State: []byte("state")})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, node := range []string{"a", "b"} {
		if err = s.Register(node); err != nil {
			t.Fatal(err)
		}
	}
	for _, node := range []string{"a", "b"} {
		if _, err = s.Assignment(node); !errors.Is(err, ErrNotFound) {
			t.Fatalf("assignment during pause: %v", err)
		}
	}
	prep, err := s.Preparation("b")
	if err != nil || prep.Migration.ID != m.ID {
		t.Fatalf("durable preparation: %+v %v", prep, err)
	}
	ack := core.PreparedRequest{Node: "b", Generation: 1, Sequence: 2, StateDigest: j.StateDigest}
	if _, err = s.Prepared(m.ID, ack); !errors.Is(err, ErrConflict) {
		t.Fatalf("wrong sequence accepted: %v", err)
	}
	ack.Sequence = 1
	ack.StateDigest = "wrong"
	if _, err = s.Prepared(m.ID, ack); !errors.Is(err, ErrConflict) {
		t.Fatalf("wrong digest accepted: %v", err)
	}
	ack.StateDigest = j.StateDigest
	ack.Error = "restore rejected"
	if result, err := s.Prepared(m.ID, ack); err != nil || result.Status != core.MigrationAborted {
		t.Fatalf("abort: %+v %v", result, err)
	}
	if a, err := s.Assignment("a"); err != nil || a.Job.Generation != 1 {
		t.Fatalf("resume: %+v %v", a, err)
	}
	if _, err = s.RequestMigration(j.ID, "b", "request1", false); err != nil {
		t.Fatal(err)
	}
	if result, err := s.Migration(j.ID); err != nil || result.ID != m.ID || result.Status != core.MigrationAborted {
		t.Fatalf("retry: %+v %v", result, err)
	}
	if _, err = s.RequestMigration(j.ID, "b", "request2", false); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CancelMigration(j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RequestMigration(j.ID, "b", "request3", false); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 1, State: []byte("next")}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE migrations SET deadline=0 WHERE status='preparing'"); err != nil {
		t.Fatal(err)
	}
	if a, err := s.Assignment("a"); err != nil || a.Job.Sequence != 2 {
		t.Fatalf("timeout resume: %+v %v", a, err)
	}
	if result, err := s.Migration(j.ID); err != nil || result.Status != core.MigrationAborted {
		t.Fatalf("expire: %+v %v", result, err)
	}
}

func TestRecoveryAfterCommittedHandoff(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.Deploy(core.Module{Name: "batch", Code: []byte("test")}); err != nil {
		t.Fatal(err)
	}
	for _, node := range []string{"a", "b", "c"} {
		if err = s.Register(node); err != nil {
			t.Fatal(err)
		}
	}
	j, err := s.Submit(core.SubmitRequest{Module: "batch", Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Migrate(j.ID, "b"); err != nil {
		t.Fatal(err)
	}
	j, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, State: []byte("state")})
	if err != nil {
		t.Fatal(err)
	}
	prep, err := s.Preparation("b")
	if err != nil {
		t.Fatal(err)
	}
	ack := core.PreparedRequest{Node: "b", Generation: 1, Sequence: 1, StateDigest: j.StateDigest}
	if _, err = s.Prepared(prep.Migration.ID, ack); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CancelMigration(j.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("cancel after commit: %v", err)
	}
	s.mu.Lock()
	s.nodes["b"] = core.Node{ID: "b", LastSeen: time.Now().Add(-time.Minute)}
	s.mu.Unlock()
	if _, err = s.Recover(j.ID, "c"); err != nil {
		t.Fatal(err)
	}
	var status string
	if err = s.db.QueryRow("SELECT status FROM migrations WHERE id=?", prep.Migration.ID).Scan(&status); err != nil || status != core.MigrationRecoveryRequired {
		t.Fatalf("old handoff: %s %v", status, err)
	}
	if _, err = s.Prepared(prep.Migration.ID, ack); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale acknowledgement: %v", err)
	}
	next, err := s.Preparation("c")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Prepared(next.Migration.ID, core.PreparedRequest{Node: "c", Generation: 2, Sequence: 1, StateDigest: j.StateDigest}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Assignment("c"); err != nil {
		t.Fatal(err)
	}
	result, err := s.Commit(j.ID, core.CommitRequest{Node: "c", Generation: 3, Sequence: 1, Done: true, Result: []byte("done")})
	if err != nil || result.Owner != "c" || result.Generation != 3 || result.Status != core.Completed {
		t.Fatalf("recovered: %+v %v", result, err)
	}
}
