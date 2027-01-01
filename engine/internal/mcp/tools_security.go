package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/dbsecurity"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
)

// VerdictNotChecked is the answer when nothing looked. It is not stored on a
// run. It exists so that a missing check can never be read as a pass.
const VerdictNotChecked Verdict = "NOT CHECKED"

// securityFamilies are the kinds of security check that exist. A kind that a run
// does not name did not look, and the answer says so.
var securityFamilies = []string{
	"authz", "injection", "ssrf", "side_effect", "canary_leak", "db_security", "supply_chain",
}

// securityRecord says which security checks a run did, and on which code. Only
// the tool that ran them may write it. A finding does not prove that a family
// looked everywhere, and no finding does not prove that it looked at all.
type securityRecord struct {
	Commit string `json:"commit"`
	// Edited says the files differed from the commit when the run began or ended,
	// that the commit changed in between, or that the run read a file the commit
	// does not have.
	Edited bool `json:"edited,omitempty"`
	// Differ are up to maxFilesNamed checked names of files that differ, and
	// DifferTotal counts them all.
	Differ      []string `json:"differ,omitempty"`
	DifferTotal int      `json:"differ_total,omitempty"`
	// OldSettings says antifailure.yaml changed after the server read it.
	OldSettings bool `json:"old_settings,omitempty"`
	// Migrations is how many pending migrations were read, and Folders are where.
	Migrations   int         `json:"migrations,omitempty"`
	Folders      []string    `json:"folders,omitempty"`
	Looked       []string    `json:"looked"`
	CouldNotLook []familyGap `json:"could_not_look,omitempty"`
	// Totals counts every finding of each family. A stored run keeps only its
	// worst findings, so counting those would miss some.
	Totals map[string]securityTotals `json:"totals,omitempty"`
	// TurnedOff counts the findings that antifailure.yaml sets to ignore, by
	// rule. The change under test can edit that file, so the answer says so.
	TurnedOff map[string]int `json:"turned_off,omitempty"`
}

type familyGap struct {
	Family string `json:"family"`
	// Why is one of the gap constants.
	Why string `json:"why"`
}

type securityTotals struct {
	Fail int `json:"fail"`
	Warn int `json:"warn"`
}

const (
	gapNotRead     = "not_read"
	gapNoMigration = "no_migration"
)

// gapSays is the sentence for each reason. A reason that is not here gets
// gapUnknown, so nothing a run wrote is repeated.
var gapSays = map[string]string{
	gapNotRead:     "It could not read what it checks.",
	gapNoMigration: "There was no pending migration to read.",
}

const gapUnknown = "It did not look."

// routePlacePattern is a route: a method, when there is one, and a path with no
// spaces.
var routePlacePattern = regexp.MustCompile(
	`^(?:(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) )?/[A-Za-z0-9_./:{}\[\]-]{0,120}$`)

// securityTitle is what a rule found, in our own words.
func securityTitle(rule, family string) string {
	if spec, known := dbsecurity.KeySpecFor(report.PolicyKey(rule)); known {
		return spec.Title
	}
	return "A " + family + " security check found a problem here."
}

func newSecurityRecord(at codeState, looked []string, gaps []familyGap, findings []report.Finding) *securityRecord {
	out := &securityRecord{
		Commit: at.Commit, Edited: at.Edited, Looked: looked, CouldNotLook: gaps,
		Totals: map[string]securityTotals{}, TurnedOff: map[string]int{},
	}
	if at.Commit != "" {
		out.Differ, out.DifferTotal = checkedFiles(at.Files)
	}
	for _, f := range findings {
		family := security.FamilyOf(f.Rule)
		if family == "" {
			continue
		}
		total := out.Totals[family]
		switch f.Level {
		case report.LevelFail:
			total.Fail++
		case report.LevelWarn:
			total.Warn++
		default:
			out.TurnedOff[f.Rule]++
			continue
		}
		out.Totals[family] = total
	}
	return out
}

