package detect

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mattn/go-shellwords"
	"gopkg.in/yaml.v3"
)

// DockerAnalyzer reads Dockerfiles.
//
// A Dockerfile is the most reliable source in a repository, because it is what
// actually builds the image. Its EXPOSE, CMD, and ENTRYPOINT are statements
// about the real runtime rather than inferences from a dependency list.
type DockerAnalyzer struct{}

// Name identifies the analyzer.
func (*DockerAnalyzer) Name() string { return "docker" }

var (
	dockerExposeRe  = regexp.MustCompile(`(?i)^\s*EXPOSE\s+(.+)$`)
	dockerCmdRe     = regexp.MustCompile(`(?i)^\s*(CMD|ENTRYPOINT)\s+(.+)$`)
	dockerWorkdirRe = regexp.MustCompile(`(?i)^\s*WORKDIR\s+(\S+)`)
	dockerCopyRe    = regexp.MustCompile(`(?i)^\s*(COPY|ADD)\s+(.+)$`)
	dockerHealthRe  = regexp.MustCompile(`(?i)^\s*HEALTHCHECK\s+(.+)$`)
	localHTTPPort   = regexp.MustCompile(`http://(?:localhost|127\.0\.0\.1):([0-9]+)(?:/|[\s"']|$)`)
)

// dockerfileNames are the spellings that appear in real repositories.
var helperFolder = regexp.MustCompile(`^(?:scripts?|tools|[.]github|[.]devcontainer)/`)
var dockerfileNames = []string{"Dockerfile", "dockerfile", "Dockerfile.prod", "Dockerfile.production"}

// Analyze reports what each Dockerfile says about its service.
func (a *DockerAnalyzer) Analyze(_ context.Context, r *Repo) ([]Finding, error) {
	var out []Finding
	if readyPHP(r) {
		name := sanitizeServiceName(r.RootName())
		out = append(out,
			Finding{Kind: KindService, Subject: name, Value: "web", Confidence: High, Evidence: "index.php"},
			Finding{Kind: KindCommand, Subject: name, Value: "apache2-foreground", Confidence: High, Evidence: "index.php"},
			Finding{Kind: KindPort, Subject: name, Value: "80", Confidence: High, Evidence: "index.php"})
	}
	files, skipped := imageFiles(r)
	for _, file := range skipped {
		out = append(out, Finding{Kind: KindNote, Subject: "docker.unused", Evidence: file, Confidence: High})
	}
	for _, p := range files {
		if !slices.Contains(dockerfileNames, path.Base(p)) && !releaseImage.MatchString(p) {
			continue
		}
		body, ok := r.ReadString(p)
		if !ok {
			continue
		}
		dir := dirOf(p)

		df := parseDockerfile(body)
		inDir, ambiguous, why := contextFor(dir, df.copySources, r)
		if (ambiguous || !inDir) && rootProgramImage(r, p) {
			dir, inDir, ambiguous = "", false, false
		}
		name := sanitizeServiceName(baseNameFor(dir, r))
		extra := map[string]string{
			"dir":        dir,
			"dockerfile": p,
			"target":     df.finalStage,
			"base":       df.finalBase,
		}
		df.recordStart(extra)
		if version := goBuildVersion(r, p, body); version != "" {
			extra["go_version"] = version
		}
		switch {
		case ambiguous:
			// inDir is the default here rather than the answer, and which one
			// it is depends on which ambiguity this is. See contextFor.
			extra["context_ambiguous"] = dir
			extra["context_default"] = "."
			if inDir {
				extra["context_default"] = dir
			}
			extra["context_why"] = why
		case inDir:
			extra["context"] = dir
			extra["context_why"] = why
		}
		out = append(out, Finding{
			Kind: KindBuild, Subject: name, Value: "dockerfile",
			Confidence: High, Evidence: p,
			Detail: fmt.Sprintf("%s builds this service.", p),
			Extra:  extra,
		})
		if df.webCandidate() {
			out = append(out, Finding{
				Kind: KindService, Subject: name, Value: "web",
				Confidence: Medium, Evidence: p,
				// A Dockerfile carries no name of its own, so this one is the
				// directory, which the merger treats as the weakest identity.
				Extra: map[string]string{"dir": dir, "name_from": "dir"},
			})
		}
		if len(df.stages) > 1 {
			out = append(out, Finding{
				Kind: KindNote, Subject: name + ".stages", Value: strings.Join(df.stages, ","),
				Confidence: High, Evidence: p,
				Detail: fmt.Sprintf("%s is a multi stage build with stages %s.",
					p, strings.Join(df.stages, ", ")),
			})
		}
		out = append(out, df.portFindings(name, p)...)
	}
	return out, nil
}

func (df dockerfileInfo) portFindings(name, file string) []Finding {
	var out []Finding
	if len(df.ports) == 0 {
		if port := portFromCommand(df.entry + " " + df.cmd); port != 0 {
			return []Finding{{Kind: KindPort, Subject: name, Value: strconv.Itoa(port), Confidence: High,
				Evidence: file, Extra: map[string]string{"dockerfile": file, "target": df.finalStage, "command_port": "yes"},
				Detail: fmt.Sprintf("The start command in %s uses port %d.", file, port)}}
		}
	}
	if len(df.ports) == 0 && df.healthPort != 0 {
		return []Finding{{
			Kind: KindPort, Subject: name, Value: strconv.Itoa(df.healthPort),
			Confidence: Medium, Evidence: file,
			Extra:  map[string]string{"dockerfile": file, "target": df.finalStage, "healthcheck": "yes"},
			Detail: fmt.Sprintf("%s checks HTTP on port %d.", file, df.healthPort),
		}}
	}
	for _, port := range df.ports {
		out = append(out, Finding{
			Kind: KindPort, Subject: name, Value: strconv.Itoa(port),
			Confidence: High, Evidence: file,
			Extra:  map[string]string{"dockerfile": file, "target": df.finalStage},
			Detail: fmt.Sprintf("%s exposes port %d.", file, port),
		})
	}
	return out
}

type dockerfileInfo struct {
	stages     []string
	finalStage string
	finalBase  string
	ports      []int
	hasStart   bool
	entry, cmd string
	healthPort int
	workdir    string
	// copySources are the paths COPY and ADD read out of the build context.
	// They are the only statement a Dockerfile makes about which directory it
	// expects to be built from. A copy from an earlier stage is excluded,
	// because it reads from the image rather than from the context.
	copySources []string
}

