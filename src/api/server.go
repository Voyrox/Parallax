package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Voyrox/Parallax/src/auth"
	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/store"
)

type Server struct {
	store *store.Store
}

type identityKey struct{}

func New(s *store.Store, signers ...*auth.Signer) http.Handler {
	var signer *auth.Signer
	if len(signers) > 0 {
		signer = signers[0]
	}
	a := &Server{store: s}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		write(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Ready(); err != nil {
			write(w, http.StatusServiceUnavailable, map[string]string{"status": "not ready"})
			return
		}
		write(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		if !permitted(w, r, auth.Operator, "") {
			return
		}
		metrics, err := s.Metrics()
		if err != nil {
			write(w, http.StatusServiceUnavailable, map[string]string{"error": "metrics unavailable"})
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		writeMetrics(w, metrics)
	})
	mux.HandleFunc("GET /v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
		claims, ok := r.Context().Value(identityKey{}).(*auth.Claims)
		if !ok {
			write(w, http.StatusOK, map[string]string{"role": "local", "sub": "local"})
			return
		}
		write(w, http.StatusOK, claims)
	})
	mux.HandleFunc("POST /v1/modules", a.deploy)
	mux.HandleFunc("POST /v1/jobs", a.submit)
	mux.HandleFunc("GET /v1/jobs/{id}", a.job)
	mux.HandleFunc("POST /v1/jobs/{id}/migrations", a.migrate)
	mux.HandleFunc("GET /v1/jobs/{id}/migration", a.migration)
	mux.HandleFunc("POST /v1/jobs/{id}/migration/cancel", a.cancelMigration)
	mux.HandleFunc("GET /v1/nodes/{node}/preparation", a.preparation)
	mux.HandleFunc("POST /v1/migrations/{id}/prepared", a.prepared)
	mux.HandleFunc("POST /v1/jobs/{id}/recover", a.recover)
	mux.HandleFunc("GET /v1/nodes", a.nodes)
	mux.HandleFunc("PUT /v1/nodes/{node}", a.register)
	mux.HandleFunc("GET /v1/nodes/{node}/status", a.nodeStatus)
	mux.HandleFunc("POST /v1/nodes/{node}/drain", a.drainNode)
	mux.HandleFunc("POST /v1/nodes/{node}/resume", a.resumeNode)
	mux.HandleFunc("POST /v1/nodes/{node}/join", a.joinNode)
	mux.HandleFunc("POST /v1/nodes/{node}/leave", a.leaveNode)
	mux.HandleFunc("GET /v1/nodes/{node}/assignment", a.assignment)
	mux.HandleFunc("POST /v1/jobs/{id}/commit", a.commit)
	if signer == nil {
		return mux
	}
	mux.HandleFunc("POST /v1/auth/renew", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			write(w, http.StatusUnauthorized, map[string]string{"error": "session secret required"})
			return
		}
		session, err := signer.Renew(r.Context(), raw)
		if errors.Is(err, auth.ErrInvalidSession) {
			write(w, http.StatusUnauthorized, map[string]string{"error": "invalid, expired or revoked session"})
		} else if err != nil {
			write(w, http.StatusServiceUnavailable, map[string]string{"error": "session renewal unavailable"})
		} else {
			write(w, http.StatusOK, session)
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" || (r.Method == http.MethodPost && r.URL.Path == "/v1/auth/renew") {
			mux.ServeHTTP(w, r)
			return
		}
		raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			w.Header().Set("WWW-Authenticate", "Bearer")
			write(w, http.StatusUnauthorized, map[string]string{"error": "token required"})
			return
		}
		claims, err := signer.Verify(raw)
		if err != nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			write(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired token"})
			return
		}
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, claims)))
	})
}

func permitted(w http.ResponseWriter, r *http.Request, role, subject string) bool {
	claims, ok := r.Context().Value(identityKey{}).(*auth.Claims)
	if !ok {
		return true
	}
	if claims.Role == role && (subject == "" || subject == claims.Subject) {
		return true
	}
	write(w, http.StatusForbidden, map[string]string{"error": "insufficient token permissions"})
	return false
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
	if !permitted(w, r, auth.Operator, "") {
		return
	}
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
	if !permitted(w, r, auth.Operator, "") {
		return
	}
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
	if !permitted(w, r, auth.Operator, "") {
		return
	}
	j, err := s.store.Job(r.PathValue("id"))
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, j)
}

