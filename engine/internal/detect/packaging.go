package detect

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// A release workflow may name a Dockerfile that the directory walk does
// not recognize. Only use a local file with the checkout as its context.
func (own ownImage) publishedBuild(r *Repo, name, kind, p, image, detail string) []Finding {
	file := own.dockerfile
	// A nested Compose example of the published image sits below the
	// packaging directory. Do not let unrelated editor images obscure it.
	if file == "" && strings.EqualFold(strings.Split(p, "/")[0], "docker") {
		candidate := path.Join(strings.Split(p, "/")[0], "Dockerfile")
		if r.Exists(candidate) && !r.Exists("Dockerfile") {
			file = candidate
			own.dockerfile = file
		}
	}
	if own.target == "" && rootProgramImage(r, file) {
		own.dockerfile = ""
		return own.findings(name, "web", p, image, detail)
	}
	helper := helperFolder.MatchString(file)
	if file == "" || (!helper && !strings.EqualFold(dirOf(file), "docker") && own.target == "") {
		return own.findings(name, kind, p, image, detail)
	}
	body, ok := r.ReadString(file)
	if !ok {
		return own.findings(name, kind, p, image, detail)
	}
	df := dockerStage(body, own.target)
	if len(df.ports) > 0 && kind == "worker" {
		kind = "web"
	}
	if !helper && own.target == "" && slices.Contains(dockerfileNames, path.Base(file)) {
		// The Docker analyzer already supplied the build. Use its port to
		// distinguish an unpublished HTTP server from a background worker.
		return own.findings(name, kind, p, image, detail)
	}
	if !own.rootContext || !own.sure || !showable(file) || own.target != "" && !slices.Contains(df.stages, own.target) {
		return own.findings(name, kind, p, image, detail)
	}
	own.dockerfile = ""
	own.why += fmt.Sprintf(" It builds %s from the repository root.", file)
	if own.target != "" {
		own.why += fmt.Sprintf(" It selects stage %s.", own.target)
	}
	out := own.findings(name, kind, p, image, detail)
	out = append(out, df.portFindings(name, file)...)
	return append(out, Finding{Kind: KindBuild, Subject: name, Value: "dockerfile", Evidence: file, Confidence: High, Extra: map[string]string{"dockerfile": file, "target": own.target, "published_target": own.target}})
}

var versionFile = regexp.MustCompile(`^v?[0-9]{1,4}(?:\.[0-9]{1,4}){1,3}$`)

// Read a numeric toolchain version only when Make passes it to this
// Dockerfile. No recipe or shell expansion is executed.
func goBuildVersion(r *Repo, file, body string) string {
	if !strings.Contains(body, "ARG GO_VERSION") || !r.Exists("Makefile") || !r.Exists("GO_VERSION") {
		return ""
	}
	makefile, _ := r.ReadString("Makefile")
	for _, line := range logicalLines(makefile) {
		if strings.Contains(line, "docker build") && strings.Contains(line, "--build-arg GO_VERSION=$(shell cat GO_VERSION)") && strings.HasSuffix(strings.TrimSpace(line), "-f "+file+" .") {
			version, _ := r.ReadString("GO_VERSION")
			if value := strings.TrimSpace(version); versionFile.MatchString(value) {
				return value
			}
		}
	}
	return ""
}

var (
	packageDir   = regexp.MustCompile(`(?i)(^|/)(packaging|contrib|build/package|deb|debian|rpm|rpmbuild)/`)
	packageFile  = regexp.MustCompile(`(?i)(^|[.-])(deb|debian|rpm|rpmbuild|dpkg|package)([.-]|$)`)
	packageTool  = regexp.MustCompile(`(?i)\b(dpkg-deb|dpkg-buildpackage|rpmbuild)\b`)
	releaseImage = regexp.MustCompile(`(?i)(^|/)(Dockerfile[.-](container|docker|server|runtime)|(container|docker|server|runtime)\.Dockerfile)$`)
	serverWord   = regexp.MustCompile(`(?i)(^|[ /])(serve|server|httpd|nginx|gunicorn|uvicorn)( |$)`)
)

