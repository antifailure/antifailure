package cli

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// The stage is the picture drawn under a long running command on a terminal
// that can show one: a framed panel with a small moving scene of what the
// current step does (a golden being branched, rows being rewritten under a
// lock, a network being sealed), the steps so far as a track, and the timers.
//
// It replaces the one-line status on a color terminal that is wide enough,
// and nothing else changes: the transcript above it is the same bytes, the
// panel is erased before every record and when the run ends, and a pipe, a
// file, a CI log, NO_COLOR, a narrow terminal and AF_STAGE=off all get the
// plain status line or nothing, exactly as before.
//
// What moves is tied to the engine's clock, and the panel only redraws while
// the run's own goroutine is alive to redraw it, so a scene that has stopped
// moving means the process has stopped.

// stageTick is how often the stage is redrawn.
const stageTick = 80 * time.Millisecond

// stageMinWidth is the narrowest terminal the stage is drawn on. Below it the
// one-line status is used instead.
const stageMinWidth = 64

// stageMaxWidth keeps the panel from stretching across a very wide terminal.
const stageMaxWidth = 100

// stageRows is how many terminal rows the panel occupies.
const stageRows = 7

// sceneKind names the picture a step is shown with.
type sceneKind int

const (
	sceneFlow sceneKind = iota
	sceneBranch
	sceneMigrate
	sceneMeasure
	sceneSeal
	sceneStart
	sceneDrive
	sceneBuild
	sceneMask
	sceneSeed
	sceneTeardown
)

// sceneRule maps words in a step's line to a scene and a short label.
type sceneRule struct {
	kind  sceneKind
	label string
	words []string
}

// sceneRules name the words that pick a scene. The rule whose word appears
// earliest in the line wins, because a step's line leads with what it is
// doing and ends with what it is doing it to: "branching the golden to
// rehearse the migrations against" is a branch, and "explaining on the branch
// after the migrations" is an explain. A tie goes to the earlier rule.
var sceneRules = []sceneRule{
	{sceneTeardown, "teardown", []string{"torn down", "removed", "removing", "rolling back", "tearing"}},
	{sceneMask, "mask", []string{"mask"}},
	{sceneBranch, "branch", []string{"branching", "restoring", "copying", "publishing", "refreshing the golden"}},
	{sceneMeasure, "explain", []string{"explain"}},
	{sceneDrive, "drive", []string{"driving", "sending", "workflow", "persona", "request"}},
	{sceneMigrate, "rehearse", []string{"rehears"}},
	{sceneMigrate, "migrate", []string{"migrat"}},
	{sceneSeed, "seed", []string{"seeding", "creating one", "subset"}},
	{sceneMeasure, "measure", []string{"reading", "verification", "baseline:", "statistics", "sampl", "compar"}},
	{sceneSeal, "seal", []string{"certificate", "proxy", "egress", "sealing", "network", "mail provider"}},
	{sceneBuild, "build", []string{"build", "image", "checked "}},
	{sceneStart, "start", []string{"bringing", "starting", "waiting", "ready", "health"}},
}

// classifyStep picks the scene and the track label for a step's line.
func classifyStep(line string) (sceneKind, string) {
	l := strings.ToLower(line)
	kind, label, at := sceneFlow, "step", len(l)+1
	for _, r := range sceneRules {
		for _, w := range r.words {
			if i := strings.Index(l, w); i >= 0 && i < at {
				kind, label, at = r.kind, r.label, i
			}
		}
	}
	return kind, label
}

// Cell styles inside a scene.
const (
	cellDim = iota
	cellAccent
	cellBright
	cellGood
	cellWarn
)

// canvas is a small grid of styled cells a scene draws on.
type canvas struct {
	w     int
	cells [3][]rune
	style [3][]uint8
}

func newCanvas(w int) *canvas {
	c := &canvas{w: w}
	for y := range c.cells {
		c.cells[y] = []rune(strings.Repeat(" ", w))
		c.style[y] = make([]uint8, w)
	}
	return c
}

// put writes s at x on row y in a style, clipped to the canvas.
func (c *canvas) put(x, y int, s string, style uint8) {
	if y < 0 || y >= len(c.cells) {
		return
	}
	for _, r := range s {
		if x >= 0 && x < c.w {
			c.cells[y][x] = r
			c.style[y][x] = style
		}
		x++
	}
}

