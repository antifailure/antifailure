package masking

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestShapeFullCycle(t *testing.T) {
	key := []byte("cycle test material")
	for start, size := range map[string]int{"11": 90, "aa": 676, "0b00": 4, "0b0": 2, "001": 9, "a-1": 260, "0": 1} {
		seen := map[string]bool{}
		value := start
		for range size {
			require.False(t, seen[value], start)
			seen[value] = true
			value = remapShape(key, value)
		}
		require.Equal(t, start, value)
	}
}

func TestShapeIntegerCycles(t *testing.T) {
	for _, tc := range []struct {
		lo, hi int
		limit  string
	}{{10000, 32767, "32767"}, {32768, 99999, "32767"}, {10000, 32768, "32768"}, {32769, 99999, "32768"}} {
		places := make([]remapPlace, 5)
		for i := range places {
			places[i].set = decimalDigits
		}
		places[0].set = nonzeroDigits
		for i, d := range strconv.Itoa(tc.lo) {
			places[i].rank = int(d - places[i].set[0])
		}
		seen := make([]bool, tc.hi-tc.lo+1)
		for range seen {
			turnShape([]byte("integer test material"), tc.limit, places, tc.limit)
			n := 0
			for _, p := range places {
				n = 10*n + int(p.value()-'0')
			}
			if n < tc.lo || n > tc.hi || seen[n-tc.lo] {
				t.Fatalf("short cycle or wrong side of %s", tc.limit)
			}
			seen[n-tc.lo] = true
		}
	}
}

func TestShapeTwice(t *testing.T) {
	for i := range 128 {
		key := []byte(fmt.Sprintf("cycle test key %05d", i))
		for _, s := range []string{"4417 1234", "0012", "A", "XY", "王", "0b00", "32767", "-32769", "2147483648", "9223372036854775807", strings.Repeat("A-3b", 50)} {
			v := s
			steps := 12
			if s == "0b00" {
				steps = 3
			}
			for range steps {
				next, err := safeShape(key, v)
				require.NoError(t, err)
				require.NotEqual(t, s, *next)
				v = *next

			}
		}
	}
}

func TestShapeLargeAlphabet(t *testing.T) {
	set := shapeSet('王')
	for i := range 12 {
		key := []byte(fmt.Sprintf("single rank key %02d", i))
		seen := map[int]bool{}
		offsets := map[int]bool{}
		for rank := range 128 {
			mapped := singleRank(newPRFStream(key, "single"), rank, len(set))
			require.NotEqual(t, rank, mapped)
			require.False(t, seen[mapped])
			seen[mapped] = true
			offsets[(mapped+len(set)-rank)%len(set)] = true
			require.Equal(t, rank, shuffleRank(newPRFStream(key, "single"), shuffleRank(newPRFStream(key, "single"), rank, len(set), false), len(set), true))
		}
		require.Greater(t, len(offsets), 100)
	}
}
