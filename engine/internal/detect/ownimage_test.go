package detect_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The compose file in a README runs the last release. These are the shapes in
// which the release is this repository's own, and the ones in which it is not.

const (
	ledgerPackage    = `{"name":"ledger","scripts":{"start":"next start"},"dependencies":{"next":"15.0.0"}}`
	ledgerDockerfile = "FROM node:22\nCOPY package.json ./\nEXPOSE 3000\nCMD [\"node\", \"server.js\"]\n"
	readmeCompose    = "services:\n  app:\n    image: ghcr.io/acme/ledger:${TAG:-latest}\n    ports:\n      - \"3000:3000\"\n"
)

func requireBuiltHere(t *testing.T, res *detect.Result) {
	t.Helper()
	require.Len(t, res.Draft.Services, 1, "the release and the checkout are one application")
	svc := res.Draft.Services[0]
	require.NotNil(t, svc.Build)
	require.Equal(t, schema.BuildDockerfile, svc.Build.Strategy)
	require.Equal(t, "Dockerfile", svc.Build.Dockerfile)
	require.Empty(t, svc.Build.Image)
}

func imageQuestion(res *detect.Result) *detect.Question {
	for i := range res.Questions {
		if res.Questions[i].Image != "" {
			return &res.Questions[i]
		}
	}
	return nil
}

func TestOwnImage_EvidenceBuildsTheCheckoutWithoutAsking(t *testing.T) {
	t.Parallel()
	for _, cell := range []struct {
		name  string
		files map[string]string
		why   string
	}{
		{
			name: "a workflow publishes it",
			files: map[string]string{".github/workflows/release.yml": "on: push\njobs:\n  image:\n    steps:\n" +
				"      - uses: docker/metadata-action@v5\n        with:\n          images: |\n            acme/other\n            ghcr.io/acme/ledger\n" +
				"      - uses: docker/build-push-action@v6\n        with:\n          push: true\n"},
			why: ".github/workflows/release.yml",
		},
		{
			name: "a workflow runs docker build",
			files: map[string]string{".github/workflows/release.yml": "jobs:\n  image:\n    steps:\n" +
				"      - run: docker build -t ghcr.io/acme/ledger:edge .\n"},
			why: ".github/workflows/release.yml",
		},
		{
			name: "a workflow's variables name it",
			files: map[string]string{".github/workflows/release.yml": "env:\n  REGISTRY: ghcr.io\njobs:\n  image:\n    env:\n      IMAGE: acme/ledger\n    steps:\n" +
				"      - uses: docker/build-push-action@v6\n        with:\n          tags: ${{ env.REGISTRY }}/${{ env.IMAGE }}:edge,acme/other:1\n"},
			why: ".github/workflows/release.yml",
		},
		{
			name: "a shell variable names it",
			files: map[string]string{".github/workflows/release.yml": "jobs:\n  image:\n    steps:\n" +
				"      - env:\n          IMAGE: ghcr.io/acme/ledger\n        run: |\n          docker buildx build \\\n            --tag \"$IMAGE:edge\" .\n"},
			why: ".github/workflows/release.yml",
		},
		{
			name: "a build pushes it by digest",
			files: map[string]string{".github/workflows/release.yml": "jobs:\n  image:\n    steps:\n" +
				"      - uses: docker/build-push-action@v6\n        with:\n          outputs: type=image,name=ghcr.io/acme/ledger,push-by-digest=true\n"},
			why: ".github/workflows/release.yml",
		},
		{
			name:  "another compose file builds it",
			files: map[string]string{"compose.dev.yml": "services:\n  app:\n    image: ghcr.io/acme/ledger:dev\n    build: .\n"},
			why:   "compose.dev.yml",
		},
		{
			name:  "the git remote has its owner and name",
			files: map[string]string{".git/config": "[remote \"origin\"]\n\turl = https://someone:hunter2@github.com/Acme/Ledger.git\n"},
			why:   "git remote, ledger.",
		},
	} {
		t.Run(cell.name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{
				"package.json": ledgerPackage, "Dockerfile": ledgerDockerfile, "docker-compose.yml": readmeCompose,
			}
			for name, body := range cell.files {
				files[name] = body
			}
			res := run(t, "checkout", files)
			requireBuiltHere(t, res)
			require.Nil(t, imageQuestion(res), "the evidence is proof, so there is nothing to ask")
			require.Len(t, res.Published, 1)
			require.Equal(t, "ghcr.io/acme/ledger:latest", res.Published[0].Image)
			require.Contains(t, res.Published[0].Why, cell.why)
			require.NotContains(t, res.Published[0].Why, "hunter2", "a remote's address can carry a password")
			requireDraftValidates(t, res.Draft, files)
		})
	}
}

