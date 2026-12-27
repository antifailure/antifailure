package pgcopy

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// sqlstate matches a Postgres SQLSTATE code, five alphanumeric characters.
var sqlstate = regexp.MustCompile(`SQLSTATE\s+([0-9A-Z]{5})`)

// runPipeline runs pg_dump and pg_restore as a single pipe: pg_dump's stdout
// is pg_restore's stdin, and both commands are waited for before this
// returns.
//
// The old code waited for the dump first and then the restore. That hangs
// whenever pg_restore exits early: the parent still holds the read end of
// the dump's stdout pipe, pg_dump's write blocks once the pipe is full, and
// the parent waits forever with no output. pg_restore's own error, which is
// on its stderr, was never shown either.
//
// Both waits run in goroutines and whichever command exits first decides
// what happens. A failing restore closes the pipe and kills the dump. A
// failing dump kills the restore. A clean exit from either side still waits
// for the other. Every path waits for both commands, so no goroutine and no
// child process is left behind.
//
// When the context is cancelled exec.CommandContext kills both commands, and
// that is reported as an interruption rather than as a program error.
func runPipeline(ctx context.Context, source secrets.Value, dump, restore *exec.Cmd) error {
	pipe, err := dump.StdoutPipe()
	if err != nil {
		return fmt.Errorf("pgcopy: pipe the dump: %w", err)
	}
	restore.Stdin = pipe

	var dumpErr strings.Builder
	dump.Stderr = &dumpErr
	if restore.Stderr == nil {
		restore.Stderr = &restoreErrors{}
	}

	if err := dump.Start(); err != nil {
		return fmt.Errorf("pgcopy: start pg_dump: %w", err)
	}
	if err := restore.Start(); err != nil {
		_ = dump.Process.Kill()
		_ = dump.Wait()
		return fmt.Errorf("pgcopy: start pg_restore: %w", err)
	}

	type waitResult struct {
		program string
		err     error
		stderr  string
	}
	results := make(chan waitResult, 2)
	go func() {
		err := dump.Wait()
		results <- waitResult{program: "pg_dump", err: err, stderr: dumpErr.String()}
	}()
	go func() {
		text, err := restoreResult(restore, restore.Wait())
		results <- waitResult{program: "pg_restore", err: err, stderr: text}
	}()

	// Whichever command exits first decides the outcome. Close the read end
	// of the pipe so that a dump whose restore has already gone does not
	// block in write() forever with nobody reading.
	first := <-results
	_ = pipe.Close()
	if first.err != nil {
		var other *exec.Cmd
		if first.program == "pg_dump" {
			other = restore
		} else {
			other = dump
		}
		_ = other.Process.Kill()
	}
	second := <-results

	// exec.CommandContext kills both commands when the context is cancelled,
	// so that is an interruption, not a pg_dump or pg_restore failure.
	if ctx.Err() != nil {
		return fmt.Errorf("pgcopy: the copy was interrupted: %w", ctx.Err())
	}

	if first.err != nil {
		if first.program == "pg_restore" {
			return transcriptError(ctx, source, "pg_restore", scrub(first.stderr))
		}
		return transcriptError(ctx, source, "pg_dump", first.stderr)
	}
	if second.err != nil {
		if second.program == "pg_restore" {
			return transcriptError(ctx, source, "pg_restore", scrub(second.stderr))
		}
		return transcriptError(ctx, source, "pg_dump", second.stderr)
	}
	return nil
}

// scrub reduces pg_restore's stderr to what is safe to show. A COPY failure
// quotes row data in CONTEXT and DETAIL lines and often in the first line
// itself, and that data belongs to the source.
//
// Only one line is kept, truncated to 300 characters: the first that says
// "error:", which is the headline pg_restore prints, or the first non empty line
// when none does. A warning can come before it, and the lines after it are the
// "Command was:" trailer, whose tail is the body of whatever statement failed
// (a fourth proof run showed a function body where the reason belonged). Then a
// SQLSTATE code is appended when one appears anywhere in the stream. This is
// applied to restore's stderr only; pg_dump's stderr is unchanged.
func scrub(stderr string) string {
	var first string
	for _, line := range strings.Split(stderr, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if first == "" {
			first = line
		}
		if strings.Contains(strings.ToLower(line), "error:") {
			first = line
			break
		}
	}
	if len(first) > 300 {
		first = first[:300]
	}
	var state string
	for _, line := range strings.Split(stderr, "\n") {
		if m := sqlstate.FindStringSubmatch(line); m != nil {
			state = " (SQLSTATE " + m[1] + ")"
			break
		}
	}
	return first + state
}
