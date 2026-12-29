package detect

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// GoProgramDockerfile repeats init's decision on the tree being built.
// A previous release or an edited checkout may already have the binary.
func GoProgramDockerfile(root string, svc schema.Service, ignore *build.Ignore) (string, *build.Ignore) {
	if svc.Kind != schema.ServiceWeb || normalizeDir(svc.Path) != "" || svc.Command != "" || len(svc.Args) > 0 {
		return "", ignore
	}
	if b := svc.Build; b != nil && (b.Target != "" || normalizeDir(b.Context) != "" || b.Dockerfile != "" && path.Clean(b.Dockerfile) != "Dockerfile") {
		return "", ignore
	}
	for _, name := range []string{"main.go", "go.mod", "Dockerfile"} {
		if info, err := os.Lstat(filepath.Join(root, name)); err != nil || !info.Mode().IsRegular() {
			return "", ignore
		}
	}
	checkout, err := os.OpenRoot(root)
	if err != nil {
		return "", ignore
	}
	defer func() { _ = checkout.Close() }()
	r, err := NewRepo(checkout.FS(), root)
	if err != nil {
		return "", ignore
	}
	df, _, inputs := (draftFiles{r, ignore}).goProgram()
	return df, inputs
}

var goVersion = regexp.MustCompile(`^1\.\d+(?:\.\d+)?$`)
var assetOutput = regexp.MustCompile(`^([A-Za-z0-9_][\w.-]*)/(dist|build)(?:/.*)?$`)

// Some release contexts contain only a prebuilt binary and runtime files.
// Only expand a leading blanket exclusion with an explicit exception for
// this module's binary. Any narrower exclusion keeps the original context.
func (files draftFiles) packagesGoBinary() bool {
	if files.ignore == nil || files.repo == nil {
		return false
	}
	rules := files.ignore.Patterns()
	if len(rules) < 2 || rules[0] != "*" {
		return false
	}
	for _, rule := range rules[1:] {
		if !strings.HasPrefix(rule, "!") {
			return false
		}
	}
	module, ok := files.repo.ReadString("go.mod")
	return ok && slices.Contains(rules[1:], "!"+goModuleName(goModulePath(module)))
}

func (files draftFiles) goProgram() (string, string, *build.Ignore) {
	source := files
	if files.packagesGoBinary() {
		source.ignore = nil
	}
	packages := map[string]bool{}
	df, front := source.goStages(packages)
	if df == "" || source.ignore == files.ignore {
		return df, front, files.ignore
	}
	return df, front, files.ignore.WithReleaseInputs(files.releaseInputs(packages, front))
}

// Include the package manager inputs and web sources, never the whole
// frontend directory. It may also contain credentials and local settings.
var frontendSource = regexp.MustCompile(
	`^(?:package(?:-lock)?\.json|pnpm-lock\.yaml|yarn\.lock|index\.html|env\.d\.ts|` +
		`tsconfig(?:\.[\w-]+)?\.json|[\w-]+\.config\.[cm]?[jt]s|` +
		`(?:src|public)/.+\.(?:[cm]?[jt]sx?|vue|svelte|css|scss|less|html|json|xml|svg|png|jpe?g|gif|ico|webp|woff2?|ttf))$`)

func (files draftFiles) releaseInputs(packages map[string]bool, frontend string) []string {
	inputs := []string{"go.mod", "go.sum"}
	for _, p := range files.repo.Files() {
		if strings.HasPrefix(p, ".") || strings.Contains(p, "/.") {
			continue
		}
		if packages[dirOf(p)] && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			inputs = append(inputs, p)
		} else if rel, ok := strings.CutPrefix(p, frontend+"/"); ok && frontendSource.MatchString(rel) {
			inputs = append(inputs, p)
		}
	}
	return inputs
}