func TestOwnImage_OnlyTheNameIsAsked(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"package.json": ledgerPackage, "Dockerfile": ledgerDockerfile, "docker-compose.yml": readmeCompose,
	}
	res := run(t, "checkout", files)
	requireBuiltHere(t, res)
	q := imageQuestion(res)
	require.NotNil(t, q, "a name is not proof")
	require.Equal(t, "service.ledger.image", q.ID)
	require.Equal(t, detect.AnswerCheckout, q.Default)
	require.Equal(t, []string{detect.AnswerCheckout, "ghcr.io/acme/ledger:latest"}, q.Options)
	require.Empty(t, res.Published, "nothing is stated as known while it is being asked")
}

// An image under the name of a service with its own Dockerfile replaced the
// Dockerfile, whatever the image was.
func TestOwnImage_AnImageNeverReplacesADockerfileInSilence(t *testing.T) {
	t.Parallel()
	res := run(t, "checkout", map[string]string{
		"api/Dockerfile":     "FROM node:22\nCOPY server.js ./\nEXPOSE 4000\nCMD [\"node\", \"server.js\"]\n",
		"api/server.js":      "",
		"docker-compose.yml": "services:\n  api:\n    image: registry.example.com/team/backend:7\n    ports:\n      - \"4000:4000\"\n",
	})
	svc := serviceNamed(t, res.Draft, "api")
	require.Equal(t, "api/Dockerfile", svc.Build.Dockerfile)
	require.NotNil(t, imageQuestion(res))
}

func TestOwnImage_SomebodyElsesImageStaysAnImage(t *testing.T) {
	t.Parallel()
	for _, cell := range []struct{ name, image, workflow string }{
		{name: "another project", image: "quay.io/keycloak/keycloak:26"},
		{name: "a longer name that starts the same", image: "ghcr.io/acme/ledger-gateway:2",
			workflow: "jobs:\n  i:\n    steps:\n      - run: docker build -t ghcr.io/acme/ledger .\n"},
		{name: "a job that uses the image and builds nothing", image: "axllent/mailpit:v1",
			workflow: "jobs:\n  i:\n    services:\n      mail:\n        image: axllent/mailpit:v1\n    steps:\n      - run: npm test\n"},
	} {
		t.Run(cell.name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{
				"package.json": ledgerPackage, "Dockerfile": ledgerDockerfile,
				"docker-compose.yml": "services:\n  side:\n    image: " + cell.image + "\n    ports:\n      - \"8025:8025\"\n",
			}
			if cell.workflow != "" {
				files[".github/workflows/ci.yml"] = cell.workflow
			}
			res := run(t, "checkout", files)
			require.Equal(t, cell.image, serviceNamed(t, res.Draft, "side").Build.Image)
			require.Equal(t, "Dockerfile", serviceNamed(t, res.Draft, "ledger").Build.Dockerfile)
			require.Nil(t, imageQuestion(res))
		})
	}
}

// A repository that only deploys an application has nothing to build it from.
func TestOwnImage_ARepositoryWithNothingToBuildKeepsTheImage(t *testing.T) {
	t.Parallel()
	res := run(t, "ledger", map[string]string{"docker-compose.yml": readmeCompose})
	svc := serviceNamed(t, res.Draft, "app")
	require.Equal(t, schema.BuildImage, svc.Build.Strategy)
	require.Equal(t, "ghcr.io/acme/ledger:latest", svc.Build.Image, "a manifest has no compose variables")
}

