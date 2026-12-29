package build

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"
	"gopkg.in/yaml.v3"
)

// A buildpack writes a Dockerfile for a service that does not have one.
//
// Most repositories do not. Requiring one before af up works would mean the
// first thing Antifailure asks of somebody is to write the file they came here
// to avoid writing, so the generated Dockerfile has to be good enough to run
// the real application, not a demonstration.
//
// Three properties matter more than cleverness. The dependency install is its
// own layer keyed on the lockfile, so editing a source file does not reinstall
// the world. The lockfile is honoured exactly, because a preview environment
// that resolves different versions than production is testing a different
// application. The runtime stage carries only tools its scripts need.

// Buildpack is a generated build for one service.
type Buildpack struct {
	// Name identifies the buildpack, for output and for tests.
	Name string
	// Dockerfile is the generated content.
	Dockerfile string
	// Why explains, in one or two sentences, what was detected and what was
	// decided from it. It is printed by af build explain and written into the
	// manifest comment by af init.
	Why string
	// Port is the port the generated image listens on, when the buildpack can
	// tell. Zero means it could not.
	Port int
}

// fileSet is what a buildpack reads: a lookup for whether a path exists in the
// build context and a reader for its content.
//
// It is an interface rather than a directory so that detection runs against
// the context that will actually be sent to the daemon. Reading the disk
// separately would let a file excluded by .dockerignore decide the build, and
// then be missing when the build runs.
type fileSet interface {
	Has(path string) bool
	Read(path string) ([]byte, bool)
}

// DetectBuildpack picks a buildpack for a service directory.
//
// dir is relative to the context root and slash separated, or empty for the
// root. A service in a monorepo package is built with the whole repository as
// context, because its dependencies live in the root lockfile.
func DetectBuildpack(fs fileSet, dir, command string, port int) (*Buildpack, bool) {
	for _, d := range buildpacks {
		if bp, ok := d(fs, dir, command, port); ok {
			return bp, true
		}
	}
	return nil, false
}

type detector func(fs fileSet, dir, command string, port int) (*Buildpack, bool)

// Ordered by how specific the evidence is. Go before Node, because a Go
// service with a small frontend has both a go.mod and a package.json, and the
// go.mod is the one that says what the service is.
var buildpacks = []detector{goBuildpack, nodeBuildpack, pythonBuildpack, rubyBuildpack, phpBuildpack}

func at(dir, name string) string {
	if dir == "" || dir == "." {
		return name
	}
	return strings.TrimSuffix(dir, "/") + "/" + name
}

// ---------------------------------------------------------------- Node

type nodeManager struct {
	name                string
	lockfile            string
	installArgs         string
	corepack            bool
	pin                 string
	early               bool
	makeStart           bool
	depsTools, runTools scriptTools
}

// Ordered so that a repository with several lockfiles picks the one its
// developers actually use. pnpm and yarn write their own lockfile and also
// leave a package-lock.json behind often enough that checking npm first would
// pick the wrong one and install different versions than production.
var nodeManagers = []nodeManager{
	{name: "pnpm", lockfile: "pnpm-lock.yaml", installArgs: "pnpm install --frozen-lockfile", corepack: true},
	{name: "yarn", lockfile: "yarn.lock", installArgs: "yarn install --frozen-lockfile", corepack: true},
	{name: "bun", lockfile: "bun.lockb", installArgs: "bun install --frozen-lockfile"},
	{name: "npm", lockfile: "package-lock.json", installArgs: "npm ci"},
}

var toolNode = regexp.MustCompile(`(?m)^\s*nodejs\s+(\S+)`)

// under is the part of a fileSet below one folder.
type under struct {
	fs  fileSet
	dir string
}

func (u under) Has(p string) bool            { return u.fs.Has(path.Join(u.dir, p)) }
func (u under) Read(p string) ([]byte, bool) { return u.fs.Read(path.Join(u.dir, p)) }

// nodeWorkspaceAbove returns the folder of the nearest workspace that dir is a
// member of, when that folder is neither dir nor the context root.
func nodeWorkspaceAbove(fs fileSet, dir string) string {
	dir = path.Clean("./" + dir)
	for _, m := range nodeManagers {
		if fs.Has(at(dir, m.lockfile)) {
			return ""
		}
	}
	for up := path.Dir(dir); up != "." && !strings.HasPrefix(up, ".."); up = path.Dir(up) {
		if isNodeWorkspace(under{fs, up}) {
			return up
		}
	}
	return ""
}

