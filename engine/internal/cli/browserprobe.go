// Package cli contains the command line interface for the engine.
package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// browserProof is the result of proving the browser can launch.
type browserProof struct {
	State      string   // "launched", "failed", "unknown"
	Executable string   // path to the browser executable
	Reason     string   // why it failed or unknown
	Missing    []string // missing libraries from ldd (linux only)
	Remedy     string   // how to fix it
}

// probeExec holds the execution functions for proving the browser.
// This allows tests to inject fake implementations.
type probeExec struct {
	runScript func(ctx context.Context, dir string) ([]byte, error)
	ldd       func(ctx context.Context, binary string) ([]byte, error)
	osRelease func() ([]byte, error)
	goos      string
}

// defaultProbeExec returns the production implementation of probeExec.
func defaultProbeExec() probeExec {
	return probeExec{
		runScript: func(ctx context.Context, dir string) ([]byte, error) {
			c, cancel := context.WithTimeout(ctx, 45*time.Second)
			defer cancel()
			cmd := exec.CommandContext(c, "node", "scripts/probe-browser.mjs")
			cmd.Dir = dir
			return cmd.CombinedOutput()
		},
		ldd: func(ctx context.Context, binary string) ([]byte, error) {
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(c, "ldd", binary)
			return cmd.CombinedOutput()
		},
		osRelease: func() ([]byte, error) {
			return os.ReadFile("/etc/os-release")
		},
		goos: runtime.GOOS,
	}
}

// probeBrowser is the package-level variable that holds the proveBrowser function.
// Tests can replace this to inject a fake implementation.
var probeBrowser = func(ctx context.Context, dir string) browserProof {
	return proveBrowser(ctx, dir, defaultProbeExec())
}

// proveBrowser runs the browser probe and returns a browserProof.
func proveBrowser(ctx context.Context, runnerDir string, exec probeExec) browserProof {
	scriptPath := filepath.Join(runnerDir, "scripts", "probe-browser.mjs")
	if _, err := os.Stat(scriptPath); err != nil {
		return browserProof{
			State:  "unknown",
			Reason: "probe script not found at " + scriptPath,
		}
	}

	out, err := exec.runScript(ctx, runnerDir)
	if err != nil {
		return browserProof{
			State:  "unknown",
			Reason: "probe script failed: " + err.Error(),
		}
	}

	var result struct {
		OK         bool   `json:"ok"`
		Executable string `json:"executable"`
		Error      string `json:"error"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return browserProof{
			State:  "unknown",
			Reason: "probe script produced invalid JSON",
		}
	}

	executable := result.Executable
	if result.OK {
		return browserProof{
			State:      "launched",
			Executable: executable,
		}
	}

	// ok == false
	proof := browserProof{
		State:      "failed",
		Executable: executable,
		Reason:     scrubPath(result.Error),
	}

	if strings.Contains(result.Error, "Executable doesn't exist") {
		proof.Remedy = "Download the browser with: af runner install"
		return proof
	}

	if exec.goos == "linux" && executable != "" {
		// Read os-release first to check for Alpine, which needs special handling
		// (Chromium from Playwright needs glibc, Alpine uses musl).
		osRel, err := exec.osRelease()
		isAlpine := false
		if err == nil {
			id := parseOSReleaseValue(string(osRel), "ID")
			id = strings.ToLower(strings.Trim(id, `"`))
			isAlpine = id == "alpine"
		}

		if !isAlpine {
			lddOut, err := exec.ldd(ctx, executable)
			if err == nil {
				proof.Missing = parseMissingLibraries(string(lddOut))
			}
		}

		if err == nil {
			proof.Remedy = installCommand(string(osRel), runnerDir, proof.Missing)
		} else {
			proof.Remedy = genericRemedy(proof.Missing)
		}
	} else {
		proof.Remedy = genericRemedy(proof.Missing)
	}

	return proof
}

