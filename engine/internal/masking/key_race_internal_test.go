package masking

import (
	"sync"
	"testing"
)

// Sub is called from every transform, and the cache behind it is a map. Run with
// the race detector this fails when the map is touched without the lock.
func TestKeySubIsSafeFromManyGoroutines(t *testing.T) {
	t.Parallel()
	k, err := NewKeyFromBytes([]byte("a-test-master-key-for-race-0000"))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				k.Sub(Column{Schema: "public", Table: "t", Name: string(rune('a' + (i+j)%20))})
			}
		}(i)
	}
	wg.Wait()
}