// A build or test image may still supply a build to an explicit service.
func (df dockerfileInfo) webCandidate() bool {
	start := strings.TrimSpace(df.entry + " " + df.cmd)
	if buildOnly.MatchString(start) {
		return false
	}
	if len(df.ports) > 0 || df.healthPort > 0 {
		return true
	}
	browserTests := imageRepository(df.finalBase) == "mcr.microsoft.com/playwright" && df.cmd == "" && strings.HasSuffix(df.entry, ".sh")
	return df.hasStart && !browserTests
}

func (df dockerfileInfo) recordStart(extra map[string]string) {
	if df.hasStart {
		extra["image_start"] = "yes"
	} else if imageBase(df.finalBase) == "node" {
		extra["node_start"] = "yes"
	}
}

// Read build and startup evidence without running any instructions.
func parseDockerfile(body string) dockerfileInfo {
	return dockerStage(body, "")
}

func dockerStage(body, target string) dockerfileInfo {
	var info dockerfileInfo
	type stage struct {
		base       string
		entry, cmd string
		health     string
		exposed    []int
		vars       map[string]string
	}
	stages := map[string]stage{}
	var ports = map[string]string{}
	var health string

	for _, raw := range logicalLines(body) {
		if m := dockerStageRe.FindStringSubmatch(raw); m != nil {
			if info.finalStage != "" {
				stages[strings.ToLower(info.finalStage)] = stage{info.finalBase, info.entry, info.cmd, health, info.ports, ports}
				if strings.EqualFold(target, info.finalStage) {
					break
				}
			}
			base, inherited := stages[strings.ToLower(m[1])]
			info.entry, info.cmd, health = base.entry, base.cmd, base.health
			info.hasStart = info.entry != "" || info.cmd != ""
			info.ports = slices.Clone(base.exposed)
			ports = map[string]string{}
			maps.Copy(ports, base.vars)
			info.finalBase = m[1]
			if inherited {
				info.finalBase = base.base
			}
			// The canonical multi-stage build names its builder and leaves the
			// runtime stage unnamed. Only assigning on a named stage therefore
			// left finalStage pointing at the builder, and af init wrote
			// 'target: build' into the manifest, so af up would have built the
			// stage that compiles the application instead of the one that runs
			// it. An unnamed FROM has to clear the name, not keep the last one.
			info.finalStage = m[2]
			if m[2] != "" {
				info.stages = append(info.stages, m[2])
			}
			continue
		}
		if strings.HasPrefix(raw, "ENV ") || strings.HasPrefix(raw, "ARG ") {
			key, v, _ := strings.Cut(strings.TrimSpace(raw[4:]), "=")
			if strings.HasSuffix(key, "PORT") {
				ports[key] = strings.Trim(v, `"'`)
			}
		}
		if m := dockerExposeRe.FindStringSubmatch(raw); m != nil {
			for _, f := range strings.Fields(m[1]) {
				// EXPOSE accepts 8080 and 8080/tcp alike.
				numText, protocol, _ := strings.Cut(f, "/")
				if protocol != "" && !strings.EqualFold(protocol, "tcp") {
					continue
				}
				if strings.HasPrefix(numText, "$") {
					numText = ports[strings.Trim(numText, "${}")]
				}
				if n, err := strconv.Atoi(numText); err == nil && n > 0 && n < 65536 && !slices.Contains(info.ports, n) {
					info.ports = append(info.ports, n)
				}
			}
			continue
		}
		if m := dockerWorkdirRe.FindStringSubmatch(raw); m != nil {
			info.workdir = m[1]
			continue
		}
		if m := dockerCopyRe.FindStringSubmatch(raw); m != nil {
			info.copySources = append(info.copySources, copySourcesOf(m[2])...)
			continue
		}
		if m := dockerCmdRe.FindStringSubmatch(raw); m != nil {
			value := strings.TrimSpace(m[2])
			if parts, list := dockerArray(value); list {
				value = strings.Join(parts, " ")
			}
			if strings.EqualFold(m[1], "ENTRYPOINT") {
				info.entry = value
			} else {
				info.cmd = value
			}
			info.hasStart = info.entry != "" || info.cmd != ""
		}
		if m := dockerHealthRe.FindStringSubmatch(raw); m != nil {
			health = m[1]
		}
	}
	// An inherited check runs with the final stage's environment.
	if hits := localHTTPPort.FindAllStringSubmatch(fillArgs(health, ports), 2); len(hits) == 1 {
		if n, err := strconv.Atoi(hits[0][1]); err == nil && n > 0 && n <= 65535 {
			info.healthPort = n
		}
	}
	return info
}

