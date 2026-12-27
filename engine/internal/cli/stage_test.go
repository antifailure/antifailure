package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
)

func TestClassifyStep_TheLeadingVerbPicksTheScene(t *testing.T) {
	for _, c := range []struct {
		line  string
		kind  sceneKind
		label string
	}{
		{"branching gv_1 to rehearse the migrations against", sceneBranch, "branch"},
		{"explaining on the branch before the migrations", sceneMeasure, "explain"},
		{"rehearsing the migrations", sceneMigrate, "rehearse"},
		{"  rehearsing V2__widen_order_totals.sql", sceneMigrate, "rehearse"},
		{"driving the previous release's tasks against the migrated database", sceneDrive, "drive"},
		{"the baseline is torn down, and the candidate stays", sceneTeardown, "teardown"},
		{"removed the database branch", sceneTeardown, "teardown"},
		{"seeding the database copy with the command in antifailure.yaml", sceneSeed, "seed"},
		{"issued a certificate for this app copy so the proxy can read inside TLS", sceneSeal, "seal"},
		{"bringing the candidate up", sceneStart, "start"},
		{"restoring gv_1 from the store", sceneBranch, "branch"},
		{"something nobody has a picture for", sceneFlow, "step"},
	} {
		kind, label := classifyStep(c.line)
		require.Equal(t, c.kind, kind, c.line)
		require.Equal(t, c.label, label, c.line)
	}
}

// Every row of every scene, at every width the stage is drawn at and at many
// frames, fits in one terminal row. A row that wraps by one cell is a panel
// that smears down the screen twelve times a second.
func TestStageFrame_NoRowEverWraps(t *testing.T) {
	lines := []string{
		"branching gv_1 to rehearse", "rehearsing the migrations", "explaining on the branch",
		"issued an environment certificate", "bringing the candidate up", "driving the workflows",
		"seeding the golden", "masking the copy", "removed the database branch", "building the image",
		"something else entirely, with a caption that is much longer than the panel is wide " +
			strings.Repeat("and on ", 30),
	}
	for _, color := range []bool{false, true} {
		for width := stageMinWidth; width <= 140; width += 7 {
			s := newStage(color)
			for _, line := range lines {
				s.step(line)
				for f := 0; f < 400; f += 13 {
					rows := s.frame(width, time.Duration(f)*stageTick, time.Second)
					require.Len(t, rows, stageRows)
					for i, r := range rows {
						require.LessOrEqual(t, ansi.StringWidth(r), width-1,
							"width %d frame %d row %d of %q: %q", width, f, i, line, r)
						require.Equal(t, ansi.StringWidth(rows[0]), ansi.StringWidth(r),
							"the panel's rows are one width, or its right edge is ragged")
					}
				}
			}
		}
	}
}

func TestStageFrame_WithoutColorThereIsNoEscape(t *testing.T) {
	s := newStage(false)
	s.step("rehearsing the migrations")
	for _, r := range s.frame(90, 3*time.Second, time.Second) {
		require.NotContains(t, r, "\x1b")
	}
}

func TestStageTrack_DropsTheOldestWhenItDoesNotFit(t *testing.T) {
	s := newStage(false)
	for _, l := range []string{"branching", "explaining", "rehearsing", "driving", "seeding",
		"masking", "bringing", "removed", "building", "explaining"} {
		s.step(l)
	}
	track := s.trackLine(40, 0, 60)
	require.LessOrEqual(t, cells(track), 40)
	require.True(t, strings.HasPrefix(track, "… "), track)
	require.True(t, strings.HasSuffix(track, "explain"), "the current step is always shown: %q", track)
}

// The transcript is the same bytes with the stage as without it: everything
// the stage draws is erased before a record is written and when the run ends.
func TestProgress_TheStageLeavesTheTranscriptAlone(t *testing.T) {
	run := func(stage bool) string {
		var buf bytes.Buffer
		o := NewOutput(&buf, &buf)
		o.TTY, o.Color, o.Stage, o.Width = true, stage, stage, 100
		clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		p := NewProgress(o, clk)
		p.Step("branching gv_1 to rehearse the migrations against")
		o.Println("a record in the middle")
		p.Step("rehearsing the migrations")
		p.Close()
		o.Println("done")
		return buf.String()
	}
	plain := stripLive(t, run(false))
	staged := stripLive(t, run(true))
	require.Equal(t, plain, staged)
	require.Contains(t, staged, "a record in the middle\n")
	require.NotContains(t, staged, "╭", "a panel row is left in the transcript")
}

// stripLive plays a byte stream on a small virtual screen and returns what is
// left on it, which is what a person sees once the run is over.
func stripLive(t *testing.T, s string) string {
	t.Helper()
	var rows [][]rune
	row, col := 0, 0
	at := func() *[]rune {
		for len(rows) <= row {
			rows = append(rows, nil)
		}
		return &rows[row]
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		switch r := rs[i]; r {
		case '\r':
			col = 0
		case '\n':
			row, col = row+1, 0
		case '\x1b':
			j := i + 2
			for j < len(rs) && (rs[j] < '@' || rs[j] > '~') {
				j++
			}
			arg, cmd := string(rs[i+2:j]), rs[j]
			n := 0
			for _, d := range arg {
				if d >= '0' && d <= '9' {
					n = n*10 + int(d-'0')
				}
			}
			switch cmd {
			case 'A':
				row -= max(1, n)
			case 'K':
				line := at()
				if arg == "2" {
					*line = nil
				} else if col < len(*line) {
					*line = (*line)[:col]
				}
			case 'J':
				line := at()
				if col < len(*line) {
					*line = (*line)[:col]
				}
				rows = rows[:row+1]
			}
			i = j
		default:
			line := at()
			for len(*line) <= col {
				*line = append(*line, ' ')
			}
			(*line)[col] = r
			col++
		}
	}
	var out []string
	for _, r := range rows {
		out = append(out, strings.TrimRight(string(r), " "))
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}
