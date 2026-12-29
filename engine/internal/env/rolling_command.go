package env

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

func foldDDL(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func (o *Orchestrator) visitorCoverage(ctx context.Context, r *insights.Rolling) {
	r.VisitorOnly = true
	if r.Verdict != insights.RollingPass {
		return
	}
	if len(r.Findings) > 0 {
		r.Verdict, r.Gap = insights.RollingBlocked, insights.GapSignIn
		r.Reason = insights.RollingVisitors + " The previous release logged a database error about this change."
		return
	}
	for _, change := range r.Changes {
		switch change.Kind {
		case insights.ChangeDropColumn, insights.ChangeRenameColumn, insights.ChangeDropTable,
			insights.ChangeRenameTable, insights.ChangeDropView:
		default:
			// A stricter rule only stops a write, and a visitor hardly writes anything.
			r.Verdict, r.Gap = insights.RollingBlocked, insights.GapSignIn
			r.Reason = insights.RollingVisitors + " We could not tell whether the previous release can still write to " +
				change.Object() + "."
			return
		}
		places, err := o.previousUses(ctx, r.Against, change)
		if err == nil && len(places) == 0 {
			continue
		}
		r.Verdict, r.Gap = insights.RollingBlocked, insights.GapSignIn
		r.Reason = insights.RollingVisitors + " "
		if err != nil {
			r.Reason += "We could not tell whether the previous release still uses " + change.Object() + "."
		} else {
			r.Reason += "The previous release still names " + change.Object() + " in " +
				strings.Join(places, ", ") + ". We could not tell whether it still works after sign-in."
		}
		return
	}
}

// Look for the old name in the old tree. For a column, require its table in
// the same file. A query can put SELECT and FROM on different lines.
func (o *Orchestrator) previousUses(ctx context.Context, ref string, gone insights.SchemaChange) ([]string, error) {
	name := gone.Table
	args := []string{"-n", "-i", "-I", "-z", "--full-name", "--no-color", "--no-column",
		"-w", "-F", "-o", "--all-match", "-e", name}
	if gone.Column != "" {
		name = gone.Column
		args = append(args, "-e", name)
	}
	found, err := o.gitGrep(ctx, append(args, ref, "--", ".")...)
	if err != nil {
		return nil, err
	}
	type use struct {
		place string
		rank  int
		times int
	}
	var uses []use
	last := ""
	for found != "" {
		file, rest, _ := strings.Cut(found, "\x00")
		number, rest, ok := strings.Cut(rest, "\x00")
		if n, err := strconv.Atoi(number); !ok || err != nil || n < 1 {
			return nil, errors.New("git did not give a source line")
		}
		line, tail, _ := strings.Cut(rest, "\n")
		found = tail
		if !strings.EqualFold(line, name) {
			continue
		}
		if file == last {
			uses[len(uses)-1].times++
			continue
		}
		last = file
		path := strings.TrimPrefix(file, ref+":")
		uses = append(uses, use{place: redact.Plain(path) + ":" + number, rank: useRank(path), times: 1})
	}
	// The code that reads the column comes first, and there the file that names it most.
	slices.SortStableFunc(uses, func(a, b use) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(b.times, a.times))
	})
	var places []string
	for _, one := range uses[:min(3, len(uses))] {
		places = append(places, one.place)
	}
	return places, nil
}

func useRank(path string) int {
	if strings.Contains(strings.ToLower(path), "migrat") {
		return 2
	}
	switch change.SurfaceOf(path, nil) {
	case change.SurfaceCode, change.SurfaceAuth:
		return 0
	}
	return 1
}

// markReplayed marks the statements that only ran because the copy started empty. A
// project's own command then replays all of its history, and production had that long ago.
// On a copy of production the same statement is still to come, so it is not marked.
func (o *Orchestrator) markReplayed(r *insights.Rehearsal, rc insights.RollingConfig, opts InsightsOptions) {
	if r == nil || r.Tool != insights.ToolCommand || r.Failed ||
		o.opts.Manifest.Database == nil || o.opts.Manifest.Database.SourceURLEnv != "" {
		return
	}
	if opts.Against != "" {
		rc.Against = opts.Against
	}
	ref := o.previousRef(rc.Against)
	if ref == "" {
		return
	}
	shipped, _ := o.shippedBefore(ref)
	if shipped == nil {
		return
	}
	for i := range r.Statements {
		st := &r.Statements[i]
		sent := st.CommandStatements()
		st.Replayed = len(sent) > 0 && !slices.ContainsFunc(sent, func(one insights.Statement) bool {
			return !shipped(one)
		})
	}
}

// commandChanges leaves out what the previous release already ran.
func (o *Orchestrator) commandChanges(ref string, stmts []insights.Statement) ([]insights.Statement, bool) {
	if ref == "" {
		return stmts, false
	}
	shipped, complete := o.shippedBefore(ref)
	if shipped == nil {
		return stmts, false
	}
	return slices.DeleteFunc(stmts, shipped), complete
}

