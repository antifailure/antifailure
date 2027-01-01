package manifest

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Defaults, in one place so that the schema, the documentation, and the code
// cannot disagree about what happens when a key is omitted.
const (
	DefaultHealthPath    = "/"
	DefaultHealthTimeout = "180s"
	DefaultPostgres      = 17
	DefaultURLEnv        = "DATABASE_URL"
	DefaultMaskingRules  = "masking.yaml"
	DefaultGoldenMaxAge  = "168h"
	// DefaultVolumeMaxAge is thirty days rather than the golden's seven. A
	// golden is the data and goes stale as fast as the data does; a volume
	// profile is the SHAPE of the data, which moves at the rate a business
	// grows. Seven days here would refuse a good denominator every week and
	// teach somebody to set it to a year, which is the failure the setting
	// exists to prevent. It mirrors volume.DefaultMaxAge and a test asserts
	// the two agree.
	DefaultVolumeMaxAge = "720h"
	// DefaultTrafficMaxAge is fourteen days, where the volume profile's is
	// thirty. A volume profile is the shape of the data, which moves at the
	// rate a business grows; an endpoint mix moves at the rate a team ships,
	// because one release adds a route and a flag turned on for everybody
	// moves a route from the tail to the top of the list in an afternoon. It
	// mirrors traffic.DefaultMaxAge and a test asserts the two agree.
	DefaultTrafficMaxAge = "336h"
	DefaultGoldenRetain  = 5
	DefaultSubsetMaxRows = 1000000
	DefaultTTL           = "24h"
	DefaultMaxTTL        = "168h"
	DefaultIdleSleep     = "30m"
	DefaultDomain        = "localhost"
	DefaultNamespacePfx  = "af"
	DefaultStartPath     = "/"
	DefaultWorkflowSteps = 60
	DefaultWorkflowUSD   = 0.5
	DefaultWorkflowTime  = "10m"
	DefaultExploreSteps  = 40
	DefaultExploreSlowMs = 3000
	DefaultLoadScale     = 0.05
	DefaultLoadDuration  = "2m"
	// The SQL workload's own defaults. Eight clients, because one client
	// measures latency and never measures contention, and eight is enough to
	// make two statements meet on a row without needing a large machine to run
	// it on. A minute, because that is long enough for a percentile to mean
	// something and short enough for a pull request check.
	DefaultSQLClients       = 8
	DefaultSQLDuration      = "60s"
	DefaultSQLThinkTime     = "0ms"
	DefaultSQLMaxStatements = 20
	DefaultRegressionFac    = 1.5
	DefaultRegressionMS     = 5
	DefaultLargeTable       = 100000
	// The chaos block's defaults. DefaultFaultAfter is a floor rather than the
	// whole wait: the engine also waits for DefaultCrashCommitsBeforeFault
	// acknowledged commits, because a fault injected into a database that has
	// committed nothing has nothing to lose and passes every durability
	// assertion by having none to make.
	DefaultFaultAfter              = "5s"
	DefaultFaultHold               = "3s"
	DefaultFaultHeadroomBytes      = int64(16 << 20)
	DefaultFaultMaxFillBytes       = int64(1 << 30)
	DefaultCrashWriters            = 8
	DefaultCrashCommitsBeforeFault = 200
	DefaultCrashRecoveryTimeout    = "2m"
	// DefaultOracleFailOn is the lowest severity that fails af oracle.
	//
	// critical rather than any difference. A pull request exists to change
	// behaviour, so failing on any difference at all would fail every branch
	// and teach everybody to pass the flag that turns it off. critical is the
	// short list of differences that are a regression unless somebody can say
	// why they are not: a request the baseline served and the candidate did
	// not, a status that fell into an error class, and a row the baseline
	// wrote and the candidate did not.
	DefaultOracleFailOn = "critical"
	// DefaultOracleMaxRows is how many rows a table may hold and still have
	// its contents compared. It matches oracle.DefaultMaxRowsPerTable, and the
	// two are checked against each other by a test rather than by a comment.
	DefaultOracleMaxRows = 10000
	// DefaultLockWarnMS and DefaultLockFailMS bound how long a migration may
	// hold a lock on a table. Two seconds is the figure the product has
	// advertised since before it could enforce it: past that, a lock on a busy
	// table is an outage rather than a pause. Half a second is the point at
	// which it is worth a line in the comment.
	DefaultLockWarnMS  = 500
	DefaultLockFailMS  = 2000
	DefaultRollingWhen = "risky"
	DefaultRollingRef  = "merge-base"
	// DefaultPersonaDomain is reserved by RFC 6761 and can never receive mail,
	// so a persona address cannot become a real one by accident.
	DefaultPersonaDomain = "example.test"
	// DefaultPersonaPhonePrefix is the North American block reserved for
	// fictional use, 555-0100 through 555-0199. It is the phone number's
	// version of example.test: a persona number cannot become a real handset
	// by accident, which matters more here than for mail, because a text
	// message reaches somebody immediately and at their expense.
	//
	// The block holds a hundred numbers and a manifest holds at most fifty
	// personas, so numbering never wraps and two personas never collide.
	DefaultPersonaPhonePrefix = "+155501"
	// DefaultDatastoreEngine is what the primary datastore runs, because
	// database: has only ever meant Postgres.
	DefaultDatastoreEngine = "postgres"
)

