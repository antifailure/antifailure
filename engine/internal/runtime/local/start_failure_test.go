package local

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

func TestStartupDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name, detail string
		code         aferrors.Code
		hint         bool
	}{
		{"entrypoint", "exec /app: exec format error", aferrors.AFRUN005, true},
		{"daemon", "starting web: exec format error", aferrors.AFRUN040, true},
		{"other failure", "exec /app: permission denied", aferrors.AFRUN005, false},
		{"timeout", "exec format error", aferrors.AFRUN004, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := aferrors.Coded(tc.code, "service", "web", "code", "255", "detail", tc.detail)
			original := e.Message()
			err := startupDiagnostic(e, tc.detail)
			var got *aferrors.Error
			require.ErrorAs(t, err, &got)
			require.Equal(t, tc.code, got.Code())
			if !tc.hint {
				require.Equal(t, original, got.Message())
				return
			}
			require.Contains(t, got.Message(), "processor")
			require.Contains(t, got.Message(), "web")
			require.Contains(t, got.NextStep(), "image")
			if tc.code == aferrors.AFRUN040 {
				require.Contains(t, got.Fields["detail"], "processor")
			}
		})
	}
}

func TestMissingMakeAtStart(t *testing.T) {
	for _, tc := range []struct {
		detail string
		hint   bool
	}{
		{"sh: 1: make: not found", true},
		{"make: target not found", false},
		{"sh: 1: cmake: not found", false},
	} {
		e := aferrors.Coded(aferrors.AFRUN005, "service", "web", "code", "127")
		err := startupDiagnostic(e, tc.detail)
		var got *aferrors.Error
		require.ErrorAs(t, err, &got)
		require.Equal(t, tc.hint, strings.Contains(got.NextStep(), "make"))
	}
}
