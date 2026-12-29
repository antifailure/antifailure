package masking

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata" // zone names must resolve on a machine with no zoneinfo, or no zone is ever a member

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

// Older drafts wrote the sample verdict as a permanent preserve rule.
// Recognize only the exact generated reason on a matching vocabulary.
// A person's own decision, including a new reason, still wins.
func sampledVocabularyRule(r Rule) bool {
	if r.Transform != PreserveTransform || r.Table == "" || r.Type != "" || r.Link != "" {
		return false
	}
	kind := vocabularyKind(r.Column)
	return kind != "" && r.Why == "Every sampled value is a "+kind+" from its standard set, which the application parses, "+
		"so a generated value would not be a member; a "+kind+" names a convention, not a person."
}

// A sample can disprove membership, but only the database can prove it.
// Compare text byte for byte, even for citext and case-insensitive indexes.
// A row policy that hides part of the table also invalidates the proof.
func vocabularyEvidence(p CheckProber, t Table, c ColumnInfo, kind string) (string, bool) {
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
		if err != nil || len(rows) != 1 {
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
		if err != nil || len(values) == 0 || len(values) > limit {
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
