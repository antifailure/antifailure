package masking_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func TestDomain_TransformIsRegistered(t *testing.T) {
	t.Parallel()
	names := masking.Names()
	require.Contains(t, names, "domain", "domain transform should be registered")
}

func TestDomain_PreservesUniqueness(t *testing.T) {
	t.Parallel()
	tr, ok := masking.Lookup("domain")
	require.True(t, ok)
	require.True(t, tr.PreservesUniqueness(), "domain should preserve uniqueness")
}

func TestDomain_Describe(t *testing.T) {
	t.Parallel()
	tr, ok := masking.Lookup("domain")
	require.True(t, ok)
	desc := tr.Describe()
	require.Contains(t, desc, "example.test")
	require.Contains(t, desc, "reserved")
	require.Contains(t, desc, "lower case")
	require.Contains(t, desc, "dotted")
}

func TestDomain_OutputMatchesShapeRegex(t *testing.T) {
	t.Parallel()
	// The regex from the control plane CHECK constraint:
	// ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$
	shapeRegex := regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

	k := testKey(t)
	c := col("sso_domains", "domain")

	inputs := []string{
		"Example.COM",
		"sub.example.co.uk",
		"a-b.example.org",
		"xn--bcher-kva.example",
		"localhost",
		"ACME.EXAMPLE.COM",
		"  example.com  ",
		"Sub.Example.Co.UK",
		"XN--BCHER-KVA.EXAMPLE",
		"my-domain.io",
		"api.service.internal",
		"test.example.com",
		"beta-corp.io",
	}

	for _, in := range inputs {
		tr, _ := masking.Lookup("domain")
		out, err := tr.Apply(k, c, &in)
		require.NoError(t, err, "transform failed for %q: %v", in, err)
		require.NotNil(t, out, "transform returned nil for %q", in)
		require.True(t, shapeRegex.MatchString(*out), "output %q does not match shape regex for input %q", *out, in)
		require.True(t, *out == strings.ToLower(*out), "output %q is not lower case for input %q", *out, in)
		require.True(t, strings.HasSuffix(*out, ".example.test"), "output %q does not end in .example.test for input %q", *out, in)
	}
}

func TestDomain_DeterministicForSameKeyAndColumn(t *testing.T) {
	t.Parallel()
	tr, _ := masking.Lookup("domain")
	k := testKey(t)
	c := col("sso_domains", "domain")

	inputs := []string{"example.com", "sub.example.co.uk", "a-b.example.org"}

	for _, in := range inputs {
		out1, err := tr.Apply(k, c, &in)
		require.NoError(t, err)
		out2, err := tr.Apply(k, c, &in)
		require.NoError(t, err)
		require.Equal(t, *out1, *out2, "transform not deterministic for %q", in)
	}
}

func TestDomain_SameDomainDifferentCaseMapsToSameOutput(t *testing.T) {
	t.Parallel()
	tr, _ := masking.Lookup("domain")
	k := testKey(t)
	c := col("sso_domains", "domain")

	pairs := []struct {
		a, b string
	}{
		{"example.com", "Example.COM"},
		{"sub.example.co.uk", "Sub.Example.Co.UK"},
		{"a-b.example.org", "A-B.EXAMPLE.ORG"},
		{"xn--bcher-kva.example", "XN--BCHER-KVA.EXAMPLE"},
	}

	for _, pair := range pairs {
		outA, err := tr.Apply(k, c, &pair.a)
		require.NoError(t, err)
		outB, err := tr.Apply(k, c, &pair.b)
		require.NoError(t, err)
		require.Equal(t, *outA, *outB, "%q and %q should map to same output", pair.a, pair.b)
	}
}

func TestDomain_SameDomainWithPaddingMapsToSameOutput(t *testing.T) {
	t.Parallel()
	tr, _ := masking.Lookup("domain")
	k := testKey(t)
	c := col("sso_domains", "domain")

	out1, err := tr.Apply(k, c, strPtr("example.com"))
	require.NoError(t, err)
	out2, err := tr.Apply(k, c, strPtr("  example.com  "))
	require.NoError(t, err)
	require.Equal(t, *out1, *out2, "padding should not affect output")

	out3, err := tr.Apply(k, c, strPtr("\texample.com\n"))
	require.NoError(t, err)
	require.Equal(t, *out1, *out3, "whitespace should not affect output")
}

