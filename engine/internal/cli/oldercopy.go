package cli

import (
	"context"
	"fmt"

	"github.com/antifailure/antifailure/engine/internal/env"
)

// codeComparer is what olderCopy asks of a copy.
type codeComparer interface {
	OlderThanCode(context.Context) ([]string, error)
}

// olderCopy is one line for a command that uses the copy as it is, and empty when the
// copy has the code on disk.
func olderCopy(ctx context.Context, o codeComparer) string {
	older, err := o.OlderThanCode(ctx)
	switch {
	case err != nil:
		return "Nobody can say if the copy that is up has the code on disk. To be sure, run af up first."
	case len(older) > 0:
		return fmt.Sprintf("The copy that is up is older than the code on disk (%s changed since), and this "+
			"answer is about the older code. Run af up to update it.", englishAnd(older))
	}
	return ""
}

// sayOlderCopy prints that line before a command that uses the copy. It goes to the error
// stream, so a JSON document stays one. A branch somebody named is not what is on disk.
func sayOlderCopy(ctx context.Context, e *Env, o *env.Orchestrator, branch string) {
	if branch != "" {
		return
	}
	if status, err := o.Status(ctx); err != nil || !env.CopyIsUp(status) {
		return
	}
	if line := olderCopy(ctx, o); line != "" {
		_, _ = fmt.Fprintf(e.Out.Err, "  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), line)
	}
}
