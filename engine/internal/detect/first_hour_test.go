package detect_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// One root program, two packages and the image that serves the reader.
func readerFiles() map[string]string {
	return map[string]string{
		"go.mod": "module example.test/reader/v2\n\ngo 1.24\n",
		"main.go": `package main
import (
	"net/http"
	"example.test/reader/v2/internal/cli"
)
func main() { cli.Options(); http.ListenAndServe(":8080", nil) }`,
		"internal/cli/cli.go":              "package cli\nfunc Options() {}\n",
		"internal/database/migrations.go":  "package database\nvar steps = []string{\"CREATE TABLE feeds (id int)\"}\n",
		"internal/ui/templates/login.html": `<form action="/login"><button>Sign in</button></form>`,
		"packaging/debian/Dockerfile":      "FROM debian\nCMD [\"make\",\"deb\"]\n",
		"packaging/rpm/Dockerfile":         "FROM fedora\nENTRYPOINT [\"/build-package\"]\n",
		"packaging/docker/Dockerfile":      "FROM scratch\nCOPY reader /usr/bin/reader\nEXPOSE 8080\nENTRYPOINT [\"/usr/bin/reader\"]\n",
		"reader":                           "test binary",
		"compose.yaml":                     "services:\n  db: {image: postgres:17}\n",
	}
}

func TestReaderPackaging(t *testing.T) {
	files := readerFiles()
	files["contrib/helper/Dockerfile"] = "FROM alpine\nCMD make\n"
	files["build/package/Dockerfile"] = "FROM alpine\nCMD make\n"
	files["Dockerfile.rpm"] = "FROM fedora\nCMD build\n"
	files["linux/Dockerfile"] = "FROM debian\nRUN dpkg-deb -b out\n"
	files["release/Dockerfile"] = "FROM fedora\nRUN rpmbuild -bb app.spec\n"
	files["sandbox/Dockerfile"] = "FROM alpine\nCMD /build-tool\n"
	res := run(t, "reader", files)
	require.Len(t, res.Draft.Services, 1)
	s := res.Draft.Services[0]
	require.NotNil(t, s.Build)
	require.Equal(t, "packaging/docker/Dockerfile", s.Build.Dockerfile)
	require.Equal(t, 8080, s.Port)
	require.Empty(t, s.Command)
	require.Empty(t, s.Path)
	for _, other := range []string{"build/package/Dockerfile", "sandbox/Dockerfile", "packaging/debian/Dockerfile", "packaging/rpm/Dockerfile", "Dockerfile.rpm", "linux/Dockerfile", "release/Dockerfile", "contrib/helper/Dockerfile"} {
		require.Contains(t, res.UnassignedImages, other)
	}
	requireDraftValidates(t, res.Draft, files)
}

func TestPackageOutputCannotReplaceServer(t *testing.T) {
	for _, tool := range []string{"dpkg-deb -b root", "rpmbuild -ba reader.spec"} {
		files := map[string]string{
			"Dockerfile.prod":  "FROM debian\nRUN " + tool + "\n",
			"Dockerfile":       "FROM debian AS builder\nRUN " + tool + "\nFROM scratch\nEXPOSE 8080\nCMD /reader\n",
			"other/Dockerfile": "FROM scratch\nEXPOSE 9090\nCMD /other\n",
		}
		res := run(t, "reader", files)
		require.Len(t, res.Draft.Services, 2)
		require.Equal(t, "Dockerfile", serviceNamed(t, res.Draft, "reader").Build.Dockerfile)
		require.Contains(t, res.UnassignedImages, "Dockerfile.prod")
	}
}

func TestReaderSignupNeedsAPage(t *testing.T) {
	files := readerFiles()
	files["README.md"] = "There is no /signup route."
	files["internal/ui/templates/old.html"] = `<!-- <a href="/signup">Removed</a> -->`
	files["internal/ui/client.go"] = `package ui
func fetch() { client.Get("/register") /* mux.HandleFunc("/register", old) */ }`
	files["internal/ui/routes_test.go"] = `router.Get("/signup", checkMissing)`
	files["examples/register.html"] = `<a href="/signup">Example</a>`
	files[".env.example"] = "STRIPE_SECRET_KEY=\nRESEND_API_KEY=\n"
	tasks := run(t, "reader", files).Draft.Workflows
	require.Len(t, tasks, 1)
	require.Equal(t, "open-the-start-page", tasks[0].Name)
	require.Equal(t, "/", tasks[0].StartPath)
	require.Empty(t, tasks[0].Expect)
	require.Empty(t, run(t, "plain", map[string]string{"app/register/page.tsx": "export default function Register() {}"}).Draft.Workflows)
	for file, body := range map[string]string{
		"internal/ui/templates/home.html": `<a href="/register">Create an account</a>`,
		"app/register/page.tsx":           "export default function Register() { return <form/> }",
		"internal/ui/routes.go": `package ui
func routes() { mux.HandleFunc("GET /register", showForm) }`,
	} {
		files[file] = body
		work := run(t, "reader", files).Draft.Workflows
		require.Len(t, work, 2, file)
		require.Equal(t, "open-the-start-page", work[0].Name)
		require.Equal(t, "sign-up", work[1].Name)
		require.Equal(t, "/register", work[1].StartPath)
		require.NotContains(t, work[1].Description, "welcome email")
		delete(files, file)
	}
	files["internal/ui/templates/register.html"] = `<form action="/register" method="post"></form>`
	work := run(t, "reader", files).Draft.Workflows
	require.Len(t, work, 2)
	require.Empty(t, work[1].StartPath)
}

func TestReaderMigrate(t *testing.T) {
	for _, tc := range []struct{ name, file, body, want string }{
		{"at start", "internal/cli/cli.go", `package cli
func Options() { database.Migrate() }`, ""},
		{"test only", "main_test.go", `package main
var _ = flag.Bool("migrate",false,"test")`, ""},
		{"comment", "internal/cli/cli.go", `package cli
// flag.Bool("migrate", false, "unused")
func Options() {}`, ""},
		{"different program", "README.md", "other -migrate\n", ""},
		{"flag", "internal/cli/cli.go", `package cli
import "flag"
func Options() { var apply bool; flag.BoolVar(&apply, "migrate", false, "apply changes and exit") }`, "/usr/bin/reader -migrate"},
		{"documented", "README.md", "$ reader -migrate\n", "/usr/bin/reader -migrate"},
		{"compose", "compose.yaml", "services:\n  web:\n    build: {context: ., dockerfile: packaging/docker/Dockerfile}\n    command: ['-migrate']\n    ports: ['8080:8080']\n", "/usr/bin/reader -migrate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := readerFiles()
			files[tc.file] = tc.body
			res := run(t, "reader", files)
			require.Len(t, res.Draft.Services, 1)
			s := res.Draft.Services[0]
			require.Equal(t, tc.want, s.Migrate)
			require.Empty(t, s.Command)
			require.Empty(t, s.Args)
			requireDraftValidates(t, res.Draft, files)
		})
	}
}