// newReadSecurityFindingsTool builds read_security_findings.
//
// It answers only from a run that did security checks on the commit that is
// checked out. It used to read the newest run of any kind. When that was the
// removal of the environment it answered PASS, about a change with a real fault.
func newReadSecurityFindingsTool(p *Project, store *Store) *Tool {
	return &Tool{
		Name:     "read_security_findings",
		Title:    "Read the security findings of a run",
		ReadOnly: true,
		Description: "Read what the security checks found for the commit that is checked out, " +
			"grouped by family. It names the run, the commit, the time, the families that " +
			"looked and the ones that did not. NOT CHECKED means no run looked, so it is not " +
			"a pass. INCONCLUSIVE means only part was checked. Do not call a change safe on " +
			"either. You can filter by family, level and location. It NEVER returns the " +
			"request body, the response or the database row. It starts no new run and " +
			"changes nothing.",
		Input: &Schema{
			Type:     "object",
			Required: []string{"project_id"},
			Properties: map[string]*Schema{
				"project_id": projectIDSchema(),
				"run_id": {
					Type: "string", MaxLength: 64, MinLength: 8, Pattern: `run_[0-9a-f]{32}`,
					Description: "Optional. The run to read. Leave it out for the newest run that did " +
						"security checks on this commit. A run from another project or client is " +
						"reported as not found.",
				},
				"family": {
					Type: "string", MaxLength: 40,
					Enum: []string{
						"authz", "injection", "ssrf", "side_effect", "canary_leak",
						"db_security", "headers", "supply_chain", "secret_exposure", "cloud_setup",
					},
					Description: "Optional. Only findings from this family. The family is the middle part " +
						"of a rule: security.authz.idor is in the authz family.",
				},
				"level": {
					Type: "string", MaxLength: 8, Enum: []string{"fail", "warn"},
					Description: "Optional. Only findings at this level, fail or warn. Findings set to " +
						"ignore are never returned.",
				},
				"target_ref": {
					Type: "string", MaxLength: 400,
					Description: "Optional. Only findings at this location, such as a route, a table or a " +
						"header name. It is matched against the finding's where field.",
				},
				"cursor": {
					Type: "string", MaxLength: 256,
					Description: "Optional. The cursor from the last response, to get the next page of " +
						"findings.",
				},
			},
		},
		Handler: func(ctx context.Context, call *Call, args map[string]any) (any, *Fault) {
			if fault := p.checkAssertion(args); fault != nil {
				return nil, fault
			}
			id, _ := args["run_id"].(string)
			var ask securityQuestion
			ask.family, _ = args["family"].(string)
			ask.level, _ = args["level"].(string)
			ask.targetRef, _ = args["target_ref"].(string)
			ask.cursor, _ = args["cursor"].(string)

			at := checkedOut(ctx, p.Root)
			run, record, other, no, fault := securityRunFor(ctx, store, call.Caller, p.ID, id, at)
			if fault != nil {
				return nil, fault
			}
			if no != nil {
				return no, nil
			}
			return securityProjection(run, record, other, at, ask)
		},
	}
}

type securityQuestion struct{ family, level, targetRef, cursor string }

// notCheckedAnswer is the whole answer when nothing looked. It has no list of
// findings and no totals, because an empty list reads as a clean one.
type notCheckedAnswer struct {
	Kind    string  `json:"kind"`
	Verdict Verdict `json:"verdict"`
	Summary string  `json:"summary"`
	Next    string  `json:"next"`
	// Commit is the one that is checked out.
	Commit string `json:"checked_out_commit,omitempty"`
	// Other is a run that is not about this commit, or did no security check.
	Other *securityRunDoc `json:"other_run,omitempty"`
}

type securityRunDoc struct {
	RunID    string `json:"run_id"`
	Commit   string `json:"commit,omitempty"`
	Finished string `json:"finished_at"`
}

func describeSecurityRun(run Run, record *securityRecord) *securityRunDoc {
	doc := &securityRunDoc{RunID: run.ID, Finished: run.UpdatedAt.UTC().Format(time.RFC3339)}
	if record != nil && fullCommitPattern.MatchString(record.Commit) {
		doc.Commit = record.Commit
	}
	return doc
}

func notChecked(at codeState, because string, other *securityRunDoc) *notCheckedAnswer {
	return &notCheckedAnswer{
		Kind: "security_findings", Verdict: VerdictNotChecked, Commit: at.Commit, Other: other,
		Summary: "NOT CHECKED. " + because + " This is not a pass, and it says nothing about " +
			"whether the change is safe.",
		Next: "Run 'af ci' in a terminal. It runs the security checks for this change. Read its " +
			"report there, because this tool cannot see it. For a migration only, call " +
			"rehearse_migration_safety and then this tool again.",
	}
}

const (
	noCommit      = "Git could not say which commit is checked out."
	anotherCommit = "That run checked another commit."
)

