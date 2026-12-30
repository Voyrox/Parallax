package main

import "testing"

func TestPercentile(t *testing.T) {
	days := map[int]int{10: 50, 11: 30, 20: 20}
	for p, want := range map[int]int{50: 10, 80: 11, 95: 20} {
		if got := percentile(days, p); got != want {
			t.Errorf("percentile(%d) = %d, want %d", p, got, want)
		}
	}
	if got := percentile(nil, 50); got != 0 {
		t.Errorf("empty percentile = %d", got)
	}
}

func TestParsePlan(t *testing.T) {
	if tasks, err := parsePlan(demoPlan); err != nil || len(tasks) != 6 {
		t.Fatalf("demo plan: %d tasks, %v", len(tasks), err)
	}
	for _, raw := range []string{`{`, `[]`, `[{"name":"x","best":3,"likely":2,"worst":4}]`} {
		if _, err := parsePlan([]byte(raw)); err == nil {
			t.Errorf("accepted plan %s", raw)
		}
	}
}