// normalize fills in every default and cleans every path, exactly once.
//
// Every later package reads a normalized manifest, so no downstream code has
// to remember what the default health path was or whether a path had a leading
// slash. Normalization is idempotent: running it twice changes nothing, which
// a property test holds.
func normalize(m *schema.Manifest, root string) {
	if m.Version == 0 {
		m.Version = schema.ManifestVersion
	}
	if m.Name == "" && root != "" {
		m.Name = sanitizeName(filepath.Base(root))
	}

	for i := range m.Services {
		normalizeService(&m.Services[i])
	}
	requireAddressedServices(m)
	normalizeDatabase(m)
	normalizeDatastores(m)
	normalizeEgress(m)
	normalizePersonas(m)
	normalizeAuth(m)
	normalizePlatformGoals(m)
	normalizeWorkflows(m)
	normalizeTerminalWorkflows(m)
	normalizeDesktop(m)
	normalizeInsights(m)
	normalizeOracle(m)
	normalizeExplore(m)
	normalizeUI(m)
	normalizeFidelity(m)
	normalizeLoad(m)
	normalizePolicy(m)
	normalizeRuntime(m)
	normalizeGitHub(m)
	normalizeSecurity(m)
	normalizeChaos(m)
}

// normalizeSecurity defaults each access object's canary kind, so a fixture
// that plants a canary without saying what it is is treated as another party's
// data, which is what an ownership-scoped object's content is. The default
// matches the schema's, so a fixture read here and one validated against the
// published schema agree.
func normalizeSecurity(m *schema.Manifest) {
	if m.Security == nil || m.Security.Access == nil {
		return
	}
	for i := range m.Security.Access.Objects {
		o := &m.Security.Access.Objects[i]
		if o.CanaryKind == "" {
			o.CanaryKind = schema.CanaryPII
		}
	}
}

// normalizeChaos fills in each fault's defaults and the crash recovery
// block's.
//
// Every default here matches the schema's, so a manifest read through this
// package and one validated against the published schema agree about what an
// unwritten key means. The one that is not a plain value is crash_recovery's
// enabled: its default is true, so it is a pointer and an absent block turns
// into an enabled one rather than into a disabled one.
func normalizeChaos(m *schema.Manifest) {
	if m.Chaos == nil {
		return
	}
	for i := range m.Chaos.Faults {
		f := &m.Chaos.Faults[i]
		if f.Target == "" {
			f.Target = schema.FaultTargetDatabase
		}
		if f.After == "" {
			f.After = DefaultFaultAfter
		}
		if f.Hold == "" {
			f.Hold = DefaultFaultHold
		}
		if f.Kind == schema.FaultDiskFill {
			if f.HeadroomBytes == 0 {
				f.HeadroomBytes = DefaultFaultHeadroomBytes
			}
			if f.MaxFillBytes == 0 {
				f.MaxFillBytes = DefaultFaultMaxFillBytes
			}
		}
	}
	if m.Chaos.CrashRecovery == nil {
		m.Chaos.CrashRecovery = &schema.CrashRecovery{}
	}
	cr := m.Chaos.CrashRecovery
	if cr.Enabled == nil {
		on := true
		cr.Enabled = &on
	}
	if cr.Writers == 0 {
		cr.Writers = DefaultCrashWriters
	}
	if cr.CommitsBeforeFault == 0 {
		cr.CommitsBeforeFault = DefaultCrashCommitsBeforeFault
	}
	if cr.RecoveryTimeout == "" {
		cr.RecoveryTimeout = DefaultCrashRecoveryTimeout
	}
}

func normalizeService(s *schema.Service) {
	if s.Kind == "" {
		s.Kind = schema.ServiceWeb
	}
	if c, ok := confine(s.Path); ok {
		s.Path = c
	}
	if s.Kind == schema.ServiceWeb {
		if s.HealthPath == "" {
			s.HealthPath = DefaultHealthPath
		}
		if !strings.HasPrefix(s.HealthPath, "/") {
			s.HealthPath = "/" + s.HealthPath
		}
	}
	// Not for a scheduled route: nothing is started for it, so there is no
	// readiness to wait for, and on one health_timeout means how long a fire
	// waits for the route's answer (Service.CronTimeout). A default written in
	// here would make "the manifest says nothing" indistinguishable from "180s".
	if s.HealthTimeout == "" && !s.IsHTTPCron() {
		s.HealthTimeout = DefaultHealthTimeout
	}
	// replicas is read now, and it is still not defaulted here. Zero means
	// one at the point of use, in Instances, and writing the one in would put
	// a key into every normalized manifest that nobody asked for: the
	// normalized document is the image cache key and the thing a fidelity
	// report is built from, so a manifest declaring no instance count has to
	// normalize to what it did before instance counts were honoured.
	//
	// Not defaulting is also what lets validation tell "replicas: 0", which
	// is refused, apart from an omitted key, which is not. normalize runs
	// first and cannot see the difference between the two once it has filled
	// one in.
	//
	// resources.cpu and resources.memory are read now too, in both runtimes,
	// and they are still not defaulted here for the same reason and one more.
	// There is no size that is correct for every service, so a default would
	// be a number nobody chose applied as though somebody had; and an omitted
	// key means uncapped, which is what every environment this engine placed
	// was before the key was honoured, so writing one in would change the
	// meaning of every existing manifest on the first normalize.
	if s.Build == nil {
		s.Build = &schema.Build{}
	}
	if s.Build.Strategy == "" {
		s.Build.Strategy = schema.BuildAuto
	}
	if c, ok := confine(s.Build.Dockerfile); ok {
		s.Build.Dockerfile = c
	}
	if c, ok := confine(s.Build.Context); ok {
		s.Build.Context = c
	}
	// Hosts are lowercased and punycode is left as it arrives, so that rule
	// matching later never has to case fold.
	for i, h := range s.Build.AllowHosts {
		s.Build.AllowHosts[i] = strings.ToLower(strings.TrimSpace(h))
	}
	// Sorting makes the normalized manifest a stable input to the image cache
	// key, so reordering a list does not force a rebuild.
	sortStrings(s.Build.AllowHosts)
	sortStrings(s.DependsOn)
}

