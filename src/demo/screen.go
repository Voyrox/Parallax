package demo

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Voyrox/Parallax/src/core"
)

type rgb [3]uint8

var (
	ground = rgb{15, 16, 17}
	empty  = rgb{8, 9, 10}
	bright = rgb{247, 248, 248}
	normal = rgb{208, 214, 224}
	subtle = rgb{138, 143, 152}
	faint  = rgb{52, 55, 61}
	keycap = rgb{38, 40, 45}
	red    = rgb{235, 87, 87}
	green  = rgb{76, 195, 138}
	tones  = map[string]rgb{"NN001": {127, 140, 255}, "NN002": {242, 153, 74}, "NN003": {76, 195, 138}}
	stops  = []rgb{{10, 11, 20}, {30, 34, 84}, {94, 106, 210}, {242, 170, 110}, {255, 247, 238}}
)

const (
	panelWidth = 38
	maxColumns = 160 // keeps the picture smaller than its source image
	minWidth   = 80
	minHeight  = 23
	reveal     = 900 * time.Millisecond
)

func mix(a, b rgb, k float64) rgb {
	k = min(1, max(0, k))
	var out rgb
	for i := range out {
		out[i] = uint8(math.Round(float64(a[i]) + (float64(b[i])-float64(a[i]))*k))
	}
	return out
}

// tinted is the worker's own colour, from dark to white.
func tinted(value uint8, tone rgb) rgb {
	if value == 0 {
		return rgb{}
	}
	v := float64(value)
	return mix(mix(empty, tone, .08+v/165), rgb{255, 255, 255}, (v-135)/130)
}

// finished is the picture's final colour: black, indigo, amber, white.
func finished(value uint8) rgb {
	if value == 0 {
		return rgb{}
	}
	t := min(1, float64(value)/215) * float64(len(stops)-1)
	k := min(len(stops)-2, int(t))
	return mix(stops[k], stops[k+1], t-float64(k))
}

// picture is the render scaled down to quarter-cells. Finished rows are scaled
// once and kept.
type picture struct {
	run           string
	width, height int
	filled        int
	values        []uint8
	owners        []string
}

func (p *picture) update(v view, pixels []byte, width, height int) {
	if p.run != v.Run || p.width != width || p.height != height || p.filled*v.Height > len(v.Rows)*height {
		*p = picture{run: v.Run, width: width, height: height, values: make([]uint8, width*height), owners: make([]string, height)}
	}
	for ; p.filled < height; p.filled++ {
		top, bottom := p.filled*v.Height/height, (p.filled+1)*v.Height/height
		if bottom > len(v.Rows) || bottom*v.Width > len(pixels) {
			return
		}
		p.owners[p.filled] = v.Rows[(top+bottom)/2]
		for x := range width {
			left, right := x*v.Width/width, (x+1)*v.Width/width
			sum := 0
			for y := top; y < bottom; y++ {
				for _, value := range pixels[y*v.Width+left : y*v.Width+right] {
					sum += int(value)
				}
			}
			p.values[p.filled*width+x] = uint8(sum / ((bottom - top) * (right - left)))
		}
	}
}

type cell struct {
	char   rune
	fg, bg rgb
	bold   bool
}

type canvas struct {
	width, height int
	cells         []cell
}

func newCanvas(width, height int) *canvas {
	c := &canvas{width, height, make([]cell, width*height)}
	for i := range c.cells {
		c.cells[i] = cell{char: ' ', bg: ground}
	}
	return c
}

func (c *canvas) set(x, y int, value cell) {
	if x >= 0 && y >= 0 && x < c.width && y < c.height {
		c.cells[y*c.width+x] = value
	}
}

// text writes s and returns the column after it.
func (c *canvas) text(x, y int, s string, fg rgb, bold bool) int {
	for _, char := range s {
		c.set(x, y, cell{char, fg, ground, bold})
		x++
	}
	return x
}

func (c *canvas) right(x, y int, s string, fg rgb, bold bool) {
	c.text(x-utf8.RuneCountInString(s), y, s, fg, bold)
}

// scene is everything one frame shows.
type scene struct {
	view    view
	pixels  []byte
	events  []event
	elapsed time.Duration
	blend   float64
	chaos   bool
	icon    rune
	tone    rgb
	message string
}

func (p *player) scene(v view, pixels []byte, now time.Time) scene {
	s := scene{view: v, pixels: pixels, events: p.events, chaos: p.chaos}
	end := now
	if !p.finished.IsZero() {
		end = p.finished
		s.blend = float64(now.Sub(p.finished)) / float64(reveal)
	}
	if v.Run != "" {
		s.elapsed = end.Sub(p.started)
	}
	s.icon, s.tone, s.message = p.message(v, now)
	return s
}

