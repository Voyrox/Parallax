package worker

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	parallax "github.com/Voyrox/Parallax/sdk/go"
	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/wasm"
)

type Worker struct {
	ID          string
	Client      *parallax.Client
	Interval    time.Duration
	StepTimeout time.Duration
}

func (w *Worker) Run(ctx context.Context) error {
	r := wasm.New(ctx)
	defer r.Close(context.Background())
	for ctx.Err() == nil {
		err := w.runStep(ctx, r)
		if err != nil && ctx.Err() == nil {
			var apiErr *parallax.APIError
			if !errors.As(err, &apiErr) || apiErr.Status != http.StatusConflict {
				slog.Warn("worker", "node", w.ID, "error", err)
			}
		}
		t := time.NewTimer(w.Interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-t.C:
		}
	}
	return nil
}

func (w *Worker) runStep(ctx context.Context, r *wasm.Runtime) error {
	if err := w.Client.Register(ctx, w.ID); err != nil {
		return err
	}
	a, err := w.Client.Assignment(ctx, w.ID)
	if err != nil || a == nil {
		return err
	}
	step, cancel := context.WithTimeout(ctx, w.StepTimeout)
	req, err := r.Step(step, *a)
	cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		req = core.CommitRequest{Node: w.ID, Generation: a.Job.Generation, Sequence: a.Job.Sequence, Error: err.Error()}
		if len(req.Error) > 4096 {
			req.Error = req.Error[:4096]
		}
	}
	j, err := w.Client.Commit(ctx, a.Job.ID, req)
	if err == nil {
		slog.Info("checkpoint", "job", j.ID, "sequence", j.Sequence, "owner", j.Owner, "generation", j.Generation, "status", j.Status)
	}
	return err
}
