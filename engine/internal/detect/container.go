package detect

import (
	"context"
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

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
	dockerFromRe    = regexp.MustCompile(`(?i)^\s*FROM\s+(\S+)(?:\s+AS\s+(\S+))?`)
	dockerExposeRe  = regexp.MustCompile(`(?i)^\s*EXPOSE\s+(.+)$`)
	dockerCmdRe     = regexp.MustCompile(`(?i)^\s*(CMD|ENTRYPOINT)\s+(.+)$`)
	dockerWorkdirRe = regexp.MustCompile(`(?i)^\s*WORKDIR\s+(\S+)`)
	dockerCopyRe    = regexp.MustCompile(`(?i)^\s*(COPY|ADD)\s+(.+)$`)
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
	for _, p := range r.Glob(dockerfileNames...) {
		// A Dockerfile inside a test or example directory describes something
		// other than the application.
		if isExamplePath(p) || helperFolder.MatchString(p) {
			continue
		}
		body, ok := r.ReadString(p)
		if !ok {
			continue
		}
		dir := dirOf(p)
		name := sanitizeServiceName(baseNameFor(dir, r))

		df := parseDockerfile(body)
		inDir, ambiguous, why := contextFor(dir, df.copySources, r)
		extra := map[string]string{
			"dir":        dir,
			"dockerfile": p,
			"target":     df.finalStage,
			"base":       df.finalBase,
		}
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
		if df.command != "" || len(df.ports) > 0 {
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
		for _, port := range df.ports {
			if port == 443 && slices.Contains(df.ports, 80) {
				continue
			}
			out = append(out, Finding{
				Kind: KindPort, Subject: name, Value: strconv.Itoa(port),
				Confidence: High, Evidence: p,
				Detail: fmt.Sprintf("%s exposes port %d.", p, port),
			})
		}
		if df.command != "" {
			var commandInfo map[string]string
			if df.nativeCommand {
				commandInfo = map[string]string{"native": "yes"}
			}
			out = append(out, Finding{
				Kind: KindCommand, Subject: name, Value: df.command, Extra: commandInfo,
				Confidence: High, Evidence: p,
			})
		}
	}
	return out, nil
}

type dockerfileInfo struct {
	stages        []string
	finalStage    string
	finalBase     string
	ports         []int
	command       string
	nativeCommand bool
	workdir       string
	// copySources are the paths COPY and ADD read out of the build context.
	// They are the only statement a Dockerfile makes about which directory it
	// expects to be built from. A copy from an earlier stage is excluded,
	// because it reads from the image rather than from the context.
	copySources []string
}

// parseDockerfile reads the instructions detection cares about. It is not a
// full Dockerfile parser and does not need to be: it reads four instructions,
// tolerates everything else, and never evaluates anything.
func parseDockerfile(body string) dockerfileInfo {
	var info dockerfileInfo
	seenPorts := map[int]bool{}
	var entrypoint, cmd string
	type start struct {
		entry, cmd string
		native     bool
	}
	stages := map[string]start{}
	var ports = map[string]string{}

	for _, raw := range logicalLines(body) {
		if m := dockerFromRe.FindStringSubmatch(raw); m != nil {
			if info.finalStage != "" {
				stages[strings.ToLower(info.finalStage)] = start{entrypoint, cmd, info.nativeCommand}
			}
			base := stages[strings.ToLower(m[1])]
			entrypoint, cmd, info.nativeCommand = base.entry, base.cmd, base.native
			clear(ports)
			info.finalBase = m[1]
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
				numText := strings.SplitN(f, "/", 2)[0]
				if strings.HasPrefix(numText, "$") {
					numText = ports[strings.Trim(numText, "${}")]
				}
				if n, err := strconv.Atoi(numText); err == nil && n > 0 && n < 65536 && !seenPorts[n] {
					seenPorts[n] = true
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
			text := normalizeDockerArgs(m[2])
			if strings.EqualFold(m[1], "ENTRYPOINT") {
				entrypoint = text
			} else {
				cmd = text
				info.nativeCommand = strings.HasPrefix(strings.TrimSpace(m[2]), "(")
			}
		}
	}
	// An image with both runs the entrypoint with the command as arguments,
	// which is the semantics the runtime has to reproduce.
	switch {
	case entrypoint != "" && cmd != "":
		info.command = entrypoint + " " + cmd
	case entrypoint != "":
		info.command = entrypoint
	default:
		info.command = cmd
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

// normalizeDockerArgs turns the array form into a command line for a shell, and
// leaves the shell form as it is.
func normalizeDockerArgs(s string) string {
	parts, ok := dockerArray(s)
	if !ok {
		return strings.TrimSpace(s)
	}
	for i, p := range parts {
		if p == "" || strings.ContainsAny(p, " \t\n\"'`$&|;<>()*?[]{}#~!\\") {
			parts[i] = "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
		}
	}
	return strings.Join(parts, " ")
}

// composeArgs is the same for Compose, which fills in $NAME and writes $$ for a
// dollar sign.
func composeArgs(s string) string {
	parts, ok := dockerArray(s)
	if !ok {
		return strings.TrimSpace(s)
	}
	for i, p := range parts {
		if p == "" || strings.ContainsAny(p, " \t\n\"'`&|;<>()*?[]#~!\\") || strings.Contains(p, "$$") {
			parts[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", "$$", `\$`).Replace(p) + `"`
		}
	}
	return strings.Join(parts, " ")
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

func isExamplePath(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "test", "tests", "testdata", "example", "examples", "fixtures",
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
		services := parseCompose(body)

		// The services this file hands to the environment instead of the
		// manifest: emulators and stores. A dependency on one of them is
		// satisfied by the environment and must not reach depends_on, where it
		// would name a service the manifest never declares. It is decided by
		// what the service runs, because the name says nothing: Confluent's
		// compose files call their broker "broker".
		declared := map[string]bool{}
		provided := map[string]bool{}
		for _, svc := range services {
			declared[svc.name] = true
			if cloud, _ := emulatorCloud(svc.image); cloud != "" || infraKind(svc.image) != "" {
				provided[svc.name] = true
			}
		}

		for _, svc := range services {
			name := sanitizeServiceName(svc.name)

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
					out = append(out, own.publishedBuild(r, name, kind, p, svc.image, detail)...)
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
				if svc.hasBuild && svc.dockerfile == "" && helperFolder.MatchString(path.Join(dirOf(p), svc.buildContext, "Dockerfile")) {
					svc.dockerfile = "Dockerfile"
				}
				if svc.dockerfile != "" && showable(svc.dockerfile) {
					context := normalizeDir(path.Join(dirOf(p), svc.buildContext))
					file := path.Join(context, svc.dockerfile)
					if r.Exists(file) && !strings.HasPrefix(file, "../") && !strings.HasPrefix(context, "..") {
						svc.buildContext = dirOf(file)
						out = append(out, Finding{Kind: KindBuild, Subject: name, Value: "dockerfile", Confidence: High, Evidence: p, Extra: map[string]string{"dockerfile": file, "dir": svc.buildContext, "context": context}})
						if svc.port == 0 {
							body, _ := r.ReadString(file)
							df := parseDockerfile(body)
							if len(df.ports) == 1 {
								svc.port = df.ports[0]
							}
						}
					}
				}
				out = append(out, Finding{
					Kind: KindService, Subject: name, Value: "web",
					Confidence: conf, Evidence: p, Detail: detail,
					Extra: map[string]string{"dir": svc.buildContext, "name_from": "compose"},
				})
			}
			out = append(out, svc.details(name, p, declared, provided)...)
		}
	}
	return out, nil
}

type composeService struct {
	name         string
	image        string
	buildContext string
	dockerfile   string
	// hasBuild records that the service declares build at all. buildContext
	// cannot say so, because `build: .` leaves it empty exactly as a service
	// with no build key does.
	hasBuild   bool
	port       int
	inlinePort int
	command    string
	dependsOn  []string
	envNames   []string
	// envValues holds the values as well as the names, for the handful of
	// variables whose value is the finding. LocalStack's SERVICES is the
	// case this exists for: it names the AWS services the application uses,
	// declared by the developer, and it is better evidence than a dependency
	// list because it is what they configured rather than what they installed.
	envValues map[string]string
}

// Compose commands are committed with the draft. Do not repeat login flags.
var loginArgument = regexp.MustCompile(`(?i)authorization:\s*|--proxy-user\b|\bcurl\s+-[a-z]*u|[?&](?:password|token)=`)
var scopedPackage = regexp.MustCompile(`(^|\s)@[\w.-]+/[\w.-]+\b`)

const secretName = `(?:[a-z0-9]+[-_])*(?:password|passwd|token|secret|api[-_]?key|private[-_]?key|access[-_]?key|requirepass)`

// secretArgument is a named login followed by a value. A plain variable is no
// value, but a variable with a default carries one.
var secretArgument = regexp.MustCompile(`(?i)(?:(?:--|(?:^|[\s"'])-)(` + secretName + `)["']?[=\s]|(?:^|[\s"'])(` + secretName + `)=)["'\s]*(?:[^\s"'$]|\$\{\w+:?-[^}])`)

// safeCommand returns the command, or the name of the login that it carries. It
// is left out whole. Cutting the value out needs a shell's reading of quotes,
// and a mistake there puts the value in a file that people commit.
func safeCommand(cmd string) (string, string) {
	decoded, err := url.QueryUnescape(cmd)
	if err != nil {
		decoded = cmd
	}
	// A quote inside a quoted word is written with a backslash.
	for _, c := range []string{decoded, strings.ReplaceAll(decoded, `\`, "")} {
		if m := secretArgument.FindStringSubmatch(c); m != nil {
			return "", m[1] + m[2]
		}
		if loginArgument.MatchString(c) {
			return "", "login"
		}
	}
	if !showable(scopedPackage.ReplaceAllString(cmd, " pkg")) {
		return "", "login"
	}
	return cmd, ""
}

// details are the findings about one service that do not depend on where its
// image comes from: its port, command, dependencies and variables.
func (svc *composeService) details(name, p string, declared, provided map[string]bool) []Finding {
	var out []Finding
	if svc.port != 0 {
		out = append(out, Finding{
			Kind: KindPort, Subject: name, Value: strconv.Itoa(svc.port),
			Confidence: High, Evidence: p,
			Detail: fmt.Sprintf("%s publishes container port %d.", p, svc.port),
		})
	}
	command, omitted := safeCommand(svc.command)
	if omitted != "" {
		out = append(out, Finding{Kind: KindNote, Subject: name + ".withheld", Evidence: p, Detail: fmt.Sprintf("%s: omitted %s from the command in %s because it can contain a credential.", name, omitted, p)})
	}
	if command != "" {
		out = append(out, Finding{
			Kind: KindCommand, Subject: name, Value: command,
			Confidence: High, Evidence: p,
		})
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
		out = append(out, Finding{
			Kind: KindEnvVar, Subject: e, Value: name,
			Confidence: High, Evidence: p,
			Detail: fmt.Sprintf("%s passes %s to %s.", p, e, svc.name),
		})
	}
	return out
}

// setEnv records one compose environment entry, name and value.
func (c *composeService) setEnv(name, value string) {
	if name == "" {
		return
	}
	c.envNames = append(c.envNames, name)
	if value == "" {
		return
	}
	if c.envValues == nil {
		c.envValues = map[string]string{}
	}
	if _, exists := c.envValues[name]; !exists {
		c.envValues[name] = value
	}
}

// parseCompose reads the fields detection needs with an indentation aware
// scanner rather than a YAML library.
//
// The reason is not to avoid a dependency: it is that compose files in the
// wild use anchors, extends, profiles, and merge keys that a strict decoder
// rejects outright. A tolerant reader that extracts four fields and ignores
// everything it does not understand gets useful results from files a strict
// one refuses entirely, and detection is allowed to be approximate in a way
// that manifest parsing is not.
func parseCompose(body string) []composeService {
	var out []composeService
	var cur *composeService
	inServices := false
	serviceIndent := -1
	section := ""

	for _, raw := range strings.Split(body, "\n") {
		lineText := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(lineText)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(lineText) - len(strings.TrimLeft(lineText, " "))

		if indent == 0 {
			inServices = strings.HasPrefix(trimmed, "services:")
			if cur != nil {
				out = append(out, *cur)
				cur = nil
			}
			continue
		}
		if !inServices {
			continue
		}
		if serviceIndent < 0 || indent == serviceIndent {
			if strings.HasSuffix(trimmed, ":") && !strings.Contains(trimmed, " ") {
				if cur != nil {
					out = append(out, *cur)
				}
				serviceIndent = indent
				cur = &composeService{name: strings.TrimSuffix(trimmed, ":")}
				section = ""
				continue
			}
		}
		if cur == nil {
			continue
		}

		key, value := splitYAMLPair(trimmed)
		switch {
		case key == "image":
			cur.image = plainText(value)
			section = ""
		case key == "command":
			cur.command = composeArgs(plainText(value))

			section = ""
		case key == "build":
			cur.hasBuild = true
			if strings.HasPrefix(value, "{") {
				var spec struct{ Context, Dockerfile string }
				if yaml.Unmarshal([]byte(value), &spec) == nil {
					cur.buildContext = normalizeDir(spec.Context)
					cur.dockerfile = spec.Dockerfile
				}
			} else if value != "" && value != "." {
				cur.buildContext = strings.Trim(value, `"'`)
			}
			section = "build"
		case key == "dockerfile" && section == "build":
			cur.dockerfile = plainText(value)
		case key == "context" && section == "build":
			cur.buildContext = strings.Trim(value, `"'`)
		case key == "ports":
			section = "ports"
			var ports []string
			if strings.HasPrefix(value, "[") && yaml.Unmarshal([]byte(value), &ports) == nil && len(ports) > 0 {
				cur.inlinePort = containerPort(ports[0])
			}
		case key == "depends_on":
			section = "depends_on"
		case key == "environment":
			section = "environment"
		case strings.HasPrefix(trimmed, "-"):
			item := strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "-")), `"'`)
			switch section {
			case "ports":
				if p := containerPort(withoutComment(item)); p != 0 && cur.port == 0 {
					cur.port = p
				}
			case "depends_on":
				cur.dependsOn = append(cur.dependsOn, strings.TrimSuffix(item, ":"))
			case "environment":
				cur.setEnv(envPair(item))
			}
		case section == "depends_on" && strings.HasSuffix(trimmed, ":"):
			cur.dependsOn = append(cur.dependsOn, strings.TrimSuffix(trimmed, ":"))
		case section == "environment" && key != "":
			cur.setEnv(key, strings.Trim(value, `"'`))
		default:
			if key != "" {
				section = ""
			}
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	for i := range out {
		if out[i].hasBuild && out[i].port == 0 {
			out[i].port = out[i].inlinePort
		}
	}
	return out
}

func splitYAMLPair(s string) (key, value string) {
	i := strings.IndexByte(s, ':')
	if i < 0 {
		return "", ""
	}
	return strings.TrimSpace(s[:i]), withoutComment(strings.TrimSpace(s[i+1:]))
}

// withoutComment cuts a comment behind a value. A # starts one after a space. It
// starts none inside a value that is quoted or in brackets, and there a \" or a
// doubled ' does not end the quotes.
func withoutComment(value string) string {
	var quote byte
	depth := 0
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case quote == '"' && c == '\\':
			i++
		case quote == '\'' && c == quote && i+1 < len(value) && value[i+1] == quote:
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case (c == '"' || c == '\'') && (i == 0 || depth > 0):
			// Inside plain text a quote is an ordinary character to YAML.
			quote = c
		case c == '[' && (i == 0 || depth > 0):
			depth++
		case c == ']' && depth > 0:
			depth--
		case c == '#' && depth == 0 && (i == 0 || value[i-1] == ' ' || value[i-1] == '\t'):
			return strings.TrimSpace(value[:i])
		}
	}
	return value
}

// plainText is a value without its quotes, as YAML reads it.
func plainText(value string) string {
	var text string
	if value != "" && (value[0] == '"' || value[0] == '\'') && yaml.Unmarshal([]byte(value), &text) == nil {
		return text
	}
	return strings.Trim(value, `"'`)
}

// containerPort extracts the container side of a compose port mapping, which
// is the number the application actually binds. "8080:3000" means the
// container listens on 3000.
func containerPort(spec string) int {
	spec = strings.SplitN(spec, "/", 2)[0] // drop /tcp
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
			// Heroku's convention: the process named web receives traffic and
			// everything else does not.
			kind := "worker"
			if procName == "web" {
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
			if port := portFromCommand(command); port != 0 {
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
	if m := portFlagRe.FindStringSubmatch(cmd); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n < 65536 {
			return n
		}
	}
	return 0
}

// unusedPathHelper keeps the path import honest if the analyzer set changes.
var _ = path.Base

func readyPHP(r *Repo) bool {
	if !r.Exists("index.php") || !r.Exists("composer.json") || r.Exists("package.json") || r.Exists("Dockerfile") {
		return false
	}
	st, err := fs.Stat(r.fsys, "vendor/autoload.php")
	return err == nil && st.Mode().IsRegular()
}
