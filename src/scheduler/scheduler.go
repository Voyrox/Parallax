package scheduler

import (
	"errors"
	"math"
	"sort"
	"time"

	"github.com/Voyrox/Parallax/src/core"
)

const (
	LeastJobs  = "least-jobs"
	RoundRobin = "round-robin"
	Capacity   = "capacity"
)

type Config struct {
	Placement string
	// HeartbeatTTL is how long a silent worker keeps its jobs before it counts as offline.
	HeartbeatTTL    time.Duration
	Auto            bool
	AutoRecover     bool
	RecoveryBackoff time.Duration
	RequestTimeout  time.Duration
	PrepareTimeout  time.Duration
	Freshness       time.Duration
	Cooldown        time.Duration
	Dwell           time.Duration
	Samples         int
	Budget          int
	Margin          float64
}

func Default() Config {
	return Config{Placement: LeastJobs, HeartbeatTTL: core.HeartbeatTTL, RecoveryBackoff: 5 * time.Second, RequestTimeout: 30 * time.Second, PrepareTimeout: 30 * time.Second, Freshness: 8 * time.Second, Cooldown: 60 * time.Second, Dwell: 10 * time.Second, Samples: 3, Budget: 1, Margin: 0.75}
}

func (c Config) Validate() error {
	if c.Placement != LeastJobs && c.Placement != RoundRobin && c.Placement != Capacity {
		return errors.New("invalid placement policy")
	}
	if c.HeartbeatTTL < time.Second || c.HeartbeatTTL > core.HeartbeatTTL {
		return errors.New("heartbeat TTL must be between 1s and 30s")
	}
	if c.Freshness <= 0 || c.Freshness >= c.HeartbeatTTL || c.RecoveryBackoff <= 0 || c.RecoveryBackoff > time.Hour || c.RequestTimeout <= 0 || c.RequestTimeout > time.Hour || c.PrepareTimeout <= 0 || c.PrepareTimeout > time.Hour || c.Cooldown <= 0 || c.Dwell <= 0 || c.Samples < 2 || c.Samples > 20 || c.Budget < 1 || c.Budget > 100 || math.IsNaN(c.Margin) || math.IsInf(c.Margin, 0) || c.Margin <= 0 || c.Margin > 1 {
		return errors.New("invalid scheduler configuration")
	}
	return nil
}

type Worker struct {
	Node     core.Node
	Running  int
	Reserved int
}

type Job struct {
	ID              string
	Owner           string
	Language        string
	StateBytes      int
	FirstCheckpoint time.Time
	LastMigration   time.Time
}

type Decision struct {
	JobID       string
	Source      string
	Target      string
	Improvement float64
	TargetScore float64
	RequestID   string
	Reason      string
}

type observation struct {
	at    time.Time
	count int
}

type Policy struct {
	Config       Config
	cursor       string
	observations map[string]observation
}

func New(c Config) *Policy {
	return &Policy{Config: c, observations: map[string]observation{}}
}

func ValidResources(r core.Resources) bool {
	return !math.IsNaN(r.CPUPercent) && !math.IsInf(r.CPUPercent, 0) && r.CPUPercent >= 0 && r.CPUPercent <= 100 && r.MemoryTotal > 0 && r.MemoryAvailable <= r.MemoryTotal && (r.Scope == "host" || r.Scope == "cgroup-v2")
}

func fresh(w Worker, now time.Time, c Config) bool {
	return w.Node.Resources != nil && w.Node.ResourceAt != nil && ValidResources(*w.Node.Resources) && !w.Node.ResourceAt.After(now) && now.Sub(*w.Node.ResourceAt) <= c.Freshness
}

func (p *Policy) eligible(w Worker, language string, now time.Time) bool {
	return !w.Node.Draining && !w.Node.LastSeen.After(now) && now.Sub(w.Node.LastSeen) < p.Config.HeartbeatTTL && core.Supports(w.Node.Languages, language)
}

func pressure(w Worker) float64 {
	r := w.Node.Resources
	return 2*r.CPUPercent/100 + 1 - float64(r.MemoryAvailable)/float64(r.MemoryTotal)
}

func score(w Worker) float64 { return float64(w.Running+w.Reserved) + pressure(w) }

