package env

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	slashpath "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Whether the application of the target branch can speak for this change.
//
// It is started with the manifest, the settings, the seed and the masked copy of
// the change, because those lie around the application and not in it. So when the
// change touches one of them, both sides have it, and what it broke would look as
// if it had been there before. Then nothing is excused. In doubt the answer is the
// same: a defect of the change that goes through as an old one is the worst this
// could do.

// beforeTheChange is the commit the change began at, or why nobody can say.
func (o *Orchestrator) beforeTheChange(ctx context.Context, head string) (from string, why string) {
	base, err := change.ResolveBase(ctx, o.opts.Root, o.getenv)
	if err != nil {
		return "", o.whyUnread(ctx)
	}
	if !o.isTheTarget(base) {
		return "", "the branch this change is going to is not in this checkout"
	}
	// One merge base. With several, being equal to one of them says nothing about
	// what the merge brings in from the others.
	from, err = o.askGit(ctx, "merge-base", "--all", head, base)
	switch {
	case err != nil || from == "":
		return "", "this checkout does not hold the commit the change began at"
	case strings.Contains(from, "\n"):
		return "", "the change and its target branch have more than one common commit"
	case o.onTheBase(ctx, base, from):
		return "", "this is the target branch itself"
	}
	return from, ""
}

// sameSetup is the commit to compare with, or why no comparison would be fair.
func (o *Orchestrator) sameSetup(ctx context.Context) (from string, why string) {
	if from, why = o.beforeTheChange(ctx, "HEAD"); why != "" {
		return "", why
	}
	// An image from a registry is the same for both sides, so whatever the change did to
	// it would look as if it had been there before.
	for _, s := range o.opts.Manifest.Services {
		if image, ok := o.publishedImage(s); ok && (s.Build == nil || !s.Build.External && !isWellKnown(s.Build)) {
			return "", fmt.Sprintf("%s runs the image %s, which both sides would run (external: true under its build says that this project does not make it)",
				s.Name, detect.ShownImage(image))
		}
	}
	changed, err := o.differing(ctx, from)
	if err != nil {
		return "", "git could not list the files that differ"
	}
	if why := setupChanged(o.opts.Root, o.opts.Manifest, changed, func(p string) (string, error) { return o.askGit(ctx, "show", from+":./"+p) }); why != "" {
		return "", why
	}
	if db := o.opts.Manifest.Database; len(changed) > 0 &&
		(db != nil && !readsOnlyItsArchive(o.opts.Root, db.Seed, changed) || o.personaCommand() != "") {
		if why := o.seedEffect(ctx, from, changed); why != "" {
			return "", why
		}
	}
	return from, ""
}

// wellKnown are images that run beside an application and that no pull request to one
// can build: Docker's official ones, which have no namespace, and a few by full name.
// Nothing in the project is read for this, because no file proves that an image is
// somebody else's.
var wellKnown = []string{
	"postgres", "mysql", "mariadb", "mongo", "redis", "valkey", "memcached", "rabbitmq", "nats", "elasticsearch",
	"couchdb", "cassandra", "influxdb", "neo4j", "clickhouse", "solr", "zookeeper", "eclipse-mosquitto", //nolint:misspell // the product is spelled so
	"axllent/mailpit", "mailhog/mailhog", "minio/minio", "localstack/localstack",
}

// isWellKnown compares the whole name, so that a registry or a namespace of the
// project's own never passes. A service that is built here never does either.
func isWellKnown(b *schema.Build) bool {
	if b.Strategy != schema.BuildImage || strings.Contains(b.Image, "$") {
		return false
	}
	name, _, _ := strings.Cut(b.Image, "@")
	if i := strings.LastIndexByte(name, ':'); i > strings.LastIndexByte(name, '/') {
		name = name[:i]
	}
	name = strings.TrimPrefix(name, "docker.io/")
	if official, ok := strings.CutPrefix(name, "library/"); ok && !strings.Contains(official, "/") {
		name = official
	}
	return slices.Contains(wellKnown, name)
}

// differing is every file that is not as it was at from, committed or not, named
// from the directory of the manifest. A file git was told to look away from is an
// error, since nobody knows whether it differs.
func (o *Orchestrator) differing(ctx context.Context, from string) ([]string, error) {
	marked, err := o.askGit(ctx, "ls-files", "-v", "--full-name", ":/")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(marked, "\n") {
		if line != "" && !strings.HasPrefix(line, "H ") {
			return nil, fmt.Errorf("a file is hidden from git")
		}
	}
	names, err := o.askGit(ctx, "diff", "--name-only", "-z", "--no-renames", "--no-relative", "--ignore-submodules=none", from)
	if err != nil {
		return nil, err
	}
	fresh, err := o.askGit(ctx, "ls-files", "-z", "--others", "--exclude-standard", "--full-name", ":/")
	if err != nil {
		return nil, err
	}
	return o.listed(ctx, names, fresh)
}

// listed is both lists, named from the directory of the manifest. What a run writes
// into its own directory is in no change. What is committed there is.
func (o *Orchestrator) listed(ctx context.Context, tracked, fresh string) ([]string, error) {
	out, err := o.fromHere(ctx, tracked)
	if err != nil {
		return nil, err
	}
	more, err := o.fromHere(ctx, fresh)
	if err != nil {
		return nil, err
	}
	for _, p := range more {
		if !strings.HasPrefix(p, StateDir+"/") {
			out = append(out, p)
		}
	}
	return out, nil
}

