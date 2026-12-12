package policy

import (
	"testing"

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
		{"the wildcard alone", "*", "", false, false},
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
