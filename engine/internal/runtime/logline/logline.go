// Package logline splits a container's log into lines with their times. Both
// runtimes print a time in front of every line when they are asked to.
package logline

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// longest is where a line is cut, so that one without an end cannot fill the
// memory. Whoever keeps a line removes secrets from it and then cuts it far
// shorter, so a secret that this cut divides is not in the part that is kept.
const longest = 256 << 10

// Splitter is a writer that hands every whole line to a function. Lines at or
// before After are left out, because a runtime's own filter includes the moment
// asked for and Kubernetes rounds it down to a second.
type Splitter struct {
	// After is the time of the last line handed over, and moves with each one.
	After time.Time
	Line  func(at time.Time, text string) error
	// Pieces says that every write is one entry with its own time. Docker breaks
	// a long line into entries of 16 KB, and a time left between two of them
	// would divide a secret that lies across the break.
	Pieces bool

	buf bytes.Buffer
}

// Write takes the next part of the log. An error from Line stops the copy.
func (s *Splitter) Write(p []byte) (int, error) {
	n := len(p)
	if s.Pieces && s.buf.Len() > 0 {
		if stamp, rest, ok := bytes.Cut(p, []byte(" ")); ok {
			if _, err := time.Parse(time.RFC3339Nano, string(stamp)); err == nil {
				p = rest
			}
		}
	}
	for len(p) > 0 {
		end := bytes.IndexByte(p, '\n')
		part := p
		if end >= 0 {
			part = p[:end]
		}
		if room := longest - s.buf.Len(); len(part) > room {
			part = part[:room]
		}
		s.buf.Write(part)
		if end < 0 {
			return n, nil
		}
		p = p[end+1:]
		if err := s.flush(); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// End is called when a read is over. What is left is a line without its line
// break. It is handed over only when the run that wrote it has ended. Before
// that the rest of it may still come, and half a secret would match nothing, so
// it is dropped here and read again as a whole.
func (s *Splitter) End(runEnded bool) error {
	if !runEnded {
		s.buf.Reset()
		return nil
	}
	return s.flush()
}

func (s *Splitter) flush() error {
	line := strings.TrimSuffix(s.buf.String(), "\r")
	s.buf.Reset()
	stamp, text, _ := strings.Cut(line, " ")
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil || !at.After(s.After) {
		return nil
	}
	s.After = at
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return s.Line(at, text)
}

// ReadDocker reads a log in the form in which Docker sends both streams of a
// container. Each stream has a splitter of its own: a line of one that comes
// between two pieces of the other must not end up inside it.
func ReadDocker(
	r io.Reader, from provider.LogPosition, runEnded bool, line func(at time.Time, text string) error,
) (provider.LogPosition, error) {
	out := &Splitter{After: from.Out, Line: line, Pieces: true}
	errs := &Splitter{After: from.Err, Line: line, Pieces: true}
	_, err := stdcopy.StdCopy(out, errs, r)
	if err == nil {
		err = errors.Join(out.End(runEnded), errs.End(runEnded))
	}
	return provider.LogPosition{Out: out.After, Err: errs.After}, err
}
