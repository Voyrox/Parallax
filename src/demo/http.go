package demo

import (
	_ "embed"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"time"
)

//go:embed page.html
var page []byte

//go:embed inter.woff2
var font []byte

type workerView struct {
	ID      string `json:"id"`
	PID     int    `json:"pid"`
	Alive   bool   `json:"alive"`
	Rows    int    `json:"rows"`
	Waiting int64  `json:"waiting_ms"`
}

type view struct {
	Workers    []workerView `json:"workers"`
	Status     string       `json:"status"`
	Owner      string       `json:"owner"`
	Target     string       `json:"target"`
	Failure    string       `json:"failure,omitempty"`
	Sequence   uint64       `json:"sequence"`
	Generation uint64       `json:"generation"`
	Kills      int          `json:"kills"`
	Lost       int          `json:"lost"`
	Width      int          `json:"width"`
	Height     int          `json:"height"`
	Rows       []string     `json:"rows"`
	Run        string       `json:"run"`
	Match      *bool        `json:"match,omitempty"`
}

func (c *cluster) view() view {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.run
	out := view{Status: r.status, Owner: r.owner, Target: r.target, Failure: r.failure, Sequence: r.sequence, Generation: r.generation, Kills: r.kills, Lost: r.lost, Width: width, Height: height, Rows: append([]string{}, r.rows...), Run: r.id}
	if r.digest != "" && c.want != "" {
		match := r.digest == c.want
		out.Match = &match
	}
	for _, id := range workerIDs {
		w := workerView{ID: id, Alive: c.workers[id].alive()}
		for _, owner := range r.rows {
			if owner == id {
				w.Rows++
			}
		}
		if p := c.workers[id]; w.Alive {
			w.PID = p.cmd.Process.Pid
		} else if p != nil {
			w.Waiting = max(0, (lease - time.Since(p.stopped)).Milliseconds())
		}
		out.Workers = append(out.Workers, w)
	}
	return out
}

func (c *cluster) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		send(w, page)
	})
	mux.HandleFunc("GET /inter.woff2", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "font/woff2")
		send(w, font)
	})
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, r *http.Request) {
		raw, err := json.Marshal(c.view())
		if err != nil {
			http.Error(w, "state unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		send(w, raw)
	})
	mux.HandleFunc("GET /pixels", func(w http.ResponseWriter, r *http.Request) {
		from, err := strconv.Atoi(r.URL.Query().Get("from"))
		if err != nil || from < 0 || from > height {
			http.Error(w, "invalid row", http.StatusBadRequest)
			return
		}
		c.mu.Lock()
		pixels := c.run.pixels
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/octet-stream")
		send(w, pixels[min(from*width, len(pixels)):])
	})
	mux.HandleFunc("POST /run", func(w http.ResponseWriter, r *http.Request) {
		reply(w, c.begin(r.Context()))
	})
	mux.HandleFunc("POST /workers/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !slices.Contains(workerIDs, id) {
			http.NotFound(w, r)
			return
		}
		switch r.PathValue("action") {
		case "kill":
			reply(w, c.kill(id))
		case "start":
			reply(w, c.start(id))
		default:
			http.NotFound(w, r)
		}
	})
	return protect(mux)
}

// protect keeps other websites from pressing the buttons: it refuses unknown
// host names (DNS rebinding) and requires a header that cross-origin pages
// cannot send without permission.
func protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if !loopback(host) || r.Method == http.MethodPost && r.Header.Get("X-Parallax-Demo") == "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; font-src 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errBusy):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		slog.Error("demo action", "error", err)
		http.Error(w, "action failed; see the terminal", http.StatusInternalServerError)
	}
}

func send(w http.ResponseWriter, body []byte) {
	if _, err := w.Write(body); err != nil {
		slog.Debug("demo response", "error", err)
	}
}
