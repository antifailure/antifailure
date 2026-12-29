package insights

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5/pgconn"
)

// Interruption names a failure of the test copy. Its messages leave out
// everything a tool or the database could have read from a row.
type Interruption string

const (
	diskFull        Interruption = "disk_full"
	memoryFull      Interruption = "out_of_memory"
	connectionsFull Interruption = "too_many_connections"
	disconnected    Interruption = "connection_lost"
	copyTimeout     Interruption = "timeout"
	copyStopped     Interruption = "stopped"
	copyIO          Interruption = "io"
	copyResources   Interruption = "resources"
	unknownStop     Interruption = "unknown"
)

var interruptions = map[Interruption]struct{ cause, fix string }{
	diskFull:        {"The test copy ran out of disk space before the migration finished.", "Free space on this machine, then run the check again."},
	memoryFull:      {"The test copy ran out of memory before the migration finished.", "Give the test copy more memory and run the check again."},
	connectionsFull: {"The test copy ran out of database connections.", "Free a connection on the test copy and run the check again."},
	disconnected:    {"The migration test lost its database connection.", "Restore the connection to the test copy and run the check again."},
	copyTimeout:     {"The migration test timed out without proof that the migration set the limit.", "Check the time limits on the test copy and run the check again."},
	copyStopped:     {"The migration test stopped before it finished.", "Check that the test copy is running and run the check again."},
	copyIO:          {"The test copy could not read or write its files.", "Check the storage on the test machine and run the check again."},
	copyResources:   {"The test copy hit a resource limit before the migration finished.", "Check the resource limits on the test machine and run the check again."},
	unknownStop:     {"The migration test stopped for a reason this version does not recognize.", "Check the test copy and run the check again."},
}

// Advice returns fixed text for the report and the agent.
func (i Interruption) Advice() (cause, fix string) {
	a, ok := interruptions[i]
	if !ok {
		a = interruptions[unknownStop]
	}
	return a.cause, a.fix
}

// InterruptionFor accepts only our own sentences when reading a saved finding.
func InterruptionFor(title string) Interruption {
	for i, a := range interruptions {
		if a.cause == title {
			return i
		}
	}
	return ""
}

var (
	printedState      = regexp.MustCompile(`(?i)\b(?:SQL\s*STATE|database error code)\s*[:=]?\s*[\["']?([A-Z0-9]{5})\b`)
	diskTrouble       = regexp.MustCompile(`(?i)no space left|disk (?:is )?full|disk quota|ENOSPC`)
	connectionTrouble = regexp.MustCompile(`(?i)connection (?:to |lost|reset|refused|closed|failed|terminated)|lost connection|server closed|broken pipe|could not connect|unexpected EOF|no route to host|network is unreachable`)
	timeTrouble       = regexp.MustCompile(`(?i)timeout|timed out|deadline exceeded|canceling statement`)
	stoppedCommand    = regexp.MustCompile(`the migration command exited (?:12[4-9]|1[3-9][0-9]|2[0-5][0-9]):`)
	stopTrouble       = regexp.MustCompile(`(?i)killed|starting up|shutting down|not accepting connections|fatal:|panic:|context canceled|signal: terminated`)
)

func stateInterruption(state string) Interruption {
	switch state {
	case "53100":
		return diskFull
	case "53200":
		return memoryFull
	case "53300":
		return connectionsFull
	case "57014", "55P03":
		return copyTimeout
	}
	if len(state) != 5 {
		return unknownStop
	}
	switch state[:2] {
	case "08":
		return disconnected
	case "53":
		return copyResources
	case "57":
		return copyStopped
	case "58":
		return copyIO
	}
	return ""
}

