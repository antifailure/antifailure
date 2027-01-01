package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// Runtime creates and destroys environments.
//
// It is deliberately small. Everything that decides what an environment should
// look like happens before a runtime is called: the manifest is resolved, the
// images are built, the database branch exists and its connection string is in
// hand. A runtime places containers, wires them to a network, waits for them
// to answer, and takes them away again. Keeping the decisions out of it is
// what makes a second runtime a package rather than a fork, because the
// Kubernetes one and the Docker one disagree about almost everything except
// this shape.
type Runtime interface {
	// Name identifies the runtime in output and in errors.
	Name() string

	// Capabilities declares what this runtime can do.
	//
	// It exists so that the conformance suite can skip a behavior by name
	// rather than silently pass one it never ran. Note what is deliberately
	// absent: there is no capability for containment. A runtime that cannot
	// keep an environment off the network is not a runtime this product has,
	// so the egress behaviors are not skippable and no field here can turn
	// them off.
	Capabilities() RuntimeCaps

	// Up creates the environment and returns it once every service that
	// declares readiness has answered.
	//
	// It is not atomic and does not pretend to be. Each resource is reported
	// through the spec's Journal callback before it is created, so that an
	// interrupt at any instant leaves something Down can remove. A runtime
	// that created three containers and then failed must leave those three
	// findable, not roll them back silently and lose the logs that explain
	// the failure.
	Up(ctx context.Context, spec EnvSpec) (Env, error)

	// Down removes everything belonging to an environment.
	//
	// It never stops at the first failure. A provider that is unreachable
	// must not strand the other resources, so each is attempted and what
	// could not be removed is returned.
	Down(ctx context.Context, envID string) (Teardown, error)

	// Status reports what is currently running for an environment.
	Status(ctx context.Context, envID string) (Env, error)

	// Inventory lists everything this runtime holds, for the leak detector.
	Inventory(ctx context.Context) ([]Resource, error)

	// Close releases the runtime's own resources.
	Close() error
}

// RuntimeCaps declares what a runtime supports.
//
// Every field gates something: a conformance behavior that is skipped by name,
// or a decision the engine makes about which path to take. Nothing else
// belongs here. A capability that gates nothing is a claim no code reads,
// which is how a provider ends up advertising something it does not do.
type RuntimeCaps struct {
	// Ingress reports that a web service is reachable from the machine that
	// called Up, at the URL Status returns. A runtime in a cluster the caller
	// cannot route to answers false, and says so rather than reporting a URL
	// that does not resolve.
	Ingress bool
	// Logs reports that the runtime implements LogReader.
	Logs bool
	// AttachesLocalDatabase reports that the runtime can put a database
	// container from the local daemon onto the environment's network. It is
	// false for anything running off this machine, where the only usable
	// database is one with an address the environment can already reach.
	AttachesLocalDatabase bool
}

