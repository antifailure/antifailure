// Package cli contains the command line interface for the engine.
package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseMissingLibraries(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected []string
	}{
		{
			name: "two missing libraries",
			input: `	linux-vdso.so.1 (0x00007ffc12345678)
	libatk-1.0.so.0 => not found
	libatk-bridge-2.0.so.0 => not found
	libc.so.6 => /lib/x86_64-linux-gnu/libc.so.6 (0x00007f1234567890)`,
			expected: []string{"libatk-1.0.so.0", "libatk-bridge-2.0.so.0"},
		},
		{
			name:     "no missing",
			input:    `	libc.so.6 => /lib/x86_64-linux-gnu/libc.so.6`,
			expected: []string{},
		},
		{
			name: "duplicate entries",
			input: `	libfoo.so => not found
	libbar.so => not found
	libfoo.so => not found`,
			expected: []string{"libbar.so", "libfoo.so"},
		},
		{
			name:     "empty input",
			input:    "",
			expected: []string{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := parseMissingLibraries(tc.input)
			if len(result) != len(tc.expected) {
				t.Fatalf("expected %v, got %v", tc.expected, result)
			}
			for i := range result {
				if result[i] != tc.expected[i] {
					t.Fatalf("at index %d: expected %q, got %q", i, tc.expected[i], result[i])
				}
			}
		})
	}
}

func TestInstallCommand(t *testing.T) {
	tests := []struct {
		name        string
		osRelease   string
		runnerDir   string
		missing     []string
		contains    string
		contains2   string
		notContains string
	}{
		{
			name:      "ubuntu",
			osRelease: "ID=ubuntu\nID_LIKE=debian\n",
			runnerDir: "/home/user/runner",
			missing:   []string{"libatk-1.0.so.0"},
			contains:  "sudo npx playwright install-deps chromium",
		},
		{
			name:      "debian",
			osRelease: "ID=\"debian\"\nID_LIKE=\"debian\"\n",
			runnerDir: "/opt/runner",
			missing:   []string{"libfoo.so"},
			contains:  "sudo npx playwright install-deps chromium",
		},
		{
			name:        "fedora",
			osRelease:   "ID=fedora\nID_LIKE=\"fedora rhel\"\n",
			runnerDir:   "/home/user/runner",
			missing:     []string{"libatk-1.0.so.0", "libatk-bridge-2.0.so.0"},
			contains:    "Install the packages that provide libatk-1.0.so.0, libatk-bridge-2.0.so.0",
			notContains: "install-deps",
		},
		{
			name:        "rhel",
			osRelease:   "ID=\"rhel\"\nID_LIKE=\"rhel fedora\"\n",
			runnerDir:   "/home/user/runner",
			missing:     []string{"libfoo.so"},
			contains:    "sudo dnf provides '*/libfoo.so'",
			notContains: "install-deps",
		},
		{
			name:        "centos",
			osRelease:   "ID=centos\nID_LIKE=\"rhel fedora\"\n",
			runnerDir:   "/home/user/runner",
			missing:     []string{},
			contains:    "the libraries ldd reports as not found",
			notContains: "install-deps",
		},
		{
			name:      "rocky",
			osRelease: "ID=\"rocky\"\nID_LIKE=\"rhel fedora\"\n",
			runnerDir: "/home/user/runner",
			missing:   []string{"libbar.so"},
			contains:  "sudo dnf provides '*/libbar.so'",
		},
		{
			name:      "almalinux",
			osRelease: "ID=almalinux\nID_LIKE=\"rhel fedora\"\n",
			runnerDir: "/home/user/runner",
			missing:   []string{"libbaz.so"},
			contains:  "sudo dnf provides '*/libbaz.so'",
		},
		{
			name:      "alpine",
			osRelease: "ID=alpine\nID_LIKE=alpine\n",
			runnerDir: "/home/user/runner",
			missing:   []string{"libc.musl-x86_64.so.1"},
			contains:  "glibc and Alpine uses musl",
			contains2: "Debian or Ubuntu",
		},
		{
			name:      "unknown distro",
			osRelease: "ID=unknownos\nID_LIKE=unknown\n",
			runnerDir: "/home/user/runner",
			missing:   []string{"libfoo.so", "libbar.so"},
			contains:  "Install the missing libraries: libfoo.so, libbar.so",
		},
		{
			name:      "quoted values with spaces",
			osRelease: "ID=\"ubuntu\"\nID_LIKE=\"debian\"\n",
			runnerDir: "/home/user/my runner",
			missing:   []string{"libfoo.so"},
			contains:  "'/home/user/my runner'",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := installCommand(tc.osRelease, tc.runnerDir, tc.missing)
			if tc.contains != "" && !strings.Contains(result, tc.contains) {
				t.Errorf("expected result to contain %q, got %q", tc.contains, result)
			}
			// Check contains2 field for alpine test
			if tc.contains2 != "" && !strings.Contains(result, tc.contains2) {
				t.Errorf("expected result to contain %q, got %q", tc.contains2, result)
			}
			if tc.notContains != "" && strings.Contains(result, tc.notContains) {
				t.Errorf("expected result not to contain %q, got %q", tc.notContains, result)
			}
		})
	}
}

