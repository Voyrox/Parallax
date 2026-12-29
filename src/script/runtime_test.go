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
