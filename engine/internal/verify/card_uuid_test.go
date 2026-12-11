package verify_test

import (
	"crypto/rand"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/verify"
)

// A remapped key whose leading groups were all digits, 16 of them, passing the
// Luhn check with a real issuer prefix, was reported as a payment card and
// failed a golden's verification about one run in fifty on an id column. These
// three are outputs of uuid_remap found by the measurement that showed it, and
// each matched before a UUID stopped being read as a card.
var remappedUUIDsThatLookedLikeCards = []string{
	"49649691-3439-4891-b0ba-614771aeb34f",
	"65155864-0999-4731-ae62-5fdf9836671a",
	"52140548-6025-4414-8f46-710ea0c507a6",
}

func TestPaymentCard_AUUIDIsNeverACard(t *testing.T) {
	t.Parallel()
	card := detector(t, "payment-card")
	for _, u := range remappedUUIDsThatLookedLikeCards {
		require.False(t, card.Match(u), u)
		require.False(t, card.Match(strings.ToUpper(u)), u)
		require.False(t, card.Match("account "+u+" was renamed"), "inside a sentence: "+u)
		require.False(t, card.Match("{"+u+"}"), "braced: "+u)
		require.False(t, card.Match(`"`+u+`","`+u+`"`), "in a list: "+u)
		require.False(t, card.Match("urn:uuid:"+u), "urn: "+u)
	}
}

// Two UUIDs one character apart share the character between them, so the
// second has to be found after the first is set aside.
func TestPaymentCard_UUIDsOneCharacterApartAreBothSetAside(t *testing.T) {
	t.Parallel()
	card := detector(t, "payment-card")
	a, b := remappedUUIDsThatLookedLikeCards[0], remappedUUIDsThatLookedLikeCards[1]
	require.False(t, card.Match(a+" "+b))
	require.False(t, card.Match(a+","+b))
	require.False(t, card.Match(a+" "+b+" "+remappedUUIDsThatLookedLikeCards[2]))
}

// uuid typed columns are not read at all, which is the other half: nothing in
// such a column can be reported.
func TestKindOf_AUUIDColumnIsNotRead(t *testing.T) {
	t.Parallel()
	require.Equal(t, "structural", verify.KindOf("uuid"))
}

// Real card numbers are still found, in every way anybody writes one.
func TestPaymentCard_RealCardsAreStillFound(t *testing.T) {
	t.Parallel()
	card := detector(t, "payment-card")
	for _, v := range []string{
		"4111111111111111",
		"4111 1111 1111 1111",
		"4111-1111-1111-1111",
		"5500 0000 0000 0004",
		"3782 822463 10005",   // American Express, 4 6 5
		"3056 930902 5904",    // Diners, 4 6 4
		"6011 1111 1111 1117", // Discover
		"4111 1111 1111 1111 003",
		"card on file: 5500-0000-0000-0004, thanks",
		"please charge 4111 1111 1111 1111 today",
		"Visa 4012888888881881.",
	} {
		require.True(t, card.Match(v), v)
	}
}

// The verifier is the last line that catches unmasked data, so it errs toward
// finding: a card written in any grouping, with any mix of separators, alone or
// in a sentence, is still a card. Only a token with a UUID's whole shape is set
// aside.
func TestPaymentCard_EveryGroupingIsStillFound(t *testing.T) {
	t.Parallel()
	card := detector(t, "payment-card")
	for _, v := range []string{
		"41111111 11111111",       // 8 8
		"41111111-11111111",       // 8 8, hyphen
		"411111 1111111111",       // 6 10
		"4111-111111111111",       // 4 12
		"4111 11111111 1111",      // uneven
		"4111-1111 1111-1111",     // mixed separators
		"41 11 11 11 11 11 11 11", // pairs
		"4 1 1 1 1 1 1 1 1 1 1 1 1 1 1 1",
		"3782 822463 10005",
		"3782-82246310005",
	} {
		require.True(t, card.Match(v), "alone: "+v)
		require.True(t, card.Match("card on file: "+v+", thanks"), "in a sentence: "+v)
		require.True(t, card.Match("ref 8f3c1a2e-0b7d-4c55-9a10-6d2e4b7f1c33 paid with "+v), "beside a uuid: "+v)
	}
}

// Digit runs are not UUIDs, and only a whole UUID shape is set aside.
func TestPaymentCard_AnAllDigitUUIDIsNotACardAndAPartialOneIsStillRead(t *testing.T) {
	t.Parallel()
	card := detector(t, "payment-card")
	// Every group digits, the first 16 digits a Luhn valid Visa number.
	allDigits := "41111111-1111-1111-1111-111111111111"
	for _, v := range []string{
		allDigits, "{" + allDigits + "}", "urn:uuid:" + allDigits, strings.ToUpper(allDigits),
		"id " + allDigits + " done", allDigits + "," + allDigits,
	} {
		require.False(t, card.Match(v), v)
	}
	// A truncated one is not a UUID, so a card number in it is still found.
	require.True(t, card.Match("41111111-1111-1111"), "digits that are not a whole UUID")
	// A longer hex token that merely contains a UUID's shape is not set aside
	// on the strength of that shape alone.
	require.False(t, card.Match("a"+allDigits), "glued to a letter it is part of a token")
}

// Whatever key remaps it, a UUID is never a card. Random UUIDs, and UUIDs
// forced to be as digit heavy as possible, which is where the old reading broke.
func TestPaymentCard_PropertyNoUUIDIsEverACard(t *testing.T) {
	t.Parallel()
	card := detector(t, "payment-card")
	digitsOnly := func(n int) string {
		b := make([]byte, n)
		_, _ = rand.Read(b)
		out := make([]byte, n)
		for i := range b {
			out[i] = '0' + b[i]%10
		}
		return string(out)
	}
	for i := 0; i < 20000; i++ {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		u := fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
		require.False(t, card.Match(u), u)
		d := digitsOnly(32)
		heavy := d[0:8] + "-" + d[8:12] + "-" + d[12:16] + "-" + d[16:20] + "-" + d[20:32]
		require.False(t, card.Match(heavy), heavy)
	}
}