// PrintedInterruption is for tools that print an error instead of returning it.
func PrintedInterruption(log string) Interruption {
	if stop := InterruptionFor(strings.TrimSpace(log)); stop != "" {
		return stop
	}
	if states := printedState.FindAllStringSubmatch(log, -1); len(states) > 0 {
		return stateInterruption(strings.ToUpper(states[len(states)-1][1]))
	}
	switch {
	case diskTrouble.MatchString(log):
		return diskFull
	case strings.Contains(strings.ToLower(log), "out of memory"):
		return memoryFull
	case strings.Contains(strings.ToLower(log), "too many connections"):
		return connectionsFull
	case timeTrouble.MatchString(log):
		return copyTimeout
	case connectionTrouble.MatchString(log):
		return disconnected
	case stopTrouble.MatchString(log), stoppedCommand.MatchString(log):
		return copyStopped
	}
	return ""
}

func interruption(err error) Interruption {
	var state interface{ SQLState() string }
	var conn *pgconn.ConnectError
	var network *net.OpError
	switch {
	case errors.As(err, &state):
		reason := stateInterruption(state.SQLState())
		if reason == "" && errors.As(err, &conn) {
			return disconnected
		}
		return reason
	case errors.Is(err, context.DeadlineExceeded), pgconn.Timeout(err):
		return copyTimeout
	case errors.Is(err, context.Canceled):
		return copyStopped
	case errors.Is(err, syscall.ENOSPC):
		return diskFull
	case errors.Is(err, syscall.ENOMEM):
		return memoryFull
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, net.ErrClosed),
		errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE),
		errors.As(err, &conn), errors.As(err, &network):
		return disconnected
	}
	return PrintedInterruption(err.Error())
}

// stop records an apply error before short can remove the SQLSTATE.
// Older readers understand failed with declined as an unanswered check.
func (r *Rehearsal) stop(err error) {
	var refusal declined
	var own *migrationTimeout
	r.Failed = true
	r.Error = short(err)
	switch {
	case errors.As(err, &refusal):
		r.Declined = true
	case errors.As(err, &own):
		r.OwnTimeout = own.setting
	default:
		r.Interrupted = interruption(err)
	}
	if r.Interrupted != "" {
		r.incomplete()
	}
}

func (r *Rehearsal) incomplete() {
	if _, known := interruptions[r.Interrupted]; !known {
		r.Interrupted = unknownStop
	}
	cause, fix := r.Interrupted.Advice()
	r.Failed, r.Declined, r.Error = true, true, cause+" "+fix
	r.Records, r.RecordsUnread, r.RecordNotes, r.RecordsCompared = nil, nil, nil, 0
}

// Measured keeps observations from before the interruption. Never compare
// a half-migrated schema with a complete one, including on a saved run.
func (f Full) Measured() Full {
	if f.Rehearsal == nil || f.Rehearsal.Interrupted == "" {
		return f
	}
	r := *f.Rehearsal
	r.incomplete()
	f.Rehearsal = &r
	f.Plans, f.PlanFindings, f.Rolling = nil, nil, nil
	if !slices.Contains(f.Blocked, r.Error) {
		f.Blocked = append(slices.Clone(f.Blocked), r.Error)
	}
	return f
}

// SavedInterruption limits text matching to old tool output. A statement
// can contain the words of an error without raising that error.
func SavedInterruption(message string) Interruption {
	if printedState.MatchString(message) || strings.HasPrefix(message, "the migration command exited ") {
		return PrintedInterruption(message)
	}
	return ""
}

// UnmarshalJSON reads the original failed/declined pair as well as interrupted.
// Older rehearsal errors can still have the server code in their text.
func (r *Rehearsal) UnmarshalJSON(data []byte) error {
	type wire Rehearsal
	var v wire
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*r = Rehearsal(v)
	if r.Interrupted == "" && r.Failed && !r.Declined && r.OwnTimeout == "" {
		r.Interrupted = SavedInterruption(r.Error)
		if r.External {
			r.Interrupted = PrintedInterruption(r.Error)
		}
	}
	if r.Interrupted != "" {
		r.incomplete()
	}
	return nil
}
