package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/store"
)

type Server struct {
	store *store.Store
}

func New(s *store.Store) http.Handler {
	a := &Server{store: s}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		write(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /v1/modules", a.deploy)
	mux.HandleFunc("POST /v1/jobs", a.submit)
	mux.HandleFunc("GET /v1/jobs/{id}", a.job)
	mux.HandleFunc("POST /v1/jobs/{id}/migrations", a.migrate)
	mux.HandleFunc("POST /v1/jobs/{id}/recover", a.recover)
	mux.HandleFunc("GET /v1/nodes", a.nodes)
	mux.HandleFunc("PUT /v1/nodes/{node}", a.register)
	mux.HandleFunc("GET /v1/nodes/{node}/assignment", a.assignment)
	mux.HandleFunc("POST /v1/jobs/{id}/commit", a.commit)
	return mux
}

func write(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(value)
}

func failure(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, store.ErrInvalid):
		code = http.StatusBadRequest
	case errors.Is(err, store.ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, store.ErrConflict):
		code = http.StatusConflict
	}
	write(w, code, map[string]string{"error": err.Error()})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, core.MaxBody))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		failure(w, store.ErrInvalid)
		return false
	}
	if err := d.Decode(new(any)); err != io.EOF {
		failure(w, store.ErrInvalid)
		return false
	}
	return true
}

func (s *Server) deploy(w http.ResponseWriter, r *http.Request) {
	var req core.Module
	if !decode(w, r, &req) {
		return
	}
	m, err := s.store.Deploy(req)
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusCreated, m)
}

func (s *Server) submit(w http.ResponseWriter, r *http.Request) {
	var req core.SubmitRequest
	if !decode(w, r, &req) {
		return
	}
	j, err := s.store.Submit(req)
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusCreated, j)
}

func (s *Server) job(w http.ResponseWriter, r *http.Request) {
	j, err := s.store.Job(r.PathValue("id"))
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, j)
}

func (s *Server) migrate(w http.ResponseWriter, r *http.Request) {
	var req core.MigrationRequest
	if !decode(w, r, &req) {
		return
	}
	j, err := s.store.Migrate(r.PathValue("id"), req.Target)
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusAccepted, j)
}

func (s *Server) recover(w http.ResponseWriter, r *http.Request) {
	var req core.MigrationRequest
	if !decode(w, r, &req) {
		return
	}
	j, err := s.store.Recover(r.PathValue("id"), req.Target)
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, j)
}

func (s *Server) nodes(w http.ResponseWriter, r *http.Request) {
	write(w, http.StatusOK, s.store.Nodes())
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var node core.Node
	if r.ContentLength != 0 && !decode(w, r, &node) {
		return
	}
	if err := s.store.RegisterLanguages(r.PathValue("node"), node.Languages); err != nil {
		failure(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) assignment(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Assignment(r.PathValue("node"))
	if errors.Is(err, store.ErrNotFound) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, a)
}

func (s *Server) commit(w http.ResponseWriter, r *http.Request) {
	var req core.CommitRequest
	if !decode(w, r, &req) {
		return
	}
	j, err := s.store.Commit(r.PathValue("id"), req)
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, j)
}
