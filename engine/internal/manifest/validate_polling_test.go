package manifest_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// pollingManifest is the smallest manifest that carries one invariant with the
// given polling lines, so each test states only the fields it is about.
func pollingManifest(lines string) string {
	return strings.TrimSpace(fmt.Sprintf(`
version: 1
name: shop
services:
  - name: web
    port: 3000
invariants:
  - name: jobs-finish
    sql: |
      SELECT id FROM jobs WHERE state <> 'done'
%s
`, lines))
}

// An eventual invariant with a sensible timeout and wait is accepted, and so is
// one with the timeout alone, because the default wait is a documented thing.
func TestPollingAcceptsATimeoutWithAndWithoutAWait(t *testing.T) {
	for _, lines := range []string{
		"    timeout: 30s\n",
		"    timeout: 5m\n    wait: 500ms\n",
		"    timeout: 30m\n    wait: 100ms\n",
	} {
		_, err := parse(t, pollingManifest(lines))
		require.NoError(t, err, lines)
	}
}

// A timeout that does not parse is refused, and the message names the field
// and the spellings that are allowed.
func TestPollingRefusesATimeoutThatIsNotADuration(t *testing.T) {
	_, err := parse(t, pollingManifest("    timeout: soon\n"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "invariants[0].timeout")
	require.Contains(t, err.Error(), "is not a duration")
	require.Contains(t, err.Error(), "ms, s, m, h, or d")
}

// Zero and anything past thirty minutes are refused. A timeout of zero would
// check once and call it a wait, and an hour long correctness check holds a
// whole run hostage to a question a person would stop asking after a minute.
func TestPollingRefusesATimeoutOutsideTheRange(t *testing.T) {
	for _, lines := range []string{"    timeout: 0s\n", "    timeout: 31m\n", "    timeout: 1h\n"} {
		_, err := parse(t, pollingManifest(lines))
		require.Error(t, err, lines)
		require.Contains(t, err.Error(), "invariants[0].timeout", lines)
		require.Contains(t, err.Error(), "outside the range this allows", lines)
		require.Contains(t, err.Error(), "no longer than 30m", lines)
	}
}

// A wait with no timeout is refused rather than ignored, because the author
// meant the invariant to be eventual and checking it once would hide that.
func TestPollingRefusesAWaitWithoutATimeout(t *testing.T) {
	_, err := parse(t, pollingManifest("    wait: 1s\n"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "invariants[0].wait")
	require.Contains(t, err.Error(), "sets a wait but no timeout")
	require.Contains(t, err.Error(), "wait only means something with timeout")
}

// Polling faster than 100ms asks the database the same question before it can
// have changed its answer, so the floor is refused with the number in it.
func TestPollingRefusesAWaitShorterThanTheFloor(t *testing.T) {
	_, err := parse(t, pollingManifest("    timeout: 5s\n    wait: 50ms\n"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "invariants[0].wait")
	require.Contains(t, err.Error(), "at least 100ms")
}

// A wait that is not shorter than the timeout would never be polled: the first
// pause would already run past the deadline. Equal is refused as well.
func TestPollingRefusesAWaitThatIsNotShorterThanTheTimeout(t *testing.T) {
	for _, lines := range []string{"    timeout: 5s\n    wait: 5s\n", "    timeout: 5s\n    wait: 10s\n"} {
		_, err := parse(t, pollingManifest(lines))
		require.Error(t, err, lines)
		require.Contains(t, err.Error(), "invariants[0].wait", lines)
		require.Contains(t, err.Error(), "not shorter than its timeout", lines)
	}
}

// A wait that does not parse is refused on its own field, and the timeout check
// does not pile a second, misleading message on top.
func TestPollingRefusesAWaitThatIsNotADuration(t *testing.T) {
	_, err := parse(t, pollingManifest("    timeout: 5s\n    wait: often\n"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "invariants[0].wait")
	require.Contains(t, err.Error(), "is not a duration")
	require.NotContains(t, err.Error(), "not shorter than its timeout")
}

// An invariant without the new fields is exactly as valid as it always was.
func TestPollingLeavesAPlainInvariantAlone(t *testing.T) {
	_, err := parse(t, pollingManifest(""))
	require.NoError(t, err)
}