func nodeBuildpack(fs fileSet, dir, command string, port int) (*Buildpack, bool) {
	pkgPath := at(dir, "package.json")
	raw, ok := fs.Read(pkgPath)
	if !ok {
		return nil, false
	}
	type nodePackage struct {
		Name    string            `json:"name"`
		Scripts map[string]string `json:"scripts"`
		Engines struct {
			Node string `json:"node"`
		} `json:"engines"`
		Volta          struct{ Node string }
		PackageManager string `json:"packageManager"`
		Workspaces     json.RawMessage
	}
	var pkg nodePackage
	// A package.json that does not parse is still evidence this is a Node
	// service. Refusing here would send the user to the buildpack that fits
	// worst rather than to the error that says what is wrong with their file.
	_ = json.Unmarshal(raw, &pkg)

	// A workspace in a folder is read as if that folder were the root.
	base := nodeWorkspaceAbove(fs, dir)
	if base != "" {
		fs, dir = under{fs, base}, strings.TrimPrefix(path.Clean("./"+dir), base+"/")
	}

	// The fallback when nothing is found. npm install rather than npm ci: ci
	// refuses to run at all without a lockfile, so a Dockerfile that reaches
	// for it here cannot succeed, and every repository without a lockfile
	// would get a build that fails on a message about npm ci's usage rather
	// than about anything the developer did.
	mgr := nodeManager{name: "npm", installArgs: "npm install --no-audit --no-fund"}
	found, own := false, false
	for _, folder := range []string{dir, ""} {
		for _, m := range nodeManagers {
			if fs.Has(at(folder, m.lockfile)) {
				mgr, found, own = m, true, folder == dir
				break
			}
		}
		if found {
			break
		}
	}
	manager := pkg.PackageManager
	versionDirs := []string{dir}
	conflict := false
	if dir != "" && dir != "." && !own {
		var root nodePackage
		b, _ := fs.Read("package.json")
		_ = json.Unmarshal(b, &root)
		manager = orDefault(manager, root.PackageManager)
		if nodeMember(fs, dir, root.Workspaces) {
			versionDirs = append(versionDirs, "")
			pkg.Engines.Node, conflict = workspaceNode(pkg.Engines.Node, root.Engines.Node)
			pkg.Volta.Node = orDefault(pkg.Volta.Node, root.Volta.Node)
		}
	}
	if name, _, cut := strings.Cut(manager, "@"); cut {
		for _, m := range nodeManagers {
			if m.name == name {
				mgr, found = m, true
				break
			}
		}
	}

	if dir != "" && dir != "." && len(versionDirs) == 1 {
		// A version file at the top of the repository counts for every folder.
		versionDirs = append(versionDirs, "")
	}
	major := nodeMajor(fs, versionDirs, pkg.Engines.Node, pkg.Volta.Node)
	if pin, _, _ := strings.Cut(manager, "+"); pinnedManager.MatchString(pin) && strings.HasPrefix(pin, mgr.name+"@") {
		mgr.pin = pin
	} else if mgr.name == "pnpm" && manager == "" {
		lock := mgr.lockfile
		if own {
			lock = at(dir, lock)
		}
		raw, _ := fs.Read(lock)
		if match := pnpmLockPin.FindSubmatch(raw); match != nil {
			mgr.pin = "pnpm@" + string(match[1])
		} else if match := pnpmLockVersion.FindSubmatch(raw); match != nil {
			mgr.pin = "pnpm@" + map[string]string{"5.4": "7", "6.0": "8", "9.0": "10"}[string(match[1])]
		}
	}
	hasBuild := pkg.Scripts["build"] != ""
	if hasBuild && mgr.name == "npm" {
		mgr.installArgs += " --include=dev"
	}
	start := command
	if start == "" {
		switch {
		case pkg.Scripts["start"] != "":
			start = mgr.name + " run start"
		default:
			start = "node index.js"
		}
	}

	mgr.scriptTools(fs, dir, pkg.Scripts, start)

	// A service below the context root is one package of a larger tree, and
	// the single package Dockerfile below is wrong for it in three ways at
	// once: it copies the package's manifest and the root lockfile into ONE
	// directory, so pnpm sees a workspace with its members missing and every
	// file the lockfile names absent (a design partner's first af up died on
	// ERR_PNPM_PATCH_NOT_FOUND on its patch for fastify 5.12.5); it runs the
	// root's build script rather than the package's; and it starts the
	// process from the root, where `pnpm run start` is somebody else's start.
	if dir != "" && dir != "." {
		bp := nodeNestedBuildpack(fs, dir, base, mgr, found, major, pkg.Name, hasBuild, start, command, port)
		if conflict {
			bp.Why += " The Node versions do not overlap, so the build uses the service's version."
		}
		return bp, true
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# Generated by Antifailure. https://antifailure.dev/docs/guides/build\n")
	fmt.Fprintf(&b, "FROM %s AS deps\n", nodeImage(major))
	b.WriteString(mgr.depsTools.install())
	b.WriteString("WORKDIR /app\n")
	if mgr.corepack {
		// Pinned by package.json's packageManager field when there is one, so
		// the version that installs is the version the repository declares.
		b.WriteString(mgr.enable(corepackBuild))
	}
	if mgr.name == "bun" {
		b.WriteString("RUN npm install -g bun\n")
	}
	// Only the files the install reads, so a source edit does not invalidate
	// the dependency layer. This is the difference between a five second
	// rebuild and a three minute one.
	mgr.early = mgr.early || isNodeWorkspace(fs)
	if mgr.early {
		b.WriteString("COPY . .\n")
	} else {
		b.WriteString("COPY " + strings.Join(nodeInstallInputs(fs, dir, mgr), " ") + " ./\n")
	}
	// The directory has to exist even when the install created nothing,
	// because the runtime stage copies it unconditionally and COPY --from
	// fails on a path that is not there. An application with no dependencies
	// yet is a real thing, and it is usually the first one somebody tries.
	fmt.Fprintf(&b, "RUN mkdir -p /app/node_modules && %s\n", mgr.installArgs)
	b.WriteString("\n")

	fmt.Fprintf(&b, "FROM %s AS runtime\n", nodeImage(major))
	b.WriteString(mgr.runTools.install())
	b.WriteString("WORKDIR /app\n")
	b.WriteString("ENV NODE_ENV=production\n")
	if mgr.corepack {
		b.WriteString(mgr.enable(corepackRuntime))
	}
	// Install hooks can put tools in subfolders beside node_modules.
	if mgr.early {
		b.WriteString(mgr.copySource("--from=deps /app /app"))
	} else {
		b.WriteString("COPY --from=deps /app/node_modules ./node_modules\n")
		b.WriteString(mgr.copySource(". ."))
	}
	if mgr.makeStart {
		b.WriteString("RUN chown node:node /app\nUSER node\n")
	}
	if hasBuild {
		fmt.Fprintf(&b, "RUN %s run build\n", mgr.name)
	}
	if port > 0 {
		fmt.Fprintf(&b, "ENV PORT=%d\nEXPOSE %d\n", port, port)
	}
	// Let the server create its data directory without running as root.
	if !mgr.makeStart {
		b.WriteString("RUN chown node:node /app\nUSER node\n")
	}
	fmt.Fprintf(&b, "CMD %s\n", shellForm(start))

	why := fmt.Sprintf(
		"package.json and %s put this on Node %s with %s.", mgr.lockfile, major, mgr.name)
	if !found {
		why = fmt.Sprintf(
			"package.json puts this on Node %s. No lockfile was found, so npm install is used "+
				"and it may resolve versions production does not have. Commit a lockfile and "+
				"the environment gets the versions production has.", major)
	}
	if hasBuild {
		why += " The build script runs before the image is finished."
	}
	return &Buildpack{Name: "node", Dockerfile: b.String(), Why: why, Port: port}, true
}

// NodeAssetStage builds an embedded package even inside a Go module.
// Its runtime stage holds the output in the package directory.
func NodeAssetStage(fs fileSet, dir string) (string, bool) {
	raw, ok := fs.Read(at(dir, "package.json"))
	var pkg struct{ Scripts map[string]string }
	if !ok || json.Unmarshal(raw, &pkg) != nil || strings.TrimSpace(pkg.Scripts["build"]) == "" {
		return "", false
	}
	bp, ok := nodeBuildpack(fs, dir, "", 0)
	if !ok {
		return "", false
	}
	return bp.Dockerfile, true
}

// nodeNestedBuildpack builds a Node package that lives below the context root.
//
// Two shapes, decided by where the lockfile is.
//
// The package has its own lockfile: it is a self contained application that
// happens to sit in a subdirectory. Its dependencies install in its own
// directory, keyed on its own manifest, exactly like the single package case,
// only one level down.
//
// Otherwise it is a workspace member, and the install belongs to the
// workspace root. A workspace install reads far more than package.json and
// the lockfile: every member's manifest, the patch files the lockfile names,
// .yarn's releases and plugins, and whatever a member's postinstall runs. No
// list of those is complete, and a file missing from it fails the install
// with an error about the user's repository rather than about this file. So
// the whole context goes in before the install. That gives up the separate
// dependency layer, which costs a reinstall when source changes; a fast
// build that cannot install is not a trade anybody would take. It is also how
// a hand written workspace Dockerfile does it.
func nodeNestedBuildpack(
	fs fileSet, dir, base string, mgr nodeManager, found bool, major, name string,
	hasBuild bool, start, command string, port int,
) *Buildpack {
	dir = strings.TrimSuffix(dir, "/")
	ownLock := mgr.lockfile != "" && fs.Has(at(dir, mgr.lockfile))
	workspace := !ownLock && (found || isNodeWorkspace(fs))

	var b strings.Builder
	fmt.Fprintf(&b, "# Generated by Antifailure. https://antifailure.dev/docs/guides/build\n")
	var why string
	if workspace {
		maps.Copy(mgr.runTools, mgr.depsTools)
		fmt.Fprintf(&b, "FROM %s AS runtime\n", nodeImage(major))
		b.WriteString(mgr.runTools.install())
		b.WriteString("WORKDIR /app\n")
		if mgr.corepack {
			b.WriteString(mgr.enable(corepackBuild))
		}
		if mgr.name == "bun" {
			b.WriteString("RUN npm install -g bun\n")
		}
		// The whole workspace, because the install reads files from all of
		// it. node_modules and .git are not in the context for a generated
		// build, so this is source.
		// pnpm records its store under the install user's home. Use the
		// same user at start so it can reuse that store and write caches.
		if mgr.makeStart || mgr.name == "pnpm" && mgr.pin != "" {
			b.WriteString("RUN chown node:node /app\nCOPY --chown=node:node . .\nUSER node\n")
		} else {
			b.WriteString("COPY . .\n")
		}
		if base != "" {
			fmt.Fprintf(&b, "WORKDIR /app/%s\n", base)
		}
		// Build scripts can import a sibling's source. Install the workspace
		// together and limit the build itself to the service and its dependencies.
		fmt.Fprintf(&b, "RUN %s\n", mgr.installArgs)
		b.WriteString("ENV NODE_ENV=production\n")
		if hasBuild {
			fmt.Fprintf(&b, "RUN %s\n", workspaceBuild(fs, dir, mgr, name))
		}
		where := "at the root"
		if base != "" {
			where = "in " + base
		}
		why = fmt.Sprintf("%s/package.json and the %s workspace %s put this on Node %s, "+
			"so the whole workspace installs from %s and the service starts from %s.",
			path.Join(base, dir), mgr.name, where, major, orDefault(mgr.lockfile, "the root package.json"), path.Join(base, dir))
	} else {
		fmt.Fprintf(&b, "FROM %s AS deps\n", nodeImage(major))
		b.WriteString(mgr.depsTools.install())
		fmt.Fprintf(&b, "WORKDIR /app/%s\n", dir)
		if mgr.corepack {
			b.WriteString(mgr.enable(corepackBuild))
		}
		if mgr.name == "bun" {
			b.WriteString("RUN npm install -g bun\n")
		}
		inputs := nodeInstallInputs(fs, dir, mgr)
		if mgr.early {
			b.WriteString("COPY . /app\n")
		} else {
			b.WriteString("COPY " + strings.Join(inputs, " ") + " ./\n")
		}
		fmt.Fprintf(&b, "RUN mkdir -p node_modules && %s\n\n", mgr.installArgs)
		fmt.Fprintf(&b, "FROM %s AS runtime\n", nodeImage(major))
		b.WriteString(mgr.runTools.install())
		b.WriteString("WORKDIR /app\n")
		b.WriteString("ENV NODE_ENV=production\n")
		if mgr.corepack {
			b.WriteString(mgr.enable(corepackRuntime))
		}
		if mgr.early {
			b.WriteString(mgr.copySource("--from=deps /app /app"))
		} else {
			b.WriteString(mgr.copySource(". ."))
			fmt.Fprintf(&b, "COPY --from=deps /app/%s/node_modules ./%s/node_modules\n", dir, dir)
		}
		fmt.Fprintf(&b, "WORKDIR /app/%s\n", dir)
		if mgr.makeStart {
			b.WriteString("RUN chown node:node /app\nUSER node\n")
		}
		if hasBuild {
			fmt.Fprintf(&b, "RUN %s run build\n", mgr.name)
		}
		why = fmt.Sprintf("%s/package.json and %s put this on Node %s with %s, installed and started "+
			"from %s.", dir, at(dir, mgr.lockfile), major, mgr.name, dir)
		if !found {
			why = fmt.Sprintf("%s/package.json puts this on Node %s. No lockfile was found, so npm install "+
				"is used and it may resolve versions production does not have.", dir, major)
		}
	}
	if workspace {
		fmt.Fprintf(&b, "WORKDIR %s\n", path.Join("/app", base, dir))
	}
	if port > 0 {
		fmt.Fprintf(&b, "ENV PORT=%d\nEXPOSE %d\n", port, port)
	}
	b.WriteString("USER node\n")
	fmt.Fprintf(&b, "CMD %s\n", shellForm(start))
	if hasBuild {
		why += " The build script runs before the image is finished."
	}
	return &Buildpack{Name: "node", Dockerfile: b.String(), Why: why, Port: port}
}

// isNodeWorkspace reports whether the context root declares a workspace.
func isNodeWorkspace(fs fileSet) bool {
	if fs.Has("pnpm-workspace.yaml") {
		return true
	}
	raw, ok := fs.Read("package.json")
	if !ok {
		return false
	}
	var root struct {
		Workspaces json.RawMessage `json:"workspaces"`
	}
	if json.Unmarshal(raw, &root) != nil {
		return false
	}
	w := strings.TrimSpace(string(root.Workspaces))
	return w != "" && w != "null" && w != "[]" && w != "{}"
}

func nodeMember(fs fileSet, dir string, raw json.RawMessage) bool {
	var packages []string
	var config struct{ Packages []string }
	if data, ok := fs.Read("pnpm-workspace.yaml"); ok {
		_ = yaml.Unmarshal(data, &config)
	} else if json.Unmarshal(raw, &packages) != nil {
		_ = json.Unmarshal(raw, &config)
	}
	member := false
	for _, pattern := range append(packages, config.Packages...) {
		p, exclude := strings.CutPrefix(pattern, "!")
		if ok, _ := regexp.MatchString("^"+globToRegexp(strings.TrimPrefix(p, "./"))+"$", dir); ok {
			if exclude {
				return false
			}
			member = true
		}
	}
	return member
}

// workspaceBuild is the command that builds one member of a workspace.
//
// A member's build routinely needs its workspace dependencies built first: a
// Next.js app importing a TypeScript package that compiles to dist. Running
// the member's own build script alone fails on a missing dist that the
// developer's machine always has. So the build goes through whatever orders
// the workspace: turbo when the repository uses it, and pnpm's own
// topological filter otherwise, where `name...` is the package and
// everything it depends on, each built in dependency order, and members with
// no build script are skipped. npm and yarn have no equivalent that works on
// every version, so they build the member alone.
func workspaceBuild(fs fileSet, dir string, mgr nodeManager, name string) string {
	if name != "" && fs.Has("turbo.json") && rootDependsOn(fs, "turbo") {
		runner := map[string]string{"pnpm": "pnpm exec", "yarn": "yarn", "bun": "bunx", "npm": "npx"}[mgr.name]
		return fmt.Sprintf("%s turbo run build --filter=%s", runner, quote(name+"..."))
	}
	if name != "" && mgr.name == "pnpm" {
		return fmt.Sprintf("pnpm --filter %s run build", quote(name+"..."))
	}
	return fmt.Sprintf("cd %s && %s run build", quote(dir), mgr.name)
}

// rootDependsOn reports whether the root package.json depends on a package.
func rootDependsOn(fs fileSet, dep string) bool {
	raw, ok := fs.Read("package.json")
	if !ok {
		return false
	}
	var root struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if json.Unmarshal(raw, &root) != nil {
		return false
	}
	_, a := root.Dependencies[dep]
	_, b := root.DevDependencies[dep]
	return a || b
}

func orDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// corepackBuild and corepackRuntime put the package manager in the image.
//
// corepack downloads pnpm or yarn on first use and caches it under the
// invoking user's home. The install runs as root, so the copy lands in
// /root, and the service then starts as the node user, whose `pnpm run start`
// finds no copy and goes to registry.npmjs.org for one. In an environment
// whose egress is sealed, which is every Antifailure environment, that request
// is refused and the service exits during startup with ECONNRESET, having
// built perfectly. Found on the first real af up of a pnpm workspace.
//
// A shared COREPACK_HOME the install fills and the runtime reads makes the
// version the build used the version that runs, with no network at start.
const (
	corepackBuild   = "ENV COREPACK_HOME=/opt/corepack\nRUN corepack enable\n"
	corepackRuntime = "ENV COREPACK_HOME=/opt/corepack\nCOPY --from=deps /opt/corepack /opt/corepack\nRUN corepack enable\n"
)

var pinnedManager = regexp.MustCompile(`^(pnpm|yarn)@[0-9]+\.[0-9]+\.[0-9]+$`)
var pnpmLockPin = regexp.MustCompile(`(?m)^    packageManagerDependencies:\s+pnpm:\s+specifier: ['"]?(\d+\.\d+\.\d+)['"]?\s*$`)
var pnpmLockVersion = regexp.MustCompile(`(?m)^lockfileVersion:\s*['"]?(5\.4|6\.0|9\.0)['"]?\s*$`)

func (m nodeManager) enable(recipe string) string {
	if m.pin == "" {
		return strings.Replace(recipe, "RUN corepack enable", "RUN command -v corepack >/dev/null || npm install -g corepack\nRUN corepack enable", 1)
	}
	install := "npm install -g " + m.pin
	if m.name == "pnpm" {
		step := "ENV PATH=/opt/corepack/bin:$PATH"
		if recipe == corepackBuild {
			step += "\nRUN " + install + " --prefix /opt/corepack"
		}
		return strings.Replace(recipe, "RUN corepack enable", step, 1)
	}
	if strings.HasPrefix(m.pin, "yarn@") && !strings.HasPrefix(m.pin, "yarn@1.") {
		install = "npm install -g corepack && corepack enable && corepack install -g " + m.pin
	}
	return strings.Replace(recipe, "RUN corepack enable", "RUN mkdir -p /opt/corepack && (command -v corepack >/dev/null && corepack enable || "+install+")", 1)
}

// nodeInstallInputs lists the files the dependency install reads.
func nodeInstallInputs(fs fileSet, dir string, mgr nodeManager) []string {
	inputs := []string{at(dir, "package.json")}
	for _, candidate := range []string{mgr.lockfile, ".npmrc", ".yarnrc.yml", "pnpm-workspace.yaml"} {
		if p := at(dir, candidate); candidate != "" && fs.Has(p) {
			inputs = append(inputs, p)
		}
	}
	return inputs
}

func nodeMajor(fs fileSet, dirs []string, engines, volta string) string {
	if v := majorFromRange(engines); v != "" {
		return v
	}
	for _, dir := range dirs {
		for _, file := range []string{".nvmrc", ".node-version", ".tool-versions"} {
			if raw, ok := fs.Read(at(dir, file)); ok {
				if file == ".tool-versions" {
					m := toolNode.FindSubmatch(raw)
					if m == nil {
						continue
					}
					raw = m[1]
				}
				if v := majorFromRange(string(raw)); v != "" {
					return v
				}
			}
		}
	}
	if v := majorFromRange(volta); v != "" {
		return v
	}
	// The newest release that has been an LTS long enough that a repository
	// with no declared version is more likely to work on it than to break.
	return "22"
}

// Test the bounds together. An upper bound alone is not a version pin.
var nodeBound = regexp.MustCompile(`^(>=?|<=?|[=~^])?v?((\d+)(?:\.[0-9xX*]+){0,2})$`)

// Workspace hooks run on the same Node as the member's build.
func workspaceNode(member, root string) (string, bool) {
	for _, m := range strings.Split(member, "||") {
		for _, r := range strings.Split(root, "||") {
			if v := majorFromRange(m + " " + r); v != "" {
				return v, false
			}
		}
	}
	return member, majorFromRange(member) != "" && majorFromRange(root) != ""
}

// Latest stable releases from nodejs.org/dist/index.tab on 2026-12-26.
// Check the release in the image, not just the first day of each major.
var nodeReleases = []string{
	"v20.20.2", "v22.24.0", "v24.24.0", "v26.15.1", "v18.20.8",
	"v16.20.2", "v14.21.3", "v12.22.12", "v10.24.1", "v8.17.0",
}

// nodeImage names an image that exists. Node published no bookworm image for
// releases before 16 and no bullseye image for releases before 12.
func nodeImage(major string) string {
	debian := "bookworm"
	if n, err := strconv.Atoi(major); err == nil && n < 12 {
		debian = "buster"
	} else if err == nil && n < 16 {
		debian = "bullseye"
	}
	return "node:" + major + "-" + debian + "-slim"
}

// "20.x" is the same as "20".
var nodeAny = regexp.MustCompile(`(\d)(?:\.[xX*])+`)

// ">= 20" is the same as ">=20".
var nodeSpace = regexp.MustCompile(`([<>=~^])\s+(v?\d)`)
var nodeNumber = regexp.MustCompile(`\d+`)

func majorFromRange(s string) string {
	s = nodeSpace.ReplaceAllString(nodeAny.ReplaceAllString(s, "$1"), "$1$2")
	read, old := false, ""
	for _, branch := range strings.Split(s, "||") {
		terms := strings.Fields(branch)
		if len(terms) == 0 {
			continue
		}
		first := nodeBound.FindStringSubmatch(terms[0])
		if first == nil {
			continue
		}
		read = read || !slices.ContainsFunc(terms, func(t string) bool { return !nodeBound.MatchString(t) })
		// Keep the first named major when it works.
		fallback := ""
		for _, release := range nodeReleases {
			if !nodeFits(release, terms) {
				continue
			}
			major := semver.Major(release)[1:]
			if n, _ := strconv.Atoi(major); n < 16 {
				// Dependencies rarely install on a release this old. Use it only
				// when the range allows nothing newer.
				old = orDefault(old, major)
				continue
			}
			if major == first[3] {
				return major
			}
			fallback = orDefault(fallback, major)
		}
		if fallback != "" {
			return fallback
		}
	}
	if old != "" {
		return old
	}
	// A range that this cannot read still names a version.
	if n, err := strconv.Atoi(nodeNumber.FindString(s)); !read && err == nil && n >= 8 && n < 100 {
		return strconv.Itoa(n)
	}
	return ""
}

func nodeFits(release string, terms []string) bool {
	for _, term := range terms {
		m := nodeBound.FindStringSubmatch(term)
		if m == nil {
			return false
		}
		bound := "v" + m[2]
		cmp := semver.Compare(release, bound)
		switch m[1] {
		case ">", ">=", "<", "<=":
			if !strings.Contains(bound, ".") {
				cmp = semver.Compare(semver.Major(release), bound)
			}
			if m[1] == ">" && cmp <= 0 || m[1] == ">=" && cmp < 0 ||
				m[1] == "<" && cmp >= 0 || m[1] == "<=" && cmp > 0 {
				return false
			}
		default:
			if semver.Major(release) != "v"+m[3] || cmp < 0 {
				return false
			}
		}
	}
	return true
}

// ---------------------------------------------------------------- Python

func pythonBuildpack(fs fileSet, dir, command string, port int) (*Buildpack, bool) {
	type pyManager struct {
		file, install, why string
	}
	managers := []pyManager{
		{"uv.lock", "pip install uv && uv sync --frozen --no-dev", "uv.lock"},
		{"poetry.lock", "pip install poetry && poetry install --no-root --only main", "poetry.lock"},
		{"Pipfile.lock", "pip install pipenv && pipenv install --deploy --system", "Pipfile.lock"},
		{"requirements.txt", "pip install --no-cache-dir -r requirements.txt", "requirements.txt"},
	}
	var chosen *pyManager
	var chosenPath string
	for i := range managers {
		for _, p := range []string{at(dir, managers[i].file), managers[i].file} {
			if fs.Has(p) {
				chosen, chosenPath = &managers[i], p
				break
			}
		}
		if chosen != nil {
			break
		}
	}
	if chosen == nil && !fs.Has(at(dir, "pyproject.toml")) && fs.Has(at(dir, "setup.py")) {
		chosen = &pyManager{"setup.py", "pip install --no-cache-dir .", "setup.py"}
		chosenPath = at(dir, chosen.file)
	}
	if chosen == nil && !fs.Has(at(dir, "pyproject.toml")) {
		return nil, false
	}
	if chosen == nil {
		chosen = &pyManager{"pyproject.toml", "pip install --no-cache-dir .", "pyproject.toml"}
		chosenPath = at(dir, "pyproject.toml")
	}

	version := pythonVersion(fs, dir)
	start := command
	if start == "" {
		start = "python main.py"
	}

	var b strings.Builder
	b.WriteString("# Generated by Antifailure. https://antifailure.dev/docs/guides/build\n")
	fmt.Fprintf(&b, "FROM python:%s-slim AS runtime\n", version)
	b.WriteString("WORKDIR /app\n")
	// Unbuffered output, or a crash loses the traceback that explains it, and
	// no .pyc files, which only grow the image.
	b.WriteString("ENV PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1 PIP_DISABLE_PIP_VERSION_CHECK=1\n")
	early := fs.Has(at(dir, "pyproject.toml")) || fs.Has(at(dir, "setup.py"))
	install := chosen.install
	if early {
		b.WriteString("COPY . .\n")
		if dir != "" && dir != "." && dir == path.Dir(chosenPath) {
			install = "cd " + quote(dir) + " && " + install
		}
	} else {
		b.WriteString("COPY " + chosenPath + " ./\n")
	}
	fmt.Fprintf(&b, "RUN %s\n", install)
	if !early {
		b.WriteString("COPY . .\n")
	}
	if port > 0 {
		fmt.Fprintf(&b, "ENV PORT=%d\nEXPOSE %d\n", port, port)
	}
	b.WriteString("RUN useradd --create-home --uid 10001 app && chown -R app /app\nUSER app\n")
	fmt.Fprintf(&b, "CMD %s\n", shellForm(start))

	return &Buildpack{
		Name:       "python",
		Dockerfile: b.String(),
		Why: fmt.Sprintf("%s puts this on Python %s, installed with %s.",
			chosen.why, version, strings.Fields(chosen.install)[0]),
		Port: port,
	}, true
}

var pyVersionRe = regexp.MustCompile(`(\d+)\.(\d+)`)

func pythonVersion(fs fileSet, dir string) string {
	for _, p := range []string{at(dir, ".python-version"), ".python-version"} {
		if raw, ok := fs.Read(p); ok {
			if m := pyVersionRe.FindStringSubmatch(string(raw)); m != nil {
				return m[1] + "." + m[2]
			}
		}
	}
	if raw, ok := fs.Read(at(dir, "pyproject.toml")); ok {
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.Contains(line, "requires-python") || strings.Contains(line, "python =") {
				if m := pyVersionRe.FindStringSubmatch(line); m != nil {
					return m[1] + "." + m[2]
				}
			}
		}
	}
	return "3.12"
}

