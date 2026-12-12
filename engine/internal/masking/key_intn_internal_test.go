package masking

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A draw among a power of two number of choices used to loop forever, because
// the rejection bound is exactly 2^32 there and wrapped to zero in 32 bits.
func TestIntn_PowerOfTwoReturns(t *testing.T) {
	t.Parallel()
	for _, n := range []int{2, 4, 16, 64, 256, 4096, 1 << 20} {
		s := newPRFStream([]byte("a-subkey-for-the-test-0123456789"), "input")
		done := make(chan int, 1)
		go func() { done <- s.intn(n) }()
		select {
		case v := <-done:
			require.GreaterOrEqual(t, v, 0)
			require.Less(t, v, n)
		case <-time.After(5 * time.Second):
			t.Fatalf("intn(%d) did not return", n)
		}
	}
}

// Draws among other counts must be what they were before the bound was widened,
// or every masked value in every golden would change.
func TestIntn_NonPowerOfTwoUnchanged(t *testing.T) {
	t.Parallel()
	s := newPRFStream([]byte("a-subkey-for-the-test-0123456789"), "input")
	got := []int{s.intn(10), s.intn(7), s.intn(1000), s.intn(3)}
	old := newPRFStream([]byte("a-subkey-for-the-test-0123456789"), "input")
	want := make([]int, 0, 4)
	for _, n := range []int{10, 7, 1000, 3} {
		const span = uint64(1) << 32
		limit := uint32(span - (span % uint64(n)))
		for {
			v := uint32(old.next())<<24 | uint32(old.next())<<16 | uint32(old.next())<<8 | uint32(old.next())
			if v < limit {
				want = append(want, int(v%uint32(n)))
				break
			}
		}
	}
	require.Equal(t, want, got)
}
