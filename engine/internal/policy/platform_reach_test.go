package policy

import (
	"net"
	"strings"
	"testing"

	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/stretchr/testify/require"
)

func TestPlatformHostReach_TableOfPatterns(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		host     string
		platform string
		wildcard bool
		ok       bool
	}{
		{"wildcard under supabase.co", "*.supabase.co", "supabase", true, true},
		{"wildcard under supabase.in", "*.supabase.in", "supabase", true, true},
		{"wildcard on a nested storage domain", "*.storage.supabase.co", "supabase", true, true},
		{"wildcard under shared supabase.com", "*.supabase.com", "supabase", true, true},
		{"exact project host", "abcdefghijklmnopqrst.supabase.co", "supabase", false, true},
		{"exact project database host", "db.abcdefghijklmnopqrst.supabase.co", "supabase", false, true},
		{"exact pooler host under shared domain", "aws-0-eu.pooler.supabase.com", "supabase", false, true},
		{"mixed case wildcard", "*.Supabase.CO", "supabase", true, true},
		{"mixed case exact host", "AbcdefGhijklmnopqrst.SUPABASE.in", "supabase", false, true},
		{"surrounding space is ignored", "  *.supabase.co  ", "supabase", true, true},
		{"longer name is not under the suffix", "notsupabase.co", "", false, false},
		{"wildcard on a longer name", "*.notsupabase.co", "", true, false},
		{"wildcard on a longer name in .in", "*.notsupabase.in", "", true, false},
		{"the domain itself is not under itself", "supabase.co", "", false, false},
		{"the wildcard alone", "*", "supabase", true, true},
		{"unrelated domain", "*.example.com", "", true, false},
		{"empty host", "", "", false, false},
	}
	for _, tc := range cases {
		platform, wildcard, ok := PlatformHostReach(tc.host)
		require.Equal(t, tc.ok, ok, tc.name)
		require.Equal(t, tc.platform, platform, tc.name)
		require.Equal(t, tc.wildcard, wildcard, tc.name)
	}
}

func TestPlatformHostReach_ReportsTheWildcardOnlyForTheStarDot(t *testing.T) {
	t.Parallel()
	_, wildcard, ok := PlatformHostReach("*supabase.co")
	require.False(t, ok, "a star without a dot is not under the suffix")
	require.False(t, wildcard, "a star without a dot is not a wildcard")
}

func TestPlatformProjectHost_OnlyAnExactProjectHostCounts(t *testing.T) {
	t.Parallel()
	for _, host := range []string{
		"abcdefghijklmnopqrst.supabase.co",
		"db.abcdefghijklmnopqrst.supabase.co",
		"ABCDEFGHIJKLMNOPQRST.Supabase.IN",
	} {
		platform, ok := PlatformProjectHost(host)
		require.True(t, ok, host)
		require.Equal(t, "supabase", platform, host)
	}
	for _, host := range []string{
		"*.supabase.co",
		"*.supabase.com",
		"aws-0-eu.pooler.supabase.com",
		"supabase.co",
		"notsupabase.co",
		"example.com",
		"",
	} {
		_, ok := PlatformProjectHost(host)
		require.False(t, ok, host)
	}
}

