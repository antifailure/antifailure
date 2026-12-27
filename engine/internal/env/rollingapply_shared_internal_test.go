package env

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAMigrationThatFailsUnderThePreviousReleaseIsSharedWithoutValues(t *testing.T) {
	err := errors.New(`3_age.sql statement 2: ERROR: invalid input syntax for type integer: "canary" (SQLSTATE 22P02)`)
	require.ErrorContains(t, notAppliedHere(err, false), "canary")
	require.NotContains(t, notAppliedHere(err, true).Error(), "canary")
	require.ErrorContains(t, notAppliedHere(err, true), "statement 2 failed with SQLSTATE 22P02")
}
