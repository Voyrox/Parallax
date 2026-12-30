package store

import (
	"database/sql"
	"sort"
	"time"

	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/scheduler"
)

const lifecycleSchema = `
CREATE TABLE draining_nodes (id TEXT PRIMARY KEY, manual INTEGER NOT NULL CHECK(manual IN (0,1)));
ALTER TABLE migrations ADD COLUMN preparing_at INTEGER;
ALTER TABLE migrations ADD COLUMN committed_at INTEGER;
ALTER TABLE migrations ADD COLUMN activated_at INTEGER;
ALTER TABLE migrations ADD COLUMN resumed_at INTEGER;
CREATE INDEX migrations_history ON migrations(job_id,updated_at);
`

func (s *Store) NodeStatus(id string) (core.Node, error) {
	if !validID(id) {
		return core.Node{}, ErrInvalid
	}
	if err := s.expire(); err != nil {
		return core.Node{}, err
	}
	var out core.Node
	err := s.transaction(func(tx *sql.Tx) error {
		var err error
		out, err = s.nodeStatus(tx, id)
		return err
	})
	return out, err
}

func (s *Store) nodeStatus(tx *sql.Tx, id string) (core.Node, error) {
	node, ok := s.nodes[id]
	if !ok {
		return core.Node{}, ErrNotFound
	}
	node = cloneNode(node)
	node.Online = s.available(id)
	if err := tx.QueryRow("SELECT COUNT(*) FILTER(WHERE owner=?),COUNT(*) FILTER(WHERE target=?) FROM jobs WHERE status='running'", id, id).Scan(&node.RunningJobs, &node.ReservedJobs); err != nil {
		return core.Node{}, err
	}
	return node, nil
}

func (s *Store) SetDrain(id string, draining bool) (core.Node, error) {
	return s.setDrain(id, draining, true, false)
}
func (s *Store) SelfDrain(id string) (core.Node, error) { return s.setDrain(id, true, false, false) }
func (s *Store) Join(id string) (core.Node, error)      { return s.setDrain(id, false, false, true) }

func (s *Store) setDrain(id string, draining, manual, onlySelf bool) (core.Node, error) {
	if !validID(id) {
		return core.Node{}, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	node, ok := s.nodes[id]
	if !ok {
		return core.Node{}, ErrNotFound
	}
	tx, err := s.db.Begin()
	if err != nil {
		return core.Node{}, err
	}
	defer tx.Rollback()
	if onlySelf && node.ManualDrain {
		return s.nodeStatus(tx, id)
	}
	manual = draining && (manual || node.ManualDrain)
	if draining {
		if _, err = tx.Exec("INSERT INTO draining_nodes(id,manual) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET manual=excluded.manual", id, manual); err != nil {
			return core.Node{}, err
		}
		if _, err = tx.Exec("UPDATE jobs SET target='' WHERE id IN (SELECT job_id FROM migrations WHERE destination=? AND status IN ('requested','preparing'))", id); err != nil {
			return core.Node{}, err
		}
		if _, err = tx.Exec("UPDATE migrations SET status='aborted',error='destination draining',updated_at=? WHERE destination=? AND status IN ('requested','preparing')", time.Now().UnixNano(), id); err != nil {
			return core.Node{}, err
		}
	} else {
		if _, err = tx.Exec("DELETE FROM draining_nodes WHERE id=?", id); err != nil {
			return core.Node{}, err
		}
	}
	out, err := s.nodeStatus(tx, id)
	if err != nil {
		return core.Node{}, err
	}
	if err = tx.Commit(); err != nil {
		return core.Node{}, err
	}
	node.Draining = draining
	node.ManualDrain = manual
	s.nodes[id] = node
	out.Draining = draining
	out.ManualDrain = manual
	return out, nil
}

type lifecycleJob struct {
	id, owner, language                  string
	activeID, activeStatus, activeTarget string
	recovery                             bool
	lastAbort                            int64
}

func (s *Store) lifecycle(tx *sql.Tx, workers []scheduler.Worker, active int) (*scheduler.Decision, error) {
	now := time.Now()
	if !s.policy.Config.AutoRecover {
		draining := false
		for _, w := range workers {
			if w.Node.Draining && w.Running > 0 {
				draining = true
				break
			}
		}
		if !draining {
			return nil, nil
		}
	}
	rows, err := tx.Query(`SELECT j.id,j.owner,m.language,COALESCE(a.id,''),COALESCE(a.status,''),COALESCE(a.destination,''),COALESCE(a.recovery,0),
 COALESCE((SELECT MAX(updated_at) FROM migrations WHERE job_id=j.id AND status='aborted'),0)
 FROM jobs j JOIN modules m ON m.digest=j.module LEFT JOIN migrations a ON a.job_id=j.id AND a.status IN ('requested','preparing','committed','activated')
 WHERE j.status='running' ORDER BY j.id`)
	if err != nil {
		return nil, err
	}
	jobs := []lifecycleJob{}
	for rows.Next() {
		var j lifecycleJob
		if err = rows.Scan(&j.id, &j.owner, &j.language, &j.activeID, &j.activeStatus, &j.activeTarget, &j.recovery, &j.lastAbort); err != nil {
			rows.Close()
			return nil, err
		}
		jobs = append(jobs, j)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	sort.Slice(workers, func(i, j int) bool {
		a, b := workers[i], workers[j]
		if a.Running+a.Reserved == b.Running+b.Reserved {
			return a.Node.ID < b.Node.ID
		}
		return a.Running+a.Reserved < b.Running+b.Reserved
	})
	for _, recovering := range []bool{true, false} {
		for _, j := range jobs {
			online := s.available(j.owner)
			if recovering {
				if !s.policy.Config.AutoRecover || online || now.Sub(s.started) < s.policy.Config.HeartbeatTTL {
					continue
				}
				if j.activeStatus == core.MigrationPreparing && s.eligible(j.activeTarget, j.language) {
					continue
				}
			} else {
				if !online || !s.nodes[j.owner].Draining || j.activeID != "" {
					continue
				}
			}
			if j.activeID == "" && active >= s.policy.Config.Budget {
				continue
			}
			if j.lastAbort != 0 && now.Sub(time.Unix(0, j.lastAbort)) < s.policy.Config.RecoveryBackoff {
				continue
			}
			for _, w := range workers {
				id := w.Node.ID
				if id == j.owner || !s.eligible(id, j.language) {
					continue
				}
				if j.activeStatus == core.MigrationPreparing && j.recovery && id == j.activeTarget {
					continue
				}
				var rejected int
				err = tx.QueryRow("SELECT COUNT(*) FROM migrations WHERE job_id=? AND destination=? AND status='aborted' AND updated_at>?", j.id, id, now.Add(-3*s.policy.Config.RecoveryBackoff).UnixNano()).Scan(&rejected)
				if err != nil {
					return nil, err
				}
				if rejected > 0 {
					continue
				}
				reason := "drain"
				if recovering {
					reason = "recovery"
				}
				return &scheduler.Decision{JobID: j.id, Source: j.owner, Target: id, Reason: reason}, nil
			}
		}
	}
	return nil, nil
}
