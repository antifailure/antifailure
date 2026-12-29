package detect

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Merge turns findings into a manifest draft and a list of questions.
//
// The rule that shapes it: a finding at high confidence goes into the draft
// silently, and anything below that becomes a question. The alternative,
// guessing quietly, produces a manifest the user has to audit rather than
// read, and the whole point of af init is that its output is trustworthy
// enough to commit.
//
// When two analyzers disagree, the stronger evidence wins and the
// disagreement becomes a question, because a conflict is exactly the case
// where a silent choice is most likely to be wrong.
func Merge(findings []Finding, root string) (*schema.Manifest, []Question, Proposals) {
	return merge(findings, root, draftFiles{})
}

// Let the build choose the language. A package under a Go module can
// otherwise get an npm command in an image that holds only a Go program.
type draftFiles struct {
	repo   *Repo
	ignore *build.Ignore
}

func (f draftFiles) Has(name string) bool {
	if f.ignore != nil {
		if drop, _ := f.ignore.Excluded(name, false); drop {
			return false
		}
	}
	return f.repo.Exists(name)
}

func (f draftFiles) Read(name string) ([]byte, bool) {
	if !f.Has(name) {
		return nil, false
	}
	return f.repo.Read(name)
}

func merge(findings []Finding, root string, files draftFiles) (*schema.Manifest, []Question, Proposals) {
	m := &schema.Manifest{
		Version: schema.ManifestVersion,
		Name:    sanitizeServiceName(rootName(root)),
	}
	var questions []Question
	var proposals Proposals

	// The services are drafted from the application's own findings. Everything
	// else still reads all of them: a host an example calls is worth a rule.
	own, aside := setAsideExamples(findings)
	byName := map[string]*candidate{}
	// Numbered SQL alone is not a reason to run psql against a SQLite app.
	postgres := hasPostgresFinding(findings)
	if !postgres && slices.ContainsFunc(own, func(f Finding) bool {
		return f.Kind == KindDatabase && f.Subject == "sqlite" && !isExamplePath(f.Evidence)
	}) {
		m.Database = &schema.Database{Provider: schema.DBNone}
		own = slices.DeleteFunc(slices.Clone(own), func(f Finding) bool {
			return f.Kind == KindMigration && f.Extra["tool"] == "sql"
		})
	} else {
		m.Database = mergeDatabase(findings, &questions)
	}
	services, published, silent, unapplied := mergeServices(own, &questions, files, byName)
	m.Services = services
	proposals.Published = published
	proposals.LeftOut = append(aside, silent...)
	proposals.Unapplied = unapplied

	// A store beside the primary, with the stance detection proposes for it.
	// Only the ones this build can bring up reach the draft; the rest are
	// returned so af init can name them, because a manifest declaring an
	// engine no provider serves is a manifest af up refuses, and af init
	// promises the opposite.
	proposals.Datastores, m.Datastores = mergeDatastores(findings, postgres)
	m.Egress, proposals.Emulators = mergeEgress(findings, policy.ManifestScopes(m), m.Database.Provider)
	m.Personas = defaultPersonas(findings)
	m.Auth = mergeAuth(findings)
	if !m.HasPostgres() {
		// The SQL account adapters and the empty schema check both need Postgres.
		m.Auth = nil
		for i := range m.Personas {
			m.Personas[i].Login = schema.LoginNone
		}
		for i := range services {
			services[i].CreateIfEmpty = ""
		}
	}
	m.Workflows = suggestedWorkflows(findings)
	m.Infrastructure = mergeInfrastructure(findings)

	// Checks come after the services, because whether a draft carries them
	// depends on whether it has a web service. A draft with checks and no
	// services is checks-only, and then nothing that needs an environment may
	// stay in it.
	m.Checks, proposals.Checks = mergeChecks(findings, services)
	if len(m.Services) == 0 && len(m.Checks) > 0 {
		questions = clearEnvironment(m, questions)
	}

	// Sorted so that two runs over the same tree produce byte identical YAML.
	sort.SliceStable(services, func(i, j int) bool {
		// Web services first, since they are what a reader looks for.
		if (services[i].Kind == schema.ServiceWeb) != (services[j].Kind == schema.ServiceWeb) {
			return services[i].Kind == schema.ServiceWeb
		}
		if services[i].Kind == schema.ServiceWeb {
			if a, b := fromImage(services[i]), fromImage(services[j]); a != b {
				return !a
			}
			if a, b := rootDockerfile(services[i]), rootDockerfile(services[j]); a != b {
				return a
			}
			if a, b := byName[services[i].Name].publishedPort, byName[services[j].Name].publishedPort; a != b {
				return a
			}
			if a, b := byName[services[i].Name].imagePort, byName[services[j].Name].imagePort; a != b {
				return a
			}
		}
		if a, b := developmentService(services[i]), developmentService(services[j]); a != b {
			return !a
		}
		return services[i].Name < services[j].Name
	})
	// The checkout directory is whatever the developer happened to clone into,
	// and it is often not the application's name at all. A framework backed
	// service name comes from the package itself, so it is what a reader will
	// recognise.
	if name := primaryServiceName(findings, services); name != "" {
		m.Name = name
	}

	proposals.hosts = map[string][]string{}
	for name, c := range byName {
		if len(c.hosts) > 0 {
			proposals.hosts[name] = c.hosts
		}
	}

	// The env block belongs to the first web service, and only once personas and
	// egress are settled: the admin address and the sandbox credentials come from
	// them. A manifest with no web service has no service to hold the block.
	if i := firstWebService(m.Services); i >= 0 {
		mainFindings := slices.DeleteFunc(slices.Clone(findings), func(f Finding) bool {
			return f.Analyzer == "compose" && f.Kind == KindEnvVar && !redisKey.MatchString(f.Subject) && !slices.Contains(byName[m.Services[i].Name].origins, composeOrigin{f.Value, f.Evidence})
		})
		m.Services[i].Env, proposals.Env = draftEnv(mainFindings, m)
		wireRedis(own, m, &proposals, byName)
	}
	if files.repo != nil {
		draftSettings(files.repo, m, byName, &proposals, &questions)
	}
	sort.SliceStable(questions, func(i, j int) bool { return questions[i].ID < questions[j].ID })
	markOptional(m.Services, proposals.hosts)
	return m, questions, proposals
}

func fromImage(s schema.Service) bool {
	return s.Build != nil && s.Build.Image != ""
}

func rootDockerfile(s schema.Service) bool {
	return s.Build != nil && s.Build.Strategy == schema.BuildDockerfile && serviceBuild(s).Dockerfile == "Dockerfile"
}

// A worker can use the Dockerfile in its directory without naming it.
func serviceBuild(s schema.Service) schema.Build {
	var b schema.Build
	if s.Build != nil {
		b = *s.Build
	}
	if b.Dockerfile == "" {
		b.Dockerfile = path.Join(s.Path, "Dockerfile")
	}
	b.Dockerfile = path.Clean(b.Dockerfile)
	return b
}

func sameBuild(a, b schema.Service) bool {
	if b.IsHTTPCron() {
		return false
	}
	x, y := serviceBuild(a), serviceBuild(b)
	if x.Image != "" || y.Image != "" {
		return x.Image == y.Image
	}
	return x.Dockerfile == y.Dockerfile && x.Target == y.Target &&
		normalizeDir(x.Context) == normalizeDir(y.Context) && maps.Equal(x.Args, y.Args)
}

// MarkOptional checks the final list after answers can change the
// first web service, a build, or the services it needs.
func (r *Result) MarkOptional() { markOptional(r.Draft.Services, r.hosts) }

// A worker that shares the app's build can need services of its own.
func markOptional(services []schema.Service, hosts map[string][]string) {
	i := firstWebService(services)
	if i < 0 {
		return
	}
	main := services[i]
	needed := map[string]bool{}
	todo := []string{main.Name}
	deps := map[string][]string{}
	for _, s := range services {
		deps[s.Name] = slices.Clone(s.DependsOn)
		// Compose may call a dependency optional while still pointing
		// the app at it. Follow the final settings after defaults and answers.
		for _, v := range s.Env {
			if host := schema.AddressHost(v.Value); host != "" {
				deps[s.Name] = appendUnique(deps[s.Name], host)
			}
		}
		if fromImage(main) && !fromImage(s) && !s.IsHTTPCron() {
			todo = append(todo, s.Name)
		}
		// Compose can run a separate job with the same image and its own
		// arguments. Only a dependency or migration makes that job essential.
		separate := s.Kind == schema.ServiceWorker && len(s.Args) > 0 && s.Migrate == ""
		if !separate && (s.Kind == schema.ServiceWorker || s.Kind == schema.ServiceCron) && sameBuild(main, s) {
			todo = append(todo, s.Name)
		}
	}
	for len(todo) > 0 {
		name := todo[0]
		todo = todo[1:]
		if !needed[name] {
			needed[name] = true
			todo = append(todo, deps[name]...)
			todo = append(todo, hosts[name]...)
		}
	}
	for j := range services {
		services[j].Optional = !needed[services[j].Name]
	}
}

