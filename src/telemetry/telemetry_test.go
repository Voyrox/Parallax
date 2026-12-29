package telemetry

import (
	"testing"
	"time"

	"github.com/Voyrox/Parallax/src/scheduler"
)

func TestHostCPU(t *testing.T) {
	c, err := hostCPU("cpu 100 20 30 400 50 10 20 5 9 8\ncpu0 1")
	if err != nil || c.total != 635 || c.idle != 450 {
		t.Fatalf("counters: %+v %v", c, err)
	}
	if _, err = hostCPU("cpu bad"); err == nil {
		t.Fatal("invalid counters accepted")
	}
}

func TestSampler(t *testing.T) {
	var sample Sampler
	now := time.Now()
	if got := sample.Next(now); got != nil {
		t.Fatal("first sample should require baseline")
	}
	if got := sample.Next(now.Add(time.Millisecond)); got != nil {
		t.Fatal("too early")
	}
	time.Sleep(1100 * time.Millisecond)
	if got := sample.Next(time.Now()); got != nil && !scheduler.ValidResources(*got) {
		t.Fatalf("invalid telemetry %+v", got)
	}
}