func TestProveBrowser_Launched(t *testing.T) {
	ctx := context.Background()
	// Create a temp directory with the probe script
	tmpDir, err := os.MkdirTemp("", "prove-browser-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "probe-browser.mjs"), []byte(""), 0644); err != nil {
		t.Fatal(err)
	}

	exec := probeExec{
		runScript: func(ctx context.Context, dir string) ([]byte, error) {
			return []byte(`{"ok":true,"executable":"/home/user/.cache/ms-playwright/chromium-1234/chrome-linux/chrome"}`), nil
		},
		ldd: func(ctx context.Context, binary string) ([]byte, error) {
			t.Fatal("ldd should not be called on success")
			return nil, nil
		},
		osRelease: func() ([]byte, error) {
			t.Fatal("osRelease should not be called on success")
			return nil, nil
		},
		goos: "linux",
	}
	proof := proveBrowser(ctx, tmpDir, exec)
	if proof.State != "launched" {
		t.Errorf("expected state launched, got %q", proof.State)
	}
	if proof.Executable != "/home/user/.cache/ms-playwright/chromium-1234/chrome-linux/chrome" {
		t.Errorf("unexpected executable: %q", proof.Executable)
	}
	if proof.Reason != "" {
		t.Errorf("expected empty reason, got %q", proof.Reason)
	}
}

func TestProveBrowser_Failed_LibatkMissing_Ubuntu(t *testing.T) {
	ctx := context.Background()
	lddOutput := "	linux-vdso.so.1 (0x00007ffc12345678)\n	libatk-1.0.so.0 => not found\n	libatk-bridge-2.0.so.0 => not found\n	libc.so.6 => /lib/x86_64-linux-gnu/libc.so.6"
	// Create a temp directory with the probe script
	tmpDir, err := os.MkdirTemp("", "prove-browser-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "probe-browser.mjs"), []byte(""), 0644); err != nil {
		t.Fatal(err)
	}

	exec := probeExec{
		runScript: func(ctx context.Context, dir string) ([]byte, error) {
			return []byte(`{"ok":false,"executable":"/home/user/.cache/ms-playwright/chromium-1234/chrome-linux/chrome","error":"browserType.launch: libatk-1.0.so.0: cannot open shared object file"}`), nil
		},
		ldd: func(ctx context.Context, binary string) ([]byte, error) {
			return []byte(lddOutput), nil
		},
		osRelease: func() ([]byte, error) {
			return []byte("ID=ubuntu\nID_LIKE=debian\n"), nil
		},
		goos: "linux",
	}
	proof := proveBrowser(ctx, tmpDir, exec)
	if proof.State != "failed" {
		t.Errorf("expected state failed, got %q", proof.State)
	}
	if len(proof.Missing) != 2 {
		t.Errorf("expected 2 missing libraries, got %d: %v", len(proof.Missing), proof.Missing)
	}
	if proof.Missing[0] != "libatk-1.0.so.0" || proof.Missing[1] != "libatk-bridge-2.0.so.0" {
		t.Errorf("missing libraries not sorted correctly: %v", proof.Missing)
	}
	if !strings.Contains(proof.Remedy, "sudo npx playwright install-deps chromium") {
		t.Errorf("remedy should contain install-deps command, got %q", proof.Remedy)
	}
	if !strings.Contains(proof.Remedy, "'"+tmpDir+"'") {
		t.Errorf("remedy should quote runner dir, got %q", proof.Remedy)
	}
}