// ---------------------------------------------------------------- Go

var goDirectiveRe = regexp.MustCompile(`(?m)^go\s+(\d+\.\d+)`)

// goLocalReplaceRe finds a replace directive that points at a folder. Its
// target has to be there before the modules can be downloaded.
var goLocalReplaceRe = regexp.MustCompile(`(?m)=>\s*\.\.?/`)

// goProgramRe finds the name in a command that starts a program from the working
// directory, such as "./server --verbose".
var goProgramRe = regexp.MustCompile(`^\./([A-Za-z0-9_][A-Za-z0-9_.-]*)(?:\s|$)`)

// goRunScript stands in for the go command in an image without a toolchain. It
// drops "run", the flags of go run and the package.
const goRunScript = `'#!/bin/sh' 'shift' 'while [ "${1#-}" != "$1" ]; do shift; done' 'shift' 'exec /app "$@"'`

// goModuleOf returns the folder of the go.mod that governs dir, which is the
// nearest one at or above it. That is the rule the go command follows.
func goModuleOf(fs fileSet, dir string) (string, []byte, bool) {
	for at := path.Clean("./" + dir); ; at = path.Dir(at) {
		if raw, ok := fs.Read(path.Join(at, "go.mod")); ok {
			return at, raw, true
		}
		if at == "." || at == ".." || strings.HasPrefix(at, "../") {
			return "", nil, false
		}
	}
}