// firstWebService returns the index of the first web service, or -1.
func firstWebService(services []schema.Service) int {
	for i, s := range services {
		if s.Kind == schema.ServiceWeb {
			return i
		}
	}
	return -1
}

// Proposals are the things detection found and could not simply write into the
// manifest.
//
// They are separate from the draft because each one needs a sentence rather
// than a line: a datastore this build has no provider for would make a
// manifest af up refuses, and an emulator is evidence about the manifest
// rather than a part of it. Before this existed both were dropped on the
// floor by Merge, which is why a compose file running ClickHouse and
// LocalStack produced a manifest that mentioned neither.
type Proposals struct {
	hosts map[string][]string
	// Datastores are the stores found beside the primary database, both the
	// ones written into the draft and the ones this build cannot bring up.
	Datastores []ProposedDatastore
	// Emulators are the cloud emulators the repository runs in its own
	// compose file, and the rules each one produced.
	Emulators []DetectedEmulator
	// Checks are every check detection found, and whether the draft carries it.
	Checks []ProposedCheck
	// Env says what the draft did with each variable the code reads, and why.
	// The entries themselves are written into the first web service.
	Env []EnvDecision
	// Published are the services whose compose file runs an image this
	// repository publishes, and which the draft builds from the checkout.
	Published []PublishedImage
	// LeftOut are the programs detection found and did not draft as services.
	LeftOut []LeftOutService
	// Unapplied says, one sentence each, which SQL migrations no service in the
	// draft runs.
	Unapplied []string
}

// LeftOutService is a program in the repository that the draft does not run.
type LeftOutService struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
	Why  string `json:"why"`
}

// Why a program was left out. The summary groups by these sentences.
const (
	leftOutExample = "in a folder for examples, docs or tests"
	leftOutSilent  = "nothing in the code waits for requests"
)

// serviceKinds are the findings that become services.
var serviceKinds = map[Kind]bool{
	KindService: true, KindFramework: true, KindPort: true, KindCommand: true,
	KindWorker: true, KindCron: true, KindMigration: true, KindBuild: true,
}

// setAsideExamples takes the examples, documentation and tests out of what the
// services are drafted from, and names each one it took out.
//
// They were services of their own before, so a repository with an examples
// folder was asked for the port of every example, and af up would have built
// them all. A repository that holds nothing else keeps them: there the example
// is the application.
func setAsideExamples(findings []Finding) ([]Finding, []LeftOutService) {
	where := func(f Finding) string {
		if d := f.Extra["dir"]; d != "" {
			return d
		}
		return f.Evidence
	}
	application := false
	for _, f := range OfKind(findings, KindService) {
		if !isExamplePath(where(f)) && f.Extra["listens"] != "no" {
			application = true
			break
		}
	}
	if !application {
		return findings, nil
	}
	own := make([]Finding, 0, len(findings))
	var out []LeftOutService
	seen := map[string]bool{}
	for _, f := range findings {
		if !serviceKinds[f.Kind] || !isExamplePath(where(f)) {
			own = append(own, f)
			continue
		}
		if key := f.Subject + "\x00" + f.Extra["dir"]; f.Kind == KindService && !seen[key] {
			seen[key] = true
			out = append(out, LeftOutService{Name: f.Subject, Dir: normalizeDir(f.Extra["dir"]), Why: leftOutExample})
		}
	}
	return own, out
}

// leaveOutSilent takes out the Go programs that nothing can send a request to,
// which are the repository's command line tools, and names each one.
//
// A program somebody declared elsewhere stays, because a Dockerfile, a compose
// file or a Procfile says it runs. When every service is such a program they all stay: something has to be the
// application, and the reader sees the list.
func leaveOutSilent(byName map[string]*candidate, order []string) ([]string, []LeftOutService) {
	silent := func(c *candidate) bool {
		return c.silent && c.build == nil
	}
	others := false
	for _, name := range order {
		if c := byName[name]; len(c.declaredBy) > 0 && !silent(c) {
			others = true
			break
		}
	}
	if !others {
		return order, nil
	}
	kept := make([]string, 0, len(order))
	var out []LeftOutService
	for _, name := range order {
		if c := byName[name]; silent(c) {
			out = append(out, LeftOutService{Name: c.name, Dir: normalizeDir(c.dir), Why: leftOutSilent})
			continue
		}
		kept = append(kept, name)
	}
	return kept, out
}

// hasPostgresFinding reports whether anything in the repository said Postgres.
//
// It is what tells a Mongo that IS the application's database apart from a
// Mongo sitting beside a Postgres as a second store. mergeDatabase already
// asks about the first case by name, and proposing a stance for it as well
// would be one fact stated twice in two vocabularies.
func hasPostgresFinding(findings []Finding) bool {
	for _, f := range OfKind(findings, KindDatabase) {
		if f.Subject == "postgres" {
			return true
		}
	}
	return false
}

// primaryServiceName picks the name the application should carry: the first
// web service that a framework analyzer recognised, since that is the one
// whose package name a person would use.
func primaryServiceName(findings []Finding, services []schema.Service) string {
	framework := map[string]bool{}
	for _, f := range OfKind(findings, KindFramework) {
		framework[f.Subject] = true
	}
	for _, s := range services {
		if s.Kind == schema.ServiceWeb && !fromImage(s) && framework[s.Name] {
			return s.Name
		}
	}
	for _, s := range services {
		if s.Kind == schema.ServiceWeb && !fromImage(s) {
			return s.Name
		}
	}
	return ""
}

// candidate accumulates every finding about one service before it becomes one.
type candidate struct {
	recipes         []namedRelease
	name            string
	kind            schema.ServiceKind
	dir             string
	framework       string
	port            int
	portConf        Confidence
	command         string
	cmdConf         Confidence
	cmdEvidence     string
	compose         *Finding
	origins         []composeOrigin
	buildSource     string
	nodeStart       bool
	imageStart      bool
	omitStart       bool
	publishedTarget string
	migrate         string
	// sqlDir is the folder a guessed psql command was made from, and sqlFiles
	// how many files it holds. Both are empty for a migration tool.
	sqlDir   string
	sqlFiles string
	// silent is a Go program in which nothing waits for requests.
	silent        bool
	build         *schema.Build
	schedule      string
	cronPath      string
	cronMethod    string
	cronDir       string
	dependsOn     []string
	hosts         []string
	publishedPort bool
	imagePort     bool
	buildOnly     bool
	evidence      []string
	ports         []Finding
	portOptions   []string
	portReasons   []string
	// declaredBy is the set of analyzers that declared this candidate a
	// service. It is what tells one source describing two services apart from
	// two sources describing one, which coalesce turns on.
	declaredBy map[string]bool
	// nameRank is how much the name is worth as an identity, from the source
	// that produced it. See nameRankOf.
	nameRank int
	// contextWhy explains which directory the Dockerfile is built from, and
	// contextAmbiguous holds the directory when the evidence does not settle
	// it, so the caller asks instead of choosing.
	contextWhy       string
	contextAmbiguous string
	// contextDefault is the answer an unattended run takes, which is not
	// always the directory. See detect.contextFor.
	contextDefault string
	// published is the image a compose file runs for this service although the
	// repository builds it, publishedWhy is the evidence, and publishedAsk is
	// set when the evidence is not proof. See ownimage.go.
	published    string
	publishedWhy string
	publishedAsk bool
}