// EnvSpec is everything needed to bring one environment up.
type EnvSpec struct {
	// EnvID identifies the environment. Every resource is labelled with it,
	// and teardown of one environment must never touch another's.
	EnvID string
	// Branch is the source control branch, for display.
	Branch string
	// Services are the containers to run, in the order they should start.
	Services []ServiceSpec
	// DatabaseURL is the connection string services receive. It is a secret
	// because it is one, and because a runtime that took a plain string would
	// eventually log it.
	DatabaseURL secret.Value
	// MigrationDatabaseURL is the connection string a service's migrate command
	// receives, where it differs from the one the service itself gets.
	//
	// It differs whenever the provider offers a pooled endpoint. An
	// application should use the pool; a migration must not, because a
	// transaction pooler does not support the session level features
	// migrations use, and the failure is a migration that half applies rather
	// than one that refuses. Zero means use DatabaseURL for both, which is
	// correct for a provider with no pool.
	MigrationDatabaseURL secret.Value
	// DatabaseRoutes are fixed relays to database branches selected by the
	// orchestrator. They are not manifest egress rules. The runtime resolves
	// and validates their destinations before creating any resources.
	DatabaseRoutes []DatabaseRoute
	// DatabaseCACertPEM is the database provider's public trust bundle. It is
	// installed separately from the HTTP inspection authority, whose private
	// key is held by the sidecar and must not authenticate database servers.
	DatabaseCACertPEM string
	// PublicPorts maps a service name to the host port it will be reachable
	// on, reserved before anything starts.
	//
	// Reserved up front, and not merely reported afterwards, because a service
	// has to be told its own address before it runs. An application that emails
	// a sign in link, redirects through OAuth, or hands a webhook a callback
	// builds an absolute URL, and inside a preview the only address that works
	// is one the runtime allocates. Without this, every such application sends
	// a link to its own container port: the agent that received one navigated
	// to http://localhost:3100 and got a connection refused, four minutes into
	// a workflow.
	PublicPorts map[string]int
	// Datastores are the names of stores the ENVIRONMENT provides, which a
	// service reaches by name the way it reaches another service.
	//
	// They are here because reaching one is not egress. Traffic inside an
	// environment does not go through the sidecar and is not decided against
	// the egress policy: a service calling another service, or the database,
	// is internal, and the runtime builds that list from the service names and
	// the database's alias. A datastore is neither. Without this the events
	// store an environment provides is the one internal address the policy
	// would refuse, and the decision log would show a blocked request to a
	// host called "events", which reads as the environment being broken rather
	// than as a list being short.
	Datastores []string
	// Egress is the policy the sidecar enforces.
	//
	// Nil means block everything. The runtime never decides what a rule means;
	// it hands the policy to the sidecar, which shares the decision code with
	// af net explain, so the two cannot disagree.
	Egress *schema.Egress
	// HostScopes confine the environment to its own tenant of a platform that
	// keeps every customer under one domain. The runtime hands them to the
	// sidecar beside the policy and decides nothing about them itself.
	//
	// They are not rules and are deliberately not written into Egress. A rule
	// can be outranked, and a manifest whose default is allow has no rule to
	// outrank: the confinement has to hold whatever the manifest says, so it
	// travels on its own and the engine applies it after the rules.
	HostScopes []HostScope
	// MockPacks are fixture packs from the repository, as raw JSON. The packs
	// that ship with the engine are always available and are not listed here.
	MockPacks []string
	// CodeNames and CodeValues are what the project's code writes itself, for a
	// rule in synth mode and empty without one. A name in a request, or a short
	// value of a few fixed fields, leaves for the model only when it is one of
	// these. No secret and no persona is on them.
	CodeNames  []string
	CodeValues []string
	// Emulators are the third party services answered inside the environment,
	// one per emulator an egress rule names.
	//
	// They are separate from Services because nothing about them comes from
	// the manifest except the name: the image, its digest, the port and the
	// variables belong to whoever registered the emulator, and were checked
	// when the registry validated the registration. A manifest that could
	// describe the container could describe any container.
	//
	// A runtime that cannot run them must REFUSE the environment rather than
	// start it without them. An emulate rule with no emulator behind it is an
	// environment whose S3 calls fail, reported as an environment that came
	// up, and the whole point of this list is that somebody is about to
	// believe their application was tested against S3.
	Emulators []EmulatorSpec
	// CloudResources are the cloud resources production's infrastructure as
	// code declares, to be created inside those emulators before any service
	// starts.
	//
	// An emulator comes up EMPTY, deliberately: every one of them is
	// configured to keep nothing, because a twin that inherited the last
	// twin's buckets would be reproducible only by accident. The consequence
	// is that a bucket, a queue and a table that exist in production exist
	// nowhere in the twin, so an application that reads its own bucket on
	// startup meets an emulator that has none. This is what closes that, and
	// it is on EnvSpec rather than inside the emulator declaration because it
	// is a fact about one environment's production, where an emulator
	// declaration is a fact about the build.
	//
	// Before any service, because the service is who the missing bucket is
	// served to.
	CloudResources []CloudResource
	// ModelEnv carries a model key to the sidecar, for a rule in synth mode.
	// It is passed as an environment variable rather than written into a
	// file, so a key never lands on disk.
	ModelEnv []string
	// SandboxCredentials are the values the sidecar substitutes for a rule in
	// sandbox mode, keyed by the name the rule refers to.
	SandboxCredentials map[string]secret.Value
	// CACertPEM is the environment certificate every service is told to trust.
	//
	// Empty when nothing in the policy needs to read inside TLS, in which case
	// no connection is ever terminated and no service needs to trust anything
	// it would not otherwise.
	CACertPEM string
	// CAKeyPEM is the matching private key, which goes to the sidecar alone.
	CAKeyPEM secret.Value
	// StanceJobs are commands the runtime runs to completion INSIDE the
	// environment, once every service is up, to bring a declared datastore to
	// the state its stance asks for.
	//
	// Inside rather than from the caller's machine, because that is the only
	// place the store has an address: a broker and a search index are
	// ordinary services on the environment's network with no published port,
	// and the whole point of the environment is that nothing outside it can
	// reach in. A job runs in a service's own image, on the same network,
	// with the same variables that service receives, which is what lets the
	// command be the product's own index command rather than something
	// written for this.
	//
	// After every service, because a job talks to one: creating a topic needs
	// the broker listening, and rebuilding a search index needs both the
	// index and whatever it reads. A failure here fails the environment. An
	// index nobody built and a broker with no topics look exactly like a
	// working twin until something reads them.
	StanceJobs []StanceJob
	// Journal records a resource before it is created. A runtime must call it
	// and must respect an error from it, because a resource created before it
	// was recorded is a resource teardown cannot find.
	Journal func(kind, id string) error
	// OnEmptyDatabase checks the branch immediately before the create step.
	OnEmptyDatabase func(context.Context, func() error) error
	// Progress receives human readable progress, already redacted.
	Progress func(line string)
}