func goBuildpack(fs fileSet, dir, command string, port int) (*Buildpack, bool) {
	mod, raw, ok := goModuleOf(fs, dir)
	if !ok {
		return nil, false
	}
	modPath := path.Join(mod, "go.mod")
	version := "1.23"
	if m := goDirectiveRe.FindSubmatch(raw); m != nil {
		version = string(m[1])
	}
	// The package is named from its module, because the go command runs there.
	pkg := "."
	if in := path.Clean("./" + dir); in != mod {
		pkg = "./" + strings.TrimPrefix(in, mod+"/")
	}

	var b strings.Builder
	b.WriteString("# Generated by Antifailure. https://antifailure.dev/docs/guides/build\n")
	fmt.Fprintf(&b, "FROM golang:%s AS build\n", version)
	b.WriteString("WORKDIR /src\n")
	// The module cache is its own layer, so editing a source file does not
	// re-download the dependency graph.
	if mod != "." {
		fmt.Fprintf(&b, "WORKDIR /src/%s\n", mod)
	}
	if goLocalReplaceRe.Match(raw) {
		b.WriteString("COPY . /src\n")
		b.WriteString("RUN go mod download\n")
	} else {
		fmt.Fprintf(&b, "COPY %s %s ./\n", modPath, path.Join(mod, "go.su[m]"))
		b.WriteString("RUN go mod download\n")
		b.WriteString("COPY . /src\n")
	}
	// Static, so the runtime stage can be a distroless base with no libc.
	fmt.Fprintf(&b, "RUN CGO_ENABLED=0 go build -trimpath -o /out/app %s\n", pkg)
	if strings.HasPrefix(command, "go run ") {
		// The program is already built, so "go run ./x arg" starts it with arg.
		fmt.Fprintf(&b, "RUN printf '%%s\\n' %s > /out/go && chmod 755 /out/go\n", goRunScript)
	}
	b.WriteString("\n")
	b.WriteString("FROM gcr.io/distroless/static-debian12:nonroot AS runtime\n")
	b.WriteString("COPY --from=build /out/app /app\n")
	if command != "" {
		// The runtime starts a command through /bin/sh, which this base does
		// not have. The program is also put under the name the command uses.
		b.WriteString("COPY --from=gcr.io/distroless/static-debian12:debug /busybox/busybox /bin/sh\n")
		b.WriteString("WORKDIR /srv\n")
		if m := goProgramRe.FindStringSubmatch(command); m != nil {
			fmt.Fprintf(&b, "COPY --from=build /out/app /srv/%s\n", m[1])
		}
		if strings.HasPrefix(command, "go run ") {
			b.WriteString("COPY --from=build /out/go /bin/go\n")
		}
	}
	if port > 0 {
		fmt.Fprintf(&b, "ENV PORT=%d\nEXPOSE %d\n", port, port)
	}
	b.WriteString("USER nonroot\n")
	b.WriteString(`ENTRYPOINT ["/app"]` + "\n")

	return &Buildpack{
		Name:       "go",
		Dockerfile: b.String(),
		Why: fmt.Sprintf(
			"%s puts this on Go %s. The binary is built static so the image carries no toolchain and no libc.",
			modPath, version),
		Port: port,
	}, true
}

