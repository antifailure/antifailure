package detect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/pkg/livekey"
)

// A compose file in a README runs the last RELEASE of the project: an image a
// registry holds, pulled by somebody who wants to use the application. Drafting
// that image into the manifest makes every run test the release and call it the
// change. A branch whose login page threw on load passed that way.
//
// So an image this repository publishes is built from this repository. The
// evidence is what the repository says about the image, never the image's own
// contents, because nothing here pulls or runs anything:
//
//   - another compose file builds it, or a CI workflow does;
//   - a git remote has the image's owner and its name;
//   - only the name matches, which is not proof, so it is asked. A project called
//     grafana that runs grafana/grafana beside it does not make that image.

// ownImage says that this repository publishes an image, and how that is known.
type ownImage struct {
	// why is a sentence that names the evidence.
	why string
	// sure is false when only the name matches, which becomes a question.
	sure bool
	// dockerfile builds the image, relative to the repository root. Empty when
	// the repository has several and nothing says which.
	dockerfile  string
	target      string
	rootContext bool
}

// publishedHere reports whether this repository publishes an image, and how it
// is built from here. A repository with nothing to build an image from never
// does, whatever its name is.
func publishedHere(r *Repo, image string) (ownImage, bool) {
	repo := imageRepository(image)
	dockerfiles := applicationDockerfiles(r)
	if repo == "" {
		return ownImage{}, false
	}
	own, ok := publisher(r, repo)
	if len(dockerfiles) == 0 && own.dockerfile == "" && !holdsPackage(r) {
		return ownImage{}, false
	}
	if ok && own.dockerfile == "" && len(dockerfiles) == 1 {
		own.dockerfile = dockerfiles[0]
	}
	return own, ok
}

func publisher(r *Repo, repo string) (ownImage, bool) {
	if own, ok := builtByCompose(r, repo); ok {
		return own, true
	}
	inWorkflow, found := builtByWorkflow(r, repo)
	if found && inWorkflow.sure {
		return inWorkflow, true
	}
	owner, name := ownerAndName(repo)
	remotes, _ := gitRemotes(r)
	for _, remote := range remotes {
		if remote.name != name {
			continue
		}
		if remote.owner != "" && remote.owner == owner {
			return ownImage{sure: true, why: fmt.Sprintf(
				"%s has the owner and the name of this repository's git remote, %s.", repo, remote.name)}, true
		}
		return ownImage{why: fmt.Sprintf(
			"%s has the name of this repository's git remote, %s, and nothing else says who builds it.", repo, remote.name)}, true
	}
	if found {
		return inWorkflow, true
	}
	for _, own := range projectNames(r) {
		if own.name == name {
			return ownImage{why: fmt.Sprintf(
				"%s has the same name as %s, and nothing else says who builds it.", repo, own.from)}, true
		}
	}
	return ownImage{}, false
}

// Tie says whether an image is this repository's own.
type Tie int

const (
	// NotTied is an image nothing here says anything about, such as a mail catcher.
	NotTied Tie = iota
	// MayBeOurs is an image with the project's own name, or with the owner of its
	// git remote, and no other evidence.
	MayBeOurs
	// Unreadable is an image whose name holds a variable without a value. Not
	// knowing the name is not knowing that it is somebody else's.
	Unreadable
	// Ours is an image this repository publishes.
	Ours
)

// ImageTie looks at a repository for who makes an image. A run asks it as well as
// af init, because a manifest can be older than the question.
func ImageTie(fsys fs.FS, root, image string) (Tie, error) {
	r, err := NewRepo(fsys, root)
	if err != nil {
		return Unreadable, err
	}
	repo := imageRepository(image)
	if repo == "" {
		return Unreadable, nil
	}
	own, ok := publishedHere(r, image)
	if own.sure {
		return Ours, nil
	}
	// The same owner can publish it from another repository, so af init does not
	// build it from this one. A run cannot say that nothing here changes it.
	remotes, known := gitRemotes(r)
	sameOwner := slices.ContainsFunc(remotes, func(remote gitRemote) bool {
		return remote.owner != "" && slices.Contains(strings.Split(path.Dir(repo), "/"), remote.owner)
	})
	if ok || sameOwner || !known {
		return MayBeOurs, nil
	}
	return NotTied, nil
}

