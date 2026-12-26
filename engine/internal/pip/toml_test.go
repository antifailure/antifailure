package pip

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAFileThatWouldHoldTheRunIsRefusedAtOnce(t *testing.T) {
	t.Parallel()
	many := func(n int, line string) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, line, i)
		}
		return b.String()
	}
	for name, c := range map[string]struct{ body, says string }{
		"size":                   {"# " + strings.Repeat("x", MaxTOML), "larger than 11 MB"},
		"a key of many parts":    {"a" + strings.Repeat(".a", 100_000) + " = 1", "more than 12 parts"},
		"a quoted key":           {"a" + strings.Repeat(`."."`, 100_000) + " = 1", "more than 12 parts"},
		"a header of many parts": {"[a" + strings.Repeat(".a", 100_000) + "]", "more than 12 parts"},
		"parts in a table":       {"x = {a" + strings.Repeat(".a", 100_000) + " = 1}", "more than 12 parts"},
		"keys":                   {many(400_000, "k%d = 1\n"), "too many keys"},
		"keys in a table":        {"x = {" + many(400_000, "k%d = 1,") + "}", "too many keys"},
		"keys in a list":         {"x = [1, {" + many(400_000, "k%d = 1,") + "}]", "too many keys"},
		"headers":                {many(400_000, "[k%d]\n"), "too many keys"},
		"keys behind a comment":  {"# \"\n" + many(400_000, "k%d = '''\n'''\n"), "too many keys"},
		"lists in lists":         {"x = " + strings.Repeat("[", 100_000), "nested more than 24"},
		"tables in tables":       {"x = " + strings.Repeat("{a=", 100_000), "nested more than 24"},
	} {
		start := time.Now()
		_, err := TOML([]byte(c.body))
		require.ErrorContains(t, err, c.says, name)
		require.Less(t, time.Since(start), 5*time.Second, name)
	}
}

func TestAnOrdinaryFileIsWithinTheBounds(t *testing.T) {
	t.Parallel()
	entry := "[[package]]\nname = \"a.b.c.d.e.f.g.h.i.j.k.l.m\" # x = 1\nversion = '1.0'\nwheels = [\n    { url = \"https://a.b/c.d-1.0.whl\", size = 1 },\n]\n[package.metadata]\nx = \"\"\"a\n\"b\" = \\\" [ {\"\"\"\ny = '''it's {'''\n"
	doc, err := TOML([]byte(strings.Repeat(entry, 20_000)))
	require.NoError(t, err)
	require.Len(t, doc["package"], 20_000)
}
