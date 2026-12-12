package check

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// The bounds on what a check keeps. The capture holds the first 2 MiB and the
// last 2 MiB of what a command prints, so a secret is seen whole by the redactor
// unless it sits in the middle of an output larger than 4 MiB. The excerpt the
// report shows is cut from the redacted capture: the first kilobyte, where a
// command says what it is doing, and the last eight kilobytes, where a failure
// is. Cutting before redacting would let a secret that straddles a cut escape
// in two halves, each of which the redactor cannot match.
const (
	captureHeadBytes = 2 << 20
	captureTailBytes = 2 << 20
	excerptHeadBytes = 1 << 10
	excerptTailBytes = 8 << 10
	// joinBytes is how much of the capture on each side of the dropped middle is
	// checked on its own. A secret that straddles the drop is never shown in the
	// excerpt, but if the bytes at the seam hold one, the excerpt is withheld.
	joinBytes = 256
)

// privateKeyBlock matches a PEM private key, including the lines between its
// header and footer. A block cut off before its footer is matched to the end of
// the text, so a truncated key is still removed.
var privateKeyBlock = regexp.MustCompile(
	`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|\z)`)

// Output is a bounded writer for a check's combined stdout and stderr. Its zero
// value is ready to use, and it is safe for the concurrent writes os/exec makes
// when stdout and stderr are the same writer.
type Output struct {
	mu      sync.Mutex
	head    []byte
	tail    []byte
	dropped int64
}

// Write keeps the first captureHeadBytes and the last captureTailBytes of
// everything written and counts the rest. It never reports a short write, so
// the command is never blocked on its own output.
func (o *Output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := len(p)
	if room := captureHeadBytes - len(o.head); room > 0 {
		take := min(room, len(p))
		o.head = append(o.head, p[:take]...)
		p = p[take:]
	}
	if len(p) == 0 {
		return n, nil
	}
	o.tail = append(o.tail, p...)
	// Trimming on every write would copy two megabytes per write. Letting the
	// tail grow to twice its bound first keeps the copying amortised.
	if len(o.tail) > 2*captureTailBytes {
		o.trim()
	}
	return n, nil
}

// trim brings the tail back to its bound and counts what it drops. The caller
// holds the lock.
func (o *Output) trim() {
	if extra := len(o.tail) - captureTailBytes; extra > 0 {
		o.dropped += int64(extra)
		o.tail = append([]byte(nil), o.tail[extra:]...)
	}
}

// String is the raw capture: the head, a marker for what was dropped if
// anything was, and the tail. It is not redacted and not cut, so it must go
// through the runner, which redacts it and then makes the excerpt. Output that
// fit in the bounds comes back whole.
func (o *Output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.trim()
	if o.dropped == 0 {
		return string(o.head) + string(o.tail)
	}
	return fmt.Sprintf("%s\n[... %d bytes not kept ...]\n%s", o.head, o.dropped, o.tail)
}

// seam is the bytes on either side of the dropped middle, or empty when nothing
// was dropped. It is what the runner checks on its own, because the join is
// the one place two parts of the capture meet that were not adjacent.
func (o *Output) seam() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.trim()
	if o.dropped == 0 {
		return ""
	}
	h := o.head[max(0, len(o.head)-joinBytes):]
	t := o.tail[:min(joinBytes, len(o.tail))]
	return string(h) + string(t)
}

// excerptOf cuts the first and last part out of text that has already been
// redacted. The cut is made here and nowhere earlier, so no part of a secret
// can reach the report because it fell on the kept side of a cut.
func excerptOf(text string) string {
	if len(text) <= excerptHeadBytes+excerptTailBytes {
		return text
	}
	cut := len(text) - excerptTailBytes
	return text[:excerptHeadBytes] +
		fmt.Sprintf("\n[... %d bytes not shown ...]\n", cut-excerptHeadBytes) +
		text[cut:]
}

// scrubPrivateKeys replaces every PEM private key block with a fixed marker. It
// runs before the injected redactor, because a key's body is many lines long and
// no registered secret is likely to match the whole of it.
func scrubPrivateKeys(s string) string {
	return privateKeyBlock.ReplaceAllString(s, "[redacted private key]")
}

// OutputTailLines is how many lines of a failing check's output a person sees
// under its row in the terminal. The whole bounded excerpt is kept in Result.Output.
const OutputTailLines = 20

// OutputTail is the last n lines of s, joined back with newlines, with trailing
// blank lines removed so a command that ends with a newline does not show an
// empty row. It is for a person reading the terminal; it never goes to MCP.
func OutputTail(s string, n int) string {
	s = strings.TrimRight(s, "\r\n")
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