// ShownImage is an image's name as it can be printed: a login before the registry
// is taken off, and a name that still looks like a secret is not repeated.
func ShownImage(image string) string {
	name, digest := image, ""
	if i := imageDigestEnd.FindStringIndex(image); i != nil {
		name, digest = image[:i[0]], image[i[0]:]
	}
	name = name[strings.LastIndexByte(name, '@')+1:]
	if !showable(name) {
		return "an image whose name looks like it holds a secret"
	}
	return name + digest
}

// imageRepository is an image reference without its tag, its digest and Docker
// Hub's own optional prefixes, in lower case. Empty when a variable with no
// default leaves part of the name unknown.
func imageRepository(image string) string {
	image = withoutTag(image)
	if strings.ContainsAny(image, "$ ") {
		return ""
	}
	return image
}

// imageDigestEnd is a digest behind an image's name.
var imageDigestEnd = regexp.MustCompile(`@[A-Za-z0-9+._-]+:[0-9a-fA-F]{32,}$`)

// withoutTag takes off everything around the name, and leaves a variable in it.
func withoutTag(image string) string {
	image = strings.ToLower(composeDefault(image))
	image = imageDigestEnd.ReplaceAllString(image, "")
	// A login before the registry.
	image = image[strings.LastIndexByte(image, '@')+1:]
	if i := strings.LastIndexByte(image, ':'); i > strings.LastIndexByte(image, '/') {
		image = image[:i]
	}
	image = strings.TrimPrefix(image, "docker.io/")
	return strings.TrimPrefix(image, "library/")
}

// ownerAndName are the last two parts of an image's path, without the registry's
// own address. The owner is empty when the path has one part.
func ownerAndName(repo string) (owner, name string) {
	parts := strings.Split(repo, "/")
	if len(parts) > 1 && (strings.ContainsAny(parts[0], ".:") || parts[0] == "localhost") {
		parts = parts[1:]
	}
	if len(parts) > 1 {
		owner = parts[len(parts)-2]
	}
	return owner, parts[len(parts)-1]
}

