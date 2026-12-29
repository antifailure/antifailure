package masking

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // zone names must resolve on a machine with no zoneinfo, or no zone is ever a member

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/text/language"
)

// detectSupabase reports whether a catalog is a Supabase project's: it has
// auth.users and either auth.identities or storage.buckets. The preset names
// Supabase's own tables, and a database that is not one has no business being
// matched against it.
func detectSupabase(tables []Table) bool {
	has := map[string]bool{}
	for _, t := range tables {
		has[t.Schema+"."+t.Name] = true
	}
	return has["auth.users"] && (has["auth.identities"] || has["storage.buckets"])
}

// vocabularyKind says which fixed vocabulary a well known column name stands
// for, or "". Exact names only: a glob such as *_country_code is a guess, and a
// name is never proof, so this only decides whether to look at the data.
func vocabularyKind(column string) string {
	switch strings.ToLower(column) {
	case "timezone", "time_zone", "tz":
		return "time zone"
	case "locale":
		return "locale"
	case "currency", "currency_code":
		return "currency"
	case "country_code":
		return "country code"
	}
	return ""
}

const ordinaryWhy = "Every value is an ordinary word such as a state or a type."

// Older drafts wrote the sample verdict as a permanent preserve rule.
// Recognize only the exact generated reason on a matching vocabulary.
// A person's own decision, including a new reason, still wins.
func draftedVocabularyRule(r Rule) bool {
	if r.Transform != PreserveTransform || r.Table == "" || r.Column == "" || r.Type != "" || r.Link != "" {
		return false
	}
	if r.Why == ordinaryWhy && !strings.ContainsAny(r.Table+r.Column, "*?") {
		return true
	}
	kind := vocabularyKind(r.Column)
	return kind != "" && r.Why == "Every sampled value is a "+kind+" from its standard set, which the application parses, "+
		"so a generated value would not be a member; a "+kind+" names a convention, not a person."
}

// A status can describe a patient. Check the subject as well as
// the column heading, including plurals such as patients.
var privateSubjects = setOf(`patient hospital clinic doctor nurse debt loan arrears bankruptcy
foreclosure creditworthiness delinquency defaulted family spouse death deceased crime arrest
prison conviction belief vote election dismissal
depression anxiety cancer tumor psychiatric psychiatry psychology stress pain
glucose cholesterol alcohol addiction substance probation parole custody risk
password passwd passphrase pwd credential secret token apikey security answer`)

// Stems find the other forms of a word, such as bankruptcies.
var privateStems = strings.Fields(`bankrupt foreclos delinquen psych depress diagnos addict immigra crimin suicid debt loan arrest`)

// Postgres folds unquoted names together. A digit makes even a short
// term like cd4 distinctive. Short prefixes alone can mislead (bloodhound).
func foldedPrivate(name string, vocabulary bool) bool {
	for word := range privateWords {
		if !vocabulary && word == "origin" && strings.Contains(name, "original") {
			continue
		}
		if strings.Contains(name, word) && (len(word) >= 6 || strings.ContainsAny(word, "0123456789")) ||
			vocabulary && len(word) >= 4 && strings.HasPrefix(name, word) {
			return true
		}
	}
	if !vocabulary {
		return false
	}
	for word := range privateSubjects {
		if len(word) >= 6 && strings.Contains(name, word) || len(word) >= 4 && strings.HasPrefix(name, word) {
			return true
		}
	}
	return slices.ContainsFunc(privateStems, func(stem string) bool { return strings.Contains(name, stem) })
}

func ordinaryColumn(t Table, c, cc ColumnInfo) bool {
	if !plainText(t, c, cc) || c.Generated || c.Enum || c.partitionKey ||
		inUnique(c) || hasColumn(t.PrimaryKey, c.Name) || c.ForeignKey != "" {
		return false
	}
	return !privateVocabulary(t, c) && knownColumnName(c.Name)
}

func privateVocabulary(t Table, c ColumnInfo) bool {
	// A custom type can print something quite different from what it stores.
	if c.Type == "USER-DEFINED" && bareTypeName(c.SQLType) != "citext" && bareTypeName(c.DomainBase) != "citext" {
		return true
	}
	return tableSubject(t, nil).private || privateVocabularyName(c.Name) || privateVocabularyType(c)
}

func privateVocabularyType(c ColumnInfo) bool {
	return (c.Domain || c.Enum) && privateVocabularyName(c.SQLType) || c.Domain && !knownColumnName(c.SQLType)
}

func privateVocabularyName(name string) bool {
	normalized := snakeName(name)
	if privateTextName(name) || strings.Contains(strings.ReplaceAll(normalized, "_", ""), "credit") {
		return true
	}
	for _, word := range strings.FieldsFunc(normalized, func(r rune) bool { return r < 'a' || r > 'z' }) {
		singular := singularize(word)
		if privateSubjects[word] || privateSubjects[singular] || privateWords[singular] || foldedPrivate(word, true) {
			return true
		}
	}
	return false
}

