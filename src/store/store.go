package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/db"
	"github.com/Voyrox/Parallax/src/scheduler"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("ownership or state conflict")
	ErrInvalid  = errors.New("invalid request")
)

const schema = `
CREATE TABLE modules (
    digest TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    language TEXT NOT NULL,
    blob TEXT NOT NULL
);
CREATE TABLE names (
    name TEXT PRIMARY KEY,
    digest TEXT NOT NULL REFERENCES modules(digest)
);
CREATE TABLE jobs (
    id TEXT PRIMARY KEY,
    module TEXT NOT NULL REFERENCES modules(digest),
    input_digest TEXT NOT NULL,
    owner TEXT NOT NULL,
    generation INTEGER NOT NULL CHECK(generation > 0),
    sequence INTEGER NOT NULL CHECK(sequence >= 0),
    status TEXT NOT NULL CHECK(status IN ('running','completed','failed')),
    target TEXT NOT NULL DEFAULT '',
    state_digest TEXT NOT NULL DEFAULT '',
    result_digest TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX jobs_owner ON jobs(owner,status,sequence,id);
CREATE TABLE checkpoints (
    job_id TEXT NOT NULL REFERENCES jobs(id),
    sequence INTEGER NOT NULL,
    generation INTEGER NOT NULL,
    module TEXT NOT NULL,
    input_digest TEXT NOT NULL,
    version INTEGER NOT NULL,
    digest TEXT NOT NULL,
    size INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY(job_id,sequence)
);
`

const jobColumns = "id,module,input_digest,owner,generation,sequence,status,target,state_digest,result_digest,error"

type legacyState struct {
	Modules map[string]core.Module `json:"modules"`
	Names   map[string]string      `json:"names"`
	Jobs    map[string]core.Job    `json:"jobs"`
	Nodes   map[string]core.Node   `json:"nodes"`
}

type Store struct {
	mu      sync.Mutex
	db      *sql.DB
	lock    *os.File
	blobs   blobs
	nodes   map[string]core.Node
	policy  *scheduler.Policy
	started time.Time
	obsMu   sync.Mutex
	obs     observations
}

type rowScanner interface{ Scan(...any) error }

type jobRecord struct {
	core.Job
	resultDigest string
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("data directory already in use: %w", err)
	}
	s := &Store{lock: lock, blobs: blobs{dir: filepath.Join(dir, "blobs")}, nodes: map[string]core.Node{}, policy: scheduler.New(scheduler.Default()), started: time.Now()}
	fail := func(err error) (*Store, error) { s.Close(); return nil, err }
	if err = os.MkdirAll(s.blobs.dir, 0700); err != nil {
		return fail(err)
	}
	if err = syncDir(dir); err != nil {
		return fail(err)
	}
	s.db, err = db.Open(filepath.Join(dir, "metadata.sqlite"))
	if err != nil {
		return fail(err)
	}
	var version int
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fail(err)
	}
	if version == 0 {
		tx, err := s.db.Begin()
		if err != nil {
			return fail(err)
		}
		if _, err = tx.Exec(schema); err == nil {
			err = s.importLegacy(tx, filepath.Join(dir, "state.json"))
		}
		if err == nil {
			_, err = tx.Exec("PRAGMA user_version=1")
		}
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
		if err != nil {
			return fail(err)
		}
	} else if version != 1 && version != 2 && version != 3 {
		return fail(fmt.Errorf("unsupported metadata schema version %d", version))
	}
	if version < 2 {
		tx, err := s.db.Begin()
		if err != nil {
			return fail(err)
		}
		if _, err = tx.Exec(migrationSchema); err == nil {
			_, err = tx.Exec("UPDATE jobs SET target='' WHERE target!=''")
		}
		if err == nil {
			_, err = tx.Exec("PRAGMA user_version=2")
		}
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
		if err != nil {
			return fail(err)
		}
	}
	if version < 3 {
		tx, err := s.db.Begin()
		if err != nil {
			return fail(err)
		}
		if _, err = tx.Exec(lifecycleSchema); err == nil {
			_, err = tx.Exec("PRAGMA user_version=3")
		}
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
		if err != nil {
			return fail(err)
		}
	}
	rows, err := s.db.Query("SELECT id,manual FROM draining_nodes")
	if err != nil {
		return fail(err)
	}
	for rows.Next() {
		var id string
		var manual bool
		if err = rows.Scan(&id, &manual); err != nil {
			rows.Close()
			return fail(err)
		}
		s.nodes[id] = core.Node{ID: id, Draining: true, ManualDrain: manual}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fail(err)
	}
	if err = syncDir(dir); err != nil {
		return fail(err)
	}
	return s, nil
}