var composeVariable = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*:?-([^${}]*)\}`)

// composeDefault replaces each ${NAME:-default} with its default, which is what
// compose uses for somebody who sets nothing.
func composeDefault(s string) string {
	return composeVariable.ReplaceAllString(s, "$1")
}

// applicationDockerfiles are the Dockerfiles that are not an example's.
func applicationDockerfiles(r *Repo) []string {
	var out []string
	for _, p := range r.Files() {
		if !isExamplePath(p) && !helperFolder.MatchString(p) && isDockerfile(path.Base(p)) {
			out = append(out, p)
		}
	}
	return out
}

// holdsPackage reports whether the root holds a package that a build with no
// Dockerfile can start from.
func holdsPackage(r *Repo) bool {
	for _, p := range []string{"package.json", "go.mod", "Gemfile", "pyproject.toml", "requirements.txt", "manage.py"} {
		if r.Exists(p) {
			return true
		}
	}
	return false
}

func isDockerfile(base string) bool {
	return base == "Dockerfile" || base == "dockerfile" ||
		strings.HasPrefix(base, "Dockerfile.") || strings.HasSuffix(base, ".Dockerfile")
}

// builtByCompose looks for a compose file that both names the image and builds
// it, such as the docker-compose.build.yml beside the one a user runs.
func builtByCompose(r *Repo, repo string) (ownImage, bool) {
	for _, p := range r.Files() {
		base := path.Base(p)
		if isExamplePath(p) || !strings.Contains(base, "compose") || !isYAML(base) {
			continue
		}
		body, ok := r.ReadString(p)
		if !ok {
			continue
		}
		for _, svc := range parseCompose(body) {
			if !svc.hasBuild || imageRepository(svc.image) != repo {
				continue
			}
			return ownImage{sure: true, why: fmt.Sprintf("%s builds %s from this repository.", p, repo)}, true
		}
	}
	return ownImage{}, false
}

func isYAML(base string) bool {
	return strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".yaml")
}

// builtByWorkflow looks for a GitHub Actions job that builds the image: a build
// step tags it, or the step that makes the tags for a build names it. Any other
// image in the job is one that the job uses, such as a database under services.
//
// A tag that holds a secret or another value that is not in the file is compared
// by its last part, which is no proof.
func builtByWorkflow(r *Repo, repo string) (ownImage, bool) {
	var maybe ownImage
	for _, p := range r.InDir(".github/workflows") {
		if !isYAML(p) {
			continue
		}
		body, ok := r.Read(p)
		if !ok {
			continue
		}
		var doc struct {
			Env  map[string]yaml.Node `yaml:"env"`
			Jobs map[string]yaml.Node `yaml:"jobs"`
		}
		if yaml.Unmarshal(body, &doc) != nil {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(doc.Jobs)) {
			node := doc.Jobs[name]
			builds, metadata := buildSteps(&node, doc.Env)
			if maybe.why == "" && slices.ContainsFunc(builds, func(b buildStep) bool { return slices.Contains(b.names, path.Base(repo)) }) {
				maybe = ownImage{why: fmt.Sprintf("%s builds an image called %s, and the rest of its name is not written there.", p, path.Base(repo))}
			}
			built := slices.IndexFunc(builds, func(b buildStep) bool { return slices.Contains(b.images, repo) })
			if len(builds) == 0 || built < 0 && !slices.Contains(metadata, repo) {
				continue
			}
			if len(builds) == 1 {
				built = 0
			}
			own := ownImage{sure: true, why: fmt.Sprintf("%s builds and publishes %s.", p, repo)}
			if built >= 0 {
				own.dockerfile = builds[built].dockerfile(r)
				own.target = builds[built].target
				own.rootContext = normalizeDir(builds[built].context) == ""
			}
			return own, true
		}
	}
	return maybe, maybe.why != ""
}

// buildStep is one step of a job that builds an image, and the repositories it
// tags the image with.
type buildStep struct {
	file, context, target string
	images                []string
	// names are the last parts of the tags that cannot be read in full.
	names []string
}

// dockerfile is the step's Dockerfile when it is in this repository. An
// expression such as ${{ matrix.file }} names no file here.
func (b buildStep) dockerfile(r *Repo) string {
	file := b.file
	if file == "" {
		file = path.Join(orDefault(b.context, "."), "Dockerfile")
	}
	file = path.Clean(file)
	if !r.Exists(file) {
		return ""
	}
	return file
}

var (
	dockerBuildCommand = regexp.MustCompile(`\bdocker\s+(?:buildx\s+)?build\b([^\n;&|]*)`)
	buildTag           = regexp.MustCompile(`(?:^|\s)(?:-t|--tag)(?:\s+|=)(\S+)`)
	// What a job tags or pushes after a build is what it built.
	dockerNames        = regexp.MustCompile(`\bdocker\s+(?:image\s+)?(?:tag\s+\S+|push(?:\s+-\S+)*)\s+([^\s;&|]+)`)
	workflowExpression = regexp.MustCompile(`\$\{\{[^}]*\}\}`)
	workflowVariable   = regexp.MustCompile(`\$\{\{\s*env\.(\w+)\s*\}\}|\$\{(\w+)\}|\$(\w+)`)
)

// buildSteps returns the steps of a job that build an image, and the images that
// a metadata step of the same job makes tags for.
func buildSteps(job *yaml.Node, outer map[string]yaml.Node) (builds []buildStep, metadata []string) {
	var parsed struct {
		Env   map[string]yaml.Node `yaml:"env"`
		Steps []yaml.Node          `yaml:"steps"`
	}
	if job.Decode(&parsed) != nil {
		return nil, nil
	}
	var named []string
	for i := range parsed.Steps {
		var step struct {
			Uses string               `yaml:"uses"`
			Run  string               `yaml:"run"`
			Env  map[string]yaml.Node `yaml:"env"`
			With map[string]yaml.Node `yaml:"with"`
		}
		if parsed.Steps[i].Decode(&step) != nil {
			continue
		}
		fill := func(text string) string {
			text = workflowVariable.ReplaceAllStringFunc(text, func(ref string) string {
				m := workflowVariable.FindStringSubmatch(ref)
				for _, env := range []map[string]yaml.Node{step.Env, parsed.Env, outer} {
					if v, ok := env[m[1]+m[2]+m[3]]; ok {
						return v.Value
					}
				}
				return ref
			})
			// Nobody can fill in the rest here. Written without spaces it stays one word.
			return workflowExpression.ReplaceAllString(text, "$$unknown")
		}
		with := func(key string) string { return fill(step.With[key].Value) }
		switch {
		case strings.HasPrefix(step.Uses, "docker/metadata-action@"):
			metadata = append(metadata, taggedImages(with("images"))...)
			named = append(named, partNames(with("images"))...)
		case strings.HasPrefix(step.Uses, "docker/build-push-action@"):
			builds = append(builds, buildStep{file: with("file"), context: with("context"), target: with("target"),
				images: append(taggedImages(with("tags")), outputNames(with("outputs"))...), names: partNames(with("tags"))})
		case strings.HasPrefix(step.Uses, "docker/bake-action@"):
			// What it builds is in a file of its own, which is not read.
			builds = append(builds, buildStep{file: "$"})
		default:
			run := fill(strings.ReplaceAll(step.Run, "\\\n", " "))
			for _, m := range dockerNames.FindAllStringSubmatch(run, -1) {
				metadata = append(metadata, taggedImages(strings.Trim(m[1], `"'`))...)
				named = append(named, partNames(strings.Trim(m[1], `"'`))...)
			}
			for _, m := range dockerBuildCommand.FindAllStringSubmatch(run, -1) {
				b := buildStep{file: "$"}
				for _, tag := range buildTag.FindAllStringSubmatch(m[1], -1) {
					b.images = append(b.images, taggedImages(strings.Trim(tag[1], `"'`))...)
					b.names = append(b.names, partNames(strings.Trim(tag[1], `"'`))...)
				}
				builds = append(builds, b)
			}
		}
	}
	if len(builds) > 0 {
		builds[0].names = append(builds[0].names, named...)
	}
	return builds, metadata
}

