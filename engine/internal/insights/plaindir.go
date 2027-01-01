package insights

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// golang-migrate, sqlx, goose, dbmate, sql-migrate and node-pg-migrate all keep SQL files in
// one directory, and next to each change they keep what undoes it: in a file of its own, or
// in a second part of the same file. None of them runs that on a deploy.

// UndoLeftOut is the note about that. The others open one about a deploy that may run more,
// and end in a file name, so the MCP server holds that half back.
const (
	UndoLeftOut  = "what undoes a migration was not run, because a deploy does not run it either"
	UndoMayRun   = "what undoes a migration was not run, and nothing here shows that your deploy leaves it out: "
	UndoRan      = "a migration ran together with the part that undoes it: "
	AboveLeftOut = "SQL above the first line such as -- migrate:up was not run: "
)

// partLines are the comments above the parts of a file, for each tool. byNumber says that it
// sorts its files by number, and once that it looks for the first line of each kind only.
var partLines = []partLine{
	{"dbmate", regexp.MustCompile(`(?m)^--[ \t]*migrate:(up|down)(?:[ \t\r].*)?$`), false, false},
	{"goose", regexp.MustCompile(`(?mi)^--[ \t-]*\+goose[ \t-]*(up|down)[ \t\r-]*$`), true, false},
	{"sql-migrate", regexp.MustCompile(`(?m)^-- \+migrate[ \t]+(Up|Down)(?:[ \t\r].*)?$`), true, false},
	{"node-pg-migrate", regexp.MustCompile(`(?mi)^[ \t]*--[\s-]*(up|down)\s+migration`), true, true},
}

type partLine struct {
	tool           string
	line           *regexp.Regexp
	byNumber, once bool
}

// proofs are all the cases in which one of the tools is known to leave out what undoes a
// migration: its history has these very columns, every numbered file has the lines of this
// tool or none has any, and the files have this form. The real tools were run on every
// combination. Whatever is not here runs whole, or the report names it: sqlx, for example,
// sends a file with dbmate's lines from top to bottom, and so does golang-migrate.
var proofs = []proof{
	{golangMigrate, "", inPairs},
	{"checksum bytea, description text, execution_time bigint, installed_on timestamp with time zone, success boolean, version bigint", "", inPairs}, // sqlx
	{"version character varying", "dbmate", notInPairs},
	{golangMigrate, "dbmate", noneIsUp}, // dbmate can go on with that table, and golang-migrate only takes an .up.sql
	{"id integer, is_applied boolean, tstamp timestamp without time zone, version_id bigint", "goose", notInPairs},
	{"applied_at timestamp with time zone, id text", "sql-migrate", notInPairs},
	{nodePgMigrate, "node-pg-migrate", notInPairs},
}

// golangMigrate and nodePgMigrate are the columns of their histories. How node-pg-migrate is
// started decides whether it takes a .down.sql for a migration, so for that it is no proof.
const (
	golangMigrate = "dirty boolean, version bigint"
	nodePgMigrate = "id integer, name character varying, run_on timestamp without time zone"
)

type proof struct {
	columns, lines string
	form           int
}

// The forms of the files. In pairs, an .up.sql has a .down.sql next to it.
const (
	inPairs = iota
	notInPairs
	noneIsUp
)

// proves reports whether this history shows that what undoes these files is left out.
func (s MigrationSet) proves(l keptTable, entries map[string]bool) bool {
	lines := ""
	if s.parts != nil {
		lines = s.parts.tool
	}
	if lines == "dbmate" {
		for v := range entries { // it only writes numbers down
			if v == "" || leadingDigits(v) != v {
				return false
			}
		}
	}
	return slices.ContainsFunc(proofs, func(p proof) bool {
		form := p.form == inPairs || !s.paired && (p.form == notInPairs || !s.upNames)
		return p.columns == l.columns && p.lines == lines && form
	})
}

// judge adds to the entries of a history what it is, and the numbers of the files it holds.
func (s MigrationSet) judge(l keptTable, applied map[string]bool) {
	proven := s.proves(l, applied)
	if l.numbers {
		// golang-migrate keeps only the newest one.
		s.recordedNumbers(applied, l.columns == golangMigrate && (s.parts == nil || !proven))
	}
	if _, name := splitQualified(l.table); proven || l.columns == golangMigrate || slices.Contains(toolTables, name) {
		applied[keptByTool] = true
	} else if !s.startedEmpty {
		applied[keptByScript] = true
	}
	applied[keptProven] = proven && !s.startedEmpty
	applied[keptByLoader] = l.columns == nodePgMigrate && !s.startedEmpty
}

