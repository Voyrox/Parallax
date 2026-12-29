package telemetry

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Voyrox/Parallax/src/core"
)

type counters struct {
	total uint64
	idle  uint64
	usage uint64
	quota float64
	scope string
}

type Sampler struct {
	previous counters
	at       time.Time
}

func read(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func fields(raw string) map[string]uint64 {
	out := map[string]uint64{}
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		value, err := strconv.ParseUint(f[1], 10, 64)
		if err == nil {
			out[strings.TrimSuffix(f[0], ":")] = value
		}
	}
	return out
}

func hostCPU(raw string) (counters, error) {
	first, _, _ := strings.Cut(raw, "\n")
	f := strings.Fields(first)
	if len(f) < 9 || f[0] != "cpu" {
		return counters{}, fmt.Errorf("invalid CPU counters")
	}
	var c counters
	for i := 1; i <= 8; i++ {
		n, err := strconv.ParseUint(f[i], 10, 64)
		if err != nil {
			return c, err
		}
		c.total += n
		if i == 4 || i == 5 {
			c.idle += n
		}
	}
	c.scope = "host"
	return c, nil
}

func cgroupPath() string {
	for _, line := range strings.Split(read("/proc/self/cgroup"), "\n") {
		if path, ok := strings.CutPrefix(line, "0::"); ok {
			dir := filepath.Join("/sys/fs/cgroup", filepath.Clean(path))
			if _, err := os.Stat(filepath.Join(dir, "cgroup.controllers")); err == nil {
				return dir
			}
			if _, err := os.Stat("/sys/fs/cgroup/cgroup.controllers"); err == nil {
				return "/sys/fs/cgroup"
			}
		}
	}
	return ""
}

func sample() (counters, uint64, uint64, error) {
	memory := fields(read("/proc/meminfo"))
	total, available := memory["MemTotal"]*1024, memory["MemAvailable"]*1024
	c, err := hostCPU(read("/proc/stat"))
	if err != nil || total == 0 || available > total {
		return counters{}, 0, 0, fmt.Errorf("host telemetry unavailable")
	}
	if dir := cgroupPath(); dir != "" {
		for p := dir; strings.HasPrefix(p, "/sys/fs/cgroup"); p = filepath.Dir(p) {
			if limit, e := strconv.ParseUint(read(filepath.Join(p, "memory.max")), 10, 64); e == nil {
				if limit == 0 {
					return counters{}, 0, 0, fmt.Errorf("zero cgroup memory limit")
				}
				used, e := strconv.ParseUint(read(filepath.Join(p, "memory.current")), 10, 64)
				if e != nil {
					return counters{}, 0, 0, e
				}
				remaining := uint64(0)
				if used < limit {
					remaining = limit - used
				}
				if remaining < available {
					available = remaining
					c.scope = "cgroup-v2"
				}
				if limit < total {
					total = limit
					c.scope = "cgroup-v2"
				}
			}
			if q := strings.Fields(read(filepath.Join(p, "cpu.max"))); len(q) == 2 {
				quota, e1 := strconv.ParseFloat(q[0], 64)
				period, e2 := strconv.ParseFloat(q[1], 64)
				if e1 == nil && e2 == nil && quota > 0 && period > 0 {
					capacity := quota / period
					if c.quota == 0 || capacity < c.quota {
						usage, ok := fields(read(filepath.Join(p, "cpu.stat")))["usage_usec"]
						if !ok {
							return counters{}, 0, 0, fmt.Errorf("cgroup CPU counters unavailable")
						}
						c.quota = capacity
						c.usage = usage
					}
				}
			}
			if p == "/sys/fs/cgroup" {
				break
			}
		}
		if c.quota > 0 || total != memory["MemTotal"]*1024 {
			c.scope = "cgroup-v2"
		}
	}
	return c, total, available, nil
}

func (s *Sampler) Next(now time.Time) *core.Resources {
	if !s.at.IsZero() && now.Sub(s.at) < time.Second {
		return nil
	}
	c, total, available, err := sample()
	if err != nil {
		s.at = time.Time{}
		return nil
	}
	prev, at := s.previous, s.at
	s.previous, s.at = c, now
	if at.IsZero() || prev.scope != c.scope || prev.quota != c.quota {
		return nil
	}
	var cpu float64
	if c.quota > 0 {
		if c.usage < prev.usage {
			return nil
		}
		cpu = 100 * float64(c.usage-prev.usage) / (float64(now.Sub(at).Microseconds()) * c.quota)
	} else {
		if c.total <= prev.total || c.idle < prev.idle || c.idle-prev.idle > c.total-prev.total {
			return nil
		}
		cpu = 100 * (1 - float64(c.idle-prev.idle)/float64(c.total-prev.total))
	}
	return &core.Resources{CPUPercent: math.Max(0, math.Min(100, cpu)), MemoryTotal: total, MemoryAvailable: available, Scope: c.scope}
}
