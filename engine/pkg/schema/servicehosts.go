package schema

import (
	"net/url"
	"strings"
)

// AddressHost reads only the authority of a URL or host:port setting.
// Plain option values and names in paths or query strings are not links.
func AddressHost(value string) string {
	if !strings.Contains(value, "://") {
		if !strings.Contains(value, ":") {
			return ""
		}
		value = "//" + value
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme == "" && u.Port() == "" {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
}