// logicalLines joins continuations so that an instruction split across lines
// with a trailing backslash is read as one.
func logicalLines(body string) []string {
	var out []string
	var cur strings.Builder
	for _, l := range strings.Split(body, "\n") {
		trimmed := strings.TrimRight(l, "\r")
		if strings.HasPrefix(strings.TrimSpace(trimmed), "#") && cur.Len() == 0 {
			continue
		}
		if strings.HasSuffix(trimmed, "\\") {
			cur.WriteString(strings.TrimSuffix(trimmed, "\\"))
			cur.WriteString(" ")
			continue
		}
		cur.WriteString(trimmed)
		out = append(out, cur.String())
		cur.Reset()
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func dockerArray(s string) ([]string, bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") {
		return nil, false
	}
	var parts []string
	if yaml.Unmarshal([]byte(s), &parts) != nil {
		return nil, false
	}
	return parts, true
}

// copySourcesOf returns the context paths one COPY or ADD instruction reads.
//
// A line carrying --from reads from an earlier stage or a named image rather
// than from the build context, so it says nothing about which directory the
// context is and is dropped whole. Every other flag is dropped individually,
// and the last remaining field is the destination inside the image.
func copySourcesOf(args string) []string {
	fields, ok := dockerArray(args)
	if !ok {
		fields = strings.Fields(args)
	}
	var kept []string
	for _, f := range fields {
		if strings.HasPrefix(f, "--") {
			if strings.HasPrefix(strings.ToLower(f), "--from=") {
				return nil
			}
			continue
		}
		kept = append(kept, f)
	}
	if len(kept) < 2 {
		// One field is a destination with no source, which Docker refuses.
		// Reading it as a source would invent evidence out of a broken line.
		return nil
	}
	return kept[:len(kept)-1]
}

// contextFor works out which directory a Dockerfile expects to be built from.
//
// The failure it exists to stop: af init never set build.context, so the
// context was always the repository root, while a Dockerfile at
// dashboard/Dockerfile is conventionally built with dashboard/ as its context,
// which is what 'docker build dashboard' does. With an explicit COPY the build
// fails outright; with COPY . . it SUCCEEDS and produces an image built from
// the wrong directory, so the failure moves to startup and nothing says why.
//
// Rather than choose a default and be wrong for one of the two conventions,
// this reads the evidence the Dockerfile already carries. A COPY source that
// exists beside the Dockerfile and not at the root means the context is the
// Dockerfile's directory. One that exists at the root and not beside it means
// the root, which is the monorepo shape where a service image needs the
// lockfile at the top of the tree. Anything else is a real ambiguity and is
// returned as one, so it can be asked rather than guessed.
//
// It never reports the root, because the root is what an unset context already
// means. Saying so in the manifest would be noise, and more importantly it
// would be a behaviour change for every repository that builds correctly
// today.
//
// The two ambiguous shapes deliberately get different defaults, because they
// are different questions. When every source resolves in BOTH places a build
// from either works, so a repository doing that today is building from the
// root and succeeding, and the root stays the default. When nothing resolves
// anywhere the only instruction reading the context is COPY . ., there is no
// evidence for the root at all, and the root is the case that succeeds while
// assembling the image from the wrong directory. Treating those two as one
// ambiguity would either break the first or leave the second exactly as it
// was. Both are still asked.
func contextFor(dir string, sources []string, r *Repo) (dirContext bool, ambiguous bool, why string) {
	if dir == "" || len(sources) == 0 {
		// A Dockerfile at the root is already built from the root. One that
		// copies nothing does not read the context at all, so which directory
		// it is cannot change what the image contains, and asking would be
		// noise about a decision that has no consequence.
		return false, false, ""
	}
	var beside, atRoot string
	for _, src := range sources {
		clean := strings.TrimPrefix(path.Clean(src), "./")
		if clean == "." || clean == "/" || clean == "*" || strings.HasPrefix(clean, "..") {
			// COPY . . works from either directory and copies whatever it is
			// given, which is exactly why it is the shape that fails quietly.
			continue
		}
		if beside == "" && repoHas(r, path.Join(dir, clean)) {
			beside = clean
		}
		if atRoot == "" && repoHas(r, clean) {
			atRoot = clean
		}
	}
	switch {
	case beside != "" && atRoot == "":
		return true, false, fmt.Sprintf("%s/Dockerfile copies %s, which exists in %s and not at the repository root.",
			dir, beside, dir)
	case atRoot != "" && beside == "":
		return false, false, ""
	case beside != "" && atRoot != "":
		// Both roots satisfy every source, so a build from either produces an
		// image. A repository doing this today is building from the root and
		// working, so the root stays the answer a run with nobody watching
		// takes, and the question is only put to a person.
		return false, true, fmt.Sprintf(
			"%s/Dockerfile copies %s, which exists in %s and at the repository root, so both would build.",
			dir, beside, dir)
	}
	// Nothing resolves anywhere, which in practice means the only instruction
	// reading the context is COPY . .. That is a different ambiguity from the
	// one above and it does not get the same answer: there is no evidence for
	// the root, and building from the root is the case that SUCCEEDS while
	// producing an image assembled from the wrong directory. So the default
	// here is what 'docker build <dir>' does, and it is still asked.
	return true, true, fmt.Sprintf(
		"%s/Dockerfile copies its whole context and names no path that exists in only one of them.", dir)
}

// repoHas reports whether the index holds this path, a file under it, or
// anything matching it as a pattern. COPY takes globs, and a directory source
// never appears in an index of files.
func repoHas(r *Repo, p string) bool {
	p = path.Clean(p)
	if r.Exists(p) {
		return true
	}
	prefix := p + "/"
	for _, f := range r.Files() {
		if strings.HasPrefix(f, prefix) {
			return true
		}
		if ok, err := path.Match(p, f); err == nil && ok {
			return true
		}
	}
	return false
}

func devContainer(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if part == ".devcontainer" || part == ".devcontainers" {
			return true
		}
	}
	return false
}

func isExamplePath(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "test", "tests", "testdata", "tests-data", "test-data", "example", "examples", "fixtures",
			"docs", "doc", "sample", "samples", "e2e", "__tests__":
			return true
		}
	}
	return false
}

// ComposeAnalyzer reads Docker Compose files.
//
// Compose is the closest thing most repositories have to a declaration of
// their whole stack: it names the services, their ports, their dependencies,
// and, importantly, the databases and queues they need.
type ComposeAnalyzer struct{}

// Name identifies the analyzer.
func (*ComposeAnalyzer) Name() string { return "compose" }

var composeNames = []string{
	"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml",
}

