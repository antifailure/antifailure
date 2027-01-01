package masking

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Materialized views that store the planner's statistics.
//
// pg_stats shows values of every column, and a view over it stores them as rows.
// A superuser deletes the statistics while the views are empty, so such a view is
// filled from nothing. Any other role can only replace them, and those of a
// materialized view cannot be replaced then, because it is empty and ANALYZE leaves
// what it had. So for such a role a view that can read them is refused while there
// are any of a view, and what cannot be followed counts as reading them: a refusal
// names the view, and a miss would store real values.

// definition is a function, an operator, a cast or a view, and what is known of what
// it reads.
type definition struct {
	kind string
	oid  int64
	// name is what stands in a source that uses it: for a cast, its type.
	name string
	// text is the source of a function or the query of a view.
	text string
	// uses and over are the functions and the views behind it. The catalog records them
	// for all but the source of a function.
	uses, over []int64
	// attribute says that a source can call this function like a column, as in row.name.
	attribute bool
	// columns is what the catalog has this view take from the statistics.
	columns columnsRead
	// unknown says that what it reads cannot be known beforehand.
	unknown bool
	// reads is the definition because of which this one can read the statistics:
	// itself, or one it uses.
	reads *definition
	// written is the part of the text in which names are looked for.
	written string
}

// columnsRead is what a view takes from the statistics, as far as the catalog says. It
// is 0 for one that does not read them.
type columnsRead int

const (
	// countsOnly is nothing but counts and names, or no column at all. The catalog
	// records a whole row and no column in the same way.
	countsOnly columnsRead = iota + 1
	values
)

var (
	namesStatistics = regexp.MustCompile(`(?i)(?:^|[^\pL\pN_$])pg_(?:stats(?:_ext(?:_exprs)?)?|statistic(?:_ext_data)?)(?:$|[^\pL\pN_$])`)
	// givenQuery matches a call of the functions of Postgres that run a query, or read a
	// relation, that they are given.
	givenQuery = regexp.MustCompile(`(?i)\b((?:query|table|schema|database|cursor)_to_xml(?:_and_xmlschema)?|ts_stat|ts_rewrite)"?\s*\(`)
	executes   = regexp.MustCompile(`(?i)\bexecute\b`)
	literal    = regexp.MustCompile(`^\(*'((?:[^']|'')*)'(?:::[\w ."]+)?\)*$`)
	dollarTag  = regexp.MustCompile(`^\$(?:[\pL_][\pL\pN_]*)?\$`)
)

// withoutComments is an SQL text without its comments, and the same once more with
// blanks for what stands in strings, so that a place in one is the same place in the
// other.
func withoutComments(text string) (full, code string) {
	var f, c strings.Builder
	keep := func(part string) { f.WriteString(part); c.WriteString(part) }
	word := func(i int) bool {
		return i >= 0 && (text[i] == '_' || text[i] == '$' || text[i] >= 0x80 || text[i]|0x20 >= 'a' && text[i]|0x20 <= 'z' || text[i] >= '0' && text[i] <= '9')
	}
	for i := 0; i < len(text); {
		rest := text[i:]
		end := 0 // of a string that begins here
		switch {
		case rest[0] == '\'':
			escapes := i > 0 && text[i-1]|0x20 == 'e' && !word(i-2)
			for j := 1; j < len(rest) && end == 0; j++ {
				switch {
				case escapes && rest[j] == '\\':
					j++
				case rest[j] == '\'' && strings.HasPrefix(rest[j+1:], "'"):
					j++
				case rest[j] == '\'':
					end = j + 1
				}
			}
		case rest[0] == '$' && !word(i-1):
			if tag := dollarTag.FindString(rest); tag != "" {
				if at := strings.Index(rest[len(tag):], tag); at >= 0 {
					end = 2*len(tag) + at
				}
			}
		case rest[0] == '"':
			if at := strings.IndexByte(rest[1:], '"'); at >= 0 {
				keep(rest[:at+2])
				i += at + 2
				continue
			}
		case strings.HasPrefix(rest, "--"):
			keep(" ")
			if at := strings.IndexAny(rest, "\r\n"); at >= 0 {
				i += at
				continue
			}
			return f.String(), c.String()
		case strings.HasPrefix(rest, "/*"):
			j := 2
			for depth := 1; depth > 0 && j < len(rest); {
				switch {
				case strings.HasPrefix(rest[j:], "/*"):
					depth++
					j += 2
				case strings.HasPrefix(rest[j:], "*/"):
					depth--
					j += 2
				default:
					j++
				}
			}
			keep(" ")
			i += j
			continue
		}
		if end > 0 {
			f.WriteString(rest[:end])
			c.WriteString(strings.Repeat(" ", end))
			i += end
			continue
		}
		keep(rest[:1])
		i++
	}
	return f.String(), c.String()
}