// TestPlatformHostReach_AgreesWithTheMatcher verifies that PlatformHostReach
// returns the same platform/wildcard/ok as the real matcher would allow.
func TestPlatformHostReach_AgreesWithTheMatcher(t *testing.T) {
	t.Parallel()

	// Probe hosts that represent real Supabase project hosts.
	probeHosts := []string{
		"aaaaaaaaaaaaaaaaaaaa.supabase.co",
		"bbbbbbbbbbbbbbbbbbbb.supabase.co",
		"x.aaaaaaaaaaaaaaaaaaaa.supabase.co",
		"db.aaaaaaaaaaaaaaaaaaaa.supabase.co",
		"aaaaaaaaaaaaaaaaaaaa.storage.supabase.co",
		"aaaaaaaaaaaaaaaaaaaa.supabase.in",
		"bbbbbbbbbbbbbbbbbbbb.supabase.in",
		"pooler.supabase.com",
		"api.supabase.com",
		"example.com",
		// Additional probes for specific patterns
		"xxx.db.supabase.co",               // for *.db.supabase.co
		"ref.supabase.co",                  // for exact project host
		"abcdefghijklmnopqrst.supabase.co", // for exact project host with port
		"aaaaaaaaaaaaaaaaaaaa.functions.supabase.co",
	}

	cases := []struct {
		name         string
		pattern      string
		wantPlatform string
		wantWildcard bool
		wantOK       bool
	}{
		{"wildcard supabase.co", "*.supabase.co", "supabase", true, true},
		{"wildcard supabase.co with port", "*.supabase.co:443", "supabase", true, true},
		{"wildcard supabase.co trailing dot", "*.supabase.co.", "supabase", true, true},
		{"wildcard uppercase", "*.SUPABASE.CO", "supabase", true, true},
		{"wildcard with padding", "  *.supabase.co  ", "supabase", true, true},
		{"wildcard supabase.co trailing dot with port", "*.supabase.co.:443", "supabase", true, true},
		{"star in middle label", "db.*.supabase.co", "supabase", true, true},
		{"star in middle label with port", "db.*.supabase.co:5432", "supabase", true, true},
		{"wildcard db.supabase.co", "*.db.supabase.co", "supabase", true, true},
		{"wildcard storage.supabase.co", "*.storage.supabase.co", "supabase", true, true},
		{"wildcard supabase.in", "*.supabase.in", "supabase", true, true},
		{"wildcard supabase.com", "*.supabase.com", "supabase", true, true},
		{"wildcard any co", "*.*.co", "supabase", true, true},
		{"wildcard supabase any", "*.supabase.*", "supabase", true, true},
		{"match all", "*", "supabase", true, true},
		{"wildcard com", "*.com", "supabase", true, true},
		{"exact project host", "ref.supabase.co", "supabase", false, true},
		{"exact project host with port", "abcdefghijklmnopqrst.supabase.co:443", "supabase", false, true},
		{"pooler host", "pooler.supabase.com", "supabase", false, true},
		{"unrelated domain", "example.com", "", false, false},
		{"wildcard unrelated", "*.example.com", "", true, false},
		{"lookalike domain", "notsupabase.co", "", false, false},
		{"wildcard lookalike", "*.notsupabase.co", "", true, false},
		{"IP address", "10.0.0.1", "", false, false},
		{"CIDR notation", "10.0.0.0/8", "", false, false},
		// New rows for additional wildcard forms
		{"wildcard functions.supabase.co", "*.functions.supabase.co", "supabase", true, true},
		{"star in project label", "ref.*.supabase.co", "supabase", true, true},
		{"double star", "*.*.supabase.co", "supabase", true, true},
		{"wildcard supabase.co with postgres port", "*.supabase.co:5432", "supabase", true, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Call PlatformHostReach
			platform, wildcard, ok := PlatformHostReach(tc.pattern)

			// Assert explicit expectations
			require.Equal(t, tc.wantOK, ok, "ok mismatch for %s", tc.name)
			require.Equal(t, tc.wantWildcard, wildcard, "wildcard mismatch for %s", tc.name)
			require.Equal(t, tc.wantPlatform, platform, "platform mismatch for %s", tc.name)

			// Build the real engine with this pattern as an allow rule
			eng, err := New(&schema.Egress{
				Default: schema.ModeBlock,
				Rules:   []schema.EgressRule{{Host: tc.pattern, Mode: schema.ModeAllow}},
			})
			if err != nil {
				// If compile fails, the matcher refuses the rule outright.
				// PlatformHostReach should return ok=false.
				require.False(t, ok, "compile failed but PlatformHostReach said ok=true for %s", tc.name)
				return
			}

			// Get the compiled rule's port for probe requests
			rulePort := 443
			if len(eng.rules) > 0 && eng.rules[0].port != 0 {
				rulePort = eng.rules[0].port
			}

			// Check each probe host against the matcher
			supabaseAllowed := 0
			totalAllowed := 0
			for _, probe := range probeHosts {
				d := eng.Evaluate(Request{Host: probe, Port: rulePort, TLS: true, Method: "GET", Path: "/"})
				if d.Allowed() {
					totalAllowed++
					if strings.HasSuffix(probe, ".supabase.co") ||
						strings.HasSuffix(probe, ".supabase.in") ||
						strings.HasSuffix(probe, ".supabase.com") {
						supabaseAllowed++
					}
				}
			}

			// Agreement checks derived from the engine, not from the table:
			// (1) if len(supabaseAllowed) > 0 then ok must be true
			if supabaseAllowed > 0 {
				require.True(t, ok, "engine allows Supabase hosts but PlatformHostReach returned ok=false for %s", tc.name)
			}

			// (2) if the compiled rule is not an exact host (hostExact == "") and len(supabaseAllowed) > 0 then wildcard must be true
			if len(eng.rules) > 0 && eng.rules[0].hostExact == "" && supabaseAllowed > 0 {
				require.True(t, wildcard, "engine allows Supabase hosts via non-exact rule but PlatformHostReach returned wildcard=false for %s", tc.name)
			}

			// (3) if ok && !wildcard then eng.rules[0].hostExact != "" and len(supabaseAllowed) <= 1
			if ok && !wildcard {
				require.NotEmpty(t, eng.rules, "ok=true wildcard=false but no compiled rules for %s", tc.name)
				require.NotEmpty(t, eng.rules[0].hostExact, "ok=true wildcard=false but rule is not an exact host for %s", tc.name)
				require.LessOrEqual(t, supabaseAllowed, 1, "ok=true wildcard=false but engine allows %d Supabase hosts for %s", supabaseAllowed, tc.name)
			}
		})
	}
}

