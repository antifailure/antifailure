// Package cli contains the command line interface for the engine.
package cli

import (
	"context"
	"debug/elf"
	_ "embed"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/antifailure/antifailure/engine/internal/runnerpath"
)

// probeScript is the browser probe. It is handed to node on stdin rather than
// read from the runner, so the only code that runs is this file plus whatever
// the runner's own node_modules provides for `import 'playwright'`.
//
//go:embed probe-browser.mjs
var probeScript string

// checkoutProbeKey carries the opt-in to launch a browser from an untrusted
// runner through a context. See withCheckoutProbe.
type checkoutProbeKey struct{}

// withCheckoutProbe returns a context that allows the browser probe to launch
// a runner that runnerpath.Trusted does not vouch for. It is set only when the
// user passes --probe-checkout-runner, because the runner in a checkout is
// code the checkout contains.
func withCheckoutProbe(ctx context.Context) context.Context {
	return context.WithValue(ctx, checkoutProbeKey{}, true)
}

// checkoutProbeAllowed reports whether withCheckoutProbe was applied to ctx.
func checkoutProbeAllowed(ctx context.Context) bool {
	allowed, _ := ctx.Value(checkoutProbeKey{}).(bool)
	return allowed
}

// browserProof is the result of proving the browser can launch.
type browserProof struct {
	State      string   // "launched", "failed", "unknown"
	Executable string   // path to the browser executable
	Reason     string   // why it failed or unknown
	Missing    []string // missing libraries from ELF inspection (linux only)
	Remedy     string   // how to fix it
}

// probeExec holds the execution functions for proving the browser.
// This allows tests to inject fake implementations.
type probeExec struct {
	runScript func(ctx context.Context, dir string) ([]byte, error)
	osRelease func() ([]byte, error)
	goos      string
	// trusted reports whether the runner at dir may be launched without the
	// checkout opt-in. A nil trusted is treated as runnerpath.Trusted, so a
	// probeExec that forgets the field fails closed.
	trusted func(dir string) bool
	// cacheDirs returns the list of cache directories that are considered
	// trusted for browser executables. Default includes the Playwright cache
	// and the runner's local playwright-core browsers directory.
	cacheDirs func() []string
	// needed returns the DT_NEEDED libraries and RUNPATH/RPATH entries for an
	// ELF binary. Default uses debug/elf.
	needed func(path string) (libs []string, runpath []string, err error)
	// libDirs returns the system library search directories. Default includes
	// standard system paths and paths from /etc/ld.so.conf.
	libDirs func() []string
}

// defaultProbeExec returns the production implementation of probeExec.
func defaultProbeExec() probeExec {
	return probeExec{
		runScript: func(ctx context.Context, dir string) ([]byte, error) {
			c, cancel := context.WithTimeout(ctx, 45*time.Second)
			defer cancel()
			cmd := exec.CommandContext(c, "node", "--input-type=module")
			cmd.Dir = dir
			cmd.Stdin = strings.NewReader(probeScript)
			return cmd.CombinedOutput()
		},
		osRelease: func() ([]byte, error) {
			return os.ReadFile("/etc/os-release")
		},
		goos:    runtime.GOOS,
		trusted: runnerpath.Trusted,
		cacheDirs: func() []string {
			var dirs []string
			if p, ok := playwrightBrowsers(); ok && p != "0" {
				dirs = append(dirs, p)
			}
			return dirs
		},
		needed: func(path string) ([]string, []string, error) {
			f, err := elf.Open(path)
			if err != nil {
				return nil, nil, err
			}
			defer func() { _ = f.Close() }()

			libs, err := f.ImportedLibraries()
			if err != nil {
				return nil, nil, err
			}

			var runpath []string
			if s, err := f.DynString(elf.DT_RUNPATH); err == nil {
				for _, v := range s {
					for _, entry := range strings.Split(v, ":") {
						if entry != "" {
							runpath = append(runpath, entry)
						}
					}
				}
			}
			if s, err := f.DynString(elf.DT_RPATH); err == nil {
				for _, v := range s {
					for _, entry := range strings.Split(v, ":") {
						if entry != "" {
							runpath = append(runpath, entry)
						}
					}
				}
			}

			return libs, runpath, nil
		},
		libDirs: func() []string {
			dirs := []string{
				"/lib",
				"/lib64",
				"/usr/lib",
				"/usr/lib64",
				"/usr/lib/x86_64-linux-gnu",
				"/usr/lib/aarch64-linux-gnu",
				"/lib/x86_64-linux-gnu",
				"/lib/aarch64-linux-gnu",
			}

			// Read /etc/ld.so.conf and its includes
			if data, err := os.ReadFile("/etc/ld.so.conf"); err == nil {
				for _, line := range strings.Split(string(data), "\n") {
					line = strings.TrimSpace(line)
					if line == "" || strings.HasPrefix(line, "#") {
						continue
					}
					if strings.HasPrefix(line, "include ") {
						pattern := strings.TrimSpace(strings.TrimPrefix(line, "include"))
						matches, _ := filepath.Glob(pattern)
						dirs = append(dirs, matches...)
					} else {
						dirs = append(dirs, line)
					}
				}
			}

			return dirs
		},
	}
}