// givenQueries is the queries and names of relations that a text gives to a function of
// Postgres to run or read. known is false when one of them is put together only when it
// runs, or is every relation of a schema.
func givenQueries(text string) (written []string, known bool) {
	full, code := withoutComments(text)
	for _, at := range givenQuery.FindAllStringSubmatchIndex(code, -1) {
		args, ok := arguments(full[at[1]-1:])
		if !ok {
			return nil, false
		}
		query := 0
		switch strings.ToLower(code[at[2]:at[3]]) {
		case "ts_rewrite":
			// With three it replaces one tsquery by another and runs nothing.
			if len(args) == 3 {
				continue
			}
			query = 1
		case "ts_stat", "query_to_xml", "query_to_xml_and_xmlschema", "table_to_xml", "table_to_xml_and_xmlschema":
		default:
			return nil, false
		}
		if query >= len(args) {
			return nil, false
		}
		given := literal.FindStringSubmatch(args[query])
		if given == nil {
			return nil, false
		}
		one, _ := withoutComments(strings.ReplaceAll(given[1], "''", "'"))
		inside, known := givenQueries(one)
		if !known {
			return nil, false
		}
		written = append(append(written, one), inside...)
	}
	return written, true
}

// arguments splits what stands in the parentheses at the start of a text. It is not ok
// when there are none, or they do not end.
func arguments(text string) (args []string, ok bool) {
	if !strings.HasPrefix(text, "(") {
		return nil, false
	}
	depth, start, quoted := 0, 1, false
	for i, r := range text {
		switch {
		case r == '\'':
			quoted = !quoted
		case quoted:
		case r == '(' || r == '[':
			depth++
		case r == ',' && depth == 1:
			args = append(args, strings.TrimSpace(text[start:i]))
			start = i + 1
		case r == ')' || r == ']':
			if depth--; depth == 0 {
				return append(args, strings.TrimSpace(text[start:i])), true
			}
		}
	}
	return nil, false
}

// readsItself says whether this definition reads the statistics, or something unknown,
// without the help of another one.
func (d *definition) readsItself() bool {
	queries, known := givenQueries(d.text)
	full, code := withoutComments(d.text)
	if d.kind == "view" {
		// The catalog says what a view uses, so only a query that it gives away is read
		// here. Its own text holds the names of columns and any string as well.
		d.written = strings.Join(queries, "\n")
	} else {
		d.written = full
		known = known && !executes.MatchString(code)
	}
	d.unknown = d.unknown || !known
	// A whole row stands as .* in the query of a view, whatever was written there.
	return d.unknown || namesStatistics.MatchString(d.written) ||
		d.columns == values || d.columns == countsOnly && strings.Contains(code, ".*")
}

