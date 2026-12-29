package store

import (
	"errors"
	"testing"
	"time"

	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/scheduler"
)

func TestMetrics(t *testing.T) {
	dir := t.TempDir()
	s := lifecycleStore(t, dir)
	defer func() { s.Close() }()
	j, err := s.Submit(core.SubmitRequest{Module: "batch", Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	req := core.CommitRequest{Node: "a", Generation: 1, State: []byte("state")}
	if _, err = s.Commit(j.ID, req); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Commit(j.ID, req); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err = s.SetDrain("a", true); err != nil {
		t.Fatal(err)
	}
	if d, err := s.Schedule(); err != nil || d == nil || d.Reason != "drain" {
		t.Fatalf("schedule: %+v %v", d, err)
	}
	m, err := s.Metrics()
	if err != nil || m.Running != 1 || m.Checkpoints != 1 || m.RetainedBytes != 5 || m.Observations.Commits[0] != 1 || m.Observations.Commits[1] != 1 || m.Observations.CheckpointBytes != 5 || m.Observations.Schedules[2] != 1 || m.Migrations["requested"] != 1 {
		t.Fatalf("metrics: %+v %v", m, err)
	}
	if len(m.Nodes) != 3 || !m.Nodes[0].Draining || m.Nodes[0].RunningJobs != 1 || m.Nodes[1].ReservedJobs != 1 {
		t.Fatal(m.Nodes)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	m, err = s.Metrics()
	if err != nil || m.Checkpoints != 1 || m.RetainedBytes != 5 || m.Migrations["requested"] != 1 || m.Observations.Commits[0] != 0 || m.Observations.Schedules[2] != 0 {
		t.Fatalf("restart: %+v %v", m, err)
	}
	if len(m.Nodes) != 2 || m.Nodes[0].Online || m.Nodes[0].RunningJobs != 1 || m.Nodes[1].Online || m.Nodes[1].ReservedJobs != 1 {
		t.Fatal(m.Nodes)
	}
}

func TestDeadline(t *testing.T) {
	dir := t.TempDir()
	s := lifecycleStore(t, dir)
	defer func() { s.Close() }()
	config := scheduler.Default()
	config.RequestTimeout = 2 * time.Second
	config.PrepareTimeout = time.Second
	if err := s.ConfigureScheduler(config); err != nil {
		t.Fatal(err)
	}
	j, err := s.Submit(core.SubmitRequest{Module: "batch", Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Migrate(j.ID, "b"); err != nil {
		t.Fatal(err)
	}
	m, err := s.Migration(j.ID)
	if err != nil || m.Deadline.Sub(m.CreatedAt) != config.RequestTimeout {
		t.Fatal(m, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.Migration(j.ID)
	if err != nil || !next.Deadline.Equal(m.Deadline) {
		t.Fatal(next, err)
	}
	if _, err = s.db.Exec("UPDATE migrations SET deadline=0 WHERE id=?", m.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.Register("a"); err != nil {
		t.Fatal(err)
	}
	if j, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, State: []byte("ok")}); err != nil || j.Target != "" || j.Sequence != 1 {
		t.Fatal(j, err)
	}
	next, err = s.Migration(j.ID)
	if err != nil || next.Status != core.MigrationAborted {
		t.Fatal(next, err)
	}
	config.RequestTimeout = 0
	if err = s.ConfigureScheduler(config); err == nil {
		t.Fatal("invalid request timeout")
	}
	config.RequestTimeout = time.Second
	config.PrepareTimeout = time.Hour + time.Second
	if err = s.ConfigureScheduler(config); err == nil {
		t.Fatal("invalid preparation timeout")
	}
}