func mergeServices(findings []Finding, questions *[]Question, files draftFiles, byName map[string]*candidate) (
	[]schema.Service, []PublishedImage, []LeftOutService, []string,
) {
	order := []string{}

	get := func(name string) *candidate {
		if c, ok := byName[name]; ok {
			return c
		}
		c := &candidate{
			name:       name,
			kind:       schema.ServiceWeb,
			declaredBy: map[string]bool{},
		}
		byName[name] = c
		order = append(order, name)
		return c
	}

	// declare records that an analyzer says this candidate is a service, and
	// where the name it used came from.
	declare := func(c *candidate, f Finding) {
		c.declaredBy[f.Analyzer] = true
		if r := nameRankOf(f.Extra["name_from"]); r > c.nameRank {
			c.nameRank = r
		}
	}

	for _, f := range findings {
		switch f.Kind {
		case KindService:
			c := get(f.Subject)
			if f.Analyzer == "compose" {
				c.origins = append(c.origins, composeOrigin{f.Subject, f.Evidence})
				c.recipes = append(c.recipes, f.recipes...)
			}
			// One source that says it runs is enough, whichever comes first.
			c.silent = f.Extra["listens"] == "no" && (c.silent || len(c.declaredBy) == 0)
			declare(c, f)
			switch f.Value {
			case "worker":
				c.kind = schema.ServiceWorker
			case "cron":
				c.kind = schema.ServiceCron
			}
			if d := f.Extra["dir"]; d != "" && c.dir == "" {
				c.dir = d
			}
			if fw := f.Extra["framework"]; fw != "" && c.framework == "" {
				c.framework = fw
			}
			if image := f.Extra["published"]; image != "" && c.published == "" {
				c.published, c.publishedWhy = image, f.Extra["published_why"]
				c.publishedAsk = f.Extra["published_ask"] != ""
			}
			c.evidence = appendUnique(c.evidence, f.Evidence)

		case KindWorker:
			c := get(f.Subject)
			declare(c, f)
			c.kind = schema.ServiceWorker
			if f.Value != "" && c.command == "" {
				c.command, c.cmdConf, c.cmdEvidence = f.Value, f.Confidence, f.Evidence
			}
			if d := f.Extra["dir"]; d != "" && c.dir == "" {
				c.dir = d
			}
			c.evidence = appendUnique(c.evidence, f.Evidence)

		case KindCron:
			c := get(f.Subject)
			declare(c, f)
			c.kind = schema.ServiceCron
			c.schedule = f.Value
			c.cronPath = f.Extra["path"]
			c.cronMethod = f.Extra["method"]
			c.cronDir = f.Extra["dir"]
			c.evidence = appendUnique(c.evidence, f.Evidence)

		case KindFramework:
			c := get(f.Subject)
			if c.framework == "" {
				c.framework = f.Value
			}
			if d := f.Extra["dir"]; d != "" && c.dir == "" {
				c.dir = d
			}

		case KindPort:
			c := get(f.Subject)
			c.ports = append(c.ports, f)

		case KindCommand:
			c := get(f.Subject)
			if f.Analyzer == "python" && path.Ext(f.Evidence) == ".py" && files.repo != nil && !files.Has(f.Evidence) {
				continue
			}
			if f.Analyzer == "compose" {
				c.compose = &f
			} else if c.command == "" || f.Confidence > c.cmdConf {
				c.command, c.cmdConf, c.cmdEvidence = f.Value, f.Confidence, f.Evidence
			}

		case KindMigration:
			c := get(f.Subject)
			if c.dir == "" {
				c.dir = f.Extra["dir"]
			}
			if c.migrate == "" {
				c.migrate = f.Value
				if f.Extra["tool"] == "sql" {
					c.sqlDir, c.sqlFiles = f.Evidence, f.Extra["files"]
				}
			}

		case KindBuild:
			c := get(f.Subject)
			if f.Value == "dockerfile" {
				b := &schema.Build{Strategy: schema.BuildDockerfile}
				if df := f.Extra["dockerfile"]; df != "" {
					b.Dockerfile = df
				}
				if t := f.Extra["target"]; t != "" {
					b.Target = t
					if f.Extra["published_target"] != "" {
						c.publishedTarget = t
					}
				}
				if ctx := f.Extra["context"]; ctx != "" {
					b.Context = ctx
				}
				if c.build != nil && c.build.Strategy == schema.BuildImage {
					c.sameNameImage(c.build.Image)
				}
				if version := f.Extra["go_version"]; version != "" {
					b.Args = map[string]string{"GO_VERSION": version}
				}
				if c.build != nil && c.build.Strategy == schema.BuildDockerfile && !developmentBuild(c.build) && developmentBuild(b) {
					continue
				}
				c.build = b
				c.buildSource = f.Evidence
				c.imageStart = f.Extra["image_start"] != ""
				c.nodeStart = f.Extra["node_start"] != ""
				c.contextWhy = f.Extra["context_why"]
				c.contextAmbiguous = f.Extra["context_ambiguous"]
				c.contextDefault = f.Extra["context_default"]
			}
			if image := f.Extra["image"]; f.Value == "image" && image != "" {
				if c.build != nil && c.build.Strategy == schema.BuildDockerfile {
					c.sameNameImage(image)
				} else {
					c.buildSource = f.Evidence
					c.build = &schema.Build{Strategy: schema.BuildImage, Image: image}
				}
			}
			if d := f.Extra["dir"]; d != "" && c.dir == "" {
				c.dir = d
			}

		case KindNote:
			if name, ok := strings.CutSuffix(f.Subject, ".build_only"); ok && f.Analyzer == "node" {
				get(name).buildOnly = true
			}
			if name, ok := strings.CutSuffix(f.Subject, ".withheld"); ok && f.Analyzer == "compose" {
				get(name).omitStart = true
			}
			if name, ok := strings.CutSuffix(f.Subject, ".published_port"); ok {
				get(name).publishedPort = true
			}
			if name, ok := strings.CutSuffix(f.Subject, ".host"); ok {
				c := get(name)
				c.hosts = appendUnique(c.hosts, f.Value)
			}
			if strings.HasSuffix(f.Subject, ".depends_on") && f.Value != "" {
				name := strings.TrimSuffix(f.Subject, ".depends_on")
				c := get(name)
				c.dependsOn = appendUnique(c.dependsOn, f.Value)
			}
		}
	}

	// A published image without a host port can still run the server
	// declared in its directory. An explicit queue command is a separate job.
	webDirs := map[string]bool{}
	inactiveDirs := map[string]bool{}
	for _, f := range findings {
		if f.Kind == KindNote && f.Analyzer == "compose" && strings.HasSuffix(f.Subject, ".inactive") && f.Extra["dir"] != "" {
			inactiveDirs[f.Extra["dir"]] = true
		}
		if f.Kind == KindService && f.Value == "web" && f.Analyzer != "compose" && f.Extra["listens"] != "no" {
			webDirs[normalizeDir(f.Extra["dir"])] = true
		}
	}
	for _, c := range byName {
		if c.kind != schema.ServiceWorker || c.omitStart {
			continue
		}
		command := c.command
		if c.compose != nil {
			command = c.compose.Value
		} else if c.imageStart {
			command = ""
		}
		if port := portFromCommand(command); port != 0 {
			c.kind = schema.ServiceWeb
			c.ports = append(c.ports, Finding{Kind: KindPort, Value: strconv.Itoa(port), Confidence: High, Detail: fmt.Sprintf("The start command uses port %d.", port)})
		} else if c.published != "" && c.compose == nil && webDirs[normalizeDir(c.dir)] {
			c.kind = schema.ServiceWeb
		}
	}

	// Two sources describing one service are still one service.
	order = coalesceServices(byName, order)
	program, frontend, _ := files.goProgram()
	// An independent file scan can rediscover a profiled build or a
	// frontend that the Go binary already serves.
	order = slices.DeleteFunc(order, func(name string) bool {
		c := byName[name]
		if inactiveDirs[normalizeDir(c.dir)] && !c.declaredBy["compose"] {
			return true
		}
		return frontend != "" && c.dir == frontend && c.kind == schema.ServiceWeb && c.declaredBy["node"] && len(c.declaredBy) == 1 && c.build == nil
	})
	order, silent := leaveOutSilent(byName, order)
	// A separate context is built from its own directory. A published
	// image does not need any files in the root context.
	if ignore := files.ignore; ignore != nil {
		kept := order[:0]
		gone := map[string]bool{}
		for _, name := range order {
			c := byName[name]
			dir := normalizeDir(c.dir)
			excluded, _ := ignore.Excluded(dir, true)
			usesRoot := c.build == nil || (c.build.Strategy != schema.BuildImage && normalizeDir(c.build.Context) == "" && normalizeDir(c.contextDefault) == "")
			if usesRoot && dir != "" && excluded && len(c.declaredBy) > 0 && !ignore.MayHoldAnException(dir) {
				gone[name] = true
				silent = append(silent, LeftOutService{Name: name, Dir: dir, Why: "the root .dockerignore excludes this directory"})
				continue
			}
			kept = append(kept, name)
		}
		order = kept
		for _, name := range order {
			c := byName[name]
			c.dependsOn = slices.DeleteFunc(c.dependsOn, func(dep string) bool { return gone[dep] })
		}
	}

	// A migration needs an owner with evidence, not the first service in a
	// sorted list. An orphan with no unique local owner becomes a question.
	unapplied := reassignRepoWideMigration(byName, order, questions)

	out := make([]schema.Service, 0, len(order))
	var published []PublishedImage
	for _, name := range order {
		c := byName[name]
		if len(c.declaredBy) == 0 {
			continue
		}
		if len(c.recipes) > 0 && files.repo != nil && c.build == nil {
			c.kind = schema.ServiceWeb
			c.command = ""
			if j := chooseRecipe(files.repo, c.recipes); j >= 0 {
				chosen := c.recipes[j]
				c.build = chosen.build()
				c.buildSource = chosen.file
				c.imageStart = true
				c.ports = []Finding{{Kind: KindPort, Confidence: High, Value: strconv.Itoa(chosen.port), Evidence: chosen.file, Extra: map[string]string{"dockerfile": chosen.file}}}
				for i, other := range c.recipes {
					if i != j {
						unapplied = append(unapplied, fmt.Sprintf("%s uses %s. Another release image is built with %s.", name, chosen.file, other.file))
					}
				}
				c.recipes = []namedRelease{chosen}
			}
		}
		if program == "" || c.build == nil || c.build.Dockerfile != "Dockerfile" {
			if note := c.preferSource(files); note != "" {
				unapplied = append(unapplied, note)
			}
		}
		c.choosePort()
		// A candidate with nothing but a migration command is not a service.
		if c.kind == schema.ServiceWeb && c.port == 0 && c.compose == nil && c.command == "" && c.build == nil && c.framework == "" && !c.buildOnly && len(c.recipes) == 0 {
			continue
		}
		s := schema.Service{
			Name:      c.name,
			Path:      c.dir,
			Kind:      c.kind,
			Command:   c.command,
			Build:     c.build,
			Migrate:   c.migrate,
			DependsOn: c.dependsOn,
		}
		if s.Build != nil {
			if c.publishedTarget != "" {
				s.Build.Target = c.publishedTarget
			}
			// Only a Node image with no start of its own can use a package script.
			context := s.Build.Context
			if c.contextAmbiguous != "" {
				context = c.contextDefault
			}
			wrongPackage := path.Base(c.cmdEvidence) == "package.json" && (!c.nodeStart || c.cmdEvidence != path.Join(context, "package.json"))
			if c.imageStart || c.publishedTarget != "" || s.Build.Strategy == schema.BuildImage || wrongPackage {
				s.Command = ""
			}
		} else if files.repo != nil && path.Base(c.cmdEvidence) == "package.json" {
			bp, ok := build.DetectBuildpack(files, s.Path, "", c.port)
			if !ok || bp.Name != "node" || c.cmdEvidence != path.Join(s.Path, "package.json") {
				s.Command = ""
			}
		}
		if f := c.compose; c.omitStart {
			s.Command = ""
		} else if f != nil && (s.Build == nil || f.Evidence == c.buildSource ||
			(f.Extra["dockerfile"] != "" && f.Extra["dockerfile"] == s.Build.Dockerfile)) {
			s.Command = f.Value
			if f.args != nil {
				s.Command, s.Args = "", f.args
			}
		}
		if c.kind == schema.ServiceWeb {
			s.Port = c.port
		}
		if c.kind == schema.ServiceCron {
			s.Schedule = c.schedule
			s.Method = c.cronMethod
			if c.command == "" && c.cronPath != "" {
				s.HealthPath = c.cronPath
			}
		}
		if files.repo != nil {
			s.CreateIfEmpty = draftCreate(files.repo, &s, c)
		}
		out = append(out, s)
		if c.build == nil && len(c.recipes) > 0 {
			*questions = append(*questions, recipeQuestion(name, c.recipes))
			continue
		}
		if c.published != "" {
			if c.publishedAsk {
				*questions = append(*questions, publishedImageQuestion(c))
			} else {
				published = append(published, PublishedImage{
					Service: c.name, Image: c.published, Why: c.publishedWhy,
				})
			}
		}

		// Questions. A port below high confidence, or a conflict, is asked.
		if c.kind == schema.ServiceWeb {
			switch {
			case c.port == 0:
				// A default even here, and it is the language's own. The
				// question used to carry none, so a run with no terminal had
				// nothing to take and refused with AF-DET-004, which for a
				// pull request check meant no check at all. A port that is
				// wrong is found in seconds by a readiness probe that never
				// answers; a check that never ran is found by nobody.
				port, why := defaultPort(c)
				*questions = append(*questions, Question{
					ID:          "service." + c.name + ".port",
					GuessedPort: c.portConf < High,
					Prompt:      fmt.Sprintf("Which port does %s listen on?", c.name),
					Options:     []string{strconv.Itoa(port)},
					Default:     strconv.Itoa(port),
					Why:         "No port was found in the code, a Dockerfile, or a compose file. " + why,
				})
			case len(c.portOptions) > 1:
				*questions = append(*questions, Question{
					ID:          "service." + c.name + ".port",
					GuessedPort: c.portConf < High,
					Prompt:      fmt.Sprintf("Which port does %s listen on?", c.name),
					Options:     c.portOptions,
					Default:     strconv.Itoa(c.port),
					Why:         "Sources disagree. " + strings.Join(c.portReasons, " "),
				})
			case c.portConf < High:
				*questions = append(*questions, Question{
					ID:          "service." + c.name + ".port",
					GuessedPort: c.portConf < High,
					Prompt:      fmt.Sprintf("Does %s listen on port %d?", c.name, c.port),
					Options:     []string{strconv.Itoa(c.port)},
					Default:     strconv.Itoa(c.port),
					Why:         c.portReasons[0],
				})
			}
		}
		// A Dockerfile in a subdirectory is built either from that directory,
		// which is what 'docker build <dir>' does, or from the repository
		// root, which is what a monorepo image needs to reach a lockfile at
		// the top of the tree. Both are common, so where the COPY lines do not
		// settle it this is a question rather than a default.
		if c.contextAmbiguous != "" {
			*questions = append(*questions, Question{
				ID:      "service." + c.name + ".context",
				Prompt:  fmt.Sprintf("Which directory is %s built from?", c.name),
				Options: []string{c.contextAmbiguous, "."},
				Default: c.contextDefault,
				Why: c.contextWhy + " " + fmt.Sprintf(
					"'docker build %s' would use %s; a monorepo image that needs a file from the top of the tree wants '.'.",
					c.contextAmbiguous, c.contextAmbiguous),
			})
		}
		if c.compose == nil && c.command == "" && c.build == nil && c.kind != schema.ServiceCron {
			q := Question{
				ID:     "service." + c.name + ".command",
				Prompt: fmt.Sprintf("What command starts %s?", c.name),
				Why:    "No start script, Dockerfile command, or Procfile entry was found.",
			}
			// The conventional start where the language has one. Where it
			// does not, the question keeps no default and an unattended run
			// still refuses with AF-DET-004, because a made up command is
			// worse than a question: it fails inside a container, in a log,
			// ten seconds later.
			if c.buildOnly {
				q.Prompt = fmt.Sprintf("What command starts the %s server after the build?", c.name)
				q.Why = "The package start script only names a build tool."
			} else if cmd, why := defaultCommand(c); cmd != "" {
				q.Options, q.Default = []string{cmd}, cmd
				q.Why += " " + why
			}
			*questions = append(*questions, q)
		}
	}
	assignCronTargets(out, byName, questions)
	return out, published, silent, unapplied
}

