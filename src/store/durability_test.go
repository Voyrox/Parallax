package store

import (
	"encoding/json"
	"github.com/Voyrox/Parallax/src/core"
	"os"
	"path/filepath"
	"testing"
)

func testJob(t *testing.T, s *Store) core.Job {
	t.Helper()
	if _, err := s.Deploy(core.Module{Name: "batch", Code: []byte("module")}); err != nil {
		t.Fatal(err)
	}
	if err := s.Register("a"); err != nil {
		t.Fatal(err)
	}
	j, err := s.Submit(core.SubmitRequest{Module: "batch", Input: []byte("input"), Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestCheckpointAtomicityAndGC(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	j := testJob(t, s)
	if _, err = s.db.Exec("CREATE TRIGGER fail_commit BEFORE UPDATE ON jobs BEGIN SELECT RAISE(ABORT,'injected'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, State: []byte("orphan")}); err == nil {
		t.Fatal("injected failure accepted")
	}
	current, err := s.Job(j.ID)
	if err != nil || current.Sequence != 0 {
		t.Fatalf("partial commit: %+v %v", current, err)
	}
	var count int
	if err = s.db.QueryRow("SELECT COUNT(*) FROM checkpoints").Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial checkpoint: %d %v", count, err)
	}
	if _, err = s.db.Exec("DROP TRIGGER fail_commit"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		j, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: uint64(i), State: []byte{byte(i)}})
		if err != nil {
			t.Fatal(err)
		}
	}
	result, err := s.GC(1)
	if err != nil || result.Checkpoints != 2 || result.Blobs != 3 {
		t.Fatalf("GC: %+v %v", result, err)
	}
	verification, err := s.Verify()
	if err != nil || verification.Checkpoints != 1 || verification.Jobs != 1 {
		t.Fatalf("verify: %+v %v", verification, err)
	}
	current, err = s.Job(j.ID)
	if err != nil || current.Sequence != 3 || len(current.State) != 1 || current.State[0] != 2 {
		t.Fatalf("latest checkpoint missing: %+v %v", current, err)
	}
	if err = os.WriteFile(filepath.Join(dir, "blobs", j.StateDigest), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Assignment("a"); err == nil {
		t.Fatal("corrupt checkpoint accepted")
	}
	if _, err = s.Verify(); err == nil {
		t.Fatal("offline verification accepted corruption")
	}
}

func TestBlobFailureCannotPublishMetadata(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	j := testJob(t, s)
	digest := core.Digest([]byte("new state"))
	if err = os.Mkdir(filepath.Join(s.blobs.dir, digest), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, State: []byte("new state")}); err == nil {
		t.Fatal("failed blob write committed")
	}
	j, err = s.Job(j.ID)
	if err != nil || j.Sequence != 0 {
		t.Fatalf("partial metadata: %+v %v", j, err)
	}
}

func TestLegacyImportAndRestart(t *testing.T) {
	dir := t.TempDir()
	m := core.Module{Name: "old", Code: []byte("module")}
	m.Digest = core.Digest(m.Code)
	j := core.Job{ID: "job", Module: m.Digest, Input: []byte("input"), InputDigest: core.Digest([]byte("input")), Owner: "b", Generation: 2, Sequence: 1, Status: core.Running, State: []byte("state"), StateDigest: core.Digest([]byte("state"))}
	raw, err := json.Marshal(legacyState{Modules: map[string]core.Module{m.Digest: m}, Names: map[string]string{"old": m.Digest}, Jobs: map[string]core.Job{j.ID: j}, Nodes: map[string]core.Node{}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "state.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Register("b"); err != nil {
		t.Fatal(err)
	}
	j, err = s.Commit(j.ID, core.CommitRequest{Node: "b", Generation: 2, Sequence: 1, State: []byte("next"), Done: true, Result: []byte("result")})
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
	j, err = s.Job(j.ID)
	if err != nil || j.Sequence != 2 || j.Generation != 2 || string(j.Result) != "result" {
		t.Fatalf("restart: %+v %v", j, err)
	}
	if _, err = os.Stat(filepath.Join(dir, "state.json")); err != nil {
		t.Fatal("legacy backup lost")
	}
}