type screen struct {
	colours bool // 24-bit colour
	picture picture
	last    *canvas
}

// draw returns the escape codes that turn the previous frame into this one.
func (s *screen) draw(scene scene, width, height int) string {
	next := newCanvas(width, height)
	if width < minWidth || height < minHeight {
		next.text(1, height/2, fmt.Sprintf("Please enlarge the terminal to %d×%d.", minWidth, minHeight), normal, false)
	} else {
		s.compose(next, scene)
	}
	var out strings.Builder
	out.WriteString("\x1b[?2026h") // Synchronised output, ignored where unsupported.
	full := s.last == nil || s.last.width != width || s.last.height != height
	if full {
		out.WriteString("\x1b[0m\x1b[2J")
	}
	for y := range height {
		row := next.cells[y*width : (y+1)*width]
		if !full && equal(row, s.last.cells[y*width:(y+1)*width]) {
			continue
		}
		fmt.Fprintf(&out, "\x1b[%d;1H", y+1)
		var style cell
		for x, value := range row {
			if x == 0 || value.fg != style.fg || value.bg != style.bg || value.bold != style.bold {
				style = value
				out.WriteString(s.style(value))
			}
			out.WriteRune(value.char)
		}
	}
	out.WriteString("\x1b[0m\x1b[?2026l")
	s.last = next
	return out.String()
}

func equal(a, b []cell) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *screen) style(c cell) string {
	weight := 22
	if c.bold {
		weight = 1
	}
	if s.colours {
		return fmt.Sprintf("\x1b[%d;38;2;%d;%d;%d;48;2;%d;%d;%dm", weight, c.fg[0], c.fg[1], c.fg[2], c.bg[0], c.bg[1], c.bg[2])
	}
	return fmt.Sprintf("\x1b[%d;38;5;%d;48;5;%dm", weight, indexed(c.fg), indexed(c.bg))
}

// indexed is the nearest colour in the 256-colour palette's cube or grey ramp.
func indexed(c rgb) int {
	low, high := min(c[0], c[1], c[2]), max(c[0], c[1], c[2])
	if high-low < 12 {
		if high < 4 {
			return 16
		}
		return 232 + min(23, max(0, (int(high)-8+5)/10))
	}
	level := func(v uint8) int {
		if v < 48 {
			return 0
		}
		return min(5, (int(v)-35)/40)
	}
	return 16 + 36*level(c[0]) + 6*level(c[1]) + level(c[2])
}

// trueColour reports whether 24-bit colour is safe. Most terminals support it
// without saying so, so only the known exceptions are excluded.
func trueColour(env func(string) string) bool {
	if value := env("COLORTERM"); value == "truecolor" || value == "24bit" {
		return true
	}
	term := env("TERM")
	return env("TERM_PROGRAM") != "Apple_Terminal" && term != "linux" && !strings.HasPrefix(term, "screen")
}

func (s *screen) compose(c *canvas, scene scene) {
	v := scene.view
	// A cell is about twice as tall as it is wide.
	rows := c.height - 7
	columns := min(c.width-panelWidth-7, rows*2*v.Width/v.Height, maxColumns)
	rows = min(rows, max(16, columns*v.Height/v.Width/2))
	left := (c.width - columns - 3 - panelWidth) / 2
	top := (c.height-rows-7)/2 + 1
	panel := left + columns + 3

	c.text(left, top, "Kill the worker. Keep the job.", bright, true)
	c.right(panel+panelWidth, top, clock(scene.elapsed), subtle, false)
	top += 2
	s.paint(c, scene, left, top, columns, rows)
	sidebar(c, scene, panel, top, rows)

	x := c.text(left, top+rows+1, string(scene.icon)+" ", scene.tone, true)
	c.text(x, top+rows+1, scene.message, bright, false)
	keys(c, scene, left, top+rows+3)
}

func (s *screen) paint(c *canvas, scene scene, left, top, columns, rows int) {
	v := scene.view
	s.picture.update(v, scene.pixels, columns*2, rows*2)
	p := &s.picture
	colour := func(x, y int) rgb {
		if y < p.filled {
			value := p.values[y*p.width+x]
			return mix(tinted(value, tones[p.owners[y]]), finished(value), scene.blend)
		}
		if y == p.filled && v.Status == core.Running {
			return mix(tones[v.Owner], empty, .25+float64(x)/float64(p.width))
		}
		return empty
	}
	for y := range rows {
		for x := range columns {
			c.set(left+x, top+y, quarters([4]rgb{colour(x*2, y*2), colour(x*2+1, y*2), colour(x*2, y*2+1), colour(x*2+1, y*2+1)}))
		}
	}
}