// StanceJobName is what a runtime calls the one shot job that realizes a
// store's stance, and it is a contract rather than a convenience.
//
// A run records every resource it is about to create in the journal, and the
// journal is the only thing in this product that says what a PARTICULAR run
// did. The fidelity report reads it back to answer a question the manifest
// cannot: whether the environment in front of somebody was brought up by a
// build that creates topics, or by one that did not and left a broker with the
// same name, the same image and nothing in it.
//
// So the name a runtime journals has to be one the report can recognise, and
// composing it here rather than in each runtime is what keeps the two ends
// from drifting apart silently. A runtime that names it something else is not
// wrong in any way a test would catch: the environment comes up, the job runs,
// and the report quietly says unmeasured forever.
func StanceJobName(store string) string { return store + StanceJobSuffix }

// StanceJobSuffix is what StanceJobName appends, exported on its own because a
// runtime that keeps its one shot jobs around has to recognise them again.
//
// The Kubernetes runtime leaves the Job behind so that its logs still explain
// what happened, and Status then has to exclude it: a pod labelled bus-stance
// reported as a running service would put a container that has already exited
// into af status, into the fidelity report's services dimension, and into the
// count of what came up.
const StanceJobSuffix = "-stance"

// StanceJob is one command that realizes a datastore's declared stance.
//
// It carries the store rather than only the command so that a failure names
// the store somebody has to look at. "the search datastore could not be
// rebuilt" is a sentence a person acts on; a non-zero exit from a container
// called api-2 is not.
type StanceJob struct {
	// Store is the datastore in the manifest.
	Store string
	// Stance is what was declared for it, for the message.
	Stance string
	// Service names the service whose image and variables the command runs
	// with. The runtime looks it up in Services and refuses a name that is
	// not there rather than inventing a container.
	Service string
	// Command runs to completion. A non-zero exit fails the environment.
	Command string
}

// Line is what a run says it is doing about one store, and it lives here so
// that both runtimes say the same thing.
//
// A person reading `af up` on Docker and the same manifest on Kubernetes is
// entitled to the same sentence, and two runtimes each writing their own would
// diverge the first time one of them was edited. The default arm names the
// stance rather than guessing at it, because a stance this build does not
// recognise is a manifest written by a newer one.
func (j StanceJob) Line() string {
	switch schema.DatastoreStance(j.Stance) {
	case schema.StanceTopicsOnly:
		return "creating the declared topics and consumer groups, with no messages"
	case schema.StanceDerived:
		return "rebuilding it from the branch"
	default:
		return "applying the " + j.Stance + " stance"
	}
}