func TestProveBrowser_Failed_Fedora(t *testing.T) {
	ctx := context.Background()
	lddOutput := "	libfoo.so => not found\n	libbar.so => not found"
	// Create a temp directory with the probe script
	tmpDir, err := os.MkdirTemp("", "prove-browser-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "probe-browser.mjs"), []byte(""), 0644); err != nil {
		t.Fatal(err)
	}

	exec := probeExec{
		runScript: func(ctx context.Context, dir string) ([]byte, error) {
			return []byte(`{"ok":false,"executable":"/home/user/.cache/ms-playwright/chromium-1234/chrome-linux/chrome","error":"browserType.launch: libfoo.so: cannot open shared object file"}`), nil
		},
		ldd: func(ctx context.Context, binary string) ([]byte, error) {
			return []byte(lddOutput), nil
		},
		osRelease: func() ([]byte, error) {
			return []byte("ID=fedora\nID_LIKE=\"fedora rhel\"\n"), nil
		},
		goos: "linux",
	}
	proof := proveBrowser(ctx, tmpDir, exec)
	if proof.State != "failed" {
		t.Errorf("expected state failed, got %q", proof.State)
	}
	// Libraries are sorted alphabetically, so libbar.so comes before libfoo.so
	if !strings.Contains(proof.Remedy, "libbar.so, libfoo.so") {
		t.Errorf("remedy should name missing libs (sorted), got %q", proof.Remedy)
	}
	if !strings.Contains(proof.Remedy, "sudo dnf provides '*/libbar.so'") {
		t.Errorf("remedy should contain dnf provides for first lib (sorted), got %q", proof.Remedy)
	}
	if strings.Contains(proof.Remedy, "install-deps") {
		t.Errorf("remedy should not mention install-deps for fedora, got %q", proof.Remedy)
	}
}

func TestProveBrowser_Failed_Alpine(t *testing.T) {
	ctx := context.Background()
	// Create a temp directory with the probe script
	tmpDir, err := os.MkdirTemp("", "prove-browser-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "probe-browser.mjs"), []byte(""), 0644); err != nil {
		t.Fatal(err)
	}

	exec := probeExec{
		runScript: func(ctx context.Context, dir string) ([]byte, error) {
			return []byte(`{"ok":false,"executable":"/home/user/.cache/ms-playwright/chromium-1234/chrome-linux/chrome","error":"browserType.launch: some error"}`), nil
		},
		ldd: func(ctx context.Context, binary string) ([]byte, error) {
			t.Fatal("ldd should not be called on alpine")
			return nil, nil
		},
		osRelease: func() ([]byte, error) {
			return []byte("ID=alpine\nID_LIKE=alpine\n"), nil
		},
		goos: "linux",
	}
	proof := proveBrowser(ctx, tmpDir, exec)
	if proof.State != "failed" {
		t.Errorf("expected state failed, got %q", proof.State)
	}
	if !strings.Contains(proof.Remedy, "glibc and Alpine uses musl") {
		t.Errorf("remedy should mention glibc/musl, got %q", proof.Remedy)
	}
	if !strings.Contains(proof.Remedy, "Debian or Ubuntu") {
		t.Errorf("remedy should suggest Debian/Ubuntu, got %q", proof.Remedy)
	}
}

func TestProveBrowser_UnknownOSRelease(t *testing.T) {
	ctx := context.Background()
	// Create a temp directory with the probe script
	tmpDir, err := os.MkdirTemp("", "prove-browser-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "probe-browser.mjs"), []byte(""), 0644); err != nil {
		t.Fatal(err)
	}

	exec := probeExec{
		runScript: func(ctx context.Context, dir string) ([]byte, error) {
			return []byte(`{"ok":false,"executable":"/home/user/.cache/ms-playwright/chromium-1234/chrome-linux/chrome","error":"browserType.launch: some error"}`), nil
		},
		ldd: func(ctx context.Context, binary string) ([]byte, error) {
			return []byte("libfoo.so => not found"), nil
		},
		osRelease: func() ([]byte, error) {
			return nil, os.ErrNotExist
		},
		goos: "linux",
	}
	proof := proveBrowser(ctx, tmpDir, exec)
	if proof.State != "failed" {
		t.Errorf("expected state failed, got %q", proof.State)
	}
	if !strings.Contains(proof.Remedy, "Install the missing libraries") {
		t.Errorf("remedy should be generic when os-release unreadable, got %q", proof.Remedy)
	}
}