func normalizeDatabase(m *schema.Manifest) {
	if !m.HasPostgres() {
		return
	}
	if m.Database == nil {
		m.Database = &schema.Database{}
	}
	d := m.Database
	if d.Provider == "" {
		d.Provider = schema.DBDocker
	}
	if d.Version == 0 {
		d.Version = DefaultPostgres
	}
	if d.URLEnv == "" {
		d.URLEnv = DefaultURLEnv
	}
	if d.MaskingRules == "" {
		d.MaskingRules = DefaultMaskingRules
	}
	if c, ok := confine(d.MaskingRules); ok {
		d.MaskingRules = c
	}
	if d.Golden == nil {
		d.Golden = &schema.Golden{}
	}
	if d.Golden.MaxAge == "" {
		d.Golden.MaxAge = DefaultGoldenMaxAge
	}
	if d.Golden.Retain == 0 {
		d.Golden.Retain = DefaultGoldenRetain
	}
	if d.Golden.Storage == "" {
		d.Golden.Storage = schema.StorageLocal
	}
	if d.Volume != nil {
		if c, ok := confine(d.Volume.Profile); ok && c != "" {
			d.Volume.Profile = c
		}
		if d.Volume.MaxAge == "" {
			d.Volume.MaxAge = DefaultVolumeMaxAge
		}
	}
	if d.Migrations != nil {
		// The root itself confines to an empty string, and that is left as
		// written so the validator can name it rather than report no
		// directory at all.
		if c, ok := confine(d.Migrations.Dir); ok && c != "" {
			d.Migrations.Dir = c
		}
		if d.Migrations.Format == "" {
			d.Migrations.Format = "sql"
		}
		d.Migrations.Table = strings.TrimSpace(d.Migrations.Table)
	}
	if d.Subset == nil {
		d.Subset = &schema.Subset{}
	}
	if d.Subset.MaxRows == 0 {
		d.Subset.MaxRows = DefaultSubsetMaxRows
	}
	if d.Subset.FollowDependents == nil {
		one := 1
		d.Subset.FollowDependents = &one
	}
}

// normalizeDatastores makes the primary database an entry in the list, so that
// every later package reads one list rather than a struct and a list.
//
// database: is untouched and stays the place a golden, a masking rules path, a
// subset and a schedule are configured. What normalization adds is the entry
// those settings describe, named primary, so a caller asking "what stores does
// this environment hold" gets an answer that includes the Postgres instead of
// having to remember that one store is special and lives somewhere else. That
// is the whole reason the list is introduced with a normalization rather than
// beside the old field: two code paths for one question is how the second one
// gets forgotten.
//
// The entry is APPENDED rather than prepended. A declared datastore keeps the
// index it has in the file, and every problem the validator reports names
// datastores[i], so prepending would point every message at the line above the
// one somebody wrote.
//
// The primary's stance is golden and is filled in here rather than required,
// which is the one exception to "a stance is declared, never defaulted". It is
// not a default in the sense that rule refuses: golden is what database: has
// meant since it existed, every manifest in the world already says it by
// writing database: at all, and the validator refuses a declared primary that
// says anything else rather than overwriting it.
func normalizeDatastores(m *schema.Manifest) {
	for i := range m.Datastores {
		d := &m.Datastores[i]
		d.Name = strings.TrimSpace(d.Name)
		d.Engine = strings.ToLower(strings.TrimSpace(d.Engine))
		d.Provider = strings.ToLower(strings.TrimSpace(d.Provider))
		d.Stance = schema.DatastoreStance(strings.ToLower(strings.TrimSpace(string(d.Stance))))
		d.Because = strings.TrimSpace(d.Because)
		d.From = strings.TrimSpace(d.From)
		d.SourceURLEnv = strings.TrimSpace(d.SourceURLEnv)
	}

	if !m.HasPostgres() {
		return
	}
	primary := -1
	for i := range m.Datastores {
		if m.Datastores[i].Name == schema.PrimaryDatastore {
			primary = i
			break
		}
	}
	if primary < 0 {
		m.Datastores = append(m.Datastores, schema.Datastore{Name: schema.PrimaryDatastore})
		primary = len(m.Datastores) - 1
	}

	d := &m.Datastores[primary]
	if d.Engine == "" {
		d.Engine = DefaultDatastoreEngine
	}
	if d.Stance == "" {
		d.Stance = schema.StanceGolden
	}
	if d.Provider == "" && m.Database != nil {
		d.Provider = string(m.Database.Provider)
	}
	// The primary's source is the one database: already names, carried onto
	// the entry rather than left for every reader to remember that one store
	// keeps its connection somewhere else. Without this the cross store check
	// would compare a declared ClickHouse against nothing, report that it had
	// no second store to compare, and be correct and useless.
	if d.SourceURLEnv == "" && m.Database != nil {
		d.SourceURLEnv = m.Database.SourceURLEnv
	}
}

