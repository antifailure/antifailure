package installsh

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Installing the newest build, and pinning one.
//
// A build is published as a release tagged build-<id>, with an archive named for
// the bare id, antifailure_<id>_<os>_<arch>.tar.gz. Everything below serves such
// a release through the same fake github.com the latest tests use, so the
// installer is asked for real paths and answers with real statuses. The legacy
// v<semver> releases are installed through the same code, and the pins that name
// them are here too, because a change that broke them would be silent.

// downloadPath is the path install.sh must request for an archive of rel.
func downloadPath(rel release, archive string) string {
	return "/" + repo + "/releases/download/" + rel.tag + "/" + archive
}

// askedFor fails unless the installer requested path, and says what it did ask
// otherwise, which is the one thing that makes a wrong URL easy to diagnose.
func askedFor(t *testing.T, s *session, path string) {
	t.Helper()
	for _, p := range s.github.paths() {
		if p == path {
			return
		}
	}
	t.Errorf("the installer never requested %s; everything it requested: %v", path, s.github.paths())
}

// The default install: nothing pinned, the newest build is resolved from the
// redirect and the archive for that build is downloaded and installed.
func TestTheDefaultInstallResolvesAndInstallsTheNewestBuild(t *testing.T) {
	s := newSessionFor(t, buildRelease)
	s.asked = ""
	out := s.install()

	askedFor(t, s, "/"+repo+"/releases/latest")
	askedFor(t, s, downloadPath(buildRelease, s.archive()))
	contains(t, out, "Downloading "+archiveName(buildRelease.bare))
	contains(t, out, "Checksum verified")
	contains(t, out, "Installed antifailure build "+buildRelease.bare+" to "+s.binDir()+"/af")
	contains(t, out, "To pin this build later: curl -fsSL https://antifailure.dev/install.sh | AF_VERSION="+buildRelease.tag+" sh")
	absent(t, out, "no release was found")
	if _, err := os.Stat(filepath.Join(s.binDir(), "af")); err != nil {
		t.Fatalf("af was not installed: %v", err)
	}
}

// pinHint is the command the installer printed after "To pin this build
// later: ", which is the line people copy to roll back or hold a team on one
// build.
func pinHint(t *testing.T, out string) string {
	t.Helper()
	const lead = "To pin this build later: "
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, lead) {
			return strings.TrimPrefix(l, lead)
		}
	}
	t.Fatalf("the installer printed no pin line\n--- output ---\n%s", out)
	return ""
}

// The pin line is pasted and run rather than pattern matched, in each shell a
// person is likely to paste it into. It once read `AF_VERSION=<tag> (curl ... |
// sh)`, which is a syntax error in sh, bash and zsh, and whose obvious hand fix
// gives AF_VERSION to curl rather than to the installer, so the newest build is
// installed instead of the pinned one. Here curl is a stand in that checks it
// was asked for the installer and serves a script reporting the AF_VERSION the
// piped sh received, which is the one thing the line has to get right.
func TestThePrintedPinLineRunsAndPinsTheBuild(t *testing.T) {
	s := newSessionFor(t, buildRelease)
	s.asked = ""
	hint := pinHint(t, s.install())

	stub := t.TempDir()
	curl := `#!/bin/sh
[ "$1" = -fsSL ] && [ "$2" = https://antifailure.dev/install.sh ] && [ $# -eq 2 ] || {
  echo "curl was called as: $*" >&2
  exit 1
}
printf '%s\n' 'echo "pinned=${AF_VERSION:-latest}"'
`
	if err := os.WriteFile(filepath.Join(stub, "curl"), []byte(curl), 0o755); err != nil {
		t.Fatal(err)
	}

	shells := []string{"/bin/sh"}
	for _, name := range []string{"bash", "zsh", "dash"} {
		if p, err := exec.LookPath(name); err == nil {
			shells = append(shells, p)
		}
	}
	for _, sh := range shells {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			cmd := exec.Command(sh, "-c", hint)
			cmd.Env = []string{"HOME=" + s.home, "PATH=" + stub + ":/usr/bin:/bin", "TERM=dumb"}
			got, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("the printed pin line does not run in %s: %v\n%s\n--- line ---\n%s", sh, err, got, hint)
			}
			if want := "pinned=" + buildRelease.tag; strings.TrimSpace(string(got)) != want {
				t.Errorf("the printed pin line ran in %s, but the installer it fed got %q, want %q\n--- line ---\n%s",
					sh, strings.TrimSpace(string(got)), want, hint)
			}
		})
	}
}

// Every accepted pin names the archive it should download, and none of them
// asks for latest, because a pin is not a question about the newest build.
func TestEveryAcceptedPinDownloadsTheArchiveItNames(t *testing.T) {
	cases := []struct {
		name string
		rel  release
		pin  string
	}{
		{"build tag", buildRelease, "build-" + buildRelease.bare},
		{"bare build id", buildRelease, buildRelease.bare},
		{"legacy tag", legacyRelease, "v9.9.9"},
		{"legacy bare semver", legacyRelease, "9.9.9"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSessionFor(t, c.rel)
			s.asked = c.pin
			out := s.install()

			askedFor(t, s, downloadPath(c.rel, s.archive()))
			for _, p := range s.github.paths() {
				if p == "/"+repo+"/releases/latest" {
					t.Errorf("a pinned install asked for the newest release: %v", s.github.paths())
				}
			}
			if c.rel.tag == buildRelease.tag {
				contains(t, out, "Installed antifailure build "+c.rel.bare+" to ")
			} else {
				contains(t, out, "Installed antifailure "+c.rel.bare+" to ")
			}
			contains(t, out, "To pin this build later: curl -fsSL https://antifailure.dev/install.sh | AF_VERSION="+c.rel.tag+" sh")
		})
	}
}