// partNames are the last parts of the images whose names hold a variable.
func partNames(list string) []string {
	var out []string
	for _, word := range strings.FieldsFunc(list, func(c rune) bool { return strings.ContainsRune(" \t\r\n,", c) }) {
		name := withoutTag(word)
		if last := path.Base(name); strings.Contains(name, "$") && !strings.ContainsAny(last, "$=") && last != "." && last != "/" {
			out = append(out, last)
		}
	}
	return out
}

// taggedImages reads a list of images, one a line or with commas between them. A
// line of the metadata step can also be name=IMAGE,enable=true.
func taggedImages(list string) []string {
	var out []string
	for _, word := range strings.FieldsFunc(list, func(c rune) bool { return strings.ContainsRune(" \t\r\n,", c) }) {
		word = strings.TrimPrefix(word, "name=")
		if repo := imageRepository(word); repo != "" && !strings.Contains(word, "=") {
			out = append(out, repo)
		}
	}
	return out
}

// outputNames are the images in the outputs of a build that pushes by digest.
func outputNames(outputs string) []string {
	var out []string
	for _, word := range strings.FieldsFunc(outputs, func(c rune) bool { return strings.ContainsRune(" \t\r\n,\"", c) }) {
		if name, ok := strings.CutPrefix(word, "name="); ok {
			out = append(out, taggedImages(name)...)
		}
	}
	return out
}

