package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var imageID = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

type sandbox struct {
	podman string
	image  string
}

// NewSandboxed requires a locally provisioned immutable image and rootless
// Podman with cgroup v2. No native host-interpreter fallback is allowed.
func NewSandboxed(ctx context.Context, nodeHeap, pythonMemory int, image string) (*Runtime, error) {
	r, err := newRuntime(nodeHeap, pythonMemory)
	if err != nil {
		return nil, err
	}
	if !imageID.MatchString(image) {
		return nil, errors.New("sandbox image must be a local sha256 image ID")
	}
	podman, err := exec.LookPath("podman")
	if err != nil {
		return nil, err
	}
	probe, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	info, err := exec.CommandContext(probe, podman, "--remote=false", "info", "--format", "json").Output()
	if err != nil {
		return nil, fmt.Errorf("inspect Podman host: %w", err)
	}
	if err = checkPodmanHost(info); err != nil {
		return nil, err
	}
	r.sandbox = &sandbox{podman: podman, image: image}
	if version := r.probe(probe, "/usr/bin/node"); version != "" {
		r.setNode("/usr/bin/node", version)
	}
	if version := r.probe(probe, "/usr/bin/python3"); version != "" {
		r.python, r.pythonVersion = "/usr/bin/python3", version
	}
	if r.node == "" && r.python == "" {
		return nil, errors.New("sandbox could not start any supported interpreter in the supplied image")
	}
	return r, nil
}

// checkPodmanHost reads the JSON report because its keys, unlike the Go template
// field names, are stable across Podman releases.
func checkPodmanHost(raw []byte) error {
	var info struct {
		Host struct {
			CgroupVersion string `json:"cgroupVersion"`
			Security      struct {
				Rootless bool `json:"rootless"`
			} `json:"security"`
		} `json:"host"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return fmt.Errorf("decode Podman host information: %w", err)
	}
	if !info.Host.Security.Rootless || info.Host.CgroupVersion != "v2" {
		return errors.New("native sandbox requires rootless Podman on cgroup v2")
	}
	return nil
}

func (s *sandbox) command(ctx context.Context, dir, bin string, args []string) *exec.Cmd {
	timeout := 10
	if deadline, ok := ctx.Deadline(); ok {
		timeout = max(1, int(time.Until(deadline).Seconds())+1)
	}
	flags := []string{"--remote=false", "--default-mounts-file=/dev/null", "run", "--rm", "-i", "--pull=never",
		"--image-volume=ignore", "--read-only", "--read-only-tmpfs=false",
		"--network=none", "--no-hosts", "--cap-drop=all", "--security-opt=no-new-privileges",
		"--userns=keep-id", "--ipc=private", "--pid=private", "--uts=private",
		"--memory=768m", "--memory-swap=768m", "--pids-limit=64", "--cpus=1", "--shm-size=16m",
		"--ulimit=nofile=128:128", "--timeout", fmt.Sprint(timeout), "--unsetenv-all",
		"--http-proxy=false",
		"--env=LANG=C.UTF-8", "--env=HOME=/nonexistent", "--env=TMPDIR=/tmp",
		"--tmpfs=/tmp:rw,noexec,nosuid,nodev,size=16m,mode=1777",
		"--entrypoint", bin,
	}
	if dir != "" {
		flags = append(flags, "--volume", dir+":/guest:ro,Z", "--workdir=/guest")
	}
	flags = append(flags, s.image)
	return exec.CommandContext(ctx, s.podman, append(flags, args...)...)
}

func (r *Runtime) probe(ctx context.Context, bin string) string {
	if bin == "" {
		return ""
	}
	cmd := exec.CommandContext(ctx, bin, "--version")
	if r.sandbox != nil {
		cmd = r.sandbox.command(ctx, "", bin, []string{"--version"})
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
