package pgcopy

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"syscall"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// A pg_restore from 17 on begins every connection with SET transaction_timeout,
// which a server before 17 does not know. Nothing turns that off, and with
// --exit-on-error the copy ended there, with nothing in it. The usual way into it is
// a machine with only the newest client tools, and a provider with an older Postgres.
//
// An older pg_restore is no way out, because it cannot read what a newer pg_dump
// wrote. So for that pairing alone the restore runs without --exit-on-error, and
// restoreErrors does what the flag did, for every error but this one.

// transactionTimeoutMajor is the first Postgres that has the setting.
const transactionTimeoutMajor = 17

var (
	// unknownTimeout is the refusal of that one statement, as pg_restore prints it.
	// The words before the name are the server's, and can be in any language.
	unknownTimeout = regexp.MustCompile(`could not execute query: [^\n]*"transaction_timeout"[^\n]*\nCommand was: SET transaction_timeout = 0;\n`)
	refusalLine    = regexp.MustCompile(`(?:pg_restore: error: )?` + unknownTimeout.String())
	// stopsRestore is what a real error leaves behind once the refusals are gone. Every
	// failed statement ends with its own "Command was", which nothing that the message
	// quotes from the database can take away.
	stopsRestore = regexp.MustCompile(`Command was: [^\n]*\n|COPY failed for table `)
	// ignoredErrors is the last line of a restore that went to its end.
	ignoredErrors = regexp.MustCompile(`errors ignored on restore: [0-9]+\n$`)
)

// restoreErrors is what a pg_restore wrote to its standard error.
type restoreErrors struct {
	text strings.Builder
	// older says that the server is too old for the setting.
	older bool
	// stop ends the restore.
	stop    func()
	stopped bool
}

// Write keeps the text, and ends a restore into an older server at its first real error.
func (r *restoreErrors) Write(p []byte) (int, error) {
	n, err := r.text.Write(p)
	if r.older && !r.stopped && stopsRestore.MatchString(r.String()) {
		r.stopped = true
		r.stop()
	}
	return n, err
}

// String is the text without the refusals of the setting.
func (r *restoreErrors) String() string {
	if !r.older {
		return r.text.String()
	}
	return refusalLine.ReplaceAllString(r.text.String(), "")
}

// result is the error of a finished restore. It is nil when the refused setting is all
// that went wrong.
//
// Every error it printed has to be one of the refusals. Each begins with "error: ", also
// where the lines of two jobs are mixed. A message that quotes something like a refusal
// adds to both sides of that count, and to the tool's own as well. Write sees it by the
// statement that is left. Only COPY quotes rows without one, and Write knows it by name.
func (r *restoreErrors) result(err error) error {
	var exit *exec.ExitError
	if !r.older || r.stopped || !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return err
	}
	text := r.text.String()
	refused := len(unknownTimeout.FindAllString(text, -1))
	if refused > 0 && strings.Count(text, "error: ") == refused && ignoredErrors.MatchString(text) {
		return nil
	}
	return err
}

// restoreCommand builds a pg_restore run that stops at the first error. What it
// returned is read with restoreResult.
//
// A restore that goes on leaves a half loaded database that looks complete. Stopping is
// what makes a failed refresh fail rather than publish something partial. It is not a
// nicety: a foreign key that could not be validated is reported and skipped by default,
// so without this a copy can land the rows and silently omit the constraint.
func restoreCommand(ctx context.Context, path string, target secrets.Value, args ...string) *exec.Cmd {
	written := &restoreErrors{}
	if toolMajor(path) >= transactionTimeoutMajor {
		// 0 is a server that could not be asked. It gets the flag, like any other.
		major := serverMajor(ctx, target)
		written.older = major > 0 && major < transactionTimeoutMajor
	}
	flags := []string{"--no-owner", "--no-privileges"}
	if !written.older {
		flags = append(flags, "--exit-on-error")
	}
	cmd := toolCommand(ctx, path, target, append(flags, args...)...)
	cmd.Stderr = written
	written.stop = func() {
		// Asked to end, it ends its jobs and cancels what they run as well.
		if runtime.GOOS == "windows" || cmd.Process.Signal(syscall.SIGTERM) != nil {
			_ = cmd.Process.Kill()
		}
	}
	return cmd
}

// restoreResult is what a restore wrote, and its error, once it has ended with err.
func restoreResult(cmd *exec.Cmd, err error) (string, error) {
	written, ok := cmd.Stderr.(*restoreErrors)
	if !ok {
		return "", err
	}
	return written.String(), written.result(err)
}
