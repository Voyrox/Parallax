package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/scheduler"
)

func TestAutomaticHandoff(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	config := scheduler.Default()
	config.Auto = true
	config.Placement = scheduler.Capacity
	if err = s.ConfigureScheduler(config); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Deploy(core.Module{Name: "batch", Code: []byte("module")}); err != nil {
		t.Fatal(err)
	}
	hot := &core.Resources{Scope: "host", CPUPercent: 95, MemoryAvailable: 10, MemoryTotal: 100}
	cool := &core.Resources{Scope: "host", CPUPercent: 10, MemoryAvailable: 90, MemoryTotal: 100}
	register := func() {
		t.Helper()
		if err = s.RegisterResources("a", nil, hot); err != nil {
			t.Fatal(err)
		}
		if err = s.RegisterResources("b", nil, cool); err != nil {
			t.Fatal(err)
		}
	}
	register()
	j, err := s.Submit(core.SubmitRequest{Module: "batch"})
	if err != nil || j.Owner != "b" {
		t.Fatalf("capacity placement: %+v %v", j, err)
	}
	j, err = s.Submit(core.SubmitRequest{Module: "batch", Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	j, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 0, State: []byte("state")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE checkpoints SET created_at=? WHERE job_id=?", time.Now().Add(-time.Minute).UnixNano(), j.ID); err != nil {
		t.Fatal(err)
	}
	decision, err := s.Schedule()
	if err != nil || decision != nil {
		t.Fatalf("early decision %+v %v", decision, err)
	}
	if next, err := s.Schedule(); err != nil || next != nil {
		t.Fatalf("repeat sample %+v %v", next, err)
	}
	for i := 1; i < config.Samples; i++ {
		register()
		decision, err = s.Schedule()
		if err != nil {
			t.Fatal(err)
		}
	}
	if decision == nil || decision.JobID != j.ID || decision.Target != "b" {
		t.Fatalf("automatic decision: %+v", decision)
	}
	state, err := s.Migration(j.ID)
	if err != nil || state.Status != core.MigrationRequested || !strings.HasPrefix(state.RequestID, "auto-") {
		t.Fatalf("requested: %+v %v", state, err)
	}
	nodes, err := s.NodeSnapshot()
	if err != nil || len(nodes) != 2 || nodes[1].ReservedJobs != 1 || nodes[1].RunningJobs != 1 {
		t.Fatalf("reservation: %+v %v", nodes, err)
	}
	if _, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 1, State: []byte("next")}); err != nil {
		t.Fatal(err)
	}
	prep, err := s.Preparation("b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Prepared(prep.Migration.ID, core.PreparedRequest{Node: "b", Generation: 1, Sequence: 2, StateDigest: prep.Migration.StateDigest}); err != nil {
		t.Fatal(err)
	}
	j, err = s.Job(j.ID)
	if err != nil || j.Owner != "b" || j.Generation != 2 {
		t.Fatalf("moved: %+v %v", j, err)
	}
	if _, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 2}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale commit: %v", err)
	}
}

func TestScriptCommitRejectsInvalidJSON(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.Deploy(core.Module{Name: "script", Language: "python", Code: []byte("def step(): pass")}); err != nil {
		t.Fatal(err)
	}
	if err = s.RegisterLanguages("a", []string{"python"}); err != nil {
		t.Fatal(err)
	}
	j, err := s.Submit(core.SubmitRequest{Module: "script", Input: []byte("null"), Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, State: []byte("bad")}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid state: %v", err)
	}
	if _, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, State: []byte("null"), Done: true, Result: []byte("bad")}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid result: %v", err)
	}
	j, err = s.Job(j.ID)
	if err != nil || j.Sequence != 0 {
		t.Fatalf("corrupt commit changed state: %+v %v", j, err)
	}
}