func TestProveBrowser_ScriptMissing(t *testing.T) {
	ctx := context.Background()
	exec := probeExec{
		runScript: func(ctx context.Context, dir string) ([]byte, error) {
			t.Fatal("runScript should not be called when script missing")
			return nil, nil
		},
		ldd: func(ctx context.Context, binary string) ([]byte, error) {
			t.Fatal("ldd should not be called")
			return nil, nil
		},
		osRelease: func() ([]byte, error) {
			t.Fatal("osRelease should not be called")
			return nil, nil
		},
		goos: "linux",
	}
	// Use a non-existent directory
	proof := proveBrowser(ctx, "/nonexistent/runner", exec)
	if proof.State != "unknown" {
		t.Errorf("expected state unknown, got %q", proof.State)
	}
	if !strings.Contains(proof.Reason, "probe script not found") {
		t.Errorf("reason should mention missing script, got %q", proof.Reason)
	}
}

func TestProveBrowser_NonJSONOutput(t *testing.T) {
	ctx := context.Background()
	// Create a temp directory with the probe script
	tmpDir, err := os.MkdirTemp("", "prove-browser-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "probe-browser.mjs"), []byte(""), 0644); err != nil {
		t.Fatal(err)
	}

	exec := probeExec{
		runScript: func(ctx context.Context, dir string) ([]byte, error) {
			return []byte("not json at all"), nil
		},
		ldd: func(ctx context.Context, binary string) ([]byte, error) {
			t.Fatal("ldd should not be called")
			return nil, nil
		},
		osRelease: func() ([]byte, error) {
			t.Fatal("osRelease should not be called")
			return nil, nil
		},
		goos: "linux",
	}
	proof := proveBrowser(ctx, tmpDir, exec)
	if proof.State != "unknown" {
		t.Errorf("expected state unknown, got %q", proof.State)
	}
	if !strings.Contains(proof.Reason, "invalid JSON") {
		t.Errorf("reason should mention invalid JSON, got %q", proof.Reason)
	}
}

func TestProveBrowser_ExecutableDoesNotExist(t *testing.T) {
	ctx := context.Background()
	// Create a temp directory with the probe script
	tmpDir, err := os.MkdirTemp("", "prove-browser-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "probe-browser.mjs"), []byte(""), 0644); err != nil {
		t.Fatal(err)
	}

	exec := probeExec{
		runScript: func(ctx context.Context, dir string) ([]byte, error) {
			return []byte(`{"ok":false,"executable":"","error":"Executable doesn't exist at /home/user/.cache/ms-playwright/chromium-1234/chrome-linux/chrome"}`), nil
		},
		ldd: func(ctx context.Context, binary string) ([]byte, error) {
			t.Fatal("ldd should not be called when executable doesn't exist")
			return nil, nil
		},
		osRelease: func() ([]byte, error) {
			t.Fatal("osRelease should not be called")
			return nil, nil
		},
		goos: "linux",
	}
	proof := proveBrowser(ctx, tmpDir, exec)
	if proof.State != "failed" {
		t.Errorf("expected state failed, got %q", proof.State)
	}
	if proof.Remedy != "Download the browser with: af runner install" {
		t.Errorf("remedy should be 'af runner install', got %q", proof.Remedy)
	}
}

