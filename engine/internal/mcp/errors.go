package mcp

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/lock"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
)

// Fault is a tool level failure, addressed to a model rather than a person.
//
// It is deliberately not an engine/internal/errors code. That catalog exists
// for errors that reach a command boundary and it carries a human next step, a
// documentation slug and a process exit code, none of which mean anything to a
// caller reading a JSON result. Rather than fill a catalog entry with three
// fields that would be ignored and one exit code that can never be reached,
// this package keeps its own small closed vocabulary and states the mapping
// here. Engine errors that arise underneath a tool keep their AF code and are
// reported inside the fault that wraps them, as Cause, with the same message,
// next step and link the CLI prints for the same failure.
//
// The vocabulary is closed on purpose. A caller can branch on Code, and a code
// that is invented at a call site is a code no caller can branch on.
type Fault struct {
	// Code is the stable machine readable reason.
	Code FaultCode
	// Detail is one sentence a model can act on. It never contains bytes
	// copied out of the candidate repository, because the candidate is
	// untrusted input and a report is not a channel for it.
	Detail string
	// Field names the offending argument, when one argument is at fault.
	Field string
	// Retryable says whether the identical call could later succeed.
	Retryable bool
	// wrapped is the underlying engine error, kept for the server log on
	// standard error. A raw error string is never rendered into the result,
	// because it is a way for details of the host to reach a caller that has
	// no business seeing them. A CATALOGUED error is different: its message
	// and next step are the product's own words with the fields filled in,
	// the same words the CLI prints, and those are rendered as the fault's
	// Cause. See describeCause.
	wrapped error
	// withoutCause keeps the engine's message out of the result, because its
	// values can quote antifailure.yaml, a database or a command. The detail then
	// says what there is to say. The server log still has the cause.
	withoutCause bool
}

// FaultCode is the closed set of tool level failure reasons.
type FaultCode string

const (
	// FaultInvalidArgument is a request that failed schema validation:
	// a missing required field, a wrong type, a value out of range, or a
	// string that does not match its pattern.
	FaultInvalidArgument FaultCode = "INVALID_ARGUMENT"
	// FaultUnknownField is a request carrying a member no schema declares.
	//
	// Separate from INVALID_ARGUMENT rather than folded into it, because the
	// two mean different things to a caller. A wrong value is a call to fix;
	// an unknown field is usually a caller built against a different version,
	// and telling it apart from a typo is worth one code.
	FaultUnknownField FaultCode = "UNKNOWN_FIELD"
	// FaultArgumentTooLarge is a request whose arguments exceed a documented
	// bound: too many bytes, too many array elements, or a string too long.
	FaultArgumentTooLarge FaultCode = "ARGUMENT_TOO_LARGE"
	// FaultProjectMismatch is a project_id that does not name the repository
	// this server was started against.
	//
	// This is never an authorisation decision. The server serves exactly one
	// checkout, chosen by whoever started it, and this code means the caller
	// believes it is talking to a different one. Answering the call anyway
	// would run an experiment against a repository the caller did not mean.
	FaultProjectMismatch FaultCode = "PROJECT_MISMATCH"
	// FaultRunNotFound is a run_id that names no run this server started.
	//
	// It is also what a caller gets for a run belonging to a different
	// project, which is why the message never distinguishes the two: telling
	// a caller that a run exists but is not theirs is itself a disclosure.
	FaultRunNotFound FaultCode = "RUN_NOT_FOUND"
	// FaultIdempotencyConflict is an idempotency key reused with different
	// canonical inputs.
	FaultIdempotencyConflict FaultCode = "IDEMPOTENCY_CONFLICT"
	// FaultPathRejected is a repository_file that does not resolve to a
	// regular file inside the checkout: traversal, a symlink leaving the
	// tree, a device or a pipe, or a path that is simply absent.
	FaultPathRejected FaultCode = "PATH_REJECTED"
	// FaultSafetyUnavailable is a safety subsystem that could not be
	// established, so the experiment did not start.
	//
	// This is the fail closed code. It is returned when the thing that would
	// have contained the experiment is missing, never when the experiment
	// itself found a problem. A monitoring failure must never widen access,
	// so a subsystem that cannot be brought up stops the run instead.
	FaultSafetyUnavailable FaultCode = "SAFETY_UNAVAILABLE"
	// FaultRunNotCancellable is a cancel of a run that already finished.
	FaultRunNotCancellable FaultCode = "RUN_NOT_CANCELLABLE"
	// FaultUnsupported is a documented capability this build does not serve.
	FaultUnsupported FaultCode = "UNSUPPORTED"
	// FaultBranchLocked is a branch another Antifailure process holds.
	//
	// Separate from SAFETY_UNAVAILABLE because nothing is missing: the lock
	// that would contain this call is held by a live process, another
	// af mcp server or a command at a terminal, and the call was refused
	// rather than allowed to fight it. The detail names that process and
	// what it is doing, in the words the command line prints for the same
	// refusal. It is retryable: the holder finishes and the branch clears.
	FaultBranchLocked FaultCode = "BRANCH_LOCKED"
	// FaultNotSetUp is a call that needs a project when there is none: no
	// antifailure.yaml, or one that cannot be read.
	FaultNotSetUp FaultCode = "NOT_SET_UP"
	// FaultAlreadySetUp is set_up_project in a project that has
	// antifailure.yaml. Nothing was changed.
	FaultAlreadySetUp FaultCode = "ALREADY_SET_UP"
	// FaultNeedsAnswer is a question only the caller or a person can answer.
	FaultNeedsAnswer FaultCode = "NEEDS_ANSWER"
	// FaultInternal is a defect in this server.
	//
	// The detail is a fixed sentence. Whatever went wrong is written to
	// standard error for whoever runs the server, and is not handed to the
	// caller, because an internal failure string is a description of the host.
	FaultInternal FaultCode = "INTERNAL"
)