// The remote's name is printed by af init and af setup, so nothing else in its
// address may come with it.
func TestOwnImage_OnlyTheNameOfARemoteIsRepeated(t *testing.T) {
	t.Parallel()
	for _, cell := range []struct {
		address string
		known   bool
	}{
		{"https://hunter2@git.example.com/ledger.git", false},
		{"https://someone:hunter2@git.example.com/acme/ledger.git", true},
		{"https://someone:hunter2@git.example.com:8443/hunter2/acme/ledger.git", true},
		{"ssh://someone:hunter2@git.example.com/acme/ledger.git", true},
		{"someone:hunter2@git.example.com:acme/ledger.git", true},
		{"git@git.example.com:acme/hunter2/ledger.git", false},
		{"https://git.example.com/hunter2/ledger.git?token=hunter2#hunter2", false},
		{"git@git.example.com:acme/ledger.git?token=hunter2", true},
		{"/home/someone/hunter2/ledger", false},
		{"../hunter2/ledger.git/", false},
		{"https://someone:hun/ter2@git.example.com/acme/ledger", false},
		{"https://hunter2@git.example.com", false},
	} {
		t.Run(cell.address, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{
				"package.json": ledgerPackage, "Dockerfile": ledgerDockerfile, "docker-compose.yml": readmeCompose,
				".git/config": "[remote \"origin\"]\n\turl = " + cell.address + "\n",
			}
			res := run(t, "checkout", files)
			require.Equal(t, cell.known, len(res.Published) == 1)
			said, err := json.Marshal([]any{res.Findings, res.Questions, res.Published, res.Draft})
			require.NoError(t, err)
			require.NotContains(t, string(said), "ter2")
			require.NotContains(t, string(said), "someone")
		})
	}
}

// The rest of the line is not part of the name.
func TestOwnImage_ACommentBehindTheImageIsNotItsName(t *testing.T) {
	t.Parallel()
	for written, want := range map[string]string{
		"ghcr.io/acme/ledger:2 # our release":   "ghcr.io/acme/ledger:2",
		"\"ghcr.io/acme/ledger:2\" # it's ours": "ghcr.io/acme/ledger:2",
		"'ghcr.io/acme/ledger:2'\t# ours":       "ghcr.io/acme/ledger:2",
	} {
		t.Run(written, func(t *testing.T) {
			t.Parallel()
			res := run(t, "checkout", map[string]string{
				"package.json": ledgerPackage, "Dockerfile": ledgerDockerfile, ".git/config": "[remote \"origin\"]\n\turl = git@github.com:acme/ledger.git\n",
				"docker-compose.yml": "services:\n  app:\n    image: " + written + "\n    ports:\n      - \"3000:3000\"\n",
			})
			require.Len(t, res.Published, 1)
			require.Equal(t, want, res.Published[0].Image)
			requireBuiltHere(t, res)
		})
	}
}

func TestShownImage(t *testing.T) {
	t.Parallel()
	digest := "@sha256:" + strings.Repeat("ab", 32)
	require.Equal(t, "ghcr.io/acme/app:1", detect.ShownImage("someone:hunter2@ghcr.io/acme/app:1"))
	require.Equal(t, "ghcr.io/acme/app:1"+digest, detect.ShownImage("hunter2@ghcr.io/acme/app:1"+digest))
	require.Equal(t, "acme/app"+digest, detect.ShownImage("acme/app"+digest))
	other := "@sha512:" + strings.Repeat("ab", 64)
	require.Equal(t, "acme/app:1"+other, detect.ShownImage("someone:hunter2@acme/app:1"+other))
	require.NotContains(t, detect.ShownImage("acme/app:gh"+"p_"+strings.Repeat("a1B2c3D4e5", 4)[:36]), "a1B2")
}

