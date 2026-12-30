package demo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Voyrox/Parallax/src/core"
)

const (
	enterScreen = "\x1b[?1049h\x1b[?25l\x1b[?7l"
	leaveScreen = "\x1b[0m\x1b[?7h\x1b[?25h\x1b[?1049l"

	// chaosPause is how long a worker may render before chaos mode kills it.
	chaosPause = 2500 * time.Millisecond
	// chaosRest is how long chaos mode leaves a worker dead: long enough for
	// the job to visit both of the others.
	chaosRest = 2*lease + chaosPause
)

func requireTerminal(in, out *os.File) error {
	if _, err := unix.IoctlGetTermios(int(in.Fd()), unix.TCGETS); err != nil {
		return errors.New("the demo needs an interactive terminal; use --web to open it in a browser")
	}
	if _, err := unix.IoctlGetWinsize(int(out.Fd()), unix.TIOCGWINSZ); err != nil {
		return errors.New("the demo needs an interactive terminal; use --web to open it in a browser")
	}
	return nil
}

// rawMode delivers single key presses without echo and returns a restore function.
func rawMode(f *os.File) (func() error, error) {
	fd := int(f.Fd())
	saved, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return nil, err
	}
	raw := *saved
	raw.Iflag &^= unix.IXON | unix.ICRNL
	raw.Lflag &^= unix.ECHO | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &raw); err != nil {
		return nil, err
	}
	return func() error { return unix.IoctlSetTermios(fd, unix.TCSETS, saved) }, nil
}

// heldLog keeps the start of any log output until the screen is free again.
type heldLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (h *heldLog) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.buf.Len()+len(p) <= 64<<10 {
		return h.buf.Write(p)
	}
	return len(p), nil
}

// play draws the demo on the terminal until the viewer quits.
func play(ctx context.Context, c *cluster, in, out *os.File, failed <-chan error) (retErr error) {
	restore, err := rawMode(in)
	if err != nil {
		return err
	}
	var held heldLog
	previous := log.Writer()
	log.SetOutput(&held)
	p := &player{cluster: c, dead: map[string]time.Time{}, screen: screen{colours: trueColour(os.Getenv)}}
	defer func() {
		log.SetOutput(previous)
		_, writeErr := io.WriteString(out, leaveScreen)
		retErr = errors.Join(retErr, writeErr, restore())
		if held.buf.Len() > 0 {
			_, err := previous.Write(held.buf.Bytes())
			retErr = errors.Join(retErr, err)
		}
		if line := p.summary(); line != "" && retErr == nil {
			_, retErr = fmt.Fprintln(out, line)
		}
	}()
	if _, err := io.WriteString(out, enterScreen); err != nil {
		return err
	}

	keys := make(chan byte, 16)
	go readKeys(in, keys)
	p.begin(ctx)
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-failed:
			return err
		case key, open := <-keys:
			if !open || !p.press(ctx, key) {
				return nil
			}
		case <-ticker.C:
			if err := c.advance(); err != nil {
				return err
			}
			size, err := unix.IoctlGetWinsize(int(out.Fd()), unix.TIOCGWINSZ)
			if err != nil {
				return err
			}
			frame := p.frame(int(size.Col), int(size.Row), time.Now())
			if _, err := io.WriteString(out, frame); err != nil {
				return err
			}
		}
	}
}

func readKeys(in io.Reader, keys chan<- byte) {
	defer close(keys)
	chunk := make([]byte, 64)
	for {
		n, err := in.Read(chunk)
		if err != nil {
			return
		}
		for _, key := range plainKeys(chunk[:n]) {
			keys <- key
		}
	}
}

// plainKeys drops the escape sequences sent by arrow and function keys, whose
// letters would otherwise look like commands.
func plainKeys(chunk []byte) []byte {
	var keys []byte
	for i := 0; i < len(chunk); i++ {
		if chunk[i] != 0x1b {
			keys = append(keys, chunk[i])
			continue
		}
		if i++; i < len(chunk) && (chunk[i] == '[' || chunk[i] == 'O') {
			for i++; i < len(chunk) && (chunk[i] < 0x40 || chunk[i] > 0x7e); i++ {
			}
		}
	}
	return keys
}

type event struct {
	at   time.Duration
	icon rune
	tone rgb
	who  string
	text string
}

// player turns key presses into cluster actions and snapshots into frames.
type player struct {
	cluster  *cluster
	screen   screen
	previous view
	started  time.Time
	finished time.Time
	owned    time.Time            // when the current owner took the job
	dead     map[string]time.Time // when each stopped worker was first seen dead
	resumed  time.Time
	from     int
	events   []event
	chaos    bool
	mu       sync.Mutex
	problem  string
}

func (p *player) report(err error) {
	if err != nil && !errors.Is(err, errBusy) {
		p.mu.Lock()
		p.problem = err.Error()
		p.mu.Unlock()
	}
}

func (p *player) begin(ctx context.Context) {
	p.report(nil)
	go func() { p.report(p.cluster.begin(ctx)) }()
}

// press handles one key and reports whether the demo should continue.
func (p *player) press(ctx context.Context, key byte) bool {
	switch key {
	case 'q', 'Q', 3, 4:
		return false
	case 'c', 'C':
		p.chaos = !p.chaos
		p.owned = time.Now()
	case 'x', 'X':
		p.chaos = false
		for _, id := range workerIDs {
			p.report(p.cluster.kill(id))
		}
	case 'r', 'R':
		if p.previous.Status == core.Completed || p.previous.Status == core.Failed {
			p.begin(ctx)
		}
	default:
		index := int(key) - '1'
		if index < 0 || index >= len(p.previous.Workers) {
			break
		}
		if w := p.previous.Workers[index]; w.Alive {
			p.report(p.cluster.kill(w.ID))
		} else {
			p.report(p.cluster.start(w.ID))
		}
	}
	return true
}