func TestDomain_DistinctInputsGiveDistinctOutputs(t *testing.T) {
	t.Parallel()
	tr, _ := masking.Lookup("domain")
	k := testKey(t)
	c := col("sso_domains", "domain")

	// Test with 500 distinct inputs
	inputs := make([]string, 0, 500)
	seenInputs := make(map[string]bool)
	// First add some specific ones
	fixedInputs := []string{
		"example.com", "acme.org", "beta-corp.io", "gamma.net", "delta.co.uk",
		"epsilon.example", "zeta.test", "my-company.com", "your-org.org",
		"their-service.io", "our-platform.net", "the-app.co.uk", "xn--bcher-kva.example",
		"localhost.internal", "internal.example", "test.test", "local.internal",
		"api.example.com", "www.acme.org", "admin.beta-corp.io", "internal.gamma.net",
		"service.delta.co.uk", "app.epsilon.example", "dev.zeta.test", "staging.my-company.com",
	}
	for _, in := range fixedInputs {
		if !seenInputs[in] {
			seenInputs[in] = true
			inputs = append(inputs, in)
		}
	}
	// Add more from generator
	for i := 0; len(inputs) < 500; i++ {
		in := generateDomain(i)
		if !seenInputs[in] {
			seenInputs[in] = true
			inputs = append(inputs, in)
		}
	}

	require.Len(t, inputs, 500, "should have 500 inputs")

	seen := make(map[string]bool, len(inputs))
	for _, in := range inputs {
		out, err := tr.Apply(k, c, &in)
		require.NoError(t, err, "transform failed for %q", in)
		require.False(t, seen[*out], "collision: %q and a previous input both map to %q", in, *out)
		seen[*out] = true
	}
}

func TestDomain_DifferentColumnsMapSameInputDifferently(t *testing.T) {
	t.Parallel()
	tr, _ := masking.Lookup("domain")
	k := testKey(t)

	c1 := col("sso_domains", "domain")
	c2 := col("other_table", "domain")

	in := "example.com"
	out1, err := tr.Apply(k, c1, &in)
	require.NoError(t, err)
	out2, err := tr.Apply(k, c2, &in)
	require.NoError(t, err)
	require.NotEqual(t, *out1, *out2, "different columns should map same input differently")
}

func TestDomain_SharedLinkMapsIdentically(t *testing.T) {
	t.Parallel()
	tr, _ := masking.Lookup("domain")
	k := testKey(t)

	c1 := masking.Column{Schema: "public", Table: "sso_domains", Name: "domain", Link: "domain-link"}
	c2 := masking.Column{Schema: "public", Table: "other_domains", Name: "domain", Link: "domain-link"}

	in := "example.com"
	out1, err := tr.Apply(k, c1, &in)
	require.NoError(t, err)
	out2, err := tr.Apply(k, c2, &in)
	require.NoError(t, err)
	require.Equal(t, *out1, *out2, "columns with shared link should map identically")
}

func TestDomain_NilStaysNil(t *testing.T) {
	t.Parallel()
	tr, _ := masking.Lookup("domain")
	k := testKey(t)
	c := col("sso_domains", "domain")

	out, err := tr.Apply(k, c, nil)
	require.NoError(t, err)
	require.Nil(t, out, "nil input should return nil")
}

func TestDomain_EmptyAndWhitespaceUnchanged(t *testing.T) {
	t.Parallel()
	tr, _ := masking.Lookup("domain")
	k := testKey(t)
	c := col("sso_domains", "domain")

	// Empty string
	out1, err := tr.Apply(k, c, strPtr(""))
	require.NoError(t, err)
	require.NotNil(t, out1)
	require.Equal(t, "", *out1, "empty string should be returned unchanged")

	// Whitespace only
	out2, err := tr.Apply(k, c, strPtr("   "))
	require.NoError(t, err)
	require.NotNil(t, out2)
	require.Equal(t, "   ", *out2, "whitespace only should be returned unchanged")

	// Tab and newline
	out3, err := tr.Apply(k, c, strPtr("\t\n"))
	require.NoError(t, err)
	require.NotNil(t, out3)
	require.Equal(t, "\t\n", *out3, "tab and newline should be returned unchanged")
}

func TestDomain_InNames(t *testing.T) {
	t.Parallel()
	names := masking.Names()
	require.Contains(t, names, "domain")
}

func generateDomain(i int) string {
	// Generate varied domain-like inputs
	tlds := []string{".com", ".org", ".net", ".io", ".co.uk", ".example", ".test", ".internal"}
	subdomains := []string{"", "api.", "www.", "admin.", "internal.", "service.", "app.", "dev.", "staging."}
	names := []string{
		"example", "acme", "beta-corp", "gamma", "delta", "epsilon", "zeta",
		"my-company", "your-org", "their-service", "our-platform", "the-app",
		"xn--bcher-kva", "localhost", "internal", "test", "local",
	}

	idx := i % len(names)
	subIdx := (i / len(names)) % len(subdomains)
	tldIdx := (i / (len(names) * len(subdomains))) % len(tlds)

	return subdomains[subIdx] + names[idx] + tlds[tldIdx]
}
