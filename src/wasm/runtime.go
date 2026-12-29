package wasm

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/Voyrox/Parallax/src/core"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

type Runtime struct {
	runtime wazero.Runtime
	mu      sync.Mutex
	modules map[string]wazero.CompiledModule
}

func New(ctx context.Context) *Runtime {
	cfg := wazero.NewRuntimeConfig().WithMemoryLimitPages(256).WithCloseOnContextDone(true)
	return &Runtime{runtime: wazero.NewRuntimeWithConfig(ctx, cfg), modules: map[string]wazero.CompiledModule{}}
}

func (r *Runtime) Close(ctx context.Context) error { return r.runtime.Close(ctx) }

func (r *Runtime) compile(ctx context.Context, m core.Module) (wazero.CompiledModule, error) {
	if len(m.Code) == 0 || len(m.Code) > core.MaxModule || core.Digest(m.Code) != m.Digest {
		return nil, errors.New("invalid module digest or size")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.modules[m.Digest]; ok {
		return c, nil
	}
	c, err := r.runtime.CompileModule(ctx, m.Code)
	if err != nil {
		return nil, err
	}
	if len(c.ImportedFunctions()) != 0 || len(c.ImportedMemories()) != 0 {
		c.Close(ctx)
		return nil, errors.New("guest imports are not supported")
	}
	if len(r.modules) >= 64 {
		c.Close(ctx)
		return nil, errors.New("compiled module cache full")
	}
	r.modules[m.Digest] = c
	return c, nil
}

func validate(m api.Module) error {
	i32 := api.ValueTypeI32
	pair := []api.ValueType{i32, i32}
	one := []api.ValueType{i32}
	type signature struct {
		params  []api.ValueType
		results []api.ValueType
	}
	exports := map[string]signature{
		"alloc": {one, one}, "dealloc": {pair, nil}, "init": {pair, one},
		"step": {nil, one}, "state_size": {nil, one}, "save": {pair, one},
		"restore": {pair, one}, "result_size": {nil, one}, "result": {pair, one},
	}
	for name, expected := range exports {
		f := m.ExportedFunction(name)
		if f == nil {
			return fmt.Errorf("missing export %s", name)
		}
		if !slices.Equal(f.Definition().ParamTypes(), expected.params) || !slices.Equal(f.Definition().ResultTypes(), expected.results) {
			return fmt.Errorf("invalid export signature: %s", name)
		}
	}
	if m.ExportedMemory("memory") == nil {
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
	if core.Digest(j.Input) != j.InputDigest || j.Sequence > 0 && core.Digest(j.State) != j.StateDigest {
		return nil, errors.New("invalid job state")
	}
	c, err := r.compile(ctx, a.Module)
	if err != nil {
		return nil, err
	}
	m, err := r.runtime.InstantiateModule(ctx, c, wazero.NewModuleConfig().WithName("").WithStartFunctions())
	if err != nil {
		return nil, err
	}
	if err = validate(m); err == nil {
		err = send(ctx, m, "init", j.Input)
	}
	if err == nil && j.Sequence > 0 {
		err = send(ctx, m, "restore", j.State)
	}
	if err != nil {
		m.Close(context.Background())
		return nil, err
	}
	return m, nil
}

func (r *Runtime) Prepare(ctx context.Context, a core.Assignment) error {
	m, err := r.restore(ctx, a)
	if err != nil {
		return err
	}
	return m.Close(context.Background())
}

func (r *Runtime) Step(ctx context.Context, a core.Assignment) (core.CommitRequest, error) {
	j := a.Job
	out := core.CommitRequest{Node: j.Owner, Generation: j.Generation, Sequence: j.Sequence}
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