func normalizeEgress(m *schema.Manifest) {
	if m.Egress == nil {
		m.Egress = &schema.Egress{}
	}
	if m.Egress.Default == "" {
		// Block by default. Every other default in this file is a convenience;
		// this one is the product's central promise, and it is deliberately the
		// strictest possible value.
		m.Egress.Default = schema.ModeBlock
	}
	for i := range m.Egress.Rules {
		r := &m.Egress.Rules[i]
		r.Host = strings.ToLower(strings.TrimSpace(r.Host))
		for j, p := range r.Paths {
			if !strings.HasPrefix(p, "/") {
				r.Paths[j] = "/" + p
			}
		}
		for j, meth := range r.Methods {
			r.Methods[j] = strings.ToUpper(strings.TrimSpace(meth))
		}
		if c, ok := confine(r.Fixtures); ok {
			r.Fixtures = c
		}
		if r.WebhookPath != "" && !strings.HasPrefix(r.WebhookPath, "/") {
			r.WebhookPath = "/" + r.WebhookPath
		}
	}
}

func normalizePersonas(m *schema.Manifest) {
	texted := 0
	for i := range m.Personas {
		p := &m.Personas[i]
		if p.Login == "" {
			p.Login = schema.LoginPassword
		}
		if p.Login == schema.LoginSMSCode && p.Phone == "" {
			// Only for the strategy that uses it. Giving every persona a
			// number would put one in the manifest for accounts that will
			// never receive a text, which reads as configuration and is not.
			p.Phone = fmt.Sprintf("%s%02d", DefaultPersonaPhonePrefix, texted)
			texted++
		}
		if p.Email == "" {
			p.Email = p.Name + "@" + DefaultPersonaDomain
		}
		p.Email = strings.ToLower(strings.TrimSpace(p.Email))
	}
}

// normalizeTerminalWorkflows fills in the sizes and the budget a terminal
// workflow leaves unsaid, so the engine sends the runner a complete job and
// `af explain` shows the same numbers the run will use.
//
// It never fills in a SCREEN that is absent. The absence is the decision: it
// says the program prints rather than draws, and it selects a pipe over a
// pseudo terminal. Defaulting it would silently move every line oriented
// workflow onto a terminal that echoes what the driver types, which is the one
// way this feature can report a pass that proves nothing.
func normalizeTerminalWorkflows(m *schema.Manifest) {
	for i := range m.TerminalWorkflows {
		w := &m.TerminalWorkflows[i]
		if w.Screen != nil {
			if w.Screen.Rows == 0 {
				w.Screen.Rows = schema.DefaultTerminalRows
			}
			if w.Screen.Cols == 0 {
				w.Screen.Cols = schema.DefaultTerminalCols
			}
		}
		if w.Budget == nil {
			w.Budget = &schema.TerminalBudget{}
		}
		if w.Budget.Duration == "" {
			w.Budget.Duration = schema.DefaultTerminalDuration
		}
	}
}

// normalizeDesktop fills in the one thing a desktop application leaves unsaid.
//
// The process name is derived from the bundle rather than left empty, because
// the runner has to FIND the application after opening it: opening a bundle
// returns before the application is ready, so a name is needed either way.
// Deriving it here rather than in the runner means `af explain` prints the
// name that will actually be looked for, instead of a blank the runner fills
// in privately and nobody can see.
func normalizeDesktop(m *schema.Manifest) {
	if m.Desktop == nil || m.Desktop.Kind != schema.DesktopMacOS || m.Desktop.Process != "" {
		return
	}
	m.Desktop.Process = strings.TrimSuffix(filepath.Base(m.Desktop.Application), ".app")
}

// Compile before selection so preview, feature matching and execution use
// the same names. Consume the declarations once to keep normalization idempotent.
func normalizePlatformGoals(m *schema.Manifest) {
	for _, goal := range m.PlatformGoals {
		if goal.Expect == nil {
			goal.Expect = []string{}
		}
		description := "Find and select the control " + goal.Control
		if goal.Surface == schema.SurfaceTerminal {
			m.TerminalWorkflows = append(m.TerminalWorkflows, schema.TerminalWorkflow{
				Name: goal.Name, Description: description, Command: goal.Command, Screen: &schema.TerminalScreen{},
				Control: goal.Control, Expect: goal.Expect,
			})
		} else {
			m.Workflows = append(m.Workflows, schema.Workflow{
				Name: goal.Name, Description: description, Surface: goal.Surface, Control: goal.Control, Expect: goal.Expect,
			})
		}
	}
	m.PlatformGoals = nil
}