// Error renders the fault for a Go caller and for the server log.
func (f *Fault) Error() string {
	var b strings.Builder
	b.WriteString(string(f.Code))
	if f.Field != "" {
		b.WriteString(" at ")
		b.WriteString(f.Field)
	}
	if f.Detail != "" {
		b.WriteString(": ")
		b.WriteString(f.Detail)
	}
	return b.String()
}

// Unwrap exposes the underlying engine error to errors.Is and errors.As.
func (f *Fault) Unwrap() error { return f.wrapped }

// faultf builds a fault with a formatted detail.
func faultf(code FaultCode, format string, args ...any) *Fault {
	return &Fault{Code: code, Detail: fmt.Sprintf(format, args...)}
}

// fieldFault builds a fault that blames one argument.
func fieldFault(code FaultCode, field, format string, args ...any) *Fault {
	return &Fault{Code: code, Field: field, Detail: fmt.Sprintf(format, args...)}
}

// internalFault wraps a defect without disclosing it.
//
// The caller sees a fixed sentence. The cause travels in the wrapped error, so
// the server can log it to standard error where the operator will see it.
func internalFault(err error) *Fault {
	return &Fault{
		Code:      FaultInternal,
		Detail:    "This server failed to complete the call. The cause was written to the server log.",
		Retryable: true,
		wrapped:   err,
	}
}

// faultDocument is how a fault appears inside a tool result.
//
// Faults are reported in a successful JSON-RPC response rather than as a
// protocol error, because a tool that ran and refused is telling the model
// something it is meant to read and act on. Reserving the protocol error
// channel for genuine protocol faults keeps the two legible.
type faultDocument struct {
	Kind      string `json:"kind"`
	Code      string `json:"code"`
	Detail    string `json:"detail"`
	Field     string `json:"field,omitempty"`
	Retryable bool   `json:"retryable"`
	// Cause is the engine's own explanation of what failed underneath the
	// tool, when the engine had one. It is absent for a raw error, whose
	// text is a description of the host and stays in the server log.
	Cause *causeDocument `json:"cause,omitempty"`
}

// causeDocument is a catalogued engine error, in the shape the CLI prints it.
//
// On 2026-09-06 a held branch lock made af golden list print AF-RUN-003 with
// the holder's process id, when it took the lock, and what to do, while the
// MCP tool asking the identical question returned SAFETY_UNAVAILABLE and
// "the server log says why". No tool on the server reads that log. An agent
// on the MCP surface had a dead end where a person at a terminal had a
// process id and a one line fix. The four fields here are the four lines the
// CLI prints, so the two surfaces cannot explain the same failure
// differently.
type causeDocument struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Next    string `json:"next,omitempty"`
	More    string `json:"more"`
	// Retryable is the catalog's own answer, which can differ from the
	// fault's: a lock held by a live process clears on its own, a rejected
	// credential does not.
	Retryable bool `json:"retryable"`
}