// Analyze reports the services a compose file declares.
func (a *ComposeAnalyzer) Analyze(_ context.Context, r *Repo) ([]Finding, error) {
	var out []Finding
	for _, p := range r.Glob(composeNames...) {
		if isExamplePath(p) {
			continue
		}
		body, ok := r.ReadString(p)
		if !ok {
			continue
		}
		services, notes := readCompose(body, p)
		for _, note := range notes {
			out = append(out, Finding{Kind: KindNote, Subject: "compose.read", Evidence: p, Detail: note})
		}

		// The services this file hands to the environment instead of the
		// manifest: emulators and stores. A dependency on one of them is
		// satisfied by the environment and must not reach depends_on, where it
		// would name a service the manifest never declares. It is decided by
		// what the service runs, because the name says nothing: Confluent's
		// compose files call their broker "broker".
		declared := map[string]bool{}
		provided := map[string]bool{}
		active := activeServices(services)
		caches := map[string]string{}
		for _, svc := range services {
			if !active[svc.name] {
				provided[svc.name] = true
				continue
			}
			declared[svc.name] = true
			if svc.plainRedis {
				caches[svc.name] = svc.image
			}
			if cloud, _ := emulatorCloud(svc.image); cloud != "" || infraKind(svc.image) != "" {
				provided[svc.name] = true
			}
		}

		for _, svc := range services {
			name := sanitizeServiceName(svc.name)
			if !active[svc.name] {
				var extra map[string]string
				if svc.hasBuild {
					extra = map[string]string{"dir": normalizeDir(path.Join(dirOf(p), svc.buildContext))}
				}
				out = append(out, Finding{Kind: KindNote, Subject: name + ".inactive", Evidence: p, Extra: extra,
					Detail: "only enabled by a Compose profile"})
				continue
			}

			if !showable(svc.image) {
				out = append(out, Finding{
					Kind: KindWithheld, Subject: name, Confidence: High, Evidence: p,
					Detail: fmt.Sprintf("%s names an image for %s that holds what looks like a login or a key.", p, name),
				})
				continue
			}

			// A cloud emulator in compose is not a service to build either,
			// and it is the clearest statement a repository makes about which
			// cloud it talks to. Checked before infraKind, because
			// fake-gcs-server and MinIO are both object stores and only one of
			// them is an emulator standing in for a named cloud service.
			if cloud, product := emulatorCloud(svc.image); cloud != "" {
				out = append(out, Finding{
					Kind: KindEmulator, Subject: cloud, Value: svc.image,
					Confidence: High, Evidence: p,
					Detail: fmt.Sprintf("%s runs %s, which answers for %s.", p, product, cloudDisplayName(cloud)),
					Extra: map[string]string{
						"product":  product,
						"service":  svc.name,
						"services": svc.envValues["SERVICES"],
					},
				})
				continue
			}

			// A database or queue in compose is infrastructure the environment
			// provides, not a service to build. Recognising it is how the
			// database provider gets chosen without asking.
			if kind := infraKind(svc.image); kind != "" {
				out = append(out, Finding{
					Kind: KindDatabase, Subject: kind, Value: svc.image,
					Confidence: High, Evidence: p,
					Detail: fmt.Sprintf("%s runs %s as the %s.", p, svc.image, kind),
				})
				// A store beside the primary needs a stance, and until this
				// finding existed every classification other than postgres,
				// mysql and mongodb was made and then discarded by
				// mergeDatabase. The compose service's own name travels with
				// it, because that is what the developer calls the store and
				// renaming it to the engine would make the manifest describe
				// a store they do not recognise.
				if engine := datastoreEngineOf(kind); engine != "" {
					out = append(out, Finding{
						Kind: KindDatastore, Subject: engine, Value: svc.image,
						Confidence: High, Evidence: p,
						Detail: fmt.Sprintf("%s runs %s as %s.", p, svc.image, svc.name),
						Extra:  map[string]string{"service": svc.name},
					})
				}
				continue
			}

			conf := Medium
			detail := fmt.Sprintf("%s declares the service %s.", p, svc.name)

			// An image nothing builds is not a service in any directory of
			// this repository. It was reported with the build context it does
			// not have, which is empty, and empty is how the root is spelled,
			// so it joined the application's own directory. Beside `web:
			// build: .` that made compose the source of two services at the
			// root, the fold that joins web to its Dockerfile and package.json
			// refused, and af init wrote three services claiming one port.
			// With no sibling it was folded into the application instead, and
			// the image silently disappeared. It is a service run from the
			// image it names, and it has no directory to be grouped by.
			if svc.image != "" && !svc.hasBuild {
				kind := "worker"
				if svc.port != 0 {
					kind = "web"
				}
				if own, ok := publishedHere(r, svc.image); ok {
					svc.ownImage = true
					if recipes := svc.namedReleases(r, p); len(recipes) > 0 && (own.dockerfile == "" || !own.sure || own.target == "") {
						own.dockerfile = ""
						f := own.findings(name, "web", p, svc.image, detail)[0]
						f.recipes = recipes
						out = append(out, f)
					} else {
						out = append(out, own.publishedBuild(r, name, kind, p, svc.image, detail)...)
					}
					out = append(out, svc.details(name, p, declared, provided)...)
					continue
				}
				out = append(out,
					Finding{
						Kind: KindService, Subject: name, Value: kind,
						Confidence: conf, Evidence: p, Detail: detail,
						Extra: map[string]string{"name_from": "compose"},
					},
					Finding{
						Kind: KindBuild, Subject: name, Value: "image",
						Confidence: High, Evidence: p,
						Detail: fmt.Sprintf("%s runs %s as %s, and nothing builds it.", p, svc.image, svc.name),
						Extra:  map[string]string{"image": composeDefault(svc.image)},
					})
			} else {
				if svc.hasBuild && svc.dockerfile == "" {
					file := path.Join(dirOf(p), svc.buildContext, "Dockerfile")
					if svc.target != "" || helperFolder.MatchString(file) || packageDir.MatchString(file) {
						svc.dockerfile = "Dockerfile"
					}
				}
				if svc.dockerfile != "" && showable(svc.dockerfile) {
					context := normalizeDir(path.Join(dirOf(p), svc.buildContext))
					file := path.Join(context, svc.dockerfile)
					if r.Exists(file) && !strings.HasPrefix(file, "../") && !strings.HasPrefix(context, "..") {
						svc.buildContext = dirOf(file)
						if context == "" && rootProgramImage(r, file) {
							svc.buildContext = ""
						}
						svc.dockerfile = file
						body, _ := r.ReadString(file)
						df := dockerStage(body, svc.target)
						extra := map[string]string{"dockerfile": file, "dir": svc.buildContext, "context": context}
						df.recordStart(extra)
						if svc.target != "" && strings.EqualFold(df.finalStage, svc.target) && showable(svc.target) {
							extra["target"], extra["published_target"] = df.finalStage, df.finalStage
						}
						out = append(out, Finding{Kind: KindBuild, Subject: name, Value: "dockerfile", Confidence: High, Evidence: p, Extra: extra})
						out = append(out, df.portFindings(name, file)...)
					}
				}
				out = append(out, Finding{
					Kind: KindService, Subject: name, Value: "web",
					Confidence: conf, Evidence: p, Detail: detail,
					Extra: map[string]string{"dir": svc.buildContext, "name_from": "compose"},
				})
			}
			out = append(out, svc.details(name, p, declared, provided)...)
			out = append(out, svc.redisLinks(p, caches)...)
		}
	}
	return out, nil
}