func normalizeWorkflows(m *schema.Manifest) {
	for i := range m.Workflows {
		w := &m.Workflows[i]
		if len(w.Personas) > 0 {
			// The last one named is the identity the workflow acts as, and
			// that is what Persona means everywhere else: the report's "as"
			// column, the default the runner falls back to, and the goal an
			// exploration is compiled from. Filling it in here rather than
			// teaching every reader about the list keeps the list a detail
			// of signing in. A manifest that sets both to different names is
			// refused by the validator, so this only ever fills an absence.
			if w.Persona == "" {
				w.Persona = w.Personas[len(w.Personas)-1]
			}
		} else if w.Persona == "" && len(m.Personas) > 0 {
			m.DefaultWorkflowPersona(w)
		}
		// Filled in rather than left empty, so that every reader downstream
		// gets a value and none of them has to decide what an absence means.
		// The validator refuses a surface this build cannot drive, so what
		// reaches the runner is always one it can.
		if w.Surface == "" {
			w.Surface = schema.SurfaceWeb
		}
		if w.StartPath == "" {
			w.StartPath = DefaultStartPath
		}
		if !strings.HasPrefix(w.StartPath, "/") {
			w.StartPath = "/" + w.StartPath
		}
		if w.Budget == nil {
			w.Budget = &schema.Budget{}
		}
		if w.Budget.Steps == 0 {
			w.Budget.Steps = DefaultWorkflowSteps
		}
		if w.Budget.USD == 0 {
			w.Budget.USD = DefaultWorkflowUSD
		}
		if w.Budget.Duration == "" {
			w.Budget.Duration = DefaultWorkflowTime
		}
	}
}

func normalizeInsights(m *schema.Manifest) {
	if m.Insights == nil {
		m.Insights = &schema.Insights{}
	}
	i := m.Insights
	setTrue(&i.Enabled)
	setTrue(&i.MigrationRehearsal)
	setTrue(&i.QueryRegression)
	setTrue(&i.PlanDiff)
	if i.RegressionFactor == 0 {
		i.RegressionFactor = DefaultRegressionFac
	}
	if i.RegressionMinMS == 0 {
		i.RegressionMinMS = DefaultRegressionMS
	}
	if i.LargeTableRows == 0 {
		i.LargeTableRows = DefaultLargeTable
	}
	// Filled in rather than left nil, so that `af explain` can print which
	// commit this repository's rolling check would compare against. A block
	// nobody can see the effective value of is a block people set twice.
	if i.RollingCompatibility == nil {
		i.RollingCompatibility = &schema.RollingCompatibility{}
	}
	if i.RollingCompatibility.When == "" {
		i.RollingCompatibility.When = DefaultRollingWhen
	}
	if i.RollingCompatibility.Against == "" {
		i.RollingCompatibility.Against = DefaultRollingRef
	}
}

// normalizeOracle fills the defaults, and only when the block is present.
//
// Every other normaliser in this file creates its block when it is missing,
// because every other subsystem runs whether or not the manifest mentions it.
// The oracle does not: it doubles the environments a run costs and it needs a
// probe plan somebody wrote. So an absent block stays absent, which is what
// lets `af oracle` tell "not configured" from "configured and turned off" and
// say something different about each.
func normalizeOracle(m *schema.Manifest) {
	o := m.Oracle
	if o == nil {
		return
	}
	setTrue(&o.Enabled)
	if o.Baseline == "" {
		o.Baseline = schema.BaselineMergeBase
	}
	if o.FailOn == "" {
		o.FailOn = DefaultOracleFailOn
	}
	o.FailOn = strings.ToLower(strings.TrimSpace(o.FailOn))

	for i := range o.Probes {
		p := &o.Probes[i]
		p.Name = strings.TrimSpace(p.Name)
		p.Method = strings.ToUpper(strings.TrimSpace(p.Method))
		if p.Method == "" {
			p.Method = "GET"
		}
		p.Path = strings.TrimSpace(p.Path)
		if p.Path != "" && !strings.HasPrefix(p.Path, "/") {
			p.Path = "/" + p.Path
		}
	}

	if o.Ignore == nil {
		o.Ignore = &schema.OracleIgnore{}
	}
	for i, h := range o.Ignore.Headers {
		// Lowercased here so the comparison never has to case fold, which is
		// the same reason egress hosts are lowercased above.
		o.Ignore.Headers[i] = strings.ToLower(strings.TrimSpace(h))
	}
	for i, f := range o.Ignore.Fields {
		o.Ignore.Fields[i] = strings.TrimSpace(f)
	}
	if o.Database == nil {
		o.Database = &schema.OracleDatabase{}
	}
	if o.Database.Enabled == nil {
		enabled := m.HasPostgres()
		o.Database.Enabled = &enabled
	}
	if o.Database.MaxRows == 0 {
		o.Database.MaxRows = DefaultOracleMaxRows
	}
	for i, t := range o.Database.Tables {
		o.Database.Tables[i] = strings.TrimSpace(t)
	}
	for i, t := range o.Database.Exclude {
		o.Database.Exclude[i] = strings.TrimSpace(t)
	}
}