// EmulatorSpec is one emulator container to run inside the environment.
//
// It joins the environment's inner network and nothing else, so it has no
// route out. That is a property of the network rather than a promise made
// here: the local runtime creates the inner network with Docker's internal
// flag, which is the only setting that actually removes a container's route to
// the internet. Turning off IP masquerading looks like it should work and does
// not, and that was measured rather than assumed.
type EmulatorSpec struct {
	// Name is what an egress rule refers to, and what the sidecar's route is
	// keyed by.
	Name string
	// Image is the container image, pinned by digest. The registry refuses a
	// registration whose image is pinned by a tag, because an emulator
	// answers for a production API and a tag that moves changes what an
	// environment was tested against with nothing in the repository changing.
	Image string
	// Port is the port inside the container the sidecar forwards to.
	Port int
	// Env is what the container is started with.
	Env map[string]string
	// Command overrides the image's own command. Empty uses the image's.
	//
	// For Google there is no other way to say which emulator is meant: the
	// Cloud CLI image ships four of them behind one entrypoint.
	Command []string
	// Maintainer records who stands behind the image, as the registration
	// declared it. Carried so a runtime can report it, never so a runtime can
	// decide with it.
	Maintainer string
	// Companions are containers this emulator does not work without, such as
	// the MSSQL instance the Azure Service Bus emulator refuses to start
	// without.
	//
	// They join the environment's inner network on exactly the same terms as
	// the emulator, so they have no route out either. A runtime that starts
	// the emulator and not its companions produces an emulator that never
	// becomes ready, reported as a slow start.
	Companions []EmulatorCompanion
	// InSidecar reports whether this emulator runs inside the sidecar process
	// rather than in a container. When true, Image, Port, Env, Command and
	// Companions must be empty/zero, and the sidecar will answer the emulator's
	// routes directly.
	InSidecar bool
}

// EmulatorCompanion is a container an emulator does not work without.
//
// It carries no Port, because nothing outside the environment addresses it:
// the emulator reaches it by name on the environment's own network and the
// sidecar never forwards to it. That is the difference between a companion
// and a second emulator, and it is why this is a separate type rather than
// another EmulatorSpec.
// CompanionHost is the hostname a companion answers to on the environment's
// network, given the emulator that declares it and its ONE BASED position in
// that emulator's Companions.
//
// A function rather than a convention somebody writes out, because a
// registration has to put this string into the PRINCIPAL's environment at
// declaration time: Azure's Service Bus emulator dials SQL by name and its own
// default is the literal sql_container_alias, so the emulator has to be told
// where its companion is before either container exists. A name derived from
// anything only known at runtime could not be written there at all.
//
// The position rather than a name the registration chooses, because a name is
// an address on the environment's network and the addresses are the engine's
// to hand out. A registration free to pick one could pick a service's.
func CompanionHost(emulator string, index int) string {
	return fmt.Sprintf("af-emu-companion-%s-%d", emulator, index)
}

type EmulatorCompanion struct {
	// Name is what it answers to on the network, within the emulator's own
	// namespace, so two emulators may each have a companion called "db".
	Name string
	// Image is the container image, pinned by digest.
	Image string
	// Env is what the container is started with.
	Env map[string]string
	// Command overrides the image's own command.
	Command []string
	// Maintainer records who stands behind the image.
	Maintainer string
}

