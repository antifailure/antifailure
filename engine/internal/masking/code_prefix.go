package masking

import (
	"context"
	"fmt"
	"strings"
)

// An unrecognized prefix stays masked. Even a single shared word can
// name a diagnosis or a charge.
const prefixWords = "po inv ord so tkt job sku ref tx"
const prefixWhy = " The shared letter prefix stays."

var businessPrefixes = setOf(prefixWords)
var codeNames = setOf(prefixWords + " code number no id serial reference")

func businessPrefix(prefix string) bool {
	word := strings.ToLower(prefix)
	return businessPrefixes[word] && !privateWords[word] && !privateSubjects[word] &&
		(prefix == word || prefix == strings.ToUpper(word))
}

func prefixEvidence(p CheckProber, a *Assignment) bool {
	t, c := a.Table, a.Column
	if a.sampledPrefix == "" || privateVocabulary(t, c) || !knownName(c.Name, codeNames) {
		return false
	}
	// Read one character beyond the longest code. An absent prefix counts
	// as ''. Only a non-code yields NULL. Mixed case also vetoes the proof.
	query := fmt.Sprintf(`SELECT 1 FROM (
 SELECT pg_catalog.substring(pg_catalog.left(%[1]s::text, 27) COLLATE pg_catalog."C", $2::text) AS prefix
 FROM %[2]s WHERE %[1]s::text COLLATE pg_catalog."C" <> ''
   AND EXISTS (SELECT FROM pg_catalog.pg_class WHERE oid = $1::text::regclass
               AND relkind IN ('r','p') AND NOT pg_catalog.row_security_active(oid))
) codes
HAVING bool_and(prefix = $3::text)
   AND (count(*) - count(prefix)) * 100 <= count(*) * %[3]d`,
		quoteIdent(c.Name), alone(t)+t.Qualified(), maxNonCodePercent)
	rows := a.columnEvidence(p, query, []byte(t.Qualified()), []byte(`^([A-Za-z]{0,6})`+codeTail), []byte(a.sampledPrefix))
	return len(rows) == 1
}

// Decide on the final links, while each cascading child still has its
// own assignment. One missing proof rules out the whole chain.
func (rs *RuleSet) keepCodePrefixes(out []Assignment) {
	shared := map[string]string{}
	for i := range out {
		a := &out[i]
		if a.Transform != shapeRemap {
			continue
		}
		prefix, seen := shared[a.Link]
		if a.savedShape || !candidate(*a) || seen && prefix != a.sampledPrefix || !prefixEvidence(rs.prober, a) {
			shared[a.Link] = ""
			continue
		}
		a.codePrefix = a.sampledPrefix
		// The earlier probe only proved the ordinary shape mapping.
		if a.ChecksProven || a.Column.Domain {
			checks := a.Table.ChecksOn(a.Column.Name)
			if len(checks) == 0 {
				checks = domainCheck(a.Column)
			}
			winner, _, _ := proveChecks(context.Background(), rs.prober, *a, canonical(a.Table, a.Column), checks, rs.probeKey)
			if winner != shapeRemap {
				a.codePrefix = ""
			}
		}
		shared[a.Link] = a.codePrefix
	}
	for i := range out {
		a := &out[i]
		a.sampledPrefix = ""
		if a.Transform == shapeRemap {
			a.codePrefix = shared[a.Link]
		}
	}
}