// spreadStatistics marks everything that can read the statistics: what does itself, and
// then whatever uses something marked, by what the catalog records or by a name in a
// source, until nothing is added.
func spreadStatistics(all []definition) {
	functions, views := map[int64]*definition{}, map[int64]*definition{}
	// The names by how a source uses them: with a parenthesis, after a dot, or alone.
	called, dotted, named := map[string]*definition{}, map[string]*definition{}, map[string]*definition{}
	symbols := map[string]*definition{}
	mark := func(d, because *definition) {
		d.reads = because
		name := strings.ToLower(d.name)
		switch d.kind {
		case "operator":
			symbols[d.name] = because
		case "function":
			functions[d.oid], called[name] = because, because
			if d.attribute {
				dotted[name] = because
			}
		case "view":
			views[d.oid], named[name] = because, because
		default:
			named[name] = because
		}
	}
	for i := range all {
		if d := &all[i]; d.readsItself() {
			mark(d, d)
		}
	}
	for grew := len(functions)+len(views) > 0; grew; {
		grew = false
		inSource := []func(string) *definition{
			finder(called, `(?:^|[^\pL\pN_$])`, `"?\s*\(`),
			finder(dotted, `\.\s*"?`, `(?:$|[^\pL\pN_$])`),
			finder(named, `(?:^|[^\pL\pN_$])`, `(?:$|[^\pL\pN_$])`),
		}
		for i := range all {
			d := &all[i]
			if d.reads != nil {
				continue
			}
			var because *definition
			for _, find := range inSource {
				if origin := find(d.written); origin != nil {
					because = origin
				}
			}
			for symbol, origin := range symbols {
				if strings.Contains(d.written, symbol) {
					because = origin
				}
			}
			for _, oid := range d.over {
				if origin := views[oid]; origin != nil {
					because = origin
				}
			}
			for _, oid := range d.uses {
				if origin := functions[oid]; origin != nil {
					because = origin
				}
			}
			if because != nil {
				mark(d, because)
				grew = true
			}
		}
	}
}

// finder looks for one of these names between two patterns. The case does not count,
// because an unquoted name in a source may have any.
func finder(names map[string]*definition, before, after string) func(string) *definition {
	if len(names) == 0 {
		return func(string) *definition { return nil }
	}
	var any []string
	for name := range names {
		any = append(any, regexp.QuoteMeta(name))
	}
	pattern := regexp.MustCompile(`(?i)` + before + `(` + strings.Join(any, "|") + `)` + after)
	return func(text string) *definition {
		if found := pattern.FindStringSubmatch(text); found != nil {
			return names[strings.ToLower(found[1])]
		}
		return nil
	}
}

// why says how this view can read the statistics.
func (d *definition) why() string {
	does := "reads the statistics of the planner"
	if d.reads.unknown {
		does = "runs a query, or reads a relation, that is only known when it runs, so it cannot be ruled out that it reads the statistics of the planner"
	}
	switch {
	case d.reads == d:
		return does
	case d.reads.kind == "view":
		return fmt.Sprintf("can read the view %s, which %s", d.reads.name, does)
	}
	return fmt.Sprintf("can call the function %s, which %s", d.reads.name, does)
}

// ofAType is whether the function p, in the language l, is in C and came with an
// extension, like those that a type such as citext or geometry consists of. One that
// takes a text or a name and returns rows is left out, unless it is immutable: crosstab
// and dblink run a query that they are given.
const ofAType = `(l.lanname IN ('c', 'internal') AND EXISTS (
	SELECT FROM pg_depend member
	WHERE member.classid = 'pg_proc'::regclass AND member.objid = p.oid AND member.refclassid = 'pg_extension'::regclass AND member.deptype = 'e')
	AND NOT (p.proretset AND p.provolatile <> 'i'
		AND p.proargtypes::oid[] && ARRAY['text', 'varchar', 'name', 'cstring', 'regclass']::regtype[]::oid[]))`