// A made up key in an image's name reaches no part of the result, and the service
// is not lost without a word.
func TestOwnImage_AnImageThatHoldsASecretIsWithheld(t *testing.T) {
	t.Parallel()
	key := "gh" + "p_" + strings.Repeat("a1B2c3D4e5", 4)[:36]
	for _, image := range []string{
		"someone:" + key + "@registry.example.com/acme/tool:1",
		"registry.example.com/acme/tool:" + key,
		"registry.example.com/acme/tool:${TAG:-" + key + "}",
		"someone:" + key + "@registry.example.com/postgres:17",
		"someone:hunter2@registry.example.com/acme/tool:1",
		"someone:hunter2@registry.example.com/acme/tool:1@sha256:" + strings.Repeat("ab", 32),
		"registry.example.com/acme/tool:${A:-" + key[:12] + "}${B:-" + key[12:] + "}",
	} {
		t.Run(image, func(t *testing.T) {
			t.Parallel()
			res := run(t, "checkout", map[string]string{
				"package.json": ledgerPackage, "Dockerfile": ledgerDockerfile,
				"docker-compose.yml": "services:\n  tool:\n    image: " + image + "\n    ports: [\"9000:9000\"]\n",
			})
			said, err := json.Marshal(res)
			require.NoError(t, err)
			require.NotContains(t, string(said), key)
			require.NotContains(t, string(said), key[12:])
			require.NotContains(t, string(said), "hunter2")
			require.Len(t, detect.OfKind(res.Findings, detect.KindWithheld), 1)
			require.Len(t, res.Draft.Services, 1)
		})
	}
	res := run(t, "checkout", map[string]string{"docker-compose.yml": "services:\n  tool:\n    image: acme/tool@sha256:" + strings.Repeat("ab", 32) + "\n    ports: [\"9000:9000\"]\n"})
	require.Contains(t, res.Draft.Services[0].Build.Image, "@sha256:", "a digest is not a login")
}

