package env

import (
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Where no key was made yet, two databases that are masked at the same moment each made
// their own, and the same address became two different ones. Two handles stand for two
// processes.
func TestMaskingKey_TwoAtTheSameMomentGetTheSame(t *testing.T) {
	for range 10 {
		dir := filepath.Join(t.TempDir(), state.DirName)
		var at []*session
		for range 2 {
			db, err := state.Open(t.Context(), dir)
			require.NoError(t, err)
			at = append(at, &session{db: db})
		}
		o, err := New(Options{Root: t.TempDir(), Branch: "work", Getenv: func(string) string { return "" },
			Manifest: &schema.Manifest{Name: "keys"}})
		require.NoError(t, err)

		keys, errs := make([]*masking.Key, 16), make([]error, 16)
		begin := make(chan struct{})
		var all sync.WaitGroup
		for i := range keys {
			all.Go(func() { <-begin; keys[i], errs[i] = o.MaskingKey(t.Context(), at[i%2]) })
		}
		close(begin)
		all.Wait()
		for i := range keys {
			require.NoError(t, errs[i])
			require.Equal(t, keys[0], keys[i], "number %d masks in its own way", i)
		}
		later, err := o.MaskingKey(t.Context(), at[1])
		require.NoError(t, err)
		require.Equal(t, keys[0], later, "a run after it masks in another way")
		for _, s := range at {
			require.NoError(t, s.db.Close())
		}
	}
}
