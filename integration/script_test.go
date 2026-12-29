package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	parallax "github.com/Voyrox/Parallax/sdk/go"
	"github.com/Voyrox/Parallax/src/api"
	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/script"
	"github.com/Voyrox/Parallax/src/store"
)

func TestScriptMigration(t *testing.T) {
	for _, tc := range []struct {
		language string
		path     string
	}{
		{core.LanguageJavaScript, "../examples/javascript/batch.js"},
		{core.LanguageTypeScript, "../examples/typescript/batch.ts"},
		{core.LanguagePython, "../examples/python/batch.py"},
	} {
		t.Run(tc.language, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			a, b := script.New(ctx), script.New(ctx)
			if !core.Supports(a.Languages(), tc.language) {
				t.Skip("interpreter unavailable")
			}
			s, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			server := httptest.NewServer(api.New(s))
			defer server.Close()
			client := parallax.NewClient(server.URL)
			for _, node := range []string{"a", "b"} {
				if err = client.RegisterLanguages(ctx, node, append([]string{core.LanguageWasm}, a.Languages()...)); err != nil {
					t.Fatal(err)
				}
			}
			if err = client.Register(ctx, "wasm-only"); err != nil {
				t.Fatal(err)
			}
			code, err := os.ReadFile(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			m, err := client.DeployLanguage(ctx, "batch", tc.language, code)
			if err != nil {
				t.Fatal(err)
			}
			if m.Digest != core.ModuleDigest(tc.language, code) {
				t.Fatal("incorrect digest")
			}
			if _, err = client.Submit(ctx, parallax.SubmitRequest{Module: "batch", Input: []byte("invalid")}); err == nil {
				t.Fatal("accepted non-JSON input")
			}
			if _, err = client.Submit(ctx, parallax.SubmitRequest{Module: "batch", Input: []byte(`{"limit":500}`), Node: "wasm-only"}); err == nil {
				t.Fatal("assigned script to wasm-only node")
			}
			j, err := client.Submit(ctx, parallax.SubmitRequest{Module: "batch", Input: []byte(`{"limit":500}`), Node: "a"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = client.Migrate(ctx, j.ID, "wasm-only"); err == nil {
				t.Fatal("accepted incompatible destination")
			}
			step := func(r *script.Runtime, node string) (core.Job, core.CommitRequest) {
				t.Helper()
				assignment, err := client.Assignment(ctx, node)
				if err != nil || assignment == nil {
					t.Fatalf("assignment: %v", err)
				}
				req, err := r.Step(ctx, *assignment)
				if err != nil {
					t.Fatal(err)
				}
				job, err := client.Commit(ctx, j.ID, req)
				if err != nil {
					t.Fatal(err)
				}
				return job, req
			}
			first, _ := step(a, "a")
			if first.Sequence != 1 || first.Owner != "a" {
				t.Fatalf("first: %+v", first)
			}
			if _, err = client.Migrate(ctx, j.ID, "b"); err != nil {
				t.Fatal(err)
			}
			moved, stale := step(a, "a")
			if moved.Owner != "a" || moved.Sequence != 2 || moved.Generation != 1 {
				t.Fatalf("handoff: %+v", moved)
			}
			prep, err := client.Preparation(ctx, "b")
			if err != nil || prep == nil {
				t.Fatalf("preparation: %v %v", prep, err)
			}
			if err = b.Prepare(ctx, prep.Assignment); err != nil {
				t.Fatal(err)
			}
			if _, err = client.Prepared(ctx, prep.Migration.ID, core.PreparedRequest{Node: "b", Generation: prep.Migration.Generation, Sequence: prep.Migration.Sequence, StateDigest: prep.Migration.StateDigest}); err != nil {
				t.Fatal(err)
			}
			moved, err = client.Job(ctx, j.ID)
			if err != nil || moved.Owner != "b" || moved.Generation != 2 {
				t.Fatalf("transfer: %+v %v", moved, err)
			}
			if _, err = client.Commit(ctx, j.ID, stale); err == nil {
				t.Fatal("stale commit accepted")
			} else {
				var apiErr *parallax.APIError
				if !errors.As(err, &apiErr) || apiErr.Status != http.StatusConflict {
					t.Fatal(err)
				}
			}
			for i := 0; i < 5 && moved.Status == core.Running; i++ {
				moved, _ = step(b, "b")
			}
			var result int
			if err = json.Unmarshal(moved.Result, &result); err != nil {
				t.Fatal(err)
			}
			if moved.Status != core.Completed || moved.Sequence != 5 || result != 125250 {
				t.Fatalf("incorrect result: %+v result=%d", moved, result)
			}
		})
	}
}
