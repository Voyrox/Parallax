package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"sort"
	"time"

	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/scheduler"
)

func (s *Store) ConfigureScheduler(config scheduler.Config) error {
	if err := config.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policy = scheduler.New(config)
	return nil
}

func (s *Store) workers(tx *sql.Tx) ([]scheduler.Worker, error) {
	counts := map[string]int{}
	reserved := map[string]int{}
	rows, err := tx.Query("SELECT owner,target,COUNT(*) FROM jobs WHERE status='running' GROUP BY owner,target")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var owner, target string
		var count int
		if err = rows.Scan(&owner, &target, &count); err != nil {
			rows.Close()
			return nil, err
		}
		counts[owner] += count
		if target != "" {
			reserved[target] += count
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	out := make([]scheduler.Worker, 0, len(s.nodes))
	for id, node := range s.nodes {
		out = append(out, scheduler.Worker{Node: node, Running: counts[id], Reserved: reserved[id]})
	}
	return out, nil
}

func (s *Store) NodeSnapshot() ([]core.Node, error) {
	if err := s.expire(); err != nil {
		return nil, err
	}
	out := []core.Node{}
	err := s.transaction(func(tx *sql.Tx) error {
		workers, err := s.workers(tx)
		if err != nil {
			return err
		}
		for _, w := range workers {
			node := cloneNode(w.Node)
			node.Online = s.available(node.ID)
			node.RunningJobs = w.Running
			node.ReservedJobs = w.Reserved
			out = append(out, node)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, err
}

func (s *Store) Schedule() (decision *scheduler.Decision, err error) {
	defer func() { s.observeSchedule(decision, err) }()
	if err = s.expire(); err != nil {
		return nil, err
	}
	err = s.transaction(func(tx *sql.Tx) error {
		workers, err := s.workers(tx)
		if err != nil {
			return err
		}
		var active int
		if err = tx.QueryRow("SELECT COUNT(*) FROM migrations WHERE status IN ('requested','preparing','committed','activated')").Scan(&active); err != nil {
			return err
		}
		decision, err = s.lifecycle(tx, workers, active)
		if err != nil {
			return err
		}
		if decision == nil && s.policy.Config.Auto {
			rows, err := tx.Query(`SELECT j.id,j.owner,m.language,c.size,
   (SELECT MIN(created_at) FROM checkpoints WHERE job_id=j.id),
   COALESCE((SELECT MAX(updated_at) FROM migrations WHERE job_id=j.id),0)
   FROM jobs j JOIN modules m ON j.module=m.digest JOIN checkpoints c ON c.job_id=j.id AND c.sequence=j.sequence
   WHERE j.status='running' AND j.target='' AND NOT EXISTS(SELECT 1 FROM migrations WHERE job_id=j.id AND status IN ('requested','preparing','committed','activated'))`)
			if err != nil {
				return err
			}
			jobs := []scheduler.Job{}
			for rows.Next() {
				var j scheduler.Job
				var first, last int64
				if err = rows.Scan(&j.ID, &j.Owner, &j.Language, &j.StateBytes, &first, &last); err != nil {
					rows.Close()
					return err
				}
				j.FirstCheckpoint = time.Unix(0, first)
				if last != 0 {
					j.LastMigration = time.Unix(0, last)
				}
				jobs = append(jobs, j)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
			decision = s.policy.Relocate(workers, jobs, time.Now(), active)
			if decision == nil {
				return nil
			}
		}
		if decision == nil {
			return nil
		}
		if decision.Reason == "" {
			decision.Reason = "auto"
		}

		var out core.Job
		random := make([]byte, 16)
		if _, err = rand.Read(random); err != nil {
			return err
		}
		decision.RequestID = decision.Reason + "-" + hex.EncodeToString(random)
		if err = s.requestMigration(tx, decision.JobID, decision.Target, decision.RequestID, decision.Reason == "recovery", &out); err != nil {
			return err
		}
		s.policy.Relocated(decision.Source)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return decision, nil
}