func normalizeExplore(m *schema.Manifest) {
	if m.Explore == nil {
		m.Explore = &schema.Explore{}
	}
	firstPersona := ""
	if len(m.Personas) > 0 {
		firstPersona = m.Personas[0].Name
	}
	for i := range m.Explore.Goals {
		g := &m.Explore.Goals[i]
		if g.Persona == "" {
			g.Persona = firstPersona
		}
		// The name, so that a manifest which sets no seed still replays. A
		// seed derived from the wall clock or from the process would make the
		// default case the one that cannot be reproduced, which is exactly
		// backwards for the feature this key exists to make possible.
		if g.Seed == "" {
			g.Seed = g.Name
		}
		if g.StartPath == "" {
			g.StartPath = DefaultStartPath
		}
		if !strings.HasPrefix(g.StartPath, "/") {
			g.StartPath = "/" + g.StartPath
		}
		if g.SlowMs == 0 {
			g.SlowMs = DefaultExploreSlowMs
		}
		if g.Budget == nil {
			g.Budget = &schema.Budget{}
		}
		if g.Budget.Steps == 0 {
			g.Budget.Steps = DefaultExploreSteps
		}
		if g.Budget.USD == 0 {
			g.Budget.USD = DefaultWorkflowUSD
		}
		if g.Budget.Duration == "" {
			g.Budget.Duration = DefaultWorkflowTime
		}
	}
}

// DefaultUIDuration is the target. Page checks may run up to DefaultUILimit.
const DefaultUIDuration = "3m"
const DefaultUILimit = "12m"

// normalizeUI leaves duration empty. Even an explicit 3m is a limit.
func normalizeUI(m *schema.Manifest) {
	if m.UI == nil {
		m.UI = &schema.UI{}
	}
	setTrue(&m.UI.Enabled)
}

func normalizeFidelity(m *schema.Manifest) {
	if m.Fidelity == nil {
		m.Fidelity = &schema.Fidelity{}
	}
	setTrue(&m.Fidelity.Enabled)
}

func normalizeLoad(m *schema.Manifest) {
	if m.Load == nil {
		m.Load = &schema.Load{}
	}
	l := m.Load
	if l.Source == "" {
		l.Source = schema.LoadNone
	}
	if l.Scale == 0 {
		l.Scale = DefaultLoadScale
	}
	if l.Duration == "" {
		l.Duration = DefaultLoadDuration
	}
	if l.Thresholds == nil {
		l.Thresholds = &schema.LoadThresholds{}
	}
	// Only under a source that carries a baseline. p95_increase divides a
	// measured p95 by production's own p95 for that route, and a combined
	// format log line has no duration in it, so under access_log or none the
	// default was a threshold the report listed and no route could ever be
	// measured against. Filling it in there produced the exact shape this
	// repository keeps finding: a configured check, evaluated zero times,
	// reported green. A threshold somebody writes under those sources is
	// refused by the validator; this is the half the validator cannot see,
	// because the engine set it rather than the author.
	if l.Thresholds.P95Increase == 0 && l.Source == schema.LoadOTel {
		l.Thresholds.P95Increase = 0.25
	}
	if l.Thresholds.ErrorRate == 0 {
		l.Thresholds.ErrorRate = 0.01
	}
	// No default for query_count_increase. Nothing reads it, so filling it in
	// put a threshold on every manifest that could not affect any verdict.
	// Writing one is refused by the validator, which names the check that does
	// compare statement counts.
	normalizeLoadComparison(l)
	for i, r := range l.SafeRoutes {
		l.SafeRoutes[i] = normalizeRoute(r)
	}
	for i, r := range l.UnsafeRoutes {
		l.UnsafeRoutes[i] = normalizeRoute(r)
	}
	normalizeLoadSQL(l)
	if t := l.Traffic; t != nil {
		if c, ok := confine(t.Profile); ok && c != "" {
			t.Profile = c
		}
		if t.MaxAge == "" {
			t.MaxAge = DefaultTrafficMaxAge
		}
	}
}

// normalizePolicy fills in the release gate.
//
// The two defaults that are not "warn" are the two the product has always
// claimed: an unknown destination and a failed teardown cannot ship. A
// migration that does not apply is the third, and it is not really a policy
// choice: a migration that fails against production's shape fails the deploy.
// Everything else defaults to warn, because a gate that blocks on its first
// day is a gate people turn off on their second.
// normalizeLoadComparison fills the base branch comparison's shape, and
// deliberately fills NONE of its thresholds.
//
// No default for any of the three, and that is a measurement rather than an
// oversight. Two builds of identical code, compared on one developer machine,
// differed by as much as 52 percent at the tail over a two second run, 36
// percent over thirty seconds, and 21 percent in achieved request rate. Every
// default this file could plausibly have chosen, 0.25 for latency to match the
// production facing threshold and 0.1 for throughput, sits UNDER that floor.
// Shipping one would have failed builds that changed nothing, which is the
// check people turn off rather than read, and it would have been this
// repository shipping the exact defect it keeps finding in its own
// instruments: a number that looks like a measurement and is really noise.
//
// So the comparison runs as a REPORT until somebody declares a limit, and the
// documentation tells them to measure their own floor first. A machine's floor
// is not something this product can know from here.
//
// Zero means unset, as it does for every other threshold in this file.
func normalizeLoadComparison(l *schema.Load) {
	c := l.Comparison
	if c == nil {
		return
	}
	if c.Baseline == "" {
		c.Baseline = schema.BaselineMergeBase
	}
	if c.Thresholds == nil {
		c.Thresholds = &schema.LoadComparisonThresholds{}
	}
}

