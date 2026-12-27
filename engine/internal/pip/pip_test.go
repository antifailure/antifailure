package pip

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// What pip 25 makes of the same text.
func TestLines(t *testing.T) {
	t.Parallel()
	for body, want := range map[string][]string{
		"a==1\nb==2\n":             {"a==1", "b==2"},
		"a==1 # x\n":               {"a==1"},
		"a==1#x\n":                 {"a==1#x"},
		"# x \\\na==1\n":           {"a==1"},
		"  # x \\\na==1\n":         {"a==1"},
		"a==1 \\\n --hash=x\nb\n":  {"a==1  --hash=x", "b"},
		"a==1 \\\n# x\nb\n":        {"a==1", "b"},
		"a==1 # x \\\nb==2\nc\n":   {"a==1", "c"},
		"a==1 \\\n\nb==2\n":        {"a==1", "b==2"},
		"# x\fa==1\n":              {"a==1"},
		"# x\ra==1\r\nb":           {"a==1", "b"},
		"# x\u2028a==1\u0085b\v c": {"a==1", "b", "c"},
		"\ufeffa==1":               {"a==1"},
		"a==1\\":                   {"a==1"},
		"a==1\u00a0# x":            {"a==1"},
		"\u00a0# x \\\na==1":       {"a==1"},
		"a==1\u3000#x\nb\u2003":    {"a==1", "b"},
		"a==1\u200b# x":            {"a==1\u200b# x"},
		"":                         nil,
	} {
		require.Equal(t, want, Lines(body), "%q", body)
	}
}

func TestSplit(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]struct {
		requirement string
		options     []Option
	}{
		"a==1 --hash=x --hash y": {"a==1", []Option{{"--hash", "x"}, {"--hash", "y"}}},
		"-r x.txt":               {"", []Option{{"--requirement", "x.txt"}}},
		"-rx.txt":                {"", []Option{{"--requirement", "x.txt"}}},
		"--requirem 'a b.txt'":   {"", []Option{{"--requirement", "a b.txt"}}},
		"-e .":                   {"", []Option{{"--editable", "."}}},
	} {
		requirement, options, err := Split(line)
		require.NoError(t, err)
		require.Equal(t, want.requirement, requirement)
		require.Equal(t, want.options, options)
	}
	for _, line := range []string{"-r 'x", "--not-an-option", "--req x", "-Z", "-r", "--index-url=", "-e ''"} {
		_, _, err := Split(line)
		require.Error(t, err, line)
	}
}

func TestText(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"a\n":                          "a\n",
		"\ufeffa\n":                    "a\n",
		"\ufeff# coding: latin-1\na\n": "# coding: latin-1\na\n",
		"# -*- coding: utf_8 -*-\na\n": "# -*- coding: utf_8 -*-\na\n",
		"a\nb\n# coding: utf-7\n":      "a\nb\n# coding: utf-7\n",
		"a # coding: utf-7\n":          "a # coding: utf-7\n",
	} {
		got, err := Text(raw)
		require.NoError(t, err, "%q", raw)
		require.Equal(t, want, got)
	}
	for _, raw := range []string{"# coding: utf-7\n", "a\n# vim: fileencoding=cp1252\n", "a\x00", "\xff\xfea", "caf\xe9"} {
		_, err := Text(raw)
		require.Error(t, err, "%q", raw)
	}
}