type composeService struct {
	healthPort   int
	volumes      []string
	plainRedis   bool
	name         string
	image        string
	buildContext string
	dockerfile   string
	target       string
	// hasBuild records that the service declares build at all. buildContext
	// cannot say so, because `build: .` leaves it empty exactly as a service
	// with no build key does.
	hasBuild, published bool
	profiled, ownImage  bool
	soft                map[string]bool
	port                int
	command, entrypoint []string
	omitted             string
	dependsOn           []string
	envNames            []string
	// envValues holds the values as well as the names, for the handful of
	// variables whose value is the finding. LocalStack's SERVICES is the
	// case this exists for: it names the AWS services the application uses,
	// declared by the developer, and it is better evidence than a dependency
	// list because it is what they configured rather than what they installed.
	envValues map[string]string
}

// Keep the default stack and anything it needs, in either file order.
func activeServices(services []composeService) map[string]bool {
	byName := make(map[string]*composeService)
	var todo []string
	for i := range services {
		s := &services[i]
		byName[s.name] = s
		if !s.profiled {
			todo = append(todo, s.name)
		}
	}
	active := map[string]bool{}
	for len(todo) > 0 {
		name := todo[0]
		todo = todo[1:]
		s := byName[name]
		if s == nil || active[name] {
			continue
		}
		active[name] = true
		// One explicit helper can be required even though it has a
		// profile. Several alternatives do not identify a default.
		var helper string
		ambiguous := false
		consider := func(name string) {
			if dep := byName[name]; dep == nil || !dep.profiled || infraKind(dep.image) != "" {
				return
			}
			if helper != "" && helper != name {
				ambiguous = true
			}
			helper = name
		}
		for _, dep := range s.dependsOn {
			consider(dep)
		}
		for _, key := range s.envNames {
			consider(s.host(key))
		}
		if helper != "" && !ambiguous {
			todo = append(todo, helper)
		}
	}
	return active
}

func (svc *composeService) host(key string) string {
	value := composeDefault(svc.envValues[key])
	if !strings.Contains(value, "://") {
		value = "//" + value
	}
	if u, err := url.Parse(value); err == nil && !svc.soft[u.Hostname()] {
		return u.Hostname()
	}
	return ""
}

// Start commands are committed with the draft. Do not repeat login flags.
var loginArgument = regexp.MustCompile(`(?i)authorization:\s*|\bcurl\b[^;&|\n]*?\s(?:--user(?:[=\s]|$)|-[a-z]*u)|--proxy-user\b|\bredis-cli\b.*?\s-a\b|\b(?:mysql|mariadb).*?[\s"'](?-i:-p)\S*[^\s"']|[?&](?:password|token)=`)
var userLogin = regexp.MustCompile(`(?i)(?:^|[\s"'])(?:--user|-u)["']?(?:=|\s+)["']?[^\s"':]*:[^\s"']`)
var scopedPackage = regexp.MustCompile(`(^|\s)@[\w.-]+/[\w.-]+\b`)

const secretName = `(?:[a-z0-9]+[-_])*(?:pass|password|passwd|token|secret|api[-_]?key|private[-_]?key|access[-_]?key|requirepass)`

// A variable is often written in one word, like PGPASSWORD. The short words need
// a separator, or COMPASS and AUTHOR would match.
const secretVariable = `[a-z0-9_-]*(?:password|passwd|passphrase|token|secret|api[-_]?key|private[-_]?key|access[-_]?key|requirepass)|(?:[a-z0-9]+[-_])+(?:pass|pwd|auth)|pass`

var secretDefault = regexp.MustCompile(`(?i)\$\{(?:` + secretVariable + `):?-`)
var secretArgument = regexp.MustCompile(`(?i)(?:(?:--|(?:^|[\s"'])-)(` + secretName + `)["']?[=\s]|(?:^|[\s"';&|(])(` + secretVariable + `)=)\s*("[^"]*"\S*|'[^']*'\S*|\S+)`)
var authSwitch = regexp.MustCompile(`(?i)auth=["']?(?:true|false|yes|no|on|off|0|1)["']?$`)
var plainVariable = regexp.MustCompile(`^\$(?:[A-Za-z_]\w*|\{[A-Za-z_]\w*\})$`)

// Leave out the whole command when it holds a login.
func commandLogin(cmd string) string {
	// A backslash at the end of a line joins it to the next.
	cmd = strings.NewReplacer("\\\r\n", " ", "\\\n", " ").Replace(cmd)
	decoded, err := url.QueryUnescape(cmd)
	if err != nil {
		decoded = cmd
	}
	// A quote inside a quoted word is written with a backslash.
	for _, c := range []string{decoded, strings.ReplaceAll(decoded, `\`, "")} {
		for _, m := range secretArgument.FindAllStringSubmatch(c, -1) {
			if !plainVariable.MatchString(strings.Trim(m[3], `"'`)) && !authSwitch.MatchString(m[2]+"="+m[3]) {
				return m[1] + m[2] + " (a login)"
			}
		}
		if secretDefault.MatchString(c) || loginArgument.MatchString(c) || userLogin.MatchString(c) {
			return "login"
		}
	}
	if !showable(scopedPackage.ReplaceAllString(cmd, " pkg")) {
		return "login"
	}
	return ""
}

func withheldCommand(name, file, reason string) Finding {
	return Finding{Kind: KindNote, Subject: name + ".withheld", Evidence: file,
		Detail: fmt.Sprintf("%s: omitted %s and the whole command in %s.", name, reason, file)}
}

