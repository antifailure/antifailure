package env

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// typingRule tells the runner whether a test user's name, password or code may be
// typed at a host outside the application. A hosted sign in page is such a host.
//
// The first rule whose pattern fits decides, and a host that none fits is refused. An
// egress default of allow is not enough: letting a service call anywhere does not say
// that a password belongs there.
type typingRule struct {
	// Host is an anchored pattern over host:port, in lower case. It is compiled here
	// so that the runner never has to know what a star means.
	Host  string `json:"host"`
	Allow bool   `json:"allow"`
}

// typingRules are the egress rules that could decide a form that is sent, in the
// order the policy tries them. The sidecar still decides what really leaves.
func typingRules(m *schema.Manifest) []typingRule {
	if m == nil {
		return nil
	}
	eng, err := policy.NewForManifest(m)
	if err != nil {
		// The environment did not start with such rules, so there is nothing to allow.
		return nil
	}
	var out []typingRule
	for _, r := range eng.Rules() {
		allow := r.Mode == schema.ModeAllow
		if !sendsForms(r.Methods) || (!allow && len(r.Paths) > 0) {
			continue
		}
		out = append(out, typingRule{Host: hostPattern(r.Host), Allow: allow})
	}
	return out
}

func sendsForms(methods []string) bool {
	if len(methods) == 0 {
		return true
	}
	for _, m := range methods {
		if m == "*" || strings.EqualFold(m, "POST") {
			return true
		}
	}
	return false
}

// hostPattern writes a rule's host as the policy reads it: a leading star is one or
// more labels, any other star is exactly one, and no port means every port.
func hostPattern(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	port := `\d+`
	if i := strings.LastIndexByte(host, ':'); i >= 0 && strings.Count(host, ":") == 1 {
		if n, err := strconv.Atoi(host[i+1:]); err == nil {
			host, port = host[:i], strconv.Itoa(n)
		}
	}
	host = strings.TrimSuffix(host, ".")
	if host == "*" {
		return `^.+:` + port + `$`
	}
	prefix := ""
	if rest, ok := strings.CutPrefix(host, "*."); ok {
		prefix, host = `(?:[^.:]+\.)+`, rest
	}
	return `^` + prefix + strings.ReplaceAll(regexp.QuoteMeta(host), `\*`, `[^.:]+`) + `:` + port + `$`
}
