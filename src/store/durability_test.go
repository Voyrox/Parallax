package store

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/Voyrox/Parallax/src/core"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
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

func TestGC(t *testing.T) {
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

func TestBlobFailure(t *testing.T) {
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

func TestSQLiteFullDuringCheckpoint(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	j := testJob(t, s)
	for _, query := range []string{
		"CREATE TABLE space_probe (payload BLOB)",
		"CREATE TRIGGER fill_disk BEFORE UPDATE ON jobs BEGIN INSERT INTO space_probe VALUES (zeroblob(1048576)); END",
	} {
		if _, err = s.db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	var pageCount int
	if err = s.db.QueryRow("PRAGMA page_count").Scan(&pageCount); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("PRAGMA max_page_count=" + strconv.Itoa(pageCount)); err != nil {
		t.Fatal(err)
	}
	req := core.CommitRequest{Node: "a", Generation: 1, State: []byte("retryable checkpoint")}
	_, err = s.Commit(j.ID, req)
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.Code() != sqlite3.SQLITE_FULL {
		t.Fatalf("expected SQLITE_FULL, got %v", err)
	}
	current, err := s.Job(j.ID)
	if err != nil || current.Sequence != 0 || current.StateDigest != "" {
		t.Fatalf("failed commit changed job: %+v %v", current, err)
	}
	verification, err := s.Verify()
	if err != nil || verification.Checkpoints != 0 {
		t.Fatalf("failed commit left a checkpoint: %+v %v", verification, err)
	}
	if _, err = s.db.Exec("DROP TRIGGER fill_disk"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("PRAGMA max_page_count=1073741823"); err != nil {
		t.Fatal(err)
	}
	current, err = s.Commit(j.ID, req)
	if err != nil || current.Sequence != 1 || string(current.State) != string(req.State) {
		t.Fatalf("retry failed: %+v %v", current, err)
	}
}

func TestCheckpointAbruptExit(t *testing.T) {
	const beforeCommitExit = 42
	const afterCommitExit = 43
	const state = "checkpoint across process exit"
	if dir := os.Getenv("PARALLAX_TEST_CRASH_DIR"); dir != "" {
		if err := sqlite.RegisterScalarFunction("exit_before_commit", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			os.Exit(beforeCommitExit)
			return nil, nil
		}); err != nil {
			t.Fatal(err)
		}
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		j := testJob(t, s)
		if err := os.WriteFile(filepath.Join(dir, "job-id"), []byte(j.ID), 0600); err != nil {
			t.Fatal(err)
		}
		if os.Getenv("PARALLAX_TEST_CRASH_BEFORE") == "true" {
			if _, err := s.db.Exec("CREATE TEMP TRIGGER crash BEFORE UPDATE ON jobs BEGIN SELECT exit_before_commit(); END"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, State: []byte(state)}); err != nil {
			t.Fatal(err)
		}
		os.Exit(afterCommitExit)
	}

	for _, tc := range []struct {
		name     string
		before   string
		exitCode int
		sequence uint64
		state    string
	}{
		{"before SQLite commit", "true", beforeCommitExit, 0, ""},
		{"after SQLite commit", "false", afterCommitExit, 1, state},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=^TestCheckpointAbruptExit$")
			cmd.Env = append(os.Environ(), "PARALLAX_TEST_CRASH_DIR="+dir, "PARALLAX_TEST_CRASH_BEFORE="+tc.before)
			output, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != tc.exitCode {
				t.Fatalf("subprocess: %v\n%s", err, output)
			}
			id, err := os.ReadFile(filepath.Join(dir, "job-id"))
			if err != nil {
				t.Fatal(err)
			}
			s, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			j, err := s.Job(string(id))
			if err != nil || j.Owner != "a" || j.Generation != 1 || j.Sequence != tc.sequence || string(j.State) != tc.state {
				t.Fatalf("job after restart: %+v %v", j, err)
			}
			verification, err := s.Verify()
			if err != nil || verification.Checkpoints != int(tc.sequence) {
				t.Fatalf("verification: %+v %v", verification, err)
			}
		})
	}
}

func TestLegacy(t *testing.T) {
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