func (s *Store) Close() error {
	var err error
	if s.db != nil {
		err = s.db.Close()
	}
	return errors.Join(err, s.lock.Close())
}

func validID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

func (s *Store) transaction(fn func(*sql.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) putModule(tx *sql.Tx, m core.Module) error {
	blob, err := s.blobs.put(m.Code, core.MaxModule)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO modules(digest,name,language,blob) VALUES(?,?,?,?) ON CONFLICT(digest) DO UPDATE SET name=excluded.name", m.Digest, m.Name, m.Language, blob)
	return err
}

func (s *Store) Deploy(m core.Module) (core.Module, error) {
	if !validID(m.Name) || !core.ValidLanguage(m.Language) || len(m.Code) == 0 || len(m.Code) > core.MaxModule {
		return core.Module{}, ErrInvalid
	}
	m.Language = core.Language(m.Language)
	m.Digest = core.ModuleDigest(m.Language, m.Code)
	err := s.transaction(func(tx *sql.Tx) error {
		if err := s.putModule(tx, m); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO names(name,digest) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET digest=excluded.digest", m.Name, m.Digest)
		return err
	})
	m.Code = nil
	return m, err
}

func (s *Store) Register(id string) error { return s.RegisterLanguages(id, nil) }

func (s *Store) RegisterLanguages(id string, languages []string) error {
	return s.RegisterResources(id, languages, nil)
}

func (s *Store) RegisterResources(id string, languages []string, resources *core.Resources) error {
	if !validID(id) || len(languages) > 4 || resources != nil && !scheduler.ValidResources(*resources) {
		return ErrInvalid
	}
	for _, language := range languages {
		if language == "" || !core.ValidLanguage(language) {
			return ErrInvalid
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	node := s.nodes[id]
	node.ID = id
	node.LastSeen = now
	node.Languages = append([]string(nil), languages...)
	if resources != nil {
		copy := *resources
		node.Resources = &copy
		node.ResourceAt = &now
	}
	s.nodes[id] = node
	return nil
}

func (s *Store) available(id string) bool {
	node, ok := s.nodes[id]
	return ok && time.Since(node.LastSeen) < s.policy.Config.HeartbeatTTL
}

func (s *Store) eligible(id, language string) bool {
	return s.available(id) && !s.nodes[id].Draining && core.Supports(s.nodes[id].Languages, language)
}

func cloneNode(node core.Node) core.Node {
	node.Languages = append([]string(nil), node.Languages...)
	if node.Resources != nil {
		r := *node.Resources
		node.Resources = &r
	}
	if node.ResourceAt != nil {
		at := *node.ResourceAt
		node.ResourceAt = &at
	}
	return node
}

func (s *Store) Nodes() []core.Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]core.Node, 0, len(s.nodes))
	for _, node := range s.nodes {
		out = append(out, cloneNode(node))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func scanJob(row rowScanner) (jobRecord, error) {
	var j jobRecord
	err := row.Scan(&j.ID, &j.Module, &j.InputDigest, &j.Owner, &j.Generation, &j.Sequence, &j.Status, &j.Target, &j.StateDigest, &j.resultDigest, &j.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrNotFound
	}
	return j, err
}

func (s *Store) hydrate(tx *sql.Tx, j jobRecord) (core.Job, error) {
	var err error
	j.Input, err = s.blobs.get(j.InputDigest, core.MaxInput)
	if err != nil {
		return core.Job{}, err
	}
	if j.Sequence > 0 {
		var module, input, digest string
		var version, size int
		var generation uint64
		err = tx.QueryRow("SELECT module,input_digest,version,digest,size,generation FROM checkpoints WHERE job_id=? AND sequence=?", j.ID, j.Sequence).Scan(&module, &input, &version, &digest, &size, &generation)
		if err != nil {
			return core.Job{}, err
		}
		if version != 1 || module != j.Module || input != j.InputDigest || digest != j.StateDigest || size < 0 || size > core.MaxState || generation == 0 || generation > j.Generation {
			return core.Job{}, errors.New("invalid checkpoint metadata")
		}
		j.State, err = s.blobs.get(digest, core.MaxState)
		if err != nil {
			return core.Job{}, err
		}
		if len(j.State) != size {
			return core.Job{}, errors.New("checkpoint size mismatch")
		}
	}
	if j.resultDigest != "" {
		j.Result, err = s.blobs.get(j.resultDigest, core.MaxResult)
		if err != nil {
			return core.Job{}, err
		}
	}
	return j.Job, nil
}

func (s *Store) insertJob(tx *sql.Tx, j jobRecord) error {
	_, err := tx.Exec("INSERT INTO jobs("+jobColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?)", j.ID, j.Module, j.InputDigest, j.Owner, j.Generation, j.Sequence, j.Status, j.Target, j.StateDigest, j.resultDigest, j.Error)
	return err
}

func (s *Store) checkpoint(tx *sql.Tx, j jobRecord, generation uint64) error {
	_, err := tx.Exec("INSERT INTO checkpoints(job_id,sequence,generation,module,input_digest,version,digest,size,created_at) VALUES(?,?,?,?,?,1,?,?,?)", j.ID, j.Sequence, generation, j.Module, j.InputDigest, j.StateDigest, len(j.State), time.Now().UnixNano())
	return err
}

func (s *Store) updateJob(tx *sql.Tx, j, previous jobRecord) error {
	result, err := tx.Exec("UPDATE jobs SET owner=?,generation=?,sequence=?,status=?,target=?,state_digest=?,result_digest=?,error=? WHERE id=? AND owner=? AND generation=? AND sequence=? AND status=?", j.Owner, j.Generation, j.Sequence, j.Status, j.Target, j.StateDigest, j.resultDigest, j.Error, j.ID, previous.Owner, previous.Generation, previous.Sequence, previous.Status)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrConflict
	}
	return nil
}

func (s *Store) Submit(req core.SubmitRequest) (core.Job, error) {
	if len(req.Input) > core.MaxInput {
		return core.Job{}, ErrInvalid
	}
	if err := s.expire(); err != nil {
		return core.Job{}, err
	}
	var out core.Job
	err := s.transaction(func(tx *sql.Tx) error {
		var digest, language string
		err := tx.QueryRow("SELECT digest,language FROM modules WHERE digest=COALESCE((SELECT digest FROM names WHERE name=?),?)", req.Module, req.Module).Scan(&digest, &language)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if language != core.LanguageWasm && !json.Valid(req.Input) {
			return fmt.Errorf("%w: script input must be JSON", ErrInvalid)
		}
		owner := req.Node
		if owner == "" {
			workers, err := s.workers(tx)
			if err != nil {
				return err
			}
			owner = s.policy.Place(workers, language, time.Now())
		}
		if !s.eligible(owner, language) {
			return fmt.Errorf("%w: no available worker", ErrConflict)
		}
		id := make([]byte, 16)
		if _, err = rand.Read(id); err != nil {
			return err
		}
		blob, err := s.blobs.put(req.Input, core.MaxInput)
		if err != nil {
			return err
		}
		out = core.Job{ID: hex.EncodeToString(id), Module: digest, Input: req.Input, InputDigest: blob, Owner: owner, Generation: 1, Status: core.Running}
		if err = s.insertJob(tx, jobRecord{Job: out}); err != nil {
			return err
		}
		if req.Node == "" {
			s.policy.Placed(owner)
		}
		return nil
	})
	return out, err
}

func (s *Store) Job(id string) (core.Job, error) {
	if err := s.expire(); err != nil {
		return core.Job{}, err
	}
	var out core.Job
	err := s.transaction(func(tx *sql.Tx) error {
		j, err := scanJob(tx.QueryRow("SELECT "+jobColumns+" FROM jobs WHERE id=?", id))
		if err != nil {
			return err
		}
		out, err = s.hydrate(tx, j)
		return err
	})
	return out, err
}

func (s *Store) Assignment(node string) (core.Assignment, error) {
	if err := s.expire(); err != nil {
		return core.Assignment{}, err
	}
	var out core.Assignment
	err := s.transaction(func(tx *sql.Tx) error {
		if !s.available(node) {
			return ErrConflict
		}
		j, err := scanJob(tx.QueryRow("SELECT "+jobColumns+" FROM jobs WHERE owner=? AND status='running' AND NOT EXISTS(SELECT 1 FROM migrations m WHERE m.job_id=jobs.id AND m.status='preparing') ORDER BY sequence,id LIMIT 1", node))
		if err != nil {
			return err
		}
		out, err = s.assignment(tx, j, node)
		if err != nil {
			return err
		}
		_, err = tx.Exec("UPDATE migrations SET status='activated',updated_at=?,activated_at=? WHERE job_id=? AND status='committed' AND destination=? AND generation+1=?", time.Now().UnixNano(), time.Now().UnixNano(), j.ID, node, j.Generation)
		return err
	})
	return out, err
}

func (s *Store) Commit(id string, req core.CommitRequest) (result core.Job, err error) {
	start := time.Now()
	defer func() { s.observeCommit(req, err, time.Since(start)) }()
	if err := s.expire(); err != nil {
		return core.Job{}, err
	}
	if len(req.State) > core.MaxState || len(req.Result) > core.MaxResult || len(req.Error) > 4096 || req.Done && req.Error != "" {
		return core.Job{}, ErrInvalid
	}
	var out core.Job
	err = s.transaction(func(tx *sql.Tx) error {
		j, err := scanJob(tx.QueryRow("SELECT "+jobColumns+" FROM jobs WHERE id=?", id))
		if err != nil {
			return err
		}
		previous := j
		if !s.available(req.Node) || j.Status != core.Running || j.Owner != req.Node || j.Generation != req.Generation || j.Sequence != req.Sequence {
			return ErrConflict
		}
		active, err := currentMigration(tx, j.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if active.Status == core.MigrationPreparing {
			return ErrConflict
		}
		if active.Status == core.MigrationCommitted {
			return ErrConflict
		}
		if _, err = s.hydrate(tx, j); err != nil {
			return err
		}
		if req.Error == "" {
			var language string
			if err = tx.QueryRow("SELECT language FROM modules WHERE digest=?", j.Module).Scan(&language); err != nil {
				return err
			}
			if language != core.LanguageWasm && (!json.Valid(req.State) || req.Done && !json.Valid(req.Result)) {
				return fmt.Errorf("%w: script checkpoint and result must be JSON", ErrInvalid)
			}
		}
		if req.Error != "" {
			j.Status = core.Failed
			j.Error = req.Error
		} else {
			j.Sequence++
			j.State = req.State
			j.StateDigest, err = s.blobs.put(req.State, core.MaxState)
			if err != nil {
				return err
			}
			if err = s.checkpoint(tx, j, j.Generation); err != nil {
				return err
			}
			if req.Done {
				j.Status = core.Completed
				j.resultDigest, err = s.blobs.put(req.Result, core.MaxResult)
				if err != nil {
					return err
				}
			}
		}
		now := time.Now()
		if active.Status == core.MigrationRequested {
			if !now.Before(active.Deadline) {
				active.Status = core.MigrationAborted
				active.Error = "migration timeout"
				j.Target = ""
			} else if j.Status == core.Running {
				active.Status = core.MigrationPreparing
				active.Sequence = j.Sequence
				active.StateDigest = j.StateDigest
				active.Deadline = now.Add(s.policy.Config.PrepareTimeout)
			} else {
				active.Status = core.MigrationAborted
				active.Error = "source finished before handoff"
				j.Target = ""
			}
			if err = saveMigration(tx, active, now); err != nil {
				return err
			}
		}
		if active.Status == core.MigrationActivated {
			active.Status = core.MigrationCompleted
			if err = saveMigration(tx, active, now); err != nil {
				return err
			}
		}
		if j.Status != core.Running {
			j.Target = ""
		}
		out, err = s.hydrate(tx, j)
		if err != nil {
			return err
		}
		return s.updateJob(tx, j, previous)
	})
	return out, err
}

func (s *Store) importLegacy(tx *sql.Tx, path string) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var d legacyState
	if err = json.Unmarshal(raw, &d); err != nil {
		return err
	}
	if d.Modules == nil || d.Names == nil || d.Jobs == nil || d.Nodes == nil {
		return errors.New("invalid legacy store")
	}
	for digest, m := range d.Modules {
		m.Language = core.Language(m.Language)
		if core.ModuleDigest(m.Language, m.Code) != digest || m.Digest != digest {
			return errors.New("corrupt legacy module")
		}
		if err = s.putModule(tx, m); err != nil {
			return err
		}
	}
	for name, digest := range d.Names {
		if _, err = tx.Exec("INSERT INTO names(name,digest) VALUES(?,?)", name, digest); err != nil {
			return err
		}
	}
	for id, job := range d.Jobs {
		j := jobRecord{Job: job}
		if j.ID != id || core.Digest(j.Input) != j.InputDigest {
			return errors.New("corrupt legacy input")
		}
		if _, err = s.blobs.put(j.Input, core.MaxInput); err != nil {
			return err
		}
		if j.Sequence > 0 {
			if core.Digest(j.State) != j.StateDigest {
				return errors.New("corrupt legacy checkpoint")
			}
			if _, err = s.blobs.put(j.State, core.MaxState); err != nil {
				return err
			}
		}
		if j.Status == core.Completed {
			j.resultDigest, err = s.blobs.put(j.Result, core.MaxResult)
			if err != nil {
				return err
			}
		}
		if err = s.insertJob(tx, j); err != nil {
			return err
		}
		if j.Sequence > 0 {
			if err = s.checkpoint(tx, j, j.Generation); err != nil {
				return err
			}
		}
	}
	return nil
}
