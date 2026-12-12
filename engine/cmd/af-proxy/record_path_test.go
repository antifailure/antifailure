package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

func TestRecordPath_ACredentialInASegmentIsNotKept(t *testing.T) {
	t.Parallel()
	got := mockpack.SanitizePath("/v1/users/real.person@example.org/keys/sk-FAKE0000000000000000000009")
	require.NotContains(t, got, "real.person")
	require.NotContains(t, got, "sk-FAKE")
	require.Contains(t, got, "/v1/users/")
}
