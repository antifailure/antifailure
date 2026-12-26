package redact

import (
	"errors"
	"io"
)

// RefuseRegistered stops a copy at the first credential registered when it
// began. Replacing bytes could change the program under test, so the caller
// must discard the partial copy. Only exact values count, never patterns
// that would match examples or ordinary contact information.
func (r *Redactor) RefuseRegistered(dst io.Writer) io.Writer {
	exact := r.loadExact()
	if len(exact.values) == 0 {
		return dst
	}
	// Registered values are longest first. Retain enough of a write to
	// recognize a match even if its final byte is in the next write.
	return &guardedCopy{dst: dst, filter: exact.filter, overlap: len(exact.values[0]) - 1}
}

type guardedCopy struct {
	dst     io.Writer
	filter  *matcher
	overlap int
	tail    []byte
}

func (g *guardedCopy) Write(p []byte) (int, error) {
	window := append(g.tail, p...)
	if len(g.filter.matchSet(string(window))) != 0 {
		return 0, errors.New("the checkout contains a credential of this run")
	}
	g.tail = append(window[:0], window[max(0, len(window)-g.overlap):]...)
	return g.dst.Write(p)
}
