package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"syscall"
	"testing"
	"time"
)

// TestMain lets the demo start this test binary as its worker processes.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "worker" {
		if err := Execute(context.Background(), os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type demoState struct {
	Workers []struct {
		ID    string `json:"id"`
		PID   int    `json:"pid"`
		Alive bool   `json:"alive"`
	} `json:"workers"`
	Status     string   `json:"status"`
	Owner      string   `json:"owner"`
	Generation uint64   `json:"generation"`
	Kills      int      `json:"kills"`
	Lost       int      `json:"lost"`
	Rows       []string `json:"rows"`
	Match      *bool    `json:"match"`
}

func TestDemoSurvivesKilledWorkers(t *testing.T) {
	if testing.Short() {
		t.Skip("renders a full image")
	}
	t.Setenv("TMPDIR", t.TempDir())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 110*time.Second)
	defer cancel()
	demoCtx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- Execute(demoCtx, []string{"demo", "--web", "--listen", address}) }()

	post := func(path string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+address+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Parallax-Demo", "1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode
	}
	wait := func(what string, ready func(demoState) bool) demoState {
		t.Helper()
		var s demoState
		for {
			select {
			case err := <-done:
				t.Fatalf("demo stopped: %v", err)
			case <-ctx.Done():
				t.Fatalf("waiting for %s: %+v", what, s)
			case <-time.After(50 * time.Millisecond):
			}
			resp, err := http.Get("http://" + address + "/state")
			if err != nil {
				continue
			}
			s = demoState{}
			err = json.NewDecoder(resp.Body).Decode(&s)
			if closeErr := resp.Body.Close(); err != nil || closeErr != nil {
				t.Fatal(err, closeErr)
			}
			if s.Status == "failed" {
				t.Fatalf("job failed: %+v", s)
			}
			if ready(s) {
				return s
			}
		}
	}

	wait("the page", func(demoState) bool { return true })
	if code := post("/run"); code != http.StatusNoContent {
		t.Fatalf("run returned %d", code)
	}
	if code := post("/run"); code != http.StatusConflict {
		t.Fatalf("second run returned %d", code)
	}
	if code := post("/workers/NN009/kill"); code != http.StatusNotFound {
		t.Fatalf("unknown worker returned %d", code)
	}

	// Lose the owner twice, then every worker, and bring only one back.
	for kills := 1; kills <= 2; kills++ {
		s := wait("progress", func(s demoState) bool { return len(s.Rows) >= kills*60 && s.Generation == uint64(kills) })
		if code := post("/workers/" + s.Owner + "/kill"); code != http.StatusNoContent {
			t.Fatalf("kill returned %d", code)
		}
		next := wait("recovery", func(n demoState) bool { return n.Owner != s.Owner })
		if next.Generation != s.Generation+1 || len(next.Rows) < len(s.Rows) {
			t.Fatalf("recovered from %d rows to %d at generation %d", len(s.Rows), len(next.Rows), next.Generation)
		}
	}
	last := wait("progress on the last worker", func(s demoState) bool { return len(s.Rows) >= 240 })
	for _, w := range last.Workers {
		// Kill the last one from outside, as a viewer with a second terminal would.
		if w.Alive {
			if err := syscall.Kill(w.PID, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
		}
	}
	down := wait("every worker to stop", func(s demoState) bool {
		for _, w := range s.Workers {
			if w.Alive {
				return false
			}
		}
		return s.Kills == 3
	})
	if down.Status != "running" || down.Kills != 3 {
		t.Fatalf("unexpected state with no workers: %+v", down)
	}
	for _, w := range down.Workers {
		if w.ID != last.Owner {
			post("/workers/" + w.ID + "/start")
			break
		}
	}
	final := wait("completion", func(s demoState) bool { return s.Status == "completed" && s.Match != nil })
	if !*final.Match || final.Lost != 0 || len(final.Rows) != 640 || final.Generation != 4 {
		t.Fatalf("match=%v lost=%d rows=%d generation=%d", *final.Match, final.Lost, len(final.Rows), final.Generation)
	}

	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(os.Getenv("TMPDIR"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("demo left files behind: %v %v", entries, err)
	}
}

func TestDemoRejectsArguments(t *testing.T) {
	for _, args := range [][]string{{"demo", "extra"}, {"demo", "--verbose"}, {"demo", "--web", "--listen", "nope"}} {
		if err := Execute(t.Context(), args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}