// ServiceSpec is one container to run.
type ServiceSpec struct {
	// Name is the manifest service name.
	Name string
	// Image is the built image reference.
	Image string
	// Kind is web, worker, or cron.
	Kind string
	// Args replaces the image's default arguments and keeps its entrypoint.
	Args []string
	// Command replaces the image's start with a shell command.
	Command string
	// Port is the port the service listens on inside the container. Zero
	// means it does not listen.
	Port int
	// PortGuessed means init supplied the port as a starting point.
	PortGuessed bool
	// HealthPath is the path to poll for readiness. Empty means the runtime
	// waits for the port to accept a connection instead.
	HealthPath string
	// HealthTimeout bounds the wait. Zero uses the runtime's default.
	HealthTimeout time.Duration
	// Env are additional variables. Values are secrets because some of them
	// are, and separating the two at this layer means guessing.
	Env map[string]secret.Value
	// PublicURLNames receive the service address after publication.
	PublicURLNames []string
	// CreateIfEmpty runs once before the migration on an empty branch.
	CreateIfEmpty string
	// Optional lets the rest of the app start if this service fails.
	Optional bool
	// SkipReason records a build or pull that failed before launch.
	SkipReason string
	// DependsOn names services that must be ready first.
	DependsOn []string
	// Migrate is a command to run to completion before the service starts.
	Migrate string
	// Replicas is how many instances of this service to run. Zero means one,
	// which is what every caller that predates instance counts sends.
	//
	// The number is here rather than being expanded into that many
	// ServiceSpecs by the caller, because the instances share one name, one
	// migration and one dependency edge. A runtime that was handed three
	// specs would run one migration each, publish three ingresses, and let a
	// dependant start when the first of the three was ready, and every one of
	// those is wrong.
	Replicas int
	// CPUMillis is the CPU one instance is given, in thousandths of a core,
	// and MemoryBytes is the memory. Zero means the manifest named no size.
	//
	// Numbers rather than the manifest's strings, resolved once where the
	// manifest is read. Two runtimes parsing "512Mi" for themselves are two
	// chances to disagree about what it means, and the disagreement would
	// surface as one runtime enforcing a cap the other did not, which is a
	// worse failure than neither enforcing it: the environment that passes
	// locally and is killed on the cluster looks like a flaky cluster.
	//
	// Each is the REQUEST and the LIMIT, not a request with a larger limit
	// behind it. schema.Resources carries the reasoning.
	CPUMillis   int64
	MemoryBytes int64
}

// RunMigration keeps both commands on the same image and connection.
// A missing or failed check must never authorize a create command.
func (spec EnvSpec) RunMigration(ctx context.Context, s ServiceSpec, run func(string) error) error {
	if s.CreateIfEmpty != "" {
		// The checked branch and the target of the command must agree.
		// A service setting otherwise wins over the runtime's DATABASE_URL.
		if override, ok := s.Env["DATABASE_URL"]; ok && (override.IsZero() || override.Reveal() != spec.MigrationDatabaseURL.Reveal() && override.Reveal() != spec.DatabaseURL.Reveal()) {
			return fmt.Errorf("%s overrides DATABASE_URL, so the target of create_if_empty cannot be verified", s.Name)
		}
		if spec.OnEmptyDatabase == nil || s.Migrate == "" {
			return errors.New("cannot verify that the app database is empty")
		}
		if err := spec.OnEmptyDatabase(ctx, func() error { return run(s.CreateIfEmpty) }); err != nil {
			return err
		}
	}
	return run(s.Migrate)
}

// Instances is how many containers or pods this service asks for.
//
// The single place zero is read as one. Every runtime goes through it, so a
// runtime cannot decide for itself that an unset count means something else,
// and there is one line to read to find out what an omitted replicas key does.
func (s ServiceSpec) Instances() int {
	if s.Replicas < 1 {
		return 1
	}
	return s.Replicas
}

// Env is a running environment.
type Env struct {
	// EnvID identifies it.
	EnvID string
	// Services is what is running, with the URL each can be reached at.
	Services []RunningService
	// NetworkID is the runtime's network identifier.
	NetworkID string
	// CreatedAt is when it came up.
	CreatedAt time.Time
	// ProxyReady reports whether the egress sidecar is running. When it is
	// not, the environment has no route out at all.
	ProxyReady bool
}

// URL returns the address of the first web service that has one, in the order the
// runtime lists them. That can be another service than the manifest's first, so the
// engine asks URLOf.
func (e Env) URL() string {
	for _, s := range e.Services {
		if s.Kind == "web" && s.URL != "" {
			return s.URL
		}
	}
	return ""
}

// URLOf returns the address of the named service, and nothing when that service is
// not running or has no address. It never answers with another service's. Which
// service a run opens is the manifest's to say, in OpenedService.
func (e Env) URLOf(service string) string {
	for _, s := range e.Services {
		if s.Name == service {
			return s.URL
		}
	}
	return ""
}

