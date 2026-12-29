package store

import (
	"errors"
	"strconv"
	"testing"

	"github.com/Voyrox/Parallax/src/core"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestHandoffSQLiteFull(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	j := testJob(t, s)
	if err = s.Register("b"); err != nil {
		t.Fatal(err)
	}
	var ack core.PreparedRequest
	var migrationID string
	phases := []struct {
		name   string
		event  string
		status string
		run    func() error
	}{
		{"request", "INSERT", core.MigrationRequested, func() error {
			_, err := s.RequestMigration(j.ID, "b", "test-request", false)
			return err
		}},
		{"prepare", "UPDATE", core.MigrationPreparing, func() error {
			_, err := s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, State: []byte("safe point")})
			return err
		}},
		{"ownership transfer", "UPDATE", core.MigrationCommitted, func() error {
			_, err := s.Prepared(migrationID, ack)
			return err
		}},
		{"activation", "UPDATE", core.MigrationActivated, func() error {
			_, err := s.Assignment("b")
			return err
		}},
		{"destination commit", "UPDATE", core.MigrationCompleted, func() error {
			_, err := s.Commit(j.ID, core.CommitRequest{Node: "b", Generation: 2, Sequence: 1, State: []byte("resumed"), Done: true, Result: []byte("correct")})
			return err
		}},
	}
	if _, err = s.db.Exec("CREATE TABLE handoff_space_probe (payload BLOB)"); err != nil {
		t.Fatal(err)
	}
	var previous string
	for _, phase := range phases {
		t.Run(phase.name, func(t *testing.T) {
			before, err := s.Job(j.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.db.Exec("CREATE TRIGGER handoff_full BEFORE " + phase.event + " ON migrations BEGIN INSERT INTO handoff_space_probe VALUES(zeroblob(1048576)); END"); err != nil {
				t.Fatal(err)
			}
			var pages int
			if err = s.db.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
				t.Fatal(err)
			}
			if _, err = s.db.Exec("PRAGMA max_page_count=" + strconv.Itoa(pages)); err != nil {
				t.Fatal(err)
			}
			var full *sqlite.Error
			if err = phase.run(); !errors.As(err, &full) || full.Code() != sqlite3.SQLITE_FULL {
				t.Fatalf("expected SQLite full, got %v", err)
			}
			after, err := s.Job(j.ID)
			if err != nil || after.Owner != before.Owner || after.Generation != before.Generation ||
				after.Sequence != before.Sequence || after.StateDigest != before.StateDigest || after.Target != before.Target ||
				after.Status != before.Status {
				t.Fatalf("partially published job: before=%+v after=%+v err=%v", before, after, err)
			}
			m, err := s.Migration(j.ID)
			if previous == "" {
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("expected no migration, got %+v / %v", m, err)
				}
			} else if err != nil || m.Status != previous {
				t.Fatalf("partially published migration: %+v / %v", m, err)
			}
			if _, err = s.db.Exec("DROP TRIGGER handoff_full"); err != nil {
				t.Fatal(err)
			}
			if _, err = s.db.Exec("PRAGMA max_page_count=1073741823"); err != nil {
				t.Fatal(err)
			}
			if err = phase.run(); err != nil {
				t.Fatal(err)
			}
			m, err = s.Migration(j.ID)
			if err != nil || m.Status != phase.status {
				t.Fatalf("retry did not advance to %q: %+v / %v", phase.status, m, err)
			}
			previous = m.Status
			if m.Status == core.MigrationPreparing {
				migrationID = m.ID
				ack = core.PreparedRequest{Node: "b", Generation: m.Generation, Sequence: m.Sequence, StateDigest: m.StateDigest}
			}
		})
		if t.Failed() {
			return
		}
	}
	final, err := s.Job(j.ID)
	if err != nil || final.Status != core.Completed || final.Owner != "b" ||
		final.Generation != 2 || final.Sequence != 2 || string(final.Result) != "correct" {
		t.Fatalf("invalid final state: %+v / %v", final, err)
	}
	if _, err = s.Verify(); err != nil {
		t.Fatal(err)
	}
}