// scrubPath replaces absolute paths in error messages with <path> to avoid
// leaking user home directories.
func scrubPath(s string) string {
	lines := strings.SplitN(s, "\n", 2)
	first := lines[0]
	replaced := first

	// Handle Windows drive letter paths (C:\, D:\, etc.) first
	// Match pattern like C:\... or D:\... at the start or after a space
	for _, drive := range []string{"C:", "D:", "E:", "F:"} {
		prefix := drive + "\\"
		if idx := strings.Index(replaced, prefix); idx >= 0 {
			// Verify it's at start or preceded by whitespace
			if idx == 0 || (idx > 0 && (replaced[idx-1] == ' ' || replaced[idx-1] == '\t')) {
				end := idx
				// Consume until whitespace or ": " (colon space = error separator)
				for end < len(replaced) {
					if replaced[end] == ' ' || replaced[end] == '\t' || replaced[end] == '\n' {
						break
					}
					// Check for ": " which separates path from error message
					if replaced[end] == ':' && end+1 < len(replaced) && replaced[end+1] == ' ' {
						break
					}
					end++
				}
				replaced = replaced[:idx] + "<path>" + replaced[end:]
			}
		}
	}

	// Common unix home directory patterns
	for _, prefix := range []string{"/home/", "/Users/", "/root/"} {
		if idx := strings.Index(replaced, prefix); idx >= 0 {
			// Verify it's at start or preceded by whitespace
			if idx == 0 || (idx > 0 && (replaced[idx-1] == ' ' || replaced[idx-1] == '\t' || replaced[idx-1] == ':')) {
				end := idx
				for end < len(replaced) && replaced[end] != ' ' && replaced[end] != '\t' && replaced[end] != '\n' && replaced[end] != ':' {
					end++
				}
				replaced = replaced[:idx] + "<path>" + replaced[end:]
			}
		}
	}

	// Also catch any remaining absolute unix paths starting with /
	if strings.HasPrefix(replaced, "/") {
		end := 0
		for end < len(replaced) && replaced[end] != ' ' && replaced[end] != '\t' && replaced[end] != '\n' && replaced[end] != ':' {
			end++
		}
		replaced = "<path>" + replaced[end:]
	}

	return replaced
}

// parseMissingLibraries extracts library names from ldd output lines containing "not found".
func parseMissingLibraries(lddOutput string) []string {
	var missing []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(lddOutput, "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(line, "not found") {
			fields := strings.Fields(line)
			if len(fields) > 0 {
				lib := fields[0]
				if !seen[lib] {
					seen[lib] = true
					missing = append(missing, lib)
				}
			}
		}
	}
	sort.Strings(missing)
	return missing
}

// installCommand returns the remedy command for the given OS release and missing libraries.
func installCommand(osRelease string, runnerDir string, missing []string) string {
	id := parseOSReleaseValue(osRelease, "ID")
	idLike := parseOSReleaseValue(osRelease, "ID_LIKE")

	id = strings.ToLower(strings.Trim(id, `"`))
	idLike = strings.ToLower(strings.Trim(idLike, `"`))

	isDebian := id == "debian" || id == "ubuntu" ||
		strings.Contains(idLike, "debian") || strings.Contains(idLike, "ubuntu")
	isFedora := id == "fedora" || id == "rhel" || id == "centos" ||
		id == "rocky" || id == "almalinux" ||
		strings.Contains(idLike, "fedora") || strings.Contains(idLike, "rhel")
	isAlpine := id == "alpine"

	quotedDir := posixQuote(runnerDir)

	if isDebian {
		return "Install them with: cd " + quotedDir + " && sudo npx playwright install-deps chromium"
	}
	if isFedora {
		if len(missing) == 0 {
			return "Playwright does not install system libraries on this distribution. Install the packages that provide the libraries ldd reports as not found (find them with: sudo dnf provides '*/" + firstOrEmpty(missing) + "'), then run af runner check again."
		}
		return "Playwright does not install system libraries on this distribution. Install the packages that provide " + strings.Join(missing, ", ") + " (find them with: sudo dnf provides '*/" + missing[0] + "'), then run af runner check again."
	}
	if isAlpine {
		return "Chromium from Playwright needs glibc and Alpine uses musl. Run the runner on a glibc distribution such as Debian or Ubuntu."
	}
	return genericRemedy(missing)
}

func genericRemedy(missing []string) string {
	if len(missing) == 0 {
		return "Install the system libraries Chromium needs, then run af runner check again."
	}
	return "Install the missing libraries: " + strings.Join(missing, ", ") + ", then run af runner check again."
}

func parseOSReleaseValue(content, key string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, key+"=") {
			return strings.TrimPrefix(line, key+"=")
		}
	}
	return ""
}

func firstOrEmpty(slice []string) string {
	if len(slice) > 0 {
		return slice[0]
	}
	return ""
}

// posixQuote wraps a string in single quotes and escapes any embedded single quotes.
// ' becomes '\” (end quote, escaped quote, start quote).
func posixQuote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			b.WriteString("'\\''")
		} else {
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('\'')
	return b.String()
}
