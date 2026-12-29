package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"github.com/Voyrox/Parallax/src/core"
)

const migrationSchema = `
CREATE TABLE migrations (
    id TEXT PRIMARY KEY,
    job_id TEXT NOT NULL REFERENCES jobs(id),
    request_id TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL,
    destination TEXT NOT NULL,
    generation INTEGER NOT NULL,
    sequence INTEGER NOT NULL,
    state_digest TEXT NOT NULL,
    status TEXT NOT NULL,
    recovery INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    deadline INTEGER NOT NULL,
    error TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX migrations_request ON migrations(job_id,request_id) WHERE request_id!='';
CREATE UNIQUE INDEX migrations_active ON migrations(job_id) WHERE status IN ('requested','preparing','committed','activated');
CREATE INDEX migrations_destination ON migrations(destination,status,created_at);
`
const migrationColumns = "id,job_id,request_id,source,destination,generation,sequence,state_digest,status,recovery,created_at,updated_at,deadline,error"
const migrationReadColumns = migrationColumns + ",preparing_at,committed_at,activated_at,resumed_at"

func scanMigration(row rowScanner) (core.Migration, error) {
	var m core.Migration
	var created, updated, deadline int64
	var preparing, committed, activated, resumed sql.NullInt64
	err := row.Scan(&m.ID, &m.JobID, &m.RequestID, &m.Source, &m.Destination, &m.Generation, &m.Sequence, &m.StateDigest, &m.Status, &m.Recovery, &created, &updated, &deadline, &m.Error, &preparing, &committed, &activated, &resumed)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	m.CreatedAt = time.Unix(0, created).UTC()
	m.UpdatedAt = time.Unix(0, updated).UTC()
	m.Deadline = time.Unix(0, deadline).UTC()
	convert := func(n sql.NullInt64) *time.Time {
		if !n.Valid {
			return nil
		}
		at := time.Unix(0, n.Int64).UTC()
		return &at
	}
	m.PreparingAt = convert(preparing)
	m.CommittedAt = convert(committed)
	m.ActivatedAt = convert(activated)
	m.ResumedAt = convert(resumed)
	return m, err
}

func currentMigration(tx *sql.Tx, id string) (core.Migration, error) {
	return scanMigration(tx.QueryRow("SELECT "+migrationReadColumns+" FROM migrations WHERE job_id=? AND status IN ('requested','preparing','committed','activated')", id))
}

func saveMigration(tx *sql.Tx, m core.Migration, now time.Time) error {
	_, err := tx.Exec("UPDATE migrations SET sequence=?,state_digest=?,status=?,updated_at=?,deadline=?,error=?,preparing_at=CASE WHEN ?='preparing' THEN COALESCE(preparing_at,?) ELSE preparing_at END,committed_at=CASE WHEN ?='committed' THEN COALESCE(committed_at,?) ELSE committed_at END,resumed_at=CASE WHEN ?='completed' THEN COALESCE(resumed_at,?) ELSE resumed_at END WHERE id=?", m.Sequence, m.StateDigest, m.Status, now.UnixNano(), m.Deadline.UnixNano(), m.Error, m.Status, now.UnixNano(), m.Status, now.UnixNano(), m.Status, now.UnixNano(), m.ID)
	return err
}

func (s *Store) expire() error {
	return s.transaction(func(tx *sql.Tx) error {
		now := time.Now().UnixNano()
		if _, err := tx.Exec("UPDATE jobs SET target='' WHERE id IN (SELECT job_id FROM migrations WHERE status IN ('requested','preparing') AND deadline<=?)", now); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE migrations SET status='aborted',error='migration timeout',updated_at=? WHERE status IN ('requested','preparing') AND deadline<=?", now, now)
		return err
	})
}

func (s *Store) assignment(tx *sql.Tx, j jobRecord, node string) (core.Assignment, error) {
	var out core.Assignment
	var m core.Module
	var blob string
	if err := tx.QueryRow("SELECT name,digest,language,blob FROM modules WHERE digest=?", j.Module).Scan(&m.Name, &m.Digest, &m.Language, &blob); err != nil {
		return out, err
	}
	if !s.available(node) || !core.Supports(s.nodes[node].Languages, m.Language) {
		return out, ErrConflict
	}
	var err error
	m.Code, err = s.blobs.get(blob, core.MaxModule)
	if err != nil {
		return out, err
	}
	if core.ModuleDigest(m.Language, m.Code) != j.Module {
		return out, errors.New("corrupt module")
	}
	out.Job, err = s.hydrate(tx, j)
	out.Module = m
	return out, err
}

