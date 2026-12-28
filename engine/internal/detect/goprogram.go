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
func GoProgramDockerfile(root string, svc schema.Service, ignore *build.Ignore) string {
	if svc.Kind != schema.ServiceWeb || normalizeDir(svc.Path) != "" || svc.Command != "" || len(svc.Args) > 0 {
		return ""
	}
	if b := svc.Build; b != nil && (b.Target != "" || normalizeDir(b.Context) != "" || b.Dockerfile != "" && path.Clean(b.Dockerfile) != "Dockerfile") {
		return ""
	}
	for _, name := range []string{"main.go", "go.mod", "Dockerfile"} {
		if info, err := os.Lstat(filepath.Join(root, name)); err != nil || !info.Mode().IsRegular() {
			return ""
		}
	}
	checkout, err := os.OpenRoot(root)
	if err != nil {
		return ""
	}
	defer func() { _ = checkout.Close() }()
	r, err := NewRepo(checkout.FS(), root)
	if err != nil {
		return ""
	}
	df, _ := (draftFiles{r, ignore}).goProgram()
	return df
}

var goVersion = regexp.MustCompile(`^1\.\d+(?:\.\d+)?$`)
var assetOutput = regexp.MustCompile(`^([A-Za-z0-9_][\w.-]*)/(dist|build)(?:/.*)?$`)

// Require one root command and a literal COPY of the module's program
// to the absolute path the image starts. A second recipe stays a question.
func (files draftFiles) goProgram() (dockerfile, frontend string) {
	r := files.repo
	if r == nil || r.Truncated() || !files.Has("main.go") || !files.Has("go.mod") || !files.Has("Dockerfile") {
		return "", ""
	}
	body, ok := r.ReadString("Dockerfile")
	if !ok || strings.Contains(body, "<<") {
		return "", ""
	}
	df := parseDockerfile(body)
	output := missingOutput(r, df, body)
	if output == "" || df.finalStage != "" {
		return "", ""
	}
	raw, _ := files.Read("go.mod")
	mod, err := modfile.ParseLax("go.mod", raw, nil)
	if err != nil || mod.Module == nil || mod.Go == nil || !goVersion.MatchString(mod.Go.Version) || goModuleName(mod.Module.Mod.Path) != output {
		return "", ""
	}
	for _, file := range applicationDockerfiles(r) {
		if dirOf(file) == "" && file != "Dockerfile" {
			return "", ""
		}
	}
	start := strings.Fields(df.entry + " " + df.cmd)
	if len(start) == 0 || start[0] != "/"+output {
		return "", ""
	}
	lines := strings.Split(body, "\n")
	from, copyAt := programLines(r, lines, output)
	if from < 0 || copyAt < 0 {
		return "", ""
	}
	g := newGoSource(r)
	if !slices.Equal(g.mains(""), []string{""}) {
		return "", ""
	}
	assets, ok := g.embeddedOutput(files)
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
	fmt.Fprintf(&stages, "FROM golang:%s AS af-go\nWORKDIR /src\nCOPY . .\n", mod.Go.Version)
	if assets != "" {
		fmt.Fprintf(&stages, "COPY --from=runtime /app/%s /src/%s\n", assets, assets)
	}
	fmt.Fprintf(&stages, "RUN CGO_ENABLED=0 go build -trimpath -o /out/%s .\n", output)
	lines[from] = stages.String() + lines[from]
	lines[copyAt] = "COPY --from=af-go /out/" + output + " " + start[0]
	return strings.Join(lines, "\n"), frontend
}

// Keep the original recipe byte for byte outside the one COPY.
// A second stage could use numeric references that a new stage would shift.
func programLines(r *Repo, lines []string, output string) (int, int) {
	from, copyAt := -1, -1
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
		// A continued RUN is left intact. Never rewrite one part
		// of a COPY that spans several physical lines.
		if continued && (dockerStageRe.MatchString(line) || dockerCopyRe.MatchString(line)) {
			return -1, -1
		}
		if m := dockerStageRe.FindStringSubmatch(line); m != nil {
			if from >= 0 || m[1] == "runtime" || m[1] == "deps" || m[1] == "af-go" {
				return -1, -1
			}
			from = i
			continue
		}
		if from < 0 {
			return -1, -1
		}
		if m := dockerCopyRe.FindStringSubmatch(line); m != nil {
			words := strings.Fields(m[2])
			if len(words) != 2 || strings.HasPrefix(words[0], "--") {
				return -1, -1
			}
			src := strings.TrimPrefix(words[0], "./")
			if src == output && words[1] == "/"+output && strings.EqualFold(m[1], "COPY") && copyAt < 0 {
				copyAt = i
			} else if !r.rootEntries[strings.Split(src, "/")[0]] {
				return -1, -1
			}
		}
	}
	return from, copyAt
}

// Follow imports from main. An embed in a test or unrelated package
// must not cause an npm script to run.
func (g *goSource) embeddedOutput(files draftFiles) (string, bool) {
	var output string
	main := false
	seen := map[string]bool{}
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