// A sample can disprove membership, but only the database can prove it.
// Compare text byte for byte, even for citext and case-insensitive indexes.
// A row policy that hides part of the table also invalidates the proof.
func vocabularyEvidence(p CheckProber, a *Assignment, kind string) (string, bool) {
	t, c := a.Table, a.Column
	db, ok := p.(*postgresProber)
	if !ok || db == nil || db.conn == nil {
		return "", false
	}
	ctx := context.Background()
	from, col := alone(t)+t.Qualified(), quoteIdent(c.Name)
	switch kind {
	case "country code", "currency":
		codes := iso3166
		if kind == "currency" {
			codes = iso4217
		}
		allowed := make([]string, 0, 2*len(codes))
		for code := range codes {
			allowed = append(allowed, code, strings.ToLower(code))
		}
		// Return only a constant, never the value that failed the test.
		query := fmt.Sprintf(`SELECT 'ok'::text
 WHERE NOT pg_catalog.row_security_active($2::text::regclass)
   AND EXISTS (SELECT FROM %[1]s WHERE %[2]s IS NOT NULL)
   AND NOT EXISTS (SELECT FROM %[1]s WHERE %[2]s IS NOT NULL
                   AND %[2]s::text COLLATE "C" <> ALL($1::text[]))`, from, col)
		rows, err := db.sampleValues(ctx, query, 2, false, allowed, t.Qualified())
		if a.readFailed(err) || len(rows) != 1 {
			return "", false
		}
	case "time zone", "locale":
		// One extra distinct value distinguishes exactly 2,000 from a
		// truncated result. Bound the size of each value read into Go too.
		const limit = 2000
		query := fmt.Sprintf(`SELECT DISTINCT left(%s::text, 256) COLLATE "C"
 FROM %s WHERE %s IS NOT NULL AND NOT pg_catalog.row_security_active($1::text::regclass)
 LIMIT %d`, col, from, col, limit+1)
		values, err := db.sampleValues(ctx, query, limit+1, false, t.Qualified())
		if a.readFailed(err) || len(values) == 0 || len(values) > limit {
			return "", false
		}
		for _, v := range values {
			if v == nil || len(*v) >= 256 || !vocabularyMember(kind, *v) {
				return "", false
			}
		}
	default:
		return "", false
	}
	return "Every non-null value is a standard " + kind + ".", true
}

func (a *Assignment) readFailed(err error) bool {
	if err == nil {
		return false
	}
	if sqlState(err) == "SQLSTATE 57014" || errors.Is(err, errStatementTimeout) || errors.Is(err, context.DeadlineExceeded) {
		a.readTimedOut = true
	}
	return true
}

// Run the proof in one read-only round trip. Never join a caller's
// transaction or put a failed query or its values in a message.
func (a *Assignment) columnEvidence(p CheckProber, query string, args ...[]byte) [][][]byte {
	db, ok := p.(*postgresProber)
	if !ok || db == nil || db.conn == nil || db.timeout.Milliseconds() < 1 {
		return nil
	}
	conn := db.conn.PgConn()
	if conn.TxStatus() != 'I' {
		return nil
	}
	var batch pgconn.Batch
	ms := []byte(fmt.Sprint(db.timeout.Milliseconds()))
	batch.ExecParams(`SELECT pg_catalog.set_config('transaction_read_only', 'on', true),
 pg_catalog.set_config('statement_timeout', $1, true)`, [][]byte{ms}, nil, nil, nil)
	batch.ExecParams(query, args, nil, nil, nil)
	results, err := conn.ExecBatch(context.Background(), &batch).ReadAll()
	if a.readFailed(err) || len(results) != 2 || a.readFailed(results[0].Err) || a.readFailed(results[1].Err) {
		return nil
	}
	return results[1].Rows
}

func ordinaryEvidence(p CheckProber, a *Assignment, cc ColumnInfo) bool {
	t, c := a.Table, a.Column
	if !ordinaryColumn(t, c, cc) {
		return false
	}
	const limit = 60
	query := fmt.Sprintf(`SELECT DISTINCT pg_catalog.left(%[1]s::text, 256) COLLATE pg_catalog."C"
 FROM %[2]s WHERE %[1]s IS NOT NULL
   AND EXISTS (SELECT FROM pg_catalog.pg_class WHERE oid = $1::text::regclass
               AND relkind IN ('r','p') AND NOT pg_catalog.row_security_active(oid))
 LIMIT %[3]d`, quoteIdent(c.Name), alone(t)+t.Qualified(), limit+1)
	rows := a.columnEvidence(p, query, []byte(t.Qualified()))
	if len(rows) == 0 || len(rows) > limit {
		return false
	}
	words := wordsForColumn(c.Name)
	subject := tableSubject(t, nil)
	for _, row := range rows {
		if len(row) != 1 || row[0] == nil || !ordinaryForRow(subject, string(row[0]), words) {
			return false
		}
	}
	return true
}