// ownFirst begins with the history that proves something, if there is one.
func (s MigrationSet) ownFirst(found []keptTable) []keptTable {
	if i := slices.IndexFunc(found, func(l keptTable) bool { return s.proves(l, nil) }); i > 0 {
		return found[i:]
	}
	return found
}

// holdsName is true for a row with the name of a file in it, or with its number and its title
// in two columns. The number in a column called id is that of any other table. A column can
// have every name, so the two of this query are ones that nobody would take.
const holdsName = `strpos(af_kept_row::text, af_file_name) > 0 OR af_file_name ~ '^[0-9]+_'
  AND EXISTS (SELECT FROM jsonb_each_text(to_jsonb(af_kept_row)) af_value WHERE af_value.value = regexp_replace(af_file_name, '^[0-9]+_', ''))
  AND EXISTS (SELECT FROM jsonb_each_text(to_jsonb(af_kept_row)) af_value WHERE af_value.key <> 'id'
    AND af_value.value IN (substring(af_file_name, '^[0-9]+'), substring(af_file_name, '^0*([0-9]+)_')))`

// keptElsewhere reports whether there is a second history, so the first can be a leftover:
// one of the other known tables, unless it holds names and none of these files, or any small
// table with the name of such a file in it, as part of a path too, or cut into 1 and users.
func (s MigrationSet) keptElsewhere(ctx context.Context, conn *pgx.Conn, own keptTable, found []keptTable) bool {
	if s.parts == nil && len(s.undoing) == 0 {
		return false
	}
	if slices.ContainsFunc(found, func(l keptTable) bool { return l.table != own.table && l.identifies }) {
		return true
	}
	var names []string
	for _, m := range slices.Concat(s.Migrations, s.undoing) {
		name := strings.TrimSuffix(strings.TrimSuffix(stem(m.Name), ".up"), ".down")
		if digits := leadingDigits(name); digits == name {
			name = m.Name
		}
		if leadingDigits(name) != "" {
			names = append(names, name)
		}
	}
	// A script has written the oldest or the newest ones down.
	if len(names) > 20 {
		names = slices.Concat(names[:10], names[len(names)-10:])
	}
	rows, err := conn.Query(ctx, `
SELECT quote_ident(n.nspname) || '.' || quote_ident(c.relname)
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind = 'r' AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_%'
  AND c.oid IS DISTINCT FROM to_regclass($1) AND pg_table_size(c.oid) < 1 << 20`, quoteQualified(own.table))
	if err != nil {
		return true
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return true
	}
	for _, t := range tables {
		var there bool
		err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT FROM "+t+" af_kept_row, unnest($1::text[]) af_file_name WHERE "+holdsName+")", names).Scan(&there)
		// A table that may not be read is none that the project's runner would keep here.
		if e := (*pgconn.PgError)(nil); errors.As(err, &e) && e.Code == "42501" {
			continue
		}
		if err != nil || there {
			return true
		}
	}
	return false
}

var (
	flywayUndo = regexp.MustCompile(`^U[0-9]`)
	// twoFiles is what golang-migrate and sqlx call the two files of a migration.
	twoFiles = regexp.MustCompile(`^[0-9]+_.*\.(up|down)\.sql$`)
)

// Entries of a history that say what it is. No file has such a name. One of the first two is
// in each of them, for the order of the files: a table with the name or the columns of a tool
// goes by number, any other by name.
const (
	keptByTool   = "/tool"
	keptByScript = "/script"
	keptProven   = "/proven" // see proofs
	keptTwice    = "/twice"  // there is another one
	keptByLoader = "/loader" // node-pg-migrate, whose start decides about a .down.sql
)

func hasHistory(applied map[string]bool) bool { return applied[keptByTool] || applied[keptByScript] }

// plain makes sqlFilesIn's answer the one for a directory that no other tool claims.
func (s MigrationSet) plain() MigrationSet {
	s.Tool = ToolSQLDir
	ups := map[string]bool{}
	for _, m := range s.Migrations {
		if strings.HasSuffix(m.Name, ".up.sql") {
			s.upNames, ups[bothWays(m.Name)] = true, true
		}
	}
	s.paired = slices.ContainsFunc(s.Migrations, func(m Migration) bool { return strings.HasSuffix(m.Name, ".down.sql") && ups[bothWays(m.Name)] })
	if !s.readParts() { // goose takes a file called 00001_users.up.sql as well, so the lines come first
		s.ups = map[string]string{}
		for _, m := range s.Migrations {
			if strings.HasSuffix(m.Name, ".up.sql") {
				s.ups[bothWays(m.Name)] = m.Name
			}
			s.mixed = s.mixed || number(m.Name) != "" && !twoFiles.MatchString(m.Name)
		}
		s.byNumber = len(s.ups) > 0 && !s.mixed
		s.leaveOutUndo()
	}
	s.sort()
	return s
}