// Require one root command and a literal COPY of the module's program
// to the path the image starts, directly or through a copied script.
func (files draftFiles) goStages(packages map[string]bool) (dockerfile, frontend string) {
	r := files.repo
	if r == nil || r.Truncated() || !files.Has("main.go") || !files.Has("go.mod") || !files.Has("Dockerfile") {
		return "", ""
	}
	body, ok := r.ReadString("Dockerfile")
	if !ok || strings.Contains(body, "<<") {
		return "", ""
	}
	df := parseDockerfile(body)
	raw, _ := files.Read("go.mod")
	mod, err := modfile.ParseLax("go.mod", raw, nil)
	if err != nil || mod.Module == nil || mod.Go == nil || !goVersion.MatchString(mod.Go.Version) || df.finalStage != "" {
		return "", ""
	}
	output := goModuleName(mod.Module.Mod.Path)
	if !outputName.MatchString(output) || !showable(output) || r.rootEntries[output] {
		return "", ""
	}
	// A variant for a different runtime is not a competing source build.
	for _, file := range applicationDockerfiles(r) {
		if dirOf(file) != "" || file == "Dockerfile" {
			continue
		}
		other, _ := r.ReadString(file)
		alt := parseDockerfile(other)
		if alt.entry == df.entry && alt.cmd == df.cmd && slices.Equal(alt.ports, df.ports) &&
			(copiesBuiltOutput(other, output) || missingOutput(r, alt, other) == output) {
			return "", ""
		}
	}
	lines := strings.Split(body, "\n")
	from, copyAt := programLines(r, lines, output)
	if from < 0 || copyAt < 0 || !startsProgram(files, df, lines[from:], lines[copyAt]) {
		return "", ""
	}
	g := newGoSource(r)
	if !slices.Equal(g.mains(""), []string{""}) {
		return "", ""
	}
	assets, ok := g.embeddedOutput(files, packages)
	if !ok {
		return "", ""
	}
	var stages strings.Builder
	if assets != "" {
		frontend = path.Dir(assets)
		stage, ok := build.NodeAssetStage(files, frontend)
		if !ok {
			return "", ""
		}
		stages.WriteString(stage)
	}
	// The version is the project's own, so no digest can be written here. The
	// generated Go build does the same.
	fmt.Fprintf(&stages, "FROM golang:%s AS af-go\n", mod.Go.Version)
	stages.WriteString("WORKDIR /src\nCOPY . .\n")
	if assets != "" {
		fmt.Fprintf(&stages, "COPY --from=runtime /app/%s /src/%s\n", assets, assets)
	}
	fmt.Fprintf(&stages, "RUN CGO_ENABLED=0 go build -trimpath -o /out/%s .\n", output)
	lines[from] = stages.String() + lines[from]
	args := strings.Fields(dockerCopyRe.FindStringSubmatch(lines[copyAt])[2])
	args[len(args)-2] = "/out/" + output
	lines[copyAt] = "COPY --from=af-go " + strings.Join(args, " ")
	return strings.Join(lines, "\n"), frontend
}

// Insert immediately before the final FROM so earlier stages keep their
// numeric indices. Do not shadow an existing stage or an external image.
func programLines(r *Repo, lines []string, output string) (int, int) {
	from, copyAt := -1, -1
	reserved := func(name string) bool {
		switch strings.ToLower(name) {
		case "runtime", "deps", "af-go":
			return true
		}
		return false
	}
	continued := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		skip := continued
		continued = strings.HasSuffix(trimmed, "\\")
		if skip {
			continue
		}
		if m := dockerStageRe.FindStringSubmatch(line); m != nil {
			if continued || reserved(m[1]) || reserved(m[2]) {
				return -1, -1
			}
			from, copyAt = i, -1
			continue
		}
		if from < 0 {
			return -1, -1
		}
		m := dockerCopyRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if continued {
			return -1, -1
		}
		if stage, _ := copyFrom(m[2]); stage != "" {
			if reserved(stage) {
				return -1, -1
			}
			continue
		}
		words := strings.Fields(m[2])
		for len(words) > 0 && (strings.HasPrefix(words[0], "--chown=") || strings.HasPrefix(words[0], "--chmod=")) {
			words = words[1:]
		}
		if len(words) != 2 {
			return -1, -1
		}
		src := strings.TrimPrefix(words[0], "./")
		if src == output && path.IsAbs(words[1]) && path.Base(words[1]) == output && strings.EqualFold(m[1], "COPY") && copyAt < 0 {
			copyAt = i
		} else if !r.rootEntries[strings.Split(src, "/")[0]] {
			return -1, -1
		}
	}
	return from, copyAt
}

