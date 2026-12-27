package advisories

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWhichVersionsAnAdvisoryCovers(t *testing.T) {
	t.Parallel()
	const pseudo = "0.0.0-20200220183623-bac4c82f6975"
	for name, c := range map[string]struct {
		eco, affected string
		in, out       []string
		fixed         string
	}{
		"below the fix": {npm, `"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.2.0"}]}]`,
			[]string{"0.0.0-0", "1.1.9", "1.2.0-rc.1"}, []string{"1.2.0", "2.0.0"}, "1.2.0"},
		// 0.0.0 comes after this version, and "0" comes before it.
		"a fix older than every release": {golang, `"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"` + pseudo + `"}]}]`,
			[]string{"v0.0.0-20190101000000-aaaaaaaaaaaa"}, []string{"v" + pseudo, "v0.62.0"}, pseudo},
		"two spans, written out of order": {npm, `"ranges":[{"type":"SEMVER","events":[{"fixed":"2.0.5"},{"introduced":"2.0.0"},{"introduced":"0"},{"fixed":"1.0.5"}]}]`,
			[]string{"1.0.4", "2.0.0"}, []string{"1.0.5", "1.9.0", "2.0.5"}, ""},
		// GHSA-3h52-269p-cp9r is about next and was written this way.
		"a start of two numbers": {npm, `"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"13.0"},{"fixed":"14.2.30"}]}]`,
			[]string{"13.0.0", "14.2.29"}, []string{"12.9.9", "13.0.0-rc.1", "14.2.30"}, "14.2.30"},
		"a fix of two numbers": {npm, `"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"4.16"}]}]`,
			[]string{"4.15.9"}, []string{"4.16.0", "4.16.1"}, "4.16.0"},
		"a zero before a number": {npm, `"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"2026.04.1"}]}]`,
			[]string{"2026.4.0", "2026.3.9"}, []string{"2026.4.1", "2026.10.0"}, "2026.4.1"},
		"a last affected version of two numbers": {npm, `"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"last_affected":"1.3"}]}]`,
			[]string{"1.3.0", "1.3.9"}, []string{"1.4.0"}, ""},
		"an end of two numbers beside the range": {npm, `"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"}]}],"database_specific":{"last_known_affected_version_range":"<= 1.1"}`,
			[]string{"1.1.0", "1.1.7"}, []string{"1.2.0"}, ""},
		"an end of two numbers that is not in it": {npm, `"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"}]}],"database_specific":{"last_known_affected_version_range":"< 1.1"}`,
			[]string{"1.0.9"}, []string{"1.1.0"}, ""},
		"a short version in another ecosystem": {golang, `"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.5"}]}]`,
			nil, []string{"v1.4.0"}, ""},
		"a last affected version": {npm, `"ranges":[{"type":"SEMVER","events":[{"introduced":"1.0.0"},{"last_affected":"1.5.0"}]}]`,
			[]string{"1.0.0", "1.5.0"}, []string{"0.9.0", "1.5.1"}, ""},
		"an end GitHub wrote beside the range": {npm, `"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}],"database_specific":{"last_known_affected_version_range":"< 1.5.0"}`,
			[]string{"1.4.9"}, []string{"1.5.0"}, ""},
		"the same with an equals sign": {npm, `"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}],"database_specific":{"last_known_affected_version_range":"<= 1.5.0"}`,
			[]string{"1.5.0"}, []string{"1.5.1"}, ""},
		"a Go range in versions of its own": {golang, `"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}],"ecosystem_specific":{"custom_ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"1.5.0"}]}]}`,
			[]string{"v1.4.0"}, []string{"v1.5.0"}, "1.5.0"},
		// GO-2026-5736: etcd has both kinds, about different versions.
		"a Go range beside versions of its own": {golang, `"ranges":[{"type":"SEMVER","events":[{"introduced":"3.6.0"},{"fixed":"3.6.11"}]}],"ecosystem_specific":{"custom_ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"3.4.44"}]}]}`,
			[]string{"v3.6.0"}, []string{"v3.6.11"}, "3.6.11"},
		"a Go version that is a date and a commit": {golang, `"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}],"ecosystem_specific":{"custom_ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"2.0.0"},{"fixed":"2.5.0"}]}]}`,
			[]string{"v" + pseudo, "v2.4.0"}, []string{"v2.5.0"}, ""},
		// PYSEC-2025-189: without the bound, every later torch would be reported.
		"a bound that cannot be read": {pypi, `"versions":["2.5.0"],"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"2.6.0-cu124"}]}]`,
			[]string{"2.5.0"}, []string{"2.9.0"}, ""},
		"a start that cannot be read": {pypi, `"versions":["2.5.0"],"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"2.4.0-cu124"}]}]`,
			[]string{"2.5.0"}, []string{"1.0.0"}, ""},
		"a list of versions": {pypi, `"versions":["1.0","2004d"]`, []string{"1.0.0", "2004d"}, []string{"1.1"}, ""},
		"commits only":       {npm, `"ranges":[{"type":"GIT","events":[{"introduced":"0"}]}]`, nil, []string{"1.0.0"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var r record
			require.NoError(t, json.Unmarshal([]byte(`{"id":"X","affected":[{"package":{"ecosystem":"`+c.eco+`","name":"a"},`+c.affected+`}]}`), &r))
			for _, v := range c.in {
				hit, fixed := r.covers(pkg{c.eco, "a", v})
				require.True(t, hit, v)
				if c.fixed != "" {
					require.Equal(t, c.fixed, fixed)
				}
			}
			for _, v := range c.out {
				hit, _ := r.covers(pkg{c.eco, "a", v})
				require.False(t, hit, v)
			}
			hit, _ := r.covers(pkg{c.eco, "b", "1.0.0"})
			require.False(t, hit, "another package")
			for _, other := range []string{npm, pypi} {
				if len(c.in) > 0 && other != c.eco {
					hit, _ = r.covers(pkg{other, "a", c.in[0]})
					require.False(t, hit, "a package of that name in "+other)
				}
			}
		})
	}
}

func TestAWithdrawnAdvisoryIsIgnored(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	withdrawn := `{"withdrawn":"2026-01-01T00:00:00Z",` + advisory("GHSA-1", npm, "bad", "2.0.0")[1:]
	o.publish(t, npm, withdrawn, advisory("GHSA-2", npm, "other", "2.0.0"))
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	probe(r, o).is()
}
