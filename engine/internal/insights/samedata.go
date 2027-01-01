package insights

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Whether two databases hold the same test data.
//
// The version before a change can only speak for the change when both had the same
// data. So the old seed runs twice. What differs between those two runs is chance or
// the clock, and everything else has to be the same after the seed of the change.
//
// The rows are read inside the database. What comes back are counts, sums of hashes,
// and lists of hashes that stay in memory. Only names of tables and columns are said.

// SeededCopy is a database that a seed has filled. Seeded is when the seed ended,
// and Took how long it ran.
type SeededCopy struct {
	Conn   *pgx.Conn
	Seeded time.Time
	Took   time.Duration
	// After is the first transaction of whoever filled it. Older rows came with the copy
	// and are the same on every side, so they say nothing of what differs from run to run.
	After uint32
}

// written keeps the rows that were written since After.
const written = "xmin::text::bigint >= current_setting('antifailure.after')::bigint"

// SameData is what the comparison found. Unread is why there is no answer, and then
// nothing else is said. Differs names what is not the same. LeftOut are the columns
// that differ from run to run and were compared by their kind only.
type SameData struct {
	Unread  string
	Differs []string
	LeftOut []string
	// How is what each of Differs was told by, for the log.
	How []string
	// HeldUp is whether time alone may have made the difference: only times differ, by no
	// more than the last seed ran longer than usual. Seeds that run again tell.
	HeldUp bool
}

// Same is whether both hold the same data. No answer is no.
func (s SameData) Same() bool { return s.Unread == "" && len(s.Differs) == 0 }

const (
	// timeBuckets is into how many groups the rows of a table are put to compare
	// their times. A row that moved is seen in the average of its group.
	timeBuckets = 4096
	// listed is how many different values of a column are looked at.
	listed = 100_000
)

// CompareSeeds compares the copies that two runs of the old command filled with the one
// that the change uses.
func CompareSeeds(ctx context.Context, old [2]SeededCopy, now SeededCopy) SameData {
	c := &seedComparison{sides: [3]SeededCopy{old[0], old[1], now}}
	for i, s := range c.sides {
		tx, err := s.Conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			return SameData{Unread: "a copy of the test data could not be read"}
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		c.tx[i] = tx
		// Text has to look the same on every side. Rows that a policy hides are an error.
		if _, err := tx.Exec(ctx, `SET LOCAL search_path=pg_catalog; SET LOCAL row_security=off; SET LOCAL lock_timeout='2s';
 SET LOCAL timezone='UTC'; SET LOCAL datestyle='ISO,YMD'; SET LOCAL intervalstyle='postgres'; SET LOCAL bytea_output='hex'; SET LOCAL extra_float_digits=3; SET LOCAL antifailure.after=`+strconv.FormatUint(uint64(s.After), 10)); err != nil {
			return SameData{Unread: "a copy of the test data could not be read"}
		}
	}
	if c.schema(ctx) {
		c.contents(ctx)
	}
	if c.out.Unread == "" && ctx.Err() != nil {
		c.out.Unread = "the time to compare the test data ran out"
	}
	c.out.HeldUp = c.out.Unread == "" && c.late > 0 && c.late == len(c.out.Differs)
	slices.Sort(c.out.Differs)
	c.out.Differs = slices.Compact(c.out.Differs)
	return c.out
}

type seedComparison struct {
	// late counts the differences that HeldUp explains.
	late  int
	sides [3]SeededCopy
	tx    [3]pgx.Tx
	out   SameData
}

type seededTable struct {
	oid  uint32 // only of the first side
	name string // quoted, with its schema
	// fixed is the hash of a row over the columns that are the same in both old runs.
	fixed   string
	columns []*seededColumn
}

type seededColumn struct {
	name, kind string // kind is time, number, integer, word (of an enum, or a boolean) or text
	varies     bool
	// masked reads a text that varies without what is new in every run.
	masked string
	// numbered is that the database counts it, or that it is a foreign key to one it counts.
	numbered bool
	// ties is that the same rows share a value in both old runs.
	ties bool
}

func (c *seedComparison) unread(format string, args ...any) bool {
	if c.out.Unread == "" {
		c.out.Unread = fmt.Sprintf(format, args...)
	}
	return false
}