// A pin that is neither a build nor a legacy release is refused before a single
// request is made, and the refusal names what would have been accepted.
func TestAGarbagePinIsRefusedBeforeAnyRequest(t *testing.T) {
	for _, pin := range []string{
		"garbage",
		"build-",
		"build-garbage",
		"20261212-153045-1A2B3C4",
		"20261212-153045-1a2b3c",
		"2026121-153045-1a2b3c4",
		"20261212",
		"v",
		"v20261212",
		"1.10.0/../x",
		"v1.10.0?x=1",
		"build-20261212-153045-1a2b3c4/../../x",
	} {
		t.Run(pin, func(t *testing.T) {
			s := newSessionFor(t, buildRelease)
			s.asked = pin

			out, err := s.run()
			if err == nil {
				t.Fatalf("the installer accepted %q:\n%s", pin, out)
			}
			contains(t, out, "is not a version this installer can install")
			contains(t, out, "a build id such as 20261212-153045-1a2b3c4")
			contains(t, out, "v1.10.0")
			if got := s.github.paths(); len(got) != 0 {
				t.Errorf("a refused pin still made requests: %v", got)
			}
			if _, statErr := os.Stat(filepath.Join(s.binDir(), "af")); statErr == nil {
				t.Error("af was installed for a refused pin")
			}
		})
	}
}

// The BusyBox path, for a machine whose only fetcher cannot read a redirect. It
// resolves the newest build from the token in checksums.txt, and the token of a
// build is a build id, which the same sed has to carry through intact.
func TestABusyBoxWgetResolvesTheNewestBuildFromChecksums(t *testing.T) {
	s := newSessionFor(t, buildRelease)
	s.asked = ""
	s.onlyBusyBoxWget(t)
	out := s.install()

	askedFor(t, s, "/"+repo+"/releases/latest/download/checksums.txt")
	askedFor(t, s, downloadPath(buildRelease, s.archive()))
	contains(t, out, "Installed antifailure build "+buildRelease.bare+" to ")
}

// The same fallback reads a legacy token, which is a semver, and gives the tag a
// v. A legacy release must not come out as a build.
func TestABusyBoxWgetResolvesALegacyReleaseFromChecksums(t *testing.T) {
	s := newSessionFor(t, legacyRelease)
	s.asked = ""
	s.onlyBusyBoxWget(t)
	out := s.install()

	askedFor(t, s, downloadPath(legacyRelease, s.archive()))
	contains(t, out, "Installed antifailure "+legacyRelease.bare+" to ")
	absent(t, out, "Installed antifailure build")
}

// A build whose archive is missing says so with the release it names, which is
// the same classification the legacy case has always had.
func TestAPinnedBuildWithNoArchiveSaysSo(t *testing.T) {
	s := newSessionFor(t, buildRelease)
	s.asked = buildRelease.tag
	if err := os.Remove(filepath.Join(s.fixtures, s.archive())); err != nil {
		t.Fatal(err)
	}
	out, err := s.run()
	if err == nil {
		t.Fatalf("the installer succeeded with no archive to install:\n%s", out)
	}
	contains(t, out, "does not include the build for ")
	contains(t, out, "https://github.com/"+repo+"/releases/tag/"+buildRelease.tag)
	absent(t, out, "could not download")
}

// A well formed build id that nobody published is not a missing platform build,
// and it is not the newest build either. The release page says it does not exist.
func TestAPinnedBuildThatWasNeverPublishedSaysThereIsNoRelease(t *testing.T) {
	s := newSessionFor(t, buildRelease)
	s.asked = "build-20261212-153046-1a2b3c4"
	out, err := s.run()
	if err == nil {
		t.Fatalf("the installer succeeded on a build nobody published:\n%s", out)
	}
	contains(t, out, "there is no release build-20261212-153046-1a2b3c4")
	absent(t, out, "does not include the build for")
	absent(t, out, "Installed")
}

// The checksum is the gate for a build exactly as it is for a legacy release.
func TestABuildWithAWrongChecksumIsRefused(t *testing.T) {
	s := newSessionFor(t, buildRelease)
	s.asked = ""
	bad := fmt.Sprintf("%s  %s\n", strings.Repeat("0", 64), archiveName(buildRelease.bare)+".tar.gz")
	if err := os.WriteFile(filepath.Join(s.fixtures, "checksums.txt"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	refuses(t, s, "does not match its published checksum")
	if _, err := os.Stat(filepath.Join(s.binDir(), "af")); err == nil {
		t.Error("af was installed from a build whose checksum did not match")
	}
}