// ---------------------------------------------------------------- Ruby

var rubyVersionRe = regexp.MustCompile(`(\d+\.\d+\.\d+)`)

func rubyBuildpack(fs fileSet, dir, command string, port int) (*Buildpack, bool) {
	gemfile := at(dir, "Gemfile")
	if !fs.Has(gemfile) {
		if !fs.Has("Gemfile") {
			return nil, false
		}
		gemfile = "Gemfile"
	}
	version := "3.3"
	for _, p := range []string{at(dir, ".ruby-version"), ".ruby-version"} {
		if raw, ok := fs.Read(p); ok {
			if m := rubyVersionRe.FindStringSubmatch(string(raw)); m != nil {
				version = m[1]
				break
			}
		}
	}
	start := command
	if start == "" {
		start = "bundle exec rackup --host 0.0.0.0"
	}

	var b strings.Builder
	b.WriteString("# Generated by Antifailure. https://antifailure.dev/docs/guides/build\n")
	fmt.Fprintf(&b, "FROM ruby:%s-slim AS runtime\n", version)
	b.WriteString("WORKDIR /app\n")
	b.WriteString("RUN apt-get update && apt-get install -y --no-install-recommends " +
		"build-essential libpq-dev git && rm -rf /var/lib/apt/lists/*\n")
	b.WriteString("ENV BUNDLE_DEPLOYMENT=1 BUNDLE_WITHOUT=development:test\n")
	b.WriteString("COPY " + gemfile + " Gemfile.loc[k] ./\n")
	b.WriteString("RUN bundle install\n")
	b.WriteString("COPY . .\n")
	if port > 0 {
		fmt.Fprintf(&b, "ENV PORT=%d\nEXPOSE %d\n", port, port)
	}
	b.WriteString("RUN useradd --create-home --uid 10001 app && chown -R app /app\nUSER app\n")
	fmt.Fprintf(&b, "CMD %s\n", shellForm(start))

	return &Buildpack{
		Name:       "ruby",
		Dockerfile: b.String(),
		Why:        fmt.Sprintf("%s puts this on Ruby %s, installed with bundler in deployment mode.", gemfile, version),
		Port:       port,
	}, true
}

