package store

import (
	"crypto/rand"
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
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("ownership or state conflict")
	ErrInvalid  = errors.New("invalid request")
)

type state struct {
	Modules map[string]core.Module `json:"modules"`
	Names   map[string]string      `json:"names"`
	Jobs    map[string]core.Job    `json:"jobs"`
	Nodes   map[string]core.Node   `json:"nodes"`
}

type Store struct {
	mu   sync.Mutex
	path string
	lock *os.File
	data state
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("data directory already in use: %w", err)
	}
	s := &Store{path: filepath.Join(dir, "state.json"), lock: lock, data: state{
		Modules: map[string]core.Module{}, Names: map[string]string{}, Jobs: map[string]core.Job{}, Nodes: map[string]core.Node{},
	}}
	data, err := os.ReadFile(s.path)
	if err == nil {
		if err := json.Unmarshal(data, &s.data); err != nil {
			s.Close()
			return nil, err
		}
		if s.data.Modules == nil || s.data.Names == nil || s.data.Jobs == nil || s.data.Nodes == nil {
			s.Close()
			return nil, errors.New("invalid state file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.lock.Close()
}

func (s *Store) mutate(fn func(*state) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := json.Marshal(s.data)
	if err != nil {
		return err
	}
	var next state
	if err := json.Unmarshal(raw, &next); err != nil {
		return err
	}
	if err := fn(&next); err != nil {
		return err
	}
	raw, err = json.Marshal(next)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(s.path), ".state-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(raw); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(file.Name(), s.path); err != nil {
		return err
	}
	s.data = next
	dir, err := os.Open(filepath.Dir(s.path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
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

func (s *Store) Deploy(m core.Module) (core.Module, error) {
	if !validID(m.Name) || !core.ValidLanguage(m.Language) || len(m.Code) == 0 || len(m.Code) > core.MaxModule {
		return core.Module{}, ErrInvalid
	}
	m.Language = core.Language(m.Language)
	m.Digest = core.ModuleDigest(m.Language, m.Code)
	err := s.mutate(func(d *state) error {
		d.Modules[m.Digest] = m
		d.Names[m.Name] = m.Digest
		return nil
	})
	m.Code = nil
	return m, err
}

func (s *Store) Register(id string) error {
	return s.RegisterLanguages(id, nil)
}

func (s *Store) RegisterLanguages(id string, languages []string) error {
	if !validID(id) {
		return ErrInvalid
	}
	for _, language := range languages {
		if language == "" || !core.ValidLanguage(language) {
			return ErrInvalid
		}
	}
	if len(languages) > 4 {
		return ErrInvalid
	}
	s.mu.Lock()
	s.data.Nodes[id] = core.Node{ID: id, LastSeen: time.Now().UTC(), Languages: append([]string(nil), languages...)}
	s.mu.Unlock()
	return nil
}

func available(d *state, id string) bool {
	n, ok := d.Nodes[id]
	return ok && time.Since(n.LastSeen) < 30*time.Second
}

func eligible(d *state, id, language string) bool {
	return available(d, id) && core.Supports(d.Nodes[id].Languages, language)
}

func (s *Store) Nodes() []core.Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]core.Node, 0, len(s.data.Nodes))
	for _, n := range s.data.Nodes {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Store) Submit(req core.SubmitRequest) (core.Job, error) {
	var job core.Job
	if len(req.Input) > core.MaxInput {
		return job, ErrInvalid
	}
	err := s.mutate(func(d *state) error {
		digest := req.Module
		if name, ok := d.Names[digest]; ok {
			digest = name
		}
		module, ok := d.Modules[digest]
		if !ok {
			return ErrNotFound
		}
		if core.Language(module.Language) != core.LanguageWasm && !json.Valid(req.Input) {
			return fmt.Errorf("%w: script input must be JSON", ErrInvalid)
		}
		owner := req.Node
		if owner == "" {
			count := map[string]int{}
			for _, j := range d.Jobs {
				if j.Status == core.Running {
					count[j.Owner]++
				}
			}
			for id := range d.Nodes {
				if eligible(d, id, module.Language) && (owner == "" || count[id] < count[owner] || count[id] == count[owner] && id < owner) {
					owner = id
				}
			}
		}
		if !eligible(d, owner, module.Language) {
			return fmt.Errorf("%w: no available worker", ErrConflict)
		}
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return err
		}
		job = core.Job{ID: hex.EncodeToString(id), Module: digest, Input: req.Input, InputDigest: core.Digest(req.Input), Owner: owner, Generation: 1, Status: core.Running}
		d.Jobs[job.ID] = job
		return nil
	})
	return job, err
}

func (s *Store) Job(id string) (core.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.data.Jobs[id]
	if !ok {
		return j, ErrNotFound
	}
	return j, nil
}

func (s *Store) Assignment(node string) (core.Assignment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !available(&s.data, node) {
		return core.Assignment{}, ErrConflict
	}
	var best core.Job
	found := false
	for _, j := range s.data.Jobs {
		if j.Status == core.Running && j.Owner == node && (!found || j.Sequence < best.Sequence || j.Sequence == best.Sequence && j.ID < best.ID) {
			best = j
			found = true
		}
	}
	if !found {
		return core.Assignment{}, ErrNotFound
	}
	m, ok := s.data.Modules[best.Module]
	if !ok || core.ModuleDigest(m.Language, m.Code) != best.Module || core.Digest(best.Input) != best.InputDigest || best.Sequence > 0 && core.Digest(best.State) != best.StateDigest {
		return core.Assignment{}, errors.New("corrupt checkpoint or module")
	}
	if !eligible(&s.data, node, m.Language) {
		return core.Assignment{}, ErrConflict
	}
	return core.Assignment{Job: best, Module: m}, nil
}

func (s *Store) Migrate(id, target string) (core.Job, error) {
	var out core.Job
	err := s.mutate(func(d *state) error {
		j, ok := d.Jobs[id]
		if !ok {
			return ErrNotFound
		}
		if j.Status != core.Running || j.Owner == target || !eligible(d, target, d.Modules[j.Module].Language) {
			return ErrConflict
		}
		if j.Target != "" && j.Target != target {
			return ErrConflict
		}
		j.Target = target
		d.Jobs[id] = j
		out = j
		return nil
	})
	return out, err
}

func (s *Store) Recover(id, target string) (core.Job, error) {
	var out core.Job
	err := s.mutate(func(d *state) error {
		j, ok := d.Jobs[id]
		if !ok {
			return ErrNotFound
		}
		if j.Status != core.Running || j.Owner == target || available(d, j.Owner) || !eligible(d, target, d.Modules[j.Module].Language) {
			return ErrConflict
		}
		j.Owner = target
		j.Generation++
		j.Target = ""
		d.Jobs[id] = j
		out = j
		return nil
	})
	return out, err
}

func (s *Store) Commit(id string, req core.CommitRequest) (core.Job, error) {
	var out core.Job
	if len(req.State) > core.MaxState || len(req.Result) > core.MaxResult || len(req.Error) > 4096 || req.Done && req.Error != "" {
		return out, ErrInvalid
	}
	err := s.mutate(func(d *state) error {
		j, ok := d.Jobs[id]
		if !ok {
			return ErrNotFound
		}
		if j.Status != core.Running || j.Owner != req.Node || j.Generation != req.Generation || j.Sequence != req.Sequence {
			return ErrConflict
		}
		if req.Error != "" {
			j.Status = core.Failed
			j.Error = req.Error
		} else {
			j.Sequence++
			j.State = req.State
			j.StateDigest = core.Digest(req.State)
			if req.Done {
				j.Status = core.Completed
				j.Result = req.Result
			}
		}
		if j.Status == core.Running && j.Target != "" && eligible(d, j.Target, d.Modules[j.Module].Language) {
			j.Owner = j.Target
			j.Generation++
			j.Target = ""
		}
		if j.Status != core.Running {
			j.Target = ""
		}
		d.Jobs[id] = j
		out = j
		return nil
	})
	return out, err
}
