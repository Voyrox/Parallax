package script

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Voyrox/Parallax/src/core"
)

const jsRunner = `import { readFileSync } from "node:fs";
console.log = console.error.bind(console);
const { step } = await import(process.argv[2]);
const {state,input} = JSON.parse(readFileSync(0,"utf8"));
if (typeof step !== "function") throw new Error("missing step function");
if (process.argv[3] === "prepare") {
    process.stdout.write(JSON.stringify({ready:true}));
} else {
    const result = await step(state,input);
    process.stdout.write(JSON.stringify(result));
}
`

const pyRunner = `import contextlib,json,resource,runpy,sys
limit=int(sys.argv[2])*1024*1024
resource.setrlimit(resource.RLIMIT_AS,(limit,limit))
request = json.load(sys.stdin)
with contextlib.redirect_stdout(sys.stderr):
    module = runpy.run_path(sys.argv[1])
    step = module["step"]
    if not callable(step): raise TypeError("missing step function")
    result = {"ready": True} if len(sys.argv) > 3 and sys.argv[3] == "prepare" else step(request["state"], request["input"])
json.dump(result,sys.stdout,allow_nan=False,separators=(",",":"))
`

type Runtime struct {
	node         string
	python       string
	typeScript   bool
	nodeHeap     int
	pythonMemory int
	slots        chan struct{}
}

type response struct {
	State  json.RawMessage `json:"state"`
	Done   *bool           `json:"done"`
	Result json.RawMessage `json:"result"`
}

type cappedBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buffer.Len() {
		return 0, errors.New("guest output exceeds limit")
	}
	return b.buffer.Write(p)
}

func New(ctx context.Context) *Runtime {
	r, _ := NewWithLimits(ctx, 128, 256)
	return r
}

func NewWithLimits(ctx context.Context, nodeHeap, pythonMemory int) (*Runtime, error) {
	if nodeHeap < 16 || nodeHeap > 4096 || pythonMemory < 16 || pythonMemory > 4096 {
		return nil, errors.New("invalid native guest memory limits")
	}
	r := &Runtime{nodeHeap: nodeHeap, pythonMemory: pythonMemory, slots: make(chan struct{}, 1)}
	if path, err := exec.LookPath("node"); err == nil {
		r.node = path
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		out, err := exec.CommandContext(probe, path, "--version").Output()
		cancel()
		if err == nil {
			major, err := strconv.Atoi(strings.Split(strings.TrimPrefix(strings.TrimSpace(string(out)), "v"), ".")[0])
			r.typeScript = err == nil && major >= 24
		}
	}
	if path, err := exec.LookPath("python3"); err == nil {
		r.python = path
	}
	return r, nil
}

func (r *Runtime) Languages() []string {
	out := []string{}
	if r.node != "" {
		out = append(out, core.LanguageJavaScript)
	}
	if r.typeScript {
		out = append(out, core.LanguageTypeScript)
	}
	if r.python != "" {
		out = append(out, core.LanguagePython)
	}
	return out
}

func (r *Runtime) Step(ctx context.Context, a core.Assignment) (core.CommitRequest, error) {
	return r.execute(ctx, a, false)
}

func (r *Runtime) Prepare(ctx context.Context, a core.Assignment) error {
	_, err := r.execute(ctx, a, true)
	return err
}

func (r *Runtime) execute(ctx context.Context, a core.Assignment, prepare bool) (core.CommitRequest, error) {
	j := a.Job
	out := core.CommitRequest{Node: j.Owner, Generation: j.Generation, Sequence: j.Sequence}
	select {
	case r.slots <- struct{}{}:
	case <-ctx.Done():
		return out, ctx.Err()
	}
	defer func() { <-r.slots }()
	if err := ctx.Err(); err != nil {
		return out, err
	}
	language := core.Language(a.Module.Language)
	if !core.Supports(r.Languages(), language) || language == core.LanguageWasm {
		return out, errors.New("script language unavailable")
	}
	if len(a.Module.Code) == 0 || len(a.Module.Code) > core.MaxModule || core.ModuleDigest(language, a.Module.Code) != j.Module || a.Module.Digest != j.Module {
		return out, errors.New("invalid module digest or size")
	}
	if len(j.Input) > core.MaxInput || !json.Valid(j.Input) || core.Digest(j.Input) != j.InputDigest {
		return out, errors.New("invalid script input")
	}
	state := json.RawMessage("null")
	if j.Sequence > 0 {
		if len(j.State) > core.MaxState || !json.Valid(j.State) || core.Digest(j.State) != j.StateDigest {
			return out, errors.New("invalid script checkpoint")
		}
		state = j.State
	}
	payload, err := json.Marshal(map[string]json.RawMessage{"state": state, "input": j.Input})
	if err != nil {
		return out, err
	}
	dir, err := os.MkdirTemp("", "parallax-guest-")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(dir)
	ext := ".mjs"
	runner := "runner.mjs"
	source := jsRunner
	bin := r.node
	args := []string{"--max-old-space-size=" + strconv.Itoa(r.nodeHeap)}
	switch language {
	case core.LanguageTypeScript:
		ext = ".mts"
	case core.LanguagePython:
		ext = ".py"
		runner = "runner.py"
		source = pyRunner
		bin = r.python
		args = []string{"-I", "-B"}
	}
	guest := filepath.Join(dir, "guest"+ext)
	if err = os.WriteFile(guest, a.Module.Code, 0600); err != nil {
		return out, err
	}
	wrapper := filepath.Join(dir, runner)
	if err = os.WriteFile(wrapper, []byte(source), 0600); err != nil {
		return out, err
	}
	args = append(args, wrapper, guest)
	if language == core.LanguagePython {
		args = append(args, strconv.Itoa(r.pythonMemory))
	}
	if prepare {
		args = append(args, "prepare")
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TMPDIR=" + dir, "LANG=C.UTF-8"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(payload)
	stdout := &cappedBuffer{limit: core.MaxState + core.MaxResult + 4096}
	stderr := &cappedBuffer{limit: 4096}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, fmt.Errorf("guest execution failed: %w: %s", err, stderr.buffer.String())
	}
	if prepare {
		var result struct {
			Ready bool `json:"ready"`
		}
		if err = json.Unmarshal(stdout.buffer.Bytes(), &result); err != nil || !result.Ready {
			return out, errors.New("guest preparation failed")
		}
		return out, nil
	}
	var result response
	if err = json.Unmarshal(stdout.buffer.Bytes(), &result); err != nil {
		return out, fmt.Errorf("invalid guest response: %w", err)
	}
	if result.Done == nil || !json.Valid(result.State) || len(result.State) > core.MaxState {
		return out, errors.New("guest must return valid state and boolean done")
	}
	if *result.Done && (!json.Valid(result.Result) || len(result.Result) > core.MaxResult) {
		return out, errors.New("completed guest must return valid result")
	}
	out.State = result.State
	out.Done = *result.Done
	if out.Done {
		out.Result = result.Result
	}
	return out, nil
}
