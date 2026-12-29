package integration

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	parallax "github.com/Voyrox/Parallax/sdk/go"
	"github.com/Voyrox/Parallax/src/api"
	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/store"
	"github.com/Voyrox/Parallax/src/wasm"
	"github.com/Voyrox/Parallax/src/worker"
)

func TestDestinationCrash(t *testing.T) {
	if endpoint := os.Getenv("PARALLAX_TEST_DESTINATION"); endpoint != "" {
		w := worker.Worker{ID: "b", Client: parallax.NewClient(endpoint), Interval: 10 * time.Millisecond, StepTimeout: time.Second}
		if err := w.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		return
	}
	for _, phase := range []struct {
		endpoint string
		status   string
	}{
		{"/preparation", core.MigrationPreparing},
		{"/prepared", core.MigrationCommitted},
		{"/assignment", core.MigrationActivated},
		{"/commit", core.MigrationCompleted},
	} {
		t.Run(phase.status, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			s, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			handler := api.New(s)
			operator := httptest.NewServer(handler)
			defer operator.Close()
			c := parallax.NewClient(operator.URL)
			deploy(t, ctx, c)
			job, err := c.Submit(ctx, parallax.SubmitRequest{Module: "batch", Input: input(1000), Node: "a"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.Migrate(ctx, job.ID, "b"); err != nil {
				t.Fatal(err)
			}
			source := wasm.New(ctx)
			defer source.Close(ctx)
			_, stale := step(t, ctx, source, c, "a")
			reached := make(chan struct{})
			var hit atomic.Bool
			destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, phase.endpoint) || hit.Load() {
					handler.ServeHTTP(w, r)
					return
				}
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, r)
				if response.Code != http.StatusOK || !hit.CompareAndSwap(false, true) {
					for k, values := range response.Header() {
						w.Header()[k] = values
					}
					w.WriteHeader(response.Code)
					if _, err := w.Write(response.Body.Bytes()); err != nil && r.Context().Err() == nil {
						t.Errorf("worker response: %v", err)
					}
					return
				}
				close(reached)
				// Hold the response until the worker disappears; the coordinator
				// has already made any state change for this request durable.
				select {
				case <-r.Context().Done():
				case <-ctx.Done():
				}
			}))
			defer func() {
				cancel()
				destination.Close()
			}()
			start := func() func() {
				t.Helper()
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDestinationCrash$")
				cmd.Env = append(os.Environ(), "PARALLAX_TEST_DESTINATION="+destination.URL)
				cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				stopped := false
				return func() {
					if stopped {
						return
					}
					stopped = true
					if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
						t.Error(err)
					}
					var exit *exec.ExitError
					if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != -1 {
						t.Errorf("destination subprocess did not terminate by signal: %v", err)
					}
				}
			}
			crash := start()
			defer crash()
			select {
			case <-reached:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			crash()
			m, err := c.Migration(ctx, job.ID)
			if err != nil || m.Status != phase.status {
				t.Fatalf("unexpected crash boundary: %+v / %v", m, err)
			}
			if _, err = c.Commit(ctx, job.ID, stale); err == nil {
				t.Fatal("stale owner committed")
			}
			stop := start()
			defer stop()
			final, err := c.Wait(ctx, job.ID, 10*time.Millisecond)
			if err != nil || final.Owner != "b" || final.Generation != 2 || final.Sequence != 10 ||
				len(final.Result) != 8 || binary.LittleEndian.Uint64(final.Result) != 500500 {
				t.Fatalf("invalid recovery: %+v / %v", final, err)
			}
		})
	}
}