// document renders the caller facing form.
func (f *Fault) document() faultDocument {
	if f.withoutCause {
		return faultDocument{Kind: "error", Code: string(f.Code), Detail: f.Detail, Field: f.Field, Retryable: f.Retryable}
	}
	return faultDocument{
		Kind: "error", Code: string(f.Code), Detail: withCause(f.Detail, f.wrapped),
		Field: f.Field, Retryable: f.Retryable, Cause: describeCause(f.wrapped),
	}
}

// describeCause renders the catalogued error underneath err, or nil.
//
// Only a catalogued error is rendered. Its message and next step are
// sentences this repository wrote, with the fields it chose to fill in, and
// they are exactly what the CLI prints on a terminal for the same failure.
// The raw error that a catalogued one may itself wrap is not rendered, the
// same as the CLI, which prints it only under a verbose flag: that text is
// written by a driver or the operating system and can name a host or a path.
func describeCause(err error) *causeDocument {
	var coded *aferrors.Error
	if err == nil || !aferrors.As(err, &coded) {
		return nil
	}
	// A copy with checked values. The error itself is also the one that goes to
	// the server log, and that one stays whole.
	told := &aferrors.Error{Entry: coded.Entry, Fields: map[string]string{}}
	for name, value := range coded.Fields {
		told.Fields[name] = causeValue(value)
	}
	message, next := told.Message(), told.NextStep()
	if lock.HeldHere(err) {
		// The catalog says to stop the holder, which is the server the caller talks to.
		message, next = "Another tool of this server is using the app copy.", "Wait until it has ended, then ask again."
	}
	return &causeDocument{
		Code:      string(coded.Code()),
		Message:   safeText(message, 600),
		Next:      safeText(next, 600),
		More:      coded.DocsURL(),
		Retryable: coded.Retryable(),
	}
}

// heldBack stands where a value of an error was not repeated.
const heldBack = "(held back)"

// causeValue is a value of a catalogued error, when it is a name, a number or a
// time. Any other value can quote antifailure.yaml, a command, a database or a
// path on this machine. The same command in a terminal prints it.
func causeValue(s string) string {
	if name, ok := safeIdentifier(resultRedactor.String(s)); ok {
		return name
	}
	if at, err := time.Parse(time.RFC3339, s); err == nil {
		return at.Format(time.RFC3339)
	}
	return heldBack
}

// explainCause is describeCause as one run of prose, for a detail or a
// summary that has to carry the reason in the same string.
func explainCause(err error) string {
	c := describeCause(err)
	if c == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(c.Code)
	b.WriteString(": ")
	b.WriteString(c.Message)
	if c.Next != "" {
		b.WriteString(" Next: ")
		b.WriteString(c.Next)
	}
	b.WriteString(" More: ")
	b.WriteString(c.More)
	return b.String()
}

// serverLogSentence matches the sentence a first version of every
// unavailable result ended with, "the server log says why" and its variants,
// with whatever punctuation joined it to the sentence before.
var serverLogSentence = regexp.MustCompile(`(?i)(;\s*|\s+|^)the server log says[^.]*\.`)

// withCause finishes an unavailable detail with the reason, when there is one.
//
// The sentence pointing at the server log is removed whatever err is. The
// caller of a tool cannot read that log: the only logs tool on the server
// reads the application under test, and pointing at a log with no way to
// read it is worse than not mentioning a log at all. In its place goes the
// engine's own explanation when the failure is catalogued, and otherwise an
// honest sentence about where the cause went and how a person can see it.
func withCause(detail string, err error) string {
	detail = strings.TrimSpace(serverLogSentence.ReplaceAllStringFunc(detail, func(m string) string {
		if strings.HasPrefix(m, ";") {
			return "."
		}
		return ""
	}))
	if err == nil {
		return detail
	}
	if unknown := (*projectgit.BranchError)(nil); errors.As(err, &unknown) {
		return detail + " " + branchUnknown(unknown)
	}
	reason := explainCause(err)
	if reason != "" && strings.Contains(detail, reason) {
		// A detail that already carries the explanation, the lock refusal
		// writes it in because a stored run keeps nothing else, is not given
		// it a second time.
		return detail
	}
	if reason == "" {
		reason = "The cause was written to this server's standard error, which no tool " +
			"here reads; the same command at a terminal prints it."
	}
	if detail == "" {
		return reason
	}
	return detail + " " + reason
}

// asFault converts any error into a fault, so that no path can return an
// unclassified error to a caller.
func asFault(err error) *Fault {
	if err == nil {
		return nil
	}
	var f *Fault
	if errors.As(err, &f) {
		return f
	}
	return internalFault(err)
}