// assignCronTargets says which web service each platform cron calls.
//
// A cron that calls a path needs a service to call, and the platform's secret
// is sent to it, so a wrong guess is a secret handed to the wrong service. One
// web service is unambiguous. With several, the one that lives where the file
// declaring the schedule lives is the evidence, and without that it is a
// question rather than the first in the list.
func assignCronTargets(out []schema.Service, byName map[string]*candidate, questions *[]Question) {
	var webs []string
	dirOfWeb := map[string]string{}
	for _, s := range out {
		if s.Kind == schema.ServiceWeb {
			webs = append(webs, s.Name)
			dirOfWeb[s.Name] = normalizeDir(s.Path)
		}
	}
	for i := range out {
		if !out[i].IsHTTPCron() || len(out[i].DependsOn) > 0 || len(webs) == 0 {
			continue
		}
		if len(webs) == 1 {
			out[i].DependsOn = []string{webs[0]}
			continue
		}
		var here []string
		if c := byName[out[i].Name]; c != nil {
			for _, w := range webs {
				if dirOfWeb[w] == normalizeDir(c.cronDir) {
					here = append(here, w)
				}
			}
		}
		if len(here) == 1 {
			out[i].DependsOn = []string{here[0]}
			continue
		}
		*questions = append(*questions, Question{
			ID:      "cron." + out[i].Name + ".target",
			Prompt:  fmt.Sprintf("Which web service does the schedule %s call?", out[i].Name),
			Options: webs,
			Default: webs[0],
			Why: fmt.Sprintf("%s is a route called on a schedule and more than one web service could serve it.",
				out[i].HealthPath),
		})
	}
}

