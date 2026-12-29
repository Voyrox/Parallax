package wasm

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/Voyrox/Parallax/src/core"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

type cacheEntry struct {
	digest string
	code   wazero.CompiledModule
}

type Runtime struct {
	runtime wazero.Runtime
	mu      sync.Mutex
	modules map[string]*list.Element
	order   *list.List
	limit   int
	slots   chan struct{}
}

func New(ctx context.Context) *Runtime {
	r, _ := NewWithLimits(ctx, 256, 64)
	return r
}

func NewWithLimits(ctx context.Context, pages uint32, cache int) (*Runtime, error) {
	if pages < 1 || pages > 4096 || cache < 1 || cache > 256 {
		return nil, errors.New("invalid Wasm resource limits")
	}
	cfg := wazero.NewRuntimeConfig().WithMemoryLimitPages(pages).WithCloseOnContextDone(true)
	return &Runtime{runtime: wazero.NewRuntimeWithConfig(ctx, cfg), modules: map[string]*list.Element{}, order: list.New(), limit: cache, slots: make(chan struct{}, 1)}, nil
}

func (r *Runtime) Close(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.modules = map[string]*list.Element{}
	r.order.Init()
	return r.runtime.Close(ctx)
}

func (r *Runtime) instantiate(ctx context.Context, m core.Module) (api.Module, error) {
	if core.Language(m.Language) != core.LanguageWasm || len(m.Code) == 0 || len(m.Code) > core.MaxModule || core.Digest(m.Code) != m.Digest {
		return nil, errors.New("invalid module digest, language or size")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var c wazero.CompiledModule
	if elem, ok := r.modules[m.Digest]; ok {
		r.order.MoveToFront(elem)
		c = elem.Value.(cacheEntry).code
	} else {
		compiled, err := r.runtime.CompileModule(ctx, m.Code)
		if err != nil {
			return nil, err
		}
		if err = validate(compiled); err != nil {
			compiled.Close(context.Background())
			return nil, err
		}
		if len(r.modules) >= r.limit {
			oldest := r.order.Back()
			entry := oldest.Value.(cacheEntry)
			if err = entry.code.Close(context.Background()); err != nil {
				compiled.Close(context.Background())
				return nil, err
			}
			delete(r.modules, entry.digest)
			r.order.Remove(oldest)
		}
		c = compiled
		r.modules[m.Digest] = r.order.PushFront(cacheEntry{digest: m.Digest, code: c})
	}
	return r.runtime.InstantiateModule(ctx, c, wazero.NewModuleConfig().WithName("").WithStartFunctions())
}

func validate(m wazero.CompiledModule) error {
	if len(m.ImportedFunctions()) != 0 || len(m.ImportedMemories()) != 0 {
		return errors.New("guest imports are not supported")
	}
	i32 := api.ValueTypeI32
	pair := []api.ValueType{i32, i32}
	one := []api.ValueType{i32}
	type signature struct{ params, results []api.ValueType }
	exports := map[string]signature{
		"alloc": {one, one}, "dealloc": {pair, nil}, "init": {pair, one}, "step": {nil, one}, "state_size": {nil, one}, "save": {pair, one}, "restore": {pair, one}, "result_size": {nil, one}, "result": {pair, one},
	}
	functions := m.ExportedFunctions()
	for name, expected := range exports {
		f := functions[name]
		if f == nil {
			return fmt.Errorf("missing export %s", name)
		}
		if !slices.Equal(f.ParamTypes(), expected.params) || !slices.Equal(f.ResultTypes(), expected.results) {
			return fmt.Errorf("invalid export signature: %s", name)
		}
	}
	if m.ExportedMemories()["memory"] == nil {
		return errors.New("missing exported memory")
	}
	return nil
}

func call(ctx context.Context, m api.Module, name string, args ...uint64) (uint32, error) {
	f := m.ExportedFunction(name)
	if f == nil {
		return 0, fmt.Errorf("missing export %s", name)
	}
	results, err := f.Call(ctx, args...)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	if len(results) != 1 {
		return 0, fmt.Errorf("invalid result from %s", name)
	}
	return uint32(results[0]), nil
}

func send(ctx context.Context, m api.Module, name string, data []byte) error {
	mem := m.Memory()
	if mem == nil {
		return errors.New("missing memory")
	}
	ptr, err := call(ctx, m, "alloc", uint64(len(data)))
	if err != nil {
		return err
	}
	if !mem.Write(ptr, data) {
		return errors.New("guest buffer out of bounds")
	}
	status, err := call(ctx, m, name, uint64(ptr), uint64(len(data)))
	if err != nil {
		return err
	}
	if status != 0 {
		return fmt.Errorf("%s returned %d", name, status)
	}
	return free(ctx, m, ptr, uint32(len(data)))
}

func free(ctx context.Context, m api.Module, ptr, size uint32) error {
	f := m.ExportedFunction("dealloc")
	if f == nil {
		return errors.New("missing dealloc")
	}
	results, err := f.Call(ctx, uint64(ptr), uint64(size))
	if err != nil {
		return err
	}
	if len(results) != 0 {
		return errors.New("invalid dealloc signature")
	}
	return nil
}

func receive(ctx context.Context, m api.Module, sizeName, name string, limit uint32) ([]byte, error) {
	size, err := call(ctx, m, sizeName)
	if err != nil {
		return nil, err
	}
	if size > limit {
		return nil, errors.New("guest buffer exceeds limit")
	}
	ptr, err := call(ctx, m, "alloc", uint64(size))
	if err != nil {
		return nil, err
	}
	if _, ok := m.Memory().Read(ptr, size); !ok {
		return nil, errors.New("guest buffer out of bounds")
	}
	n, err := call(ctx, m, name, uint64(ptr), uint64(size))
	if err != nil {
		return nil, err
	}
	if n != size {
		return nil, errors.New("guest buffer length mismatch")
	}
	buf, ok := m.Memory().Read(ptr, n)
	if !ok {
		return nil, errors.New("guest buffer out of bounds")
	}
	data := append([]byte{}, buf...)
	if err := free(ctx, m, ptr, size); err != nil {
		return nil, err
	}
	return data, nil
}

func (r *Runtime) restore(ctx context.Context, a core.Assignment) (api.Module, error) {
	j := a.Job
	if a.Module.Digest != j.Module && j.Module != "" {
		return nil, errors.New("module assignment mismatch")
	}
	if len(j.Input) > core.MaxInput || len(j.State) > core.MaxState || core.Digest(j.Input) != j.InputDigest || j.Sequence > 0 && core.Digest(j.State) != j.StateDigest {
		return nil, errors.New("invalid job state")
	}
	m, err := r.instantiate(ctx, a.Module)
	if err != nil {
		return nil, err
	}
	err = send(ctx, m, "init", j.Input)
	if err == nil && j.Sequence > 0 {
		err = send(ctx, m, "restore", j.State)
	}
	if err != nil {
		m.Close(context.Background())
		return nil, err
	}
	return m, nil
}

func (r *Runtime) acquire(ctx context.Context) error {
	select {
	case r.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runtime) Prepare(ctx context.Context, a core.Assignment) error {
	if err := r.acquire(ctx); err != nil {
		return err
	}
	defer func() { <-r.slots }()

	m, err := r.restore(ctx, a)
	if err != nil {
		return err
	}
	return m.Close(context.Background())
}

func (r *Runtime) Step(ctx context.Context, a core.Assignment) (core.CommitRequest, error) {
	j := a.Job
	out := core.CommitRequest{Node: j.Owner, Generation: j.Generation, Sequence: j.Sequence}
	if err := r.acquire(ctx); err != nil {
		return out, err
	}
	defer func() { <-r.slots }()
	m, err := r.restore(ctx, a)
	if err != nil {
		return out, err
	}
	defer m.Close(context.Background())
	status, err := call(ctx, m, "step")
	if err != nil {
		return out, err
	}
	if status > 1 {
		return out, fmt.Errorf("invalid step status %d", status)
	}
	out.State, err = receive(ctx, m, "state_size", "save", core.MaxState)
	if err != nil {
		return out, err
	}
	out.Done = status == 1
	if out.Done {
		out.Result, err = receive(ctx, m, "result_size", "result", core.MaxResult)
	}
	return out, err
}
