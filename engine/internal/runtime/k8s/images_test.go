package k8s

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// What k3d 5.9.0 prints, with exit status 0, when no node could import the image.
const importedNothing = `INFO[0004] Importing images into nodes...
ERRO[0005] failed to import images in node 'k3d-dev-server-0': Exec process failed with exit code '1': Logs from failed access process:
ctr: content digest sha256:15b5b509: not found
INFO[0006] Successfully imported image(s)
INFO[0006] Successfully imported 1 image(s) into 1 cluster(s)`

const copiedNothing = `ERRO[0003] failed to copy image tar '/tmp/i.tar' to tools node! Error below:
INFO[0006] Successfully imported image(s)`

const imported = `INFO[0004] Importing images into nodes...
INFO[0006] Successfully imported image(s)`

// fakeTools puts a k3d and a docker on PATH that write down how they were called. k3d
// answers a named image with direct and an archive with archive.
func fakeTools(t *testing.T, direct, archive string) func() []string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-ins for k3d and docker are shell scripts")
	}
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	write := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755))
	}
	write("direct.txt", direct)
	write("archive.txt", archive)
	write("k3d", "#!/bin/sh\necho \"k3d $*\" >> '"+calls+"'\ncase \"$*\" in *.tar) cat '"+dir+"/archive.txt' ;; *) cat '"+dir+"/direct.txt' ;; esac\n")
	write("docker", "#!/bin/sh\necho \"docker $*\" >> '"+calls+"'\n")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() []string {
		said, err := os.ReadFile(calls)
		require.NoError(t, err)
		return strings.Split(strings.TrimSpace(string(said)), "\n")
	}
}

func TestEnsure_AnImageK3dDidNotImportIsCopiedAsOnePlatform(t *testing.T) {
	for name, said := range map[string]string{"import": importedNothing, "copy": copiedNothing} {
		t.Run(name, func(t *testing.T) {
			calls := fakeTools(t, said, imported)
			l := &LocalClusterLoader{Tool: "k3d", Cluster: "dev"}
			ref, err := l.Ensure(context.Background(), "example/app:1")
			require.NoError(t, err)
			require.Equal(t, "example/app:1", ref)
			got := calls()
			require.Len(t, got, 3)
			require.Equal(t, "k3d image import --cluster dev example/app:1", got[0])
			require.Contains(t, got[1], "docker save --platform linux/"+runtime.GOARCH)
			require.Contains(t, got[2], ".tar")

			_, err = l.Ensure(context.Background(), "example/app:1")
			require.NoError(t, err)
			require.Len(t, calls(), 3, "an image that arrived is not copied again")
		})
	}
}

func TestEnsure_AnImageThatNeverArrivedIsAnError(t *testing.T) {
	calls := fakeTools(t, importedNothing, importedNothing)
	l := &LocalClusterLoader{Tool: "k3d", Cluster: "dev"}
	_, err := l.Ensure(context.Background(), "example/app:1")
	require.ErrorContains(t, err, "AF-RUN-040")
	require.ErrorContains(t, err, "content digest sha256:15b5b509: not found")

	_, err = l.Ensure(context.Background(), "example/app:1")
	require.Error(t, err, "a copy that failed must not be remembered as done")
	require.Len(t, calls(), 6)
}

func TestEnsure_AnImageThatArrivedIsCopiedOnce(t *testing.T) {
	calls := fakeTools(t, imported, importedNothing)
	_, err := (&LocalClusterLoader{Tool: "k3d", Cluster: "dev"}).Ensure(context.Background(), "example/app:1")
	require.NoError(t, err)
	require.Len(t, calls(), 1)
}