// box draws a three row box with a label in its top edge.
func (c *canvas) box(x, w int, label string, style uint8) {
	if w < 4 {
		return
	}
	c.put(x, 0, "╭"+strings.Repeat("─", w-2)+"╮", style)
	c.put(x, 1, "│"+strings.Repeat(" ", w-2)+"│", style)
	c.put(x, 2, "╰"+strings.Repeat("─", w-2)+"╯", style)
	if label != "" && len([]rune(label))+4 <= w {
		c.put(x+2, 0, label, style)
	}
}

// eighths are the partial block characters, from empty to full.
var eighths = []rune(" ▁▂▃▄▅▆▇█")

// drawScene paints a scene onto a canvas. f counts frames since the run
// began and moves what flows; sf counts frames since this step began and
// moves what accumulates, so a scene builds up for as long as its step runs
// and never starts over.
func drawScene(kind sceneKind, c *canvas, f, sf int) {
	w := c.w
	switch kind {
	case sceneBranch:
		// A golden on the left, a branch on the right filling with its rows.
		bw := 12
		if w < 44 {
			bw = 10
		}
		c.box(0, bw, "golden", cellAccent)
		c.put(1, 1, strings.Repeat("▓", bw-2), cellAccent)
		c.box(w-bw, bw, "branch", cellAccent)
		fill := settle(sf, 70, bw-2)
		c.put(w-bw+1, 1, strings.Repeat("▓", fill), cellBright)
		c.put(w-bw+1+fill, 1, strings.Repeat("░", bw-2-fill), cellDim)
		lane := w - 2*bw - 2
		for x := 0; x < lane; x++ {
			ch, st := '─', uint8(cellDim)
			if (x-f+lane*8)%6 == 0 {
				ch, st = '▪', cellBright
			}
			c.put(bw+1+x, 1, string(ch), st)
		}
		c.put(w-bw-1, 1, "▶", cellAccent)
	case sceneMigrate:
		// A timeline of the step: one block per unit of time it has run. When
		// the row fills, each block stands for twice as long.
		inner := w - 2
		unit := 6
		for sf/unit > inner-6 {
			unit *= 2
		}
		n := min(inner, sf/unit+1)
		label := " migrations running " + mmss(time.Duration(sf)*stageTick) + " "
		c.put(0, 0, "┌"+strings.Repeat("─", inner)+"┐", cellWarn)
		c.put(max(2, w-2-len(label)), 0, label, cellWarn)
		c.put(0, 2, "└"+strings.Repeat("─", inner)+"┘", cellWarn)
		c.put(0, 1, "│"+strings.Repeat("░", inner)+"│", cellDim)
		c.put(1, 1, strings.Repeat("█", n), cellAccent)
		c.put(n, 1, "▓", cellBright)
		c.put(0, 1, "│", cellWarn)
		c.put(w-1, 1, "│", cellWarn)
	case sceneMeasure:
		// A moving profile of the workload, three rows tall.
		for x := 0; x < w; x++ {
			t := float64(f) * 0.22
			v := 0.5 + 0.28*math.Sin(float64(x)*0.31+t) + 0.22*math.Sin(float64(x)*0.11-t*0.7)
			level := int(v * 24)
			level = min(24, max(1, level))
			for row := 0; row < 3; row++ {
				part := min(8, max(0, level-(2-row)*8))
				st := uint8(cellAccent)
				if (x+f)%17 == 0 {
					st = cellBright
				}
				c.put(x, row, string(eighths[part]), st)
			}
		}
	case sceneSeal:
		// The environment in the middle, and traffic that does not get in.
		bw := min(24, w-20)
		x0 := (w - bw) / 2
		c.put(x0, 0, "╔"+strings.Repeat("═", bw-2)+"╗", cellGood)
		c.put(x0, 1, "║"+strings.Repeat(" ", bw-2)+"║", cellGood)
		c.put(x0, 2, "╚"+strings.Repeat("═", bw-2)+"╝", cellGood)
		label := "sealed"
		c.put(x0+(bw-len(label))/2, 1, label, cellBright)
		for i := 0; i < 3; i++ {
			span := x0 - 2
			p := (f + i*5) % (span + 3)
			if p < span {
				c.put(p, i, "▸", cellAccent)
				c.put(w-1-p, 2-i, "◂", cellAccent)
			} else {
				c.put(x0-2, i, "✕", cellWarn)
				c.put(x0+bw+1, 2-i, "✕", cellWarn)
			}
		}
	case sceneStart:
		// A pulse travelling along a line, and services lighting up.
		for x := 0; x < w; x++ {
			c.put(x, 1, "─", cellDim)
		}
		p := f % w
		for i, ch := range []rune("▁▂▅█▅▂▁") {
			x := p - 3 + i
			c.put(x, 1, string(ch), cellBright)
		}
		for i := 0; i*10+4 < w; i++ {
			st := uint8(cellDim)
			ch := "○"
			if (f/6)%((w/10)+1) >= i {
				st, ch = cellGood, "●"
			}
			c.put(i*10+4, 0, ch, st)
			c.put(i*10+4, 2, ch, st)
		}
	case sceneDrive:
		// A browser window and a pointer working through it.
		bw := min(46, w)
		x0 := (w - bw) / 2
		c.box(x0, bw, "", cellAccent)
		c.put(x0+2, 0, "● ● ●", cellDim)
		for i := 0; i < 3; i++ {
			c.put(x0+3+i*12, 1, "▭▭▭▭▭▭", cellDim)
		}
		step := f / 8 % 3
		c.put(x0+3+step*12, 1, "▬▬▬▬▬▬", cellBright)
		c.put(x0+10+step*12, 1, "➤", cellGood)
	case sceneBuild, sceneSeed:
		// Rows filling from the bottom up.
		ch := "▬"
		if kind == sceneSeed {
			ch = "▪"
		}
		total := settle(sf, 120, 3*w)
		for row := 2; row >= 0; row-- {
			n := min(w, max(0, total-(2-row)*w))
			c.put(0, row, strings.Repeat(ch, n), cellAccent)
			if n > 0 && n < w {
				c.put(n-1, row, ch, cellBright)
			}
			c.put(n, row, strings.Repeat("·", w-n), cellDim)
		}
	case sceneMask:
		// Values on the left of the sweep are already masked.
		sample := []rune("ada@example.test  +1 555 0100  Ada Lovelace  ")
		head := min(sf, w+10)
		for row := 0; row < 3; row++ {
			for x := 0; x < w; x++ {
				r := sample[(x+row*7)%len(sample)]
				st := uint8(cellDim)
				if x < head-row*2 && r != ' ' {
					r, st = '•', cellAccent
				}
				if x == head-row*2 {
					st = cellBright
				}
				c.put(x, row, string(r), st)
			}
		}
	case sceneTeardown:
		// What was built, dissolving from the right.
		edge := max(-4, w-sf)
		for row := 0; row < 3; row++ {
			for x := 0; x < w; x++ {
				ch, st := ' ', uint8(cellDim)
				switch d := edge - x - row; {
				case d > 3:
					ch, st = '█', cellAccent
				case d > 2:
					ch = '▓'
				case d > 1:
					ch = '▒'
				case d > 0:
					ch = '░'
				}
				c.put(x, row, string(ch), st)
			}
		}
	default:
		for row := 0; row < 3; row++ {
			for x := 0; x < w; x++ {
				ch, st := '·', uint8(cellDim)
				if (x-f*(row+1)+w*64)%(9+row*4) == 0 {
					ch, st = '▪', cellBright
				}
				c.put(x, row, string(ch), st)
			}
		}
	}
}

