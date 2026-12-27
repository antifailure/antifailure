package env

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"sync"
)

// seedOutput runs a seed command to its end and returns what it printed,
// standard output and standard error together, and stops waiting for more of
// it once ctx has ended.
//
// It replaces CombinedOutput, which waits for something a cancel cannot reach.
// A seed is a shell line, and what does the work is rarely the shell: npm run
// seed is a shell that starts npm that starts node. Cancelling the run kills
// the process this engine started and nothing under it, and whatever is left
// still holds the pipe the output is read from. CombinedOutput returns only
// when that pipe closes, so a cancelled af up sat here until the seed finished
// by itself, holding the branch's lock, and the next command on the branch was
// refused as held by a run its caller had already been told was cancelled.
//
// Only the cancelled case changes. A seed that hands part of its work to a
// child and exits has always been waited for until that child is done, because
// the child holds the same pipe, and a golden published before then would be
// missing whatever the child had yet to write. That wait is kept: without a
// cancel this returns when the last holder of the pipe lets go, as before.
//
// What a cancel leaves running is left running. It is not killed here,
// because killing it means putting the command in a process group of its own,
// and a command in its own group can no longer read the terminal af was
// started from. It was never killed before either; the difference is that the
// run no longer waits for it.
func seedOutput(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	// The pipe itself rather than a writer for os/exec to copy into, because
	// that copy is the wait described above and Wait does not return until it
	// is done.
	cmd.Stdout, cmd.Stderr = write, write
	if err := cmd.Start(); err != nil {
		_ = write.Close()
		_ = read.Close()
		return nil, err
	}
	// This process's own hold on the writing end, let go so that the read ends
	// when the command and everything it started have let go of theirs.
	_ = write.Close()

	var out seedBuffer
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		_, _ = io.Copy(&out, read)
	}()

	waitErr := cmd.Wait()
	select {
	case <-drained:
	case <-ctx.Done():
		// A command that exited cleanly and left a child still working has not
		// finished seeding, so a run that stopped waiting for it must not be
		// read as a seed that completed.
		if waitErr == nil {
			waitErr = ctx.Err()
		}
	}
	// Closing the reading end is what ends the copy when it was abandoned
	// above. The buffer is read under its lock, because on a platform where
	// closing does not interrupt a read in progress the copy is still running.
	_ = read.Close()
	return out.bytes(), waitErr
}

// seedBuffer collects a seed command's output where the goroutine filling it
// and the caller reading it may overlap.
type seedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *seedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *seedBuffer) bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.buf.Bytes())
}
