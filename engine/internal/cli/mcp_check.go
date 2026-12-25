package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"

	"github.com/antifailure/antifailure/engine/internal/mcp"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// checkForAgent is af test for the MCP server. Standard output carries the protocol
// there, so everything that a terminal would show goes to the server's log.
func checkForAgent(ctx context.Context, env *Env, opts mcp.CheckOptions) (report.Run, error) {
	lines := &lineWriter{to: opts.Progress}
	quiet := *env
	quiet.Out = NewOutput(lines, lines)
	quiet.Stdin = strings.NewReader("")
	defer lines.rest()
	return CheckChange(ctx, &quiet, CheckOptions{})
}

// lineWriter gives each finished line that is not empty to a function.
type lineWriter struct {
	mu   sync.Mutex
	open bytes.Buffer
	to   func(string)
}

var _ io.Writer = (*lineWriter)(nil)

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.open.Write(p)
	for {
		line, err := w.open.ReadString('\n')
		if err != nil {
			// Not a whole line yet.
			w.open.Reset()
			w.open.WriteString(line)
			return len(p), nil
		}
		w.say(line)
	}
}

func (w *lineWriter) rest() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.say(w.open.String())
	w.open.Reset()
}

func (w *lineWriter) say(line string) {
	if line = strings.TrimSpace(line); line != "" && w.to != nil {
		w.to(line)
	}
}