func (s *Store) Migrate(id, target string) (core.Job, error) {
	return s.RequestMigration(id, target, "", false)
}
func (s *Store) Recover(id, target string) (core.Job, error) {
	return s.RequestMigration(id, target, "", true)
}

func (s *Store) RequestMigration(id, target, requestID string, recovery bool) (core.Job, error) {
	var out core.Job
	if !validID(target) || (requestID != "" && !validID(requestID)) {
		return out, ErrInvalid
	}
	if err := s.expire(); err != nil {
		return out, err
	}
	err := s.transaction(func(tx *sql.Tx) error {
		return s.requestMigration(tx, id, target, requestID, recovery, &out)
	})
	return out, err
}

func (s *Store) requestMigration(tx *sql.Tx, id, target, requestID string, recovery bool, out *core.Job) error {
	j, err := scanJob(tx.QueryRow("SELECT "+jobColumns+" FROM jobs WHERE id=?", id))
	if err != nil {
		return err
	}
	previous := j
	if requestID != "" {
		existing, err := scanMigration(tx.QueryRow("SELECT "+migrationReadColumns+" FROM migrations WHERE job_id=? AND request_id=?", id, requestID))
		if err == nil {
			if existing.Destination != target || existing.Recovery != recovery {
				return ErrConflict
			}
			*out, err = s.hydrate(tx, j)
			return err
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	active, err := currentMigration(tx, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if active.ID != "" && active.Destination == target && active.Recovery == recovery {
		if requestID != "" {
			return ErrConflict
		}
		*out, err = s.hydrate(tx, j)
		return err
	}
	var language string
	if err = tx.QueryRow("SELECT language FROM modules WHERE digest=?", j.Module).Scan(&language); err != nil {
		return err
	}
	if j.Status != core.Running || j.Owner == target || !s.eligible(target, language) {
		return ErrConflict
	}
	if recovery && s.available(j.Owner) {
		return ErrConflict
	}
	if active.ID != "" {
		if !recovery {
			return ErrConflict
		}
		if active.Status == core.MigrationCommitted || active.Status == core.MigrationActivated {
			active.Status = core.MigrationRecoveryRequired
		} else {
			active.Status = core.MigrationAborted
		}
		active.Error = "superseded by expired-owner recovery"
		if err = saveMigration(tx, active, time.Now()); err != nil {
			return err
		}
	}
	random := make([]byte, 16)
	if _, err = rand.Read(random); err != nil {
		return err
	}
	now := time.Now()
	status := core.MigrationRequested
	if recovery {
		status = core.MigrationPreparing
	}
	timeout := s.policy.Config.RequestTimeout
	var preparing any
	if recovery {
		preparing = now.UnixNano()
		timeout = s.policy.Config.PrepareTimeout
	}
	_, err = tx.Exec("INSERT INTO migrations("+migrationColumns+",preparing_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)", hex.EncodeToString(random), j.ID, requestID, j.Owner, target, j.Generation, j.Sequence, j.StateDigest, status, recovery, now.UnixNano(), now.UnixNano(), now.Add(timeout).UnixNano(), "", preparing)
	if err != nil {
		return err
	}
	j.Target = target
	*out, err = s.hydrate(tx, j)
	if err != nil {
		return err
	}
	return s.updateJob(tx, j, previous)
}

func (s *Store) Migration(id string) (core.Migration, error) {
	var out core.Migration
	if err := s.expire(); err != nil {
		return out, err
	}
	err := s.transaction(func(tx *sql.Tx) error {
		var err error
		out, err = scanMigration(tx.QueryRow("SELECT "+migrationReadColumns+" FROM migrations WHERE job_id=? ORDER BY created_at DESC,id DESC LIMIT 1", id))
		return err
	})
	return out, err
}

func (s *Store) CancelMigration(id string) (core.Migration, error) {
	var out core.Migration
	if err := s.expire(); err != nil {
		return out, err
	}
	err := s.transaction(func(tx *sql.Tx) error {
		m, err := currentMigration(tx, id)
		if err != nil {
			return err
		}
		if m.Status != core.MigrationRequested && m.Status != core.MigrationPreparing {
			return ErrConflict
		}
		if _, err = tx.Exec("UPDATE jobs SET target='' WHERE id=? AND owner=? AND generation=?", id, m.Source, m.Generation); err != nil {
			return err
		}
		m.Status = core.MigrationAborted
		m.Error = "cancelled by operator"
		m.UpdatedAt = time.Now().UTC()
		out = m
		return saveMigration(tx, m, m.UpdatedAt)
	})
	return out, err
}

func (s *Store) Preparation(node string) (core.Preparation, error) {
	var out core.Preparation
	if err := s.expire(); err != nil {
		return out, err
	}
	err := s.transaction(func(tx *sql.Tx) error {
		if !s.available(node) {
			return ErrConflict
		}
		if s.nodes[node].Draining {
			return ErrNotFound
		}
		m, err := scanMigration(tx.QueryRow("SELECT "+migrationReadColumns+" FROM migrations WHERE destination=? AND status='preparing' ORDER BY created_at,id LIMIT 1", node))
		if err != nil {
			return err
		}
		j, err := scanJob(tx.QueryRow("SELECT "+jobColumns+" FROM jobs WHERE id=?", m.JobID))
		if err != nil {
			return err
		}
		if j.Owner != m.Source || j.Generation != m.Generation || j.Sequence != m.Sequence || j.StateDigest != m.StateDigest || j.Target != node || j.Status != core.Running {
			return ErrConflict
		}
		assignment, err := s.assignment(tx, j, node)
		if err != nil {
			return err
		}
		out = core.Preparation{Migration: m, Assignment: assignment}
		return nil
	})
	return out, err
}

func (s *Store) Prepared(id string, req core.PreparedRequest) (core.Migration, error) {
	var out core.Migration
	if !validID(req.Node) || len(req.Error) > 4096 {
		return out, ErrInvalid
	}
	if err := s.expire(); err != nil {
		return out, err
	}
	err := s.transaction(func(tx *sql.Tx) error {
		m, err := scanMigration(tx.QueryRow("SELECT "+migrationReadColumns+" FROM migrations WHERE id=?", id))
		if err != nil {
			return err
		}
		if m.Destination != req.Node || m.Generation != req.Generation || m.Sequence != req.Sequence || m.StateDigest != req.StateDigest {
			return ErrConflict
		}
		if m.Status == core.MigrationCommitted || m.Status == core.MigrationActivated || m.Status == core.MigrationCompleted {
			if req.Error != "" {
				return ErrConflict
			}
			out = m
			return nil
		}
		if m.Status != core.MigrationPreparing || !time.Now().Before(m.Deadline) {
			return ErrConflict
		}
		j, err := scanJob(tx.QueryRow("SELECT "+jobColumns+" FROM jobs WHERE id=?", m.JobID))
		if err != nil {
			return err
		}
		previous := j
		if j.Status != core.Running || j.Owner != m.Source || j.Generation != m.Generation || j.Sequence != m.Sequence || j.StateDigest != m.StateDigest || j.Target != m.Destination {
			return ErrConflict
		}
		if req.Error != "" {
			m.Status = core.MigrationAborted
			m.Error = req.Error
		} else {
			var language string
			if err = tx.QueryRow("SELECT language FROM modules WHERE digest=?", j.Module).Scan(&language); err != nil {
				return err
			}
			if !s.eligible(req.Node, language) {
				return ErrConflict
			}
			if _, err = s.hydrate(tx, j); err != nil {
				return err
			}
			m.Status = core.MigrationCommitted
			j.Owner = m.Destination
			j.Generation++
		}
		j.Target = ""
		m.UpdatedAt = time.Now().UTC()
		if err = s.updateJob(tx, j, previous); err != nil {
			return err
		}
		if err = saveMigration(tx, m, m.UpdatedAt); err != nil {
			return err
		}
		out, err = scanMigration(tx.QueryRow("SELECT "+migrationReadColumns+" FROM migrations WHERE id=?", m.ID))
		return err
	})
	return out, err
}