type imageIndex struct {
	files, skipped []string
}

// The publisher and the directory walk must agree about which images can
// run the app. A package recipe may itself have a CMD that builds a package.
func imageFiles(r *Repo) (files, skipped []string) {
	if r.images != nil {
		return r.images.files, r.images.skipped
	}
	var servers, possible []string
	rootGo := r.Exists("go.mod") && r.Exists("main.go")
	var program string
	if rootGo {
		mod, _ := r.ReadString("go.mod")
		program = goModuleName(goModulePath(mod))
	}
	for _, file := range r.Files() {
		if !isDockerfile(path.Base(file)) || isExamplePath(file) || helperFolder.MatchString(file) {
			continue
		}
		body, ok := r.ReadString(file)
		if !ok {
			continue
		}
		df := parseDockerfile(body)
		start := strings.TrimSpace(df.entry + " " + df.cmd)
		words := strings.Fields(start)
		startsProgram := program != "" && len(words) > 0 && path.Base(words[0]) == program
		server := df.webCandidate() && df.hasStart && (len(df.ports) > 0 || df.healthPort > 0 ||
			portFromCommand(start) > 0 || serverWord.MatchString(start) || startsProgram)
		packaged := packageDir.MatchString(file)
		container := strings.EqualFold(path.Base(dirOf(file)), "docker") || strings.EqualFold(path.Base(dirOf(file)), "container")
		if packageFile.MatchString(path.Base(file)) || packageTool.MatchString(start) ||
			makesPackage(body, df) || packaged && !server && !container && !releaseImage.MatchString(file) {
			skipped = append(skipped, file)
			continue
		}
		if slices.Contains(dockerfileNames, path.Base(file)) || releaseImage.MatchString(file) {
			possible = append(possible, file)
			if server {
				servers = append(servers, file)
			}
		}
		files = append(files, file)
	}
	// A single root program can have several recipes. Keep independent
	// services with their own sources, even if only one publishes a port.
	if len(servers) == 1 && len(possible) > 1 && (rootGo || len(skipped) > 0) {
		files = slices.DeleteFunc(files, func(file string) bool {
			dir := dirOf(file)
			if file == servers[0] || !slices.Contains(possible, file) || independentImage(r, dir) {
				return false
			}
			skipped = append(skipped, file)
			return true
		})
	}
	r.images = &imageIndex{files: files, skipped: skipped}
	return files, skipped
}

func independentImage(r *Repo, dir string) bool {
	if dir == "" {
		return false
	}
	for _, name := range []string{"go.mod", "main.go", "package.json", "pyproject.toml", "requirements.txt", "Gemfile", "Cargo.toml"} {
		if r.Exists(path.Join(dir, name)) {
			return true
		}
	}
	return false
}

// A build step in an earlier stage says nothing about the runtime image.
func makesPackage(body string, df dockerfileInfo) bool {
	if df.hasStart || len(df.ports) > 0 || df.healthPort > 0 {
		return false
	}
	made, exposed := false, false
	for _, line := range logicalLines(body) {
		switch {
		case dockerStageRe.MatchString(line):
			made, exposed = false, false
		case dockerExposeRe.MatchString(line):
			exposed = true
		case dockerRunRe.MatchString(line):
			made = packageTool.MatchString(line)
		}
	}
	return made && !exposed
}

// A container recipe beside the package recipes builds the root program.
func rootProgramImage(r *Repo, file string) bool {
	files, skipped := imageFiles(r)
	if file == "" || !r.Exists("go.mod") || !r.Exists("main.go") || !slices.Contains(files, file) {
		return false
	}
	dir := dirOf(file)
	return dir != "" && !independentImage(r, dir) &&
		(packageDir.MatchString(file) || strings.EqualFold(dir, "docker") || strings.EqualFold(dir, "container") ||
			len(files) == 1 && len(skipped) > 0)
}
