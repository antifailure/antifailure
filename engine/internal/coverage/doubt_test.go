package coverage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// An application is left alone when its image does not hold what changed. So every way
// of not knowing what an image holds must come out as "maybe". Each case here once came
// out as "no", or would without the line that it tests.
func TestWhatADockerfileDoesNotSayIsNeverANo(t *testing.T) {
	t.Parallel()
	const plain = "FROM node\nCOPY api ./api\n"
	for name, body := range map[string]string{
		"a mount without a type":              plain + "RUN --mount=target=/src make\n",
		"a bind mount of the context":         plain + "RUN --mount=type=bind,target=/src make\n",
		"a second mount beside one with from": plain + "RUN --mount=type=bind,from=deps,target=/a --mount=type=bind,target=/src make\n",
		"a first mount beside one with from":  plain + "RUN --mount=type=bind,target=/src --mount=type=cache,target=/a,from=deps make\n",
		"a mount of a variable type":          plain + "RUN --mount=type=$T,target=/src make\n",
		"a mount with an empty from":          plain + "RUN --mount=type=bind,from=,target=/src make\n",
		"a mount on a later line":             plain + "RUN echo a \\\n  --mount=target=/src make\n",
		"another escape character":            "# escape=`\nFROM node\nCOPY api `\n  console ./\n",
		"another syntax":                      "# syntax=example.com/own/frontend\n" + plain,
		"a byte order mark before the syntax": "\ufeff# syntax=example.com/own/frontend\n" + plain,
		"a base image that copies by itself":  "FROM node:onbuild\n",
		"a variable":                          plain + "COPY $DIR ./\n",
		"a here document":                     plain + "COPY <<EOF /x\nEOF\n",
		"an address":                          plain + "ADD https://example.com/x ./\n",
		"an archive that is added":            plain + "ADD site.tar.xz ./\n",
		"an archive that is copied":           plain + "COPY site.zip ./\n",
		"a pattern over several folders":      plain + "COPY **/page.tsx ./\n",
		"a quoted name":                       plain + "COPY \"api\" ./\n",
		"a list that cannot be read":          plain + "COPY [\"api\", ./]\n",
		"an exclusion":                        plain + "COPY --exclude=x api ./\n",
		"a path that leaves":                  plain + "COPY ../x ./\n",
		"no destination":                      plain + "COPY api\n",
	} {
		_, ok := copiedPaths(body)
		require.False(t, ok, name)
	}
	// And what can be read is read, or everything would be a doubt.
	for name, c := range map[string]struct {
		body string
		want []string
	}{
		"other mounts":                       {plain + "RUN --mount=type=cache,target=/a --mount=type=secret,id=x --mount=type=bind,from=deps,target=/b make\n", []string{"api"}},
		"Docker's own syntax":                {"# syntax=docker/dockerfile:1.7\n# escape=\\\n" + plain, []string{"api"}},
		"a comment that ends in a backslash": {"FROM node\n# see \\\nCOPY api console ./\n", []string{"api", "console"}},
		"a comment inside an instruction":    {"FROM node\nCOPY api \\\n# why \\\n  console ./\n", []string{"api", "console"}},
		"an empty line inside one":           {"FROM node\r\nCOPY api \\\r\n\r\n  console ./\r\n", []string{"api", "console"}},
		"a flag before a tab":                {"FROM node\nCOPY --link\tapi\t./\n", []string{"api"}},
		"a list with a space in a name":      {"FROM node\nONBUILD ADD --chown=a [\"my, api\", \"./x\"]\n", []string{"my, api"}},
		"from another stage":                 {"FROM node AS a\nFROM node\nCOPY --chown=x --from=a /x ./\n", nil},
		"everything":                         {"FROM node\nCOPY / ./\n", []string{"."}},
	} {
		got, ok := copiedPaths(c.body)
		require.True(t, ok, name)
		require.Equal(t, c.want, got, name)
	}
}