// viewsOfStatistics is why a view or a materialized view can read the planner's
// statistics, for each that can, itself or through any number of functions and views.
//
// What a function sets off by writing to a table, and a cast that to_json looks up by
// itself, are not followed. And a function that is ofAType is trusted: autovacuum
// takes statistics of the views of a copy within a minute, and without that trust every
// view with a column of citext would then stop a role that is not a superuser.
func viewsOfStatistics(ctx context.Context, conn *pgx.Conn) (map[int64]string, error) {
	// An aggregate has no source, and its functions stand for it. A trigger function
	// cannot be called. A body that Postgres stored parsed has no source either, and is
	// written out again. What a function takes and returns can name a type with a cast.
	rows, err := conn.Query(ctx, fmt.Sprintf(`
		SELECT 'function', p.oid::int8, p.proname::text,
			ARRAY(SELECT f::oid::int8 FROM pg_aggregate a, unnest(ARRAY[a.aggtransfn, a.aggfinalfn, a.aggcombinefn, a.aggserialfn,
				a.aggdeserialfn, a.aggmtransfn, a.aggminvtransfn, a.aggmfinalfn]) f WHERE a.aggfnoid = p.oid), '{}'::int8[],
			CASE WHEN p.prokind = 'a' OR l.lanname NOT IN ('sql', 'plpgsql') THEN ''
				WHEN p.prosrc = '' THEN pg_get_functiondef(p.oid)
				ELSE concat_ws(' ', pg_get_function_arguments(p.oid), pg_get_function_result(p.oid)) || E'\n' || p.prosrc END,
			p.pronargs > 0 AND EXISTS (SELECT FROM pg_type t WHERE t.oid = p.proargtypes[0] AND t.typtype IN ('c', 'p')),
			p.prokind <> 'a' AND l.lanname NOT IN ('sql', 'plpgsql') AND NOT `+ofAType+`, 0
		FROM pg_proc p JOIN pg_language l ON l.oid = p.prolang
		WHERE p.oid >= %[1]d AND p.prorettype NOT IN ('trigger'::regtype, 'event_trigger'::regtype)
		UNION ALL
		SELECT 'operator', oid::int8, oprname::text, ARRAY[oprcode::oid::int8], '{}', '', false, false, 0 FROM pg_operator WHERE oprcode::oid >= %[1]d
		UNION ALL
		SELECT 'cast', c.oid::int8, t.typname::text, ARRAY[c.castfunc::int8], '{}', '', false, false, 0
		FROM pg_cast c JOIN pg_type t ON t.oid = c.casttarget WHERE c.castfunc >= %[1]d
		UNION ALL
		SELECT 'view', c.oid::int8, c.relname::text,
			ARRAY(SELECT coalesce(o.oprcode::oid, d.refobjid)::int8 FROM pg_rewrite r
				JOIN pg_depend d ON d.classid = 'pg_rewrite'::regclass AND d.objid = r.oid
				LEFT JOIN pg_operator o ON d.refclassid = 'pg_operator'::regclass AND o.oid = d.refobjid
				WHERE r.ev_class = c.oid AND d.refclassid IN ('pg_proc'::regclass, 'pg_operator'::regclass)),
			ARRAY(SELECT d.refobjid::int8 FROM pg_rewrite r JOIN pg_depend d ON d.classid = 'pg_rewrite'::regclass AND d.objid = r.oid
				WHERE r.ev_class = c.oid AND d.refclassid = 'pg_class'::regclass AND d.refobjid <> c.oid),
			coalesce(pg_get_viewdef(c.oid), ''), false, false,
			-- Postgres records no dependency on pg_statistic and pg_statistic_ext_data, but
			-- their numbers are fixed, and stand in the query as it is stored.
			CASE WHEN EXISTS (SELECT FROM pg_rewrite r WHERE r.ev_class = c.oid AND r.ev_action::text ~ ':relid (2619|3429) ') THEN %[3]d ELSE coalesce((SELECT max(CASE WHEN (d.refobjsubid = 0 OR a.attname IN ('schemaname', 'tablename', 'attname', 'inherited',
					'null_frac', 'avg_width', 'n_distinct', 'correlation', 'statistics_schemaname', 'statistics_name', 'statistics_owner')) THEN %[2]d ELSE %[3]d END)
				FROM pg_rewrite r JOIN pg_depend d ON d.classid = 'pg_rewrite'::regclass AND d.objid = r.oid AND d.refclassid = 'pg_class'::regclass
				JOIN pg_class s ON s.oid = d.refobjid AND s.relnamespace = 'pg_catalog'::regnamespace AND s.relname LIKE 'pg\_stats%%'
				LEFT JOIN pg_attribute a ON a.attrelid = s.oid AND a.attnum = d.refobjsubid
				WHERE r.ev_class = c.oid), 0) END
		FROM pg_class c WHERE c.relkind IN ('v', 'm') AND c.oid >= %[1]d`, firstNormalObject, countsOnly, values))
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (definition, error) {
		var d definition
		err := row.Scan(&d.kind, &d.oid, &d.name, &d.uses, &d.over, &d.text, &d.attribute, &d.unknown, &d.columns)
		return d, err
	})
	if err != nil {
		return nil, err
	}
	spreadStatistics(all)
	out := map[int64]string{}
	for i := range all {
		if d := &all[i]; d.kind == "view" && d.reads != nil {
			out[d.oid] = d.why()
		}
	}
	return out, nil
}