// languageOf names the toolchain a candidate is built with, from the analyzer
// that declared it or the framework it was recognised by. Empty when neither
// says, which is what a bare Dockerfile with no EXPOSE looks like.
func languageOf(c *candidate) string {
	switch c.framework {
	case "django", "fastapi", "flask":
		return "python"
	case "go":
		return "go"
	case "rails":
		return "ruby"
	}
	for _, lang := range []string{"node", "python", "go", "ruby"} {
		if c.declaredBy[lang] {
			return lang
		}
	}
	if c.framework != "" {
		// Every framework the node analyzer recognises reaches here, since
		// the three other languages name theirs above.
		return "node"
	}
	return ""
}

// defaultPort is the port a service is assumed to listen on when nothing in
// the repository says, with the sentence that explains the assumption.
func defaultPort(c *candidate) (int, string) {
	switch languageOf(c) {
	case "node":
		return 3000, "3000 is what a node server listens on unless told otherwise."
	case "python":
		return 8000, "8000 is what a python server listens on unless told otherwise."
	case "go":
		return 8080, "8080 is what a go server listens on unless told otherwise."
	case "ruby":
		return 3000, "3000 is what a ruby server listens on unless told otherwise."
	}
	return 3000, "3000 is the most common port for a web service, and the language was not recognised."
}

// defaultCommand is the conventional start command for the language, or
// empty when the language has none worth guessing.
func defaultCommand(c *candidate) (string, string) {
	switch c.framework {
	case "django":
		return "python manage.py runserver 0.0.0.0:$PORT",
			"Django applications start with manage.py unless a server such as gunicorn is configured."
	case "rails":
		return "bundle exec rails server -p $PORT",
			"Rails applications start with the rails server command."
	}
	switch languageOf(c) {
	case "node":
		return "npm start", "npm start is what a node application runs when package.json declares no start script of its own."
	case "go":
		return "go run .", "go run . builds and starts the package in the service directory."
	}
	return "", ""
}

// Choose after the names have been joined. Only then do we know which
// Dockerfile and stage this service builds and which port Compose uses.
func (c *candidate) choosePort() {
	rank := func(f Finding) int {
		if f.Extra["dockerfile"] != "" {
			return int(High) + 1
		}
		if f.Analyzer == "compose" {
			return int(High) + 2
		}
		return int(f.Confidence)
	}
	sort.SliceStable(c.ports, func(i, j int) bool { return rank(c.ports[i]) > rank(c.ports[j]) })
	for _, f := range c.ports {
		// A Compose port belongs to the image it runs.
		if c.build != nil && c.build.Strategy == schema.BuildDockerfile {
			if file := f.Extra["compose_file"]; file != "" && file != c.build.Dockerfile || f.Extra["compose_image"] == "external" {
				continue
			}
		}
		if file := f.Extra["dockerfile"]; file != "" {
			if c.build == nil || file != c.build.Dockerfile {
				continue
			}
			if c.publishedTarget != "" && c.publishedTarget != f.Extra["target"] {
				continue
			}
			c.imagePort = true
		}
		n, err := strconv.Atoi(f.Value)
		if err != nil || n < 1 || n > 65535 || slices.Contains(c.portOptions, f.Value) {
			continue
		}
		if c.port == 0 {
			c.port, c.portConf = n, f.Confidence
		}
		c.portOptions = append(c.portOptions, f.Value)
		c.portReasons = append(c.portReasons, f.Detail)
	}
}

// Where a service name came from, ranked by how much it identifies the
// application rather than the place it happens to sit. A package manifest
// carries the name the authors chose. A compose key or a Procfile process name
// is usually a role word such as "web". A directory name is the checkout path,
// which is whatever the developer cloned into.
const (
	nameFromDir      = 1
	nameFromProcfile = 2
	nameFromCompose  = 3
	nameFromPackage  = 4
)

func nameRankOf(source string) int {
	switch source {
	case "package":
		return nameFromPackage
	case "compose":
		return nameFromCompose
	case "procfile":
		return nameFromProcfile
	default:
		return nameFromDir
	}
}

// coalesceServices folds candidates that are one service described by several
// sources into one, and returns the surviving order.
//
// The failure it exists to stop: a repository with a Dockerfile and a
// package.json whose name is not the directory name produced two services,
// because the merge key was the service name and every source spells the name
// differently. Docker and the language analyzers name a service after its
// directory, compose after the key in the file, Procfile after the process,
// and Node after the package. A name is a label. The identity of a service in
// a repository is where it is built and run from, plus its role, so that is
// what candidates are grouped on here.
//
// The guard that keeps this from eating real services: one source declaring
// two services in a directory means two services, and a compose file with a
// web and an admin container on the same build context is exactly that. So a
// group is only folded when every source in it contributed exactly one
// candidate, which is the shape of one thing seen several times.
//
// The alternative that lost was renumbering the duplicate's port. That would
// have written a second service that does not exist into a file people commit,
// and it would have passed validation, which is worse than the refusal.
func coalesceServices(byName map[string]*candidate, order []string) []string {
	groups := map[string][]string{}
	var groupOrder []string
	for _, name := range order {
		c := byName[name]
		// An image may borrow runtime evidence from another source in its
		// directory. Orphan migrations are resolved separately below.
		if len(c.declaredBy) == 0 && c.build == nil {
			continue
		}
		// A prebuilt image is built from no directory, so it is never the same
		// service as whatever is built from the root. Grouping it there is
		// what folded it into the application or blocked the application's
		// own fold.
		if c.build != nil && c.build.Strategy == schema.BuildImage {
			continue
		}
		key := normalizeDir(c.dir) + "\x00" + string(c.kind)
		if _, seen := groups[key]; !seen {
			groupOrder = append(groupOrder, key)
		}
		groups[key] = append(groups[key], name)
	}

	renamed := map[string]string{}
	for _, key := range groupOrder {
		members := groups[key]
		if len(members) < 2 || !oneCandidatePerSource(byName, members) {
			continue
		}
		target := byName[pickName(byName, members)]
		target.dir = normalizeDir(target.dir)
		for _, name := range members {
			if name == target.name {
				continue
			}
			target.absorb(byName[name])
			renamed[name] = target.name
			delete(byName, name)
		}
	}
	if len(renamed) == 0 {
		return order
	}

	// A compose service that depended on a name this pass folded away has to
	// follow it, or the manifest names a service that is not declared and the
	// validator rejects the file af init just wrote.
	for _, c := range byName {
		for i, host := range c.hosts {
			if to, ok := renamed[host]; ok {
				c.hosts[i] = to
			}
		}
		var deps []string
		for _, d := range c.dependsOn {
			if to, ok := renamed[d]; ok {
				d = to
			}
			if d != c.name {
				deps = appendUnique(deps, d)
			}
		}
		c.dependsOn = deps
	}

	out := make([]string, 0, len(order))
	for _, name := range order {
		if _, gone := renamed[name]; !gone {
			out = append(out, name)
		}
	}
	return out
}

// oneCandidatePerSource reports whether every analyzer in the group declared
// exactly one of its members.
func oneCandidatePerSource(byName map[string]*candidate, members []string) bool {
	count := map[string]int{}
	for _, name := range members {
		for analyzer := range byName[name].declaredBy {
			count[analyzer]++
			if count[analyzer] > 1 {
				return false
			}
		}
	}
	return true
}

// pickName chooses which member's name the folded service keeps: the one from
// the source that identifies the application best, and on a tie the one that
// was found first, so that two runs over the same tree agree.
func pickName(byName map[string]*candidate, members []string) string {
	best := members[0]
	for _, name := range members[1:] {
		if byName[name].nameRank > byName[best].nameRank {
			best = name
		}
	}
	return best
}

