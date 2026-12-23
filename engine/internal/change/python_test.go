package change_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
)

// The documentation rule comes first and claimed every .txt file, so a change to
// what pip installs selected no check at all.
func TestAPythonPackageListIsADependencyAndNotProse(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]change.Surface{
		"requirements.txt":          change.SurfaceDependency,
		"requirements-dev.txt":      change.SurfaceDependency,
		"api/constraints.txt":       change.SurfaceDependency,
		"docs/requirements.txt":     change.SurfaceDependency,
		"requirements/base.txt":     change.SurfaceDependency,
		"api/requirements/dev.txt":  change.SurfaceDependency,
		"constraints/base.txt":      change.SurfaceDependency,
		"dev-requirements.txt":      change.SurfaceDependency,
		"dev-constraints.txt":       change.SurfaceDependency,
		"requirements/README.md":    change.SurfaceDocs,
		"notes.txt":                 change.SurfaceDocs,
		"docs/requirements-list.md": change.SurfaceDocs,
	} {
		require.Equal(t, want, change.SurfaceOf(path, nil), path)
	}
}
