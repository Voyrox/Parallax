package scheduler

import (
	"testing"
	"time"

	"github.com/Voyrox/Parallax/src/core"
)

func worker(id string, now time.Time, cpu float64, available uint64, n int) Worker {
	return Worker{Node: core.Node{ID: id, LastSeen: now, ResourceAt: &now, Resources: &core.Resources{CPUPercent: cpu, MemoryTotal: 100, MemoryAvailable: available, Scope: "host"}}, Running: n}
}

func TestPlacement(t *testing.T) {
	now := time.Now()
	a, b := worker("a", now, 92, 10, 0), worker("b", now, 15, 70, 1)
	nodes := []Worker{b, a}
	c := Default()
	if got := New(c).Place(nodes, "wasm", now); got != "a" {
		t.Fatal(got)
	}
	c.Placement = Capacity
	if got := New(c).Place(nodes, "wasm", now); got != "b" {
		t.Fatal(got)
	}
	b.Reserved = 3
	a.Node.Resources.CPUPercent = 10
	a.Node.Resources.MemoryAvailable = 80
	if got := New(c).Place([]Worker{a, b}, "wasm", now); got != "a" {
		t.Fatal(got)
	}
	if got := New(c).Place(nodes, "python", now); got != "" {
		t.Fatal("incompatible placement", got)
	}
	c.Placement = RoundRobin
	p := New(c)
	for _, want := range []string{"a", "b", "a"} {
		got := p.Place(nodes, "wasm", now)
		if got != want {
			t.Fatalf("want %s got %s", want, got)
		}
		p.Placed(got)
	}
}

func TestRelocation(t *testing.T) {
	now := time.Now()
	c := Default()
	c.Auto = true
	p := New(c)
	job := Job{ID: "job", Owner: "a", Language: "wasm", FirstCheckpoint: now.Add(-time.Minute)}
	nodes := []Worker{worker("a", now, 95, 15, 3), worker("b", now, 10, 80, 0)}
	for i := 0; i < 5; i++ {
		if p.Relocate(nodes, []Job{job}, now, 0) != nil {
			t.Fatal("duplicate sample counted")
		}
	}
	for i := 1; i <= 2; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		nodes = []Worker{worker("a", at, 95, 15, 3), worker("b", at, 10, 80, 0)}
		d := p.Relocate(nodes, []Job{job}, at, 0)
		if i == 1 && d != nil {
			t.Fatal("migrated too early")
		}
		if i == 2 && (d == nil || d.Source != "a" || d.Target != "b") {
			t.Fatalf("decision: %+v", d)
		}
	}
	now = now.Add(2 * time.Second)
	if p.Relocate(nodes, []Job{job}, now, 1) != nil {
		t.Fatal("budget exceeded")
	}
	job.LastMigration = now
	if p.Relocate(nodes, []Job{job}, now, 0) != nil {
		t.Fatal("cooldown ignored")
	}
	job.LastMigration = time.Time{}
	if p.Relocate(nodes, []Job{job}, now.Add(10*time.Second), 0) != nil {
		t.Fatal("stale telemetry accepted")
	}
	p = New(c)
	for i := 0; i < 6; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		cpu := 95.0
		if i%2 == 1 {
			cpu = 20
		}
		nodes = []Worker{worker("a", at, cpu, 80, 1), worker("b", at, 10, 80, 0)}
		if p.Relocate(nodes, []Job{job}, at, 0) != nil {
			t.Fatal("oscillation triggered relocation")
		}
	}
}

func TestReservations(t *testing.T) {
	now := time.Now()
	c := Default()
	c.Auto = true
	c.Samples = 2
	p := New(c)
	j := Job{ID: "job", Owner: "a", Language: "python", FirstCheckpoint: now.Add(-time.Minute)}
	for i := 0; i < 2; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		a, b, d := worker("a", at, 90, 20, 3), worker("b", at, 10, 90, 0), worker("c", at, 20, 80, 0)
		a.Node.Languages = []string{"python"}
		d.Node.Languages = []string{"python"}
		d.Reserved = 5
		if p.Relocate([]Worker{a, b, d}, []Job{j}, at, 0) != nil {
			t.Fatal("selected incompatible or reserved worker")
		}
	}
}

func TestHeartbeatTTL(t *testing.T) {
	now := time.Now()
	workers := []Worker{{Node: core.Node{ID: "node-a", LastSeen: now.Add(-5 * time.Second)}}}
	config := Default()
	if got := New(config).Place(workers, core.LanguageWasm, now); got != "node-a" {
		t.Errorf("default TTL placed on %q", got)
	}
	config.HeartbeatTTL, config.Freshness = 3*time.Second, time.Second
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := New(config).Place(workers, core.LanguageWasm, now); got != "" {
		t.Errorf("placed on expired worker %q", got)
	}
	for _, ttl := range []time.Duration{0, time.Millisecond, core.HeartbeatTTL + 1} {
		config.HeartbeatTTL = ttl
		if config.Validate() == nil {
			t.Errorf("accepted TTL %s", ttl)
		}
	}
}