// probeBrowser is the package-level variable that holds the proveBrowser function.
// Tests can replace this to inject a fake implementation.
var probeBrowser = func(ctx context.Context, dir string) browserProof {
	return proveBrowser(ctx, dir, defaultProbeExec())
}

// proveBrowser runs the browser probe and returns a browserProof.
func proveBrowser(ctx context.Context, runnerDir string, exec probeExec) browserProof {
	trusted := exec.trusted
	if trusted == nil {
		trusted = runnerpath.Trusted
	}
	// Launching a browser starts node in the runner, which runs the code that
	// sits there. An untrusted runner is named and not launched, unless the
	// user has said this checkout is one they trust.
	if !trusted(runnerDir) && !checkoutProbeAllowed(ctx) {
		return browserProof{
			State: "unknown",
			Reason: stripControl("the runner at " + runnerDir + " is not the installed runner or the one shipped with this binary, " +
				"so its browser was not launched; pass --probe-checkout-runner to launch it, and only on a checkout you trust"),
		}
	}

	out, err := exec.runScript(ctx, runnerDir)
	if err != nil {
		return browserProof{
			State:  "unknown",
			Reason: stripControl("probe script failed: " + err.Error()),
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
			Reason: stripControl("probe script produced invalid JSON"),
		}
	}

	executable := stripControl(result.Executable)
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
		Reason:     stripControl(scrubPath(result.Error)),
	}

	if strings.Contains(result.Error, "Executable doesn't exist") {
		proof.Remedy = "Download the browser with: af runner install"
		return proof
	}

	// Build cacheDirs including runner-specific playwright-core local browsers.
	// A nil func is treated as no directories, so nothing is inspected.
	var cacheDirs []string
	if exec.cacheDirs != nil {
		cacheDirs = exec.cacheDirs()
	}
	if runnerDir != "" {
		cacheDirs = append(cacheDirs, filepath.Join(runnerDir, "node_modules", "playwright-core", ".local-browsers"))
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
			if !executableInCache(executable, cacheDirs) {
				proof.Reason = stripControl("the reported browser path was outside the Playwright cache and was not inspected")
				proof.Remedy = genericRemedy(nil)
				return proof
			}

			// Best effort: if the binary cannot be read, Missing stays empty.
			if exec.needed != nil {
				libs, runpath, err := exec.needed(executable)
				if err == nil {
					var libDirs []string
					if exec.libDirs != nil {
						libDirs = exec.libDirs()
					}
					proof.Missing = missingLibraries(executable, libs, runpath, libDirs)
				}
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

// missingLibraries returns the libraries from libs that are not found in the
// executable's directory, RUNPATH entries, or system library directories.
// Best effort: checks only the binary's direct DT_NEEDED entries (not transitive
// dependencies); never runs an external command.
func missingLibraries(executable string, libs, runpath, libDirs []string) []string {
	exeDir := filepath.Dir(executable)
	missingSet := make(map[string]bool)

	for _, lib := range libs {
		if !safeLibRegex.MatchString(lib) {
			continue
		}

		found := false

		// 1. Check executable's own directory
		if _, err := os.Stat(filepath.Join(exeDir, lib)); err == nil {
			found = true
		}

		// 2. Check RUNPATH entries (expand $ORIGIN)
		if !found {
			for _, rp := range runpath {
				expanded := strings.ReplaceAll(rp, "$ORIGIN", exeDir)
				if _, err := os.Stat(filepath.Join(expanded, lib)); err == nil {
					found = true
					break
				}
			}
		}

		// 3. Check system library directories
		if !found {
			for _, ld := range libDirs {
				if _, err := os.Stat(filepath.Join(ld, lib)); err == nil {
					found = true
					break
				}
			}
		}

		if !found {
			missingSet[lib] = true
		}
	}

	// Convert set to sorted slice
	missing := make([]string, 0, len(missingSet))
	for lib := range missingSet {
		missing = append(missing, lib)
	}
	sort.Strings(missing)
	return safeLibraryNames(missing)
}

// executableInCache reports whether executable is strictly inside one of the
// cacheDirs. The executable must be an absolute path, cleaned, and not escape
// the cache directory via ".." or symlinks. If the file exists, both sides are
// evaluated through EvalSymlinks and re-checked. The file must be a regular file.
func executableInCache(executable string, cacheDirs []string) bool {
	if !filepath.IsAbs(executable) {
		return false
	}
	executable = filepath.Clean(executable)

	for _, cacheDir := range cacheDirs {
		if !filepath.IsAbs(cacheDir) {
			continue
		}
		cacheDir = filepath.Clean(cacheDir)
		if !insideDir(cacheDir, executable) {
			continue
		}

		info, err := os.Stat(executable)
		if err != nil {
			if !os.IsNotExist(err) {
				return false
			}
			// The file is absent, so the lexical check is all there is.
			return true
		}
		if !info.Mode().IsRegular() {
			return false
		}
		realExe, err := filepath.EvalSymlinks(executable)
		if err != nil {
			return false
		}
		realCache, err := filepath.EvalSymlinks(cacheDir)
		if err != nil {
			return false
		}
		return insideDir(realCache, realExe)
	}
	return false
}

// insideDir reports whether path is strictly inside dir (not equal to dir).
func insideDir(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	if rel == "." {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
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

// installCommand returns the remedy command for the given OS release and missing libraries.
func installCommand(osRelease string, runnerDir string, missing []string) string {
	missing = safeLibraryNames(missing)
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
			return "Playwright does not install system libraries on this distribution. Install the packages that provide the libraries Chromium needs and this host lacks (find them with: sudo dnf provides '*/" + firstOrEmpty(missing) + "'), then run af runner check again."
		}
		return "Playwright does not install system libraries on this distribution. Install the packages that provide " + strings.Join(missing, ", ") + " (find them with: sudo dnf provides '*/" + missing[0] + "'), then run af runner check again."
	}
	if isAlpine {
		return "Chromium from Playwright needs glibc and Alpine uses musl. Run the runner on a glibc distribution such as Debian or Ubuntu."
	}
	return genericRemedy(missing)
}

func genericRemedy(missing []string) string {
	missing = safeLibraryNames(missing)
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

var safeLibRegex = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)

// safeLibraryNames keeps only library names that match the safe pattern.
// It preserves order and drops any names containing characters outside
// A-Z a-z 0-9 . _ + -.
func safeLibraryNames(in []string) []string {
	out := make([]string, 0, len(in))
	for _, name := range in {
		if safeLibRegex.MatchString(name) {
			out = append(out, name)
		}
	}
	return out
}

// stripControl removes all control characters and format characters from a string.
// This includes ESC, newline, carriage return, tab, DEL, C1 controls, and
// bidi/format characters (Unicode Cf category).
func stripControl(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
