package cli

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestAfTest_PgurlRechecksRunningCopy(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m.Database.Provider = schema.DBPgURL
	f.up = true
	f.upErr = errors.New("this copy needs a new login")
	_, _, err := afTest(t, t.Context(), f, CheckOptions{Only: []string{"pay"}})
	require.Error(t, err)
	require.Equal(t, []string{"status", "up"}, f.calls)
}

func TestAfTest_PgurlChecksServiceLoginBeforeExec(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m.Database.Provider = schema.DBPgURL
	f.m.Checks = []schema.Check{{Name: "permissions", Service: "web"}}
	f.up = true
	f.upErr = errors.New("this copy needs a new login")
	_, _, err := afTest(t, t.Context(), f, CheckOptions{Only: []string{"permissions"}})
	require.Error(t, err)
	require.Equal(t, []string{"status", "up"}, f.calls)
}

func TestPgurlPartialReportsRunningGolden(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m.Database.Provider = schema.DBPgURL
	f.up = true
	f.copied.Golden = "gv_first"
	_, out, err := afTest(t, t.Context(), f, CheckOptions{Only: []string{"pay"}})
	require.NoError(t, err)
	require.Equal(t, "gv_first", out.Run.Golden)
}
