package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
)

// The dogfood workflow fails its job when the report says that a check it is
// supposed to make did not run. It finds that out by searching the report for
// sentences this package prints, so a sentence that is reworded leaves the
// search matching nothing and the job green. Here the pattern is read out of
// the workflow and the sentences come out of the code that prints them, so a
// change to either side has to be made to both.
func TestDogfoodFindsTheChecksThatDidNotRun(t *testing.T) {
	workflow, err := os.ReadFile(filepath.Join("..", "..", "..", ".github", "workflows", "dogfood.yml"))
	require.NoError(t, err)
	found := regexp.MustCompile(`grep -E '([^']+)' dogfood-report\.md`).FindAllStringSubmatch(string(workflow), -1)
	require.Len(t, found, 1, "dogfood.yml searches its report for missed checks in one place")

	authz := func(reader *fakeReader, probeErr error, partial bool) string {
		fam := authzSpy()
		fam.probeErr, fam.partial = probeErr, partial
		reg := security.NewRegistry()
		reg.Register(fam)
		run := report.Run{URL: "http://twin.local"}
		securityFindings(context.Background(), testEnv(), reader,
			reg, report.Configure(nil), &run, nil, nil, "", "", 0)
		return run.Markdown()
	}
	stopped := errors.New("the driver timed out")
	reports := map[string]string{
		"the change could not be read":        authz(&fakeReader{changeErr: errors.New("no base ref")}, nil, false),
		"the security check gave nothing":     authz(&fakeReader{profile: codeProfile()}, stopped, false),
		"the security check stopped part way": authz(&fakeReader{profile: codeProfile()}, stopped, true),
		"the access check did not run": func() string {
			run := probed(probe{err: stopped}, func(s string) string { return s })
			return run.Markdown()
		}(),
	}

	alternatives := strings.Split(found[0][1], "|")
	used := map[string]bool{}
	for name, markdown := range reports {
		matched := false
		for _, a := range alternatives {
			if regexp.MustCompile(a).MatchString(markdown) {
				matched, used[a] = true, true
			}
		}
		require.Truef(t, matched, "dogfood.yml would pass a run where %s:\n%s", name, markdown)
	}
	for _, a := range alternatives {
		require.Truef(t, used[a], "dogfood.yml searches for %q, which no report here says", a)
	}
}