// TestPlatformProjectHost_NormalizesAndRefusesStars verifies that
// PlatformProjectHost normalizes the host the same way the matcher does
// and refuses any pattern containing a star.
func TestPlatformProjectHost_NormalizesAndRefusesStars(t *testing.T) {
	t.Parallel()

	// These should be accepted (exact hosts under platform suffixes)
	acceptCases := []struct {
		name     string
		host     string
		platform string
	}{
		{"exact host with port", "REF.supabase.co:443", "supabase"},
		{"exact host with trailing dot", "ref.supabase.co.", "supabase"},
		{"mixed case", "ReF.Supabase.Co", "supabase"},
		{"exact host supabase.in", "ref.supabase.in", "supabase"},
		{"db host", "db.ref.supabase.co", "supabase"},
		{"storage host", "ref.storage.supabase.co", "supabase"},
		{"functions host", "ref.functions.supabase.co", "supabase"},
	}

	for _, tc := range acceptCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			platform, ok := PlatformProjectHost(tc.host)
			require.True(t, ok, "expected ok for %s: %s", tc.name, tc.host)
			require.Equal(t, tc.platform, platform, tc.name)
		})
	}

	// Shared domain should be rejected (not a project host)
	sharedCases := []string{
		"pooler.supabase.com",
		"aws-0-eu.pooler.supabase.com",
		"api.supabase.com",
	}
	for _, host := range sharedCases {
		t.Run("shared-"+host, func(t *testing.T) {
			t.Parallel()
			_, ok := PlatformProjectHost(host)
			require.False(t, ok, "shared domain %s should not be a project host", host)
		})
	}

	// Any starred form should be rejected
	starCases := []string{
		"*.supabase.co",
		"*.supabase.co:443",
		"*.supabase.in",
		"*.supabase.com",
		"*.storage.supabase.co",
		"db.*.supabase.co",
		"db.*.supabase.co:5432",
		"*.db.supabase.co",
		"*.*.co",
		"*.supabase.*",
		"*",
		"*.*",
	}
	for _, host := range starCases {
		t.Run("star-"+strings.ReplaceAll(host, "*", "star"), func(t *testing.T) {
			t.Parallel()
			_, ok := PlatformProjectHost(host)
			require.False(t, ok, "starred pattern %s should be rejected", host)
		})
	}
}