func TestProveBrowser_Darwin_NoLDD(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("test only relevant on darwin to verify ldd not called")
	}
	ctx := context.Background()
	lddCalled := false
	// Create a temp directory with the probe script
	tmpDir, err := os.MkdirTemp("", "prove-browser-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "probe-browser.mjs"), []byte(""), 0644); err != nil {
		t.Fatal(err)
	}

	exec := probeExec{
		runScript: func(ctx context.Context, dir string) ([]byte, error) {
			return []byte(`{"ok":false,"executable":"/Users/user/.cache/ms-playwright/chromium-1234/chrome-mac/Chromium.app/Contents/MacOS/Chromium","error":"some error"}`), nil
		},
		ldd: func(ctx context.Context, binary string) ([]byte, error) {
			lddCalled = true
			return nil, nil
		},
		osRelease: func() ([]byte, error) {
			return []byte("ID=macos\n"), nil
		},
		goos: "darwin",
	}
	proof := proveBrowser(ctx, tmpDir, exec)
	if lddCalled {
		t.Error("ldd should not be called on darwin")
	}
	if proof.State != "failed" {
		t.Errorf("expected state failed, got %q", proof.State)
	}
}

func TestScrubPath(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "home directory path",
			input:    "/Users/someone/.cache/ms-playwright/chromium-1234/chrome-linux/chrome: error",
			expected: "<path>: error",
		},
		{
			name:     "linux home path",
			input:    "/home/user/.cache/ms-playwright/chromium-1234/chrome-linux/chrome: error",
			expected: "<path>: error",
		},
		{
			name:     "windows path",
			input:    "C:\\Users\\user\\AppData\\Local\\ms-playwright\\chromium-1234\\chrome-win\\chrome.exe: error",
			expected: "<path>: error",
		},
		{
			name:     "only first line kept",
			input:    "first line with /home/user/path\nsecond line",
			expected: "first line with <path>",
		},
		{
			name:     "no path",
			input:    "just an error message",
			expected: "just an error message",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := scrubPath(tc.input)
			if result != tc.expected {
				t.Errorf("expected %q, got %q", tc.expected, result)
			}
		})
	}
}

// TestProbeBrowser_RealScript runs the actual probe-browser.mjs script with a stub
// playwright that rejects launch. This test is skipped if node is not on PATH.
func TestProbeBrowser_RealScript(t *testing.T) {
	// Check if node is available
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not on PATH")
	}

	// Create a temp directory with a stub playwright
	tmpDir, err := os.MkdirTemp("", "probe-browser-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	// Create node_modules/playwright/index.mjs
	playwrightDir := filepath.Join(tmpDir, "node_modules", "playwright")
	if err := os.MkdirAll(playwrightDir, 0755); err != nil {
		t.Fatal(err)
	}

	stubContent := `export const chromium = {
  launch: async () => { throw new Error("browserType.launch: libatk-1.0.so.0: cannot open shared object file\nmore"); },
  executablePath: () => "/fake/path/chrome",
};`
	if err := os.WriteFile(filepath.Join(playwrightDir, "index.mjs"), []byte(stubContent), 0644); err != nil {
		t.Fatal(err)
	}

	// Create scripts/probe-browser.mjs that uses our stub
	scriptsDir := filepath.Join(tmpDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Copy the real probe script but modify the import to use relative path
	// The script is in the runner directory, which is at ../../runner from engine/internal/cli
	realScript, err := os.ReadFile("../../../runner/scripts/probe-browser.mjs")
	if err != nil {
		t.Fatal(err)
	}
	// Replace the import to use our stub
	modifiedScript := strings.Replace(string(realScript), "import { chromium } from 'playwright'", "import { chromium } from '../node_modules/playwright/index.mjs'", 1)
	if err := os.WriteFile(filepath.Join(scriptsDir, "probe-browser.mjs"), []byte(modifiedScript), 0644); err != nil {
		t.Fatal(err)
	}

	// Run the script
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "scripts/probe-browser.mjs")
	cmd.Dir = tmpDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		// The script exits 0 always, so err would be from context timeout or similar
		t.Logf("script exited with error: %v", err)
	}

	output := strings.TrimSpace(string(out))
	t.Logf("script output: %s", output)

	var result struct {
		OK         bool   `json:"ok"`
		Executable string `json:"executable"`
		Error      string `json:"error"`
	}
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatalf("output is not valid JSON: %s", output)
	}
	if result.OK {
		t.Errorf("expected ok=false, got true")
	}
	if !strings.Contains(result.Error, "libatk-1.0.so.0") {
		t.Errorf("error should mention libatk, got %q", result.Error)
	}
	if strings.Contains(result.Error, "\n") {
		t.Errorf("error should be single line, got %q", result.Error)
	}
}