// ask puts one question to the three copies side by side. The error of a database can
// quote a row, so it is not repeated.
func ask[T any](ctx context.Context, c *seedComparison, what, sql string, read func(pgx.Rows) (T, error)) (out [3]T, ok bool) {
	var wg sync.WaitGroup
	var errs [3]error
	for i := range c.tx {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, err := c.tx[i].Query(ctx, sql)
			if err == nil {
				out[i], err = read(rows)
				rows.Close()
				if err == nil {
					err = rows.Err()
				}
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if ctx.Err() != nil {
			return out, c.unread("the time to compare the test data ran out")
		} else if err != nil {
			return out, c.unread("%s could not be read", what)
		}
	}
	return out, true
}

// texts reads one row of texts, where NULL is empty.
func texts(rows pgx.Rows) ([]string, error) {
	var out []string
	for rows.Next() {
		out = make([]string, len(rows.FieldDescriptions()))
		dest := make([]any, len(out))
		for i := range out {
			dest[i] = &out[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func pairs(rows pgx.Rows) (map[string]string, error) {
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] += "\x00" + v
	}
	return out, nil
}

// seededSchema is everything of a database that is not a row. Functions, triggers,
// policies, owners and roles are in it because they decide what the app does with the
// same rows, and who sees them. What an extension brought is told by its version. A
// provider can choose the name of the login, so it is replaced.
const seededSchema = `WITH ns AS (SELECT oid,nspname FROM pg_namespace WHERE left(nspname,3)<>'pg_' AND nspname<>'information_schema'),
 mine AS (SELECT classid,objid FROM pg_depend WHERE deptype='e'),
 rel AS (SELECT c.*,format('%I.%I',n.nspname,c.relname) AS label FROM pg_class c JOIN ns n ON n.oid=c.relnamespace
  WHERE NOT EXISTS (SELECT FROM mine WHERE classid='pg_class'::regclass AND objid=c.oid)),
 every(label,"is") AS (SELECT label,(concat_ws('|',relowner::regrole,relkind,relpersistence,relrowsecurity,relforcerowsecurity,relispartition,relacl,reloptions,pg_get_partkeydef(oid),
  pg_get_expr(relpartbound,oid),obj_description(oid,'pg_class'),CASE WHEN relkind IN ('v','m') THEN pg_get_viewdef(oid) END,
  (SELECT string_agg(concat_ws(':',a.attname,format_type(a.atttypid,a.atttypmod),a.attnotnull,a.attidentity,a.attgenerated,(SELECT collname FROM pg_collation WHERE oid=a.attcollation),a.attacl,
    pg_get_expr(d.adbin,d.adrelid)),',' ORDER BY a.attnum) FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid=a.attrelid AND d.adnum=a.attnum
    WHERE a.attrelid=rel.oid AND a.attnum>0 AND NOT a.attisdropped))) FROM rel WHERE relkind NOT IN ('i','I','S')
UNION ALL SELECT i.indrelid::regclass::text,pg_get_indexdef(i.indexrelid) FROM pg_index i JOIN rel ON rel.oid=i.indexrelid
UNION ALL SELECT CASE WHEN conrelid<>0 THEN conrelid::regclass::text ELSE contypid::regtype::text END,concat(conname,pg_get_constraintdef(c.oid),convalidated) FROM pg_constraint c JOIN ns ON ns.oid=connamespace
UNION ALL SELECT tgrelid::regclass::text,concat(pg_get_triggerdef(t.oid),tgenabled) FROM pg_trigger t JOIN rel ON rel.oid=tgrelid WHERE NOT tgisinternal
UNION ALL SELECT format('%I.%I',schemaname,tablename),concat_ws('|',policyname,permissive,roles,cmd,qual,with_check) FROM pg_policies
UNION ALL SELECT format('%I.%I',schemaname,tablename),definition FROM pg_rules WHERE left(schemaname,3)<>'pg_' AND schemaname<>'information_schema'
UNION ALL SELECT 'function '||format('%I.%I',n.nspname,p.proname),p.proowner::regrole::text||pg_get_function_identity_arguments(p.oid)||coalesce(p.proacl::text,'')||CASE WHEN p.prokind='a' THEN '' ELSE pg_get_functiondef(p.oid) END
  FROM pg_proc p JOIN ns n ON n.oid=p.pronamespace WHERE NOT EXISTS (SELECT FROM mine WHERE classid='pg_proc'::regclass AND objid=p.oid)
UNION ALL SELECT 'type '||format('%I.%I',n.nspname,t.typname),concat_ws('|',t.typowner::regrole,t.typtype,t.typnotnull,t.typdefault,format_type(t.typbasetype,t.typtypmod),
  (SELECT string_agg(enumlabel,',' ORDER BY enumsortorder) FROM pg_enum WHERE enumtypid=t.oid)) FROM pg_type t JOIN ns n ON n.oid=t.typnamespace WHERE t.typtype IN ('e','d','r')
UNION ALL SELECT 'counter '||format('%I.%I',schemaname,sequencename),concat_ws('|',start_value,increment_by,cycle,last_value) FROM pg_sequences
UNION ALL SELECT 'extension '||extname,extversion FROM pg_extension
UNION ALL SELECT 'event trigger '||evtname,concat_ws(chr(124),evtevent,evtenabled,evtfoid::regproc) FROM pg_event_trigger
UNION ALL SELECT 'schema '||nspname,concat_ws('|',nspowner::regrole,nspacl) FROM pg_namespace WHERE oid IN (SELECT oid FROM ns)
UNION ALL SELECT 'the settings of the database',concat(CASE WHEN setrole<>0 THEN setrole::regrole END,'|',s) FROM pg_db_role_setting,unnest(setconfig) s WHERE setdatabase=(SELECT oid FROM pg_database WHERE datname=current_database())
UNION ALL SELECT 'the roles',concat_ws('|',quote_ident(rolname),rolsuper,rolinherit,rolcreaterole,rolcreatedb,rolcanlogin,rolreplication,rolbypassrls,rolconfig) FROM pg_roles WHERE left(rolname,3)<>'pg_'
UNION ALL SELECT 'the roles',concat_ws('|',member::regrole,roleid::regrole,to_jsonb(m)-'oid'-'roleid'-'member'-'grantor') FROM pg_auth_members m WHERE member>=16384 OR roleid>=16384
UNION ALL SELECT 'the default rights',concat_ws('|',defaclrole::regrole,CASE WHEN defaclnamespace<>0 THEN defaclnamespace::regnamespace END,defaclobjtype,defaclacl) FROM pg_default_acl
UNION ALL SELECT 'aggregates',count(*)::text FROM pg_proc p JOIN ns ON ns.oid=p.pronamespace WHERE p.prokind='a' AND NOT EXISTS (SELECT FROM mine WHERE classid='pg_proc'::regclass AND objid=p.oid) HAVING count(*)>0
UNION ALL SELECT 'large objects',count(*)::text FROM pg_largeobject_metadata HAVING count(*)>0)
SELECT label,replace("is",login,'<login>') FROM every,(SELECT quote_ident(current_user) login) l
ORDER BY 1,2`

// schema compares all that is not a row. A counter that chance moves is no part of it.
func (c *seedComparison) schema(ctx context.Context) bool {
	got, ok := ask(ctx, c, "the tables", seededSchema, pairs)
	if !ok {
		return false
	}
	names := map[string]bool{}
	for _, side := range got {
		for name := range side {
			names[name] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		a, inA := got[0][name]
		b, inB := got[1][name]
		is, inNow := got[2][name]
		switch counter := strings.HasPrefix(name, "counter "); {
		case name == "aggregates":
			return c.unread("the database has an aggregate function of its own, which is not compared")
		case name == "large objects":
			return c.unread("the test data holds large objects, which are not compared")
		case (a != b || inA != inB) && counter && inNow:
		case a != b || inA != inB:
			return c.unread("two runs of the old command did not make the same %s", name)
		case is != a || inNow != inA:
			c.out.Differs = append(c.out.Differs, name)
		}
	}
	return len(c.out.Differs) == 0
}

func (c *seedComparison) contents(ctx context.Context) {
	tables, ok := c.tables(ctx)
	if !ok {
		return
	}
	for _, t := range tables {
		if !c.columns(ctx, t) {
			return
		}
	}
	if len(c.out.Differs) > 0 {
		return
	}
	for _, t := range tables {
		for _, col := range t.columns {
			if !col.varies {
				continue
			}
			c.out.LeftOut = append(c.out.LeftOut, t.name+"."+col.name)
			switch at := quoted(col.name); col.kind {
			case "time":
				ok = c.times(ctx, t, col.name, at, "(SELECT 1)")
			case "text":
				// Each time of a text by its place, because one can stay and the next move.
				ok = c.kinds(ctx, t, col) && c.times(ctx, t, col.name, "af_m[1]::timestamp", "regexp_matches("+at+"::text,'("+aTime+")','g') WITH ORDINALITY")
			default:
				ok = c.kinds(ctx, t, col)
			}
			if !ok {
				return
			}
		}
	}
	if c.ties(ctx, tables) {
		c.keys(ctx, tables)
	}
}

func (c *seedComparison) tables(ctx context.Context) ([]*seededTable, bool) {
	rows, err := c.tx[0].Query(ctx, `WITH RECURSIVE numbered(rel,att) AS (
  SELECT a.attrelid,a.attnum FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid=a.attrelid AND d.adnum=a.attnum
   WHERE a.attnum>0 AND (a.attidentity<>'' OR pg_get_expr(d.adbin,d.adrelid) LIKE 'nextval(%')
  UNION SELECT f.conrelid,k.f FROM pg_constraint f,unnest(f.conkey,f.confkey) k(f,t),numbered x WHERE f.contype='f' AND x.rel=f.confrelid AND x.att=k.t)
 SELECT c.oid,format('%I.%I',n.nspname,c.relname),c.relkind::text,a.attname,
 CASE WHEN a.atttypid IN ('timestamptz'::regtype,'timestamp'::regtype,'date'::regtype) THEN 'time' WHEN a.atttypid IN ('int2'::regtype,'int4'::regtype,'int8'::regtype) THEN 'integer' WHEN a.atttypid='bool'::regtype OR (SELECT typtype FROM pg_type WHERE oid=a.atttypid)='e' THEN 'word'
  WHEN a.atttypid IN ('numeric'::regtype,'float4'::regtype,'float8'::regtype,'money'::regtype) THEN 'number' ELSE 'text' END,
 EXISTS (SELECT FROM numbered WHERE rel=c.oid AND att=a.attnum)
 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace LEFT JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped
 WHERE c.relkind IN ('r','m','f') AND left(n.nspname,3)<>'pg_' AND n.nspname<>'information_schema' ORDER BY 2,a.attnum`)
	if err != nil {
		return nil, c.unread("the tables could not be read")
	}
	defer rows.Close()
	var out []*seededTable
	for rows.Next() {
		var t seededTable
		var relkind string
		var name, kind *string
		var numbered bool
		if rows.Scan(&t.oid, &t.name, &relkind, &name, &kind, &numbered) != nil {
			return nil, c.unread("the tables could not be read")
		}
		if relkind == "f" {
			return nil, c.unread("%s lies in another database", t.name)
		}
		if len(out) == 0 || out[len(out)-1].oid != t.oid {
			out = append(out, &t)
		}
		if name != nil {
			last := out[len(out)-1]
			last.columns = append(last.columns, &seededColumn{name: *name, kind: *kind, numbered: numbered})
		}
	}
	return out, rows.Err() == nil || c.unread("the tables could not be read")
}

func quoted(name string) string { return pgx.Identifier{name}.Sanitize() }

// columns finds which columns of a table two runs of the old command fill alike, and
// compares those, one by one and then as whole rows.
func (c *seedComparison) columns(ctx context.Context, t *seededTable) bool {
	parts := []string{"count(*)::text"}
	for _, col := range t.columns {
		parts = append(parts, fmt.Sprintf("concat(count(%[1]s),':',sum(hashtextextended(%[1]s::text,0)))", quoted(col.name)))
	}
	got, ok := ask(ctx, c, t.name, "SELECT "+strings.Join(parts, ",")+" FROM ONLY "+t.name, texts)
	if !ok {
		return false
	}
	if got[0][0] != got[1][0] {
		return c.unread("two runs of the old command made a different number of rows in %s", t.name)
	}
	if got[0][0] != got[2][0] {
		c.differs(t, "the number of rows")
		return true
	}
	for i, col := range t.columns {
		if col.varies = got[0][i+1] != got[1][i+1]; !col.varies && got[2][i+1] != got[0][i+1] {
			c.differs(t, "the values in "+col.name)
		}
	}
	if !c.maskTexts(ctx, t) {
		return false
	}
	whole, ok := c.rows(ctx, t)
	if ok && whole[0][0] != whole[1][0] {
		// Rows that were written side by side get their numbers in any order. An amount
		// is no such number, so it still has to be in the same row.
		for _, col := range t.columns {
			col.varies = col.varies || col.numbered
		}
		whole, ok = c.rows(ctx, t)
	}
	switch {
	case !ok:
		return false
	case whole[0][0] != whole[1][0]:
		return c.unread("two runs of the old command put the values of %s into different rows", t.name)
	case whole[0][0] != whole[2][0]:
		c.differs(t, "which values are in one row")
	}
	return true
}

// What stands in a text and is new in every run: times, ids and long random tokens. The
// hash of a password begins behind a dollar sign. A long hash can be of digits alone.
// Anything shorter can be a word, and another word is another meaning. For a token of
// letters alone see lettersMade.
const (
	aTime  = `\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d(?:\.\d+)?`
	anID   = `[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}`
	aToken = `\$[[:alnum:]+/=.]{16,}|(?!\d{8}T\d{6})(?=[\w+=-]*\d)(?=[\w+=-]*[a-z])(?=[\w+=-]*[A-Z])[\w+=-]{20,}` +
		`|(?!\d{8}T\d{6})(?=[[:alnum:]]*\d)(?=[[:alnum:]]*[[:alpha:]])[[:alnum:]]{16,}|[0-9a-fA-F]{32,}`
)

// maskTexts takes what is new in every run out of each text that varies. The rest has to
// be the same in both old runs, and is then compared like any other value of its row.
func (c *seedComparison) maskTexts(ctx context.Context, t *seededTable) bool {
	var cols []*seededColumn
	var sums []string
	for _, col := range t.columns {
		if col.varies && col.kind == "text" {
			col.masked = "regexp_replace(regexp_replace(regexp_replace(" + quoted(col.name) + "::text,'" + aTime + "','<time>','g'),'" + anID + "','<id>','g'),'" + aToken + "','<new>','g')"
			made, ok := c.lettersMade(ctx, t, col)
			if !ok {
				return false
			}
			if len(made) > 0 {
				col.masked = withoutLetters(col.masked, made)
			}
			cols, sums = append(cols, col), append(sums, "concat(sum(hashtextextended("+col.masked+",0)))")
		}
	}
	if len(cols) == 0 {
		return true
	}
	got, ok := ask(ctx, c, t.name, "SELECT "+strings.Join(sums, ",")+" FROM ONLY "+t.name, texts)
	for i, col := range cols {
		if ok && got[0][i] != got[1][i] {
			return c.unread("two runs of the old command wrote different words into %s.%s", t.name, col.name)
		}
	}
	return ok
}

// A random token can be of letters alone, as 3 in 100 ids of 21 signs are. What tells it
// from a word is that both old runs made it anew, that its letters do not follow each other
// as they do in words, and how many capitals it has. A word that both runs wrote is always
// compared.
//
// spelled has the 170 most common pairs of letters in the dictionaries of eight European
// languages. They are 7 to 10 in 10 pairs of a long word, and 1 in 4 of a random token, or
// fewer when it mixes upper and lower case.
const spelled = "a:bcdfgiklmnprstu b:aeiloru c:aehiko d:aeiou e:abcdegiklmnprst f:aeio g:aeior h:aeio i:acdefgklmnorstvz k:aeio l:aeilotu m:aeiopu " +
	"n:acdegiost o:cdglmnoprstuw p:aeilor q:u r:adegimnorstu s:acehimopstu t:aehiortu u:ilmnrst v:aei w:aei z:aei"

// spelledPair finds the first letter of such a pair. A capital behind a small letter
// begins another word, so the two are no pair of one.
var spelledPair = func() string {
	var out []string
	for _, of := range strings.Fields(spelled) {
		first, then, _ := strings.Cut(of, ":")
		out = append(out, first+"(?=["+then+"])", strings.ToUpper(first)+"(?=["+then+strings.ToUpper(then)+"])")
	}
	return strings.Join(out, "|")
}()

// letters is a token by its signs: how many there are, how many are letters, and capitals,
// how many pairs of letters stand side by side, and how many of these are such as words have.
type letters struct {
	long, letters, capitals, pairs, spelled int
	digit                                   bool
}

// like says how much a token looks like words: the share of its pairs that words have, less
// the share of its letters that are capitals. In a name of several words, as programs have
// them, few letters are. A random token has about 19 and 50 in a hundred of them.
func (l letters) like() int {
	if l.pairs < 12 {
		return 100
	}
	if l.capitals == l.letters {
		return 100 * l.spelled / l.pairs
	}
	return 100*l.spelled/l.pairs - 100*l.capitals/l.letters
}

func (l letters) mixed() bool { return l.capitals > 0 && l.capitals < l.letters }

// random is whether hardly any word looks like it.
func (l letters) random() bool { return l.like() <= 45 && !l.mixed() || l.like() <= 0 }

// maybe is whether a few words look like it, and some random tokens as well.
func (l letters) maybe() bool { return l.like() <= 55 && !l.mixed() || l.like() <= 20 }

func readLetters(rows pgx.Rows) (map[int64]letters, error) {
	out := map[int64]letters{}
	for rows.Next() {
		var hash int64
		var l letters
		if err := rows.Scan(&hash, &l.long, &l.letters, &l.capitals, &l.pairs, &l.spelled, &l.digit); err != nil {
			return nil, err
		}
		out[hash] = l
	}
	return out, nil
}

// lettersMade are the hashes of the tokens in a column that have no digit and are new in
// every run.
func (c *seedComparison) lettersMade(ctx context.Context, t *seededTable, col *seededColumn) ([]int64, bool) {
	got, ok := ask(ctx, c, t.name, fmt.Sprintf(`WITH af_x AS MATERIALIZED (SELECT DISTINCT af_m[1] af_v FROM ONLY %s,regexp_matches(%s::text,'([\w+=-]{16,})','g') af_m),
 af_w AS (SELECT af_v w FROM af_x WHERE af_v ~ '^[A-Za-z0-9_+=-]{20,}$' AND af_v ~ '[a-z]' AND af_v ~ '[A-Z]'
  UNION SELECT af_m[1] FROM af_x,regexp_matches(af_v,'([[:alnum:]]{16,})','g') af_m WHERE af_m[1] ~ '^[A-Za-z0-9]+$' AND af_m[1] ~ '[A-Za-z]' LIMIT %d)
 SELECT hashtextextended(w,0),length(w),length(regexp_replace(w,'[^A-Za-z]','','g')),length(regexp_replace(w,'[^A-Z]','','g')),
 length(w)-length(regexp_replace(w,'[A-Za-z](?=[A-Za-z])','','g')),length(w)-length(regexp_replace(w,'%s','','g')),w ~ '[0-9]' FROM af_w`,
		t.name, quoted(col.name), listed, spelledPair), readLetters)
	if !ok || max(len(got[0]), len(got[1]), len(got[2])) >= listed {
		return nil, ok
	}
	return madeAnew(got), true
}

// madeAnew picks the tokens without a digit that a run made by chance. One that may as well
// be a word is among them only where both old runs made others of its length, and nearly all
// of those are surely random. A digit makes one sure.
func madeAnew(got [3]map[int64]letters) []int64 {
	shared := func(hash int64) bool {
		_, inA := got[0][hash]
		_, inB := got[1][hash]
		return inA && inB
	}
	var sure, unsure [2]map[int]int
	for i := range sure {
		sure[i], unsure[i] = map[int]int{}, map[int]int{}
		for hash, l := range got[i] {
			switch {
			case shared(hash):
			case l.digit || l.random():
				sure[i][l.long]++
			default:
				unsure[i][l.long]++
			}
		}
	}
	ids := func(long int) bool {
		return sure[0][long] > 4*unsure[0][long] && sure[1][long] > 4*unsure[1][long]
	}
	var out []int64
	for _, side := range got {
		for hash, l := range side {
			if !l.digit && !shared(hash) && (l.random() || l.maybe() && ids(l.long)) {
				out = append(out, hash)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// withoutLetters reads a masked text without those tokens as well. Like aToken it looks at
// whole runs first, and then at what stands between other signs.
func withoutLetters(masked string, made []int64) string {
	list := strings.ReplaceAll(strings.Trim(fmt.Sprint(made), "[]"), " ", ",")
	text := "af_v"
	for _, signs := range []string{`\w+=-`, `[:alnum:]`} {
		text = fmt.Sprintf(`(SELECT string_agg(CASE WHEN length(af_m[1])>=16 AND hashtextextended(af_m[1],0)=ANY('{%s}'::bigint[]) THEN '<new>' ELSE af_m[1] END,'' ORDER BY af_n)
 FROM regexp_matches(%s,'([%[3]s]+|[^%[3]s]+)','g') WITH ORDINALITY af_t(af_m,af_n))`, list, text, signs)
	}
	return "(SELECT CASE WHEN af_v ~ '[A-Za-z_+=-]{16,}' THEN " + text + " ELSE af_v END FROM (SELECT " + masked + " af_v OFFSET 0) af_s)"
}

// rows adds up the hashes of whole rows, so their order does not matter.
func (c *seedComparison) rows(ctx context.Context, t *seededTable) ([3][]string, bool) {
	var fixed []string
	for _, col := range t.columns {
		if !col.varies {
			fixed = append(fixed, quoted(col.name))
		} else if col.masked != "" {
			fixed = append(fixed, col.masked)
		}
	}
	t.fixed = "0::bigint"
	if len(fixed) > 0 {
		t.fixed = "hashtextextended(ROW(" + strings.Join(fixed, ",") + ")::text,0)"
	}
	return ask(ctx, c, t.name, "SELECT concat(sum("+t.fixed+")) FROM ONLY "+t.name, texts)
}

func (c *seedComparison) differs(t *seededTable, how string) {
	c.out.Differs = append(c.out.Differs, t.name)
	if said := how + " of " + t.name; !slices.Contains(c.out.How, said) {
		c.out.How = append(c.out.How, said)
	}
}

// bounds are what a group of numbers or times holds.
type bounds struct {
	n             int64
	low, high, by float64 // by is the average
}

func extents(rows pgx.Rows) (map[int64]bounds, error) {
	out := map[int64]bounds{}
	for rows.Next() {
		var at int64
		var s bounds
		if err := rows.Scan(&at, &s.n, &s.low, &s.high, &s.by); err != nil {
			return nil, err
		}
		out[at] = s
	}
	return out, nil
}

// near also takes two infinities for equal.
func near(a, b, by float64) bool { return a == b || math.Abs(a-b) <= by }

// times compares the times that at reads out of a table by the distance to the moment
// its seed ended. each lists them when a row has several.
func (c *seedComparison) times(ctx context.Context, t *seededTable, name, at, each string) bool {
	names := "af_f(af_n)"
	if strings.HasPrefix(at, "af_m") {
		names = "af_f(af_m,af_n)"
	}
	got, ok := ask(ctx, c, t.name, fmt.Sprintf(`SELECT g,count(e),coalesce(min(e),0),coalesce(max(e),0),coalesce(avg(e),0)
 FROM (SELECT hashtextextended(concat(%s,'|',af_n),0) & %d g,extract(epoch FROM %s)::float8 e FROM ONLY %s,%s %s WHERE %s) x GROUP BY g`, t.fixed, timeBuckets-1, at, t.name, each, names, written), extents)
	if !ok {
		return false
	}
	var ends [3]float64
	for i, s := range c.sides {
		ends[i] = float64(s.Seeded.UnixMilli()) / 1000
	}
	took := max(c.sides[0].Took, c.sides[1].Took).Seconds() + 5
	loose := 2 * took
	// The change's seed can be held up where the other two were not. A row that it
	// writes as it runs is then older at the end, by no more than it ran. How long it runs
	// is up to the change, so this never makes two times the same. It only says that
	// running the seeds again may.
	older := max(loose, c.sides[2].Took.Seconds()+5)
	differs := func(how string, same func(below float64) bool) {
		if same(loose) {
			return
		}
		if same(older) {
			c.late++
		}
		c.differs(t, how+name)
	}
	alike := func(a, b int, below, above float64) bool {
		near := func(x, y float64) bool {
			x, y = x-ends[a], y-ends[b]
			return x == y || y-x >= -below && y-x <= above
		}
		for at, x := range got[a] {
			y := got[b][at]
			if x.n != y.n || x.n > 0 && !(near(x.low, y.low) && near(x.high, y.high) && near(x.by, y.by)) {
				return false
			}
		}
		return true
	}
	if alike(0, 1, took, took) {
		differs("the times in ", func(below float64) bool { return alike(0, 2, below, loose) })
		return true
	}
	// Random times. They have to stay where the old seed puts them, and on the same
	// side of the moment it ran.
	var all [3]bounds
	for i, groups := range got {
		all[i] = bounds{low: math.Inf(1), high: math.Inf(-1)}
		for _, g := range groups {
			if g.n > 0 {
				all[i].n += g.n
				all[i].low, all[i].high = min(all[i].low, g.low-ends[i]), max(all[i].high, g.high-ends[i])
			}
		}
	}
	a, b, is := all[0], all[1], all[2]
	differs("the random times in ", func(below float64) bool {
		return within(a, b, is, below, loose) && (is.high <= loose || max(a.high, b.high) > took) && (is.low >= -below || min(a.low, b.low) < -took)
	})
	return true
}

// within is whether random values stay in the range that both old runs show. The
// range of a few values is known badly, so it gets a little more on both ends, and what
// the caller allows for below and above.
func within(a, b, is bounds, below, above float64) bool {
	if is.n == 0 && min(a.n, b.n) > 0 {
		return false
	}
	low, high, n := min(a.low, b.low), max(a.high, b.high), float64(max(1, min(a.n, b.n)))
	room := (high - low) * min(0.1, 10/n)
	if !near(float64(a.n), float64(is.n), math.Abs(float64(a.n-b.n))*2) {
		return false
	}
	return is.n == 0 || is.low >= low-room-below && is.high <= high+room+above
}

// kindOf is what a column holds beside the values themselves: how long they are, or how
// large, and a list of hashes: of the different values, or of the tokens in a text.
type kindOf struct {
	size, value   bounds
	values, signs []int64
}

func readKind(rows pgx.Rows) (k kindOf, err error) {
	for rows.Next() {
		err = rows.Scan(&k.size.n, &k.size.low, &k.size.high, &k.value.low, &k.value.high, &k.values, &k.signs)
	}
	k.value.n = k.size.n
	return k, err
}

// kinds compares what is new in every run by its kind.
func (c *seedComparison) kinds(ctx context.Context, t *seededTable, col *seededColumn) bool {
	q := quoted(col.name)
	value, values := "0::float8", "SELECT v h FROM x"
	switch col.kind {
	case "integer", "number":
		value = "v::numeric::float8"
	case "text":
		values = "SELECT af_m[1] h FROM x,regexp_matches(v,'(" + anID + "|" + aToken + ")','g') af_m"
	}
	// money is written with its currency.
	text := q + "::text"
	if col.kind == "number" {
		text = q + "::numeric::text"
	}
	// A time is written without its last zeros, so its length is chance.
	const long = `length(regexp_replace(v,'(\d\d:\d\d:\d\d)\.\d+','\1','g'))`
	got, ok := ask(ctx, c, t.name, fmt.Sprintf(`WITH x AS MATERIALIZED (SELECT %s v FROM ONLY %s WHERE %s IS NOT NULL AND %s)
 SELECT count(*),coalesce(min(%[5]s),0)::float8,coalesce(max(%[5]s),0)::float8,coalesce(min(%[6]s),0),coalesce(max(%[6]s),0),
 (SELECT coalesce(array_agg(h ORDER BY h),'{}') FROM (SELECT DISTINCT hashtextextended(h,0) h FROM (%[7]s) l ORDER BY 1 LIMIT %[8]d) l),
 (SELECT coalesce(array_agg(DISTINCT sign(%[6]s)::int8 ORDER BY sign(%[6]s)::int8),'{}') FROM x) FROM x`,
		text, t.name, q, written, long, value, values, listed), readKind)
	if !ok {
		return false
	}
	if col.kind == "text" && max(len(got[0].values), len(got[1].values), len(got[2].values)) >= listed {
		return c.unread("%s.%s holds too many values to compare", t.name, col.name)
	}
	if !sameKind(got[0], got[1], got[2], col.kind) {
		c.differs(t, "the kind of values in "+col.name)
	}
	return true
}

func sameKind(a, b, is kindOf, kind string) bool {
	number := kind == "integer" || kind == "number"
	if !number && !within(a.size, b.size, is.size, 0, 0) {
		return false
	}
	if kind == "text" {
		return kept(a.values, b.values, is.values)
	}
	if number && (!within(a.value, b.value, is.value, 0, 0) || !known(a.signs, b.signs, is.signs)) {
		return false
	}
	shared := 0
	for _, v := range a.values {
		if _, ok := slices.BinarySearch(b.values, v); ok {
			shared++
		}
	}
	few := min(len(a.values), len(b.values))
	if shared > 0 && shared*2 >= few && (!number || few <= 20) {
		// Chosen from a list, as a state is. Another value is another meaning.
		return known(a.values, b.values, is.values)
	}
	return number || is.size.n == 0
}

// kept is whether is has all that both lists have. A token that two old runs share is
// not new in every run, so it says something.
func kept(a, b, is []int64) bool {
	for _, v := range a {
		_, inB := slices.BinarySearch(b, v)
		_, inIs := slices.BinarySearch(is, v)
		if inB && !inIs {
			return false
		}
	}
	return true
}

// known is whether all of is are in one of the two lists.
func known(a, b, is []int64) bool {
	return !slices.ContainsFunc(is, func(v int64) bool {
		_, inA := slices.BinarySearch(a, v)
		_, inB := slices.BinarySearch(b, v)
		return !inA && !inB
	})
}

// ties compares which rows share a value, in one table and between tables, without a
// look at the value itself. So a comment that belongs to another person is seen
// although every id is new. It needs no foreign key.
func (c *seedComparison) ties(ctx context.Context, tables []*seededTable) bool {
	var groups []string
	for i, t := range tables {
		for j, col := range t.columns {
			if !col.varies || col.kind == "number" {
				continue
			}
			q := quoted(col.name)
			if col.kind == "time" {
				q = "(" + q + " IS NULL)"
			}
			got, ok := ask(ctx, c, t.name, fmt.Sprintf(`SELECT concat(sum(hashtextextended(concat(n,':',s),0))) FROM
 (SELECT CASE WHEN %s IS NULL THEN 0 ELSE 1 END n,sum(%s) s FROM ONLY %s GROUP BY %[1]s) g`, q, t.fixed, t.name), texts)
			if !ok {
				return false
			}
			if col.ties = got[0][0] == got[1][0]; !col.ties {
				continue
			}
			if got[2][0] != got[0][0] {
				c.differs(t, "which rows share a value in "+col.name)
			}
			// Small numbers of two tables are equal by chance. For them keys asks.
			if col.kind == "text" {
				groups = append(groups, fmt.Sprintf(`SELECT %s::text v,hashtextextended(concat('%d.%d:',sum(%s)),0) s FROM ONLY %s WHERE %[1]s IS NOT NULL GROUP BY 1`, q, i, j, t.fixed, t.name))
			}
		}
	}
	if len(groups) < 2 {
		return true
	}
	got, ok := ask(ctx, c, "what belongs together", `SELECT concat(sum(hashtextextended(s::text,0))) FROM (SELECT sum(s) s FROM (`+strings.Join(groups, " UNION ALL ")+`) o GROUP BY v) g`, texts)
	switch {
	case !ok:
		return false
	case got[0][0] != got[1][0]:
		return c.unread("two runs of the old command did not tie the same rows together")
	case got[0][0] != got[2][0]:
		c.out.Differs = append(c.out.Differs, "which rows belong together")
	}
	return true
}

// keys compares, for each foreign key, the row it stands in with the row it points to.
func (c *seedComparison) keys(ctx context.Context, tables []*seededTable) {
	byOID := map[uint32]*seededTable{}
	for _, t := range tables {
		byOID[t.oid] = t
	}
	rows, err := c.tx[0].Query(ctx, `SELECT conrelid,confrelid,(SELECT string_agg(format('a.%I=b.%I',x.attname,y.attname),' AND ')
 FROM unnest(conkey,confkey) k(f,t) JOIN pg_attribute x ON x.attrelid=conrelid AND x.attnum=k.f JOIN pg_attribute y ON y.attrelid=confrelid AND y.attnum=k.t)
 FROM pg_constraint WHERE contype='f' ORDER BY oid`)
	if err != nil {
		c.unread("the foreign keys could not be read")
		return
	}
	type key struct {
		from, to uint32
		on       string
	}
	keys, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (k key, err error) { return k, r.Scan(&k.from, &k.to, &k.on) })
	if err != nil {
		c.unread("the foreign keys could not be read")
		return
	}
	for _, k := range keys {
		from, to := byOID[k.from], byOID[k.to]
		if from == nil || to == nil {
			continue // a partitioned table, whose parts have keys of their own
		}
		got, ok := ask(ctx, c, from.name, fmt.Sprintf(`SELECT concat(count(*),':',sum(hashtextextended(concat(a.af_row,':',b.af_row),0))) FROM
 (SELECT *,%s af_row FROM ONLY %s) a JOIN (SELECT *,%s af_row FROM ONLY %s) b ON %s`, from.fixed, from.name, to.fixed, to.name, k.on), texts)
		if !ok {
			return
		}
		// A key that chance sets says nothing. Whose it is was random before.
		if got[0][0] == got[1][0] && got[2][0] != got[0][0] {
			c.differs(from, "which row of "+to.name+" belongs to a row")
		}
	}
}
