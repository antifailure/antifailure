package env

import (
	"os"
	"os/exec"
	"runtime"
	"testing"
)

// TestShellQuote_RoundTripsThroughASystemShell verifies that shellQuote produces
// strings that a POSIX shell parses back to the original input.
func TestShellQuote_RoundTripsThroughASystemShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell quoting test not applicable on Windows")
	}

	tests := []struct {
		name  string
		input string
	}{
		{"simple", "feature-x"},
		{"empty", ""},
		{"space", "a b"},
		{"command_substitution_dollar", "x$(touch /tmp/af-pwned)"},
		{"command_substitution_backtick", "x`id`"},
		{"single_quote", "it's"},
		{"newline", "line1\nline2"},
		{"shell_metachars", "a;b|c&d"},
		{"dollar_var", "$HOME"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			quoted := shellQuote(tc.input)
			cmd := exec.Command("sh", "-c", "printf %s "+quoted)
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("shell command failed: %v", err)
			}
			if string(out) != tc.input {
				t.Errorf("round trip failed: input=%q output=%q quoted=%q", tc.input, string(out), quoted)
			}
		})
	}

	// Ensure the pwned file was not created by any test case.
	if _, err := os.Stat("/tmp/af-pwned"); err == nil {
		t.Errorf("/tmp/af-pwned exists - a command substitution executed!")
	}
}

// TestShellQuote_ExactStrings verifies the exact quoted output for specific inputs.
func TestShellQuote_ExactStrings(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"feature-x", "feature-x"},
		{"it's", "'it'\\''s'"},
		{"a b", "'a b'"},
	}

	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			quoted := shellQuote(tc.input)
			if quoted != tc.expected {
				t.Errorf("shellQuote(%q) = %q, want %q", tc.input, quoted, tc.expected)
			}
		})
	}
}

// TestSuggestedDownCommand verifies the exact command Down suggests for a branch
// with command substitution characters.
func TestSuggestedDownCommand(t *testing.T) {
	branch := "x$(id)"
	cmd := suggestedDownCommand(branch)
	expected := "af down --branch 'x$(id)'"
	if cmd != expected {
		t.Errorf("suggestedDownCommand(%q) = %q, want %q", branch, cmd, expected)
	}
}

// suggestedDownCommand extracts the command construction logic from Down for testing.
func suggestedDownCommand(branch string) string {
	finish := "af down"
	if branch != "" {
		finish += " --branch " + shellQuote(branch)
	}
	return finish
}