// details are the findings about one service that do not depend on where its
// image comes from: its port, command, dependencies and variables.
func (svc *composeService) details(name, p string, declared, provided map[string]bool) []Finding {
	var out []Finding
	if svc.published {
		out = append(out, Finding{Kind: KindNote, Subject: name + ".published_port", Evidence: p, Confidence: High})
	}
	if svc.port != 0 {
		var extra map[string]string
		switch {
		case svc.hasBuild && svc.dockerfile != "":
			extra = map[string]string{"compose_file": svc.dockerfile}
		case !svc.hasBuild && !svc.ownImage && svc.image != "":
			extra = map[string]string{"compose_image": "external"}
		}
		detail := fmt.Sprintf("%s publishes container port %d.", p, svc.port)
		if !svc.published {
			detail = fmt.Sprintf("The start command in %s uses port %d.", p, svc.port)
		}
		out = append(out, Finding{
			Kind: KindPort, Subject: name, Value: strconv.Itoa(svc.port),
			Extra:      extra,
			Confidence: High, Evidence: p,
			Detail: detail,
		})
	}
	// The image names its own start again here. It may have no shell to run it in.
	if !svc.hasBuild && len(svc.command) == 0 && len(svc.entrypoint) == 1 && strings.HasPrefix(svc.entrypoint[0], "/") {
		svc.entrypoint = nil
	}
	words := append(slices.Clone(svc.entrypoint), svc.command...)
	if len(words) > 0 && svc.omitted == "" {
		svc.omitted = commandLogin(strings.Join(words, " "))
	}
	if svc.omitted != "" {
		out = append(out, withheldCommand(name, p, svc.omitted))
	} else if len(words) > 0 {
		extra := map[string]string{}
		if svc.hasBuild {
			file := svc.dockerfile
			if file == "" {
				file = path.Join(dirOf(p), svc.buildContext, "Dockerfile")
			}
			extra["dockerfile"] = file
		}
		f := Finding{
			Kind: KindCommand, Subject: name, Value: displayArgv(words[0], words[1:]), Extra: extra,
			Confidence: High, Evidence: p,
		}
		if svc.entrypoint == nil {
			f.args = words
		}
		out = append(out, f)
	}
	for _, dep := range svc.dependsOn {
		// A name this file does not declare cannot be looked up, so
		// only there does the conventional name still decide.
		if provided[dep] || (!declared[dep] && isInfraName(dep)) {
			continue
		}
		out = append(out, Finding{
			Kind: KindNote, Subject: name + ".depends_on", Value: sanitizeServiceName(dep),
			Confidence: High, Evidence: p,
		})
	}
	for _, e := range svc.envNames {
		// Keep only a known host name. A URL may contain a password.
		if host := svc.host(e); declared[host] {
			out = append(out, Finding{Kind: KindNote, Subject: name + ".host", Value: sanitizeServiceName(host), Evidence: p, Confidence: High})
		}
		out = append(out, Finding{
			Kind: KindEnvVar, Subject: e, Value: name,
			Confidence: High, Evidence: p,
			Detail: fmt.Sprintf("%s passes %s to %s.", p, e, svc.name),
		})
	}
	return out
}

// setEnv records one compose environment entry, name and value.
func (c *composeService) setEnv(name, value string, assigned bool) {
	if name == "" {
		return
	}
	c.envNames = append(c.envNames, name)
	if !assigned {
		return
	}
	if c.envValues == nil {
		c.envValues = map[string]string{}
	}
	if _, exists := c.envValues[name]; !exists {
		c.envValues[name] = value
	}
}

var composeReference = regexp.MustCompile(`\$[a-zA-Z_{]`)

// A pair of dollars leaves the next name for the container. Only use
// defaults written in this file, never values from the local machine.
func composeValue(value string) (string, string) {
	if secretDefault.MatchString(value) {
		return "", "a login"
	}
	parts := strings.Split(value, "$$")
	for i, part := range parts {
		parts[i] = composeDefault(part)
		if composeReference.MatchString(parts[i]) {
			return "", "a value that Compose fills in"
		}
	}
	return strings.Join(parts, "$"), ""
}

func composeWords(node yaml.Node) ([]string, string) {
	if node.Kind == 0 || node.Tag == "!!null" {
		return nil, ""
	}
	if node.Kind == yaml.SequenceNode {
		var words []string
		if node.Decode(&words) != nil {
			return nil, "a list it could not read"
		}
		for i, word := range words {
			value, reason := composeValue(word)
			if reason != "" {
				return nil, reason
			}
			words[i] = value
		}
		return words, ""
	}
	line, reason := composeValue(node.Value)
	if reason != "" {
		return nil, reason
	}
	if login := commandLogin(line); login != "" {
		return nil, login
	}
	words, err := shellwords.Parse(line)
	if err != nil {
		return nil, "a line with bad quotes"
	}
	return words, ""
}

func parseCompose(body string) []composeService {
	services, _ := readCompose(body, "")
	return services
}

var yamlLine = regexp.MustCompile(`\bline [0-9]+`)

