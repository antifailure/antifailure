package verify_test

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/verify"
)

func TestPackApplied(t *testing.T) {
	rules := map[string]verify.AppliedRule{}
	for i := range 3000 {
		rules[fmt.Sprintf("\"public\".\"table_%d\".\"column_%d\"", i/20, i)] = verify.AppliedRule{Transform: "email", Group: i % 7}
	}
	packed := verify.PackApplied(rules)
	require.NotEmpty(t, packed)
	require.Less(t, len(packed), 40000, "3000 columns")
	require.Equal(t, rules, verify.Report{Applied: packed}.AppliedRules())

	require.Empty(t, verify.PackApplied(nil))
	require.Nil(t, verify.Report{}.AppliedRules())
	require.Nil(t, verify.Report{Applied: "no list"}.AppliedRules())
	require.Nil(t, verify.Report{Applied: packed[:len(packed)/2/4*4]}.AppliedRules())

	r := rand.New(rand.NewPCG(1, 2))
	for i := range 20000 {
		rules[fmt.Sprintf("%x%x%d", r.Uint64(), r.Uint64(), i)] = verify.AppliedRule{Transform: "email"}
	}
	require.Empty(t, verify.PackApplied(rules), "a list that is too long is left out")
}