// wreak keeps chaos mode going: kill whoever renders, revive the others later.
func (p *player) wreak(v view, now time.Time) (kill string, start []string) {
	if !p.chaos || v.Status != core.Running {
		return "", nil
	}
	for _, w := range v.Workers {
		switch {
		case w.Alive && w.ID == v.Owner && now.Sub(p.owned) >= chaosPause:
			kill = w.ID
		case !w.Alive && now.Sub(p.dead[w.ID]) >= chaosRest:
			start = append(start, w.ID)
		}
	}
	return kill, start
}

func (p *player) frame(width, height int, now time.Time) string {
	v := p.cluster.view()
	p.cluster.mu.Lock()
	pixels := p.cluster.run.pixels
	p.cluster.mu.Unlock()
	p.record(v, now)
	kill, start := p.wreak(v, now)
	if kill != "" {
		p.report(p.cluster.kill(kill))
	}
	for _, id := range start {
		p.report(p.cluster.start(id))
	}
	return p.screen.draw(p.scene(v, pixels, now), width, height)
}

// record turns the difference between two snapshots into activity.
func (p *player) record(v view, now time.Time) {
	before := p.previous
	p.previous = v
	note := func(icon rune, tone rgb, who, text string) {
		p.events = append(p.events, event{now.Sub(p.started), icon, tone, who, text})
	}
	if v.Run != before.Run {
		p.events, p.finished, p.resumed = nil, time.Time{}, time.Time{}
		if v.Run != "" {
			p.started, p.owned = now, now
			note('●', tones[v.Owner], v.Owner, "started the job")
		}
	}
	for i, w := range v.Workers {
		if w.Alive {
			delete(p.dead, w.ID)
		} else if _, known := p.dead[w.ID]; !known {
			p.dead[w.ID] = now
		}
		if v.Run == "" || v.Run != before.Run {
			continue
		}
		if was := before.Workers[i].Alive; was && !w.Alive {
			note('✕', red, w.ID, "killed")
		} else if !was && w.Alive {
			note('○', subtle, w.ID, "back online")
		}
	}
	if v.Run == "" || v.Run != before.Run {
		return
	}
	if v.Generation > before.Generation {
		p.owned, p.resumed, p.from = now, now, len(v.Rows)
		note('●', tones[v.Owner], v.Owner, fmt.Sprintf("resumed at row %d", len(v.Rows)))
	}
	if v.Status != before.Status && (v.Status == core.Completed || v.Status == core.Failed) {
		p.finished, p.chaos = now, false
		note('✓', green, "", "image finished")
	}
}

func clock(d time.Duration) string {
	seconds := int(d.Seconds())
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// summary is the line left in the terminal after quitting a finished run.
func (p *player) summary() string {
	v := p.previous
	if v.Status != core.Completed || v.Match == nil {
		return ""
	}
	result := "Image identical to an uninterrupted run."
	if !*v.Match {
		result = "Image differs from an uninterrupted run."
	}
	return fmt.Sprintf("Survived %s in %s. %s lost. %s", plural(v.Kills, "kill"), clock(p.finished.Sub(p.started)), plural(v.Lost, "saved row"), result)
}

// message describes the current moment in one line.
func (p *player) message(v view, now time.Time) (icon rune, tone rgb, text string) {
	p.mu.Lock()
	problem := p.problem
	p.mu.Unlock()
	if problem != "" {
		return '✕', red, problem
	}
	switch v.Status {
	case core.Failed:
		return '✕', red, "The job failed: " + v.Failure
	case core.Completed:
		if v.Match == nil {
			return '●', subtle, "Finished. Checking the image…"
		}
		if !*v.Match || v.Lost > 0 {
			return '✕', red, p.summary()
		}
		return '✓', green, p.summary()
	case core.Running:
	default:
		return '○', subtle, "Starting three workers…"
	}
	var owner workerView
	alive := 0
	for _, w := range v.Workers {
		if w.Alive {
			alive++
		}
		if w.ID == v.Owner {
			owner = w
		}
	}
	saved := fmt.Sprintf("%d rows are safe.", len(v.Rows))
	switch {
	case alive == 0:
		return '✕', red, "Every worker is dead. " + saved + " Press 1, 2 or 3 to bring one back."
	case !owner.Alive && owner.Waiting > 0:
		return '✕', red, fmt.Sprintf("%s is gone. %s Recovering in %.1fs", v.Owner, saved, float64(owner.Waiting)/1000)
	case !owner.Alive:
		return '✕', red, fmt.Sprintf("%s is gone. %s Handing over…", v.Owner, saved)
	case !p.resumed.IsZero() && now.Sub(p.resumed) < 2*time.Second:
		return '✓', green, fmt.Sprintf("%s picked up at row %d. Nothing was lost.", v.Owner, p.from)
	case p.chaos:
		return '●', tones[v.Owner], "Chaos mode: whoever renders next gets killed."
	}
	return '●', tones[v.Owner], fmt.Sprintf("Press %c to kill %s, or run kill -9 %d in another terminal.", owner.ID[len(owner.ID)-1], owner.ID, owner.PID)
}
