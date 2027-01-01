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
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/antifailure/antifailure/engine/internal/migrationtext"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// Interruption names a failure of the test copy. Its messages leave out
// everything a tool or the database could have read from a row.
type Interruption string

const (
	strictRule                       = "The stricter rule for a failed migration or an unanswered check applies."
	recordsSkippedNote               = "Records were not compared because the finished migrations could not be checked separately."
	diskFull            Interruption = "disk_full"
	memoryFull          Interruption = "out_of_memory"
	connectionsFull     Interruption = "too_many_connections"
	disconnected        Interruption = "connection_lost"
	copyTimeout         Interruption = "timeout"
	copyStopped         Interruption = "stopped"
	copyIO              Interruption = "io"
	copyResources       Interruption = "resources"
	UnconfirmedResource Interruption = "unconfirmed_resource"
	networkTaken        Interruption = "network_in_use"
	unknownStop         Interruption = "unknown"
)

var interruptions = map[Interruption]struct{ cause, fix string }{
	diskFull:            {"The test copy ran out of disk space before the migration finished.", "Free space on this machine, then run the check again."},
	memoryFull:          {"The test copy ran out of memory before the migration finished.", "Give the test copy more memory and run the check again."},
	connectionsFull:     {"The test copy ran out of database connections.", "Free a connection on the test copy and run the check again."},
	disconnected:        {"The migration test lost its database connection.", "Restore the connection to the test copy and run the check again."},
	copyTimeout:         {"The migration test timed out without proof that the migration set the limit.", "Check the time limits on the test copy and run the check again."},
	copyStopped:         {"The migration test stopped before it finished.", "Check that the test copy is running and run the check again."},
	copyIO:              {"The test copy could not read or write its files.", "Check the storage on the test machine and run the check again."},
	copyResources:       {"The test copy hit a resource limit before the migration finished.", "Check the resource limits on the test machine and run the check again."},
	UnconfirmedResource: {"Postgres reported a resource limit that the check could not confirm.", strictRule + " Check the test machine and run the check again."},
	networkTaken:        {"The migration test did not start, because another run may be using its Docker network.", "If no other run is going, find it with docker network ls --filter name=af-rehearse, remove it with docker network rm, and run the check again."},
	unknownStop:         {"The migration test stopped for a reason this version does not recognize.", "Check the test copy and run the check again."},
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
	title = strings.TrimSuffix(title, " "+recordsSkippedNote+" "+strictRule)
	title = strings.TrimSuffix(title, " "+recordsSkippedNote)
	for i, a := range interruptions {
		if a.cause == title {
			return i
		}
	}
	return ""
}

var (
	printedState = regexp.MustCompile(`(?i)\b(?:SQL\s*STATE|database error code)\s*[:=]?\s*[\["']?([A-Z0-9]{5})\b`)
	savedState   = regexp.MustCompile(`\(SQLSTATE ([0-9A-Z]{5})\)$`)
	sharedState  = regexp.MustCompile(`^[^:"'\n]+ statement [0-9]+ failed with SQLSTATE ([0-9A-Z]{5})\. ` + regexp.QuoteMeta(migrationtext.SeeError) + `$`)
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

// A tool can print any message. Even a resource code needs confirmation.
func PrintedInterruption(log string) Interruption {
	if printedResource(log) != "" {
		return UnconfirmedResource
	}
	return ""
}

func printedResource(log string) string {
	if len(migrationtext.Sentences(log)) != 0 || raisedAt(log) {
		return ""
	}
	var code string
	for _, m := range printedState.FindAllStringSubmatch(log, -1) {
		state := strings.ToUpper(m[1])
		if strings.HasPrefix(state, "53") {
			code = state
		} else if stateInterruption(state) == "" {
			return ""
		}
	}
	return code
}

func raisedAt(context string) bool {
	where := strings.ToLower(context)
	return strings.Contains(where, "pl/pgsql") && strings.Contains(where, "at raise")
}

func raised(pg *pgconn.PgError) bool {
	return pg.Routine == "exec_stmt_raise" || raisedAt(pg.Where)
}

// The connection state is read before rollback or close can change it.
type applyFailure struct {
	error
	closed, isolated bool
}

func (e *applyFailure) Unwrap() error { return e.error }

func serverInterruption(err error, pg *pgconn.PgError) Interruption {
	if raised(pg) {
		return ""
	}
	reason := stateInterruption(pg.Code)
	var connect *pgconn.ConnectError
	if errors.As(err, &connect) {
		if reason == "" {
			return disconnected
		}
		return reason
	}
	if reason == "" {
		return ""
	}
	var failure *applyFailure
	if errors.As(err, &failure) && failure.closed || pg.SeverityUnlocalized == "FATAL" {
		return reason
	}
	if strings.HasPrefix(pg.Code, "53") {
		return UnconfirmedResource
	}
	if reason == copyTimeout && pg.Routine == "ProcessInterrupts" && strings.Contains(pg.Message, "timeout") {
		return copyTimeout
	}
	return ""
}

// Ask a fresh session to allocate a page. Only a matching server error
// confirms the cause. Never run the failed statement again.
func probeResource(ctx context.Context, url secrets.Value, code string) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, url.Reveal())
	if err == nil {
		defer func() { _ = conn.Close(ctx) }()
		if code == "53300" {
			return false
		}
		// Roll back any writes by event triggers too.
		_, err = conn.Exec(ctx, "BEGIN; CREATE TEMP TABLE af_resource_probe AS SELECT 1; ROLLBACK")
	}
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == code && !raised(pg)
}

