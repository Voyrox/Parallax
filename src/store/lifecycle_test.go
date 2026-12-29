package store

import (
	"errors"
	"github.com/Voyrox/Parallax/src/db"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/scheduler"
)

func lifecycleStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Deploy(core.Module{Name: "batch", Code: []byte("test")}); err != nil {
		t.Fatal(err)
	}
	for _, node := range []string{"a", "b", "c"} {
		if err = s.Register(node); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestDrain(t *testing.T) {
	dir := t.TempDir()
	s := lifecycleStore(t, dir)
	job, err := s.Submit(core.SubmitRequest{Module: "batch", Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetDrain("a", true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Submit(core.SubmitRequest{Module: "batch", Node: "a"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("placed on draining node: %v", err)
	}
	if _, err = s.Migrate(job.ID, "b"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetDrain("b", true); err != nil {
		t.Fatal(err)
	}
	m, err := s.Migration(job.ID)
	if err != nil || m.Status != core.MigrationAborted {
		t.Fatalf("incoming migration not cancelled: %+v %v", m, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, id := range []string{"a", "b", "c"} {
		if err = s.Register(id); err != nil {
			t.Fatal(err)
		}
	}
	node, err := s.Join("a")
	if err != nil || !node.Draining || !node.ManualDrain {
		t.Fatalf("manual drain lost on join: %+v %v", node, err)
	}
	if _, err = s.db.Exec("UPDATE migrations SET updated_at=0"); err != nil {
		t.Fatal(err)
	}
	d, err := s.Schedule()
	if err != nil || d == nil || d.Target != "c" || d.Reason != "drain" {
		t.Fatalf("drain decision: %+v %v", d, err)
	}
	if _, err = s.Assignment("a"); err != nil {
		t.Fatal("source cannot checkpoint", err)
	}
	if _, err = s.Commit(job.ID, core.CommitRequest{Node: "a", Generation: 1, State: []byte("state")}); err != nil {
		t.Fatal(err)
	}
	prep, err := s.Preparation("c")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Prepared(prep.Migration.ID, core.PreparedRequest{Node: "c", Generation: 1, Sequence: 1, StateDigest: prep.Migration.StateDigest}); err != nil {
		t.Fatal(err)
	}
	node, err = s.NodeStatus("a")
	if err != nil || node.RunningJobs != 0 || node.ReservedJobs != 0 {
		t.Fatalf("drain incomplete: %+v %v", node, err)
	}
	if _, err = s.Assignment("c"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Commit(job.ID, core.CommitRequest{Node: "c", Generation: 2, Sequence: 1, Done: true}); err != nil {
		t.Fatal(err)
	}
	m, err = s.Migration(job.ID)
	if err != nil || m.PreparingAt == nil || m.CommittedAt == nil || m.ActivatedAt == nil || m.ResumedAt == nil || m.PreparingAt.After(*m.CommittedAt) || m.CommittedAt.After(*m.ActivatedAt) || m.ActivatedAt.After(*m.ResumedAt) {
		t.Fatalf("migration timestamps: %+v %v", m, err)
	}
	if node, err = s.SetDrain("a", false); err != nil || node.Draining {
		t.Fatalf("resume: %+v %v", node, err)
	}
}

func TestJoin(t *testing.T) {
	dir := t.TempDir()
	s := lifecycleStore(t, dir)
	if _, err := s.SelfDrain("a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Register("a"); err != nil {
		t.Fatal(err)
	}
	node, err := s.Join("a")
	if err != nil || node.Draining || node.ManualDrain {
		t.Fatalf("self-drain not cleared: %+v %v", node, err)
	}
}

func TestAutoRecovery(t *testing.T) {
	s := lifecycleStore(t, t.TempDir())
	defer s.Close()
	config := scheduler.Default()
	config.AutoRecover = true
	if err := s.ConfigureScheduler(config); err != nil {
		t.Fatal(err)
	}
	j, err := s.Submit(core.SubmitRequest{Module: "batch", Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	j, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, State: []byte("checkpoint")})
	if err != nil {
		t.Fatal(err)
	}
	expire := func(id string) {
		s.mu.Lock()
		node := s.nodes[id]
		node.LastSeen = time.Now().Add(-time.Minute)
		s.nodes[id] = node
		s.mu.Unlock()
	}
	expire("a")
	if _, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 1}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expired commit: %v", err)
	}
	if d, err := s.Schedule(); err != nil || d != nil {
		t.Fatalf("startup grace ignored: %+v %v", d, err)
	}
	s.started = time.Now().Add(-time.Minute)
	d, err := s.Schedule()
	if err != nil || d == nil || d.Target != "b" || !strings.HasPrefix(d.RequestID, "recovery-") {
		t.Fatalf("recovery: %+v %v", d, err)
	}
	prep, err := s.Preparation("b")
	if err != nil || prep.Migration.Sequence != 1 {
		t.Fatalf("checkpoint: %+v %v", prep, err)
	}
	if _, err = s.Prepared(prep.Migration.ID, core.PreparedRequest{Node: "b", Generation: 1, Sequence: 1, StateDigest: prep.Migration.StateDigest}); err != nil {
		t.Fatal(err)
	}
	expire("b")
	d, err = s.Schedule()
	if err != nil || d == nil || d.Target != "c" {
		t.Fatalf("recovery of committed handoff: %+v %v", d, err)
	}
	prep, err = s.Preparation("c")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Prepared(prep.Migration.ID, core.PreparedRequest{Node: "c", Generation: 2, Sequence: 1, StateDigest: prep.Migration.StateDigest}); err != nil {
		t.Fatal(err)
	}
	if err = s.Register("a"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 1}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale rejoined worker: %v", err)
	}
	current, err := s.Job(j.ID)
	if err != nil || current.Owner != "c" || current.Generation != 3 || string(current.State) != "checkpoint" {
		t.Fatalf("recovered progress: %+v %v", current, err)
	}
}

func TestUpgrade(t *testing.T) {
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "metadata.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = database.Exec(schema + migrationSchema + "PRAGMA user_version=2;"); err != nil {
		database.Close()
		t.Fatal(err)
	}
	if err = database.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var version int
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 3 {
		t.Fatalf("version %d: %v", version, err)
	}
	if err = s.Register("a"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetDrain("a", true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Verify(); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryRetry(t *testing.T) {
	s := lifecycleStore(t, t.TempDir())
	defer s.Close()
	config := scheduler.Default()
	config.AutoRecover = true
	if err := s.ConfigureScheduler(config); err != nil {
		t.Fatal(err)
	}
	j, err := s.Submit(core.SubmitRequest{Module: "batch", Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	s.started = time.Now().Add(-time.Minute)
	s.mu.Lock()
	a := s.nodes["a"]
	a.LastSeen = time.Now().Add(-time.Minute)
	s.nodes["a"] = a
	s.mu.Unlock()
	d, err := s.Schedule()
	if err != nil || d == nil || d.Target != "b" {
		t.Fatalf("initial: %+v %v", d, err)
	}
	prep, err := s.Preparation("b")
	if err != nil || prep.Migration.Sequence != 0 {
		t.Fatalf("sequence zero: %+v %v", prep, err)
	}
	if _, err = s.Prepared(prep.Migration.ID, core.PreparedRequest{Node: "b", Generation: 1, Error: "incompatible"}); err != nil {
		t.Fatal(err)
	}
	if d, err = s.Schedule(); err != nil || d != nil {
		t.Fatalf("backoff ignored: %+v %v", d, err)
	}
	if _, err = s.db.Exec("UPDATE migrations SET updated_at=? WHERE job_id=?", time.Now().Add(-config.RecoveryBackoff-time.Second).UnixNano(), j.ID); err != nil {
		t.Fatal(err)
	}
	d, err = s.Schedule()
	if err != nil || d == nil || d.Target != "c" {
		t.Fatalf("retry selected failed target: %+v %v", d, err)
	}
}