// securityRunFor finds the run to answer from, or the reason there is none. other
// is the reason why the run may be about other code. Its findings are still shown,
// and it is never a pass.
func securityRunFor(
	ctx context.Context, store *Store, caller, project, id string, at codeState,
) (run Run, record *securityRecord, other string, no *notCheckedAnswer, fault *Fault) {
	if at.Commit == "" {
		other = noCommit
	}
	if id != "" {
		if run, fault = store.Get(ctx, caller, project, id); fault != nil {
			return Run{}, nil, "", nil, fault
		}
		record = recordOf(run)
		switch {
		case run.Status != StatusFinished:
			return Run{}, nil, "", notChecked(at, "That run did not finish.", describeSecurityRun(run, nil)), nil
		case record == nil:
			return Run{}, nil, "", notChecked(at, "That run did no security check.", describeSecurityRun(run, nil)), nil
		case at.Commit != "" && record.Commit != at.Commit:
			other = anotherCommit
		}
		return run, record, other, nil, nil
	}

	// With no commit this is the newest run about any code.
	var found bool
	run, found, fault = store.LatestSecurityRun(ctx, caller, project, at.Commit)
	if fault != nil {
		return Run{}, nil, "", nil, fault
	}
	if record := recordOf(run); found && record != nil {
		return run, record, other, nil, nil
	}
	if at.Commit == "" {
		return Run{}, nil, "", notChecked(at, noCommit, nil), nil
	}
	run, found, fault = store.LatestSecurityRun(ctx, caller, project, "")
	if fault != nil {
		return Run{}, nil, "", nil, fault
	}
	if found {
		return Run{}, nil, "", notChecked(at,
			"The last run that did security checks was about another commit.",
			describeSecurityRun(run, recordOf(run))), nil
	}
	return Run{}, nil, "", notChecked(at, "No run you started here did a security check.", nil), nil
}

// recordOf reads what a run says about its security checks. A result that will
// not decode has no record, so it can only lead to NOT CHECKED.
func recordOf(run Run) *securityRecord {
	var stored storedResult
	if len(run.Result) == 0 || json.Unmarshal(run.Result, &stored) != nil {
		return nil
	}
	return stored.Security
}

// securityFinding is one finding in the projection.
//
// target_ref repeats where, so a caller reads the value it filtered on. There is
// no field for a body, a row or a response, and none for the run's own text.
type securityFinding struct {
	Rule      string `json:"rule"`
	Family    string `json:"family"`
	Level     string `json:"level"`
	Title     string `json:"title"`
	Fix       string `json:"fix"`
	Where     string `json:"where,omitempty"`
	TargetRef string `json:"target_ref,omitempty"`
	Count     int    `json:"count,omitempty"`
}

// familyState is what one family did.
type familyState struct {
	Family string `json:"family"`
	Why    string `json:"why"`
}

// securityAnswer is the answer from a run that looked.
type securityAnswer struct {
	Kind    string          `json:"kind"`
	Verdict Verdict         `json:"verdict"`
	Summary string          `json:"summary"`
	Run     *securityRunDoc `json:"run"`
	// Looked are the families that checked this commit, and DidNotLook every
	// other one with the reason.
	Looked     []string      `json:"looked"`
	DidNotLook []familyState `json:"did_not_look"`
	// Edited says files differ from the commit now, or did while the run was going.
	Edited bool `json:"files_differ_from_commit"`
	// Differ are some of those files, and DifferTotal counts them.
	Differ      []string `json:"files_that_differ,omitempty"`
	DifferTotal int      `json:"files_that_differ_total,omitempty"`
	// OtherCode says that the run is about another commit, or that git could not
	// say which one is checked out. CheckedOut is the one that is.
	OtherCode  bool   `json:"about_other_code"`
	CheckedOut string `json:"checked_out_commit,omitempty"`
	// Read is what the run read, in one sentence.
	Read     string                    `json:"read,omitempty"`
	Totals   securityTotals            `json:"totals"`
	ByFamily map[string]securityTotals `json:"by_family"`
	// TurnedOff counts what was found and is set to ignore in antifailure.yaml.
	TurnedOff map[string]int    `json:"turned_off,omitempty"`
	Findings  []securityFinding `json:"findings"`
	Truncated bool              `json:"truncated"`
	Cursor    string            `json:"cursor,omitempty"`
	Note      string            `json:"boundary_note"`
}