// NotStarted marks a service that the app could start without.
const NotStarted = "not started"

// Skipped keeps the reason after the runtime removes the container.
func (s ServiceSpec) Skipped(reason string) RunningService {
	return RunningService{Name: s.Name, Kind: s.Kind, State: NotStarted, Detail: reason}
}

// RunningService is one container in a running environment.
type RunningService struct {
	// HealthWait is the part of health_timeout used by the initial
	// readiness checks. The opening page gets the remaining retries.
	HealthWait time.Duration `json:"-"`
	// GatewayPeers identifies the service instances during the opening
	// page check. Container addresses are local to this run.
	GatewayPeers []string `json:"-" yaml:"-"`
	// Name is the manifest service name.
	Name string
	// Kind is web, worker, or cron.
	Kind string
	// ContainerID is the runtime's identifier.
	ContainerID string
	// URL is where it can be reached from the host, when it listens.
	URL string
	// Ready reports whether it answered its readiness check.
	Ready bool
	// State is the runtime's own word for what it is doing.
	State string
	// Detail explains a state that is not running, such as an exit code.
	Detail string
	// Instances is how many of this service the runtime is actually running.
	//
	// One entry per service and a count on it, rather than one entry per
	// instance. A Deployment with three replicas is one service in the
	// manifest, and reporting it three times would make af status disagree
	// with the file somebody wrote. The count is what makes the difference
	// between three asked for and three running visible at all: without it a
	// runtime that started one of the three reports exactly what a correct
	// one does.
	//
	// Zero from a runtime that predates instance counts, which every reader
	// has to treat as one rather than as none.
	Instances int
	// CPUMillis and MemoryBytes are the size the runtime ACTUALLY applied to
	// this service, read back off the running object rather than echoed from
	// the spec. Zero where no size was asked for, and zero from a runtime
	// that cannot report one.
	//
	// Read back, because echoing the request would make this field agree with
	// the manifest whether or not anything was applied, which is exactly the
	// shape the instance count had before Instances was checked from inside a
	// container. A runtime that accepts a memory cap and sets none reports
	// what a correct one reports, and the only thing that tells them apart is
	// asking the object.
	CPUMillis   int64
	MemoryBytes int64
	// ExitCode is the code a finished service exited with, and nil while it
	// is still running or where the runtime cannot say.
	//
	// Detail carries the same fact in the runtime's own words, and that is
	// the problem: "Exited (9) 3 seconds ago" and a terminated container
	// status are the same event in two formats, so anything that wanted the
	// number parsed one of them with a regular expression. The conformance
	// suite needs it for every behavior that asks whether a service could
	// reach a host, because the answer is the probe's exit code, so the
	// number is part of the contract rather than a detail of Docker's
	// phrasing.
	ExitCode *int
}

// Teardown is what Down managed to remove, and what it could not.
type Teardown struct {
	// Removed counts resources that are gone.
	Removed int
	// Pending lists what could not be removed, with the reason. A non empty
	// list is why af down exits 10 rather than 0: something is still there,
	// and reporting success would be a lie somebody pays for later.
	Pending []PendingResource
}

// PendingResource is one thing teardown could not remove.
type PendingResource struct {
	Kind   string
	ID     string
	Reason string
	// Unproven says that it stays only because nobody can tell who made it. It may be
	// somebody else's.
	Unproven bool
	// Sessions says that it is a database that can still hold the sessions of real
	// people. It counts against the run, whoever made it, and a person has to delete it.
	Sessions bool
}

// LogReader is implemented by a runtime that can return a service's output.
//
// Optional rather than part of Runtime, because it is the one capability a
// runtime can honestly lack: reading logs out of a cluster the caller cannot
// reach is not something to fake. A runtime that does not implement it
// declares Logs false, and the command that wanted them says which runtime
// could not supply them instead of printing nothing.
type LogReader interface {
	// Logs returns recent output from an environment's services, already
	// redacted. An empty service name means every service.
	Logs(ctx context.Context, envID, service string, tail int) ([]LogLine, error)
}

