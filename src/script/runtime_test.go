package script

import (
	"context"
	"testing"
	"time"

	"github.com/Voyrox/Parallax/src/core"
)

func TestScriptTimeout(t *testing.T) {
	r := New(context.Background())
	if !core.Supports(r.Languages(), core.LanguageJavaScript) {
		t.Skip("node unavailable")
	}
	code := []byte("export function step() { while (true) {} }")
	digest := core.ModuleDigest(core.LanguageJavaScript, code)
	input := []byte("null")
	a := core.Assignment{
		Module: core.Module{Language: core.LanguageJavaScript, Digest: digest, Code: code},
		Job:    core.Job{Module: digest, Input: input, InputDigest: core.Digest(input)},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := r.Step(ctx, a); err == nil {
		t.Fatal("runaway script succeeded")
	}
	if ctx.Err() != context.DeadlineExceeded {
		t.Fatalf("expected timeout: %v", ctx.Err())
	}
}

func TestOutputBounds(t *testing.T) {
	b := &cappedBuffer{limit: 4}
	if _, err := b.Write([]byte("1234")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte("5")); err == nil {
		t.Fatal("accepted oversized output")
	}
}

func TestNativeLimitsAndPreparation(t *testing.T) {
	ctx := context.Background()
	r, err := NewWithLimits(ctx, 64, 64)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ language, code string }{
		{core.LanguageJavaScript, "import { getHeapStatistics } from 'node:v8'; export function step() { return {state:null,done:true,result:process.execArgv.includes('--max-old-space-size=64') && getHeapStatistics().heap_size_limit < 512*1024*1024}; }"},
		{core.LanguagePython, "def step(state,input):\n    try:\n        bytearray(100*1024*1024)\n    except MemoryError:\n        return {'state':None,'done':True,'result':True}\n    return {'state':None,'done':True,'result':False}"},
	} {
		t.Run(tc.language, func(t *testing.T) {
			if !core.Supports(r.Languages(), tc.language) {
				t.Skip("interpreter unavailable")
			}
			code := []byte(tc.code)
			digest := core.ModuleDigest(tc.language, code)
			input := []byte("null")
			a := core.Assignment{Module: core.Module{Language: tc.language, Digest: digest, Code: code}, Job: core.Job{Module: digest, Input: input, InputDigest: core.Digest(input)}}
			if err := r.Prepare(ctx, a); err != nil {
				t.Fatal(err)
			}
			result, err := r.Step(ctx, a)
			if err != nil || string(result.Result) != "true" {
				t.Fatalf("memory limit: %+v %v", result, err)
			}
			a.Job.Sequence = 1
			a.Job.State = []byte("bad")
			a.Job.StateDigest = core.Digest(a.Job.State)
			if err = r.Prepare(ctx, a); err == nil {
				t.Fatal("invalid JSON checkpoint accepted")
			}
		})
	}
}

func TestScriptSlotCancellation(t *testing.T) {
	r := New(context.Background())
	r.slots <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := r.Prepare(ctx, core.Assignment{}); err != context.DeadlineExceeded {
		t.Fatalf("slot wait: %v", err)
	}
	<-r.slots
}