// An image that a job uses, or one that only shares a word with the repository,
// was taken for the repository's own, and nothing in the manifest could correct it.
func TestImageTie(t *testing.T) {
	t.Parallel()
	workflow := func(steps string) map[string]string {
		return map[string]string{".github/workflows/ci.yml": "jobs:\n  image:\n    services:\n      db: { image: \"postgres:16\" }\n      mail: { image: axllent/mailpit }\n" +
			"    env: { CACHE: redis }\n    steps:\n" + steps}
	}
	builds := workflow("      - run: docker run -t alpine:3 true && docker build -t ghcr.io/acme/ledger . && docker run -t nginx\n" +
		"      - uses: docker/build-push-action@v6\n        with: { tags: \"acme/tools:1\", cache-from: \"type=registry,ref=traefik\" }\n")
	// Neither the owner nor the name is the git remote's.
	tagged := workflow("      - run: docker build -t app .\n      - run: |\n          docker tag app registry.example.com/shop/web:1\n          docker push registry.example.com/shop/api:1\n")
	secret := workflow("      - run: docker build -t \"${{ secrets.DOCKER_USER }}/shop-api:$GITHUB_SHA\" .\n")
	// The form in Docker's own guide: the name stands in a step before the build.
	metadata := workflow("      - uses: docker/metadata-action@v5\n        with: { images: \"${{ secrets.DOCKERHUB_USERNAME }}/shop-api\" }\n" +
		"      - uses: docker/build-push-action@v6\n        with: { tags: \"${{ steps.meta.outputs.tags }}\" }\n")
	remote := func(address string) map[string]string {
		return map[string]string{".git/config": "[remote \"origin\"]\n\turl = " + address + "\n"}
	}
	for name, c := range map[string]struct {
		files map[string]string
		image string
		want  detect.Tie
	}{
		"a tag made after the build":    {tagged, "registry.example.com/shop/web:2", detect.Ours},
		"what is pushed after a build":  {tagged, "registry.example.com/shop/api:2", detect.Ours},
		"what is tagged and not built":  {workflow("      - run: docker tag nginx registry.example.com/shop/web:1\n"), "registry.example.com/shop/web:1", detect.NotTied},
		"a tag with a secret in it":     {secret, "kim/shop-api:1", detect.MayBeOurs},
		"a secret in the metadata step": {metadata, "kim/shop-api:1", detect.MayBeOurs},
		"another name than that one":    {metadata, "kim/shop-web:1", detect.NotTied},
		"another name than that tag":    {secret, "kim/shop-web:1", detect.NotTied},
		"another kind of digest":        {remote("https://github.com/acme/shop"), "ghcr.io/acme/shop:1@sha512:" + strings.Repeat("ab", 64), detect.Ours},
		"a tag of the build":            {builds, "ghcr.io/acme/ledger:2", detect.Ours},
		"a tag of the second build":     {builds, "acme/tools", detect.Ours},
		"a database under services":     {builds, "postgres:16", detect.NotTied},
		"a mail catcher under services": {builds, "axllent/mailpit:1", detect.NotTied},
		"an image in the environment":   {builds, "redis:7", detect.NotTied},
		"an image the job runs":         {builds, "alpine:3", detect.NotTied},
		"an image run after the build":  {builds, "nginx", detect.NotTied},
		"an image the build caches":     {builds, "traefik", detect.NotTied},
		"tags made for no build": {workflow("      - uses: docker/metadata-action@v5\n        with: { images: acme/tools }\n      - run: npm test\n"),
			"acme/tools", detect.NotTied},
		"the owner and the name":       {remote("git@github.com:acme/shop.git"), "ghcr.io/acme/shop:1", detect.Ours},
		"the same with no registry":    {remote("https://github.com/Acme/Shop"), "acme/shop", detect.Ours},
		"a registry with a port":       {remote("https://github.com/acme/shop"), "localhost:5000/acme/shop", detect.Ours},
		"a login before the registry":  {remote("https://github.com/acme/shop"), "someone:hunter2@ghcr.io/acme/shop:1", detect.Ours},
		"a group inside a group":       {remote("https://gitlab.example.com/top/acme/shop"), "registry.example.com/top/acme/shop", detect.Ours},
		"the name and another owner":   {remote("git@github.com:acme/keycloak.git"), "quay.io/keycloak/keycloak:26", detect.MayBeOurs},
		"the name and no owner":        {remote("git@github.com:acme/shop.git"), "registry.example.com/shop", detect.MayBeOurs},
		"the owner and another name":   {remote("git@github.com:acme/shop.git"), "ghcr.io/acme/worker:1", detect.MayBeOurs},
		"the owner above another name": {remote("git@github.com:acme/shop.git"), "ghcr.io/acme/shop/worker:1", detect.MayBeOurs},
		"the package's name":           {nil, "acme/ledger", detect.MayBeOurs},
		"neither":                      {remote("git@github.com:acme/shop.git"), "axllent/mailpit", detect.NotTied},
		"a registry nobody named":      {nil, "${REGISTRY}/tool:1", detect.Unreadable},
		"a name nobody gave":           {nil, "${BASE}", detect.Unreadable},
		"a registry with a default":    {nil, "${REGISTRY:-quay.io}/tool:1", detect.NotTied},
		"only the tag is a variable":   {nil, "axllent/mailpit:${TAG}", detect.NotTied},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{"package.json": ledgerPackage, "Dockerfile": ledgerDockerfile}
			for file, body := range c.files {
				files[file] = body
			}
			got, err := detect.ImageTie(tree(files), "checkout", c.image)
			require.NoError(t, err)
			require.Equal(t, c.want, got)
		})
	}
}

// af init built a mail catcher from the checkout, because a job that builds the
// application starts one beside it.
func TestOwnImage_WhatAJobUsesStaysAnImage(t *testing.T) {
	t.Parallel()
	res := run(t, "checkout", map[string]string{
		"package.json": ledgerPackage, "Dockerfile": ledgerDockerfile,
		"docker-compose.yml":       "services:\n  mail:\n    image: axllent/mailpit:v1\n    ports:\n      - \"8025:8025\"\n",
		".github/workflows/ci.yml": "jobs:\n  i:\n    services:\n      mail:\n        image: axllent/mailpit:v1\n    steps:\n      - run: docker build -t ghcr.io/acme/ledger .\n",
	})
	require.Equal(t, "axllent/mailpit:v1", serviceNamed(t, res.Draft, "mail").Build.Image)
	require.Nil(t, imageQuestion(res))
}

