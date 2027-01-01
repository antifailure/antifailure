package insights

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/livekey"
)

type SkipReason string

const (
	OlderDrizzle   SkipReason = "its journal time is older than the last migration Drizzle applied"
	UncheckedFile  SkipReason = "there is no record of this file in the check"
	AlreadyApplied SkipReason = "the database already recorded this migration"
)

type SkippedMigration struct {
	Path   string     `json:"path"`
	Reason SkipReason `json:"reason"`
}

func (m SkippedMigration) String() string {
	return fmt.Sprintf("Migration %q was not checked because %s.", m.Path, m.Reason)
}

var plainPath = regexp.MustCompile(`^[A-Za-z0-9_./ +-]{1,200}$`)

// shownPath hides a name that can hold a password or a key. The list goes into
// the terminal, the JSON and the pull request.
func shownPath(p string) string {
	const hidden = "(name hidden)"
	plain := func(s string) bool { return plainPath.MatchString(s) && len(livekey.Scan(s, "the path")) == 0 }
	switch dir := path.Dir(p); {
	case plain(p):
		return p
	case dir != "." && plain(dir):
		return dir + "/" + hidden
	}
	return hidden
}

// Missed compares the change with the files actually run. A repeatable
// that Flyway has already applied is never an illegal edit.
func (s MigrationSet) Missed(changed []string, r *Rehearsal) []SkippedMigration {
	missed := s.missed(changed, r, r != nil && !s.runsUndo(r.applied))
	for i := range missed {
		missed[i].Path = shownPath(missed[i].Path)
	}
	return missed
}

// NotRun are the migration files of this change that are not among those that ran, with
// the names that may be shown. applied is the history of that copy. A file that only undoes a
// migration is not one of them where it is left out: see UndoDoubt and UndoBrought.
func (s MigrationSet) NotRun(changed []string, ran []Migration, applied map[string]bool) (out []string) {
	for _, f := range s.missed(changed, nil, !s.runsUndo(applied)) {
		if !slices.ContainsFunc(ran, func(m Migration) bool { return m.Path == f.Path }) {
			out = append(out, shownPath(f.Path))
		}
	}
	return out
}

func (s MigrationSet) missed(changed []string, r *Rehearsal, leavesOut bool) []SkippedMigration {
	// An external command can read any SQL file, without telling us which.
	if r != nil && (r.Applier != "" && r.Applier != "sql" || r.Recorded != nil && !r.Unmoved) {
		return nil
	}
	reasons := s.fileReasons(r)
	// The numbered files in a directory with any other name are migrations when there is a
	// history of them.
	history := r != nil && hasHistory(r.applied)
	var missed []SkippedMigration
	for _, p := range changed {
		why, known := reasons[p]
		mine := s.migrationPath(p) || history && path.Dir(p) == s.Dir && path.Ext(p) == ".sql" && leadingDigits(path.Base(p)) != ""
		if !mine || s.shipped[p] || !known && leavesOut && s.undoes(p) {
			continue
		}
		if !known {
			why = UncheckedFile
		}
		if why != "" {
			missed = append(missed, SkippedMigration{p, why})
		}
	}
	return missed
}

func (s MigrationSet) fileReasons(r *Rehearsal) map[string]SkipReason {
	if r == nil {
		return nil
	}
	reasons := map[string]SkipReason{}
	for _, m := range s.Migrations {
		if s.Tool == ToolFlyway && strings.HasPrefix(m.Name, "R__") {
			reasons[m.Path] = ""
			continue
		}
		key := m.Name
		if s.Tool == ToolPrisma {
			reasons[m.Path] = ""
		}
		if s.Tool == ToolDrizzle {
			key = strconv.FormatInt(m.When, 10)
		}
		if digest, ok := r.digests[key]; ok {
			sum := sha256.Sum256([]byte(m.SQL))
			stored, err := hex.DecodeString(digest)
			if err != nil || len(stored) != sha256.Size {
				continue
			}
			if bytes.Equal(stored, sum[:]) {
				reasons[m.Path] = ""
			} else {
				reasons[m.Path] = AlreadyApplied
			}
		} else if s.Tool == ToolDrizzle && r.digests != nil {
			reasons[m.Path] = OlderDrizzle
		}
	}
	ran := map[string]bool{}
	for _, st := range r.Statements {
		ran[st.Migration] = true
	}
	for i, m := range r.Pending {
		if i < r.completed || ran[m.Name] {
			reasons[m.Path] = ""
			continue
		}
		reasons[m.Path] = UncheckedFile
	}
	return reasons
}
