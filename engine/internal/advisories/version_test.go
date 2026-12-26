package advisories

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Each list is in order, so every pair in it is a comparison with a known answer.
func TestVersionsAreOrdered(t *testing.T) {
	t.Parallel()
	for eco, order := range map[string][]string{
		npm: {
			"0.0.0-20200220183623-bac4c82f6975", "0.0.0", "0.9.0", "0.10.0", "1.0.0-1", "1.0.0-2", "1.0.0-10",
			"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2",
			"1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "20230101123456789012345.0.0",
		},
		pypi: {
			"1.0.dev1", "1.0a1.dev1", "1.0a1", "1.0a2", "1.0b1", "1.0rc1", "1.0", "1.0+local.1", "1.0+local.2",
			"1.0.post1.dev1", "1.0.post1", "1.0.post2", "1.1.dev1", "1.1", "1.10", "1!0.1",
		},
	} {
		for i, a := range order {
			for j, b := range order {
				x, y := parseVersion(eco, a), parseVersion(eco, b)
				require.True(t, x.ok, a)
				require.True(t, y.ok, b)
				require.Equalf(t, sign(i-j), compare(x, y), "%s: %s and %s", eco, a, b)
			}
		}
	}
}

func TestSpellingsOfOneVersionAreEqual(t *testing.T) {
	t.Parallel()
	for _, c := range [][3]string{
		{golang, "v1.2.3", "1.2.3"}, {golang, "v2.0.0+incompatible", "2.0.0"}, {npm, "1.2.3+build", "1.2.3"},
		{pypi, "1.0", "1.0.0"}, {pypi, "1.0-alpha.1", "1.0a1"}, {pypi, "1.0-1", "1.0.post1"},
		{pypi, "1.0c1", "1.0rc1"}, {pypi, "V1.0", "1.0"}, {pypi, "1.0a", "1.0a0"},
	} {
		x, y := parseVersion(c[0], c[1]), parseVersion(c[0], c[2])
		require.True(t, x.ok, c[1])
		require.True(t, y.ok, c[2])
		require.Zero(t, compare(x, y), "%s and %s", c[1], c[2])
	}
}

func TestTextThatIsNoVersionIsNotCompared(t *testing.T) {
	t.Parallel()
	for _, c := range [][2]string{
		{npm, ""}, {npm, "latest"}, {npm, "1.x"}, {npm, "1.2.3-"}, {npm, "1.2.3.4"}, {npm, "file:../a"},
		{pypi, ""}, {pypi, "1.*"}, {pypi, "2004d-extra-words here"},
	} {
		require.Falsef(t, parseVersion(c[0], c[1]).ok, "%s %q", c[0], c[1])
	}
}