// Decode each service on its own. A key inside a label, build argument
// or environment map belongs only to that map.
func readCompose(body, file string) ([]composeService, []string) {
	var doc struct{ Services yaml.Node }
	if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
		// The rest of the parser error can contain a login.
		note := file + " could not be read, so its services are missing"
		if line := yamlLine.FindString(err.Error()); line != "" {
			note += ": " + line
		}
		return nil, []string{note + "."}
	}
	if doc.Services.Kind != yaml.MappingNode {
		return nil, nil
	}
	var out []composeService
	var notes []string
	fields := doc.Services.Content
	for i := 0; i < len(fields); i += 2 {
		var spec struct {
			Image       string
			Profiles    []string
			Volumes     yaml.Node
			Healthcheck struct {
				Test    yaml.Node
				Disable bool
			}
			Build, Command, Entrypoint, Ports, Environment yaml.Node
			DependsOn                                      yaml.Node `yaml:"depends_on"`
		}
		if fields[i+1].Decode(&spec) != nil {
			notes = append(notes, fmt.Sprintf("%s could not be read in %s, so this service is missing.", sanitizeServiceName(fields[i].Value), file))
			continue
		}
		for _, node := range []*yaml.Node{&spec.Build, &spec.Command, &spec.Entrypoint, &spec.Ports, &spec.Environment, &spec.DependsOn} {
			if node.Kind == yaml.AliasNode {
				*node = *node.Alias
			}
		}
		svc := composeService{name: fields[i].Value, image: spec.Image, hasBuild: spec.Build.Kind != 0, profiled: len(spec.Profiles) > 0}
		svc.plainRedis = plainRedis(fields[i+1], svc)
		for _, v := range spec.Volumes.Content {
			if v.Kind == yaml.ScalarNode {
				svc.volumes = append(svc.volumes, v.Value)
			}
		}
		if words, reason := composeWords(spec.Healthcheck.Test); !spec.Healthcheck.Disable && reason == "" {
			if hits := localHTTPPort.FindAllStringSubmatch(strings.Join(words, " "), 2); len(hits) == 1 {
				svc.healthPort, _ = strconv.Atoi(hits[0][1])
			}
		}
		if spec.Build.Kind == yaml.ScalarNode {
			svc.buildContext = normalizeDir(spec.Build.Value)
		} else if svc.hasBuild {
			var build struct{ Context, Dockerfile, Target string }
			if spec.Build.Decode(&build) == nil {
				svc.buildContext, svc.dockerfile, svc.target = normalizeDir(build.Context), build.Dockerfile, build.Target
			}
		}
		if devContainer(path.Join(dirOf(file), svc.buildContext, svc.dockerfile)) {
			continue
		}
		svc.entrypoint, svc.omitted = composeWords(spec.Entrypoint)
		if svc.omitted == "" {
			svc.command, svc.omitted = composeWords(spec.Command)
		}
		svc.port = publishedPort(spec.Ports)
		svc.published = svc.port != 0
		if !svc.published && svc.omitted == "" {
			words := append(slices.Clone(svc.entrypoint), svc.command...)
			if cmd := strings.Join(words, " "); commandLogin(cmd) == "" {
				svc.port = portFromCommand(cmd)
			}
		}
		for j, dep := range spec.DependsOn.Content {
			if spec.DependsOn.Kind == yaml.SequenceNode || j%2 == 0 {
				if spec.DependsOn.Kind == yaml.MappingNode {
					var rule struct{ Required *bool }
					if spec.DependsOn.Content[j+1].Decode(&rule) == nil && rule.Required != nil && !*rule.Required {
						if svc.soft == nil {
							svc.soft = map[string]bool{}
						}
						svc.soft[dep.Value] = true
						continue
					}
				}
				svc.dependsOn = append(svc.dependsOn, dep.Value)
			}
		}
		switch spec.Environment.Kind {
		case yaml.SequenceNode:
			for _, item := range spec.Environment.Content {
				name, value := envPair(item.Value)
				svc.setEnv(name, value, strings.Contains(item.Value, "="))
			}
		case yaml.MappingNode:
			// YAML applies merge keys and gives explicit values priority.
			var env map[string]*string
			if spec.Environment.Decode(&env) == nil {
				for _, name := range slices.Sorted(maps.Keys(env)) {
					if value := env[name]; value != nil {
						svc.setEnv(name, *value, true)
					} else {
						svc.setEnv(name, "", false)
					}
				}
			}
		}
		out = append(out, svc)
	}
	return out, notes
}

// Compose accepts both "80:8080" and a map with target and published.
func publishedPort(ports yaml.Node) int {
	for _, node := range ports.Content {
		value := node.Value
		if node.Kind == yaml.MappingNode {
			var port struct{ Target, Protocol string }
			if node.Decode(&port) != nil || port.Protocol != "" && port.Protocol != "tcp" {
				continue
			}
			value = port.Target
		}
		if n := containerPort(composeDefault(value)); n != 0 {
			return n
		}
	}
	return 0
}

// containerPort extracts the container side of a compose port mapping, which
// is the number the application actually binds. "8080:3000" means the
// container listens on 3000.
func containerPort(spec string) int {
	spec, protocol, _ := strings.Cut(spec, "/")
	if protocol != "" && protocol != "tcp" {
		return 0
	}
	parts := strings.Split(spec, ":")
	last := parts[len(parts)-1]
	if strings.Contains(last, "-") {
		last = strings.SplitN(last, "-", 2)[0]
	}
	n, err := strconv.Atoi(last)
	if err != nil || n <= 0 || n >= 65536 {
		return 0
	}
	return n
}

// envPair splits a compose environment list entry into its name and value.
// An entry with no equals sign passes the variable through from the host, so
// the name is known and the value is not.
func envPair(item string) (name, value string) {
	if i := strings.IndexByte(item, '='); i > 0 {
		return item[:i], strings.Trim(item[i+1:], `"'`)
	}
	if item != "" && !strings.ContainsAny(item, " \t:") {
		return item, ""
	}
	return "", ""
}

// infraImages maps the repository name of every published image detection
// treats as a store the environment provides to the kind of store it is.
//
// It is a list rather than a substring match because the images that stand
// beside a store are named after it. provectuslabs/kafka-ui, a web console,
// matched "kafka"; postgrest/postgrest, an API server, matched "postgres"; and
// each store's exporter, admin console and REST proxy did the same. A wrong
// answer here removes a real service from the manifest and writes a store in
// its place, so a name belongs in this list only when it is the store itself.
// Every name was checked against the registry that publishes it.
var infraImages = map[string]string{
	// postgres, supabase/postgres, bitnami/postgresql, postgis/postgis,
	// pgvector/pgvector and ankane/pgvector, and timescale's two images.
	"postgres": "postgres", "postgresql": "postgres", "postgis": "postgres",
	"pgvector": "postgres", "timescaledb": "postgres", "timescaledb-ha": "postgres",
	// redis, bitnami/redis, redis/redis-stack and its server-only image,
	// valkey/valkey and bitnami/valkey.
	"redis": "redis", "redis-stack": "redis", "redis-stack-server": "redis", "valkey": "redis",
	// mysql, mysql/mysql-server, mariadb, and bitnami's two.
	"mysql": "mysql", "mysql-server": "mysql", "mariadb": "mysql",
	// mongo, bitnami/mongodb, mongodb/mongodb-community-server.
	"mongo": "mongodb", "mongodb": "mongodb", "mongodb-community-server": "mongodb",
	"rabbitmq": "rabbitmq",
	// elasticsearch, docker.elastic.co's copy, opensearchproject/opensearch.
	"elasticsearch": "elasticsearch", "opensearch": "elasticsearch",
	// quay.io/minio/minio, the former minio/minio, bitnami/minio.
	"minio": "objectstore",
	// clickhouse/clickhouse-server, yandex/clickhouse-server, bitnami/clickhouse.
	"clickhouse": "clickhouse", "clickhouse-server": "clickhouse",
	// Kafka was not recognised at all, which is why a compose file running one
	// produced no finding of any kind rather than a classification that was
	// then dropped. bitnami/kafka, wurstmeister/kafka and apache/kafka share
	// a name; apache/kafka-native is the GraalVM build; cp-kafka, cp-server,
	// cp-enterprise-kafka and confluent-local are Confluent's brokers; and
	// redpandadata/redpanda is the protocol compatible one, so all of them
	// answer to the same stance.
	"kafka": "kafka", "kafka-native": "kafka", "cp-kafka": "kafka", "cp-server": "kafka",
	"cp-enterprise-kafka": "kafka", "confluent-local": "kafka", "redpanda": "kafka",
}