var gitRemoteURL = regexp.MustCompile(`(?m)^\s*url\s*=\s*"?([^"\s]+)"?\s*$`)

// gitRemote is a remote's owner and name, in lower case.
type gitRemote struct {
	// owner is only ever compared. For a folder it is one of the person's own
	// directories, so it is not printed.
	owner, name string
}

// gitRemotes returns the repository's owner and name in each remote of the
// checkout.
//
// An address holds more than that: a login, a host, a token in the path of some
// hosts. So only the last two parts are kept, only the name is ever repeated, and
// an address that cannot be read is left out.
//
// known is false when there is a repository and nobody could read its remotes. No
// remotes and unknown remotes are two answers.
func gitRemotes(r *Repo) (remotes []gitRemote, known bool) {
	var addresses []string
	if body, ok := r.ReadString(".git/config"); ok {
		for _, m := range gitRemoteURL.FindAllStringSubmatch(body, -1) {
			addresses = append(addresses, m[1])
		}
		known = true
	} else {
		addresses, known = askGitForRemotes(r.root)
	}
	for _, address := range addresses {
		if remote := readRemote(address); remote.name != "" {
			remotes = append(remotes, remote)
		}
	}
	return remotes, known
}

// askGitForRemotes is for a linked worktree or a submodule, where .git is a file,
// and for a folder inside a repository.
func askGitForRemotes(root string) (addresses []string, known bool) {
	if !insideRepository(root) {
		return nil, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := projectgit.Output(ctx, root, "config", "--local", "--get-regexp", `^remote\..*\.url$`)
	var exit *exec.ExitError
	if err != nil {
		// Exit 1 is git's own "there are none".
		return nil, errors.As(err, &exit) && exit.ExitCode() == 1
	}
	for _, line := range strings.Split(string(out), "\n") {
		if _, address, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			addresses = append(addresses, address)
		}
	}
	return addresses, true
}

// insideRepository reports whether the folder or one above it has a .git. A tree
// that is only in memory has no folder.
func insideRepository(root string) bool {
	dir, err := filepath.Abs(root)
	if err != nil {
		return true
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return false
	}
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil || !errors.Is(err, fs.ErrNotExist) {
			return true
		}
		above := filepath.Dir(dir)
		if above == dir {
			return false
		}
		dir = above
	}
}

func readRemote(address string) gitRemote {
	where := address
	if strings.Contains(address, "://") {
		u, err := url.Parse(address)
		if err != nil {
			return gitRemote{}
		}
		where = u.Path
	} else {
		// git@host:owner/name, or a folder.
		where = where[strings.LastIndexByte(where, '@')+1:]
		where = where[strings.LastIndexByte(where, ':')+1:]
		where, _, _ = strings.Cut(where, "?")
		where, _, _ = strings.Cut(where, "#")
	}
	where = "/" + strings.Trim(where, "/")
	name := strings.TrimSuffix(path.Base(where), ".git")
	if name == "/" || strings.ContainsAny(name, "@:\\") || !showable(name) {
		return gitRemote{}
	}
	return gitRemote{strings.ToLower(strings.Trim(path.Base(path.Dir(where)), "/.")), strings.ToLower(name)}
}

// showable reports whether text from somebody's repository can be repeated in a
// manifest, which is committed, or on a screen. The names of images and of git
// remotes go through here. Commands and build contexts do not yet.
func showable(text string) bool {
	// A variable's default is text too, so it is looked at as written and filled in.
	if len(livekey.Scan(text, "the value")) > 0 || len(livekey.Scan(composeDefault(text), "the value")) > 0 {
		return false
	}
	// An @ that is left when the digest at the end is gone has a login before it.
	return !strings.Contains(imageDigestEnd.ReplaceAllString(composeDefault(text), ""), "@")
}