// absorb folds another candidate's evidence into this one. Stronger evidence
// wins field by field, which is the same rule the finding loop applies, so a
// Dockerfile's EXPOSE still outranks a framework's default port after folding.
func (c *candidate) absorb(o *candidate) {
	c.origins = append(c.origins, o.origins...)
	c.recipes = append(c.recipes, o.recipes...)
	c.ports = append(c.ports, o.ports...)
	if c.build == nil {
		c.build, c.buildSource, c.nodeStart = o.build, o.buildSource, o.nodeStart
		c.imageStart = o.imageStart
	}
	// These describe the Dockerfile, and only one candidate in a group has
	// one, so they follow it. Leaving them behind was silent rather than
	// loud: an inferred context rides inside build and survived the fold on
	// its own, while an AMBIGUOUS context lived only here, so the question
	// that should have been asked disappeared exactly when the Dockerfile was
	// folded into the package that named it, which is the common case.
	if c.publishedTarget == "" {
		c.publishedTarget = o.publishedTarget
	}
	if c.contextWhy == "" {
		c.contextWhy = o.contextWhy
	}
	if c.contextAmbiguous == "" {
		c.contextAmbiguous = o.contextAmbiguous
		c.contextDefault = o.contextDefault
	}
	c.omitStart = c.omitStart || o.omitStart
	c.buildOnly = c.buildOnly || o.buildOnly
	if c.compose == nil {
		c.compose = o.compose
	}
	if o.command != "" && (c.command == "" || o.cmdConf > c.cmdConf) {
		c.command, c.cmdConf, c.cmdEvidence = o.command, o.cmdConf, o.cmdEvidence
	}
	if c.framework == "" {
		c.framework = o.framework
	}
	if c.published == "" {
		c.published, c.publishedWhy, c.publishedAsk = o.published, o.publishedWhy, o.publishedAsk
	}
	if c.migrate == "" {
		c.migrate = o.migrate
	}
	if c.schedule == "" {
		c.schedule = o.schedule
	}
	if c.cronPath == "" {
		c.cronPath = o.cronPath
	}
	if c.cronMethod == "" {
		c.cronMethod = o.cronMethod
	}
	if c.cronDir == "" {
		c.cronDir = o.cronDir
	}
	c.hosts = append(c.hosts, o.hosts...)
	c.publishedPort = c.publishedPort || o.publishedPort
	for _, d := range o.dependsOn {
		c.dependsOn = appendUnique(c.dependsOn, d)
	}
	for _, e := range o.evidence {
		c.evidence = appendUnique(c.evidence, e)
	}
	for a := range o.declaredBy {
		c.declaredBy[a] = true
	}
}

// normalizeDir puts every spelling of "the repository root" into one. Compose
// writes a build context of ".", dirOf writes "", and grouping has to see
// those as the same place.
func normalizeDir(dir string) string {
	if dir == "" {
		return ""
	}
	cleaned := path.Clean(dir)
	if cleaned == "." || cleaned == "/" {
		return ""
	}
	return strings.TrimPrefix(cleaned, "./")
}

// reassignRepoWideMigration transfers a migration only to a unique local
// service. A command found elsewhere needs the user's explicit image choice.
func reassignRepoWideMigration(byName map[string]*candidate, order []string, questions *[]Question) []string {
	var unapplied []string
	for _, name := range order {
		orphan := byName[name]
		if orphan.migrate == "" || len(orphan.declaredBy) != 0 {
			continue
		}
		// The Supabase CLI is never run inside a service image: the provider
		// replays the SQL from the host. The command still has to sit on a
		// service so that dropUnrunnableMigrations can say so in its note, and
		// the first web service is where the note belongs. No question is asked.
		if isSupabaseCLICommand(orphan.migrate) {
			if web := firstWebWithoutMigrate(byName, order); web != nil {
				web.migrate = orphan.migrate
			}
			orphan.migrate = ""
			continue
		}
		var owners, parents []*candidate
		var options []string
		for _, other := range order {
			c := byName[other]
			// A cron only calls a route on the web service, so it cannot run
			// a migration and must not be offered as the owner of one.
			if len(c.declaredBy) == 0 || c.migrate != "" || c.kind == schema.ServiceCron {
				continue
			}
			options = append(options, c.name)
			if normalizeDir(c.dir) == normalizeDir(orphan.dir) {
				owners = append(owners, c)
			} else if orphan.migrate == "alembic upgrade head" && orphan.dir != "" && c.build != nil && c.build.Strategy == schema.BuildDockerfile &&
				normalizeDir(c.build.Context) == normalizeDir(path.Dir(orphan.dir)) && c.contextAmbiguous == "" {
				parents = append(parents, c)
			}
		}
		switch {
		case len(owners) == 0 && len(parents) == 1:
			parents[0].migrate = "alembic -c " + shellWord(path.Join(path.Base(orphan.dir), "alembic.ini")) + " upgrade head"
		case len(owners) == 1:
			owners[0].migrate = orphan.migrate
		case len(owners) == 0 && orphan.sqlDir != "" && normalizeDir(orphan.dir) != "":
			// A guessed psql command names its files from the folder it was
			// found in, and no service is built there, so no service could run
			// it as written. Asking which one can had no right answer, and the
			// question printed every file name.
			unapplied = append(unapplied, fmt.Sprintf(
				"%s holds %s numbered SQL files, and no service here runs them. A copy of a database "+
					"already has their tables. An empty database does not, so set migrate on the service "+
					"that applies them.", orphan.sqlDir, orphan.sqlFiles))
		default:
			*questions = append(*questions, Question{
				ID: "migration." + name + ".service", Migration: orphan.migrate,
				Prompt:  fmt.Sprintf("Which service runs your database migrations (%s)?", ShortCommand(orphan.migrate)),
				Options: append(options, "manual:configure"),
				Why:     "The service's image needs the migration tool and the migration files. Choose manual:configure to set this up yourself later.",
			})
		}
		orphan.migrate = ""
	}
	return unapplied
}

// ShortCommand is a migration command as a sentence can carry it. The psql
// command detection guesses names every file, which was 36 names long on the
// first repository somebody complained about.
func ShortCommand(command string) string {
	words := strings.Fields(command)
	var files []string
	for i, w := range words {
		if w == "-f" && i+1 < len(words) {
			files = append(files, words[i+1])
		}
	}
	if len(files) < 3 {
		return command
	}
	return fmt.Sprintf("%s on %d files, %s to %s", words[0], len(files), files[0], files[len(files)-1])
}

// isSupabaseCLICommand reports whether a migration command runs the Supabase
// CLI, which is the only tool the Supabase provider replaces with a replay.
func isSupabaseCLICommand(command string) bool {
	return strings.HasPrefix(strings.TrimSpace(command), "supabase ")
}

// firstWebWithoutMigrate returns the first web service in order that has no
// migration of its own, or nil when there is none.
func firstWebWithoutMigrate(byName map[string]*candidate, order []string) *candidate {
	for _, name := range order {
		c := byName[name]
		if len(c.declaredBy) > 0 && c.kind == schema.ServiceWeb && c.migrate == "" {
			return c
		}
	}
	return nil
}

func mergeDatabase(findings []Finding, questions *[]Question) *schema.Database {
	db := &schema.Database{Provider: schema.DBDocker, Version: 17}

	foundPostgres := false
	supabase := false
	for _, f := range OfKind(findings, KindDatabase) {
		switch f.Subject {
		case "postgres":
			foundPostgres = true
			if f.Value == "supabase" {
				supabase = true
				if ref := f.Extra["project"]; ref != "" {
					db.Project = ref
				}
			}
		case "mysql", "mongodb":
			*questions = append(*questions, Question{
				ID:      "database.unsupported",
				Prompt:  fmt.Sprintf("This project appears to use %s, which Antifailure does not manage yet. Continue with Postgres only?", f.Subject),
				Options: []string{"yes", "no"},
				Default: "yes",
				Why:     f.Detail,
			})
		}
	}
	if supabase {
		db.Provider = schema.DBSupabase
	}
	if !foundPostgres {
		*questions = append(*questions, Question{
			ID:      "database.present",
			Prompt:  "Does this application use Postgres?",
			Options: []string{"yes", "no"},
			Default: "yes",
			Why:     "No Postgres connection string, Prisma datasource, or compose service was found.",
		})
	}

	// The variable holding the production connection string. Naming it is what
	// lets a golden refresh find the source without ever storing it.
	for _, f := range OfKind(findings, KindEnvVar) {
		if isDatabaseURLName(f.Subject) {
			db.URLEnv = f.Subject
			break
		}
	}
	if db.URLEnv == "" {
		db.URLEnv = "DATABASE_URL"
	}
	// The variable naming PRODUCTION, when the repository already has one.
	// A .env.example listing PRODUCTION_DATABASE_URL is a repository that has
	// already decided what the source is called, and writing that name into
	// database.source_url_env is what lets af init draft the masking rules
	// from the real schema in the same run.
	for _, f := range OfKind(findings, KindEnvVar) {
		if isProductionURLName(f.Subject) {
			db.SourceURLEnv = f.Subject
			break
		}
	}

	return db
}