// settle moves toward limit as sf grows and never reaches past it: fast at
// first, slower the longer the step has run, which is the honest shape for a
// step whose total is not known.
func settle(sf, pace, limit int) int {
	return int(float64(limit) * (1 - math.Exp(-float64(sf)/float64(pace))))
}

// stage is the panel's state between frames.
type liveStage struct {
	color bool
	// track is the labels of the steps so far, oldest first.
	track   []string
	kind    sceneKind
	caption string
}

func newStage(color bool) *liveStage { return &liveStage{color: color, caption: "starting"} }

// step records that a new step has begun.
func (s *liveStage) step(line string) {
	kind, label := classifyStep(line)
	s.kind = kind
	s.caption = strings.TrimSpace(line)
	if n := len(s.track); n == 0 || s.track[n-1] != label {
		s.track = append(s.track, label)
	}
}

// paint colors a run of text by cell style at a column of the panel.
func (s *liveStage) paint(style uint8, col, width int, text string) string {
	if !s.color || text == "" {
		return text
	}
	switch style {
	case cellDim:
		return "\x1b[38;5;245m" + text + "\x1b[0m"
	case cellBright:
		// Bold in the terminal's own foreground, so it reads on a light
		// background and on a dark one.
		return "\x1b[1m" + text + "\x1b[0m"
	case cellGood:
		return "\x1b[38;2;30;150;80m" + text + "\x1b[0m"
	case cellWarn:
		return "\x1b[38;2;205;110;0m" + text + "\x1b[0m"
	}
	// The accent runs from blue on the left to violet on the right, both dark
	// enough to read on white and bright enough to read on black.
	t := 0.0
	if width > 1 {
		t = float64(col) / float64(width-1)
	}
	r := int(20 + 110*t)
	g := int(125 - 55*t)
	return fmt.Sprintf("\x1b[38;2;%d;%d;225m%s\x1b[0m", r, g, text)
}

