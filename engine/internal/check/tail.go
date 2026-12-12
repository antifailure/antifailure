package check

import (
	"fmt"
	"sync"
)

// The bounds on what a check keeps of its output. The first kilobyte is what a
// command prints when it starts, which is usually the line that says what it
// is doing; the last eight kilobytes are where the failure is. Everything in
// between is dropped and counted, so the report says how much it did not show
// rather than pretending the output was short.
const (
	headBytes = 1 << 10
	tailBytes = 8 << 10
)

// Output is a bounded writer for a check's combined stdout and stderr. Its zero
// value is ready to use, and it is safe for the concurrent writes os/exec makes
// when stdout and stderr are the same writer.
type Output struct {
	mu      sync.Mutex
	head    []byte
	tail    []byte
	dropped int64
}

// Write keeps the first headBytes and the last tailBytes of everything written
// and counts the rest. It never reports a short write, so the command is never
// blocked on its own output.
func (o *Output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := len(p)
	if room := headBytes - len(o.head); room > 0 {
		take := min(room, len(p))
		o.head = append(o.head, p[:take]...)
		p = p[take:]
	}
	if len(p) > tailBytes {
		o.dropped += int64(len(p) - tailBytes)
		p = p[len(p)-tailBytes:]
	}
	o.tail = append(o.tail, p...)
	if extra := len(o.tail) - tailBytes; extra > 0 {
		o.dropped += int64(extra)
		o.tail = append([]byte(nil), o.tail[extra:]...)
	}
	return n, nil
}

// String is the excerpt: the head, a marker for what was dropped if anything
// was, and the tail. Output that fit in the bounds comes back whole.
func (o *Output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.dropped == 0 {
		return string(o.head) + string(o.tail)
	}
	return fmt.Sprintf("%s\n[... %d bytes not shown ...]\n%s", o.head, o.dropped, o.tail)
}
