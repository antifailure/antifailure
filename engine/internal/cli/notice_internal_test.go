package cli

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// On a terminal both streams share one screen, so a notice printed under a
// live status line would start on the end of it.
func TestNotice_ErasesTheStatusLineFirst(t *testing.T) {
	t.Parallel()
	var screen bytes.Buffer
	o := NewOutput(&screen, &screen)
	o.TTY = true
	p := NewProgress(o, clock.NewFake(pruneNow))
	defer p.Close()
	p.Step("starting")
	require.Equal(t, 1, p.drawnRows, "the status line has to be on the screen")
	screen.Reset()

	o.Notice(aferrors.Coded(aferrors.AFRUN011, "path", "/a", "backup", "/b"))
	require.Regexp(t, `^\r\x1b\[2KAF-RUN-011 `, screen.String())
	require.Contains(t, screen.String(), "/b")
}
