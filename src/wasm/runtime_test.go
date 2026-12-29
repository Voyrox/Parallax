package wasm

import (
	"context"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Voyrox/Parallax/src/core"
)

func section(code []byte, id byte, data []byte) []byte {
	code = append(code, id)
	code = binary.AppendUvarint(code, uint64(len(data)))
	return append(code, data...)
}

func fixture(overrides map[string][]byte, rename string, variant byte) []byte {
	code := []byte{0, 97, 115, 109, 1, 0, 0, 0}
	code = section(code, 1, []byte{4, 0x60, 1, 0x7f, 1, 0x7f, 0x60, 2, 0x7f, 0x7f, 0, 0x60, 2, 0x7f, 0x7f, 1, 0x7f, 0x60, 0, 1, 0x7f})
	code = section(code, 3, []byte{9, 0, 1, 2, 3, 3, 2, 2, 3, 2})
	code = section(code, 5, []byte{1, 0, 1})
	names := []string{"alloc", "dealloc", "init", "step", "state_size", "save", "restore", "result_size", "result"}
	exports := []byte{10, 6, 'm', 'e', 'm', 'o', 'r', 'y', 2, 0}
	for i, name := range names {
		if name == rename {
			name = "other"
		}
		exports = append(exports, byte(len(name)))
		exports = append(exports, []byte(name)...)
		exports = append(exports, 0, byte(i))
	}
	code = section(code, 7, exports)
	body := []byte{9}
	for _, name := range names {
		instructions := []byte{0x41, 0}
		switch name {
		case "dealloc":
			instructions = nil
		case "step":
			instructions = []byte{0x41, 1}
		case "state_size", "save", "result_size", "result":
			instructions = []byte{0x41, 4}
		}
		if replacement, ok := overrides[name]; ok {
			instructions = replacement
		}
		fn := append([]byte{0}, instructions...)
		fn = append(fn, 0x0b)
		body = binary.AppendUvarint(body, uint64(len(fn)))
		body = append(body, fn...)
	}
	code = section(code, 10, body)
	return section(code, 0, []byte{1, 'v', variant})
}

func assignment(code []byte) core.Assignment {
	digest := core.Digest(code)
	input := []byte{1, 2, 3, 4}
	return core.Assignment{Module: core.Module{Digest: digest, Code: code}, Job: core.Job{Module: digest, Input: input, InputDigest: core.Digest(input)}}
}

