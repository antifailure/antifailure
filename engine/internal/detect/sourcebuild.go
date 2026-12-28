package detect

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

var outputName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)
var archiveOutput = regexp.MustCompile(`\btar\s+[^;&|]*\s+(dist|build)/?\s*$`)

// Only reconsider an inferred build. An explicit target or command owns it.
func (c *candidate) preferSource(files draftFiles) string {
	r, b := files.repo, c.build
	if r == nil || r.Truncated() || b == nil || b.Strategy != schema.BuildDockerfile ||
		c.kind != schema.ServiceWeb || c.publishedTarget != "" || c.compose != nil ||
		c.buildSource != b.Dockerfile || b.Context != "" || c.contextAmbiguous != "" {
		return ""
	}
	body, ok := r.ReadString(b.Dockerfile)
	if !ok {
		return ""
	}
	df := parseDockerfile(body)
	output := missingOutput(r, df, body)
	if output == "" || !showable(b.Dockerfile) {
		return ""
	}
	if dirOf(b.Dockerfile) == "" {
		if file, alt := sourceDockerfile(r, b.Dockerfile, df, output); file != "" {
			c.build = &schema.Build{Strategy: schema.BuildDockerfile, Dockerfile: file, Target: alt.finalStage}
			c.buildSource = file
			c.imageStart, c.nodeStart = alt.hasStart, !alt.hasStart && imageBase(alt.finalBase) == "node"
			c.ports = append(c.ports, alt.portFindings(c.name, file)...)
			return ""
		}
	}
	// A generated Node image builds the package before starting it. A root
	// Dockerfile would take precedence over the generated image in af up.
	if (output == "dist" || output == "build") && !r.rootEntries["Dockerfile"] &&
		c.cmdEvidence == "package.json" && c.published != "" && c.publishedPort &&
		c.command == startCommandPrefix(r)+" start" && files.Has("package.json") {
		var pkg packageJSON
		raw, _ := files.Read("package.json")
		if json.Unmarshal(raw, &pkg) == nil && pkg.Scripts["build"] != "" {
			if bp, ok := build.DetectBuildpack(files, "", c.command, 0); ok && bp.Name == "node" {
				c.dir, c.build = "", nil
				return ""
			}
		}
	}
	return fmt.Sprintf("Build %s at the repository root before running af up because %s needs it.", output, b.Dockerfile)
}

// A missing config file is not evidence of a build step. Look for a
// literal output folder or the program the image itself starts.
func missingOutput(r *Repo, df dockerfileInfo, body string) string {
	program := strings.Fields(strings.TrimSpace(df.entry + " " + df.cmd))
	var output string
	for _, line := range logicalLines(body) {
		if dockerStageRe.MatchString(line) {
			output = ""
		}
		if m := dockerCopyRe.FindStringSubmatch(line); m != nil {
			for _, raw := range copySourcesOf(m[2]) {
				name := strings.TrimPrefix(path.Clean(raw), "/")
				if !outputName.MatchString(name) || r.rootEntries[name] {
					continue
				}
				if name == "dist" || name == "build" || len(program) > 0 && path.Base(program[0]) == name && showable(name) {
					output = name
				}
			}
		}
		if !df.hasStart && len(df.ports) == 0 && df.healthPort == 0 && dockerRunRe.MatchString(line) {
			if m := archiveOutput.FindStringSubmatch(line); m != nil && !r.rootEntries[m[1]] && !dockerCompiles.MatchString(body) {
				output = m[1]
			}
		}
	}
	return output
}

// Match the same runtime and require a build that uses the checkout.
// Two matches leave the original choice alone.
func sourceDockerfile(r *Repo, original string, want dockerfileInfo, output string) (string, dockerfileInfo) {
	var file string
	var chosen dockerfileInfo
	if len(want.ports) == 0 {
		return "", chosen
	}
	for _, p := range applicationDockerfiles(r) {
		if p == original || dirOf(p) != "" || !outputName.MatchString(p) || !showable(p) {
			continue
		}
		body, ok := r.ReadString(p)
		if !ok {
			continue
		}
		df := parseDockerfile(body)
		if df.entry != want.entry || df.cmd != want.cmd || !slices.Equal(df.ports, want.ports) ||
			!copiesBuiltOutput(body, output) || missingOutput(r, df, body) != "" {
			continue
		}
		if takes, _ := TakesCheckout(body, "", nil); !takes {
			continue
		}
		if file != "" {
			return "", dockerfileInfo{}
		}
		file, chosen = p, df
	}
	return file, chosen
}

var dockerCompiles = regexp.MustCompile(`(?im)^\s*RUN\s+(?:go build|cargo build|make(?: build)?|(?:npm|pnpm|yarn|bun) (?:run )?build)(?:\s|$)`)

// The final stage must copy the missing output from the stage that built it.
func copiesBuiltOutput(body, output string) bool {
	compiled := map[string]bool{}
	var stage string
	var copied, takes bool
	for _, line := range logicalLines(body) {
		if m := dockerStageRe.FindStringSubmatch(line); m != nil {
			stage, copied, takes = strings.ToLower(m[2]), false, false
		}
		if stage != "" && takes && dockerCompiles.MatchString(line) {
			compiled[stage] = true
		}
		if m := dockerCopyRe.FindStringSubmatch(line); m != nil {
			from, local := copyFrom(m[2])
			takes = takes || local
			words := strings.Fields(m[2])
			if compiled[from] && len(words) >= 3 && path.Base(words[len(words)-2]) == output {
				copied = true
			}
		}
	}
	return copied
}