// isProductionURLName recognises the names a repository gives the read only
// connection string of production, as distinct from the one the application
// itself reads.
func isProductionURLName(name string) bool {
	switch name {
	case "PRODUCTION_DATABASE_URL", "PROD_DATABASE_URL", "PRODUCTION_DB_URL",
		"PROD_DB_URL", "SOURCE_DATABASE_URL", "DATABASE_URL_PRODUCTION",
		"DATABASE_URL_PROD", "PRODUCTION_POSTGRES_URL", "PROD_POSTGRES_URL":
		return true
	}
	return false
}

func isDatabaseURLName(name string) bool {
	switch name {
	case "DATABASE_URL", "POSTGRES_URL", "POSTGRESQL_URL", "PG_URL",
		"DATABASE_URI", "POSTGRES_PRISMA_URL", "DB_URL":
		return true
	}
	return false
}

// mergeEgress drafts the egress rules from what the repository uses.
//
// scopes are the platform scopes the drafted database implies. A host
// pattern for a domain a scope covers is left out, and the reason is the
// failure it caused. db is the database provider the draft settled on, and it
// changes one rule: see supabaseStorageRule. With the database on Supabase every
// environment is its own Supabase project, and the scope confines it there, so
// the catalogue's rule for the SDK is left out and no wildcard opens the others.
// With any other database, including none given, nothing confines a wildcard
// allow to one project: the catalogue's allow for *.supabase.co would send the
// application's key for production to the real service. So the draft gives
// those environments the storage emulator instead, and leaves the other
// Supabase hosts to the default block.
func mergeEgress(
	findings []Finding, scopes []policy.Scope, db schema.DBProvider,
) (*schema.Egress, []DetectedEmulator) {
	e := &schema.Egress{Default: schema.ModeBlock}
	seen := map[string]bool{}
	// A provider's webhook path belongs on the host that serves its API, not
	// on every host it happens to use. Repeating it on a CDN host would
	// register three forwarders for one provider and deliver every event
	// three times.
	webhookClaimed := map[string]bool{}
	routes := chosenWebhookRoutes(findings)

	for _, f := range OfKind(findings, KindThirdParty) {
		if seen[f.Subject] {
			continue
		}
		seen[f.Subject] = true
		if coveredByScope(f.Subject, scopes) {
			continue
		}
		rule := schema.EgressRule{
			Host: f.Subject,
			Mode: schema.Mode(f.Value),
			Note: f.Extra["why"],
		}
		// Unless the database is a Supabase branch, Supabase is only an SDK the
		// application calls. An allow rule would send its keys to production,
		// so its storage is answered in the sidecar instead, and the other hosts
		// are left to the default rule. Docker, neon, pgurl, dblab, xata and no
		// database at all all take this path.
		if db != schema.DBSupabase && strings.HasPrefix(f.Subject, "*.supabase.") {
			if f.Subject != "*.supabase.co" {
				continue
			}
			rule = supabaseStorageRule()
		}
		if rule.Mode == schema.ModeSandbox {
			rule.Credential = f.Extra["credential"]
			// A sandbox rule with no credential to check against the live key
			// formats is refused by the manifest validator, so a provider with
			// no conventional variable name falls back to mock, which is safe
			// and needs nothing.
			if rule.Credential == "" {
				rule.Mode = schema.ModeMock
				rule.Note = f.Extra["why"] + " Sandbox needs a credential variable, so this starts as mock."
			}
		}
		// A route read from the verifier beats the catalog's guess, and the
		// rule says where it came from so the change is checkable.
		provider := f.Extra["provider"]
		wp := f.Extra["webhook_path"]
		choice, detected := routes[provider]
		if detected {
			wp = choice.path
		}
		if wp != "" && !webhookClaimed[provider] {
			webhookClaimed[provider] = true
			rule.WebhookPath = wp
			if detected {
				rule.Note += choice.note()
			}
		}
		e.Rules = append(e.Rules, rule)
	}
	emulators := mergeEmulators(findings, e, seen)
	sort.SliceStable(e.Rules, func(i, j int) bool { return e.Rules[i].Host < e.Rules[j].Host })
	return e, emulators
}

// supabaseStorageRule is the rule drafted for Supabase when its database is
// not a Supabase branch. Only /storage/v1 is answered, by the emulator that
// runs in the sidecar. /rest/v1 and /auth/v1 on the same host are not
// emulated, so they fall to the default block, which is the honest answer: a
// request that reached production's API would use production's keys.
func supabaseStorageRule() schema.EgressRule {
	return schema.EgressRule{
		Host:     "*.supabase.co",
		Mode:     schema.ModeEmulate,
		Emulator: "supabase-storage",
		Paths:    []string{"/storage/v1"},
		Note: "The database is not a Supabase branch, so this Supabase project is not the " +
			"app copy's own. Its storage is answered by Antifailure's local stand-in, which " +
			"holds the objects in memory. Its database, auth and REST routes are blocked.",
	}
}

// coveredByScope reports whether a host pattern is a wildcard for a domain
// that a platform scope confines the environment within.
func coveredByScope(host string, scopes []policy.Scope) bool {
	if !strings.HasPrefix(host, "*.") {
		return false
	}
	for _, sc := range scopes {
		for _, suffix := range sc.Suffixes {
			if host[1:] == suffix {
				return true
			}
		}
	}
	return false
}

// mergeEmulators turns a cloud emulator running in the repository's own
// compose file into the egress rules for the cloud it answers for.
//
// An emulator's own configuration is better evidence about which services an
// application uses than its dependency list is, because somebody configured it
// rather than installed it: LocalStack with SERVICES=s3,sqs,sns is a developer
// stating that this application calls exactly those three. It is also the
// thing this product replaces, since reaching an emulator costs an endpoint
// override and the override means the code under test is not the code that
// ships. So the emulator is read as the roster, and every service on it gets
// the catalog's rule for the real host, with the catalog's own reason.
//
// A host the dependency scan already claimed is left alone rather than added
// twice. Two rules for one host is a manifest the validator refuses, and the
// first one carries the same reason as the second would.
//
// The mode is the catalog's, which today is block for every cloud service
// this can reach. That is the honest answer while nothing answers for the
// service in the environment: a rule promising something else would be a
// promise the engine cannot keep.
func mergeEmulators(findings []Finding, e *schema.Egress, seen map[string]bool) []DetectedEmulator {
	found := OfKind(findings, KindEmulator)
	if len(found) == 0 {
		return nil
	}
	out := make([]DetectedEmulator, 0, len(found))
	for _, f := range found {
		em := DetectedEmulator{
			Product:  f.Extra["product"],
			Cloud:    f.Subject,
			Service:  f.Extra["service"],
			Image:    f.Value,
			Evidence: f.Evidence,
			Services: emulatorTokens(f.Extra["services"]),
		}
		for _, tp := range thirdPartiesForCloud(em.Cloud, em.Services) {
			for _, host := range tp.Hosts {
				if seen[host] {
					continue
				}
				seen[host] = true
				em.Hosts = append(em.Hosts, host)
				e.Rules = append(e.Rules, schema.EgressRule{
					Host: host,
					Mode: schema.Mode(tp.Mode),
					Note: tp.Why,
				})
			}
		}
		em.Unnamed = unclaimedTokens(em.Cloud, em.Services)
		out = append(out, em)
	}
	// Findings arrive sorted, but two emulators in one compose file must not
	// swap places between runs because a map iteration inside the analyzer
	// changed, and the note is read by a person who runs af init twice.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Evidence != out[j].Evidence {
			return out[i].Evidence < out[j].Evidence
		}
		return out[i].Service < out[j].Service
	})
	return out
}