// LogLine is one line of a service's output.
type LogLine struct {
	// Service is which service wrote it.
	Service string
	// Stream is "stdout" or "stderr".
	Stream string
	// Text is the line, already redacted.
	Text string
}

// ServiceWatcher is implemented by a runtime that can say how a service ended.
//
// Optional, like LogReader. A run on a runtime without it says that nobody
// looked for crashes, which is not the same as there being none.
type ServiceWatcher interface {
	// ServiceInstances lists every running or ended copy of every service.
	// Containers that prepare the environment, such as a migration, are not in
	// it.
	ServiceInstances(ctx context.Context, envID string) ([]ServiceInstance, error)
	// ServiceLog calls line for each log line written after from, oldest first,
	// and answers where to go on from, also beside an error. ended reads the run
	// that in.Ended describes, also when the service has been started again since,
	// and ErrRunGone says that its log is no longer there. Otherwise the run that
	// was going when in was listed is read, and a line it has not finished writing
	// is left for the next read. An error from line ends the read and is returned.
	//
	// The lines are those of that run and not of the one after it. A runtime that
	// finds them gone gives an error and no line.
	//
	// THE TEXT IS NOT REDACTED. A private key is many lines and a read can begin
	// in the middle of one, so the reader that follows the log from look to look
	// removes secrets, before it keeps anything.
	ServiceLog(ctx context.Context, envID string, in ServiceInstance, ended bool,
		from LogPosition, line func(at time.Time, text string) error) (LogPosition, error)
}

// ErrRunGone is the answer for the log of a run that the runtime no longer has.
var ErrRunGone = errors.New("the log of that run is gone, because the service has ended again since")

// LogPosition is how far a service's log has been read: the time of the last
// line of each stream. They are apart because a line of one can be unfinished
// while the other goes on. A runtime that keeps one log uses Out.
type LogPosition struct {
	Out, Err time.Time
	// Run is the run that wrote the last line, where a service is started again in
	// place. It lets the next read prove whose log it was given.
	Run string
}

// ServiceInstance is one copy of a service, as the runtime sees it now.
type ServiceInstance struct {
	// Service and Kind are the manifest's name and web, worker or cron.
	Service string
	Kind    string
	// ID is the runtime's identifier and Name what its log is read by.
	ID   string
	Name string
	// Running is false for a copy that ended and was not started again.
	Running bool
	// RunID names the run that is going, where a runtime starts a service again in
	// place. The service can have been started again by the time its log is read.
	RunID string
	// StartedAt is when the current run began, or the last one if it ended.
	StartedAt time.Time
	// Restarts is how often the runtime has started it again.
	Restarts int
	// Ended is the most recent end, and nil when it never ended.
	Ended *ServiceEnd
}

// ServiceEnd is how one run of a service ended.
type ServiceEnd struct {
	// RunID names that one run, where a runtime starts a service again in place.
	RunID       string
	ExitCode    int
	OutOfMemory bool
	StartedAt   time.Time
	At          time.Time
}

// CloudResource is one cloud resource that production's infrastructure as code
// declares, in the vocabulary the declaration itself uses.
//
// Type is the provider's own resource type, spelled as the infrastructure as
// code spells it: aws_s3_bucket, google_pubsub_topic. Inventing a second
// vocabulary here would mean a mapping nobody could check against the source,
// and the source is the only thing that says what production has.
//
// Attributes are the declaration's own fields under its own keys, as strings,
// because what is done with them is to put them into a request or to report
// that they were not. A value that arrives as a number, a boolean or a list is
// whatever the reader wrote it out as, and a reader that cannot render one
// leaves it out, which is reported rather than assumed away.
//
// It lives here rather than in pkg/emulator because it is what two sides meet
// at: whatever reads production's infrastructure as code fills it, and the
// runtime that seeds the emulators consumes it. pkg/emulator cannot hold it,
// since pkg/extension imports this package and pkg/emulator imports
// pkg/extension, so a type here that named one there would be a cycle.
type CloudResource struct {
	Type       string            `json:"type"`
	Name       string            `json:"name"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// Attr reads one attribute, and reports whether the declaration carried it.
func (c CloudResource) Attr(key string) (string, bool) {
	v, ok := c.Attributes[key]
	return v, ok
}
