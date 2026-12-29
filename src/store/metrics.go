package store

import (
	"database/sql"
	"errors"
	"sort"
	"time"

	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/scheduler"
)

type observations struct {
	Commits         [5]uint64
	CommitSeconds   float64
	CheckpointBytes uint64
	Schedules       [5]uint64
}

func (s *Store) observeCommit(req core.CommitRequest, err error, elapsed time.Duration) {
	s.obsMu.Lock()
	defer s.obsMu.Unlock()
	switch {
	case errors.Is(err, ErrConflict):
		s.obs.Commits[1]++
	case errors.Is(err, ErrInvalid) || errors.Is(err, ErrNotFound):
		s.obs.Commits[2]++
	case err != nil:
		s.obs.Commits[3]++
	case req.Error != "":
		s.obs.Commits[4]++
	default:
		s.obs.Commits[0]++
		s.obs.CheckpointBytes += uint64(len(req.State))
	}
	s.obs.CommitSeconds += elapsed.Seconds()
}

func (s *Store) observeSchedule(decision *scheduler.Decision, err error) {
	s.obsMu.Lock()
	defer s.obsMu.Unlock()
	switch {
	case err != nil:
		s.obs.Schedules[4]++
	case decision == nil:
		s.obs.Schedules[0]++
	case decision.Reason == "auto":
		s.obs.Schedules[1]++
	case decision.Reason == "drain":
		s.obs.Schedules[2]++
	case decision.Reason == "recovery":
		s.obs.Schedules[3]++
	}
}

type Phase struct {
	Count   int64
	Seconds float64
}

type Metrics struct {
	Running       int64
	Completed     int64
	Failed        int64
	Checkpoints   int64
	RetainedBytes int64
	ActiveNodes   int
	Nodes         []core.Node
	Migrations    map[string]int64
	Phases        map[string]Phase
	Observations  observations
	At            time.Time
}

func (s *Store) Metrics() (Metrics, error) {
	out := Metrics{Migrations: map[string]int64{}, Phases: map[string]Phase{}}
	err := s.transaction(func(tx *sql.Tx) error {
		out.At = time.Now()
		if err := tx.QueryRow("SELECT COUNT(*) FILTER(WHERE status='running'),COUNT(*) FILTER(WHERE status='completed'),COUNT(*) FILTER(WHERE status='failed') FROM jobs").Scan(&out.Running, &out.Completed, &out.Failed); err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT COUNT(*),COALESCE(SUM(size),0) FROM checkpoints").Scan(&out.Checkpoints, &out.RetainedBytes); err != nil {
			return err
		}
		rows, err := tx.Query("SELECT status,COUNT(*) FROM migrations GROUP BY status")
		if err != nil {
			return err
		}
		for rows.Next() {
			var status string
			var count int64
			if err = rows.Scan(&status, &count); err != nil {
				rows.Close()
				return err
			}
			out.Migrations[status] = count
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, phase := range []struct{ name, start, end string }{
			{"request_to_prepare", "created_at", "preparing_at"},
			{"prepare_to_commit", "preparing_at", "committed_at"},
			{"commit_to_activation", "committed_at", "activated_at"},
			{"activation_to_resume", "activated_at", "resumed_at"},
		} {
			var p Phase
			query := "SELECT COUNT(*),COALESCE(SUM(CAST(" + phase.end + " AS REAL)-" + phase.start + "),0)/1e9 FROM migrations WHERE " + phase.start + " IS NOT NULL AND " + phase.end + ">=" + phase.start
			if err := tx.QueryRow(query).Scan(&p.Count, &p.Seconds); err != nil {
				return err
			}
			out.Phases[phase.name] = p
		}
		workers, err := s.workers(tx)
		if err != nil {
			return err
		}
		for _, w := range workers {
			node := cloneNode(w.Node)
			node.Online = s.available(node.ID)
			node.RunningJobs = w.Running
			node.ReservedJobs = w.Reserved
			if node.Online {
				out.ActiveNodes++
			}
			out.Nodes = append(out.Nodes, node)
		}
		rows, err = tx.Query(`SELECT node,SUM(running),SUM(reserved) FROM (
			SELECT owner AS node,COUNT(*) AS running,0 AS reserved FROM jobs WHERE status='running' GROUP BY owner
			UNION ALL SELECT target,0,COUNT(*) FROM jobs WHERE status='running' AND target!='' GROUP BY target
		) GROUP BY node`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var node core.Node
			if err = rows.Scan(&node.ID, &node.RunningJobs, &node.ReservedJobs); err != nil {
				return err
			}
			if _, known := s.nodes[node.ID]; !known {
				out.Nodes = append(out.Nodes, node)
			}
		}
		return rows.Err()
	})
	sort.Slice(out.Nodes, func(i, j int) bool { return out.Nodes[i].ID < out.Nodes[j].ID })
	s.obsMu.Lock()
	out.Observations = s.obs
	s.obsMu.Unlock()
	return out, err
}