func overloaded(w Worker) bool {
	r := w.Node.Resources
	return w.Running >= 2 || r.CPUPercent >= 80 || float64(r.MemoryAvailable)/float64(r.MemoryTotal) <= 0.2
}

func headroom(w Worker) bool {
	r := w.Node.Resources
	return r.CPUPercent <= 65 && float64(r.MemoryAvailable)/float64(r.MemoryTotal) >= 0.25
}

func (p *Policy) Place(workers []Worker, language string, now time.Time) string {
	valid := []Worker{}
	for _, w := range workers {
		if p.eligible(w, language, now) {
			valid = append(valid, w)
		}
	}
	sort.Slice(valid, func(i, j int) bool { return valid[i].Node.ID < valid[j].Node.ID })
	if len(valid) == 0 {
		return ""
	}
	if p.Config.Placement == RoundRobin {
		for _, w := range valid {
			if w.Node.ID > p.cursor {
				return w.Node.ID
			}
		}
		return valid[0].Node.ID
	}
	owner := ""
	best := math.Inf(1)
	for _, w := range valid {
		if p.Config.Placement == Capacity && fresh(w, now, p.Config) && headroom(w) {
			if value := score(w); value < best {
				owner = w.Node.ID
				best = value
			}
		}
	}
	if owner != "" {
		return owner
	}
	if p.Config.Placement == Capacity {
		for _, w := range valid {
			if fresh(w, now, p.Config) {
				return ""
			}
		}
	}
	for _, w := range valid {
		if value := float64(w.Running + w.Reserved); value < best {
			owner = w.Node.ID
			best = value
		}
	}
	return owner
}

func (p *Policy) Placed(id string) { p.cursor = id }

func (p *Policy) Relocate(workers []Worker, jobs []Job, now time.Time, active int) *Decision {
	current := map[string]Worker{}
	for _, w := range workers {
		id := w.Node.ID
		if !fresh(w, now, p.Config) || now.Sub(w.Node.LastSeen) >= p.Config.HeartbeatTTL || w.Node.Draining {
			delete(p.observations, id)
			continue
		}
		current[id] = w
		obs := p.observations[id]
		if !overloaded(w) {
			obs.count = 0
		}
		if w.Node.ResourceAt.After(obs.at) {
			if now.Sub(obs.at) > p.Config.Freshness {
				obs.count = 0
			}
			obs.at = *w.Node.ResourceAt
			if overloaded(w) && obs.count < p.Config.Samples {
				obs.count++
			}
		}
		p.observations[id] = obs
	}
	for id := range p.observations {
		if _, ok := current[id]; !ok {
			delete(p.observations, id)
		}
	}
	if !p.Config.Auto || active >= p.Config.Budget {
		return nil
	}
	var best *Decision
	for _, j := range jobs {
		source, ok := current[j.Owner]
		if !ok || p.observations[j.Owner].count < p.Config.Samples || j.FirstCheckpoint.IsZero() || now.Sub(j.FirstCheckpoint) < p.Config.Dwell || (!j.LastMigration.IsZero() && now.Sub(j.LastMigration) < p.Config.Cooldown) {
			continue
		}
		for id, target := range current {
			if id == j.Owner || !p.eligible(target, j.Language, now) || !headroom(target) {
				continue
			}
			before := score(source)
			after := math.Max(before-1, score(target)+1)
			penalty := float64(j.StateBytes) / float64(core.MaxState) * 0.25
			improvement := before - after - penalty
			if improvement < p.Config.Margin {
				continue
			}
			candidate := Decision{JobID: j.ID, Source: j.Owner, Target: id, Improvement: improvement, TargetScore: score(target) + 1}
			if best == nil || candidate.Improvement > best.Improvement || candidate.Improvement == best.Improvement && (candidate.TargetScore < best.TargetScore || candidate.TargetScore == best.TargetScore && (candidate.JobID < best.JobID || candidate.JobID == best.JobID && candidate.Target < best.Target)) {
				best = &candidate
			}
		}
	}
	return best
}

func (p *Policy) Relocated(source string) {
	obs := p.observations[source]
	obs.count = 0
	p.observations[source] = obs
}
