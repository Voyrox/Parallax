package worker

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	parallax "github.com/Voyrox/Parallax/sdk/go"
	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/script"
	"github.com/Voyrox/Parallax/src/telemetry"
	"github.com/Voyrox/Parallax/src/wasm"
)

type Worker struct {
	AllowNativeGuest bool
	ID               string
	Client           *parallax.Client
	Interval         time.Duration
	StepTimeout      time.Duration
	sampler          telemetry.Sampler
	WasmMemoryPages  uint32
	WasmCache        int
	NodeHeapMB       int
	PythonMemoryMB   int
}

func (w *Worker) Run(ctx context.Context) error {
	pages, cache := w.WasmMemoryPages, w.WasmCache
	if pages == 0 {
		pages = 256
	}
	if cache == 0 {
		cache = 64
	}
	r, err := wasm.NewWithLimits(ctx, pages, cache)
	if err != nil {
		return err
	}
	defer r.Close(context.Background())
	var scripts *script.Runtime
	languages := []string{core.LanguageWasm}
	if w.AllowNativeGuest {
		nodeHeap, pythonMemory := w.NodeHeapMB, w.PythonMemoryMB
		if nodeHeap == 0 {
			nodeHeap = 128
		}
		if pythonMemory == 0 {
			pythonMemory = 256
		}
		scripts, err = script.NewWithLimits(ctx, nodeHeap, pythonMemory)
		if err != nil {
			return err
		}
		languages = append(languages, scripts.Languages()...)
		slog.Warn("native guests enabled; trusted code only", "languages", languages)
	}
	for ctx.Err() == nil {
		err := w.runStep(ctx, r, scripts, languages)
		if err != nil && ctx.Err() == nil {
			var apiErr *parallax.APIError
			if errors.As(err, &apiErr) && (apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusForbidden) {
				return err
			}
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

func (w *Worker) runStep(ctx context.Context, r *wasm.Runtime, scripts *script.Runtime, languages []string) error {
	if err := w.Client.RegisterResources(ctx, w.ID, languages, w.sampler.Next(time.Now())); err != nil {
		return err
	}
	preparation, err := w.Client.Preparation(ctx, w.ID)
	if err != nil {
		return err
	}
	if preparation != nil {
		m := preparation.Migration
		a := preparation.Assignment
		req := core.PreparedRequest{Node: w.ID, Generation: m.Generation, Sequence: m.Sequence, StateDigest: m.StateDigest}
		prepare, cancel := context.WithTimeout(ctx, w.StepTimeout)
		if core.Language(a.Module.Language) == core.LanguageWasm {
			err = r.Prepare(prepare, a)
		} else if scripts != nil && core.Supports(languages, a.Module.Language) {
			err = scripts.Prepare(prepare, a)
		} else {
			err = errors.New("guest language not enabled")
		}
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			req.Error = err.Error()
			if len(req.Error) > 4096 {
				req.Error = req.Error[:4096]
			}
		}
		_, err = w.Client.Prepared(ctx, m.ID, req)
		return err
	}
	a, err := w.Client.Assignment(ctx, w.ID)
	if err != nil || a == nil {
		return err
	}
	step, cancel := context.WithTimeout(ctx, w.StepTimeout)
	var req core.CommitRequest
	if core.Language(a.Module.Language) == core.LanguageWasm {
		req, err = r.Step(step, *a)
	} else if scripts != nil && core.Supports(languages, a.Module.Language) {
		req, err = scripts.Step(step, *a)
	} else {
		cancel()
		return errors.New("guest language not enabled")
	}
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