type projectName struct{ name, from string }

// projectNames are the names the repository gives itself at its root.
func projectNames(r *Repo) []projectName {
	var out []projectName
	if body, ok := r.Read("package.json"); ok {
		var pkg packageJSON
		if json.Unmarshal(body, &pkg) == nil && pkg.Name != "" {
			out = append(out, projectName{strings.ToLower(path.Base(pkg.Name)), "the package in package.json"})
		}
	}
	if body, ok := r.ReadString("go.mod"); ok {
		if name := goModuleName(goModulePath(body)); name != "" {
			out = append(out, projectName{strings.ToLower(name), "the module in go.mod"})
		}
	}
	if r.Exists("pyproject.toml") {
		raw, _ := r.Read("pyproject.toml")
		var doc struct{ Project struct{ Name string } }
		if toml.Unmarshal(raw, &doc) == nil && doc.Project.Name != "" {
			out = append(out, projectName{strings.ToLower(doc.Project.Name), "the project in pyproject.toml"})
		}
	}
	return append(out, projectName{strings.ToLower(r.RootName()), "this directory"})
}

var goMajorVersion = regexp.MustCompile(`^v[0-9]+$`)

// goModuleName is the last word of a module path that is not its major version.
// A module named by its own domain, example.app/v2, is named example.
func goModuleName(module string) string {
	base := path.Base(module)
	if goMajorVersion.MatchString(base) {
		base = path.Base(path.Dir(module))
	}
	if base == "." || base == "/" {
		return ""
	}
	if strings.HasPrefix(module, base) {
		base, _, _ = strings.Cut(base, ".")
	}
	return base
}

// PublishedImage is a service whose compose file runs an image this repository
// publishes. The draft builds the service from the checkout instead.
type PublishedImage struct {
	Service string `json:"service"`
	Image   string `json:"image"`
	Why     string `json:"why"`
}

// findings report a compose service that runs an image this repository
// publishes as a service of the checkout, in the directory its Dockerfile is in,
// so that it joins what the other analyzers found there.
func (own ownImage) findings(name, kind, evidence, image, detail string) []Finding {
	extra := map[string]string{
		"dir": dirOf(own.dockerfile), "name_from": "compose",
		"published": composeDefault(image), "published_why": own.why,
	}
	if !own.sure {
		extra["published_ask"] = "yes"
	}
	return []Finding{{
		Kind: KindService, Subject: name, Value: kind,
		Confidence: Medium, Evidence: evidence, Detail: detail, Extra: extra,
	}}
}

// AnswerCheckout is the answer that builds a service from this repository.
const AnswerCheckout = "checkout"

// publishedImageQuestion asks whether a service is this repository's own code.
// The checkout is the default, because the wrong image passes and says nothing
// while a wrong build fails and says why.
func publishedImageQuestion(c *candidate) Question {
	return Question{
		ID:      "service." + c.name + ".image",
		Prompt:  fmt.Sprintf("Is %s built from the code in this repository?", c.name),
		Options: []string{AnswerCheckout, c.published},
		Default: AnswerCheckout,
		Image:   c.published,
		Why: c.publishedWhy + " Answer " + AnswerCheckout + " to test the code here, or the image's name " +
			"when it is not built from this repository. A published image never contains your change.",
	}
}

// sameNameImage records that a compose file runs an image under the name of a
// service that has its own Dockerfile. The image used to win without a word.
func (c *candidate) sameNameImage(image string) {
	if c.published != "" {
		return
	}
	c.published, c.publishedAsk = composeDefault(image), true
	c.publishedWhy = fmt.Sprintf("This repository has a Dockerfile for %s, and a compose file runs %s under the same name.",
		c.name, c.published)
}