// ---------------------------------------------------------------- shared

// shellForm renders a command for CMD.
//
// The exec form is used when the command has no shell syntax in it, because a
// shell in front of the process means the process is not PID 1 and does not
// receive the signal that stops the container. A command that genuinely needs
// a shell gets one, and the tradeoff is noted rather than hidden.
func shellForm(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if strings.ContainsAny(cmd, "&|;<>$`(){}*?~") {
		return fmt.Sprintf(`["/bin/sh", "-c", %s]`, quote(cmd))
	}
	parts := strings.Fields(cmd)
	quoted := make([]string, 0, len(parts))
	for _, p := range parts {
		quoted = append(quoted, quote(p))
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// quote renders a JSON string without HTML escaping.
//
// json.Marshal turns & < and > into \u0026 and friends, which is correct JSON
// and terrible Dockerfile: "npm run migrate \u0026\u0026 npm start" is what a
// human reads when they open the generated file to find out what it does.
func quote(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		// Unreachable for a string, which always encodes. Kept so that a
		// change to the argument type cannot silently produce a Dockerfile
		// with an unquoted command in it.
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return strings.TrimRight(b.String(), "\n")
}

// BuildpackNames lists every buildpack, for documentation and for af doctor.
func BuildpackNames() []string {
	names := []string{"go", "node", "php", "python", "ruby"}
	sort.Strings(names)
	return names
}

// ---------------------------------------------------------------- Build env

var buildEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// DeclareBuildEnv returns a generated Dockerfile in which each name is a build
// argument exported to the build script, and whether this buildpack has a
// build script such a variable could reach.
//
// A JavaScript framework compiles the variables a browser may read into the
// bundle while the image is built: NEXT_PUBLIC_ under Next.js, VITE_ under
// Vite, and so on. A generated Dockerfile used to declare none, so the build
// ran with whatever a dotenv file in the repository said and nothing the
// environment knew, and a page built that way talks to the project the file
// names, which is production's. Passing a build argument alone changes
// nothing: the builder discards an argument no ARG declares, which is how the
// first attempt at this passed the values and shipped the same bundle.
//
// Each name gets an ARG and an ENV in the runtime stage, which in every Node
// shape this file generates is the stage that copies the source and runs the
// build script, and both lines sit before either. ENV rather than ARG alone,
// because a framework reads its process environment and an ARG is only in a
// RUN's environment under some builders. The names are sorted and the caller
// passes only the ones this service reads, so two environments whose services
// read none of them still share one image.
//
// False for every other buildpack. A Python, Go or Ruby image has no browser
// bundle, and its process reads the variable when it starts, from the
// container.
func DeclareBuildEnv(bp *Buildpack, names []string) (string, bool) {
	if bp == nil || bp.Name != "node" {
		return "", false
	}
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	var decl strings.Builder
	for _, name := range sorted {
		// A name is written into a Dockerfile, so it is held to what a
		// variable name can be. Anything else would be an instruction.
		if !buildEnvName.MatchString(name) {
			continue
		}
		fmt.Fprintf(&decl, "ARG %s\nENV %s=$%s\n", name, name, name)
	}
	if decl.Len() == 0 {
		return bp.Dockerfile, true
	}

	lines := strings.SplitAfter(bp.Dockerfile, "\n")
	var out strings.Builder
	placed := false
	for _, line := range lines {
		out.WriteString(line)
		fields := strings.Fields(line)
		if len(fields) == 4 && fields[0] == "FROM" && strings.EqualFold(fields[2], "AS") && fields[3] == "runtime" {
			out.WriteString(decl.String())
			placed = true
		}
	}
	if !placed {
		// A generated Node build with no runtime stage would be a change to
		// this file that forgot this function. Saying no is what makes the
		// caller's test fail rather than the bundle quietly keep production's
		// address.
		return "", false
	}
	return out.String(), true
}

// The checkout supplies its PHP dependencies. A missing vendor directory
// needs a Composer build and is not a ready to serve site.
func phpBuildpack(fs fileSet, dir, command string, port int) (*Buildpack, bool) {
	if command != "" && command != "apache2-foreground" {
		return nil, false
	}
	if dir != "" && dir != "." || !fs.Has("index.php") || !fs.Has("composer.json") || !fs.Has("vendor/autoload.php") {
		return nil, false
	}
	return &Buildpack{Name: "php", Port: 80, Why: "The checkout has a PHP entry point and its Composer dependencies.", Dockerfile: "FROM php:8.3-apache\nCOPY --chown=www-data:www-data . /var/www/html/\n"}, true
}
