package detect

import (
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

type namedRelease struct {
	file, target, command, base string
	port                        int
	copies                      map[string]string
	paths                       map[string]string
}

var recipePath = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./-]*$`)

// A program declared in pyproject.toml can be the published image's
// identity even when the checkout directory has a different name.
func pythonScript(r *Repo, name string) string {
	if !r.Exists("pyproject.toml") {
		return ""
	}
	raw, _ := r.Read("pyproject.toml")
	var doc struct {
		Project struct {
			Scripts map[string]string `toml:"scripts"`
		} `toml:"project"`
	}
	if toml.Unmarshal(raw, &doc) != nil {
		return ""
	}
	module, _, ok := strings.Cut(doc.Project.Scripts[name], ":")
	if !ok {
		return ""
	}
	return strings.Split(module, ".")[0]
}

// Match the tag to a stage, not to the final development image. A
// shared release parent may lack dependencies added by its children.
func releaseStage(body, tag string) (dockerfileInfo, bool) {
	df := parseDockerfile(body)
	var target string
	for _, stage := range df.stages {
		if !outputName.MatchString(stage) || !showable(stage) {
			continue
		}
		if stage == tag || strings.HasSuffix(tag, "-"+stage) {
			if target != "" {
				return df, false
			}
			target = stage
		}
	}
	if target == "" {
		for _, stage := range df.stages {
			switch stage {
			case "release", "production", "prod", "runtime":
				if target != "" {
					return df, false
				}
				target = stage
			}
		}
	}
	if target != "" {
		df = dockerStage(body, target)
	}
	switch strings.ToLower(df.finalStage) {
	case "development", "dev", "test", "builder", "build", "base":
		return df, false
	}
	return df, df.hasStart && len(df.ports) == 1
}

// Follow inherited COPY destinations. A mount is translated only when
// the same regular file is already in the selected image. No host path
// or socket is mounted into the app copy.
func releaseCopies(body, target string) map[string]string {
	stages := map[string]map[string]string{}
	var copies map[string]string
	var name string
	for _, line := range logicalLines(body) {
		if m := dockerStageRe.FindStringSubmatch(line); m != nil {
			if target != "" && name == target {
				break
			}
			copies = maps.Clone(stages[m[1]])
			if copies == nil {
				copies = map[string]string{}
			}
			name = m[2]
			if name != "" {
				stages[name] = copies
			}
			continue
		}
		if copies == nil {
			continue
		}
		m := dockerCopyRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		sources := copySourcesOf(m[2])
		if len(sources) != 1 {
			continue
		}
		args := strings.Fields(m[2])
		dst := args[len(args)-1]
		copies[path.Clean(sources[0])] = path.Clean(dst)
	}
	return copies
}

func (s composeService) namedReleases(r *Repo, file string) []namedRelease {
	if r.rootEntries["Dockerfile"] || r.rootEntries["dockerfile"] || r.Truncated() || s.hasBuild || len(s.command) > 0 || len(s.entrypoint) > 0 || s.omitted != "" {
		return nil
	}
	_, name := ownerAndName(imageRepository(s.image))
	module := pythonScript(r, name)
	if !outputName.MatchString(name) || !showable(name) || module != "" && !outputName.MatchString(module) {
		return nil
	}
	tag := "latest"
	if _, t, ok := strings.Cut(path.Base(composeDefault(s.image)), ":"); ok {
		tag = t
	}
	var choices []namedRelease
	for _, p := range applicationDockerfiles(r) {
		if slices.Contains(dockerfileNames, path.Base(p)) || !recipePath.MatchString(p) || !showable(p) {
			continue
		}
		body, ok := r.ReadString(p)
		if !ok {
			continue
		}
		df, ok := releaseStage(body, tag)
		if !ok || s.port != 0 && s.port != df.ports[0] || s.healthPort != 0 && s.healthPort != df.ports[0] {
			continue
		}
		cmd := strings.TrimSpace(df.entry + " " + df.cmd)
		argv := strings.Fields(cmd)
		if len(argv) == 0 {
			continue
		}
		direct := path.Base(argv[0]) == name
		if !direct && (module == "" || !strings.Contains(" "+cmd+" ", " -m "+module+" ")) {
			continue
		}
		copies := releaseCopies(body, df.finalStage)
		source := orDefault(module, name)
		if copies[source] == "" && copies["."] == "" && copies["src/"+source] == "" {
			continue
		}
		if takes, _ := TakesCheckout(body, df.finalStage, nil); !takes {
			continue
		}
		paths := map[string]string{}
		for _, mount := range s.volumes {
			parts := strings.Split(mount, ":")
			if len(parts) < 2 || !strings.HasPrefix(parts[0], "./") || !path.IsAbs(parts[1]) {
				continue
			}
			src := path.Join(dirOf(file), parts[0])
			if dst := copies[src]; path.IsAbs(dst) && r.Exists(src) && path.Base(src) == path.Base(dst) {
				paths[parts[1]] = dst
			}
		}
		base, _, _ := strings.Cut(path.Base(df.finalBase), ":")
		choices = append(choices, namedRelease{p, df.finalStage, cmd, base, df.ports[0], copies, paths})
	}
	return choices
}

var matrixFile = regexp.MustCompile(`\$\{\{\s*matrix\.(\w+)\s*\}\}`)

// Read the ordered operating systems of the job that actually names
// these files. A matrix elsewhere in the workflow proves nothing.
func firstRecipe(r *Repo, choices []namedRelease) string {
	for _, file := range r.InDir(".github/workflows") {
		if !isYAML(file) {
			continue
		}
		raw, _ := r.Read(file)
		var doc struct{ Jobs yaml.Node }
		if yaml.Unmarshal(raw, &doc) != nil || doc.Jobs.Kind != yaml.MappingNode {
			continue
		}
		for i := 1; i < len(doc.Jobs.Content); i += 2 {
			var job struct {
				Strategy struct{ Matrix map[string]yaml.Node }
				Steps    []struct {
					Uses string
					With struct{ File, Context, Target string }
				}
			}
			if doc.Jobs.Content[i].Decode(&job) != nil {
				continue
			}
			for _, step := range job.Steps {
				if !strings.HasPrefix(step.Uses, "docker/build-push-action@") || normalizeDir(step.With.Context) != "" {
					continue
				}
				file := step.With.File
				if m := matrixFile.FindStringSubmatch(file); m != nil {
					var order []string
					axis := job.Strategy.Matrix[m[1]]
					if axis.Decode(&order) != nil || len(order) == 0 {
						continue
					}
					file = strings.Replace(file, m[0], order[0], 1)
				}
				for _, c := range choices {
					if c.file == path.Clean(file) && (step.With.Target == "" || strings.Contains(step.With.Target, "matrix.") || step.With.Target == c.target) {
						return c.file
					}
				}
			}
		}
	}
	for _, file := range []string{"README.md", "README.rst", "README"} {
		if !r.Exists(file) {
			continue
		}
		body, _ := r.ReadString(file)
		for _, line := range strings.Split(body, "\n") {
			if !strings.Contains(line, "docker build") && !strings.Contains(line, "docker buildx build") {
				continue
			}
			words := strings.Fields(line)
			for i, word := range words {
				if (word == "-f" || word == "--file") && i+1 < len(words) {
					for _, c := range choices {
						if path.Clean(words[i+1]) == c.file {
							return c.file
						}
					}
				}
			}
		}
	}
	return ""
}

func chooseRecipe(r *Repo, choices []namedRelease) int {
	if len(choices) == 1 {
		return 0
	}
	a := choices[0]
	for _, b := range choices[1:] {
		if a.command != b.command || a.target != b.target || a.port != b.port || !maps.Equal(a.copies, b.copies) || a.base == b.base {
			return -1
		}
	}
	first := firstRecipe(r, choices)
	return slices.IndexFunc(choices, func(c namedRelease) bool { return c.file == first })
}

func (c namedRelease) build() *schema.Build {
	return &schema.Build{Strategy: schema.BuildDockerfile, Dockerfile: c.file, Target: c.target}
}

func (c namedRelease) setting(value string) string {
	if len(c.paths) == 0 {
		return value
	}
	words := strings.Split(value, " ")
	for i, word := range words {
		if dst := c.paths[word]; dst != "" {
			words[i] = dst
		}
	}
	return strings.Join(words, " ")
}

func recipeQuestion(name string, choices []namedRelease) Question {
	q := Question{ID: "service." + name + ".dockerfile", recipes: choices, Prompt: fmt.Sprintf("Which Dockerfile builds %s?", name)}
	for _, c := range choices {
		q.Options = append(q.Options, c.file)
		q.Prompt += " Run `af init --answer " + q.ID + "=" + c.file + "`."
	}
	return q
}

// ApplyDockerfile accepts only recipes verified during the same scan.
func (q Question) ApplyDockerfile(m *schema.Manifest, answer string) bool {
	for _, choice := range q.recipes {
		if choice.file != answer {
			continue
		}
		for i := range m.Services {
			s := &m.Services[i]
			if q.ID == "service."+s.Name+".dockerfile" {
				s.Build, s.Port, s.PortGuessed = choice.build(), choice.port, false
				s.Command, s.Args = "", nil
				for j, e := range s.Env {
					if e.Value != "" {
						s.Env[j].Value = choice.setting(e.Value)
					}
				}
				return true
			}
		}
	}
	return false
}