// blocks maps the quarters drawn in the foreground (top left, top right, bottom
// left, bottom right) to a character. The other half of the patterns are the
// same with the colours swapped.
var blocks = [8]rune{' ', '▘', '▝', '▀', '▖', '▌', '▞', '▛'}

// quarters picks the character and two colours closest to four quarter-cells.
func quarters(colours [4]rgb) cell {
	var best cell
	least := math.MaxInt
	for mask, char := range blocks {
		var sums [2][3]int
		var counts [2]int
		for i, colour := range colours {
			side := mask >> i & 1
			counts[side]++
			for channel := range colour {
				sums[side][channel] += int(colour[channel])
			}
		}
		var means [2]rgb
		for side := range means {
			for channel := range means[side] {
				if counts[side] > 0 {
					means[side][channel] = uint8(sums[side][channel] / counts[side])
				}
			}
		}
		distance := 0
		for i, colour := range colours {
			for channel := range colour {
				d := int(colour[channel]) - int(means[mask>>i&1][channel])
				distance += d * d
			}
		}
		if distance < least {
			least = distance
			best = cell{char: char, fg: means[1], bg: means[0]}
		}
	}
	return best
}

func sidebar(c *canvas, scene scene, x, y, rows int) {
	v, end := scene.view, x+panelWidth
	c.text(x, y, "WORKERS", subtle, false)
	c.right(end, y, "PID", subtle, false)
	for i, w := range v.Workers {
		icon, tone, state, name := '○', subtle, "standby", normal
		pid := fmt.Sprint(w.PID)
		switch {
		case !w.Alive:
			icon, tone, state, name, pid = '✕', red, "killed", subtle, "–"
		case w.ID == v.Owner && v.Status == core.Running:
			icon, tone, state, name = '●', tones[w.ID], "rendering", bright
		case w.Rows > 0:
			tone = tones[w.ID]
		}
		c.text(x, y+1+i, string(icon), tone, true)
		c.text(x+2, y+1+i, w.ID, name, true)
		c.text(x+9, y+1+i, state, tone, false)
		c.right(x+28, y+1+i, fmt.Sprintf("%d rows", w.Rows), subtle, false)
		c.right(end, y+1+i, pid, subtle, false)
	}

	lost := green
	if v.Lost > 0 {
		lost = red
	}
	for i, stat := range []struct {
		name, value string
		tone        rgb
	}{
		{"KILLS", fmt.Sprint(v.Kills), bright},
		{"SAVED", fmt.Sprintf("%d/%d", len(v.Rows), v.Height), bright},
		{"LOST", fmt.Sprint(v.Lost), lost},
	} {
		c.text(x+i*14, y+5, stat.name, subtle, false)
		c.text(x+i*14, y+6, stat.value, stat.tone, true)
	}
	for i := range panelWidth {
		tone := faint
		if row := i * v.Height / panelWidth; row < len(v.Rows) {
			tone = tones[v.Rows[row]]
		}
		c.text(x+i, y+8, "━", tone, false)
	}

	c.text(x, y+10, "ACTIVITY", subtle, false)
	events := scene.events
	if room := rows - 11; len(events) > room {
		events = events[len(events)-room:]
	}
	for i, e := range events {
		at := c.text(x, y+11+i, fmt.Sprintf("%-6s", clock(e.at)), subtle, false)
		at = c.text(at, y+11+i, string(e.icon)+" ", e.tone, true)
		if e.who != "" {
			at = c.text(at, y+11+i, e.who+" ", bright, true)
		}
		c.text(at, y+11+i, e.text, normal, false)
	}
}

func keys(c *canvas, scene scene, x, y int) {
	hints := [][2]string{{"1", ""}, {"2", ""}, {"3", "kill or start"}, {"x", "kill all"}, {"c", "chaos"}, {"r", "run again"}, {"q", "quit"}}
	for _, hint := range hints {
		cap, label, name := keycap, subtle, normal
		if hint[0] == "c" && scene.chaos {
			cap, label, name = red, red, bright
		}
		if done := scene.view.Status == core.Completed || scene.view.Status == core.Failed; hint[0] == "r" && !done {
			continue
		}
		for _, char := range " " + hint[0] + " " {
			c.set(x, y, cell{char, name, cap, true})
			x++
		}
		x++
		if hint[1] != "" {
			x = c.text(x, y, hint[1], label, false) + 3
		}
	}
}
