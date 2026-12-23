package redact_test

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

type copyInner struct {
	Text string
	ID   string
}

type copyOuter struct {
	Text    string
	Number  int
	Flag    bool
	List    []string
	Pair    [2]string
	Nested  []copyInner
	Pointer *copyInner
	Map     map[string][]string
	Any     any
	ID      string // not the ID that is kept
	hidden  string
}

func TestCopy_ReachesTextOfEveryKindAndLeavesTheOriginal(t *testing.T) {
	filled := func(s string) copyOuter {
		return copyOuter{
			Text: s, Number: 7, Flag: true, List: []string{s, s}, Pair: [2]string{s, s},
			Nested: []copyInner{{Text: s, ID: "id"}}, Pointer: &copyInner{Text: s, ID: "id"},
			Map: map[string][]string{s: {s}}, Any: copyInner{Text: s, ID: "id"}, ID: s, hidden: "hidden",
		}
	}
	in := filled("a")
	got := redact.Copy(in, func(s string) string { return s + "!" },
		map[redact.Field]bool{{Of: reflect.TypeFor[copyInner](), Name: "ID"}: true})
	require.Equal(t, filled("a!"), got)
	require.Equal(t, filled("a"), in, "the value it was given was changed")
}

// A nil list and an empty one read differently in JSON.
func TestCopy_KeepsNilAndEmptyApart(t *testing.T) {
	same := func(s string) string { return s }
	require.Equal(t, copyOuter{}, redact.Copy(copyOuter{}, same, nil))
	empty := copyOuter{List: []string{}, Nested: []copyInner{}, Map: map[string][]string{}}
	require.Equal(t, empty, redact.Copy(empty, same, nil))
}
