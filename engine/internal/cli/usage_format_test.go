package cli

import (
	"testing"

	"github.com/antifailure/antifailure/engine/internal/env"
)

func TestFormatUsage(t *testing.T) {
	tests := []struct {
		name string
		u    *env.Usage
		want string
	}{
		{
			name: "nil prints nothing",
			u:    nil,
			want: "",
		},
		{
			name: "provider",
			u:    &env.Usage{InputTokens: 12345, OutputTokens: 678, Calls: 19, Source: "provider"},
			want: "model: 12,345 input and 678 output tokens in 19 calls",
		},
		{
			name: "cassette is marked as replayed and not billed",
			u:    &env.Usage{InputTokens: 12345, OutputTokens: 678, Calls: 19, Source: "cassette"},
			want: "model: 12,345 input and 678 output tokens in 19 calls (replayed from a recording, not billed this run)",
		},
		{
			name: "mixed is marked as part live and part replayed",
			u:    &env.Usage{InputTokens: 12345, OutputTokens: 678, Calls: 19, Source: "mixed"},
			want: "model: 12,345 input and 678 output tokens in 19 calls (part live, part replayed)",
		},
		{
			name: "one unreported call is singular",
			u:    &env.Usage{InputTokens: 100, OutputTokens: 5, Calls: 1, UnreportedCalls: 1, Source: "provider"},
			want: "model: 100 input and 5 output tokens in 1 call; 1 call reported no usage and counts as zero",
		},
		{
			name: "many unreported calls are plural",
			u:    &env.Usage{InputTokens: 1000, OutputTokens: 0, Calls: 4, UnreportedCalls: 3, Source: "provider"},
			want: "model: 1,000 input and 0 output tokens in 4 calls; 3 calls reported no usage and count as zero",
		},
		{
			name: "numbers over 999999 group by millions",
			u:    &env.Usage{InputTokens: 1234567, OutputTokens: 999999, Calls: 1000000, Source: "provider"},
			want: "model: 1,234,567 input and 999,999 output tokens in 1,000,000 calls",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatUsage(tt.u); got != tt.want {
				t.Errorf("formatUsage() =\n  %q\nwant\n  %q", got, tt.want)
			}
		})
	}
}

func TestGroupDigits(t *testing.T) {
	tests := map[int64]string{
		0:       "0",
		999:     "999",
		1000:    "1,000",
		999999:  "999,999",
		1000000: "1,000,000",
		-1234:   "-1,234",
	}
	for n, want := range tests {
		if got := groupDigits(n); got != want {
			t.Errorf("groupDigits(%d) = %q, want %q", n, got, want)
		}
	}
}