// mergeAuth turns the authentication finding into the manifest's auth block.
//
// Absent when nothing was recognised, which is the right answer rather than a
// gap: with no block the engine picks the adapter from the live schema at run
// time, and that is better evidence than a dependency list. Writing
// `adapter: auto` into every manifest would be noise that says nothing.
func mergeAuth(findings []Finding) *schema.Auth {
	found := OfKind(findings, KindAuth)
	if len(found) == 0 {
		return nil
	}
	f := found[0]

	auth := &schema.Auth{Adapter: schema.AuthAdapter(f.Value)}
	if f.Extra["hosted"] == "true" {
		auth.TokenEnv = f.Extra["token_env"]
		// Deliberately left false, and this is the important line in the
		// function. A hosted adapter refuses to create anybody until somebody
		// says the tenant is not production, and writing sandbox: true here
		// would make that decision on their behalf, from a dependency list,
		// for the one setting whose whole purpose is that a person confirmed
		// it. AF-DB-020 asks for it by name when the run reaches that point.
		auth.Sandbox = false
	}
	return auth
}

// defaultPersonas returns the two accounts nearly every application needs, so
// that a first af test has someone to log in as, and the way they sign in.
//
// They said password whatever the repository was, and on a JSON API that is a
// persona provisioning cannot create. af up refused with AF-DB-022, "the
// personas could not be created, so signing in will not work", and af test
// exited 3 with no verdict, on the documented first run of the commonest
// repository shape there is. This repository's own examples/go-api carries
// login: none by hand, with a comment saying it said password until af ci was
// actually run against it and every run came back blocked, waiting for a login
// form on a service that serves JSON. Detection knew better in the example
// than in the code that writes one.
//
// So password when the repository shows anywhere to sign in: a dependency on
// an authentication provider that owns the user table, a users table the
// repository declares itself, any rendered markup, or a framework whose whole
// job is rendering pages. None when it shows none of those, where a password
// persona cannot work, and a persona that never signs in is what lets the
// workflow run and be judged instead of blocked.
func defaultPersonas(findings []Finding) []schema.Persona {
	login := schema.LoginNone
	if len(OfKind(findings, KindAuth)) > 0 ||
		len(OfKind(findings, KindSignInSurface)) > 0 ||
		rendersPages(findings) {
		login = schema.LoginPassword
	}
	// An application that signs in by a mailed code gets email_code personas,
	// whether or not it also has a password form. Both existing is the case
	// that was drafted wrong (sixth Posthouse proof: production signs in by
	// emailed code and also has a password form, and the drafted personas typed
	// a password). The code path is the one the application's own sign in page
	// leads with when it has both, and it needs no password this tool would have
	// to guess; the draft says so, and says how to switch.
	emailCodeFindings := OfKind(findings, KindEmailCodeSignIn)
	if len(emailCodeFindings) > 0 {
		// Check for Supabase project (has supabase/config.toml)
		hasSupabaseProject := false
		for _, f := range OfKind(findings, KindDatabase) {
			if f.Value == "supabase" {
				hasSupabaseProject = true
				break
			}
		}
		if hasSupabaseProject {
			// Use login: session with session_storage from the finding's Extra
			storage := ""
			for _, f := range emailCodeFindings {
				if f.Extra != nil {
					if s := f.Extra["storage"]; s != "" {
						storage = s
						break
					}
				}
			}
			var personas []schema.Persona
			for _, name := range []string{"owner", "member"} {
				p := schema.Persona{
					Name:  name,
					Email: name + "@example.test",
					Role:  map[string]string{"owner": "admin", "member": "member"}[name],
					Login: schema.LoginSession,
				}
				if storage != "" {
					p.SessionStorage = storage
				}
				personas = append(personas, p)
			}
			return personas
		}
		// No Supabase project: use login: email_code with sign_in_path from finding's Extra
		signInPath := ""
		for _, f := range emailCodeFindings {
			if f.Extra != nil {
				if p := f.Extra["route"]; p != "" {
					signInPath = p
					break
				}
			}
		}
		var personas []schema.Persona
		for _, name := range []string{"owner", "member"} {
			p := schema.Persona{
				Name:  name,
				Email: name + "@example.test",
				Role:  map[string]string{"owner": "admin", "member": "member"}[name],
				Login: schema.LoginEmailCode,
			}
			if signInPath != "" {
				p.SignInPath = signInPath
			}
			personas = append(personas, p)
		}
		return personas
	}
	return []schema.Persona{
		{Name: "owner", Email: "owner@example.test", Role: "admin", Login: login},
		{Name: "member", Email: "member@example.test", Role: "member", Login: login},
	}
}

// uiFrameworks render pages for people, so an application built on one has
// somewhere a password could be typed even when its own files say nothing: a
// Next.js application whose pages are plain .js files declares no markup this
// can recognise and is still a web application.
//
// The API first frameworks are deliberately absent. Express with EJS views or
// Flask with templates is recognised by those files instead, which is the
// honest signal for a framework that serves either.
var uiFrameworks = map[string]bool{
	"nextjs": true, "remix": true, "nuxt": true, "sveltekit": true,
	"astro": true, "angular": true, "vite": true,
	"django": true, "rails": true,
}

// rendersPages reports whether a detected framework is one of those.
func rendersPages(findings []Finding) bool {
	for _, f := range OfKind(findings, KindFramework) {
		if uiFrameworks[f.Value] {
			return true
		}
	}
	return false
}

// suggestedWorkflows proposes workflows based on what the repository suggests
// the application does. They are starting points a user edits, and each one is
// written the way a person would describe the task.
func suggestedWorkflows(findings []Finding) []schema.Workflow {
	hasBilling, hasAuth, hasMail := false, false, false
	for _, f := range OfKind(findings, KindThirdParty) {
		switch f.Extra["provider"] {
		case "Stripe":
			hasBilling = true
		case "Clerk", "Auth0", "Supabase":
			hasAuth = true
		case "SendGrid", "Resend", "Postmark", "Mailgun", "Amazon SES":
			hasMail = true
		}
	}

	out := []schema.Workflow{{
		Name:    "sign-up",
		Persona: "owner",
		Description: "Sign up for a new account with a fresh email address. " +
			"Complete every required field, submit the form, and confirm that you land on a signed in page " +
			"rather than back on the form with an error.",
		Expect: []string{"The account is created and the session is signed in."},
	}}
	if hasMail {
		out[0].Description += " Then confirm that a welcome email arrives."
		out[0].Expect = append(out[0].Expect, "A welcome message arrives in the inbox.")
	}
	if hasAuth {
		out = append(out, schema.Workflow{
			Name:    "sign-in",
			Persona: "member",
			Description: "Sign in with the existing member account, then sign out again. " +
				"Confirm that signing out returns you to a page that no longer shows account details.",
			Expect: []string{"Signing in reaches the application. Signing out ends the session."},
		})
	}
	if hasBilling {
		out = append(out, schema.Workflow{
			Name:    "subscribe",
			Persona: "owner",
			Description: "Open the pricing or billing page, choose a paid plan, and complete checkout with the standard test card. " +
				"Confirm that the account shows the paid plan afterwards, not a pending or failed state.",
			Expect: []string{"The account shows the paid plan after checkout completes."},
		})
	}
	return out
}

func appendUnique(s []string, v string) []string {
	if v == "" {
		return s
	}
	for _, existing := range s {
		if existing == v {
			return s
		}
	}
	return append(s, v)
}

// mergeInfrastructure writes the section that says where the infrastructure as
// code lives.
//
// Nil when the repository has none, and nil is the answer: the section is
// optional, its absence is what the fidelity report reads to say "this
// application declared no infrastructure", and an empty section would turn
// that honest silence into a manifest af up refuses for naming no stack.
//
// Only source and path are written per stack. Which workspace and which
// variable files describe production is not stated anywhere in a repository,
// so guessing either would put a value that cannot be checked into the one
// section that describes production rather than the copy. See the head of
// infra.go.
func mergeInfrastructure(findings []Finding) *schema.Infrastructure {
	var paths []string
	for _, f := range OfKind(findings, KindInfra) {
		paths = appendUnique(paths, f.Subject)
	}
	if len(paths) == 0 {
		return nil
	}
	// Sorted, because two runs over one tree have to produce byte identical
	// YAML and a manifest that shuffles on every run cannot be reviewed.
	sort.Strings(paths)
	stacks := make([]schema.InfraStack, 0, len(paths))
	for _, p := range paths {
		stacks = append(stacks, schema.InfraStack{Source: schema.InfraTerraform, Path: p})
	}
	return &schema.Infrastructure{Stacks: stacks}
}

func developmentService(s schema.Service) bool {
	return strings.HasSuffix(s.Name, "-dev") || s.Name == "dev" || developmentBuild(s.Build)
}

func developmentBuild(b *schema.Build) bool {
	if b == nil {
		return false
	}
	name := strings.ToLower(path.Base(b.Dockerfile))
	return strings.HasSuffix(name, ".dev") || strings.HasSuffix(name, "-dev") || name == "dev.dockerfile"
}