// Follow a literal init wrapper to a script copied from the checkout.
// A matching file name in another folder is not evidence.
func startsProgram(files draftFiles, df dockerfileInfo, lines []string, copyLine string) bool {
	words := strings.Fields(copyLine)
	binary := words[len(words)-1]
	start := strings.Fields(df.entry + " " + df.cmd)
	if len(start) == 0 {
		return false
	}
	if start[0] == binary {
		return true
	}
	if len(start) >= 3 && start[1] == "--" {
		start = start[2:]
	}
	if len(start) >= 2 && (path.Base(start[0]) == "sh" || path.Base(start[0]) == "bash") {
		start = start[1:]
	}
	script := start[0]
	if !path.IsAbs(script) || path.Clean(script) != script {
		return false
	}
	var source string
	for _, line := range logicalLines(strings.Join(lines, "\n")) {
		m := dockerCopyRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		src := copySourcesOf(m[2])
		if len(src) != 1 {
			continue
		}
		args := strings.Fields(m[2])
		dest := args[len(args)-1]
		candidate := path.Clean(src[0])
		if rel, ok := strings.CutPrefix(script, strings.TrimRight(dest, "/")+"/"); ok {
			candidate = path.Join(candidate, rel)
		} else if dest != script {
			continue
		}
		if !files.Has(candidate) {
			continue
		}
		if source != "" {
			return false
		}
		source = candidate
	}
	body, ok := files.Read(source)
	if !ok {
		return false
	}
	found := false
	for _, line := range strings.Split(string(body), "\n") {
		argv := strings.Fields(line)
		if len(argv) < 2 || argv[0] != "exec" {
			continue
		}
		if argv[1] != binary && (argv[1] != path.Base(binary) || !slices.Contains([]string{"/usr/local/bin", "/usr/bin", "/bin"}, path.Dir(binary))) {
			return false
		}
		found = true
	}
	return found
}

// Follow imports from main. An embed in a test or unrelated package
// must not cause an npm script to run.
func (g *goSource) embeddedOutput(files draftFiles, seen map[string]bool) (string, bool) {
	var output string
	main := false
	for queue := []string{""}; len(queue) > 0; queue = queue[1:] {
		dir := queue[0]
		if seen[dir] {
			continue
		}
		seen[dir] = true
		for _, p := range g.files[dir] {
			if !files.Has(p) {
				continue
			}
			body, ok := files.repo.ReadString(p)
			if !ok {
				return "", false
			}
			if goNotCompiled(body) || p != "main.go" && !strings.Contains(body, "//go:embed") {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), p, body, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				return "", false
			}
			if p == "main.go" && file.Name.Name == "main" {
				for _, decl := range file.Decls {
					if f, ok := decl.(*ast.FuncDecl); ok && f.Recv == nil && f.Name.Name == "main" {
						main = true
					}
				}
			}
			next, ok := embeddedAssets(file, dir)
			if !ok || next != "" && output != "" && output != next {
				return "", false
			}
			if next != "" {
				output = next
			}
		}
		for _, imp := range g.read(dir).imports {
			if pkg, ok := g.dirOfImport(imp); ok {
				queue = append(queue, pkg)
			}
		}
	}
	return output, main
}

func embeddedAssets(file *ast.File, dir string) (string, bool) {
	var output string
	for _, group := range file.Comments {
		for _, comment := range group.List {
			fields := strings.Fields(comment.Text)
			if len(fields) < 2 || fields[0] != "//go:embed" {
				continue
			}
			for _, pattern := range fields[1:] {
				name := strings.TrimPrefix(strings.Trim(pattern, "\"`"), "all:")
				if strings.Contains(name, "..") {
					return "", false
				}
				m := assetOutput.FindStringSubmatch(path.Join(dir, name))
				if m == nil {
					continue
				}
				next := path.Join(m[1], m[2])
				if output != "" && output != next {
					return "", false
				}
				output = next
			}
		}
	}
	return output, true
}
