package installps1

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
// A build is published as release build-<id>, with archives named for the bare
// id: antifailure_<id>_windows_<arch>.zip. The Windows tests below need a Windows
// machine and skip elsewhere, exactly as the rest of this package does. The
// static test at the end runs everywhere, so the words the script must keep
// saying are checked on every platform.

const buildBare = "20261212-153045-1a2b3c4"
const buildTag = "build-" + buildBare

// buildArchive is the archive a build publishes for an architecture.
func buildArchive(arch string) string {
	return fmt.Sprintf("antifailure_%s_windows_%s.zip", buildBare, arch)
}

// newBuildSession serves the build as the newest release.
func newBuildSession(t *testing.T, host string) *session {
	t.Helper()
	return newSessionFor(t, host, buildTag, buildBare)
}

// The default install. Nothing is pinned, the newest build is resolved from the
// redirect, and the archive for this machine is the build's own.
func TestTheNewestBuildInstallsAndIsNamedAsOne(t *testing.T) {
	eachHost(t, func(t *testing.T, host string) {
		s := newBuildSession(t, host)
		r := s.succeeds()

		for _, want := range []string{
			"Checksum verified",
			"Installed antifailure build " + buildBare + " to ",
			"To pin this build later: $env:AF_VERSION = '" + buildTag + "'; irm https://antifailure.dev/install.ps1 | iex",
		} {
			if !strings.Contains(r.out, want) {
				t.Errorf("the install did not say %q:\n%s", want, r.out)
			}
		}
		s.pinLineSetsTheVersion(t, r.out, buildTag)
		asked := strings.Join(s.github.paths(), "\n")
		if !strings.Contains(asked, "/"+repo+"/releases/latest") {
			t.Errorf("the newest build was not resolved through releases/latest:\n%s", asked)
		}
		want := "/" + repo + "/releases/download/" + buildTag + "/" + buildArchive(osArch())
		if !strings.Contains(asked, want) {
			t.Errorf("the archive for this machine was not downloaded from the build's release, want %s:\n%s", want, asked)
		}
	})
}

// pinLineSetsTheVersion runs the pin line the installer printed, in the same
// PowerShell, with the download swapped for a line that reports AF_VERSION.
// The line once read `AF_VERSION=<tag> (irm ... | iex)`, which is sh syntax
// and not PowerShell at all, so it is run rather than pattern matched.
func (s *session) pinLineSetsTheVersion(t *testing.T, out, tag string) {
	t.Helper()
	const lead = "To pin this build later: "
	const fetch = "irm https://antifailure.dev/install.ps1 | iex"
	hint := ""
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(l, lead) {
			hint = strings.TrimSpace(strings.TrimPrefix(l, lead))
		}
	}
	if !strings.HasSuffix(hint, fetch) {
		t.Fatalf("the pin line does not end by running the installer with %q: %q\n%s", fetch, hint, out)
	}
	line := strings.TrimSuffix(hint, fetch) + "Write-Output ('pinned=' + $env:AF_VERSION)"
	cmd := exec.Command(s.host, "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", line)
	cmd.Env = s.environ()
	got, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the printed pin line does not run in %s: %v\n%s\n--- line ---\n%s", s.host, err, got, hint)
	}
	if want := "pinned=" + tag; strings.TrimSpace(string(got)) != want {
		t.Errorf("the printed pin line left AF_VERSION as %q, want %q\n--- line ---\n%s", strings.TrimSpace(string(got)), want, hint)
	}
}

// Every accepted pin downloads the archive its release names, and none of them
// asks which build is newest, because a pin is not a question about latest.
func TestEveryAcceptedPinDownloadsTheArchiveItNames(t *testing.T) {
	eachHost(t, func(t *testing.T, host string) {
		cases := []struct {
			pin   string
			tag   string
			bare  string
			build bool
		}{
			{"build-" + buildBare, buildTag, buildBare, true},
			{buildBare, buildTag, buildBare, true},
			{version, version, "9.9.9", false},
			{"9.9.9", version, "9.9.9", false},
		}
		for _, c := range cases {
			s := newSessionFor(t, host, c.tag, c.bare)
			s.env["AF_VERSION"] = c.pin
			r := s.succeeds()

			asked := strings.Join(s.github.paths(), "\n")
			want := "/" + repo + "/releases/download/" + c.tag + "/" + fmt.Sprintf("antifailure_%s_windows_%s.zip", c.bare, osArch())
			if !strings.Contains(asked, want) {
				t.Errorf("pin %q did not download %s:\n%s", c.pin, want, asked)
			}
			if strings.Contains(asked, "/"+repo+"/releases/latest") {
				t.Errorf("pin %q asked which release is the newest:\n%s", c.pin, asked)
			}
			wording := "Installed antifailure " + c.bare + " to "
			if c.build {
				wording = "Installed antifailure build " + c.bare + " to "
			}
			if !strings.Contains(r.out, wording) {
				t.Errorf("pin %q did not say %q:\n%s", c.pin, wording, r.out)
			}
		}
	})
}

// A pin that is neither a build nor a legacy release is refused before any
// request is made, and the refusal names what would have been accepted.
func TestAGarbagePinIsRefusedBeforeAnyRequest(t *testing.T) {
	eachHost(t, func(t *testing.T, host string) {
		for _, pin := range []string{
			"garbage",
			"build-",
			"20261212-153045-1A2B3C4",
			"2026121-153045-1a2b3c4",
			"v",
			"v20261212",
			"1.10.0/../x",
		} {
			s := newBuildSession(t, host)
			s.env["AF_VERSION"] = pin
			s.refuses("is not a version this installer can install", "a build id such as 20261212-153045-1a2b3c4")
			if got := s.github.paths(); len(got) != 0 {
				t.Errorf("the refused pin %q still made requests: %v", pin, got)
			}
		}
	})
}

// The published checksum gates a build exactly as it gates a legacy release. The
// fixture is republished with a line that cannot match, and the install refuses.
func TestABuildWhoseChecksumDoesNotMatchIsRefused(t *testing.T) {
	eachHost(t, func(t *testing.T, host string) {
		s := newBuildSession(t, host)
		bad := fmt.Sprintf("%s  %s\n", strings.Repeat("0", 64), buildArchive(osArch()))
		if err := os.WriteFile(filepath.Join(s.github.fixtures, "checksums.txt"), []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		s.refuses("does not match its published checksum")
	})
}

// Runs on every platform, so the build path is checked where the Windows runs
// above skip. It does not run the script: it checks that the script still
// contains the build pattern, anchored at the end of the string with \z so a
// trailing newline cannot satisfy it, and the exact success and pin lines a
// reader is told to expect.
func TestTheScriptKeepsTheBuildPatternAndWords(t *testing.T) {
	blob, err := os.ReadFile(filepath.Join(repoRoot(t), "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(blob)
	for _, want := range []string{
		`'^build-([0-9]{8}-[0-9]{6}-[0-9a-f]{7})\z'`,
		"Installed antifailure build $Bare to $target",
		"Installed antifailure $Bare to $target",
		// The backtick keeps $env:AF_VERSION literal in the printed line. Without
		// it PowerShell expands the variable, which is empty, and the reader is
		// told to run ` = 'build-...'`.
		"Say \"To pin this build later: `$env:AF_VERSION = '$Tag'; irm https://antifailure.dev/install.ps1 | iex\"",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("install.ps1 does not contain %q", want)
		}
	}
}
