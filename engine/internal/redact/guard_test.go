package redact

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCredentialAcrossWrites(t *testing.T) {
	r := New()
	r.Register("test-only-credential")
	var out bytes.Buffer
	w := r.RefuseRegistered(&out)
	_, err := w.Write([]byte("safe prefix test-only-"))
	require.NoError(t, err)
	_, err = w.Write([]byte("credential"))
	require.ErrorContains(t, err, "credential")
	require.Equal(t, "safe prefix test-only-", out.String())
}
