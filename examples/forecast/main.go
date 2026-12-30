// Command forecast estimates when a project will finish by simulating its plan
// on several Parallax workers at once and merging their results.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"time"

	parallax "github.com/Voyrox/Parallax/sdk/go"
)

//go:embed simulate.js
var guest []byte

//go:embed plan.json
var demoPlan []byte

type task struct {
	Name   string  `json:"name"`
	Best   float64 `json:"best"`
	Likely float64 `json:"likely"`
	Worst  float64 `json:"worst"`
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("forecast", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	planFile := flag.String("plan", "", "JSON plan (default: the bundled demo)")
	jobs := flag.Int("jobs", 4, "simulations to run in parallel")
	trials := flag.Int("trials", 250_000, "trials per simulation")
	flag.Parse()
	if *jobs < 1 || *trials < 1 {
		return errors.New("jobs and trials must be positive")
	}

	raw := demoPlan
	if *planFile != "" {
		var err error
		if raw, err = os.ReadFile(*planFile); err != nil {
			return err
		}
	}
	tasks, err := parsePlan(raw)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	client, err := parallax.Connect(ctx, os.Getenv("PARALLAX_URL"),
		parallax.WithToken(os.Getenv("PARALLAX_TOKEN")), parallax.WithCAFile(os.Getenv("PARALLAX_CA_FILE")))
	if err != nil {
		return fmt.Errorf("connect (is PARALLAX_URL set?): %w", err)
	}
	module, err := client.DeployLanguage(ctx, "forecast", "javascript", guest)
	if err != nil {
		return fmt.Errorf("deploy guest: %w", err)
	}

	// Submit everything first so that the coordinator can spread the jobs out.
	handles := make([]*parallax.JobHandle, *jobs)
	for i := range handles {
		input := map[string]any{"tasks": tasks, "trials": *trials, "seed": i + 1}
		if handles[i], err = client.Run(ctx, module.Digest, input); err != nil {
			return fmt.Errorf("submit simulation %d: %w", i+1, err)
		}
	}
	days := map[int]int{}
	for i, handle := range handles {
		job, err := handle.Wait(ctx, parallax.WithInterval(250*time.Millisecond))
		if err != nil {
			return fmt.Errorf("simulation %d: %w", i+1, err)
		}
		var result map[int]int
		if err := handle.DecodeResult(&result); err != nil {
			return fmt.Errorf("simulation %d: %w", i+1, err)
		}
		for day, count := range result {
			days[day] += count
		}
		fmt.Printf("Simulation %d finished on %s\n", i+1, job.Owner)
	}

	fmt.Printf("\n%d tasks, %d simulated projects\n\n", len(tasks), *jobs**trials)
	for _, p := range []int{50, 80, 95} {
		fmt.Printf("  %d%% chance of finishing within %d working days\n", p, percentile(days, p))
	}
	return nil
}

func parsePlan(raw []byte) ([]task, error) {
	var tasks []task
	if err := json.Unmarshal(raw, &tasks); err != nil {
		return nil, fmt.Errorf("read plan: %w", err)
	}
	if len(tasks) == 0 {
		return nil, errors.New("the plan has no tasks")
	}
	for _, t := range tasks {
		if t.Best < 0 || t.Best > t.Likely || t.Likely > t.Worst {
			return nil, fmt.Errorf("task %q needs 0 <= best <= likely <= worst", t.Name)
		}
	}
	return tasks, nil
}

// percentile returns the first day by which at least p percent of runs finished.
func percentile(days map[int]int, p int) int {
	order, total := make([]int, 0, len(days)), 0
	for day, count := range days {
		order = append(order, day)
		total += count
	}
	slices.Sort(order)
	seen := 0
	for _, day := range order {
		if seen += days[day]; seen*100 >= total*p {
			return day
		}
	}
	return 0
}
