package cli

import (
	"regexp"
	"strings"
)

// A build id names one commit on main: the committer date in UTC and the first
// seven hex characters of the sha, such as 20261212-153045-1a2b3c4. Its first
// fifteen characters sort in the order the commits were made, so comparing the
// whole string orders builds by time, and equal seconds fall back to the sha,
// which is arbitrary but the same everywhere.
//
// A build is published under the tag build-<id>. Every release before builds
// existed carries a v<semver> tag, and any such release is older than any
// build.
var buildIDPattern = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{7}$`)

const buildTagPrefix = "build-"

// parseBuild reports the build id that v names, whether v is the release tag
// build-<id> or the bare id. Anything else, including a trailing space or an
// uppercase hex digit, names no build.
func parseBuild(v string) (string, bool) {
	id := strings.TrimPrefix(v, buildTagPrefix)
	if !buildIDPattern.MatchString(id) {
		return "", false
	}
	return id, true
}

// bareVersion is the token that names a release's archives:
// antifailure_<token>_<os>_<arch>. A build uses its id, and a legacy release
// uses its version without the leading v.
func bareVersion(tag string) string {
	if strings.HasPrefix(tag, buildTagPrefix) {
		return strings.TrimPrefix(tag, buildTagPrefix)
	}
	return strings.TrimPrefix(tag, "v")
}

// compareVersions orders an installed version against the latest published
// release. The order is -1 when installed is older, 0 when they are the same,
// and 1 when installed is newer. It is not comparable when either side names
// neither a build nor a legacy semver, which includes the unstamped dev build.
//
// Two builds compare by their full ids. A legacy semver is older than any
// build, so a legacy install is behind a build and a build is ahead of a legacy
// release. Two legacy versions compare numerically.
func compareVersions(installed, latest string) (order int, comparable bool) {
	installedID, installedBuild := parseBuild(installed)
	latestID, latestBuild := parseBuild(latest)
	switch {
	case installedBuild && latestBuild:
		return strings.Compare(installedID, latestID), true
	case installedBuild:
		if _, ok := stableVersion(latest); ok {
			return 1, true
		}
		return 0, false
	}
	installedSemver, ok := stableVersion(installed)
	if !ok {
		return 0, false
	}
	if latestBuild {
		return -1, true
	}
	latestSemver, ok := stableVersion(latest)
	if !ok {
		return 0, false
	}
	for i := range installedSemver {
		if installedSemver[i] < latestSemver[i] {
			return -1, true
		}
		if installedSemver[i] > latestSemver[i] {
			return 1, true
		}
	}
	return 0, true
}

// knownVersion reports whether v names a build or a legacy semver, the only
// two kinds of release a freshness check or an update can reason about.
func knownVersion(v string) bool {
	if _, ok := parseBuild(v); ok {
		return true
	}
	_, ok := stableVersion(v)
	return ok
}
