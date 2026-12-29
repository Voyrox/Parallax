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
	s.data.Nodes["a"] = core.Node{ID: "a", LastSeen: time.Now().Add(-time.Minute)}
	s.mu.Unlock()
	j, err = s.Recover(j.ID, "b")
	if err != nil || j.Generation != 2 || j.Sequence != 1 || string(j.State) != "checkpoint" {
		t.Fatalf("recovery: %+v %v", j, err)
	}
	if _, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 1}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale commit: %v", err)
	}
}