// infraKind recognises an image as infrastructure rather than application
// code, by its repository name: the last path segment, without the registry,
// the tag or the digest, so ghcr.io/x/postgres:16 is postgres.
func infraKind(image string) string {
	if image == "" {
		return ""
	}
	return infraImages[imageBase(image)]
}

// emulatorCloud recognises an image as a cloud emulator and names the cloud it
// answers for.
//
// A compose file running LocalStack is the strongest evidence there is that
// the application talks to AWS, stronger than a dependency name: somebody has
// already gone to the trouble of standing one up and pointing the application
// at it. It is also the thing this product exists to remove, because reaching
// an emulator that way costs an endpoint override, and the override means the
// code under test is not the code that ships.
//
// Recognising the image does two things. The emulator is not a service to
// build, which it was in danger of becoming as soon as it carried a port or a
// command; and the cloud it answers for gets its rules named rather than left
// to a refusal that says no rule matches.
func emulatorCloud(image string) (cloud, product string) {
	base := imageBase(image)
	switch {
	case strings.Contains(base, "localstack"):
		return "aws", "LocalStack"
	// moto is matched on the repository name exactly rather than by substring.
	// The other names here are distinctive enough that no unrelated image
	// contains them, but moto is four letters that sit inside ordinary words,
	// so acme/promotools was read as an AWS emulator and drafted AWS egress
	// rules for an application that never calls AWS. moto publishes under two
	// repository names: motoserver/moto on Docker Hub, and
	// ghcr.io/getmoto/motoserver.
	case base == "moto", base == "motoserver":
		return "aws", "moto"
	case strings.Contains(base, "elasticmq"):
		return "aws", "ElasticMQ"
	case strings.Contains(base, "azurite"):
		return "azure", "Azurite"
	case strings.Contains(base, "fake-gcs-server"):
		return "gcp", "fake-gcs-server"
	case strings.Contains(base, "pubsub-emulator"), strings.Contains(base, "gcloud-pubsub"):
		return "gcp", "the Pub/Sub emulator"
	}
	return "", ""
}

// imageBase strips a registry prefix, a tag and a digest so that
// ghcr.io/x/localstack:3.4 and localstack/localstack@sha256:... both match.
func imageBase(image string) string {
	base := strings.ToLower(image)
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	base = strings.SplitN(base, ":", 2)[0]
	base = strings.SplitN(base, "@", 2)[0]
	return base
}

func isInfraName(name string) bool {
	switch strings.ToLower(name) {
	case "db", "database", "postgres", "postgresql", "pg", "redis", "cache",
		"mysql", "mongo", "mongodb", "rabbitmq", "queue", "elasticsearch", "minio",
		"clickhouse", "kafka", "redpanda", "opensearch", "valkey",
		"localstack", "azurite", "elasticmq", "moto", "pubsub", "fake-gcs-server":
		return true
	}
	return false
}

// ProcfileAnalyzer reads a Procfile, which names processes directly.
type ProcfileAnalyzer struct{}

// Name identifies the analyzer.
func (*ProcfileAnalyzer) Name() string { return "procfile" }

// Analyze reports one service per Procfile entry.
func (a *ProcfileAnalyzer) Analyze(_ context.Context, r *Repo) ([]Finding, error) {
	var out []Finding
	for _, p := range r.Glob("Procfile", "Procfile.dev") {
		body, ok := r.ReadString(p)
		if !ok {
			continue
		}
		dir := dirOf(p)
		for _, lineText := range strings.Split(body, "\n") {
			trimmed := strings.TrimSpace(lineText)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			i := strings.IndexByte(trimmed, ':')
			if i <= 0 {
				continue
			}
			procName := strings.TrimSpace(trimmed[:i])
			command := strings.TrimSpace(trimmed[i+1:])
			if command == "" {
				continue
			}
			if command == "vendor/bin/heroku-php-apache2" && dir == "" && readyPHP(r) {
				command = "apache2-foreground"
			}
			name := sanitizeServiceName(procName)
			// An explicit listener is stronger than a process name.
			port := portFromCommand(command)
			kind := "worker"
			if procName == "web" || port != 0 {
				kind = "web"
			}
			if procName == "release" {
				out = append(out, Finding{
					Kind: KindMigration, Subject: sanitizeServiceName(baseNameFor(dir, r)),
					Value: command, Confidence: High, Evidence: p,
					Detail: "The Procfile release phase runs before a deploy, which is where migrations go.",
				})
				continue
			}
			out = append(out,
				Finding{Kind: KindService, Subject: name, Value: kind,
					Confidence: High, Evidence: p,
					Detail: fmt.Sprintf("%s declares the process %s.", p, procName),
					Extra:  map[string]string{"dir": dir, "name_from": "procfile"}},
				Finding{Kind: KindCommand, Subject: name, Value: command,
					Confidence: High, Evidence: p},
			)
			if port != 0 {
				out = append(out, Finding{
					Kind: KindPort, Subject: name, Value: strconv.Itoa(port),
					Confidence: High, Evidence: p,
				})
			}
		}
	}
	return out, nil
}

func portFromCommand(cmd string) int {
	// A client names the port it connects to. A worker can also use
	// the short flag for its pool. Neither declares a listener.
	if words := strings.Fields(cmd); len(words) > 0 {
		switch path.Base(words[0]) {
		case "echo", "printf", "curl", "wget", "psql", "pg_isready", "mysql", "redis-cli", "ssh", "scp", "celery":
			return 0
		}
	}
	if m := portFlagRe.FindStringSubmatch(cmd); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n < 65536 {
			return n
		}
	}
	return 0
}

func readyPHP(r *Repo) bool {
	if !r.Exists("index.php") || !r.Exists("composer.json") || r.Exists("package.json") || r.Exists("Dockerfile") {
		return false
	}
	st, err := fs.Stat(r.fsys, "vendor/autoload.php")
	return err == nil && st.Mode().IsRegular()
}