// securityProjection answers from one run that did security checks.
func securityProjection(run Run, record *securityRecord, other string, at codeState, ask securityQuestion) (any, *Fault) {
	out := securityAnswer{
		Kind: "security_findings", Run: describeSecurityRun(run, record),
		Looked: []string{}, DidNotLook: []familyState{}, Edited: at.Edited || record.Edited,
		ByFamily: map[string]securityTotals{}, OtherCode: other != "", CheckedOut: at.Commit,
		Note: "A finding here is a rule, a level, a location and our own words. The text the " +
			"run wrote is left out, because the change can choose it. Request bodies, " +
			"responses and rows are never returned.",
	}
	if other == anotherCommit {
		// What differs now is about the other commit.
		out.Edited, out.Differ, out.DifferTotal = record.Edited, recordedFiles(record), record.DifferTotal
	} else {
		both := at
		both.Files = slices.Clone(at.Files)
		for _, file := range record.Differ {
			both.differs(file)
		}
		out.Differ, out.DifferTotal = checkedFiles(both.Files)
		out.DifferTotal = max(out.DifferTotal, record.DifferTotal)
	}
	if record.Migrations > 0 {
		out.Read = saysMigrationsRead(record.Migrations, record.Folders)
	}
	scope := securityFamilies
	if ask.family != "" {
		scope = []string{ask.family}
	}
	for _, family := range scope {
		if total := record.Totals[family]; total != (securityTotals{}) {
			out.ByFamily[family] = total
			out.Totals.Fail += total.Fail
			out.Totals.Warn += total.Warn
		}
		gap := slices.IndexFunc(record.CouldNotLook, func(g familyGap) bool { return g.Family == family })
		switch {
		case gap >= 0:
			says, known := gapSays[record.CouldNotLook[gap].Why]
			if !known {
				says = gapUnknown
			}
			out.DidNotLook = append(out.DidNotLook, familyState{family, says})
		case slices.Contains(record.Looked, family):
			out.Looked = append(out.Looked, family)
		default:
			out.DidNotLook = append(out.DidNotLook, familyState{family, "This run does not include it."})
		}
	}

	out.TurnedOff = turnedOff(record, scope)

	found := out.Totals.Fail + out.Totals.Warn
	switch {
	case other != "" && found == 0:
		return notChecked(at, other, out.Run), nil
	case out.Totals.Fail > 0:
		out.Verdict = VerdictFail
	case len(out.Looked) == 0 && found == 0 && len(out.TurnedOff) == 0:
		because := "No security check of this run could look."
		if ask.family != "" {
			because = "The " + ask.family + " checks did not look in this run."
		}
		return notChecked(at, because, out.Run), nil
	case len(out.DidNotLook) > 0 || out.Edited || out.OtherCode:
		out.Verdict = VerdictInconclusive
	default:
		out.Verdict = VerdictPass
	}

	kept := securityFindingsOf(run, scope, ask)
	offset := 0
	if ask.cursor != "" {
		var fault *Fault
		if offset, fault = decodeCursor(run.ID, ask.cursor); fault != nil {
			return nil, fault
		}
	}
	offset = min(offset, len(kept))
	end := min(offset+maxFindings, len(kept))
	out.Findings = append([]securityFinding{}, kept[offset:end]...)
	if end < len(kept) {
		out.Cursor = encodeCursor(run.ID, end)
	}
	// A stored run keeps only its worst findings, so some may be gone.
	lost := ask.level == "" && ask.targetRef == "" && len(kept) < found
	out.Truncated = out.Cursor != "" || lost
	out.Summary = securitySummary(out, record.OldSettings, lost, len(kept), ask)
	return out, nil
}

// turnedOff counts the findings that are set to ignore, by rule. A rule that is
// not one of ours is counted under its family, so no text is repeated.
func turnedOff(record *securityRecord, families []string) map[string]int {
	out := map[string]int{}
	for rule, n := range record.TurnedOff {
		family := security.FamilyOf(rule)
		if n <= 0 || !slices.Contains(families, family) {
			continue
		}
		if _, known := dbsecurity.KeySpecFor(report.PolicyKey(rule)); !known {
			rule = security.Prefix() + family
		}
		out[rule] += n
	}
	return out
}