// fromHere names the files of a list from the directory of the manifest.
func (o *Orchestrator) fromHere(ctx context.Context, list string) ([]string, error) {
	prefix, err := o.askGit(ctx, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range strings.Split(list, "\x00") {
		if p == "" {
			continue
		}
		p, err := filepath.Rel("/"+filepath.FromSlash(prefix), "/"+filepath.FromSlash(p))
		if err != nil {
			return nil, err
		}
		out = append(out, filepath.ToSlash(p))
	}
	return out, nil
}

var pipelineDirectory = regexp.MustCompile(`(^|/)\.(github|circleci|buildkite|woodpecker|gitlab|forgejo|gitea)/`)

// settingsFile is a file that sets values for the application or for this run: an
// environment file, or a pipeline, which can set a variable a service takes from
// it and can fill the database a copy is made of. p is named from the directory of the
// manifest, so the .github of the repository can be above it.
func settingsFile(p string) bool {
	name := slashpath.Base(p)
	switch {
	case strings.HasPrefix(name, ".env") || strings.HasSuffix(name, ".env") || strings.HasPrefix(name, ".gitlab-ci"):
		return true
	case slices.Contains([]string{".travis.yml", "Jenkinsfile", "azure-pipelines.yml", "bitbucket-pipelines.yml",
		"buildkite.yml", ".drone.yml", ".gitattributes", ".lfsconfig", ".gitmodules", "mise.toml", ".mise.toml", ".tool-versions"}, name):
		return true
	}
	if _, name, ok := strings.Cut("/"+p, "/.github/"); ok && forPeople(name) {
		return false
	}
	return pipelineDirectory.MatchString(p)
}

// setupChanged says which of the four the change touches, and is empty when it
// touches none. What fills the database is asked by seedEffect.
//
// was is a file as it was before the change.
func setupChanged(root string, m *schema.Manifest, changed []string, was func(string) (string, error)) string {
	is := func(p, named string) bool {
		named = slashpath.Clean(filepath.ToSlash(named))
		return named != "." && named != "/" && (p == named || strings.HasPrefix(p, named+"/"))
	}
	rules := ""
	if m.HasPostgres() && m.Database != nil {
		db, bare := *m.Database, *m
		db.Seed, bare.Database = "", &db
		m = &bare
		if rules = m.Database.MaskingRules; rules == "" {
			rules = manifest.DefaultMaskingRules
		}
	}
	named := namedFiles(m)
	for _, p := range changed {
		switch {
		case p == manifest.FileName || slashpath.Base(p) == manifest.FileName:
			return "the change touches the manifest, " + p
		case rules != "" && is(p, rules):
			return "the change touches the masking rules, " + p
		case settingsFile(p):
			return "the change touches settings, " + p
		case slices.ContainsFunc(named, func(n string) bool { return is(p, n) }):
			return "the change touches " + p + ", which the manifest names"
		}
	}
	// How a persona is signed in, and whether the session goes into a cookie or into
	// storage, is read off this file unless a command does it.
	if m.Auth == nil || m.Auth.Adapter != schema.AuthSeed {
		for _, p := range changed {
			if slashpath.Base(p) == "package.json" && len(m.Personas) > 0 && !samePersonas(root, p, was) {
				return "the change touches " + p + ", which decides how a persona is signed in"
			}
		}
	}
	return ""
}

// samePersonas reports that what the sign in reads of a package.json is the same as
// before the change. One that cannot be read on either side is not.
func samePersonas(root, p string, was func(string) (string, error)) bool {
	old, err := was(p)
	if err != nil {
		return false
	}
	now, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	if err != nil {
		return false
	}
	before, err := personas.SessionLibraries([]byte(old))
	if err != nil {
		return false
	}
	after, err := personas.SessionLibraries(now)
	return err == nil && slices.Equal(before, after)
}

// notShared are the parts of the manifest that name what lies in an image, which
// for the target branch is built from the target branch, and those that say what
// this run does beside the application.
var notShared = []string{"path", "build", "command", "migrate", "migrations", "health_path",
	"checks", "infrastructure", "change", "policy", "terminal_workflows", "desktop", "mobile"}

// aFile are the keys whose value is a file or a folder however it is written.
// Anywhere else a plain word is a name, as "web" is of a service.
var aFile = []string{"fixtures", "masking_rules", "profile", "script"}

// namedFiles is every text of the manifest that could be the name of a file
// beside it.
func namedFiles(m *schema.Manifest) []string {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	var doc any
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var out []string
	var walk func(key string, v any)
	walk = func(key string, v any) {
		switch v := v.(type) {
		case string:
			if (slices.Contains(aFile, key) || strings.ContainsAny(v, "./")) && len(v) < 512 && !strings.HasPrefix(v, "/") && !strings.ContainsAny(v, "\n") {
				out = append(out, v)
			}
		case []any:
			for _, x := range v {
				walk(key, x)
			}
		case map[string]any:
			for k, x := range v {
				if !slices.Contains(notShared, k) {
					walk(k, x)
				}
			}
		}
	}
	walk("", doc)
	return out
}
