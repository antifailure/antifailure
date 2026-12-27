package detect

import (
	"encoding/json"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// A package with only a start script needs a workspace declaration above it.
// A nested example with its own package.json is not enough.
func workspaceMember(r *Repo, dir string) bool {
	for root := dirOf(dir); ; root = dirOf(root) {
		rel := strings.TrimPrefix(dir, root+"/")
		var pkg packageJSON
		if b, ok := r.Read(joinDir(root, "package.json")); ok {
			_ = json.Unmarshal(b, &pkg)
		}
		patterns := parseWorkspacesField(pkg.Workspaces)
		if body, ok := r.ReadString(joinDir(root, "pnpm-workspace.yaml")); ok {
			patterns = append(patterns, parsePnpmWorkspace(body)...)
		}
		matched := false
		for _, pattern := range patterns {
			p := strings.TrimPrefix(strings.TrimPrefix(pattern, "!"), "./")
			ok, _ := path.Match(p, rel)
			if ok || strings.HasSuffix(p, "/**") && strings.HasPrefix(rel, strings.TrimSuffix(p, "**")) {
				if strings.HasPrefix(pattern, "!") {
					return false
				}
				matched = true
			}
		}
		if matched || root == "" {
			return matched
		}
	}
}

type scriptRun struct{ dir, line string }
type ciJobs [][]scriptRun

// Only read literal commands. A CI expression is not a command we can
// safely reproduce.
func readCI(r *Repo) ciJobs {
	var jobs ciJobs
	for _, file := range r.Files() {
		workflow := dirOf(file) == ".github/workflows" && isYAML(file)
		if !workflow {
			continue
		}
		b, _ := r.Read(file)
		type run struct {
			Dir string `yaml:"working-directory"`
		}
		type defaults struct{ Run run }
		var doc struct {
			Defaults defaults
			Jobs     map[string]struct {
				Defaults defaults
				Steps    []struct {
					Run string
					Dir string `yaml:"working-directory"`
				}
			}
		}
		if yaml.Unmarshal(b, &doc) != nil {
			continue
		}
		for _, id := range slices.Sorted(maps.Keys(doc.Jobs)) {
			job := doc.Jobs[id]
			var steps []scriptRun
			for _, step := range job.Steps {
				dir := orDefault(step.Dir, orDefault(job.Defaults.Run.Dir, doc.Defaults.Run.Dir))
				for _, line := range strings.Split(step.Run, "\n") {
					steps = append(steps, scriptRun{normalizeDir(dir), line})
				}
			}
			jobs = append(jobs, steps)
		}
	}
	return jobs
}

var scriptCall = regexp.MustCompile(`(?:^|&&|;)\s*(?:pnpm|npm|yarn|bun)\s+(?:run\s+)?([\w:.-]+)(?:\s|$)`)

func (jobs ciJobs) omission(dir, check string, scripts map[string]string) string {
	reason := ""
	for _, job := range jobs {
		seen := map[string]bool{}
		var before []string
		var calls func(string) bool
		calls = func(line string) bool {
			for _, m := range scriptCall.FindAllStringSubmatch(line, -1) {
				name := m[1]
				if name == check {
					return true
				}
				if !seen[name] && scripts[name] != "" {
					seen[name] = true
					if calls(scripts[name]) {
						return true
					}
					if name != "install" {
						before = append(before, name)
					}
				}
			}
			return false
		}
		for _, step := range job {
			if step.dir != dir {
				continue
			}
			if calls(step.line) {
				if len(before) == 0 {
					return ""
				}
				reason = "not in the draft because CI first runs " + strings.Join(before, ", ") + ". Run the complete CI job"
				break
			}
		}
	}
	return reason
}