func TestCacheEviction(t *testing.T) {
	ctx := context.Background()
	r, err := NewWithLimits(ctx, 256, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(ctx)
	first, second, third := assignment(fixture(nil, "", 1)), assignment(fixture(nil, "", 2)), assignment(fixture(nil, "", 3))
	for _, a := range []core.Assignment{first, second, first, third} {
		if _, err = r.Step(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.modules) != 2 || r.modules[first.Module.Digest] == nil || r.modules[third.Module.Digest] == nil || r.modules[second.Module.Digest] != nil {
		t.Fatal("wrong LRU eviction")
	}
	for i := 4; i < 75; i++ {
		if _, err = r.Step(ctx, assignment(fixture(nil, "", byte(i)))); err != nil {
			t.Fatalf("variant %d: %v", i, err)
		}
	}
	if _, err = r.Step(ctx, first); err != nil {
		t.Fatal("evicted module could not recompile", err)
	}
}

func TestMalformedGuests(t *testing.T) {
	for _, tc := range []struct {
		name         string
		overrides    map[string][]byte
		rename, want string
	}{
		{"missing export", nil, "step", "missing export"},
		{"bad allocation", map[string][]byte{"alloc": {0x41, 0x7f}}, "", "out of bounds"},
		{"oversize state", map[string][]byte{"state_size": {0x41, 0x7f}}, "", "exceeds limit"},
		{"oversize result", map[string][]byte{"result_size": {0x41, 0x7f}}, "", "exceeds limit"},
		{"invalid step status", map[string][]byte{"step": {0x41, 2}}, "", "invalid step status"},
		{"short save", map[string][]byte{"save": {0x41, 3}}, "", "length mismatch"},
		{"failed init", map[string][]byte{"init": {0x41, 1}}, "", "init returned"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			r := New(ctx)
			defer r.Close(ctx)
			_, err := r.Step(ctx, assignment(fixture(tc.overrides, tc.rename, 0)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted %s, got %v", tc.want, err)
			}
		})
	}
}

func TestPrepareWithoutStepAndTimeout(t *testing.T) {
	r := New(context.Background())
	defer r.Close(context.Background())
	a := assignment(fixture(map[string][]byte{"step": {0x03, 0x40, 0x0c, 0, 0x0b, 0x41, 0}}, "", 0))
	if err := r.Prepare(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if _, err := r.Step(ctx, a); err == nil {
		t.Fatal("runaway guest succeeded")
	}
	if ctx.Err() != context.DeadlineExceeded {
		t.Fatal(ctx.Err())
	}
	if _, err := r.Step(context.Background(), assignment(fixture(nil, "", 0))); err != nil {
		t.Fatal("worker did not recover", err)
	}
}

func TestInputAndStateBounds(t *testing.T) {
	ctx := context.Background()
	r := New(ctx)
	defer r.Close(ctx)
	a := assignment(fixture(nil, "", 0))
	a.Job.Input = make([]byte, core.MaxInput+1)
	a.Job.InputDigest = core.Digest(a.Job.Input)
	if err := r.Prepare(ctx, a); err == nil {
		t.Fatal("oversized input accepted")
	}
	a = assignment(fixture(nil, "", 0))
	a.Job.Sequence = 1
	a.Job.State = make([]byte, core.MaxState+1)
	a.Job.StateDigest = core.Digest(a.Job.State)
	if err := r.Prepare(ctx, a); err == nil {
		t.Fatal("oversized checkpoint accepted")
	}
	if _, err := NewWithLimits(ctx, 0, 1); err == nil {
		t.Fatal("zero memory limit accepted")
	}
}

func TestConcurrentEviction(t *testing.T) {
	ctx := context.Background()
	r, err := NewWithLimits(ctx, 256, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(ctx)
	results := make(chan error, 16)
	for i := 0; i < 16; i++ {
		go func(i int) {
			_, err := r.Step(ctx, assignment(fixture(nil, "", byte(i))))
			if err != nil {
				err = fmt.Errorf("variant %d: %w", i, err)
			}
			results <- err
		}(i)
	}
	for i := 0; i < 16; i++ {
		if err = <-results; err != nil {
			t.Fatal(err)
		}
	}
}

func TestSignatureAndMemoryLimits(t *testing.T) {
	ctx := context.Background()
	r, err := NewWithLimits(ctx, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(ctx)
	code := fixture(nil, "", 0)
	for i := 8; i < len(code); {
		id := code[i]
		size, n := binary.Uvarint(code[i+1:])
		start := i + 1 + n
		if id == 3 {
			code[start+4] = 0
			break
		}
		i = start + int(size)
	}
	if err = r.Prepare(ctx, assignment(code)); err == nil || !strings.Contains(err.Error(), "invalid export signature") {
		t.Fatalf("bad signature: %v", err)
	}
	code = fixture(nil, "", 0)
	for i := 8; i < len(code); {
		id := code[i]
		size, n := binary.Uvarint(code[i+1:])
		start := i + 1 + n
		if id == 5 {
			code[start+2] = 2
			break
		}
		i = start + int(size)
	}
	if err = r.Prepare(ctx, assignment(code)); err == nil {
		t.Fatal("memory above configured page limit accepted")
	}
}

func TestRuntimeSlotCancellation(t *testing.T) {
	r := New(context.Background())
	defer r.Close(context.Background())
	r.slots <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := r.Prepare(ctx, assignment(fixture(nil, "", 0))); err != context.DeadlineExceeded {
		t.Fatalf("slot wait: %v", err)
	}
	<-r.slots
}
