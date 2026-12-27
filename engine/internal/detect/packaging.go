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
