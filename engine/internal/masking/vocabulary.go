package masking

import (
	"context"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata" // zone names must resolve on a machine with no zoneinfo, or no zone is ever a member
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

// vocabularyEvidence is the proof a column is a vocabulary column: every
// distinct value sampled from it is a member of the set its name stands for. A
// column with no values, a sample that failed, or one value outside the set is
// no proof, and the column is treated like any other text column nobody
// classified. The reason it returns names the set and never a value.
func vocabularyEvidence(p CheckProber, t Table, c ColumnInfo, kind string) (string, bool) {
	values, err := p.Sample(context.Background(), t, c, 200)
	if err != nil || len(values) == 0 {
		return "", false
	}
	for _, v := range values {
		if v == nil || !vocabularyMember(kind, *v) {
			return "", false
		}
	}
	return "Every sampled value is a " + kind + " from its standard set, which the application parses, " +
		"so a generated value would not be a member; a " + kind + " names a convention, not a person.", true
}

var bcp47 = regexp.MustCompile(`^[A-Za-z]{2,3}([-_][A-Za-z0-9]{2,8})*$`)

func vocabularyMember(kind, v string) bool {
	switch kind {
	case "time zone":
		if v == "" || v == "Local" {
			return false
		}
		_, err := time.LoadLocation(v)
		return err == nil
	case "locale":
		return bcp47.MatchString(v)
	case "currency":
		return iso4217[oneCase(v)]
	case "country code":
		return iso3166[oneCase(v)]
	}
	return false
}

// oneCase is a code in the capitals its standard uses. Payment services write
// usd and us. A mix such as Usd is no known way to write one and stays as it is.
func oneCase(v string) string {
	if v == strings.ToLower(v) {
		return strings.ToUpper(v)
	}
	return v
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