// securityFindingsOf reads the findings of these families, worst first.
func securityFindingsOf(run Run, families []string, ask securityQuestion) []securityFinding {
	var stored storedResult
	if json.Unmarshal(run.Result, &stored) != nil {
		return nil
	}
	var kept []securityFinding
	for _, f := range stored.Findings.Items {
		family := security.FamilyOf(f.Rule)
		if !slices.Contains(families, family) ||
			// Ignored in the manifest, so it is not returned.
			f.Level != string(report.LevelFail) && f.Level != string(report.LevelWarn) ||
			ask.level != "" && f.Level != ask.level {
			continue
		}
		where := securityPlace(f.Rule, f.Where)
		if ask.targetRef != "" && where != ask.targetRef {
			continue
		}
		rule, safe := safeIdentifier(f.Rule)
		if !safe {
			rule = security.Prefix() + family
		}
		fix := "Change the code at this location, then run the check that found it again."
		if _, line, ok := strings.Cut(f.Fix, "\n"); ok && family == "cloud_setup" {
			fix = cloudFix(rule, line)
		}
		kept = append(kept, securityFinding{
			Rule: rule, Family: family, Level: f.Level, Title: securityTitle(f.Rule, family),
			Fix:   fix,
			Where: where, TargetRef: where, Count: f.Count,
		})
	}
	sort.SliceStable(kept, func(i, j int) bool { return levelRank(kept[i].Level) < levelRank(kept[j].Level) })
	return kept
}

// securityPlace repeats a location only when it looks like one: a method and a path, a
// file, or a name. A table has to pass as a name.
func securityPlace(rule, where string) string {
	if where == "" {
		return ""
	}
	if routePlacePattern.MatchString(where) && !namesATable(rule) {
		return where
	}
	place, _ := safeWhere(rule, where)
	return place
}

func commitName(commit string) string {
	if commit == "" {
		return "that git could not name"
	}
	return commit
}

// recordedFiles checks the names again, because a stored run is a file on disk.
func recordedFiles(record *securityRecord) []string {
	named, _ := checkedFiles(record.Differ)
	return named
}

// filesNamed lists the names there are and says how many are missing.
func filesNamed(named []string, total int) string {
	if len(named) == 0 {
		return ""
	}
	out := ": " + strings.Join(named, ", ")
	if more := total - len(named); more > 0 {
		out += fmt.Sprintf(" and %d more", more)
	}
	return out
}

func securitySummary(a securityAnswer, old, lost bool, matching int, ask securityQuestion) string {
	var b strings.Builder
	found := a.Totals.Fail + a.Totals.Warn
	off := 0
	for _, n := range a.TurnedOff {
		off += n
	}
	switch {
	case found == 0 && off == 0:
		fmt.Fprintf(&b, "The checks that looked (%s) found nothing.", strings.Join(a.Looked, ", "))
	case found == 0:
		b.WriteString("No finding is at level fail or warn.")
	default:
		fmt.Fprintf(&b, "%d %s: %d at level fail, %d at level warn.",
			found, plural(found, "security finding", "security findings"), a.Totals.Fail, a.Totals.Warn)
	}
	if off > 0 {
		fmt.Fprintf(&b, " %d %s turned off in antifailure.yaml: %s.", off,
			plural(off, "finding was", "findings were"), strings.Join(slices.Sorted(maps.Keys(a.TurnedOff)), ", "))
	}
	if ask.level != "" || ask.targetRef != "" {
		fmt.Fprintf(&b, " %d %s your filter.", matching, plural(matching, "matches", "match"))
	}
	if lost {
		b.WriteString(" The run kept only its worst findings, so some are not listed.")
	}
	if len(a.DidNotLook) > 0 {
		names := make([]string, 0, len(a.DidNotLook))
		for _, f := range a.DidNotLook {
			names = append(names, f.Family)
		}
		fmt.Fprintf(&b, " NOT CHECKED: %s.", strings.Join(names, ", "))
	}
	if a.Read != "" {
		b.WriteString(" " + a.Read)
	}
	switch {
	case a.OtherCode && a.CheckedOut == "":
		b.WriteString(" " + noCommit + " So this may be about other code.")
	case a.OtherCode:
		fmt.Fprintf(&b, " This is about commit %s. The code has changed since: %s is checked out now, and this "+
			"says nothing about it.", commitName(a.Run.Commit), a.CheckedOut)
	case old:
		b.WriteString(" " + oldSettings)
	case a.Edited:
		b.WriteString(" Files differ from the commit, or did while the run was going, so this may be about other code" +
			filesNamed(a.Differ, a.DifferTotal) + ". Commit or remove what 'git status' lists, then run the check again.")
	}
	if a.Verdict == VerdictInconclusive {
		b.WriteString(" This is not a pass.")
	}
	return b.String()
}
