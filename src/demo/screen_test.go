package demo

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Voyrox/Parallax/src/core"
)

var escapes = regexp.MustCompile(`\x1b\[[?0-9;]*[a-zA-Z]`)

func snapshot(owner string, generation uint64, rows int, alive ...bool) view {
	v := view{Run: "job", Status: core.Running, Owner: owner, Generation: generation, Width: width, Height: height, Rows: []string{}}
	for range rows {
		v.Rows = append(v.Rows, "NN001")
	}
	for i, id := range workerIDs {
		w := workerView{ID: id, PID: 4190000 + i, Alive: alive[i]}
		if !w.Alive {
			w.PID, w.Waiting = 0, 1500
		}
		v.Workers = append(v.Workers, w)
	}
	return v
}

func newPlayer() *player {
	return &player{dead: map[string]time.Time{}, screen: screen{colours: true}}
}

func TestScreenFitsEveryTerminal(t *testing.T) {
	now := time.Now()
	for _, size := range [][2]int{{1, 1}, {40, 10}, {80, 23}, {80, 60}, {120, 34}, {300, 24}, {2600, 700}, {250, 80}} {
		p := newPlayer()
		for i, v := range []view{snapshot("NN001", 1, 0, true, true, true), snapshot("NN001", 1, 300, false, true, true), snapshot("NN002", 2, height, true, true, true)} {
			at := now.Add(time.Duration(i) * time.Second)
			p.record(v, at)
			p.screen.last = nil // Draw every row.
			text := p.screen.draw(p.scene(v, make([]byte, len(v.Rows)*width), at), size[0], size[1])
			lines := regexp.MustCompile(`\x1b\[\d+;1H`).Split(text, -1)[1:]
			if len(lines) != size[1] {
				t.Fatalf("%v: drew %d lines", size, len(lines))
			}
			for _, line := range lines {
				if got := utf8.RuneCountInString(escapes.ReplaceAllString(line, "")); got != size[0] {
					t.Fatalf("%v: line is %d cells wide", size, got)
				}
			}
			if plain := escapes.ReplaceAllString(text, ""); size[0] >= minWidth && size[1] >= minHeight {
				for _, want := range []string{"Keep the job", "NN003", "ACTIVITY", "quit"} {
					if !strings.Contains(plain, want) {
						t.Errorf("%v: missing %q", size, want)
					}
				}
			}
		}
	}
}

func TestScreenSendsOnlyChangedRows(t *testing.T) {
	p, now := newPlayer(), time.Now()
	v := snapshot("NN001", 1, 0, true, true, true)
	p.record(v, now)
	first := p.screen.draw(p.scene(v, nil, now), 100, 30)
	second := p.screen.draw(p.scene(v, nil, now), 100, 30)
	if len(second) > 40 || len(first) < 1000 {
		t.Fatalf("first frame %d bytes, unchanged frame %d bytes", len(first), len(second))
	}
}

func TestActivityAndChaos(t *testing.T) {
	p, now := newPlayer(), time.Now()
	p.chaos = true
	step := func(after time.Duration, v view) (string, []string) {
		now = now.Add(after)
		p.record(v, now)
		return p.wreak(v, now)
	}
	if kill, start := step(0, snapshot("NN001", 1, 0, true, true, true)); kill != "" || start != nil {
		t.Fatalf("too early: %q %v", kill, start)
	}
	if kill, _ := step(chaosPause, snapshot("NN001", 1, 60, true, true, true)); kill != "NN001" {
		t.Fatalf("killed %q", kill)
	}
	if kill, start := step(time.Second, snapshot("NN001", 1, 60, false, true, true)); kill != "" || start != nil {
		t.Fatalf("while recovering: %q %v", kill, start)
	}
	if kill, _ := step(lease, snapshot("NN002", 2, 60, false, true, true)); kill != "" {
		t.Fatalf("killed %q straight after the takeover", kill)
	}
	if _, start := step(chaosRest-lease, snapshot("NN002", 2, 80, false, true, true)); !slices.Equal(start, []string{"NN001"}) {
		t.Fatalf("revived %v", start)
	}
	done := snapshot("NN002", 2, height, true, true, true)
	done.Status, done.Kills = core.Completed, 1
	same := true
	done.Match = &same
	step(time.Second, done)
	var got []string
	for _, e := range p.events {
		got = append(got, strings.TrimSpace(e.who+" "+e.text))
	}
	want := []string{"NN001 started the job", "NN001 killed", "NN002 resumed at row 60", "NN001 back online", "image finished"}
	if !slices.Equal(got, want) || p.chaos {
		t.Fatalf("activity %q, chaos %v", got, p.chaos)
	}
	if line := p.summary(); !strings.HasPrefix(line, "Survived 1 kill in 0:") || !strings.Contains(line, "0 saved rows lost. Image identical") {
		t.Fatal(line)
	}
}

func TestQuartersKeepEdges(t *testing.T) {
	a, b := rgb{200, 0, 0}, rgb{0, 0, 200}
	for want, colours := range map[cell][4]rgb{
		{char: ' ', bg: a}:        {a, a, a, a},
		{char: '▀', fg: a, bg: b}: {a, a, b, b},
		{char: '▌', fg: a, bg: b}: {a, b, a, b},
		{char: '▛', fg: a, bg: b}: {a, a, a, b},
		{char: '▘', fg: a, bg: b}: {a, b, b, b},
	} {
		if got := quarters(colours); got != want {
			t.Errorf("quarters(%v) = %+v, want %+v", colours, got, want)
		}
	}
}

func TestPlainKeysSkipEscapeSequences(t *testing.T) {
	for in, want := range map[string]string{"x": "x", "\x1b[Ax": "x", "1\x1bOPc": "1c", "\x1b[15~q": "q", "\x1b": "", "\x1b[1;5C": ""} {
		if got := string(plainKeys([]byte(in))); got != want {
			t.Errorf("plainKeys(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestColourFallback(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	if !trueColour(env(map[string]string{"TERM": "xterm-256color"})) || trueColour(env(map[string]string{"TERM_PROGRAM": "Apple_Terminal"})) || !trueColour(env(map[string]string{"TERM": "screen", "COLORTERM": "truecolor"})) {
		t.Error("wrong colour support")
	}
	for c, want := range map[rgb]int{{}: 16, {255, 255, 255}: 255, {255, 0, 0}: 196, {8, 8, 8}: 232} {
		if got := indexed(c); got != want {
			t.Errorf("indexed(%v) = %d, want %d", c, got, want)
		}
	}
}