// The end of a command was cut at a quote inside its own quotes, and at a # that
// starts no comment there.
func TestCompose_ACommandKeepsItsEnd(t *testing.T) {
	t.Parallel()
	for written, want := range map[string][]string{
		`"sh -c \"npm start\""`:              {"sh", "-c", "npm start"},
		`"sh -c \"npm start\"" # as in prod`: {"sh", "-c", "npm start"},
		`"sh -c \"a # b\"" # as in prod`:     {"sh", "-c", "a # b"},
		`'echo it''s up' # now`:              nil,
		`'echo it''s # up'`:                  nil,
		`["serve", "a # b"] # as in prod`:    {"serve", "a # b"},
		`[serve, 'it''s # up']`:              {"serve", "it's # up"},
		`serve --port 1 # as in prod`:        {"serve", "--port", "1"},
		`serve a#b`:                          {"serve", "a#b"},
		`'echo "it''s # up"'`:                {"echo", "it's # up"},
	} {
		t.Run(written, func(t *testing.T) {
			t.Parallel()
			res := run(t, "checkout", map[string]string{
				"docker-compose.yml": "services:\n  side:\n    image: quay.io/other/tool:1\n    command: " + written + "\n    ports:\n      - \"3000:3000\"\n",
			})
			svc := serviceNamed(t, res.Draft, "side")
			require.Empty(t, svc.Command)
			require.Equal(t, want, svc.Args)
		})
	}
}

// In a worktree .git is a file, and in a folder of the repository there is none.
// Neither said anything about the remotes, so every image was somebody else's.
func TestImageTie_WhereGitKeepsItsRemotesSomewhereElse(t *testing.T) {
	t.Parallel()
	git := func(dir string, args ...string) {
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	top := t.TempDir()
	first, linked := filepath.Join(top, "first"), filepath.Join(top, "linked")
	require.NoError(t, os.MkdirAll(filepath.Join(first, "web"), 0o750))
	for _, name := range []string{"Dockerfile", "web/Dockerfile"} {
		require.NoError(t, os.WriteFile(filepath.Join(first, name), []byte(ledgerDockerfile), 0o600))
	}
	git(first, "init", "-q")
	git(first, "remote", "add", "origin", "https://someone:hunter2@github.com/acme/shop.git")
	git(first, "add", "-A")
	git(first, "commit", "-q", "-m", "first")
	git(first, "worktree", "add", "-q", linked)
	broken := filepath.Join(top, "broken")
	require.NoError(t, os.MkdirAll(broken, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(broken, ".git"), []byte("gitdir: "+filepath.Join(top, "gone")+"\n"), 0o600))
	none := filepath.Join(t.TempDir(), "none")
	require.NoError(t, os.MkdirAll(none, 0o750))

	for name, c := range map[string]struct {
		dir, image string
		want       detect.Tie
	}{
		"the checkout itself":          {first, "ghcr.io/acme/shop:1", detect.Ours},
		"a linked worktree":            {linked, "ghcr.io/acme/shop:1", detect.Ours},
		"a mail catcher in a worktree": {linked, "axllent/mailpit:1", detect.NotTied},
		"a folder of the repository":   {filepath.Join(first, "web"), "ghcr.io/acme/shop:1", detect.Ours},
		"git cannot say":               {broken, "axllent/mailpit:1", detect.MayBeOurs},
		"no repository":                {none, "axllent/mailpit:1", detect.NotTied},
	} {
		got, err := detect.ImageTie(os.DirFS(c.dir), c.dir, c.image)
		require.NoError(t, err)
		require.Equal(t, c.want, got, name)
	}
}
