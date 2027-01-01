package pgcopy

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRestoreFrom_StoredArchiveNeedsANewerReader(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binaries are shell scripts")
	}
	ctx, _, target := noDatabase(t)
	newer := fakeTools(t, "", `#!/bin/sh
if [ "$1" = --version ]; then echo 'pg_restore (PostgreSQL) 17.10'; exit 0; fi
read -r archive && [ "$archive" = "stored dump" ]
`)
	fakeTools(t, "", `#!/bin/sh
if [ "$1" = --version ]; then echo 'pg_restore (PostgreSQL) 14.25'; exit 0; fi
echo 'pg_restore: error: unsupported version (1.16) in file header' >&2
exit 1
`)
	restore := func() error {
		return RestoreFrom(ctx, target, strings.NewReader("stored dump\n"))
	}
	require.ErrorContains(t, restore(), "unsupported version (1.16) in file header")
	searchDirs = []string{newer}
	require.NoError(t, restore())
}

// What pg_restore 17 and 18 write into a server before 17, as they wrote it.
const (
	refusal = "pg_restore: error: could not execute query: ERROR:  unrecognized configuration parameter \"transaction_timeout\"\nCommand was: SET transaction_timeout = 0;\n"
	exists  = "pg_restore: error: could not execute query: ERROR:  relation \"b\" already exists\nCommand was: CREATE TABLE public.b (\n    id integer NOT NULL\n);\n\n\n"
	ignored = "pg_restore: warning: errors ignored on restore: 1\n"
	twice   = "pg_restore: warning: errors ignored on restore: 2\n"
	// quoted is a value, or a name, that looks like the refusal once a message quotes it.
	failed = "pg_restore: error: could not execute query: ERROR:  "
	quoted = "transaction_timeout\"\nCommand was: SET transaction_timeout = 0;\n"
)

func TestRestoreErrors_OnlyTheRefusedSettingIsLetThrough(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the exit codes come from a shell")
	}
	one := exec.Command("sh", "-c", "exit 1").Run()
	two := exec.Command("sh", "-c", "exit 2").Run()
	for _, tc := range []struct {
		name, text string
		older      bool
		err        error
		fails      bool
		stops      bool
	}{
		{"the setting", refusal + ignored, true, one, false, false},
		{"the setting in every job", strings.Repeat(refusal, 6) + twice, true, one, false, false},
		{"in another language", strings.ReplaceAll(refusal, "ERROR:  unrecognized configuration parameter", "FEHLER:  nicht erkannter Konfigurationsparameter") + ignored, true, one, false, false},
		{"French quotation marks", strings.Replace(refusal, `unrecognized configuration parameter "transaction_timeout"`, "paramètre de configuration « transaction_timeout » non reconnu", 1) + ignored, true, one, false, false},
		{"the lines of two jobs mixed", "pg_restore: error: pg_restore: error: " + strings.ReplaceAll(refusal+refusal, "pg_restore: error: ", "") + twice, true, one, false, false},
		{"a warning of the server", refusal + "pg_restore: WARNING:  wal_level is insufficient\n" + ignored, true, one, false, false},
		{"no error at all", "", true, nil, false, false},
		{"a second error", refusal + exists + twice, true, one, true, true},
		{"rows that do not fit", refusal + "pg_restore: error: COPY failed for table \"a\": ERROR:  invalid input syntax\n" + ignored, true, one, true, true},
		{"an error of the tool", refusal + "pg_restore: error: could not read from input file\n" + ignored, true, one, true, false},
		{"an end before the end", refusal, true, one, true, false},
		{"another exit code", refusal + ignored, true, two, true, false},
		{"no reason given", ignored, true, one, true, false},
		{"another setting", strings.ReplaceAll(refusal, "transaction_timeout", "other_timeout") + ignored, true, one, true, true},
		{"a server that knows the setting", refusal + ignored, false, one, true, false},
		{"a value that looks like the setting", refusal + failed + "invalid input syntax for type integer: \"" + quoted + "\"\nCommand was: REFRESH MATERIALIZED VIEW public.mv;\n\n\n" + twice, true, one, true, true},
		{"a name that looks like the setting", refusal + failed + "relation \"" + quoted + "\" already exists\nCommand was: CREATE TABLE public.\"" + strings.Replace(quoted, "\"", "\"\"", 1) + "\" (\n    id integer\n);\n\n\n" + twice, true, one, true, true},
		{"a message that ends like the setting", refusal + failed + "\"" + quoted + "Command was: CREATE INDEX late ON public.a USING btree (id);\n\n\n" + twice, true, one, true, true},
		{"a row that looks like the setting", refusal + "pg_restore: error: COPY failed for table \"a\": ERROR:  invalid: \"could not execute query: \"" + quoted + twice, true, one, true, true},
		{"an end that is only quoted", refusal + ignored + "and no more\n", true, one, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stops := 0
			r := &restoreErrors{older: tc.older, stop: func() { stops++ }}
			// A byte at a time, because a message can arrive in any pieces.
			for i := range len(tc.text) {
				n, err := r.Write([]byte{tc.text[i]})
				require.NoError(t, err)
				require.Equal(t, 1, n)
			}
			require.Equal(t, tc.fails, r.result(tc.err) != nil)
			require.Equal(t, tc.stops, stops == 1, "stopped %d times", stops)
			if tc.older {
				require.NotContains(t, r.String(), "parameter \"transaction_timeout\"")
			}
		})
	}
	r := &restoreErrors{older: true, stop: func() {}}
	_, _ = r.Write([]byte(refusal + exists))
	require.Equal(t, `pg_restore: error: could not execute query: ERROR:  relation "b" already exists`, scrub(r.String()))
}

// An error early in a large restore must not be told hours later.
func TestRestoreCommand_IsEndedAtTheFirstRealError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binaries are shell scripts")
	}
	ctx, _, target := noDatabase(t)
	said := filepath.Join(t.TempDir(), "said")
	require.NoError(t, os.WriteFile(said, []byte(refusal+exists), 0o600))
	bin := fakeTools(t, "", "#!/bin/sh\n[ \"$1\" = --version ] && exit 0\ncat "+said+" >&2\nexec sleep 25\n")
	cmd := restoreCommand(ctx, filepath.Join(bin, "pg_restore"), target)
	written, ok := cmd.Stderr.(*restoreErrors)
	require.True(t, ok)
	written.older = true
	began := time.Now()
	text, err := restoreResult(cmd, cmd.Run())
	require.Error(t, err)
	require.Less(t, time.Since(began), 20*time.Second)
	require.Contains(t, text, `relation "b" already exists`)
}