type resourceProbe func(context.Context, secrets.Value, string) bool

func verifyResource(ctx context.Context, url secrets.Value, err error, probe resourceProbe) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || serverInterruption(err, pg) != UnconfirmedResource {
		return err
	}
	return resourceResult(ctx, url, err, pg.Code, probe)
}

func resourceResult(ctx context.Context, url secrets.Value, err error, code string, probe resourceProbe) error {
	var reason Interruption
	if code != "" {
		reason = UnconfirmedResource
		if probe(ctx, url, code) {
			reason = stateInterruption(code)
		}
	}
	return &classifiedFailure{err, reason}
}

type classifiedFailure struct {
	error
	reason Interruption
}

func (e *classifiedFailure) Unwrap() error { return e.error }

func interruption(err error) Interruption {
	var pg *pgconn.PgError
	var failure *applyFailure
	var classified *classifiedFailure
	var conn *pgconn.ConnectError
	var network *net.OpError
	var state interface{ SQLState() string }
	var taken networkInUse
	switch {
	case errors.As(err, &taken):
		return networkTaken
	case errors.As(err, &classified):
		return classified.reason
	case errors.As(err, &pg):
		return serverInterruption(err, pg)
	case errors.As(err, &state):
		if strings.HasPrefix(state.SQLState(), "53") {
			return UnconfirmedResource
		}
		return ""
	case errors.Is(err, context.DeadlineExceeded), pgconn.Timeout(err):
		return copyTimeout
	case errors.Is(err, context.Canceled):
		return copyStopped
	case errors.Is(err, syscall.ENOSPC):
		return diskFull
	case errors.Is(err, syscall.ENOMEM):
		return memoryFull
	case errors.As(err, &failure) && failure.closed, errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, net.ErrClosed),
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

// An aborted transaction leaves earlier files visible on the observer connection.
func (r *Rehearsal) compareCommitted(ctx context.Context, before *recordSnapshot, read func() *recordSnapshot) {
	defer r.incomplete()
	if r.RecordsSkipped || r.completed == 0 {
		return
	}
	now := read()
	if before == nil || now == nil || before.busy || now.busy {
		r.RecordsSkipped = true
		return
	}
	r.CommittedFiles = r.completed
	r.values.Compare(ctx, &Records{snap: now})
	r.compareRecords(before, now)
	r.RecordNotes = append(r.RecordNotes, "Only records from completed migration files were compared.")
}

// InterruptionAdvice includes gaps in the record comparison.
func (r Rehearsal) InterruptionAdvice() (string, string) {
	cause, fix := r.Interrupted.Advice()
	if r.RecordsSkipped {
		cause += " " + recordsSkippedNote
		if r.Interrupted != UnconfirmedResource {
			cause += " " + strictRule
		}
	}
	return cause, fix
}

func (r *Rehearsal) incomplete() {
	if _, known := interruptions[r.Interrupted]; !known {
		r.Interrupted = unknownStop
	}
	cause, fix := r.InterruptionAdvice()
	r.Failed, r.Declined, r.Error = true, true, cause+" "+fix
	if r.CommittedFiles == 0 || r.RecordsSkipped {
		r.Records, r.RecordsUnread, r.RecordNotes, r.RecordsCompared = nil, nil, nil, 0
	}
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

// SavedInterruption reads only the final code written by pgx or the shared report.
func SavedInterruption(message string) Interruption {
	if strings.ContainsAny(message, "…\r\n") || strings.Contains(message, "...") {
		return ""
	}
	for _, re := range []*regexp.Regexp{savedState, sharedState} {
		if m := re.FindStringSubmatch(message); m != nil {
			return stateInterruption(m[1])
		}
	}
	return ""
}

type rehearsalWire Rehearsal
type savedRehearsal struct {
	rehearsalWire
	Classified bool `json:"classified"`
}

func (r Rehearsal) MarshalJSON() ([]byte, error) {
	return json.Marshal(savedRehearsal{rehearsalWire(r), true})
}

// UnmarshalJSON reads the original failed/declined pair as well as interrupted.
// Older rehearsal errors can still have the server code in their text.
func (r *Rehearsal) UnmarshalJSON(data []byte) error {
	var v savedRehearsal
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*r = Rehearsal(v.rehearsalWire)
	if !v.Classified && r.Interrupted == "" && r.Failed && !r.Declined && r.OwnTimeout == "" {
		r.Interrupted = SavedInterruption(r.Error)
	}
	if r.Interrupted != "" {
		r.incomplete()
	}
	return nil
}