// readParts finds the tool whose lines are in these files, and leaves only the way forward.
//
// Most projects without such a tool send whole files, and there the same line is a comment
// that must not hide anything. Two things tell them apart. dbmate, goose and sql-migrate
// refuse a file without their line, and node-pg-migrate writes it into each new one. And
// nobody keeps SQL in a part for the way back when it would run right after the change.
func (s *MigrationSet) readParts() bool {
	numbered := slices.ContainsFunc(s.Migrations, func(m Migration) bool { return leadingDigits(m.Name) != "" })
tools:
	for _, tool := range partLines {
		read := slices.Clone(s.Migrations)
		for i := range read {
			if !read[i].cut(tool) && (!numbered || leadingDigits(read[i].Name) != "") {
				continue tools
			}
		}
		if slices.ContainsFunc(read, func(m Migration) bool { return m.undo }) {
			s.Migrations, s.parts, s.byNumber = read, &tool, tool.byNumber
			return true
		}
	}
	for i, m := range s.Migrations {
		s.Migrations[i].undo = slices.ContainsFunc(partLines, func(tool partLine) bool {
			parts := m
			return parts.cut(tool) && parts.undo
		})
	}
	return false
}

// sort puts the migrations in the order the tool applies them.
func (s *MigrationSet) sort() {
	switch {
	case s.Tool == ToolFlyway:
		sortByVersion(s.Migrations)
	case s.byNumber:
		slices.SortFunc(s.Migrations, compareNumbers)
	default:
		sortMigrations(s.Migrations)
	}
}

// compareNumbers puts 10_items after 9_users, and a file without a number last.
func compareNumbers(a, b Migration) int {
	x, y := number(a.Name), number(b.Name)
	order := cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(x, y))
	if x == "" || y == "" {
		order = cmp.Compare(len(y), len(x))
	}
	return cmp.Or(order, cmp.Compare(a.Name, b.Name))
}

// number is what a file name starts with, without zeros in front.
func number(name string) string {
	digits := leadingDigits(name)
	if short := strings.TrimLeft(digits, "0"); short != "" || digits == "" {
		return short
	}
	return "0"
}

func (s *MigrationSet) leaveOutUndo() {
	s.Migrations = slices.DeleteFunc(s.Migrations, func(m Migration) bool {
		undoes := s.undoes(m.Name)
		if undoes {
			s.undoing = append(s.undoing, m)
		}
		return undoes
	})
}

// whole gives the files as the project's runner sends them. With a history that does not prove
// the tool whose lines are in the files, these lines are comments, and it sends all of a file.
func (s MigrationSet) whole(applied map[string]bool) []Migration {
	if s.parts == nil || !hasHistory(applied) || applied[keptProven] {
		return s.Migrations
	}
	all := slices.Clone(s.Migrations)
	for i := range all {
		all[i].forward, all[i].above = "", false
	}
	return all
}

// files are the ones the project's runner looks at, in its order. The history says whose they
// are. Without one a tool's lines in them do, and then what they are called.
func (s MigrationSet) files(applied map[string]bool) []Migration {
	if !hasHistory(applied) || s.parts != nil && applied[keptProven] {
		return s.Migrations
	}
	s.Migrations = slices.Clone(s.whole(applied))
	if s.runsUndo(applied) {
		s.Migrations = append(s.Migrations, s.undoing...)
	}
	s.byNumber = applied[keptByTool] && !s.Declared
	s.sort()
	return s.Migrations
}

// runsUndo reports whether a .down.sql is a file like any other to the project's runner. It
// is, unless a tool is proven or the runner has passed over one: the base has both files of a
// migration, and the history only holds the one for the way forward.
func (s MigrationSet) runsUndo(applied map[string]bool) bool {
	if !hasHistory(applied) || applied[keptProven] {
		return false
	}
	if slices.ContainsFunc(s.undoing, func(m Migration) bool { return nameRecorded(m, applied) }) {
		return true
	}
	return s.base != nil && !applied[keptByLoader] && !s.passedOver(applied, recordedUnderAnotherName)
}

