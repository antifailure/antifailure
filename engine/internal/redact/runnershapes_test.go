package redact_test

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

var updateShapes = flag.Bool("update-runner-shapes", false, "write the shapes the runner reads")

const runnerShapes = "../../../runner/src/secretshapes.gen.ts"

// The runner keeps credentials out of what it sends to a model, and it has to
// know the same shapes as the engine. It reads this file, which is written from
// DefaultRules, so there is one list.
func TestTheRunnerKnowsTheSameShapes(t *testing.T) {
	var b strings.Builder
	b.WriteString("// Written from DefaultRules in engine/internal/redact. Do not edit. From engine/:\n" +
		"// go test ./internal/redact -run TestTheRunnerKnowsTheSameShapes -update-runner-shapes\n\n" +
		"/** The shapes of a credential, and which group of a match holds it. */\n" +
		"export const SECRET_SHAPES: readonly { readonly name: string; readonly source: string; " +
		"readonly flags: string; readonly group: number }[] = [\n")
	for _, r := range redact.DefaultRules() {
		source, flags := r.Pattern.String(), ""
		for prefix, f := range map[string]string{"(?i)": "i", "(?s)": "s"} {
			if rest, ok := strings.CutPrefix(source, prefix); ok {
				source, flags = rest, f
			}
		}
		require.NotContains(t, source, "(?i)", "%s: a flag inside a pattern does not carry over", r.Name)
		require.NotContains(t, source, "(?s)", "%s: a flag inside a pattern does not carry over", r.Name)
		require.NotContains(t, source, "(?P", "%s: a named group does not carry over", r.Name)
		fmt.Fprintf(&b, "  { name: %s, source: %s, flags: %s, group: %d },\n",
			strconv.Quote(r.Name), strconv.Quote(source), strconv.Quote(flags), r.Group)
	}
	b.WriteString("];\n")
	if *updateShapes {
		require.NoError(t, os.WriteFile(runnerShapes, []byte(b.String()), 0o644))
	}
	have, err := os.ReadFile(runnerShapes)
	require.NoError(t, err)
	require.Equal(t, b.String(), string(have), "run the command at the top of the file")
}