// mayForgetStatistics is whether this role may remove the statistics.
func mayForgetStatistics(ctx context.Context, conn *pgx.Conn) (bool, error) {
	var may bool
	if err := conn.QueryRow(ctx, `
		SELECT has_table_privilege('pg_catalog.pg_statistic', 'DELETE') AND has_table_privilege('pg_catalog.pg_statistic_ext_data', 'UPDATE')`).Scan(&may); err != nil {
		return false, fmt.Errorf("masking: reading whether the statistics can be removed: %s", sqlState(err))
	}
	return may, nil
}

// refuseStoredStatistics refuses, before anything is written, a plan over a
// materialized view that would store statistics this role can neither delete nor
// replace.
func refuseStoredStatistics(ctx context.Context, conn *pgx.Conn, plan Plan, emptied bool) error {
	if len(rewrittenColumns(plan)) == 0 && !emptied {
		return nil
	}
	if may, err := mayForgetStatistics(ctx, conn); err != nil || may {
		return err
	}
	views, _, err := describeViews(ctx, conn)
	if err != nil {
		return fmt.Errorf("masking: reading the materialized views: %s", sqlState(err))
	}
	return refuseViewsOfOldStatistics(ctx, conn, views)
}

// refuseViewsOfOldStatistics returns an error when one of these views can read
// statistics and there are any of a materialized view. views is what they were
// before they were emptied. A copy that a refresh masks has none: see analyzeTables
// in pgcopy.
func refuseViewsOfOldStatistics(ctx context.Context, conn *pgx.Conn, views []matView) error {
	i := slices.IndexFunc(views, func(v matView) bool { return v.populated && v.statistics != "" })
	if i < 0 {
		return nil
	}
	// A view is filled with the rights of its owner, who may see more than this role,
	// so what this role may not see counts as there.
	var kept string
	if err := conn.QueryRow(ctx, `
		SELECT coalesce(string_agg(DISTINCT ns.nspname || '.' || c.relname, ', '), '')
		FROM pg_class c JOIN pg_namespace ns ON ns.oid = c.relnamespace
		WHERE c.relkind = 'm' AND c.relpersistence <> 't' AND (NOT has_table_privilege(c.oid, 'SELECT') OR EXISTS (
			SELECT FROM pg_catalog.pg_stats s WHERE s.schemaname = ns.nspname AND (s.tablename = c.relname OR s.tablename IN (
				SELECT x.relname FROM pg_index i JOIN pg_class x ON x.oid = i.indexrelid WHERE i.indrelid = c.oid))))`).Scan(&kept); err != nil {
		return fmt.Errorf("masking: reading the statistics of the materialized views: %s", sqlState(err))
	}
	if kept == "" {
		return nil
	}
	return fmt.Errorf("masking: the materialized view %s %s. These materialized views can have statistics that hold values from "+
		"production, which only a superuser can remove: %s. Run masking as a superuser, or, in a database that you can change, "+
		"drop those views, create them again, and mask it again", views[i], views[i].statistics, kept)
}