func normalizePolicy(m *schema.Manifest) {
	if m.Policy == nil {
		m.Policy = &schema.Policy{}
	}
	p := m.Policy
	if p.MigrationLock == nil {
		p.MigrationLock = &schema.LockPolicy{}
	}
	if p.MigrationLock.WarnMS == 0 {
		p.MigrationLock.WarnMS = DefaultLockWarnMS
	}
	if p.MigrationLock.FailMS == 0 {
		p.MigrationLock.FailMS = DefaultLockFailMS
	}
	level := func(v *schema.PolicyLevel, def schema.PolicyLevel) {
		if *v == "" {
			*v = def
		}
	}
	if p.MigrationLint == "" {
		p.DefaultMigrationLint = true
	}
	if p.MigrationRewrite == "" {
		p.DefaultMigrationRewrite = true
	}
	level(&p.MigrationFailed, schema.PolicyFail)
	level(&p.MigrationRewrite, schema.PolicyWarn)
	level(&p.RollingCompatibility, schema.PolicyFail)
	level(&p.MigrationLint, schema.PolicyWarn)
	level(&p.PlanRegression, schema.PolicyWarn)
	level(&p.QueryRegression, schema.PolicyWarn)
	level(&p.LoadRegression, schema.PolicyWarn)
	level(&p.EgressSurprise, schema.PolicyFail)
	level(&p.WorkflowsUnverified, schema.PolicyFail)
	level(&p.CheckFailed, schema.PolicyFail)
	level(&p.Unevaluated, schema.PolicyFail)
	level(&p.MustHappen, schema.PolicyWarn)
	level(&p.InvariantHealed, schema.PolicyWarn)
	level(&p.Masking, schema.PolicyFail)
	level(&p.Cleanup, schema.PolicyFail)
	level(&p.Review, schema.PolicyWarn)
	level(&p.ServiceCrash, schema.PolicyFail)
	if p.Coverage != nil {
		level(&p.Coverage.Level, schema.PolicyWarn)
	}
}

// normalizeRoute cleans a safe or unsafe route pattern without destroying it.
//
// A pattern is a method and a path glob, "GET /api/*", or a bare glob that
// matches any method. That is what load.matchesAny reads and what every
// example in the documentation is written as.
//
// This function used to prefix anything not starting with a slash with one, so
// "DELETE /*" became "/DELETE /*". The matcher splits on the first space and
// compares the method exactly, and "/DELETE" is not "DELETE", so every
// documented pattern matched nothing. The safe list failing that way is loud,
// because a run that may send nothing refuses everything and says so. The
// unsafe list failing that way is silent: a list that matches nothing refuses
// nothing, and under a permissive safe list the deletes somebody wrote the
// entry to prevent were sent at production's rate.
//
// Only a method the matcher would actually compare is split off. A path
// carrying a space is not a method and stays whole, which is what it did
// before and what a strange entry should keep doing rather than becoming a
// second guess.
// normalizeLoadSQL fills the SQL workload's defaults.
//
// Absent block, nothing to fill. A manifest with no load.sql has not asked for
// a SQL workload, and inventing one here would put a block in every explain
// output for a feature nobody turned on.
func normalizeLoadSQL(l *schema.Load) {
	q := l.SQL
	if q == nil {
		return
	}
	if q.Source == "" {
		q.Source = schema.SQLDeclared
	}
	if q.Clients == 0 {
		q.Clients = DefaultSQLClients
	}
	if q.Duration == "" && q.Transactions == 0 {
		// Only when neither is set. A workload that says how many
		// transactions each client runs and nothing about time is a complete
		// declaration, and filling in a duration beside it would silently cap
		// a run its author sized in transactions.
		q.Duration = DefaultSQLDuration
	}
	if q.ThinkTime == "" {
		q.ThinkTime = DefaultSQLThinkTime
	}
	if q.MaxStatements == 0 {
		q.MaxStatements = DefaultSQLMaxStatements
	}
	if c, ok := confine(q.Script); ok && c != "" {
		q.Script = c
	}
	if q.Thresholds == nil {
		q.Thresholds = &schema.LoadSQLThresholds{}
	}
	// Only under the source that carries a baseline, which is the same
	// decision load.thresholds.p95_increase makes six lines up and for the
	// same reason. mean_increase divides a measured mean by the mean
	// pg_stat_statements recorded for that statement, and a declared statement
	// has never run before, so under declared the default would be a threshold
	// the report lists and nothing can ever be measured against.
	if q.Thresholds.MeanIncrease == 0 && q.Source == schema.SQLStatementStatistics {
		q.Thresholds.MeanIncrease = 0.25
	}
	if q.Thresholds.ErrorRate == 0 {
		q.Thresholds.ErrorRate = 0.01
	}
}

func normalizeRoute(r string) string {
	r = strings.TrimSpace(r)
	if method, rest, ok := strings.Cut(r, " "); ok && isHTTPMethod(method) {
		return strings.ToUpper(method) + " " + normalizePath(rest)
	}
	return normalizePath(r)
}