// shippedBefore says of one statement whether the release at ref already had it, and whether
// all of that release's source was read. It is nil when there is no source to read.
func (o *Orchestrator) shippedBefore(ref string) (shipped func(insights.Statement) bool, complete bool) {
	before, complete, ok := o.ddlSource(ref)
	if !ok {
		return nil, false
	}
	now, nowComplete, ok := o.ddlSource("HEAD")
	both := complete && nowComplete && ok
	return func(st insights.Statement) bool {
		sql := foldDDL(st.SQL)
		old, new := timesWritten(before, sql, both), timesWritten(now, sql, both)
		if sqlParameter.MatchString(sql) {
			// Two of them leave us guessing which constant ran.
			return old == 1 && new == 1
		}
		// The way back of an old migration can hold the statement of a new one.
		return both && old > 0 && new <= old
	}, complete
}

// ddlSource is the text of every file of a commit that can hold a migration. Keep the
// file boundaries: two files cannot supply halves of one statement.
func (o *Orchestrator) ddlSource(ref string) (text string, complete, ok bool) {
	ctx := context.Background()
	list, err := o.gitGrep(ctx, "-l", "-i", "-I", "-z", "--full-name", "--no-color", "-w", "-E",
		"-e", "alter|drop|create|truncate|rename", ref, "--", ".")
	if err != nil || list == "" {
		return "", false, false
	}
	// Check sizes before asking git for any file contents.
	tree, err := o.askGit(ctx, "ls-tree", "-rlz", "--full-name", ref, "--", ".")
	if err != nil {
		return "", false, false
	}
	sizes := map[string]int{}
	for entry := range strings.SplitSeq(tree, "\x00") {
		meta, file, _ := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if len(fields) == 4 && fields[1] == "blob" && fields[0] != "120000" {
			if size, err := strconv.Atoi(fields[3]); err == nil {
				sizes[ref+":"+file] = size
			}
		}
	}

	// Read migrations before a large manual or a change log.
	var migrations, other []string
	for file := range strings.SplitSeq(strings.TrimSuffix(list, "\x00"), "\x00") {
		if strings.Contains(strings.ToLower(file), "migrat") {
			migrations = append(migrations, file)
		} else {
			other = append(other, file)
		}
	}
	left := 8 << 20
	complete = true
	var source strings.Builder
	for _, file := range append(migrations, other...) {
		size := sizes[file]
		if size <= 0 || size > left {
			complete = false
			continue
		}
		left -= size
		body, err := o.git("show", file)
		if err != nil || strings.ContainsRune(body, 0) {
			complete = false
			continue
		}
		source.WriteString(foldDDL(body))
		source.WriteByte(0)
	}
	return source.String(), complete, true
}

// A value is $1 where Postgres took it out, and the marker where we did, because the
// statement mentions a credential.
var sqlParameter = regexp.MustCompile(`\$[1-9][0-9]*|` + regexp.QuoteMeta(foldDDL("'"+redact.Marker+"'")))

var sqlConstant = regexp.MustCompile(`^(?:[bx]?'(?:''|[^'\x00])*'|e'(?:''|\\.|[^'\\\x00])*'|\$\$[^\x00]*?\$\$|` +
	`[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:e[+-]?[0-9]+)?|true|false|null)`)

// timesWritten counts a statement in the source. A parameter can stand for a value, never
// a name or an expression.
func timesWritten(source, sql string, complete bool) int {
	sql = strings.TrimSpace(strings.TrimSuffix(sql, ";"))
	if sql == "" || strings.HasSuffix(sql, "…") {
		return 0
	}
	parts := sqlParameter.Split(sql, -1)
	for _, part := range parts[:len(parts)-1] {
		if !complete || part == "" || strings.IndexByte(" (,+-*/=<>", part[len(part)-1]) < 0 ||
			strings.Count(part, "'")%2 != 0 || strings.Count(part, "\"")%2 != 0 {
			return 0
		}
	}

	matches := 0
	for {
		before, after, ok := strings.Cut(source, parts[0])
		if !ok {
			return matches
		}
		source = after
		if before != "" && sqlNameByte(before[len(before)-1]) {
			continue
		}
		if matchesRest(after, parts[1:]) {
			matches++
		}
	}
}

func sqlNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '$'
}

func matchesRest(text string, parts []string) bool {
	for _, part := range parts {
		value := sqlConstant.FindString(text)
		if value == "" {
			return false
		}
		var ok bool
		text, ok = strings.CutPrefix(text[len(value):], part)
		if !ok {
			return false
		}
	}
	// A longer name or one more action after a comma is a different statement.
	text = strings.TrimPrefix(text, " ")
	return text == "" || strings.IndexByte(";\x00`\"'", text[0]) >= 0
}
