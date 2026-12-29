package integration

import (
	"context"
	"encoding/binary"
	"os"
	"testing"

	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/script"
	"github.com/Voyrox/Parallax/src/wasm"
	"github.com/tetratelabs/wazero"
)

func benchAssignment(b *testing.B, language, path string, raw []byte) core.Assignment {
	b.Helper()
	code, err := os.ReadFile(path)
	if err != nil {
		b.Fatal(err)
	}
	digest := core.ModuleDigest(language, code)
	return core.Assignment{Module: core.Module{Language: language, Digest: digest, Code: code}, Job: core.Job{Module: digest, Input: raw, InputDigest: core.Digest(raw)}}
}

func BenchmarkRestore(b *testing.B) {
	ctx := context.Background()
	r := wasm.New(ctx)
	defer r.Close(ctx)
	a := benchAssignment(b, "wasm", "../examples/batch/batch.wasm", input(1000))
	first, err := r.Step(ctx, a)
	if err != nil {
		b.Fatal(err)
	}
	a.Job.Sequence = 1
	a.Job.State = first.State
	a.Job.StateDigest = core.Digest(first.State)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err = r.Prepare(ctx, a); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkScripts(b *testing.B) {
	for _, tc := range []struct{ language, path string }{
		{"javascript", "../examples/javascript/batch.js"}, {"typescript", "../examples/typescript/batch.ts"}, {"python", "../examples/python/batch.py"},
	} {
		b.Run(tc.language, func(b *testing.B) {
			ctx := context.Background()
			r := script.New(ctx)
			if !core.Supports(r.Languages(), tc.language) {
				b.Skip("interpreter unavailable")
			}
			a := benchAssignment(b, tc.language, tc.path, []byte(`{"limit":1000}`))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := r.Step(ctx, a); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkBatch(b *testing.B) {
	ctx := context.Background()
	a := benchAssignment(b, "wasm", "../examples/batch/batch.wasm", input(1000))
	b.Run("direct", func(b *testing.B) {
		r := wazero.NewRuntime(ctx)
		defer r.Close(ctx)
		compiled, err := r.CompileModule(ctx, a.Module.Code)
		if err != nil {
			b.Fatal(err)
		}
		defer compiled.Close(ctx)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			m, err := r.InstantiateModule(ctx, compiled, wazero.NewModuleConfig().WithName("").WithStartFunctions())
			if err != nil {
				b.Fatal(err)
			}
			if !m.Memory().Write(1024, a.Job.Input) {
				b.Fatal("input write")
			}
			if _, err = m.ExportedFunction("init").Call(ctx, 1024, 4); err != nil {
				b.Fatal(err)
			}
			for steps := 0; steps < 10; steps++ {
				result, err := m.ExportedFunction("step").Call(ctx)
				if err != nil || len(result) != 1 || result[0] != uint64(boolInt(steps == 9)) {
					b.Fatalf("step %d: %v %v", steps, result, err)
				}
			}
			if _, err = m.ExportedFunction("result").Call(ctx, 1024, 8); err != nil {
				b.Fatal(err)
			}
			result, ok := m.Memory().Read(1024, 8)
			if !ok || binary.LittleEndian.Uint64(result) != 500500 {
				b.Fatal("incorrect result")
			}
			if err = m.Close(ctx); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("checkpoint", func(b *testing.B) {
		r := wasm.New(ctx)
		defer r.Close(ctx)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			next := a
			for steps := 0; steps < 10; steps++ {
				req, err := r.Step(ctx, next)
				if err != nil {
					b.Fatal(err)
				}
				if req.Done != (steps == 9) {
					b.Fatal("unexpected completion")
				}
				if req.Done && binary.LittleEndian.Uint64(req.Result) != 500500 {
					b.Fatal("incorrect result")
				}
				next.Job.Sequence++
				next.Job.State = req.State
				next.Job.StateDigest = core.Digest(req.State)
			}
		}
	})
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
