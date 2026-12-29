package api

import (
	"fmt"
	"io"
	"math"

	"github.com/Voyrox/Parallax/src/store"
)

func metricBool(v bool) int {
	if v {
		return 1
	}
	return 0
}

func writeMetrics(w io.Writer, m store.Metrics) {
	fmt.Fprintf(w, "# TYPE parallax_jobs gauge\nparallax_jobs{status=\"running\"} %d\nparallax_jobs{status=\"completed\"} %d\nparallax_jobs{status=\"failed\"} %d\n# TYPE parallax_checkpoints gauge\nparallax_checkpoints %d\n# TYPE parallax_active_workers gauge\nparallax_active_workers %d\n", m.Running, m.Completed, m.Failed, m.Checkpoints, m.ActiveNodes)
	fmt.Fprintf(w, "# TYPE parallax_checkpoint_retained_bytes gauge\nparallax_checkpoint_retained_bytes %d\n", m.RetainedBytes)
	fmt.Fprintln(w, "# TYPE parallax_migrations gauge")
	for _, status := range []string{"requested", "preparing", "committed", "activated", "completed", "aborted", "recovery_required"} {
		fmt.Fprintf(w, "parallax_migrations{status=%q} %d\n", status, m.Migrations[status])
	}
	for _, field := range []string{"count", "seconds"} {
		fmt.Fprintf(w, "# TYPE parallax_migration_phase_%s gauge\n", field)
		for _, name := range []string{"request_to_prepare", "prepare_to_commit", "commit_to_activation", "activation_to_resume"} {
			p := m.Phases[name]
			if field == "count" {
				fmt.Fprintf(w, "parallax_migration_phase_count{phase=%q} %d\n", name, p.Count)
			} else {
				fmt.Fprintf(w, "parallax_migration_phase_seconds{phase=%q} %g\n", name, p.Seconds)
			}
		}
	}
	fmt.Fprintln(w, "# TYPE parallax_commit_requests_total counter")
	var count uint64
	for i, outcome := range []string{"checkpoint", "conflict", "invalid", "error", "guest_failed"} {
		n := m.Observations.Commits[i]
		count += n
		fmt.Fprintf(w, "parallax_commit_requests_total{outcome=%q} %d\n", outcome, n)
	}
	fmt.Fprintf(w, "# TYPE parallax_commit_duration_seconds summary\nparallax_commit_duration_seconds_count %d\nparallax_commit_duration_seconds_sum %g\n", count, m.Observations.CommitSeconds)
	fmt.Fprintf(w, "# TYPE parallax_checkpoint_written_bytes_total counter\nparallax_checkpoint_written_bytes_total %d\n", m.Observations.CheckpointBytes)
	fmt.Fprintln(w, "# TYPE parallax_scheduler_ticks_total counter")
	for i, outcome := range []string{"idle", "auto", "drain", "recovery", "error"} {
		fmt.Fprintf(w, "parallax_scheduler_ticks_total{outcome=%q} %d\n", outcome, m.Observations.Schedules[i])
	}
	for _, metric := range []struct {
		name  string
		value func(int) (float64, bool)
	}{
		{"online", func(i int) (float64, bool) { return float64(metricBool(m.Nodes[i].Online)), true }},
		{"draining", func(i int) (float64, bool) { return float64(metricBool(m.Nodes[i].Draining)), true }},
		{"running_jobs", func(i int) (float64, bool) { return float64(m.Nodes[i].RunningJobs), true }},
		{"reserved_jobs", func(i int) (float64, bool) { return float64(m.Nodes[i].ReservedJobs), true }},
		{"heartbeat_age_seconds", func(i int) (float64, bool) {
			return math.Max(0, m.At.Sub(m.Nodes[i].LastSeen).Seconds()), !m.Nodes[i].LastSeen.IsZero()
		}},
		{"resource_age_seconds", func(i int) (float64, bool) {
			n := m.Nodes[i]
			if n.ResourceAt == nil {
				return 0, false
			}
			return math.Max(0, m.At.Sub(*n.ResourceAt).Seconds()), true
		}},
		{"cpu_percent", func(i int) (float64, bool) {
			n := m.Nodes[i]
			if n.Resources == nil {
				return 0, false
			}
			return n.Resources.CPUPercent, true
		}},
		{"memory_available_bytes", func(i int) (float64, bool) {
			n := m.Nodes[i]
			if n.Resources == nil {
				return 0, false
			}
			return float64(n.Resources.MemoryAvailable), true
		}},
		{"memory_total_bytes", func(i int) (float64, bool) {
			n := m.Nodes[i]
			if n.Resources == nil {
				return 0, false
			}
			return float64(n.Resources.MemoryTotal), true
		}},
	} {
		fmt.Fprintf(w, "# TYPE parallax_worker_%s gauge\n", metric.name)
		for i, n := range m.Nodes {
			if value, ok := metric.value(i); ok {
				fmt.Fprintf(w, "parallax_worker_%s{node=%q} %g\n", metric.name, n.ID, value)
			}
		}
	}
}
