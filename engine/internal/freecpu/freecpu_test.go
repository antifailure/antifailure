package freecpu

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A machine shared by twelve jobs tells each of them about all its processors.
func TestFreeCPUs_WhatTheNeighboursUseIsNotFree(t *testing.T) {
	require.Equal(t, 24, free(32, "7.31 6.02 5.00 3/900 1234\n"))
	require.Equal(t, 0, free(32, "71.72 54.49 41.57 58/6029 99\n"), "never below none")
	require.Equal(t, 32, free(32, "0.00 0.00 0.00 1/80 1\n"))
	require.Equal(t, 32, free(32, "not a load"), "a line it cannot read changes nothing")
}