func TestWhatTheCheckoutDoesNotSayIsNeverANo(t *testing.T) {
	t.Parallel()
	files := func() map[string]string {
		return map[string]string{"api/main.js": "", "console/x.js": "", "real/y.js": "", "Dockerfile": "FROM node\nCOPY api ./api\n", "apps/api/Dockerfile": "FROM node\nCOPY api ./api\n"}
	}
	named := func(file string) *schema.Build { return &schema.Build{Dockerfile: file} }
	for name, c := range map[string]struct {
		svc     schema.Service
		more    map[string]string
		link    [2]string
		want    answer
		readAll bool
	}{
		"nothing special":                           {svc: web("a", "api", named("Dockerfile")), want: no, readAll: true},
		"a Dockerfile that is not there":            {svc: web("a", "api", named("gone")), want: maybe},
		"a folder for a Dockerfile":                 {svc: web("a", "api", named("real")), want: maybe},
		"a path that the checkout lacks":            {svc: web("a", "api", named("Dockerfile")), more: map[string]string{"Dockerfile": "FROM node\nCOPY gone ./\n"}, want: maybe},
		"what a build wrote":                        {svc: web("a", "api", named("Dockerfile")), more: map[string]string{"dist/a.js": "", "Dockerfile": "FROM node\nCOPY dist ./\n"}, want: maybe},
		"a pattern that is broken":                  {svc: web("a", "api", named("Dockerfile")), more: map[string]string{"Dockerfile": "FROM node\nCOPY a[ ./\n"}, want: maybe},
		"a copied link":                             {svc: web("a", "api", named("Dockerfile")), more: map[string]string{"Dockerfile": "FROM node\nCOPY linked ./\n"}, link: [2]string{"console", "linked"}, want: maybe},
		"a folder of its own that is a link":        {svc: web("a", "linked", named("Dockerfile")), link: [2]string{"console", "linked"}, want: maybe},
		"a folder of its own that links to nothing": {svc: web("a", "linked", named("Dockerfile")), link: [2]string{"gone", "linked"}, want: maybe},
		"a gone folder below a link":                {svc: web("a", "linked/gone", named("Dockerfile")), link: [2]string{"console", "linked"}, want: maybe},
		"a gone folder of its own":                  {svc: web("a", "gone", named("Dockerfile")), want: no, readAll: true},
		"a folder outside the project":              {svc: web("a", "../a", named("Dockerfile")), want: maybe},
		"a context that is a link":                  {svc: web("a", "", &schema.Build{Dockerfile: "linked/Dockerfile", Context: "linked"}), more: map[string]string{"console/Dockerfile": "FROM node\nCOPY x.js ./\n"}, link: [2]string{"console", "linked"}, want: maybe},
		"an ignore file that cannot be read":        {svc: web("a", "api", named("Dockerfile")), more: map[string]string{".dockerignore": "!\n"}, want: maybe},
		"a Dockerfile kept from the build":          {svc: web("a", "apps/api", nil), more: map[string]string{".dockerignore": "**/Dockerfile\n"}, want: maybe},
		"a Dockerfile outside its context":          {svc: web("a", "api", &schema.Build{Dockerfile: "apps/api/Dockerfile", Context: "real"}), more: map[string]string{"real/api/x": ""}, want: maybe},
		"a service at the top":                      {svc: web("a", ".", named("Dockerfile")), want: maybe},
		"no Dockerfile leaves nothing in full":      {svc: web("a", "api", nil), want: no},
		"a build that writes its own":               {svc: web("a", "apps/api", &schema.Build{Strategy: schema.BuildBuildpack}), want: no},
		"a ready image":                             {svc: web("a", "", &schema.Build{Strategy: schema.BuildImage, Image: "x"}), want: no},
	} {
		all := files()
		for k, v := range c.more {
			all[k] = v
		}
		root := project(t, all, nil)
		if c.link[0] != "" {
			if err := os.Symlink(filepath.Join(root, c.link[0]), filepath.Join(root, c.link[1])); err != nil {
				t.Skipf("no links here: %v", err)
			}
		}
		got := contentsOf(root, c.svc)
		require.Equal(t, c.want, got.has("console/x.js"), name)
		require.Equal(t, c.readAll, got.read, name)
	}
}

func TestAServiceNobodyKnowsIsNotSure(t *testing.T) {
	t.Parallel()
	root := project(t, map[string]string{"jobs/Dockerfile": "FROM node\nCOPY lib ./\n", "lib/x.js": ""}, nil)
	b := SourcesOf(root, &schema.Manifest{Services: []schema.Service{web("a", "a", nil), web("b", "b", nil), {Name: "jobs", Path: "jobs", Kind: schema.ServiceWorker}}})
	in, sure := b.Built("nobody", "a/x")
	require.False(t, in)
	require.False(t, sure)
	in, _ = b.Built("jobs", "lib/x.js")
	require.True(t, in, "a worker is built from something too")
	require.False(t, b.ReadInFull("a"))
	require.False(t, b.ReadInFull("nobody"))
}