func (s MigrationSet) passedOver(applied map[string]bool, recorded func(Migration, map[string]bool) bool) bool {
	return s.base != nil && slices.ContainsFunc(s.undoing, func(m Migration) bool {
		_, old := s.base.SQL[path.Clean(m.Path)]
		return old && recorded(Migration{Name: s.ups[bothWays(m.Name)]}, applied)
	})
}

// upRecorded reports whether the way forward of the migration that this file undoes has run.
func (s MigrationSet) upRecorded(m Migration, applied map[string]bool) bool {
	return recordedUnderAnotherName(Migration{Name: s.ups[bothWays(m.Name)]}, applied)
}

// mayRun are the files that undo a migration, are left out, and nothing proves that a deploy
// does that too. With a history that takes proofs, or the names in it. Numbers do not say
// which of the two files has run. Without one it takes a directory that looks like a tool's:
// none of its files is one that golang-migrate and sqlx pass over, the project had such files
// before or brings them with their migrations, and the database was empty. A file with only a
// comment does nothing.
//
// A script that seems to have passed over a file is no proof for one that the change brings.
// The file can have been merged for an old migration and not deployed yet, and then the next
// deploy runs both.
func (s MigrationSet) mayRun(applied map[string]bool) []Migration {
	may := slices.DeleteFunc(slices.Clone(s.undoing), func(m Migration) bool { return len(m.Statements()) == 0 })
	if hasHistory(applied) || s.mixed || s.unkept(applied) {
		if !applied[keptTwice] && applied[keptProven] {
			return nil
		}
		passed := !applied[keptTwice] && hasHistory(applied) && s.passedOver(applied, nameRecorded)
		return slices.DeleteFunc(may, func(m Migration) bool {
			return s.base != nil && s.base.has(m) && (passed || !hasHistory(applied) || s.upRecorded(m, applied))
		})
	}
	if s.base == nil {
		return nil
	}
	had := map[string]bool{}
	for p := range s.base.SQL {
		if s.undoes(p) {
			return nil
		}
		had[bothWays(path.Base(p))] = true
	}
	return slices.DeleteFunc(may, func(m Migration) bool { return !had[bothWays(m.Name)] })
}

// unkept reports whether the database has no history although it was not empty. Each of these
// tools would have left one there, so whatever built it is none of them.
func (s MigrationSet) unkept(applied map[string]bool) bool { return applied == nil && !s.startedEmpty }

// bothWays is what the two files of one migration have in common: the number in front, or
// the name where these tools would not take the file. 2026-01-05_users.up.sql is no 2026.
func bothWays(name string) string {
	if twoFiles.MatchString(name) {
		return number(name)
	}
	return strings.TrimSuffix(strings.TrimSuffix(name, ".up.sql"), ".down.sql")
}

// undoes reports whether a file is only there to undo another one.
func (s MigrationSet) undoes(p string) bool {
	if s.Tool == ToolFlyway {
		return flywayUndo.MatchString(path.Base(p))
	}
	return strings.HasSuffix(p, ".down.sql") && s.ups[bothWays(path.Base(p))] != ""
}

// undoNote is UndoLeftOut when that is true of one of these migrations, or of a file that the
// change brings. Where a deploy may run more or less than the rehearsal did, it says that.
func (s MigrationSet) undoNote(pending []Migration, applied map[string]bool) string {
	left := false
	var parts []Migration
	for _, m := range pending {
		switch {
		case m.undo && m.forward == "" && s.parts != nil:
			return UndoRan + m.Name + ", because the history of migrations does not show that a tool reads its lines such as -- migrate:up"
		case m.undo && m.forward == "":
			return UndoRan + m.Name + ", because not every numbered file in " + s.Dir + " has a line such as -- migrate:up"
		case m.above:
			return AboveLeftOut + m.Name
		}
		if m.undo {
			left, parts = true, append(parts, m)
		}
	}
	if left && (applied[keptTwice] || !applied[keptProven] && (s.unkept(applied) || s.upNames)) {
		return mayRunNote(parts)
	}
	if len(s.undoing) > 0 && !s.runsUndo(applied) {
		if may := s.mayRun(applied); len(may) > 0 {
			return mayRunNote(may)
		}
		// Its number is written down, so it does not run now. That is no proof for the next one.
		if hasHistory(applied) && !applied[keptProven] && !s.passedOver(applied, nameRecorded) {
			return ""
		}
		left = left || len(pending) > 0 || s.base != nil && slices.ContainsFunc(s.undoing, func(m Migration) bool { return !s.base.has(m) })
	}
	if left {
		return UndoLeftOut
	}
	return ""
}