// frame renders the panel for a terminal of the given width. Every line it
// returns is at most width-1 cells, so none can wrap.
func (s *liveStage) frame(width int, total, step time.Duration) []string {
	w := min(width-1, stageMaxWidth)
	inner := w - 4
	f := int(total / stageTick)

	edge := func(left, right string, open, close string) string {
		fill := w - 2 - cells(left) - cells(right)
		if fill < 0 {
			right, fill = "", max(0, w-2-cells(left))
		}
		return s.paint(cellAccent, 0, w, open) + left +
			s.paint(cellDim, 0, w, strings.Repeat("─", fill)) + right +
			s.paint(cellAccent, w-1, w, close)
	}
	row := func(body string) string {
		pad := inner - cells(body)
		if pad < 0 {
			body = ansi.Truncate(body, inner, "…")
			pad = inner - cells(body)
		}
		return s.paint(cellAccent, 0, w, "│") + " " + body + strings.Repeat(" ", max(0, pad)) + " " +
			s.paint(cellAccent, w-1, w, "│")
	}

	lines := make([]string, 0, stageRows)
	lines = append(lines, edge(
		s.paint(cellDim, 0, w, "─ ")+s.paint(cellBright, 0, w, "antifailure")+" ",
		" "+s.paint(cellBright, 0, w, mmss(total))+s.paint(cellDim, 0, w, " ─"), "╭", "╮"))

	c := newCanvas(inner)
	drawScene(s.kind, c, f, int(step/stageTick))
	for y := range c.cells {
		var b strings.Builder
		start := 0
		for x := 1; x <= inner; x++ {
			if x == inner || c.style[y][x] != c.style[y][start] {
				b.WriteString(s.paint(c.style[y][start], start+2, w, string(c.cells[y][start:x])))
				start = x
			}
		}
		lines = append(lines, row(b.String()))
	}

	lines = append(lines, row(s.paint(cellBright, 0, w, ansi.Truncate(s.caption, inner, "…"))))
	lines = append(lines, row(s.trackLine(inner, f, w)))
	lines = append(lines, edge(
		s.paint(cellDim, 0, w, "─ "+mmss(step)+" on this step "),
		s.paint(cellDim, 0, w, " Ctrl-C to stop and roll back ─"), "╰", "╯"))
	return lines
}

// trackLine is the steps so far, the current one last and marked as running.
// When they do not all fit, the oldest are dropped behind an ellipsis.
func (s *liveStage) trackLine(room, f, w int) string {
	spin := []string{"◐", "◓", "◑", "◒"}[f/2%4]
	type node struct{ plain, styled string }
	nodes := make([]node, len(s.track))
	for i, label := range s.track {
		if i == len(s.track)-1 {
			nodes[i] = node{spin + " " + label, s.paint(cellBright, 0, w, spin+" "+label)}
			continue
		}
		nodes[i] = node{"● " + label, s.paint(cellGood, 0, w, "●") + " " + s.paint(cellDim, 0, w, label)}
	}
	if len(nodes) == 0 {
		return s.paint(cellDim, 0, w, spin+" starting")
	}
	const join = " ━━ "
	first, used := len(nodes)-1, cells(nodes[len(nodes)-1].plain)
	for first > 0 {
		need := cells(nodes[first-1].plain) + cells(join)
		lead := 0
		if first-1 > 0 {
			lead = 2
		}
		if used+need+lead > room {
			break
		}
		used += need
		first--
	}
	var b strings.Builder
	if first > 0 {
		b.WriteString(s.paint(cellDim, 0, w, "… "))
	}
	for i := first; i < len(nodes); i++ {
		if i > first {
			b.WriteString(s.paint(cellDim, 0, w, join))
		}
		b.WriteString(nodes[i].styled)
	}
	return b.String()
}
