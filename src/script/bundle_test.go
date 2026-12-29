package script

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/Voyrox/Parallax/src/core"
)

func testBundle(t *testing.T, version string, deps map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	manifest, err := json.Marshal(map[string]any{"version": 1, "runtime": version})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"parallax.json": string(manifest), "guest.py": "from arithmetic import step\n"} {
		deps[name] = data
	}
	for name, data := range deps {
		entry, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = entry.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err = archive.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func assignment(code []byte) core.Assignment {
	digest := core.ModuleDigest(core.LanguagePython, code)
	input := []byte("2")
	return core.Assignment{
		Module: core.Module{Language: core.LanguagePython, Digest: digest, Code: code},
		Job:    core.Job{Module: digest, Input: input, InputDigest: core.Digest(input)},
	}
}

func TestPackagedGuestRestore(t *testing.T) {
	ctx := context.Background()
	source, destination := New(ctx), New(ctx)
	if source.pythonVersion == "" {
		t.Skip("Python unavailable")
	}
	code := testBundle(t, source.pythonVersion, map[string]string{"deps/arithmetic.py": `
def step(state, input):
    total = (state or 0) + input
    return {"state":total,"done":total==4,"result":total}
`})
	a := assignment(code)
	first, err := source.Step(ctx, a)
	if err != nil || first.Done || string(first.State) != "2" {
		t.Fatalf("checkpoint: %+v / %v", first, err)
	}
	a.Job.Sequence = 1
	a.Job.State = first.State
	a.Job.StateDigest = core.Digest(first.State)
	if err = destination.Prepare(ctx, a); err != nil {
		t.Fatal(err)
	}
	final, err := destination.Step(ctx, a)
	if err != nil || !final.Done || string(final.Result) != "4" {
		t.Fatalf("restored checkpoint: %+v / %v", final, err)
	}
	destination.pythonVersion = "incompatible"
	if err = destination.Prepare(ctx, a); err == nil {
		t.Fatal("accepted bundle with an incompatible interpreter")
	}
}

func TestBundlePath(t *testing.T) {
	code := testBundle(t, "Python test", map[string]string{"deps/../guest.py": "invalid"})
	if err := unpackBundle(code, t.TempDir(), "guest.py", "Python test"); err == nil {
		t.Fatal("accepted invalid bundle path")
	}
}

func TestCheckPodmanHost(t *testing.T) {
	for name, tc := range map[string]struct {
		info  string
		valid bool
	}{
		"rootless v2": {`{"host":{"cgroupVersion":"v2","security":{"rootless":true}}}`, true},
		"rootful":     {`{"host":{"cgroupVersion":"v2","security":{"rootless":false}}}`, false},
		"cgroup v1":   {`{"host":{"cgroupVersion":"v1","security":{"rootless":true}}}`, false},
		"missing":     {`{}`, false},
		"malformed":   {`true v2`, false},
	} {
		t.Run(name, func(t *testing.T) {
			if err := checkPodmanHost([]byte(tc.info)); (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error: %v", tc.valid, err)
			}
		})
	}
}

func TestSandboxRestrictions(t *testing.T) {
	image := os.Getenv("PARALLAX_TEST_SANDBOX_IMAGE")
	if image == "" {
		t.Skip("set PARALLAX_TEST_SANDBOX_IMAGE to exercise rootless Podman")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	r, err := NewSandboxed(ctx, 128, 256, image)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PARALLAX_TEST_HOST_SECRET", "host-only")
	a := assignment([]byte(`
import os, socket
def step(state, input):
    writable = os.access("/guest", os.W_OK)
    interfaces = {name for _,name in socket.if_nameindex()}
    limited = writable is False and interfaces <= {"lo"} and "PARALLAX_TEST_HOST_SECRET" not in os.environ
    with open("/tmp/parallax-sandbox-test","w") as f:
        f.write("ok")
    return {"state":None,"done":True,"result":limited}
`))
	result, err := r.Step(ctx, a)
	if err != nil || !result.Done || string(result.Result) != "true" {
		t.Fatalf("guest sandbox policy: %+v / %v", result, err)
	}
}
