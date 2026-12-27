package detect_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
)

// Replay every fixture against the local pass, then add an unrelated
// image and a related image. Compare the complete original services
// in order, including their command, role, port and build.
func checkDeploymentAddition(t *testing.T, root string, files fstest.MapFS, before *detect.Result) {
	t.Helper()
	main, err := detect.Run(t.Context(), files, root, detect.Options{Analyzers: detect.DefaultAnalyzers()})
	require.NoError(t, err)
	for _, image := range []string{"unrelated-fixture-7265", filepath.Base(root)} {
		fsys := maps.Clone(files)
		var containers []map[string]string
		for i, s := range main.Draft.Services {
			base := image
			if image != "unrelated-fixture-7265" && s.Path != "" && s.Path != "." {
				base = path.Base(s.Path)
			}
			containers = append(containers, map[string]string{"name": fmt.Sprintf("extra-%d", i), "image": "example.invalid/" + base})
		}
		containers = append(containers, map[string]string{"name": "extra", "image": "example.invalid/" + image})
		body, err := json.Marshal(map[string]any{"family": "extra", "containerDefinitions": containers})
		require.NoError(t, err)
		fsys["zz-extra-task.json"] = &fstest.MapFile{Data: body}
		after, err := detect.Run(t.Context(), fsys, root, detect.Options{})
		require.NoError(t, err)
		require.Equal(t, main.Questions, after.Questions)
		require.GreaterOrEqual(t, len(after.Draft.Services), len(main.Draft.Services))
		for i, svc := range main.Draft.Services {
			want, err := json.Marshal(svc)
			require.NoError(t, err)
			got, err := json.Marshal(after.Draft.Services[i])
			require.NoError(t, err)
			require.Equal(t, want, got)
			require.Equal(t, svc, after.Draft.Services[i])
		}
		if image == "unrelated-fixture-7265" {
			require.Equal(t, before.Draft.Services, after.Draft.Services)
		}
	}
	t.Logf("additive fixture: %d services", len(main.Draft.Services))
}