// OnBase gives the set what the base branch has, for a copy on which nothing was rehearsed.
func (s MigrationSet) OnBase(b *Base) MigrationSet {
	if b != nil && b.Unreadable == "" {
		s.base = b
	}
	return s
}

// UndoDoubt says that a deploy may run more or less than these pending migrations, or nothing.
func (s MigrationSet) UndoDoubt(pending []Migration, applied map[string]bool) string {
	if note := s.undoNote(pending, applied); note != UndoLeftOut {
		return note
	}
	return ""
}

// UndoBrought names the files of this change that undo a migration and hold SQL. Without the
// database nobody knows whether a deploy leaves them out. Flyway always does.
func (s MigrationSet) UndoBrought(changed []string) string {
	brought := slices.DeleteFunc(slices.Clone(s.undoing), func(m Migration) bool {
		return !slices.Contains(changed, m.Path) || len(m.Statements()) == 0
	})
	if s.Tool != ToolSQLDir || len(brought) == 0 {
		return ""
	}
	return mayRunNote(brought)
}

func mayRunNote(files []Migration) string {
	others := ""
	if len(files) > 1 {
		others = fmt.Sprintf(" and %d more", len(files)-1)
	}
	return UndoMayRun + files[len(files)-1].Name + others
}

// Statements are what the tool sends when it applies this migration.
func (m Migration) Statements() []Statement { return Split(m.Name, m.body()) }

func (m Migration) body() string { return cmp.Or(m.forward, m.SQL) }

// cut leaves only the parts of a file below an "up" line, and says whether there is one. The
// rest becomes blank, so every line keeps its number.
func (m *Migration) cut(tool partLine) bool {
	lines := tool.line.FindAllStringSubmatchIndex(m.SQL, -1)
	up := func(at []int) bool { return strings.EqualFold(m.SQL[at[2]:at[3]], "up") }
	if seen := map[bool]bool{}; tool.once {
		lines = slices.DeleteFunc(lines, func(at []int) bool {
			again := seen[up(at)]
			seen[up(at)] = true
			return again
		})
	}
	if !slices.ContainsFunc(lines, up) {
		return false
	}
	out, from, runs := []byte(m.SQL), 0, false
	for n, at := range append(lines, []int{len(out)}) {
		if !runs {
			sends := len(Split("", m.SQL[from:at[0]])) > 0
			if sends {
				m.above, m.undo = m.above || n == 0, m.undo || n > 0
			}
			// A note above the first line stays. It can say that records are removed on purpose.
			for i := from; i < at[0] && (sends || n > 0); i++ {
				if out[i] != '\n' {
					out[i] = ' '
				}
			}
			if n > 0 {
				out[from] = ';' // the statement above can lack one
			}
		}
		if from = at[0]; from < len(out) {
			runs = up(at)
		}
	}
	m.forward = string(out)
	return true
}

// numberKey is a file's number as a history has to hold it to count. A short one gets
// zeros in front, because a "1" can also be the first row of any table.
func numberKey(name string) string {
	digits := leadingDigits(name)
	return strings.Repeat("0", max(0, 3-len(digits))) + digits
}

// dotted is a version such as 1.2 in front of a name. Only dbmate reads that as a 1.
var dotted = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)+`)

func numberRecorded(m Migration, applied map[string]bool) bool {
	if v := dotted.FindString(m.Name); v != "" && !applied[keptProven] {
		return applied[v]
	}
	return leadingDigits(m.Name) != "" && applied[numberKey(m.Name)]
}

// recordedNumbers marks the files whose number a column for versions holds, where 0002 is
// 2. golang-migrate keeps only the newest one, and everything before it has run as well.
func (s MigrationSet) recordedNumbers(applied map[string]bool, onlyNewest bool) {
	recorded, newest := map[int64]bool{}, int64(-1)
	for v := range applied {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			recorded[n], newest = true, max(newest, n)
		}
	}
	for _, m := range s.Migrations {
		n, err := strconv.ParseInt(leadingDigits(m.Name), 10, 64)
		if err == nil && (recorded[n] || onlyNewest && n <= newest) {
			applied[numberKey(m.Name)] = true
		}
	}
}