func ordinaryForRow(s vocabularySubject, value string, words map[string]bool) bool {
	if s.person && strings.Contains(strings.ToLower(value), "failed") {
		return false
	}
	return ordinaryValue(value, words)
}

// Check the spelling before folding case. An accent, an extra separator
// or a non-ASCII lookalike must never disappear in normalization.
var ordinaryForm = regexp.MustCompile(`^[A-Za-z]+([ ._-][A-Za-z]+){0,2}$`)

func ordinaryValue(v string, words map[string]bool) bool {
	return v == "" || len(v) <= 40 && ordinaryForm.MatchString(v) && ordinarySequence(v, 3, words)
}

// Try a capital as a boundary only after a complete word. This admits
// mixed case within a word and acronyms such as APIRequest.
func ordinarySequence(s string, left int, words map[string]bool) bool {
	lower := strings.ToLower(s)
	if words[lower] {
		return true
	}
	if left == 1 {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isASCIILetter(s[i]) {
			return words[lower[:i]] && ordinarySequence(s[i+1:], left-1, words)
		}
		if s[i] >= 'A' && s[i] <= 'Z' && words[lower[:i]] && ordinarySequence(s[i:], left-1, words) {
			return true
		}
	}
	return false
}

// Accept the common language, script and region forms. A personal name
// must not be accepted as a free-form variant after a language code.
var localeForm = regexp.MustCompile(`^[A-Za-z]{2,3}([-_][A-Za-z]{4})?([-_]([A-Za-z]{2}|[0-9]{3}))?$`)

func vocabularyMember(kind, v string) bool {
	switch kind {
	case "time zone":
		if v == "" || v == "Local" {
			return false
		}
		_, err := time.LoadLocation(v)
		return err == nil
	case "locale":
		if !localeForm.MatchString(v) {
			return false
		}
		tag := strings.ReplaceAll(v, "_", "-")
		base, _, _ := strings.Cut(strings.ToLower(tag), "-")
		// Some registered three-letter codes are also sensitive words.
		// Reserved, unknown and unspecified languages are not evidence.
		if privateWords[base] || base >= "qaa" && base <= "qtz" && len(base) == 3 {
			return false
		}
		switch base {
		case "und", "mul", "mis", "zxx":
			return false
		}
		_, err := language.Parse(tag)
		return err == nil
	}
	return false
}

var iso4217 = setOf(`AED AFN ALL AMD ANG AOA ARS AUD AWG AZN BAM BBD BDT BGN BHD BIF BMD BND BOB BRL BSD BTN BWP BYN BZD
CAD CDF CHF CLP CNY COP CRC CUP CVE CZK DJF DKK DOP DZD EGP ERN ETB EUR FJD FKP GBP GEL GHS GIP GMD GNF GTQ GYD HKD HNL
HTG HUF IDR ILS INR IQD IRR ISK JMD JOD JPY KES KGS KHR KMF KPW KRW KWD KYD KZT LAK LBP LKR LRD LSL LYD MAD MDL MGA MKD
MMK MNT MOP MRU MUR MVR MWK MXN MYR MZN NAD NGN NIO NOK NPR NZD OMR PAB PEN PGK PHP PKR PLN PYG QAR RON RSD RUB RWF SAR
SBD SCR SDG SEK SGD SHP SLE SOS SRD SSP STN SVC SYP SZL THB TJS TMT TND TOP TRY TTD TWD TZS UAH UGX USD UYU UZS VES VND
VUV WST XAF XCD XOF XPF YER ZAR ZMW ZWL`)

var iso3166 = setOf(`AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT BV
BW BY BZ CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ DE DJ DK DM DO DZ EC EE EG EH ER ES ET FI FJ FK FM FO FR
GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW GY HK HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM JO JP KE KG
KH KI KM KN KP KR KW KY KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV MW MX
MY MZ NA NC NE NF NG NI NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RU RW SA SB SC SD SE SG
SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG TH TJ TK TL TM TN TO TR TT TV TW TZ UA UG UM US UY UZ VA VC VE VG
VI VN VU WF WS YE YT ZA ZM ZW`)

func setOf(words string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(words) {
		out[w] = true
	}
	return out
}

// supabaseUncarried reports whether a table is one Supabase creates on every
// branch in a schema this tool leaves alone, and whose production rows the
// golden does not copy. Only auth.users and auth.identities travel (see
// carriedPlatformTables in the Supabase provider), so every other table of the
// auth, storage and realtime schemas holds only what the branch itself made.
//
// pg_net and the functions schema are not in this list on purpose: they carry
// request headers and webhook payloads, and nothing here vouches for them.
func supabaseUncarried(t Table) bool {
	switch t.Schema {
	case "storage", "realtime":
		return true
	case "auth":
		return t.Name != "users" && t.Name != "identities"
	}
	return false
}

// platformTableWhy is the reason on every column of such a table.
const platformTableWhy = "Supabase creates this table on every branch and the golden does not copy production's rows into it, so it holds nothing of production's. Left as the branch made it; a golden refresh compares the table before and after the copy, and if the copy changed it the rules apply to it."
