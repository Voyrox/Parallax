package demo

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"time"

	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/wasm"
)

const (
	width      = 1024
	height     = 640
	batch      = 6
	iterations = 1500
)

var errBusy = errors.New("a render is already running")

// run is what the page knows about the current job. Everything in it is
// observed from the coordinator's stored job, not assumed.
type run struct {
	id         string
	status     string
	owner      string
	target     string
	failure    string
	sequence   uint64
	generation uint64
	kills      int
	lost       int
	rows       []string // worker that produced each saved row
	pixels     []byte
	digest     string
}

func input() []byte {
	var b bytes.Buffer
	// Writes to a bytes.Buffer with fixed-size values cannot fail.
	for _, v := range []any{uint32(width), uint32(height), uint32(batch), uint32(iterations), -0.7453, 0.1127, 0.012} {
		if err := binary.Write(&b, binary.LittleEndian, v); err != nil {
			panic(err)
		}
	}
	return b.Bytes()
}

// renderReference renders the same image in this process, without interruption.
func (c *cluster) renderReference(ctx context.Context) error {
	r := wasm.New(ctx)
	job := core.Job{Input: input(), InputDigest: core.Digest(input()), Module: c.module.Digest, Status: core.Running, Generation: 1}
	for {
		step, err := r.Step(ctx, core.Assignment{Job: job, Module: c.module})
		if err != nil {
			return errors.Join(err, r.Close(context.Background()))
		}
		job.Sequence++
		job.State, job.StateDigest = step.State, core.Digest(step.State)
		if step.Done {
			c.mu.Lock()
			c.want = core.Digest(step.Result)
			c.mu.Unlock()
			return r.Close(context.Background())
		}
	}
}

// begin submits a new render once every worker is available.
func (c *cluster) begin(ctx context.Context) error {
	c.mu.Lock()
	if c.run.status == core.Running || c.run.status == "starting" {
		c.mu.Unlock()
		return errBusy
	}
	previous := c.run
	c.run = run{status: "starting"}
	c.mu.Unlock()
	job, err := c.submit(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.run = previous
		return err
	}
	c.run = run{id: job.ID, status: job.Status, owner: job.Owner, generation: job.Generation}
	return nil
}

func (c *cluster) submit(ctx context.Context) (core.Job, error) {
	for _, id := range workerIDs {
		if err := c.start(id); err != nil {
			return core.Job{}, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		nodes, err := c.store.NodeSnapshot()
		if err != nil {
			return core.Job{}, err
		}
		online := 0
		for _, node := range nodes {
			if node.Online {
				online++
			}
		}
		if online == len(workerIDs) {
			return c.store.Submit(core.SubmitRequest{Module: c.module.Digest, Input: input()})
		}
		select {
		case <-ctx.Done():
			return core.Job{}, errors.New("the workers did not start in time")
		case <-ticker.C:
		}
	}
}

// advance runs the scheduler and records the job's latest saved progress.
func (c *cluster) advance() error {
	if _, err := c.store.Schedule(); err != nil {
		return err
	}
	c.mu.Lock()
	id, status := c.run.id, c.run.status
	c.mu.Unlock()
	if status != core.Running {
		return nil
	}
	job, err := c.store.Job(id)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.run.id == id {
		c.run.observe(job)
	}
	return nil
}

func (r *run) observe(job core.Job) {
	r.status, r.owner, r.target, r.failure = job.Status, job.Owner, job.Target, job.Error
	r.sequence, r.generation = job.Sequence, job.Generation
	if len(job.State) >= 4 {
		saved := int(binary.LittleEndian.Uint32(job.State))
		if saved < len(r.rows) {
			r.lost += len(r.rows) - saved
			r.rows = r.rows[:saved]
		}
		for len(r.rows) < saved {
			r.rows = append(r.rows, job.Owner)
		}
		r.pixels = job.State[4:]
	}
	if job.Status == core.Completed {
		r.digest = core.Digest(job.Result)
	}
}