// TestSplitRuleHost_AgreesWithCompile verifies that splitRuleHost produces
// the same normalization as compile() for a variety of inputs.
func TestSplitRuleHost_AgreesWithCompile(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		input       string
		wantHost    string
		wantPort    int
		wantErr     bool
		errContains string
	}{
		{"simple host", "example.com", "example.com", 0, false, ""},
		{"host with port", "example.com:8443", "example.com", 8443, false, ""},
		{"uppercase", "EXAMPLE.COM", "example.com", 0, false, ""},
		{"with padding", "  example.com  ", "example.com", 0, false, ""},
		{"trailing dot", "example.com.", "example.com", 0, false, ""},
		{"trailing dot with port", "example.com.:8443", "example.com", 8443, false, ""},
		{"wildcard", "*.example.com", "*.example.com", 0, false, ""},
		{"wildcard with port", "*.example.com:443", "*.example.com", 443, false, ""},
		{"wildcard uppercase", "*.EXAMPLE.COM", "*.example.com", 0, false, ""},
		{"wildcard with padding", "  *.example.com  ", "*.example.com", 0, false, ""},
		{"star in middle", "api.*.example.com", "api.*.example.com", 0, false, ""},
		{"star in middle with port", "api.*.example.com:8443", "api.*.example.com", 8443, false, ""},
		{"empty", "", "", 0, true, "the host is empty"},
		{"user info", "user:pass@example.com", "", 0, true, "the host carries user information"},
		{"star dot only", "*.", "", 0, true, "a wildcard needs a domain after it"},
		{"star dot only with port", "*.:443", "", 0, true, "a wildcard needs a domain after it"},
		{"invalid port", "example.com:abc", "", 0, true, "the port"},
		{"port out of range", "example.com:70000", "", 0, true, "the port"},
		{"IP address", "10.0.0.1", "10.0.0.1", 0, false, ""},
		{"IP with port", "10.0.0.1:5432", "10.0.0.1", 5432, false, ""},
		{"CIDR", "10.0.0.0/8", "10.0.0.0/8", 0, false, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Test splitRuleHost
			host, port, err := splitRuleHost(tc.input)

			if tc.wantErr {
				require.Error(t, err, "expected error for %s", tc.name)
				if tc.errContains != "" {
					require.Contains(t, err.Error(), tc.errContains, tc.name)
				}
			} else {
				require.NoError(t, err, "unexpected error for %s: %v", tc.name, err)
				require.Equal(t, tc.wantHost, host, "host mismatch for %s", tc.name)
				require.Equal(t, tc.wantPort, port, "port mismatch for %s", tc.name)
			}

			// Test compile() produces the same host/port
			c, err := compile(schema.EgressRule{Host: tc.input}, 0)
			if tc.wantErr {
				require.Error(t, err, "compile expected error for %s", tc.name)
				if tc.errContains != "" {
					require.Contains(t, err.Error(), tc.errContains, tc.name)
				}
			} else {
				require.NoError(t, err, "compile unexpected error for %s: %v", tc.name, err)
				require.Equal(t, tc.wantPort, c.port, "compile port mismatch for %s", tc.name)
				// Check the appropriate compiled field based on pattern type
				if tc.wantHost == "*" {
					require.True(t, c.matchAll, "compile matchAll for %s", tc.name)
				} else if strings.HasPrefix(tc.wantHost, "*.") && !strings.Contains(tc.wantHost[2:], "*") {
					require.Equal(t, tc.wantHost[1:], c.hostSuffix, "compile hostSuffix mismatch for %s", tc.name)
				} else if strings.Contains(tc.wantHost, "*") {
					require.NotNil(t, c.hostLabels, "compile hostLabels for %s", tc.name)
				} else if net.ParseIP(tc.wantHost) != nil {
					require.NotNil(t, c.ip, "compile ip for %s", tc.name)
				} else {
					require.Equal(t, tc.wantHost, c.hostExact, "compile hostExact mismatch for %s", tc.name)
				}
			}
		})
	}
}