func (s *Server) migrate(w http.ResponseWriter, r *http.Request) {
	if !permitted(w, r, auth.Operator, "") {
		return
	}
	var req core.MigrationRequest
	if !decode(w, r, &req) {
		return
	}
	j, err := s.store.RequestMigration(r.PathValue("id"), req.Target, req.RequestID, false)
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusAccepted, j)
}

func (s *Server) recover(w http.ResponseWriter, r *http.Request) {
	if !permitted(w, r, auth.Operator, "") {
		return
	}
	var req core.MigrationRequest
	if !decode(w, r, &req) {
		return
	}
	j, err := s.store.RequestMigration(r.PathValue("id"), req.Target, req.RequestID, true)
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, j)
}

func (s *Server) nodes(w http.ResponseWriter, r *http.Request) {
	if !permitted(w, r, auth.Operator, "") {
		return
	}
	nodes, err := s.store.NodeSnapshot()
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, nodes)
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if !permitted(w, r, auth.Worker, r.PathValue("node")) {
		return
	}
	var node core.Node
	if r.ContentLength != 0 && !decode(w, r, &node) {
		return
	}
	if err := s.store.RegisterResources(r.PathValue("node"), node.Languages, node.Resources); err != nil {
		failure(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) assignment(w http.ResponseWriter, r *http.Request) {
	if !permitted(w, r, auth.Worker, r.PathValue("node")) {
		return
	}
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
	if !permitted(w, r, auth.Worker, req.Node) {
		return
	}
	j, err := s.store.Commit(r.PathValue("id"), req)
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, j)
}

func (s *Server) migration(w http.ResponseWriter, r *http.Request) {
	if !permitted(w, r, auth.Operator, "") {
		return
	}
	out, err := s.store.Migration(r.PathValue("id"))
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, out)
}

func (s *Server) cancelMigration(w http.ResponseWriter, r *http.Request) {
	if !permitted(w, r, auth.Operator, "") {
		return
	}
	out, err := s.store.CancelMigration(r.PathValue("id"))
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, out)
}

func (s *Server) preparation(w http.ResponseWriter, r *http.Request) {
	node := r.PathValue("node")
	if !permitted(w, r, auth.Worker, node) {
		return
	}
	out, err := s.store.Preparation(node)
	if errors.Is(err, store.ErrNotFound) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, out)
}

func (s *Server) prepared(w http.ResponseWriter, r *http.Request) {
	var req core.PreparedRequest
	if !decode(w, r, &req) {
		return
	}
	if req.Node == "" || !permitted(w, r, auth.Worker, req.Node) {
		if req.Node == "" {
			failure(w, store.ErrInvalid)
		}
		return
	}
	out, err := s.store.Prepared(r.PathValue("id"), req)
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, out)
}

func nodeAccess(w http.ResponseWriter, r *http.Request, node string) (string, bool) {
	claims, ok := r.Context().Value(identityKey{}).(*auth.Claims)
	if !ok || claims.Role == auth.Operator {
		return auth.Operator, true
	}
	if claims.Role == auth.Worker && claims.Subject == node {
		return auth.Worker, true
	}
	write(w, http.StatusForbidden, map[string]string{"error": "insufficient token permissions"})
	return "", false
}

func (s *Server) nodeStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("node")
	if _, ok := nodeAccess(w, r, id); !ok {
		return
	}
	out, err := s.store.NodeStatus(id)
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, out)
}

func (s *Server) drainNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("node")
	role, ok := nodeAccess(w, r, id)
	if !ok {
		return
	}
	var out core.Node
	var err error
	if role == auth.Worker {
		out, err = s.store.SelfDrain(id)
	} else {
		out, err = s.store.SetDrain(id, true)
	}
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, out)
}

func (s *Server) resumeNode(w http.ResponseWriter, r *http.Request) {
	if !permitted(w, r, auth.Operator, "") {
		return
	}
	out, err := s.store.SetDrain(r.PathValue("node"), false)
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, out)
}

func (s *Server) joinNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("node")
	if !permitted(w, r, auth.Worker, id) {
		return
	}
	out, err := s.store.Join(id)
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, out)
}

func (s *Server) leaveNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("node")
	if !permitted(w, r, auth.Worker, id) {
		return
	}
	out, err := s.store.SelfDrain(id)
	if err != nil {
		failure(w, err)
		return
	}
	write(w, http.StatusOK, out)
}