func normalizePath(p string) string {
	p = strings.TrimSpace(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return path.Clean(p)
}

// httpMethods is the set a route pattern may name.
//
// A closed list rather than "anything before a space", because a path is
// allowed to contain a space and reading one as a method would silently change
// what the pattern means. Upper cased on the way in, since the matcher
// compares without regard to case and two spellings of one method in a stored
// list is a difference a reader has to decide is meaningless.
var httpMethods = map[string]bool{
	"GET": true, "HEAD": true, "POST": true, "PUT": true, "PATCH": true,
	"DELETE": true, "OPTIONS": true, "TRACE": true, "CONNECT": true,
}

func isHTTPMethod(s string) bool { return httpMethods[strings.ToUpper(strings.TrimSpace(s))] }

func normalizeRuntime(m *schema.Manifest) {
	if m.Runtime == nil {
		m.Runtime = &schema.Runtime{}
	}
	r := m.Runtime
	if r.Provider == "" {
		r.Provider = schema.RuntimeLocal
	}
	if r.TTL == "" {
		r.TTL = DefaultTTL
	}
	if r.MaxTTL == "" {
		r.MaxTTL = DefaultMaxTTL
	}
	if r.IdleSleep == "" {
		r.IdleSleep = DefaultIdleSleep
	}
	if r.Domain == "" {
		r.Domain = DefaultDomain
	}
	r.Domain = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(r.Domain), "*."))
	if r.NamespacePrefix == "" {
		r.NamespacePrefix = DefaultNamespacePfx
	}

	// A target inherits everything it does not override, so a fleet of
	// clusters is one provider line and a list of contexts rather than the
	// same four settings repeated per target. Inheritance happens here rather
	// than at placement so that everything downstream, including the validator
	// and af check's explanation, reads one resolved target and cannot
	// disagree with the runtime about what it inherited.
	for i := range r.Targets {
		t := &r.Targets[i]
		t.Name = strings.ToLower(strings.TrimSpace(t.Name))
		if t.Provider == "" {
			t.Provider = r.Provider
		}
		if t.Domain == "" {
			t.Domain = r.Domain
		}
		t.Domain = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(t.Domain), "*."))
		if t.NamespacePrefix == "" {
			// The runtime block's, which normalization has already defaulted,
			// rather than the default itself. Reaching past the block for the
			// constant would mean a manifest that set namespace_prefix once
			// got it on the unplaced path and silently lost it on every
			// target, which is the shape of bug that only shows up as a
			// namespace nobody expected in a cluster.
			t.NamespacePrefix = r.NamespacePrefix
		}
		if t.KubeconfigContext == "" {
			t.KubeconfigContext = r.KubeconfigContext
		}
	}
}

func normalizeGitHub(m *schema.Manifest) {
	if m.GitHub == nil {
		m.GitHub = &schema.GitHub{}
	}
	g := m.GitHub
	if g.Mode == "" {
		g.Mode = schema.GitHubActions
	}
	setTrue(&g.Comment)
	if g.ForkPolicy == "" {
		// label, not always. A fork's code would otherwise run with the
		// environment's credentials on the strength of a stranger opening a
		// pull request.
		g.ForkPolicy = schema.ForkLabel
	}
	if len(g.TeardownOn) == 0 {
		g.TeardownOn = []string{"close", "merge", "ttl"}
	}
	sortStrings(g.TeardownOn)
}

func setTrue(p **bool) {
	if *p == nil {
		t := true
		*p = &t
	}
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// sanitizeName turns a directory name into a valid manifest name.
func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == ' ' || r == '.':
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	for strings.Contains(out, "--") {
		out = strings.ReplaceAll(out, "--", "-")
	}
	if len(out) > 40 {
		out = strings.Trim(out[:40], "-")
	}
	if out == "" {
		return "app"
	}
	return out
}

// normalizeAuth fills in the defaults an adapter can assume.
//
// Only where there is one right answer. auth.adapter defaults to auto because
// detection is better than a guess written into every manifest, and the Auth0
// connection defaults to the name Auth0 itself creates.
func normalizeAuth(m *schema.Manifest) {
	if m.Auth == nil {
		return
	}
	a := m.Auth
	if a.Adapter == "" {
		a.Adapter = schema.AuthAuto
	}
	if a.Adapter == schema.AuthAuth0 && a.Connection == "" {
		a.Connection = "Username-Password-Authentication"
	}
	if a.Table != nil {
		if a.Table.Schema == "" {
			a.Table.Schema = "public"
		}
		if a.Table.ID == "" {
			a.Table.ID = "id"
		}
		if a.Table.Email == "" {
			a.Table.Email = "email"
		}
	}
}

// Older drafts can still call a service optional after giving its
// address to the application. Do not add scheduler edges for URLs:
// two services can call each other after both have started.
func requireAddressedServices(m *schema.Manifest) {
	byName := map[string]*schema.Service{}
	var todo []string
	for i := range m.Services {
		s := &m.Services[i]
		byName[s.Name] = s
		if !s.Optional {
			for _, v := range s.Env {
				if host := schema.AddressHost(v.Value); host != "" {
					todo = append(todo, host)
				}
			}
		}
	}
	for len(todo) > 0 {
		s := byName[todo[0]]
		todo = todo[1:]
		if s == nil || !s.Optional {
			continue
		}
		s.Optional = false
		todo = append(todo, s.DependsOn...)
		for _, v := range s.Env {
			if host := schema.AddressHost(v.Value); host != "" {
				todo = append(todo, host)
			}
		}
	}
}
