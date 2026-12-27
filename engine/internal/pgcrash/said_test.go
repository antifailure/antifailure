package pgcrash

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestADatabaseErrorIsCleanedBeforeItIsKept(t *testing.T) {
	red := redact.New()
	require.True(t, red.Register("correct-horse-battery-staple"))
	err := errors.New("Key (token)=(correct-horse-battery-staple)\x1b[31m is not present")
	invs := []schema.Invariant{{Name: "a"}}

	kept := unevaluatedSides(invs, "asking it", err, red)[0].Error
	require.Contains(t, kept, "is not present")
	require.NotContains(t, kept, "correct-horse")
	require.NotContains(t, kept, "\x1b")
	require.Equal(t, "asking it: it could not be asked", unevaluatedSides(invs, "asking it", err, nil)[0].Error)

	var res Result
	res.judge(Options{Redact: red}, err, nil, 0)
	require.NotEmpty(t, res.Unverified)
	require.NotContains(t, res.Unverified[0].Detail, "correct-horse")
}
