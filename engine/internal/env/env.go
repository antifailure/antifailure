// Package env brings an environment up and takes it down.
//
// It is the only place that knows the order of operations, and the order is
// the product: acquire the branch lock, open the state database, record an
// intent for every resource before it exists, branch the database, build the
// services, place them on a sealed network, and report where they are. Each
// of those steps lives in a package that does not know about the others, which
// is what keeps them testable, and this is where they are put in a line.
//
// The rule that shapes it: nothing is created before it is recorded. A
// resource made before its journal entry is a resource teardown cannot find,
// and an environment nobody can tear down is worse than one that failed to
// come up.
package env

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/codewords"
	dblabdb "github.com/antifailure/antifailure/engine/internal/db/dblab"
	dockerdb "github.com/antifailure/antifailure/engine/internal/db/docker"
	neondb "github.com/antifailure/antifailure/engine/internal/db/neon"
	pgurldb "github.com/antifailure/antifailure/engine/internal/db/pgurl"
	supabasedb "github.com/antifailure/antifailure/engine/internal/db/supabase"
	xatadb "github.com/antifailure/antifailure/engine/internal/db/xata"
	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/envcert"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/golden"
	"github.com/antifailure/antifailure/engine/internal/hostshell"
	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/lock"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/mockpack"
	"github.com/antifailure/antifailure/engine/internal/model"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/k8s"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/scheduler"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/internal/telemetry"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/internal/webhook"
	"github.com/antifailure/antifailure/engine/pkg/edition"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// shellQuote leaves a word made only of characters no shell treats specially
// alone, and wraps anything else in single quotes, which is the one quoting in
// which nothing but the quote itself is special. Same behavior as
// engine/internal/explore/steer.go shellQuote.
func shellQuote(s string) string {
	plain := s != ""
	for _, r := range s {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
		digit := r >= '0' && r <= '9'
		if !letter && !digit && !strings.ContainsRune("/_.:-=", r) {
			plain = false
			break
		}
	}
	if plain {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// StateDir is where local state lives, relative to the repository root.
const StateDir = ".antifailure"

// storeDestroyWait bounds how long a datastore Destroy call may wait.
// This prevents a local Docker-backed store from holding up the entire
// teardown indefinitely when the daemon is unresponsive.
const storeDestroyWait = 60 * time.Second

// Options configure an orchestrator.
type Options struct {
	// VerifyOpeningPage makes af up wait for the page before reporting success.
	VerifyOpeningPage bool
	// goOn is set by MarkFreshDatabase, see keepUnproven. The second app copies of a run
	// are made from the same options, so they share it.
	goOn *notNew
	// Root is the repository root, where the manifest and .antifailure live.
	Root string
	// Manifest is the loaded, validated manifest.
	Manifest *schema.Manifest
	// Branch is the source control branch this environment is for.
	Branch string
	// Repository is owner/name, spelled the way the forge spells it.
	//
	// Reported on every lifecycle event and used for nothing locally, because
	// the control plane cannot hold an environment without it: its
	// environments table joins repositories on a NOT NULL column. Empty is a
	// real state, not a bug, and means this engine is running somewhere with
	// no forge to ask, such as a checkout with no remote.
	Repository string
	// PullRequest is the number of the pull request this environment is for,
	// or zero when it is a branch rather than a proposal.
	PullRequest int
	// Clock is the time source.
	Clock clock.Clock
	// Progress receives human readable lines, already redacted.
	Progress func(string)
	// BuildRoot is the tree images are built from. Empty means Root.
	//
	// The oracle is the only caller that sets it. It brings a second
	// environment up from a checkout of an older revision, and everything
	// except the source being compiled has to stay the same or the comparison
	// measures the harness instead of the change: the same manifest, the same
	// secrets, the same egress policy, the same personas.
	//
	// Splitting the build context out rather than the whole root is what keeps
	// the journal, the state database and the artifacts in the repository. A
	// journal inside a directory the run deletes afterwards is a journal
	// teardown cannot read, and an environment nobody can tear down is the leak
	// this product exists to prevent.
	BuildRoot string
	// SeedRoot is the tree database.seed runs in, when that is not Root. The golden
	// made there is of no use to anybody else, so it is always a new one.
	SeedRoot string
	// PinGolden forces the database branch to come from this golden version
	// instead of the newest verified one, and suppresses the scheduled refresh.
	//
	// Also the oracle's. Both sides of a comparison have to branch ONE golden
	// or the diff is a diff of two different databases, and the refresh that
	// ordinarily runs between two environments coming up would silently make
	// them two. The candidate comes up first and the baseline is pinned to
	// whatever the candidate used.
	PinGolden string
	// BranchImage is the database build this environment's branches run,
	// instead of the golden's own, with the golden's data directory copied onto
	// it.
	//
	// The load comparison's, and the reason it exists is the one experiment the
	// baseline mechanism could not express. The oracle's rule is that only the
	// application varies and everything else comes from the candidate's
	// manifest, and database.image lives in that manifest, so both sides of
	// every comparison ran one database build. Somebody comparing two builds of
	// their own storage engine needs the opposite: one application, one golden,
	// two databases. This is the field that lets a side say which build opens
	// the rows, and it is empty for every other caller, which is what keeps an
	// ordinary `af up` branching exactly the image it always did.
	BranchImage string
	// Rebuild forces images to be built even when an identical one exists.
	Rebuild bool
	// FreshDatabase makes the run reset the environment's database even when
	// the environment is already up. Set by af ci, af test --ci and af up
	// --fresh. See guardedBranch.
	FreshDatabase bool
	// TakeOver makes Down remove an environment that no checkout on this machine
	// can be found for. Set by af down --take-over.
	TakeOver bool
	// LockWait is how long a session waits for another process to release
	// the branch lock before refusing with AF-RUN-003.
	//
	// Zero, the default and what every command line caller wants, refuses at
	// once: a person at a terminal is told who holds the branch and decides.
	// The MCP server sets it, so that a second server on the same checkout
	// queues behind a short operation the first is in the middle of and is
	// refused, naming the holder, only when it is a long one.
	LockWait time.Duration
	// Verbose streams the full build output.
	//
	// Off by default. A Docker build prints a line per instruction and a line
	// per layer, and seventeen of those between "building web" and "web is
	// ready" buries the two lines somebody actually wanted. The output is kept
	// either way and printed in full when the build fails, which is the only
	// time it explains anything.
	Verbose bool
	// Redactor is applied to everything that reaches a log or an artifact.
	Redactor *redact.Redactor
	// Getenv reads the environment this command is running in, for sandbox
	// credentials. Nil uses the process environment.
	Getenv func(string) string
	// ControlPlaneURL and ControlPlaneToken are the credential af login stored
	// on this machine, resolved by the CLI and passed through to telemetry.
	//
	// BOTH OR NEITHER. An address on its own would turn on the GitHub Actions
	// identity exchange for every CI run in the world, which attachControlPlane
	// deliberately leaves off unless a repository has said it uses a control
	// plane. They are set together, only when a credential was actually found,
	// so a machine nobody has signed in behaves exactly as it did before.
	ControlPlaneURL   string
	ControlPlaneToken string
	// Secrets is where declared variables are looked up. Nil builds the
	// default chain: this process's environment, then a .env beside the
	// manifest, then the encrypted local store.
	Secrets *secrets.Chain
	// Version is the engine version, reported as a trace attribute so that a
	// span can be attributed to the build that produced it.
	Version string
	// Extensions is consulted before an environment is created. Nil uses the
	// process-wide registry, which in the community build is empty, so the
	// check costs one function call that returns nil.
	//
	// It can only refuse. There is no way for a hook to permit something the
	// manifest does not, because a hook that could widen an egress rule would
	// be a way to change what an environment reaches without changing the
	// repository, and that is the thing this system exists to prevent.
	Extensions *extension.Registry
	// envID keeps the name of a copy for an orchestrator that works on the same one. In
	// the middle of a start nothing may stand under it, and it must not change then.
	envID string
}

// Orchestrator runs the lifecycle for one environment.
type Orchestrator struct {
	// learned says the declared secrets were looked up once. See learnSecrets.
	learned sync.Once
	// short are secrets the redactor refuses, and unhidden is what was said
	// about those that nothing can recognise.
	short, unhidden []string
	// unreadSecrets are the declared names whose value could not be read, so
	// nothing can recognise it in what a service wrote.
	unreadSecrets []string
	learning      sync.Mutex
	// shown holds what shareLog printed.
	shown sync.Map

	opts     Options
	envID    string
	naming   naming
	progress func(string)
	// change is what ReadChange read, nil until it is called.
	change *extent
	// readDecisions reads the egress log. Nil in production, where Decisions is
	// used; the tests set it to feed markSynthesized a log or a read failure.
	readDecisions func(ctx context.Context, limit int) ([]local.Decision, error)

	// connectInvariants opens a connection for the manifest's invariants. Nil in
	// production, where it is the environment's own database.
	connectInvariants invariant.Connector

	sinks []events.Sink
	// goldenSessions is what maskDatabase emptied, for verifyDatabase to sign.
	goldenSessions *personas.EmptiedSessions
	// ephemeralTTL, when positive, is the lifetime this orchestrator stamps on
	// the environment it creates INSTEAD of the manifest's runtime.ttl. It is
	// set by MarkEphemeral for a throwaway run, af ci above all: a run bounded
	// by its own budget has no use for the day-long default lifetime, and the
	// day is exactly what turns a crashed run into a day of paying for an
	// environment nobody will look at again. A short lifetime bounded by the
	// run's budget means the reaper collects a leaked run env within the hour
	// rather than the next day. Zero leaves the manifest's ttl in force, which
	// is what af up, the oracle's baseline and every long-lived environment
	// want.
	ephemeralTTL time.Duration
	// beforeMigrations reads the pinned copy before any service can change it.
	beforeMigrations func(context.Context, *session)
	// filled is the golden that this run made from SeedRoot, for the one who deletes it.
	filled string
	// seededAt is when the seed command of this run ended, and seedTook how long it ran.
	seededAt time.Time
	seedTook time.Duration
	// replacedKeys is what masking says about JSON, for the report of the copy. It is not
	// in the session, because seeds that run beside each other share one.
	replacedKeys []verify.ReplacedKeys
	// seedPath holds the stand ins of an old seed, before the programs on PATH.
	seedPath string
	// seedLimit is how long a seed may run that is only compared. An old one that waits
	// for a container waits for ever, because it reaches none.
	seedLimit time.Duration
	// personaTree is where the persona command runs when that is not Root: the version
	// before the change, for a copy that must hold nothing of the change.
	personaTree string
	// seeds is what seedEffect found, which takes long and does not change. The second
	// environment of this run shares it.
	seeds *seedAnswer
	// noCache is set by MarkNoCache for a run that must execute every check again
	// rather than answer from an earlier run. See RunChecks.
	noCache bool
	// people are the accounts made last, for a pass that must not make them again: the
	// page check still uses the sessions of the workflows.
	people *personas.Result
	// A rolling copy can have a temporary name when another checkout owns the usual one.
	// This only points to it. scratchBranch wrote it into the journal before it was made,
	// so af down removes it after a killed run, and both removals ask guardedDestroy.
	rollingBranch *provider.Branch
	// seen is shared with the copies made for a comparison and for the page checks.
	seen *seenAddresses
	// browser is what this run learned about the browsers and devices it drove.
	browser browserWatch
	// buildWith replaces the container builder, and is set only by tests. See
	// runBuild.
	buildWith func(context.Context, build.Request) (build.Result, error)
	// buildParallel is how many service builds run at once. Zero means
	// buildParallelDefault. Only tests set it; af up uses the default.
	buildParallel int
	// onStep, when set, is told each step that must happen in a fixed order
	// relative to the mail clear: "persona" when the persona step begins. Only
	// tests set it, so the order can be observed without Docker or Postgres.
	// Production leaves it nil and noteStep does nothing.
	onStep func(step string)
	// progressMu keeps a block of progress lines together. See say.
	progressMu sync.Mutex
	// predictStores replaces goldenDatastoreNames for the overlapped build, and
	// is set only by tests. See predictedStores.
	predictStores func(*schema.Manifest) []string
	// applied is the rule each column was masked with, for the report of the copy.
	// Not in the session, because seeds that run beside each other share one.
	applied string
	// limits are the time limits of production, for the same report.
	limits *verify.ProductionLimits
}

// MarkEphemeral bounds the lifetime of the environment this orchestrator
// creates to a throwaway run's budget rather than the manifest's day-long
// default.
//
// Called by af ci and the other run-once commands after the orchestrator is
// built and before it brings an environment up. The value is the run's own
// budget plus a grace, so an environment that outlives a CRASHED run, where the
// deferred teardown never fired, is collected by the reaper within that budget
// rather than a day later. The normal path still tears the environment down at
// the end of the run; this is the backstop for the path where the process
// dies before it can.
//
// A non-positive value is ignored, so a caller that could not work out a budget
// leaves the manifest's lifetime in force rather than stamping an environment
// with no lifetime at all. It never lengthens a lifetime: the caller is
// expected to pass min(budget+grace, runtime.ttl), and stamping is the same
// code either way, so a value longer than the manifest's ttl would simply be
// a longer-lived throwaway, never an escape from the ceiling max_ttl fixes.
func (o *Orchestrator) MarkEphemeral(ttl time.Duration) {
	if ttl > 0 {
		o.ephemeralTTL = ttl
	}
}

// ControlPlane reports where this orchestrator will report, and with what.
//
// Two empty strings mean nowhere, which is the ordinary state of a laptop.
//
// It exists because the credential travels CLI -> Options -> telemetry as two
// struct field copies, and a copy that is forgotten is invisible from every
// direction: the engine still builds, still runs, and still reports to nobody,
// which is the state af login was in for as long as it existed. This is what
// lets the CLI assert its half of that chain rather than trusting the literal.
func (o *Orchestrator) ControlPlane() (string, string) {
	return o.opts.ControlPlaneURL, o.opts.ControlPlaneToken
}

// New returns an orchestrator for a branch.
func New(opts Options) (*Orchestrator, error) {
	if opts.Manifest == nil {
		return nil, aferrors.Coded(aferrors.AFMAN001, "path", opts.Root)
	}
	if opts.Clock == nil {
		opts.Clock = clock.New()
	}
	if opts.Redactor == nil {
		opts.Redactor = redact.New()
	}
	progress := opts.Progress
	if progress == nil {
		progress = func(string) {}
	}
	// The overlapped build prints from its own goroutine while the database
	// side prints from this one. The lock makes each call write one whole line,
	// so the two sides never interleave inside a line.
	var lineMu sync.Mutex
	unlocked := progress
	progress = func(line string) {
		lineMu.Lock()
		defer lineMu.Unlock()
		unlocked(line)
	}
	id, unsure := opts.nameCopy(context.Background())
	return &Orchestrator{opts: opts, envID: id, naming: naming{given: id, unsure: unsure}, progress: progress, seeds: &seedAnswer{}, seen: &seenAddresses{}}, nil
}

// EnvID returns the identifier for a project and branch shared across checkouts.
//
// Deterministic, so running af up twice on one branch addresses the same
// environment rather than making a second one. Short and lowercase, because it
// becomes part of a container name, a network name, and a hostname, and the
// strictest of those is the hostname. A hash tail is appended because branch
// names collide once they are cut to fit: feature/add-billing-to-the-checkout
// and feature/add-billing-to-the-cart share their first twenty characters.
func EnvID(project, branch string) string {
	return LocalEnvID("", project, branch)
}

// LocalEnvID includes the canonical workspace in the hash, never the visible name.
func LocalEnvID(root, project, branch string) string {
	return scopedEnvID(dockerutil.ProjectScope(root), project, branch)
}

func scopedEnvID(scope, project, branch string) string {
	if branch == "" {
		branch = "default"
	}
	key := project + "\x00" + branch
	if scope != "" {
		key += "\x00" + scope
	}
	sum := sha256.Sum256([]byte(key))
	return trimForName(project, 12) + "-" + trimForName(branch, 16) + "-" + hex.EncodeToString(sum[:])[:6]
}

var unsafeInName = regexp.MustCompile(`[^a-z0-9]+`)

func trimForName(s string, max int) string {
	s = unsafeInName.ReplaceAllString(strings.ToLower(s), "-")
	s = strings.Trim(s, "-")
	if s == "" {
		s = "x"
	}
	if len(s) > max {
		s = strings.Trim(s[:max], "-")
	}
	if s == "" {
		s = "x"
	}
	return s
}

// EnvID reports the identifier this orchestrator works on.
func (o *Orchestrator) EnvID() string { return o.envID }

// Branch reports the branch the environment is keyed on.
//
// Exported so that a command can say where it is, rather than printing the
// identifier alone: the identifier is the branch with the punctuation taken
// out and a hash on the end, which is not something a reader can check against
// the branch they think they are on.
func (o *Orchestrator) Branch() string { return o.opts.Branch }

// noteStep tells the test hook, if there is one, that a step has begun. See
// onStep.
func (o *Orchestrator) noteStep(step string) {
	if o.onStep != nil {
		o.onStep(step)
	}
}

// buildRoot is the tree images are built from.
func (o *Orchestrator) buildRoot() string {
	if o.opts.BuildRoot != "" {
		return o.opts.BuildRoot
	}
	return o.opts.Root
}

// AddSink subscribes something to the event stream for every lifecycle this
// orchestrator runs from now on.
//
// Call it before Up, Down, or Status. The bus does not exist between commands,
// so a sink is not attached to a bus here; it is remembered and attached to
// each session as that session opens, and closed with it. That is what lets a
// caller hand over a dashboard without knowing when the bus is created or
// having to close it.
//
// This is the whole reason the engine emits anything. Before af up --hud there
// was a bus with no subscribers, and every event it published was delivered to
// nobody.
func (o *Orchestrator) AddSink(s events.Sink) {
	if s == nil {
		return
	}
	o.sinks = append(o.sinks, s)
}

// emit publishes one event to whatever sinks the caller attached.
//
// It tolerates a nil session and a session with no bus. Those are real states:
// a failure inside open returns before there is a bus, and the alternative to
// tolerating them here is a nil check repeated at every call site plus a panic
// the first time one is forgotten.
//
// Nothing goes out while nobody can say whose environment this is. Another
// checkout can have one under the same id, and the control plane would take what
// is said here for that one: failed, or gone.
func (o *Orchestrator) emit(s *session, level events.Level, t events.Type, msg string, f ...events.Field) {
	if s != nil && s.unsure != nil {
		return
	}
	o.emitFor(s, o.envID, level, t, msg, f...)
}

// emitFor names the environment the event is about, which is not always the
// checkout's own. A sweep removes an environment it is not running inside, and
// stamping o.envID on that teardown advances the wrong environment's row in
// the control plane, so the target travels explicitly.
func (o *Orchestrator) emitFor(s *session, envID string, level events.Level, t events.Type, msg string, f ...events.Field) {
	if s == nil || s.bus == nil {
		return
	}
	s.bus.Emit(envID, t, level, msg, f...)
}

// event publishes at info level, which is what almost every lifecycle step is.
func (o *Orchestrator) event(s *session, t events.Type, msg string, f ...events.Field) {
	o.emit(s, events.LevelInfo, t, msg, f...)
}

// eventFor is event for an environment other than the checkout's.
func (o *Orchestrator) eventFor(s *session, envID string, t events.Type, msg string, f ...events.Field) {
	o.emitFor(s, envID, events.LevelInfo, t, msg, f...)
}

// eventErr publishes at error level, which is what puts a line in the
// dashboard's error pane rather than only in the scrolling tail.
func (o *Orchestrator) eventErr(s *session, t events.Type, msg string, f ...events.Field) {
	o.emit(s, events.LevelError, t, msg, f...)
}

// phaseEmitter returns the sink for a phasetime recorder that reports onto
// session s as phase.started and phase.finished events for command. Every
// event goes through o.event, so it carries this environment and reaches
// every sink like the lifecycle events do. A nil session is tolerated, so the
// result is safe to hand to a recorder before the session is open.
func (o *Orchestrator) phaseEmitter(s *session, command string) func(phasetime.Event) {
	return func(e phasetime.Event) {
		fields := []events.Field{
			events.F("command", command),
			events.F("phase", e.Phase),
		}
		if e.Kind == "started" {
			fields = append(fields, events.F("start", e.Start))
			o.event(s, events.PhaseStarted, e.Phase+" started", fields...)
			return
		}
		fields = append(fields, events.F("start", e.Start), events.F("seconds", e.Seconds))
		if e.Failed {
			fields = append(fields, events.F("failed", true))
		}
		if e.Detail != "" {
			fields = append(fields, events.F("detail", e.Detail))
		}
		o.event(s, events.PhaseFinished, fmt.Sprintf("%s finished in %.1fs", e.Phase, e.Seconds), fields...)
	}
}

// Result is what Up produced.
type Result struct {
	// RefusedHosts lists hosts the gateway blocked during this start.
	// A nil slice means the log could not be read.
	RefusedHosts []string
	EnvID        string
	// Made says that this call made a part of the environment, or began to, also
	// when it failed later. Without it there is nothing new of this call to remove.
	// A golden or an image does not count: they outlive every environment, and Down
	// leaves them.
	Made bool
	// URL is where the first web service can be reached, if there is one.
	URL string
	// Services is what came up.
	Services []provider.RunningService
	// Golden is the database version the branch came from.
	Golden string
	// NewDatabase means this start got a fresh branch of Golden.
	NewDatabase bool
	// Built counts images built, and Cached counts those already present.
	Built, Cached int
	// Images is what each service was made from, by service. Up fills it in.
	Images map[string]string
	// Replaced are the services that ran when a run that brings a copy up to date
	// got the lock, and run in another container now.
	Replaced []string
	// Duration is how long the whole thing took.
	Duration time.Duration
	// Proxied reports whether the egress sidecar is deciding outbound traffic.
	// When it is not, the environment has no route out at all.
	Proxied bool
	// Rules is how many egress rules the sidecar is enforcing.
	Rules int
	// Personas counts the accounts provisioned, so a caller can say that the
	// environment has somebody to sign in as rather than leaving it to be
	// discovered when a sign in fails.
	Personas int
	// Degraded lists what did not work although the environment came up, each a
	// sentence a person can act on. Empty means nothing is known to be wrong.
	// A failed personas step lands here: the run is browsable, so af up still
	// succeeds, but "ok" must not be the only thing it says when nobody can
	// sign in.
	Degraded []string
	// OpenDatabases are the entries of Degraded that say that other containers
	// can open a database. Nothing that was measured is wrong because of them.
	OpenDatabases []string
	// EmptySource reports that the golden this environment branched holds no
	// production data, because database.source_url_env names nothing and no
	// seed command was run. The report says so at the top, because an
	// environment on an empty database looks exactly like one on a masked
	// copy of production to everything except the rows.
	EmptySource bool
	// Standing counts what the journal says this environment still holds,
	// which is exactly what af down removes. Status fills it in; it is how a
	// failed run's database branch is visible when no service is running.
	Standing int
	// Sessions says which tables that hold sign ins were emptied, and which not.
	Sessions *SessionsReport
	// Phases is where the time went, one entry per named phase of af up.
	// It is filled on both success and failure, so a run that did not finish
	// still says how far it got. Empty when no phase was timed.
	Phases []phasetime.Timing
}

// session holds everything Up opens and must close.
type session struct {
	lock    *lock.Lock
	db      *state.DB
	bus     *events.Bus
	tel     *telemetry.Telemetry
	journal *journal.Journal
	dbProv  provider.Database
	// stores are the datastores other than the primary database, opened
	// lazily by the commands that need one. A nil slice means they have not
	// been opened; an empty one means the manifest declares none.
	stores []*datastoreHandle
	// goldens is what database listed before it chose one.
	goldens []provider.GoldenVersion
	runtime provider.Runtime
	builder *build.DockerBuilder
	// keep is a run that brings a copy that is up to date and touches nothing else:
	// its database stays, and production is not read. See BringUpToDate.
	keep bool
	// refused is why the project's own store was not used, and temporary the
	// empty one a removal used in its place.
	refused   error
	temporary string
	// unsure is why nobody could say whose environment this is.
	unsure error
	// began says that this start asked for its database and was not refused. The
	// answer can get lost, and an older open record says nothing about this start.
	began bool
	// oldGolden is why a refresh that was due did not give a new masked copy.
	oldGolden string
}

func (s *session) close() {
	// Closed in reverse order of opening, and every one attempted, so a
	// failure in the middle does not strand the rest. The lock goes last
	// because releasing it lets another process in.
	if s.builder != nil {
		_ = s.builder.Close()
	}
	if s.runtime != nil {
		_ = s.runtime.Close()
	}
	for _, store := range s.stores {
		if store != nil && store.prov != nil {
			_ = store.prov.Close()
		}
	}
	if s.dbProv != nil {
		_ = s.dbProv.Close()
	}
	// The telemetry owns the bus: closing it drains every sink queue, closes
	// each sink, and settles the durable event sequence, in that order. Closing
	// the bus directly would skip the last two and lose whatever the control
	// plane sink was still holding.
	if s.tel != nil {
		_ = s.tel.Close(context.Background())
	} else if s.bus != nil {
		_ = s.bus.Close()
	}
	if s.db != nil {
		_ = s.db.Close()
	}
	if s.lock != nil {
		_ = s.lock.Release()
	}
	if s.temporary != "" {
		_ = os.RemoveAll(s.temporary)
	}
}

// open is for commands that require the primary database.
func (o *Orchestrator) open(ctx context.Context, command string) (*session, error) {
	if !o.opts.Manifest.HasPostgres() {
		return nil, fmt.Errorf("%s needs Postgres, but database.provider is none", command)
	}
	return o.openLocking(ctx, command, o.envID)
}

// openLocking opens a session holding a named lock rather than this
// orchestrator's environment lock.
//
// The reaper is why this is a parameter. It holds one session and destroys
// several environments through it, taking each environment's own lock as it
// goes, so the session itself must not already hold one of them: with the
// environment lock, a reaper run from a checkout of a branch whose environment
// had expired would find that environment locked, by itself, and skip the one
// environment it was most certainly meant to take. It takes a lock named for
// the sweep instead, which also stops two sweeps from running at once.
func (o *Orchestrator) openLocking(ctx context.Context, command, lockName string) (*session, error) {
	// Before the lock and before anything is created, because a registration
	// this build cannot honor is a defect in the build rather than in the run,
	// and the cheapest moment to say so is the first command. It costs one
	// call over empty slices in the community build, which registers nothing.
	//
	// Here rather than at registration time because registration is a plain
	// Add with no error to return, and because the reserved names it is
	// checked against are the engine's, not the registry's.
	if err := o.extensions().Validate(reservedProviderNames()); err != nil {
		return nil, aferrors.Coded(aferrors.AFEXT001, "detail", err.Error())
	}

	s := &session{}
	stateDir := filepath.Join(o.opts.Root, StateDir)
	// Before the lock, which is a file in the same directory.
	if err := state.CheckOwn(ctx, stateDir); err != nil {
		if command != removalCommand {
			return nil, err
		}
		// What is up still has to come down. Its containers carry this
		// environment's label, so they are found without the store.
		s.refused = err
		if s.temporary, err = os.MkdirTemp("", "af-down-"); err != nil {
			return nil, aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
		}
		stateDir = s.temporary
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}

	// The lock comes first. Two af up runs on one branch would otherwise race
	// on the same container names and both fail in ways neither explains.
	l, err := lock.AcquireWithin(ctx, filepath.Join(stateDir, lockName+".lock"),
		o.opts.Clock, command, o.opts.LockWait)
	if err != nil {
		return nil, err
	}
	s.lock = l

	if s.db, err = state.Open(ctx, stateDir); err != nil {
		s.close()
		return nil, err
	}
	s.bus = events.NewBus(o.opts.Clock)

	// The bus is attached to its consumers here, and this is the only place it
	// happens. Until this line existed, nothing in the engine had ever called
	// AddSink: forty event types were declared, two were emitted, and every one
	// of them went into a bus with no sinks on it. The local NDJSON log was
	// never written and no engine event had ever reached a control plane.
	//
	// A failure to attach is reported and survived. An environment must not
	// fail to come up because a log directory is read only.
	tel, terr := telemetry.Attach(ctx, s.bus, telemetry.Options{
		StateDir:          stateDir,
		EnvID:             o.envID,
		Redactor:          o.opts.Redactor,
		Clock:             o.opts.Clock,
		State:             s.db,
		Getenv:            o.opts.Getenv,
		Version:           o.opts.Version,
		ControlPlaneURL:   o.opts.ControlPlaneURL,
		ControlPlaneToken: o.opts.ControlPlaneToken,
		OnWarning: func(msg string) {
			o.progress(msg)
		},
	})
	if terr != nil {
		o.progress(fmt.Sprintf("this run is not being recorded: %v", terr))
	}
	s.tel = tel

	// Before the journal, so that a sink attached by the caller sees the very
	// first resource intent rather than joining part way through a run.
	for _, sink := range o.sinks {
		if sink != nil {
			s.bus.AddSink(sink)
		}
	}
	s.journal = journal.New(s.db, o.opts.Clock, s.bus)

	// A service-only run must not look up or destroy a branch by its environment name.
	if m := o.opts.Manifest; m == nil || m.HasPostgres() {
		if s.dbProv, err = o.newDatabaseProvider(ctx); err != nil {
			s.close()
			return nil, err
		}
		o.attachDatabaseProgress(s)
	}
	if s.runtime, err = o.newRuntime(ctx); err != nil {
		s.close()
		return nil, err
	}
	if s.builder, err = build.NewDockerBuilder(build.DockerOptions{
		Clock: o.opts.Clock, Redactor: o.opts.Redactor, NoCache: o.opts.Rebuild,
		Getenv: o.opts.Getenv,
	}); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

// openReading opens a session that reads and holds no lock.
//
// The state database and the database provider, and nothing else: no lock,
// no bus, no journal, no runtime, no builder. It is for the questions whose
// answer is most wanted while the branch is busy: which goldens exist, what
// the invariants say, what the mask left behind, how faithful the environment
// is. Every one of them reads. Until this existed each took the branch lock
// through open and was refused with AF-RUN-003 for the whole of an af up, and
// the MCP tools asking the same questions from a second window answered
// "unavailable" about a branch that was merely being used.
//
// A read while another process writes may see a golden half made or a branch
// not yet reachable. Both come back as the provider's own error or as an
// honest partial answer, never as a corrupted write, because this session
// cannot write. Anything that can, MaskApply, DestroyGolden, MaskPreview
// through the masking key it may mint, stays on open.
func (o *Orchestrator) openReading(ctx context.Context) (*session, error) {
	s, err := o.openState(ctx)
	if err != nil {
		return nil, err
	}
	if s.dbProv, err = o.newDatabaseProvider(ctx); err != nil {
		s.close()
		return nil, err
	}
	o.attachDatabaseProgress(s)
	return s, nil
}

func (o *Orchestrator) openState(ctx context.Context) (*session, error) {
	if err := o.extensions().Validate(reservedProviderNames()); err != nil {
		return nil, aferrors.Coded(aferrors.AFEXT001, "detail", err.Error())
	}
	s := &session{}
	stateDir := filepath.Join(o.opts.Root, StateDir)
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	var err error
	if s.db, err = state.Open(ctx, stateDir); err != nil {
		return nil, err
	}
	return s, nil
}

// secretChain is where declared variables are looked up.
//
// The order is most specific first, and each step is where somebody would
// reasonably have put the value. An explicit export beats a file, because
// somebody who typed it meant it and is usually debugging. A file beats the
// local store, because a repository's .env is checked out with the branch. The
// store is last because it is the long-lived default.
func (o *Orchestrator) secretChain() *secrets.Chain {
	if o.opts.Secrets != nil {
		return o.withEnvironmentSources(o.opts.Secrets)
	}
	getenv := o.opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	registry := o.extensions()

	// One constructor, shared with af explain and with model key resolution, so
	// that a command whose job is to say where a value will come from cannot
	// describe a different chain than the one that resolves it.
	return o.withEnvironmentSources(
		secrets.LocalChain(o.opts.Root, getenv, registry, secrets.NewSystemKeyring()))
}

// withEnvironmentSources puts the values this environment makes for itself in
// front of a chain, under the names the manifest refers to them by.
//
// So that a service can declare `from: STRIPE_WEBHOOK_SECRET` on whatever
// variable its application actually reads and receive the value the engine
// will sign with. Before this the derived secret reached the services only
// under STRIPE_WEBHOOK_SECRET itself, an alias looked the name up in sources
// that could not hold a value computed at af up, and the api in this
// repository's own twin, which reads AF_STRIPE_WEBHOOK_SECRET, started with
// billing off while every simulated event was refused before it was sent.
//
// The GitHub App identity joined it for the same reason read the other way
// round. There was nowhere for a manifest to get one, so this repository's own
// twin carried a real 2048 bit RSA key as a literal in a file committed to a
// public repository, because a literal was the only thing that worked.
func (o *Orchestrator) withEnvironmentSources(chain *secrets.Chain) *secrets.Chain {
	if o.opts.Manifest == nil {
		return chain
	}
	getenv := o.opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	var sources []secrets.Source
	if o.opts.Manifest.Egress != nil {
		sources = EnvironmentSources(o.opts.Manifest.Egress.Rules, o.envID, getenv)
	}
	sources = append(sources, CronSources(o.opts.Manifest, o.opts.Root, o.envID)...)
	if len(sources) == 0 {
		return chain
	}
	return chain.Prepended(sources...)
}

// resolveSecrets looks up everything the manifest declares.
//
// Two things happen here that decide what a service actually receives.
//
// A service gets what the manifest declares and nothing else. The engine's own
// environment is not passed through, because a preview environment that
// inherited the shell it was started from would inherit AWS credentials, a
// production database URL, and whatever else is exported on a laptop.
//
// A sandbox credential goes to the sidecar and never to a service. The whole
// point of substituting it at the boundary is that the application never holds
// one, so the service receives an obvious marker instead. A service handed
// nothing at all usually crashes on startup with a message about
// configuration, which reads as a bug in the tool.
func (o *Orchestrator) resolveSecrets(ctx context.Context) (*secrets.Resolved, error) {
	chain := o.secretChain()
	resolved, err := secrets.Resolve(ctx, chain, secrets.Request{
		Services: secrets.DeclaredFor(o.opts.Manifest),
		Sandbox:  secrets.SandboxNames(o.opts.Manifest),
		EnvID:    o.envID,
	})
	if err != nil {
		var live *secrets.LiveCredentialError
		if errors.As(err, &live) {
			// The one check that has to happen before the environment exists. A
			// live key handed to the sidecar is substituted into every request
			// to that provider, which is the opposite of what sandbox mode is
			// for and charges real cards.
			return nil, aferrors.Coded(aferrors.AFSEC003, "name", live.Name)
		}
		var conflict *secrets.SandboxConflictError
		if errors.As(err, &conflict) {
			// Refused rather than resolved. The proxy holds one value per
			// credential, so a sandbox credential two services read from two
			// places has no right answer, and the old behaviour of keeping the
			// first one handed a service somebody else's key without a word.
			return nil, aferrors.Coded(aferrors.AFSEC007,
				"name", conflict.Name, "services", strings.Join(conflict.Services, ", "))
		}
		var rejected *extension.CredentialRejectedError
		if errors.As(err, &rejected) {
			// A store that refused the credential, after the one refresh it is
			// allowed. Its own code, because the next step differs: an
			// unreachable store is worth retrying and a refused credential is a
			// configuration problem that will refuse again for ever. Telling
			// somebody to try again would be telling them to wait for something
			// that is not going to change.
			return nil, aferrors.Coded(aferrors.AFSEC002,
				"source", rejected.Source, "detail", rejected.Detail)
		}
		return nil, err
	}

	// What was found, before what was not. Somebody whose run has just failed
	// wants to see that four of five variables resolved and which one did not,
	// rather than only the failure: the four that worked are how they work out
	// where the fifth should go. Names and sources, never values, because this
	// is what a support bundle carries.
	for _, r := range resolved.Resolutions {
		if r.Service != "" {
			o.progress(fmt.Sprintf("  %s for %s from %s", r.Name, r.Service, r.Source))
			continue
		}
		o.progress(fmt.Sprintf("  %s from %s", r.Name, r.Source))
	}
	for _, m := range resolved.Optional {
		o.progress(fmt.Sprintf("  %s was not found and is not required", m.Name))
	}

	if len(resolved.Missing) > 0 {
		names := make([]string, 0, len(resolved.Missing))
		for _, m := range resolved.Missing {
			names = append(names, m.Name)
		}
		sort.Strings(names)
		// Every source that was considered, including the ones that are not
		// there. The place to put a value is very often the .env file that does
		// not exist yet, and a list of only the usable sources would never
		// mention it.
		return nil, aferrors.Coded(aferrors.AFSEC001,
			"names", strings.Join(names, ", "),
			"sources", strings.Join(chain.Considered(ctx), ", "))
	}

	// Registered before anything is built, so a value cannot reach a log line
	// between being read and being registered.
	for _, value := range resolved.Values() {
		o.opts.Redactor.Register(value.Reveal())
	}

	return resolved, nil
}

// WebhookSecrets returns the signing secrets this environment uses, by the
// variable name the application reads.
//
// A value already set in this shell wins, because somebody who set one has a
// reason and is probably matching a fixture recorded elsewhere. Otherwise the
// secret is derived from the environment identifier, so a preview environment
// needs no configuration at all to have working signature verification.
func (o *Orchestrator) WebhookSecrets() map[string]string {
	if o.opts.Manifest.Egress == nil {
		return nil
	}
	getenv := o.opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	return webhook.Secrets(o.opts.Manifest.Egress.Rules, o.envID, getenv)
}

// WebhookSecretFor returns the secret used for one provider.
func (o *Orchestrator) WebhookSecretFor(provider string) string {
	name := webhook.SecretEnvFor(provider)
	if name == "" {
		return ""
	}
	if v, ok := o.WebhookSecrets()[name]; ok {
		return v
	}
	getenv := o.opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if v := getenv(name); v != "" {
		return v
	}
	return webhook.SecretFor(o.envID, provider)
}

// mockPacks reads the fixture packs the manifest points at.
//
// The packs that ship with the engine are compiled into the sidecar and are
// always available, so a manifest names one only to add a provider or to
// override a built in route.
//
// A pack that will not parse is refused here rather than in the sidecar. A
// broken file that reached the sidecar would leave its host answering nothing,
// and the failure would look like a missing route rather than a bad file.
func (o *Orchestrator) mockPacks() ([]string, error) {
	if o.opts.Manifest.Egress == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, r := range o.opts.Manifest.Egress.Rules {
		if r.Fixtures == "" || seen[r.Fixtures] {
			continue
		}
		seen[r.Fixtures] = true

		rel := filepath.FromSlash(strings.TrimPrefix(r.Fixtures, "./"))
		body, err := os.ReadFile(filepath.Join(o.opts.Root, rel))
		if err != nil {
			return nil, aferrors.Wrap(err, aferrors.AFNET010,
				"method", "any", "path", "any", "host", r.Host,
				"suggestion", r.Fixtures)
		}
		if _, err := mockpack.Parse(body); err != nil {
			return nil, aferrors.Wrap(err, aferrors.AFMAN002,
				"path", r.Fixtures, "detail", err.Error())
		}
		out = append(out, string(body))
	}
	return out, nil
}

// modelEnv carries a model key to the sidecar, for a rule in synth mode.
//
// Only when a rule actually asks for one. An environment with no synth rule
// gets no key, because handing a credential to a container that has no use for
// it is a credential in one more place for no reason.
func (o *Orchestrator) modelEnv(ctx context.Context) []string {
	if !o.makesUpAnswers() {
		return nil
	}

	// Resolved through the chain rather than read straight out of the process
	// environment. It read only the environment, which meant a key stored with
	// 'af model set' was found by every other part of the engine and then not
	// by the one place a synth rule actually spends it, and the symptom was a
	// synth rule refusing with "set ANTHROPIC_API_KEY" to somebody who had.
	cfg, err := model.Resolve(ctx, o.secretChain())
	if err != nil || cfg == nil {
		return nil
	}
	// One provider's key rather than every key that happens to be set. The
	// sidecar picks the first provider it has a key for, in this same order, so
	// the second one could never have been used, and this function's own rule
	// is that a credential handed to a container with no use for it is a
	// credential in one more place for no reason.
	o.opts.Redactor.Register(cfg.Key.Reveal())
	return cfg.Environment()
}

// makesUpAnswers says that a rule, or the default, has a model answer.
func (o *Orchestrator) makesUpAnswers() bool {
	e := o.opts.Manifest.Egress
	return e != nil && (e.Default == schema.ModeSynth ||
		slices.ContainsFunc(e.Rules, func(r schema.EgressRule) bool { return r.Mode == schema.ModeSynth }))
}

// codeWords is what lets the sidecar tell the name of a field from a customer's.
// Read only for an environment that has a model answer, from the project's own
// tree. A secret, or somebody the environment signs in, is on neither list even
// when the code has the same word, at any length: a password can be a word too.
func (o *Orchestrator) codeWords(resolved *secrets.Resolved) codewords.List {
	if !o.makesUpAnswers() {
		return codewords.List{}
	}
	known := o.opts.Redactor.Registered()
	if resolved != nil {
		for _, v := range resolved.Values() {
			known = append(known, v.Reveal())
		}
	}
	deriver := personas.NewDeriver(o.envID, o.personaPolicy())
	for _, p := range o.opts.Manifest.Personas {
		mailbox, _, _ := strings.Cut(p.Email, "@")
		known = append(known, p.Email, mailbox, p.Phone, deriver.For(p).Password.Reveal())
		known = append(known, formsOf(p.Name)...)
		known = append(known, formsOf(p.Tenant)...)
		for _, v := range p.Attributes {
			known = append(known, v)
		}
	}
	return codewords.Gather(o.opts.Root, slices.DeleteFunc(known, func(v string) bool { return v == "" }))
}

// currentAuthority is the certificate authority of the environment that is up, and nil
// when there is none to keep. A new one on every af up replaced every service, and the
// sidecar with the record of what the environment had called.
func (o *Orchestrator) currentAuthority(ctx context.Context, s *session) *envcert.Authority {
	rt, ok := s.runtime.(interface {
		Authority(context.Context, string) (*envcert.Authority, error)
	})
	if !ok {
		return nil
	}
	ca, err := rt.Authority(ctx, o.envID)
	if err != nil || !ca.Current(o.envID, o.opts.Clock.Now()) {
		return nil
	}
	return ca
}

// needsInspection reports whether any rule requires reading inside TLS.
//
// Asked here rather than in the runtime because it decides whether to issue a
// certificate at all, and issuing one that is never used still means every
// service in the environment trusts a key that exists.
func needsInspection(e *schema.Egress) bool {
	eng, err := policy.New(e)
	if err != nil {
		// A policy that does not compile fails later with a better message.
		// Answering yes here is the conservative direction: a certificate
		// nobody uses costs nothing, and refusing to issue one that was needed
		// silently downgrades the policy to host rules.
		return true
	}
	return eng.InspectsAnyHost()
}

// ttl is how long an environment this orchestrator creates may live.
//
// runtime.ttl is normalized at load, so a manifest that says nothing arrives
// here carrying the default rather than an empty string. A manifest that is
// somehow absent, which is every command that inventories a machine rather
// than acting on a repository, gets zero: nothing it creates has a lifetime
// because it creates nothing.
//
// This value was declared, validated, defaulted and printed by af explain for
// as long as the manifest has existed, and read by nothing. Until the reaper,
// every environment lived until somebody remembered it.
func (o *Orchestrator) ttl() time.Duration {
	// A throwaway run's budget wins over the manifest, so that a crashed af ci
	// leaves an environment the reaper takes within the hour rather than a day
	// later. Read before the manifest and not after, because this is the whole
	// point of MarkEphemeral: the day-long default is exactly what it is
	// overriding. ttlSeconds rides this same method, so the control plane is
	// told the short expiry too and the console and the reaper agree.
	if o.ephemeralTTL > 0 {
		return o.ephemeralTTL
	}
	m := o.opts.Manifest
	if m == nil || m.Runtime == nil {
		return 0
	}
	d, err := manifest.ParseDuration(m.Runtime.TTL)
	if err != nil {
		// Unreachable through a loaded manifest: validation rejects a ttl that
		// is not a duration before anything gets here. Zero rather than a
		// panic, because the consequence of being wrong is an environment with
		// no expiry, and the consequence of a panic is af up crashing.
		return 0
	}
	return d
}

// newRuntime builds the runtime the manifest asked for.
//
// The same reason newDatabaseProvider exists. A manifest could say kubernetes,
// pass validation, and get containers on the laptop that ran af, which is a
// difference nobody would notice until they went looking for their environment
// in a cluster.
//
// Every path that needs a runtime comes through here, and that is load
// bearing rather than tidy. For a long time this was the only runtime aware
// constructor in the engine and eight other places built the local one
// directly, so the day a second runtime existed, af up would have placed an
// environment in a cluster while af status, af logs, af net log, af inbox and
// af webhook trigger all asked this machine's Docker daemon about it and
// found nothing. They agreed only because this function refused everything
// except local.
func (o *Orchestrator) newRuntime(ctx context.Context) (provider.Runtime, error) {
	kind := schema.RuntimeLocal
	var cfg *schema.Runtime
	if m := o.opts.Manifest; m != nil && m.Runtime != nil {
		cfg = m.Runtime
		if cfg.Provider != "" {
			kind = cfg.Provider
		}
	}

	// A manifest that declares where it may be placed is placed, and one that
	// does not is built exactly as it was before any of this existed. The two
	// paths converge on openRuntime one line later, so there is still one
	// runtime aware constructor and the agreement this function's comment is
	// about still holds.
	if cfg != nil && len(cfg.Targets) > 0 {
		target, err := o.placement(ctx)
		if err != nil {
			return nil, err
		}
		return o.openRuntime(ctx, target.Provider, resolveTarget(cfg, target))
	}
	return o.openRuntime(ctx, kind, cfg)
}

// placement decides which declared target this environment goes to.
//
// A pure function of the manifest, and that is the property that matters
// rather than an implementation detail. af up, af status, af logs, af down and
// the reaper each ask independently, and they have to agree: a placement that
// consulted a cluster's health would send af up to one cluster and af status
// to another the moment one of them was unreachable, and the second command
// would report that the environment does not exist. The failure this function's
// caller is documented against is exactly that, one field over.
//
// So health and capacity are not inputs here. They are the control plane's, and
// scheduler.Runtime carries them for the day something has a queue to plan; a
// command line placing one environment has neither a queue nor a capacity
// ledger, and inventing a number for either would be a claim nothing measured.
// What this decides is the half the engine does know: which declared target
// satisfies the declared requirement.
func (o *Orchestrator) placement(ctx context.Context) (schema.RuntimeTarget, error) {
	cfg := o.opts.Manifest.Runtime
	// Every caller checks this before asking, and it is checked again here
	// because the alternative to a refusal is a nil dereference in the middle
	// of bringing an environment up. Normalization fills the block in on any
	// parsed manifest, so this is the in-memory caller that skipped it.
	if cfg == nil {
		return schema.RuntimeTarget{}, aferrors.Coded(aferrors.AFSCH003,
			"detail", "this manifest has no runtime block, so it declares no targets")
	}

	// The licence gate, at the only point either path can reach a target, and
	// on the count rather than on the block. One target is a label on the
	// single runtime this build already had; it says where that runtime is so
	// that an organization residency policy has something to read. Two is a
	// choice between places, which is the thing being sold, and it is the count
	// that decides because the count is what the customer is buying.
	if len(cfg.Targets) > 1 && !edition.Permits(ctx, edition.FeatureMultiRuntime) {
		return schema.RuntimeTarget{}, aferrors.Coded(aferrors.AFEE011,
			"count", strconv.Itoa(len(cfg.Targets)),
			"feature", edition.FeatureMultiRuntime)
	}

	return o.plannedTarget()
}

// Naming needs the same target before the runtime is opened. Only placement
// authorizes its use.
func (o *Orchestrator) plannedTarget() (schema.RuntimeTarget, error) {
	cfg := o.opts.Manifest.Runtime
	runtimes := make([]scheduler.Runtime, 0, len(cfg.Targets))
	for _, t := range cfg.Targets {
		runtimes = append(runtimes, scheduler.Runtime{
			Name: t.Name, Tags: t.TargetTags,
			// One environment's worth, and healthy, because those are the two
			// facts this caller has: it is placing one environment and it has
			// nothing that reports otherwise. They are constants rather than
			// guesses at a fleet's capacity, and the comment above says why.
			Free: 1, Healthy: true,
		})
	}

	// The queue is this one run. Everything Plan does beyond placement, the
	// fair share round, the aging, the supersede, the per organization limit,
	// is inert on a queue of one and on a zero Config, and that is the point:
	// this is the same function the control plane will call with a hundred
	// runs, called with the one run a command line has, so the decision a
	// person sees on their laptop is made by the code that will make it in a
	// cluster rather than by a second implementation that agrees until it does
	// not.
	decisions := scheduler.Plan(
		[]scheduler.Run{{
			ID:       o.envID,
			Repo:     o.opts.Manifest.Name,
			Branch:   o.opts.Branch,
			Lane:     scheduler.LaneInteractive,
			QueuedAt: o.opts.Clock.Now(),
			Requires: cfg.Requires,
		}},
		runtimes, scheduler.Held{}, scheduler.Config{}, o.opts.Clock.Now())

	dispatched := scheduler.Dispatched(decisions)
	if len(dispatched) == 0 {
		// The scheduler's own sentence, which names the unmet requirement
		// rather than saying no runtime is available. Those are different
		// problems fixed by different people, and flattening them here would
		// throw away the distinction the enterprise runtimes page promises.
		reason := "no target was eligible"
		if len(decisions) > 0 && decisions[0].Reason != "" {
			reason = decisions[0].Reason
		}
		if requirement, ok := unmetRequirement(cfg); ok {
			return schema.RuntimeTarget{}, aferrors.Coded(aferrors.AFSCH001,
				"requirement", requirement)
		}
		return schema.RuntimeTarget{}, aferrors.Coded(aferrors.AFSCH003, "detail", reason)
	}
	for _, t := range cfg.Targets {
		if t.Name == dispatched[0].Runtime {
			return t, nil
		}
	}
	// Unreachable while Plan only ever names a runtime it was given, and
	// returned as an error rather than as a zero target because a zero target
	// would be placed on the local runtime with no domain and no context,
	// which is a silent wrong answer where this is a loud one.
	return schema.RuntimeTarget{}, aferrors.Coded(aferrors.AFSCH003,
		"detail", fmt.Sprintf("the scheduler named %q, which is not a declared target",
			dispatched[0].Runtime))
}

// runtimeIdentity is where this environment came up, as the control plane
// records it.
//
// It was the literal "local", which readyFields' own comment says was going to
// stop being true, and it had already stopped: a Kubernetes environment
// reported that it came up on the local runtime, and the control plane's
// runtime registry writes this string into the environments row. That registry
// exists to answer the registry AGAINST REALITY, listing the runtimes
// environments are actually running on that nobody registered, and a constant
// makes the second half of that answer a constant too. An environment running
// somewhere the organization never agreed to is exactly what it is for, and it
// could not see one.
//
// The target's name when the manifest declares placement, because that is the
// question the registry is asking: not what KIND of runtime, which is the same
// word for every cluster a fleet has, but WHICH ONE. The name shape validation
// enforces is the same one the registry accepts, so a target called frankfurt
// matches a runtime registered as frankfurt without anything translating
// between them.
//
// The runtime's own name otherwise, which is what an unplaced manifest has and
// is at least true.
func (o *Orchestrator) runtimeIdentity(ctx context.Context, s *session) string {
	if m := o.opts.Manifest; m != nil && m.Runtime != nil && len(m.Runtime.Targets) > 0 {
		// Placement has already run and succeeded to reach here, and it is a
		// pure function of the manifest, so asking it again is asking the same
		// question and getting the same answer rather than a second opinion.
		//
		// The run's own context, not a background one. The licence gate lives
		// inside placement, and a context with no edition attached would refuse
		// a fleet that had just been placed successfully, so the identity would
		// quietly fall back to the runtime kind on exactly the installations
		// that paid for the distinction.
		if target, err := o.placement(ctx); err == nil {
			return target.Name
		}
	}
	if s != nil && s.runtime != nil {
		return s.runtime.Name()
	}
	// No session, which is the reader that has not built a runtime. The
	// manifest's own provider rather than a constant, because a constant here
	// is the defect this function was written to remove and putting a smaller
	// one back at the bottom of it would be the same mistake in a quieter
	// place.
	if m := o.opts.Manifest; m != nil && m.Runtime != nil && m.Runtime.Provider != "" {
		return string(m.Runtime.Provider)
	}
	return string(schema.RuntimeLocal)
}

// unmetRequirement names the first requirement no target satisfies.
//
// Validation refuses this manifest before it reaches placement, so this is the
// answer for a manifest that never went through the validator: the MCP server
// and the library callers both build one in memory. It reports the same
// requirement the validator would, in the same order.
func unmetRequirement(cfg *schema.Runtime) (string, bool) {
	keys := make([]string, 0, len(cfg.Requires))
	for k := range cfg.Requires {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		satisfied := false
		for _, t := range cfg.Targets {
			if t.TargetTags[k] == cfg.Requires[k] {
				satisfied = true
				break
			}
		}
		if !satisfied {
			return k + "=" + cfg.Requires[k], true
		}
	}
	return "", false
}

// resolveTarget renders a target as the runtime block the constructors read.
//
// A copy with the target's answers written over the block's, so that everything
// below this line is the code that ran before targets existed, reading one
// runtime configuration. Normalization has already resolved what each target
// inherits, so nothing here has to know the inheritance rules a second time.
func resolveTarget(cfg *schema.Runtime, t schema.RuntimeTarget) *schema.Runtime {
	out := *cfg
	out.Provider = t.Provider
	out.Domain = t.Domain
	out.NamespacePrefix = t.NamespacePrefix
	out.KubeconfigContext = t.KubeconfigContext
	return &out
}

// openRuntime builds one runtime, named.
//
// Split out of newRuntime so that a placed environment and an unplaced one are
// constructed by the same code. A second construction path for placement would
// be the way a placed environment silently gets a different sidecar, a
// different TTL or a different state directory from an unplaced one.
func (o *Orchestrator) openRuntime(
	ctx context.Context, kind schema.RuntimeProvider, cfg *schema.Runtime,
) (provider.Runtime, error) {
	switch kind {
	case schema.RuntimeLocal:
		return local.New(local.Options{
			Clock: o.opts.Clock, Redactor: o.opts.Redactor, TTL: o.ttl(),
			Getenv: o.opts.Getenv, Owner: o.Owner(),
		})
	case schema.RuntimeKubernetes:
		return o.newKubernetesRuntime(cfg)
	default:
		// A registered runtime is consulted here, after the built-in ones and
		// never before them, so a registration adds a place environments can
		// run and can never take over local or kubernetes. A registration
		// under one of those names is refused by the registry's own validation
		// rather than quietly losing to this switch.
		if p, ok := o.extensions().RuntimeProviderNamed(string(kind)); ok {
			rt, err := p.Open(ctx, extension.RuntimeConfig{
				Root:              o.opts.Root,
				Runtime:           runtimeConfigOf(cfg),
				Egress:            egressConfigOf(o.opts.Manifest),
				TTL:               o.ttl(),
				StateDir:          filepath.Join(o.opts.Root, StateDir),
				Now:               o.opts.Clock.Now,
				Lookup:            o.lookupForProvider,
				ResolveProxyImage: o.resolveProxyImage,
			})
			if err != nil {
				return nil, err
			}
			if rt == nil {
				// Assigned, checked, and returned explicitly for the reason
				// written out over newDatabaseProvider's switch: a nil pointer
				// in a non-nil interface passes every nil guard the caller has
				// and crashes in Close.
				return nil, aferrors.Coded(aferrors.AFEXT002,
					"socket", extension.SocketRuntimeProvider, "name", string(kind))
			}
			return rt, nil
		}
		return nil, aferrors.Coded(aferrors.AFMAN002,
			"path", filepath.Join(o.opts.Root, "antifailure.yaml"),
			"detail", fmt.Sprintf(
				"runtime.provider is %q, and this build has %s. Remove the field or set "+
					"it to one of those", kind, listNames(o.runtimeNames())))
	}
}

// runtimeNames is every runtime this build can select, built in and registered.
//
// The refusal above says what there IS and not only what there is not, and it
// has to include the registered ones or a build that registered a runtime and
// then misspelled it in the manifest is told the name is wrong by a message
// that does not mention the runtime it has.
func (o *Orchestrator) runtimeNames() []string {
	out := []string{string(schema.RuntimeLocal), string(schema.RuntimeKubernetes)}
	return append(out, o.extensions().RuntimeProviderNames()...)
}

// runtimeConfigOf copies the manifest's runtime block for a registered runtime.
//
// A copy rather than the pointer, so a registration cannot edit the manifest
// the engine goes on reading after it has been built.
func runtimeConfigOf(cfg *schema.Runtime) schema.Runtime {
	if cfg == nil {
		return schema.Runtime{}
	}
	return *cfg
}

// egressConfigOf copies the manifest's egress catalogue for a registration.
//
// A copy rather than the pointer, for the reason runtimeConfigOf gives: a
// registration must not be able to edit the manifest the engine goes on
// reading after it has been built.
func egressConfigOf(m *schema.Manifest) schema.Egress {
	if m == nil || m.Egress == nil {
		return schema.Egress{}
	}
	return *m.Egress
}

// listNames renders a list of names for a sentence a person reads.
func listNames(names []string) string {
	switch len(names) {
	case 0:
		return "none"
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// lookupForProvider resolves a declared credential for a registered provider.
//
// Through the engine's own chain rather than the process environment, so that
// a registered provider's credentials are declared and auditable in exactly
// the way a built-in provider's are, and so that a registered SecretSource
// serves them too.
func (o *Orchestrator) lookupForProvider(
	ctx context.Context, name string,
) (secrets.Value, bool, error) {
	value, _, found, err := o.secretChain().Lookup(ctx, name)
	return value, found, err
}

// Runtime builds the runtime this manifest asks for.
//
// Exported for the commands that inventory a machine rather than act on one
// environment, which need the same selection and are not part of a lifecycle.
func (o *Orchestrator) Runtime(ctx context.Context) (provider.Runtime, error) {
	return o.newRuntime(ctx)
}

// journaled lists what the journal says this environment still holds: every
// resource created and not yet removed, which is exactly what af down will
// remove.
//
// The journal rather than a runtime's inventory, because the inventory is the
// container runtime's and a database branch is the database provider's. An af
// up that failed while building a service has created a database branch and
// nothing else, and asking the runtime about it answered "nothing", which is
// what af status then told a design partner while the branch's container sat
// in docker ps.
//
// No lock, for the reason Status takes none, and no state directory is made
// for a repository that has never had one: a question must not leave files.
func (o *Orchestrator) journaled(ctx context.Context) ([]journal.Record, error) {
	dir := filepath.Join(o.opts.Root, StateDir)
	if _, err := os.Stat(filepath.Join(dir, state.FileName)); err != nil {
		return nil, nil
	}
	db, err := state.Open(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	return journal.New(db, o.opts.Clock, nil).Pending(ctx, o.envID)
}

// newKubernetesRuntime builds the cluster runtime, including finding it a
// sidecar image.
//
// The sidecar is compiled from source carried in this binary, so something has
// to build it, and the only thing that can is a container daemon on this
// machine. A cluster cannot see that daemon, so the image is built here and
// either copied into a development cluster or, for a real one, named by
// AF_PROXY_IMAGE and pulled from wherever it was published. Those are the only
// two honest answers, and an environment with no sidecar is not a third: it
// would have no egress policy at all.
func (o *Orchestrator) newKubernetesRuntime(cfg *schema.Runtime) (provider.Runtime, error) {
	opts := k8s.Options{
		Clock:    o.opts.Clock,
		Redactor: o.opts.Redactor,
		// Resolved when something needs it, which is only ever bringing an
		// environment up. Building it here instead made af status, af logs
		// and af down each compile the sidecar before answering, which on a
		// cold cache is a quarter of an hour to be told what is running.
		ResolveProxyImage: o.resolveProxyImage,
	}
	opts.TTL = o.ttl()
	opts.Owner = o.Owner()
	if cfg != nil {
		opts.Context = cfg.KubeconfigContext
		opts.NamespacePrefix = cfg.NamespacePrefix
		opts.Domain = cfg.Domain
	}
	return k8s.New(opts)
}

// resolveProxyImage produces the sidecar image the cluster needs.
//
// The sidecar is compiled from source carried in this binary, so something has
// to build it, and the only thing that can is a container daemon on this
// machine. A cluster cannot see that daemon, so the image is built here and
// either copied into a development cluster or, for a real one, named by
// AF_PROXY_IMAGE and pulled from wherever it was published. Those are the only
// two honest answers, and an environment with no sidecar is not a third: it
// would have no egress policy at all.
func (o *Orchestrator) resolveProxyImage(ctx context.Context) (string, error) {
	getenv := o.opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if image := getenv("AF_PROXY_IMAGE"); image != "" {
		return image, nil
	}
	builder, err := local.New(local.Options{
		Clock: o.opts.Clock, Redactor: o.opts.Redactor, Getenv: o.opts.Getenv,
	})
	if err != nil {
		return "", aferrors.Coded(aferrors.AFRUN044, "detail",
			"the egress sidecar image is built on a local container daemon and none "+
				"is reachable. Either start one, or publish the sidecar image and "+
				"name it in AF_PROXY_IMAGE")
	}
	defer func() { _ = builder.Close() }()
	return builder.EnsureProxyImage(ctx, o.progress)
}

// dockerDatabases returns an explicit nil on failure, for the reason
// newDatabaseProvider gives.
func (o *Orchestrator) dockerDatabases() (provider.Database, error) {
	m := o.opts.Manifest
	p, err := dockerdb.New(dockerdb.Options{
		Version: databaseVersion(m), Clock: o.opts.Clock, Getenv: o.opts.Getenv,
		Image:            databaseImage(m),
		BranchImage:      o.opts.BranchImage,
		Extensions:       databaseExtensions(m),
		PreloadLibraries: databasePreloadLibraries(m),
		StorageBytes:     databaseStorageBytes(m),
		Project:          dockerutil.ProjectScope(o.opts.Root),
		Owner:            o.Owner(),
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

// newDatabaseProvider builds the provider the manifest asked for.
//
// The manifest names a provider and the engine builds it here. Without this
// the constants in the schema are a list of intentions: a manifest could say
// neon, pass validation, and silently get Docker, which is the kind of gap
// that only shows up when somebody wonders why their preview has no production
// data in it.
func (o *Orchestrator) newDatabaseProvider(ctx context.Context) (provider.Database, error) {
	m := o.opts.Manifest
	if m != nil && !m.HasPostgres() {
		return nil, errors.New("this operation needs Postgres, but database.provider is none")
	}
	kind := schema.DBDocker
	if m != nil && m.Database != nil && m.Database.Provider != "" {
		kind = m.Database.Provider
	}

	// Every case here assigns, checks, and returns an explicit nil.
	//
	// `return dockerdb.New(...)` reads better and is a crash. The constructors
	// return a concrete *Provider, and a nil *Provider assigned to a
	// provider.Database interface produces an interface that is NOT nil. The
	// caller does `if s.dbProv, err = o.newDatabaseProvider(ctx); err != nil {
	// s.close() }`, close() guards with `if s.dbProv != nil`, that guard is
	// true, and Close runs on a nil receiver.
	//
	// The result was a segmentation fault from `af down` whenever the Docker
	// daemon was unreachable, which is the single most common failure this
	// product will ever meet: a user who has not started Docker Desktop got a
	// stack trace rather than a remediation. It survived because every test
	// either has a working daemon or skips. A chaos test that points
	// DOCKER_HOST at a socket that is not there found it.
	switch kind {
	case schema.DBDocker:
		return o.dockerDatabases()

	case schema.DBNeon:
		db := m.Database
		if db.Project == "" {
			return nil, aferrors.Coded(aferrors.AFMAN002,
				"path", filepath.Join(o.opts.Root, "antifailure.yaml"),
				"detail", "database.provider is neon and database.project is empty; "+
					"the provider needs the Neon project to create branches in")
		}
		name := db.APIKeyEnv
		if name == "" {
			name = "NEON_API_KEY"
		}
		key, _, found, err := o.secretChain().Lookup(ctx, name)
		if err != nil {
			return nil, err
		}
		if !found || key.IsZero() {
			return nil, aferrors.Coded(aferrors.AFSEC001,
				"names", name,
				"sources", strings.Join(o.secretChain().Considered(ctx), ", "))
		}
		p, err := neondb.New(neondb.Options{
			APIKey:      key,
			ProjectID:   db.Project,
			Clock:       o.opts.Clock,
			MaxBranches: db.MaxBranches,
		})
		if err != nil {
			return nil, err
		}
		return p, nil

	case schema.DBXata:
		db := m.Database
		org, project, ok := strings.Cut(db.Project, "/")
		if !ok || org == "" || project == "" || strings.Contains(project, "/") {
			// Refused rather than defaulted. Both identifiers are path
			// segments of every call the provider makes and neither can be
			// discovered from the other, so a build that guessed one would
			// send every request to a project nobody named.
			return nil, aferrors.Coded(aferrors.AFMAN002,
				"path", filepath.Join(o.opts.Root, "antifailure.yaml"),
				"detail", "database.provider is xata and database.project is not "+
					"'<organization>/<project>'; Xata addresses a project by both "+
					"identifiers and neither can be discovered from the other")
		}
		name := db.APIKeyEnv
		if name == "" {
			name = xatadb.DefaultAPIKeyVariable
		}
		key, _, found, err := o.secretChain().Lookup(ctx, name)
		if err != nil {
			return nil, err
		}
		if !found || key.IsZero() {
			return nil, aferrors.Coded(aferrors.AFSEC001,
				"names", name,
				"sources", strings.Join(o.secretChain().Considered(ctx), ", "))
		}
		p, err := xatadb.New(xatadb.Options{
			APIKey:      key,
			OrgID:       org,
			ProjectID:   project,
			Clock:       o.opts.Clock,
			MaxBranches: db.MaxBranches,
		})
		if err != nil {
			return nil, err
		}
		return p, nil

	case schema.DBSupabase:
		db := m.Database
		if db.Project == "" {
			return nil, aferrors.Coded(aferrors.AFMAN002,
				"path", filepath.Join(o.opts.Root, "antifailure.yaml"),
				"detail", "database.provider is supabase and database.project is empty; "+
					"the provider needs the Supabase project reference to create branches in")
		}
		name := db.APIKeyEnv
		if name == "" {
			name = "SUPABASE_ACCESS_TOKEN"
		}
		token, _, found, err := o.secretChain().Lookup(ctx, name)
		if err != nil {
			return nil, err
		}
		if !found || token.IsZero() {
			return nil, aferrors.Coded(aferrors.AFSEC001,
				"names", name,
				"sources", strings.Join(o.secretChain().Considered(ctx), ", "))
		}
		return supabasedb.New(supabasedb.Options{
			Token:       token,
			ProjectRef:  db.Project,
			Clock:       o.opts.Clock,
			Version:     databaseVersion(m),
			MaxBranches: db.MaxBranches,
		})

	case schema.DBDBLab:
		db := m.Database
		if db.Project == "" {
			return nil, aferrors.Coded(aferrors.AFMAN002,
				"path", filepath.Join(o.opts.Root, "antifailure.yaml"),
				"detail", "database.provider is dblab and database.project is empty; "+
					"the provider needs the Database Lab Engine's API root, such as "+
					"http://127.0.0.1:2345, because the engine is self hosted and there "+
					"is no account to discover it from")
		}
		name := db.APIKeyEnv
		if name == "" {
			name = "DBLAB_VERIFICATION_TOKEN"
		}
		token, _, found, err := o.secretChain().Lookup(ctx, name)
		if err != nil {
			return nil, err
		}
		if !found || token.IsZero() {
			// Refused rather than defaulted to an empty token. The engine will
			// run without one, and an engine with no verification token is one
			// anybody who can reach the port can clone production data from.
			return nil, aferrors.Coded(aferrors.AFSEC001,
				"names", name,
				"sources", strings.Join(o.secretChain().Considered(ctx), ", "))
		}
		return dblabdb.New(dblabdb.Options{
			Endpoint:    db.Project,
			Token:       token,
			Clock:       o.opts.Clock,
			MaxBranches: db.MaxBranches,
		})

	case schema.DBPgURL:
		// No project, and that is the difference between this provider and the
		// three above it. There is no account to name: the whole address of
		// the server, credential included, is the one variable this reads, so
		// a manifest that sets database.project for pgurl is refused by
		// validation rather than silently ignored.
		name := m.Database.APIKeyEnv
		if name == "" {
			name = pgurldb.DefaultVariable
		}
		adminURL, _, found, err := o.secretChain().Lookup(ctx, name)
		if err != nil {
			return nil, err
		}
		if !found || adminURL.IsZero() {
			return nil, aferrors.Coded(aferrors.AFSEC001,
				"names", name,
				"sources", strings.Join(o.secretChain().Considered(ctx), ", "))
		}
		p, err := pgurldb.New(ctx, pgurldb.Options{
			Register:    o.opts.Redactor.Register,
			AdminURL:    adminURL,
			Variable:    name,
			Clock:       o.opts.Clock,
			MaxBranches: m.Database.MaxBranches,
			Owner:       o.Owner(),
		})
		if err != nil {
			return nil, err
		}
		return p, nil

	default:
		// A registered provider is consulted here, after every built-in one
		// and never before them, so a registration adds a provider and can
		// never take one over. A registration under a built-in name is refused
		// by the registry's own validation rather than quietly losing to this
		// switch, because a build that believes it has replaced the Docker
		// provider and has not is worse than one that will not start.
		if p, ok := o.extensions().DatabaseProviderNamed(string(kind)); ok {
			db := schema.Database{}
			if m != nil && m.Database != nil {
				db = *m.Database
			}
			built, err := p.Open(ctx, extension.DatabaseConfig{
				Root:     o.opts.Root,
				Database: db,
				Version:  databaseVersion(m),
				StateDir: filepath.Join(o.opts.Root, StateDir),
				Now:      o.opts.Clock.Now,
				Lookup:   o.lookupForProvider,
			})
			if err != nil {
				return nil, err
			}
			if built == nil {
				// The same explicit nil check every case above makes, for the
				// reason written over the switch: a nil pointer in a non-nil
				// interface passes the caller's guard and crashes in Close.
				return nil, aferrors.Coded(aferrors.AFEXT002,
					"socket", extension.SocketDatabaseProvider, "name", string(kind))
			}
			return built, nil
		}
		// Named in the schema and not built here. Saying so is better than
		// quietly falling back to Docker, which would hand somebody an empty
		// preview and no reason for it.
		return nil, aferrors.Coded(aferrors.AFMAN002,
			"path", filepath.Join(o.opts.Root, "antifailure.yaml"),
			"detail", fmt.Sprintf(
				"database.provider is %q, which this build does not have. It has %s",
				kind, listNames(o.databaseProviderNames())))
	}
}

// databaseProviderNames is every provider this build can select.
func (o *Orchestrator) databaseProviderNames() []string {
	out := []string{
		string(schema.DBDocker), string(schema.DBNeon),
		string(schema.DBSupabase), string(schema.DBDBLab),
		string(schema.DBPgURL), string(schema.DBXata),
	}
	return append(out, o.extensions().DatabaseProviderNames()...)
}

// pickGolden chooses the version a branch is made from.
//
// Verified, and made for this project. It returns how many verified versions
// were refused for the second reason so that the caller can say something
// better than "no golden": a store with six goldens in it and none of them
// usable here is a different situation from an empty one, and telling them
// apart is the difference between "run af golden refresh" and "something is
// wrong".
//
// A version that records no provenance at all is refused too, and that is the
// part worth arguing about. The first version of this accepted one, reasoning
// that a missing record should not break a machine that had goldens on it
// already. That reasoning is wrong: a golden whose origin is unknown cannot be
// shown to belong here, and branching it is exactly the cross contamination
// this exists to stop. It is not hypothetical. With the lenient rule in place,
// bringing the control plane up branched an empty golden the masking test
// suite had published minutes earlier, and the environment came up with a
// schema and no data in it.
//
// That is the half the previous author closed. This is the other half, and it
// was the common case rather than the corner one. The predicate used to be the
// masking rules digest, which answers "were these masked the same way" and not
// "may this environment branch that". Two unrelated projects with no
// masking.yaml declare the same rules, namely none, so they hashed to the same
// eight bytes and shared one pool. Reproduced with the released binary and two
// ordinary Express repositories: acme-billing refreshed a golden from its
// production database; nova-shop declared no database at all, printed in its
// own manifest that "branches will start empty", and came up holding
// acme-billing's customers and regions tables with acme-billing's rows in
// them. See internal/env/provenance.go for what the identity is made of and
// why each part of it survives the reuse that has to keep working.
//
// Refusing costs a refresh, and the error says to run one. Accepting costs
// somebody a preview built on another project's data, and says nothing.
func pickGolden(goldens []provider.GoldenVersion, want string) (string, int) {
	refused := 0
	for _, g := range goldens {
		if !g.Verified {
			continue
		}
		// Compared against the empty string as well as against want, because
		// want is never empty: provenance always carries at least the manifest
		// name and the major version. A version recording nothing would
		// otherwise match a caller that could not compute its own identity,
		// which is the lenient rule this comment exists to refuse.
		if g.Provenance == "" || g.Provenance != want {
			refused++
			continue
		}
		return g.ID, refused
	}
	return "", refused
}

func databaseVersion(m *schema.Manifest) int {
	if m.Database != nil && m.Database.Version > 0 {
		return m.Database.Version
	}
	return 17
}

// databaseImage is the container image the docker provider runs Postgres from.
//
// Empty means the stock image built from the declared major, which is what
// every manifest written before this key existed means. It is read here rather
// than defaulted in the provider so that the one place that knows the manifest
// is the one place that reads it.
func databaseImage(m *schema.Manifest) string {
	if m == nil || m.Database == nil {
		return ""
	}
	return m.Database.Image
}

// databaseExtensions is what the manifest asks to be created in the golden
// before the source is copied into it.
func databaseExtensions(m *schema.Manifest) []string {
	if m == nil || m.Database == nil {
		return nil
	}
	return m.Database.Extensions
}

// databasePreloadLibraries is what the manifest asks the postmaster to load at
// server start, beyond the statistics module the provider always preloads.
func databasePreloadLibraries(m *schema.Manifest) []string {
	if m == nil || m.Database == nil {
		return nil
	}
	return m.Database.PreloadLibraries
}

// databaseStorageBytes is how large a filesystem the branch's data directory
// gets of its own, and zero for the layout every manifest written before this
// key existed asks for: the data directory on the container's writable layer.
//
// Zero is not a smaller number here, it is a different shape. The writable
// layer is the daemon's own disk, which is why a disk_fill fault aimed at a
// data directory on it is refused before it acts.
func databaseStorageBytes(m *schema.Manifest) int64 {
	if m == nil || m.Database == nil || m.Database.DataFilesystem == nil {
		return 0
	}
	return m.Database.DataFilesystem.SizeBytes
}

// extensions is the registry this orchestrator consults.
//
// Nil means the process wide one, which in the community build is empty, so
// every consult costs one function call over an empty slice. One accessor
// rather than the same three lines at each site, because a site that forgot
// the fallback would consult a registry nothing had ever registered into and
// report that nothing was plugged in.
func (o *Orchestrator) extensions() *extension.Registry {
	if o.opts.Extensions != nil {
		return o.opts.Extensions
	}
	return extension.Default
}

// reservedProviderNames are the names this build already answers to.
//
// Passed to the registry's validation so that a registration under one of them
// is refused rather than ignored. The engine consults the registry only after
// its own switch, so an ignored registration is a build somebody believes
// overrides the Docker provider and which silently does not.
//
// Built from the schema's constants rather than written out again, so a
// provider added to the engine cannot be left off this list.
func reservedProviderNames() map[string][]string {
	return map[string][]string{
		extension.SocketDatabaseProvider: {
			string(schema.DBDocker), string(schema.DBNeon),
			string(schema.DBSupabase), string(schema.DBDBLab),
			// pgurl was missing from this list while being a case in the
			// switch below, which is the precise failure the list exists to
			// prevent: a build registering a provider called pgurl would have
			// validated cleanly, been consulted only after the built in
			// switch, and never once been used. Found by writing down the
			// five extension points, and the reason there is now a test that
			// reads the schema's constants rather than trusting this slice.
			string(schema.DBPgURL), string(schema.DBXata),
		},
		extension.SocketRuntimeProvider: {
			string(schema.RuntimeLocal), string(schema.RuntimeKubernetes),
		},
		extension.SocketGoldenStore: {
			string(golden.KindLocal), string(golden.KindAzureBlob),
			string(golden.KindS3), string(golden.KindGCS),
		},
	}
}

// checkPolicy asks the registered hooks whether this environment may exist.
//
// The community build registers nothing, so this returns nil after one call
// over an empty slice. It is here rather than in the enterprise edition because
// the socket has to be in the thing being extended, and because a hook that
// only exists in a build nobody runs is a hook nobody has tested.
func (o *Orchestrator) checkPolicy(ctx context.Context) error {
	registry := o.extensions()
	if registry.Empty() {
		return nil
	}

	m := o.opts.Manifest
	req := extension.EnvironmentRequest{
		Repository: m.Name,
		Branch:     o.opts.Branch,
		EnvID:      o.envID,
		Provider:   "docker",
	}

	// Where this environment is about to run, for the residency rule.
	//
	// The field had no writer at all until placement existed, so an
	// organization policy naming allowed_regions could never fire: it guards on
	// Region being non-empty, and nothing ever set it. The policy was written,
	// tested, documented and dead. A target's region tag is the first thing in
	// the product that knows the answer, and this is where it is asked.
	//
	// The same pure function newRuntime used, so the region reported is the
	// region the environment is actually being built on rather than a second
	// opinion about it. An error is ignored because newRuntime has already
	// returned it and the run stopped there; reaching this line means placement
	// succeeded.
	if m.Runtime != nil && len(m.Runtime.Targets) > 0 {
		if target, err := o.placement(ctx); err == nil {
			req.Region = target.TargetTags[schema.RegionTag]
		}
	}
	if m.Database != nil && m.Database.Provider != "" {
		req.Provider = string(m.Database.Provider)
	}
	if m.Egress != nil {
		// The default first, because a manifest with no rules at all still has
		// one and it decides every host nothing names.
		req.EgressDefault = string(m.Egress.Default)
		req.EgressModes = make(map[string]string, len(m.Egress.Rules))
		for _, rule := range m.Egress.Rules {
			req.EgressHosts = append(req.EgressHosts, rule.Host)
			req.EgressModes[rule.Host] = string(rule.Mode)
		}
	}

	if err := registry.CheckPolicy(ctx, req); err != nil {
		// Recorded before it is returned, and this is the entry a security team
		// came for. Everything else in the audit stream says what somebody was
		// allowed to do; this one says what they were stopped from doing, which
		// is the only kind of entry that shows a control holding. It is also the
		// one action here that reaches a sink with nothing created yet, so a
		// refusal costs a forwarded entry and no resources at all.
		detail := o.auditDetail()
		detail["refusal"] = err.Error()
		o.audit(ctx, extension.AuditEntry{
			Action:     "environment.refused",
			TargetType: "environment",
			TargetID:   o.envID,
			Detail:     detail,
		})
		// Returned as it came. A policy hook's message names the policy and
		// what would satisfy it, and wrapping it in "environment creation
		// failed" would bury the only sentence that helps.
		return err
	}
	return nil
}

// Up brings the environment up.
//
// THE RESULT IS NIL WHEN open FAILS, and that is the whole of the contract
// worth knowing here. open is the state directory, the branch lock and the
// journal, so every failure touching those returns before result is assigned
// and the caller gets (nil, err).
//
// Three of the four callers are safe only because they read the result on the
// SUCCESS path, after checking the error, where result is always the value
// assigned below. That is a real invariant and it was written down nowhere, so
// it survived as folklore until af up read Services off the nil on its FAILURE
// path and printed a Go stack trace over an AF-RUN-040 it had already
// diagnosed correctly. The fifth caller is the one this comment is for, and
// the fifth caller is always somebody who was not there for that.
//
// The fix that removes the class rather than describing it is to assign result
// at the top, before open, so it is never nil and the error path always
// carries the environment id, which is what af up needs in order to say what
// the failure left standing. It is deliberately not done here. cli/ci.go
// checks `if up != nil` and then reads URL and Golden, so a non-nil result
// with empty fields would send it down a branch it currently skips, and
// deciding what it should do there is a real change rather than a mechanical
// one. Whoever takes it should start with that caller.
func (o *Orchestrator) Up(ctx context.Context) (*Result, error) { return o.up(ctx, false, nil) }

// up is Up. With onlyIfUp it starts nothing: a branch with no copy up is ErrNotUp.
// That is asked under the lock, so an af down that ran a moment ago is seen.
//
// first runs under the lock before anything else, and its error ends the call.
func (o *Orchestrator) up(ctx context.Context, onlyIfUp bool, first func() error) (result *Result, rerr error) {
	started := o.opts.Clock.Now()
	o.settleName(ctx)
	s, err := o.openLocking(ctx, "af up", o.envID)
	if err != nil {
		return nil, err
	}
	defer s.close()
	if first != nil {
		if err := first(); err != nil {
			return nil, err
		}
	}
	locked := o.opts.Clock.Now()
	var before []provider.RunningService
	if onlyIfUp {
		s.keep = true
		if err := o.unnamed(); err != nil {
			return nil, err
		}
		now, err := s.runtime.Status(ctx, o.envID)
		if err != nil {
			return nil, err
		}
		if !CopyIsUp(&Result{URL: o.openedURL(now), Services: now.Services}) {
			return nil, ErrNotUp
		}
		before = now.Services
	}
	ctx = s.tel.StartCommand(ctx, "af up")

	result = &Result{EnvID: o.envID}
	defer func() {
		if result != nil {
			result.Made = s.began || o.madeSince(ctx, s, locked)
		}
	}()

	// Before the first event, and before the cleanup log has a line about it:
	// another checkout's environment under the same id is not this one's to use,
	// to replace, or to report as failed. A question without an answer stops the
	// run further down, after the refusals that need no runtime.
	var refusal error
	refusal, s.unsure = o.whose(ctx, s, o.envID)
	if s.unsure == nil {
		s.unsure = o.unnamed()
	}
	if refusal == nil && s.unsure == nil {
		refusal = o.foreignBranch(ctx)
	}
	if refusal != nil {
		o.auditNotStarted(ctx, refusal)
		return result, refusal
	}

	// Said on every af up, before anything is created. An exact Supabase host
	// allowed beside a database that is not a Supabase branch sends the
	// application's key for that project to the real service, and the person
	// running af up should read that as the run starts, not find it later.
	for _, note := range manifest.EgressNotices(o.opts.Manifest) {
		o.progress(note)
	}

	// rec times each named phase of af up and reports it on the event stream
	// through phaseEmitter, so every phase event carries this environment and
	// reaches every sink, just like the lifecycle events.
	rec := phasetime.New(o.opts.Clock, o.phaseEmitter(s, "af up"))

	// The lifecycle events. Everything downstream of the engine is built on
	// these three: the control plane's environment row advances on them, the
	// dashboard shows what it shows because of them, and the local NDJSON log
	// is how `af support bundle` explains a run afterwards. Until this lane
	// they were declared and never emitted, so all three consumers were views
	// over an empty stream.
	//
	// ONE lifecycle handler, not two. Both sides of this merge added their own
	// and git kept both, because they do not overlap textually: every `af up`
	// would have emitted environment.creating twice and environment.ready or
	// environment.failed twice, the control plane storing each pair as two
	// events with different identifiers and the dashboard drawing both.
	//
	// Emitted through the bus rather than written anywhere directly, because
	// the bus is where redaction happens and a second path is a second thing to
	// remember to redact.
	o.event(s, events.EnvCreating, "creating "+o.envID,
		append(o.identity(), startedField(started))...)
	// Registered after s.close, so it runs before it: defers unwind last in
	// first out and the bus has to still be open for the last event to reach a
	// sink. Reading the named results is what makes this cover every return in
	// the function, including the ones added after this was written.
	defer func() {
		if rerr != nil {
			// The error code travels with the event so that the control plane
			// and the pull request comment can say why without parsing a
			// sentence written for a terminal.
			o.eventErr(s, events.EnvFailed, redact.Log(o.hide(rerr.Error())),
				append(o.identity(),
					startedField(started), events.F("code", string(codeOf(rerr))))...)
			return
		}
		o.event(s, events.EnvReady, o.envID+" is ready",
			append(append(o.identity(), startedField(started)),
				readyFields(result, o.runtimeIdentity(ctx, s),
					o.opts.Clock.Since(started).Seconds())...)...)
	}()
	// Registered after the ready/failed defer above, so it runs first: defers
	// unwind last in first out. It records where the time went on both success
	// and failure, as long as result exists, so a run that never finished
	// still names the phase that stopped it.
	defer func() {
		if result != nil {
			result.Phases = rec.Timings()
		}
	}()

	// Before anything is created, so that a refusal costs nothing. Checking
	// after the database branch exists would leave a branch behind every time a
	// policy refused, which is how a policy control becomes a resource leak.
	if err := rec.Run("policy", func() error {
		if err := o.checkPolicy(ctx); err != nil {
			return err
		}
		// Also before anything is created, for the same reason.
		if err := o.checkMigrateTools(); err != nil {
			return err
		}
		if err := o.recordScope(); err != nil {
			return err
		}
		return o.recordEnvOwner(ctx)
	}); err != nil {
		return result, err
	}
	defer func() {
		if s.unsure != nil {
			// Nothing was made, so there is nothing to count.
			o.auditNotStarted(ctx, rerr)
			return
		}
		// Reported whether the environment came up or not, because a failed
		// creation still consumed capacity and a meter that only counts
		// successes undercounts exactly the runs that cost the most.
		o.observe(ctx, extension.LifecycleEvent{
			Repository: o.opts.Manifest.Name,
			EnvID:      o.envID,
			Kind:       "environment.created",
			Seconds:    o.opts.Clock.Since(started).Seconds(),
		})
		// Beside the meter and not instead of it, because the two answer
		// different questions: the meter counts capacity consumed and the audit
		// entry says an environment holding a masked copy of production came
		// into being, for whom, and whether it worked. A failed creation is
		// recorded too, with the outcome, for the same reason the meter counts
		// one: a run that got far enough to fail got far enough to be worth
		// asking about.
		detail := o.auditDetail()
		detail["seconds"] = o.opts.Clock.Since(started).Seconds()
		detail["outcome"] = "created"
		if rerr != nil {
			detail["outcome"] = "failed"
			detail["code"] = string(codeOf(rerr))
		}
		o.audit(ctx, extension.AuditEntry{
			Action:     "environment.created",
			TargetType: "environment",
			TargetID:   o.envID,
			Detail:     detail,
		})
	}()

	// Before the database and before anything is built. A variable that is
	// missing produces a failure ten seconds later inside a container, in a log
	// nobody is watching, and it looks like the application is broken rather
	// than the configuration.
	var resolved *secrets.Resolved
	err = rec.Run("secrets", func() error {
		var serr error
		resolved, serr = o.resolveSecrets(ctx)
		return serr
	})
	if err == nil && s.unsure != nil {
		// Everything below may replace what is there, so it needs the answer.
		err = s.unsure
	}
	if err != nil {
		return result, err
	}

	// The database, the datastores, the platform values and the builds. prepare
	// runs them in their serial order unless the build can safely start first,
	// and says in its own comment which case this is.
	p, err := o.prepare(ctx, s, rec)
	if p != nil {
		result.Golden = p.golden
		result.NewDatabase = p.branch.New && p.branch.From == p.golden && p.golden != ""
		result.EmptySource = p.emptySource
		// Before the error is looked at: the database is there either way.
		o.recordBranchWarning(ctx, s, result, p.branch)
	}
	o.recordStoreWarnings(s, result)
	o.recordOldGolden(s, result)
	if err != nil {
		// The mail clear is the one failure prepare can return that removes the
		// environment itself. It is refused inside the database phase, before any
		// build or start, and removed here, once prepare has returned and any
		// overlapped build has been cancelled and waited for.
		var refusal *mailClearRefusal
		if errors.As(err, &refusal) {
			return result, o.removeAfterMailRefusal(ctx, s, refusal.err)
		}
		// One about a new masked copy says nothing against the app copy that is up.
		if codeOf(err) == aferrors.AFDB053 && !errors.Is(err, provider.ErrKeepDatabase) {
			return result, o.removeAfter(ctx, s, err, sessionsStay)
		}
		return result, err
	}
	branch, dbURL, migrateURL := p.branch, p.dbURL, p.migrateURL
	storeVars, providedStores, platform := p.storeVars, p.providedStores, p.platform
	specs := p.specs
	result.Built, result.Cached = p.built, p.cached
	result.Images = imagesOf(specs)

	// The production mail provider was cleared from the branch inside
	// prepareDatabases, straight after the branch was returned: before the
	// datastores, the platform values, any build and any start. See
	// clearMailOnBranch for the guarantee and for what it does not cover.

	// The runtime names itself rather than being named "local" here.
	//
	// The journal's provider field is not a label: Replay looks a deleter up
	// by it, so a record filed under the wrong runtime is a resource the
	// compensation path either hands to something that cannot delete it or
	// skips entirely. It was a true constant for as long as there was one
	// runtime, and it became a stored lie the moment there were two.
	runtimeName := s.runtime.Name()

	// The runtime records every resource here before it creates it.
	//
	// There is deliberately no matching commit, because the contract has no
	// place for one: the callback fires before the create and the runtime never
	// calls back afterwards. That leaves each record in the intent state, which
	// the journal treats as "this may or may not exist at the provider", and
	// which is exactly right for a name the runtime is about to use. The
	// compensating delete addresses it by that name, so a crash between this
	// line and the create compensates identically to a crash after it.
	//
	// A post-create hook would let the record carry the provider's own
	// identifier, which is worth having for a runtime whose names are not
	// addressable. That is a change to provider.EnvSpec and belongs with
	// whoever owns the runtime contract rather than here.
	recordIntent := func(kind, id string) error {
		_, jerr := s.journal.Intent(ctx, o.envID, runtimeName, journal.Kind(kind), id, nil)
		return jerr
	}

	// The network comes before the database, and the database before the
	// services, and the order is not arbitrary. A service reads DATABASE_URL
	// out of its environment at creation time, and that string names the
	// database by its alias on this network. Attaching after the services
	// started would hand every one of them an address that did not resolve
	// when it read it, which is what the first run of this actually did.
	// Only a provider whose branches are local containers has anything to
	// attach. A cloud provider's connection string already works from inside a
	// container, so the URL handed to the services is the one it gave us. The
	// interface says as much; this is where that becomes true rather than a
	// comment.
	insideURL, insideMigrateURL := dbURL, migrateURL
	var databaseRoutes []provider.DatabaseRoute
	err = rec.Run("network", func() error {
		if !o.opts.Manifest.HasPostgres() {
			return nil
		}
		attachable, isLocalBranch := s.dbProv.(local.Attachable)
		switch {
		case !isLocalBranch:
			var nerr error
			insideURL, insideMigrateURL, databaseRoutes, nerr = relayDatabaseURLs(
				dbURL, migrateURL, o.opts.Manifest.Egress, s.dbProv.Capabilities().SharedAddress)
			return nerr
		case !s.runtime.Capabilities().AttachesLocalDatabase:
			// A database that is a container on this machine and a runtime that
			// is not on this machine. Every service would come up holding a
			// connection string pointing at an address inside a daemon its
			// cluster cannot route to, and the failure would arrive later as an
			// application that cannot reach its database, which sends people
			// looking at their own code.
			return aferrors.Coded(aferrors.AFRUN044, "detail", fmt.Sprintf(
				"the database provider makes branches as containers on this machine and the "+
					"%s runtime cannot reach them. Use a database provider the environment "+
					"can already reach", s.runtime.Name()))
		default:
			networked, ok := s.runtime.(interface {
				EnsureNetworks(context.Context, string, func(string, string) error) (string, error)
				AttachDatabase(context.Context, local.Attachable, string, string, secrets.Value) (secrets.Value, error)
			})
			if !ok {
				return aferrors.Coded(aferrors.AFRUN044, "detail", fmt.Sprintf(
					"the %s runtime declares that it attaches a local database and does not "+
						"implement it", s.runtime.Name()))
			}
			// The network comes before the database, and the database before the
			// services, and the order is not arbitrary. A service reads
			// DATABASE_URL out of its environment at creation time, and that
			// string names the database by its alias on this network. Attaching
			// after the services started would hand every one of them an address
			// that did not resolve when it read it, which is what the first run of
			// this actually did.
			networkID, nerr := networked.EnsureNetworks(ctx, o.envID, recordIntent)
			if nerr != nil {
				return nerr
			}
			var innerr error
			insideURL, innerr = networked.AttachDatabase(ctx, attachable, branch.ProviderRef, networkID, dbURL)
			if innerr != nil {
				return innerr
			}
			insideMigrateURL = insideURL
			return nil
		}
	})
	if err != nil {
		return result, err
	}
	o.opts.Redactor.Register(insideURL.Reveal())
	o.opts.Redactor.Register(insideMigrateURL.Reveal())

	// The datastores' addresses, rewritten the same way and for the same
	// reason: the provider hands out an address on the host's loopback, and a
	// service in a container is not on the host's loopback. Each store joins
	// the environment's network under its OWN name, so an application already
	// configured to reach a store called events reaches it without a line of
	// change.
	if len(storeVars) > 0 {
		rewritten, attachErr := o.attachDatastores(ctx, s, storeVars, recordIntent)
		if attachErr != nil {
			return result, attachErr
		}
		storeVars = rewritten
	}

	// An authority is generated only when something in the policy needs the
	// sidecar to read inside TLS. An environment whose rules are all plain
	// allow or block never terminates a connection, and asking its services to
	// trust a certificate they will never see is a change to their trust store
	// for no reason.
	// The runtime's progress lines go to the event stream as well as to the
	// terminal. They are the only thing said during the readiness wait, which
	// is the longest part of a run, and in dashboard mode the terminal
	// reporter is silenced, so without this the display goes quiet for
	// minutes at exactly the point somebody is watching it.
	var spec provider.EnvSpec
	err = rec.Run("spec", func() error {
		names := make(map[string]bool, len(specs))
		for _, sv := range specs {
			names[sv.Name] = true
		}
		// Before the spec rather than inside the runtime, because the manifest is
		// here. A store this build cannot bring to its declared stance is refused
		// NOW, before a single image runs: the alternative is an environment that
		// comes up green with a broker holding no topic in it, which is the empty
		// stance under a different word and is not what the manifest said.
		stanceJobs, serr := o.stanceJobs()
		if serr != nil {
			return serr
		}
		spec = provider.EnvSpec{
			EnvID: o.envID, Branch: o.opts.Branch, Services: specs,
			Datastores:           providedStores,
			StanceJobs:           stanceJobs,
			Egress:               o.opts.Manifest.Egress,
			DatabaseURL:          insideURL,
			MigrationDatabaseURL: insideMigrateURL,
			DatabaseRoutes:       databaseRoutes,
			Journal:              recordIntent,
			Progress: func(line string) {
				// engine.progress, not service.log. A real run showed why: the
				// non-TTY fallback folds service.log away as noise, correctly,
				// because a service writes thousands of lines and a build log is
				// not the place for them. These are lifecycle steps rather than
				// service output, they arrive perhaps four times in a run, and
				// folding them away restored exactly the silence this exists to
				// end.
				o.event(s, events.Progress, line, serviceField(line, names)...)
				o.progress(line)
			},
		}
		spec.OnEmptyDatabase = emptyDatabaseCheck(migrateURL)
		spec.SandboxCredentials = resolved.Sidecar
		spec.ModelEnv = o.modelEnv(ctx)

		// Resolved before anything starts, so that a rule naming an emulator this
		// build does not have refuses the environment rather than producing one
		// whose S3 calls fail three minutes later.
		emulators, serr := emulatorsFor(o.opts.Manifest.Egress, o.extensions())
		if serr != nil {
			return serr
		}
		spec.Emulators = emulators

		// The resolved values reach the services here rather than in the spec
		// builder, because the lookup is per environment and the builder runs per
		// service. Each service still receives only the names it declared, so one
		// service's variable does not travel to another's.
		applyResolved(spec.Services, resolved)

		packs, serr := o.mockPacks()
		if serr != nil {
			return serr
		}
		spec.MockPacks = packs
		words := o.codeWords(resolved)
		spec.CodeNames, spec.CodeValues = words.Names, words.Values

		// Every service receives every datastore's address, under the variable
		// named after the store. A service that declared the variable itself keeps
		// its own value, which is what lets somebody point one service at
		// something else without editing the engine.
		for name, value := range storeVars {
			for i := range spec.Services {
				if spec.Services[i].Env == nil {
					spec.Services[i].Env = map[string]secrets.Value{}
				}
				if _, set := spec.Services[i].Env[name]; !set {
					spec.Services[i].Env[name] = value
				}
			}
		}

		// Every service receives the signing secrets for the providers whose
		// callbacks this environment will send, so that af webhook trigger and the
		// application's own verification agree without anybody configuring the
		// same value twice.
		for name, value := range o.WebhookSecrets() {
			for i := range spec.Services {
				if spec.Services[i].Env == nil {
					spec.Services[i].Env = map[string]secrets.Value{}
				}
				if _, set := spec.Services[i].Env[name]; !set {
					spec.Services[i].Env[name] = secrets.New(value)
				}
			}
			o.opts.Redactor.Register(value)
		}

		// The services a platform cron calls receive the environment's own cron
		// secret, so a route that checks the bearer header takes the branch it
		// takes in production when af cron run sends it.
		if serr := o.injectCronSecret(&spec); serr != nil {
			return serr
		}

		// Last, after every other source of a service's variables, so that
		// nothing can put a production value back under a name the branch owns.
		for _, note := range confineToBranch(&spec, platform, o.opts.Redactor.Register) {
			o.progress(note)
		}

		trust, serr := databaseTrust(ctx, s.dbProv, branch)
		if serr != nil {
			return serr
		}
		if needsInspection(o.opts.Manifest.Egress) {
			ca := o.currentAuthority(ctx, s)
			if ca == nil {
				var caErr error
				if ca, caErr = envcert.Generate(o.envID, o.opts.Clock.Now()); caErr != nil {
					return caErr
				}
				o.progress("issued a certificate for this app copy so the proxy can read inside TLS where the policy needs it")
			}
			spec.CACertPEM, spec.CAKeyPEM = ca.CertPEM, ca.KeyPEM
			o.opts.Redactor.Register(ca.KeyPEM.Reveal())
		}
		if serr := installDatabaseTrust(&spec, trust); serr != nil {
			return serr
		}
		if trust != "" {
			o.progress("prepared database certificates for the service containers")
		}
		o.opts.Redactor.Register(spec.DatabaseURL.Reveal())
		o.opts.Redactor.Register(spec.MigrationDatabaseURL.Reveal())
		return requireResolvedServices(spec.Services)
	})
	if err != nil {
		return result, err
	}

	for _, svc := range spec.Services {
		o.event(s, events.ServiceStarting, svc.Name+" is starting",
			events.F("service", svc.Name), events.F("kind", svc.Kind),
			events.F("state", "starting"))
	}

	if o.beforeMigrations != nil && result.NewDatabase {
		o.beforeMigrations(ctx, s)
	}
	var env provider.Env
	err = rec.Run("start", func() error {
		var serr error
		env, serr = o.shareStart(s.runtime.Up(ctx, spec))
		return serr
	})
	missed := map[string]string{}
	for i, svc := range env.Services {
		if svc.State == provider.NotStarted {
			reason, _, _ := strings.Cut(strings.TrimSpace(svc.Detail), "\n")
			missed[svc.Name] = strings.Join(strings.Fields(reason), " ")
			env.Services[i].Detail = missed[svc.Name]
		}
	}
	result.Services = env.Services
	// Emitted before the error is returned, not after. A run that failed with
	// three of five services up is exactly when somebody needs to see which
	// three, and returning first would leave the dashboard showing all five
	// starting forever.
	for _, svc := range env.Services {
		t, level := events.ServiceReady, events.LevelInfo
		if svc.State == provider.NotStarted {
			t, level = events.ServiceExited, events.LevelWarn
		} else if !svc.Ready {
			t, level = events.ServiceExited, events.LevelError
		}
		// Empty fields are left off rather than sent empty. A real run showed
		// "service.ready web is running detail= " on every line, because a
		// service that started cleanly has no detail to give, and a key with
		// nothing after it is noise in the one place a reader is scanning.
		o.emit(s, level, t, svc.Name+" is "+orDefault(svc.State, "unknown"),
			nonEmpty("service", svc.Name, "kind", svc.Kind,
				"url", svc.URL, "state", svc.State, "detail", svc.Detail)...)
	}
	// Also when the run was cancelled: a migration can have run and a service can be up.
	late, cancelLate := context.WithTimeout(context.WithoutCancel(ctx), lateLimit)
	defer cancelLate()
	if err != nil {
		if _, serr := o.emptySessions(late, s, branch, &p.emptied); serr != nil {
			return result, o.removeAfter(ctx, s, o.afterFailedStart(serr, err), sessionsStay)
		}
		return result, err
	}

	// Again now that the migrations have run, because one of them can have moved the
	// sessions to a table of another name. Before the personas, whose own sessions
	// have to stay.
	migrated, err := o.emptySessions(late, s, branch, &p.emptied)
	if err != nil {
		return result, o.removeAfter(ctx, s, err, sessionsStay)
	}
	result.Sessions = o.sessionsReport(ctx, s, p.golden, p.emptied, migrated)
	result.Sessions.Stores = o.storeSessions(ctx, p.storeVars)
	for _, line := range result.Sessions.Lines() {
		o.progress(line)
	}

	if slices.ContainsFunc(spec.Services, func(s provider.ServiceSpec) bool { return s.Optional }) {
		data, err := json.Marshal(missed)
		if err != nil {
			return result, err
		}
		if err := s.db.SetMeta(ctx, "not-started/"+o.envID, string(data)); err != nil {
			return result, err
		}
	}

	// The branch's sign in site address is set once the services are up and
	// before any account is created: a sign in link made later must lead to
	// the environment. A failure is degraded, except AF-DB-050, which tears the
	// environment down because its mail would still reach production.
	// applyAuthSite and provisionPersonas are timed as one phase. A persona
	// failure is not a phase failure: it only records a degraded note, and af
	// up still succeeds because the environment is browsable.
	err = rec.Run("personas", func() error {
		pctx := phasetime.WithStages(ctx, rec, "personas")
		if aerr := phasetime.Stage(pctx, "auth-site", func() error {
			return o.applyAuthSite(ctx, s, result, o.openedURL(env))
		}); aerr != nil {
			return aerr
		}

		// After the services, because the migrations run as part of bringing them
		// up and a persona is a row in a table those migrations create. Before
		// this, running af up and then opening the application by hand gave you an
		// environment with no accounts in it, and the sign in page had nothing to
		// accept. Provisioning is idempotent, so af test reconciling the same
		// personas afterwards is a no-op rather than a second set.
		//
		// A failure here does not fail af up. The environment is running and can
		// be browsed; what is missing is the accounts, and that is worth saying
		// loudly rather than tearing down everything that did work. Sessions of
		// real people that stayed are no such failure: they end the run.
		var provisioned *personas.Result
		perr := phasetime.Stage(pctx, "provision", func() error {
			var err error
			provisioned, err = o.provisionPersonas(ctx, s)
			return err
		})
		if codeOf(perr) == aferrors.AFDB053 {
			return o.removeAfter(ctx, s, perr, sessionsStay)
		} else if perr != nil {
			o.recordPersonaFailure(s, result, perr)
			return nil
		} else if provisioned.VisitorOnly() {
			result.Degraded = append(result.Degraded, report.NoUsersTable)
		} else if provisioned != nil {
			result.Personas = len(provisioned.Accounts)
		}
		return nil
	})
	if err != nil {
		return result, err
	}

	if o.opts.VerifyOpeningPage {
		if err := o.checkOpeningPage(ctx, result, s.runtime, local.WaitForOpeningPage); err != nil {
			return result, err
		}
		result.RefusedHosts = o.startRefusals(ctx, s.runtime, started)
	}
	result.URL = o.openedURL(env)
	result.Proxied = env.ProxyReady
	result.Duration = o.opts.Clock.Since(started)
	result.Replaced = ReplacedServices(before, result.Services)
	o.rememberUp(result, resolved)
	return result, nil
}

// prepared is what the database, the datastores, the platform values and the
// builds hand the rest of af up. prepare fills it in phase order. On a failure
// it holds what the phases before the failing one produced, so the result can
// still say which golden the environment was branched from.
type prepared struct {
	golden         string
	branch         provider.Branch
	dbURL          secrets.Value
	migrateURL     secrets.Value
	emptySource    bool
	emptied        personas.EmptiedSessions
	storeVars      map[string]secrets.Value
	providedStores []string
	platform       *provider.ServiceEnv
	specs          []provider.ServiceSpec
	built, cached  int
}

// prepare runs the phases from the database to the build: database,
// datastores, platform-env and build.
//
// The serial order is the default, and it is the only order for a provider
// whose branch carries platform variables. A browser bundle is compiled with
// those variables, and they exist only once the branch does, so the build has
// to wait for them.
//
// For every other provider the build may start first and run beside the
// database work. Nothing the build reads comes from the database. It reads the
// manifest and the services' own directories, and the stores the environment
// will provide, which the manifest predicts. prepareOverlapped checks that
// prediction against the real stores before it keeps the result.
//
// The security guards all sit where they always did, inside the database phase
// or later: the default branch guards (AF-DB-047 and AF-DB-048) are in
// database, checkPolicy runs before prepare, and the egress setup runs in the
// spec phase after prepare returns. None of them moves with the overlap.
func (o *Orchestrator) prepare(ctx context.Context, s *session, rec *phasetime.Recorder) (*prepared, error) {
	p := &prepared{}
	_, needsPlatform := s.dbProv.(provider.ServiceEnvProvider)
	if needsPlatform {
		if err := o.prepareDatabases(ctx, s, rec, p); err != nil {
			return p, err
		}
		return p, o.prepareBuild(ctx, s, rec, p)
	}
	return o.prepareOverlapped(ctx, s, rec, p)
}

// prepareDatabases runs the three phases that come before the build, in the
// order af up has always run them, with the production mail clear between the
// first two.
//
// The clear is here and not after prepare because prepare includes the image
// build, which runs the repository's own Dockerfile and build commands. A build
// that started while the branch still held production's mail provider was a
// window the clear had to close before it opened. The clear runs straight after
// the branch is returned, so it precedes the datastores, the platform values
// and every build on both the serial and the overlapped path.
//
// A clear that fails returns a *mailClearRefusal, and Up removes the
// environment when it sees one. It is not removed here, because on the
// overlapped path a speculative build may still be running, and prepareOverlapped
// cancels and waits for it after this returns.
func (o *Orchestrator) prepareDatabases(
	ctx context.Context, s *session, rec *phasetime.Recorder, p *prepared,
) error {
	if !o.opts.Manifest.HasPostgres() {
		// A fresh run still needs the ownership checks for independent stores.
		if o.wantsFresh(s) && len(goldenDatastoreNames(o.opts.Manifest)) > 0 {
			if err := o.mayReplace(ctx, s); err != nil {
				return err
			}
		}
		return o.prepareStores(ctx, s, rec, p)
	}
	o.noteStep("database")
	err := rec.Run("database", func() error {
		var dberr error
		dbctx := phasetime.WithStages(ctx, rec, "database")
		p.golden, p.branch, p.dbURL, p.migrateURL, p.emptySource, dberr = o.database(dbctx, s)
		return dberr
	})
	if err != nil {
		return err
	}

	// The production mail provider comes off the branch here, once the branch
	// exists and before anything else touches it. Not conditional on the site
	// address, so an empty one cannot skip it. The branch is the one database
	// returned, not a second lookup.
	if merr := o.clearMailOnBranch(ctx, s, p.branch); codeOf(merr) == aferrors.AFDB053 {
		return merr // the database may be production, and that is not about mail
	} else if merr != nil {
		return &mailClearRefusal{err: merr}
	}
	// Nobody real may be signed in to the copy, whatever the personas are. Here,
	// because nothing can reach the branch yet and nothing of ours is in it.
	if p.emptied, err = o.emptySessions(ctx, s, p.branch, nil); err != nil {
		return err
	}
	return o.prepareStores(ctx, s, rec, p)
}

func (o *Orchestrator) prepareStores(ctx context.Context, s *session, rec *phasetime.Recorder, p *prepared) error {
	// The second store, and every one after it, before the services are built.
	//
	// Before rather than after, because a store the environment PROVIDES is
	// not also built as a service: a manifest that declares a datastore called
	// events and a service called events is declaring one thing twice, and
	// starting both would put two ClickHouses on one network under one name,
	// with Docker answering half the application's queries with the empty one.
	o.noteStep("datastores")
	err := rec.Run("datastores", func() error {
		var derr error
		p.storeVars, p.providedStores, derr = o.datastores(ctx, s)
		return derr
	})
	if err != nil {
		return err
	}

	// What the branch's own platform services are, asked once the branch
	// exists and before anything is built, because a browser bundle is
	// compiled with the address in it. A provider that cannot say fails the
	// environment here: the only other source of these values is the secret
	// chain, and the secret chain's are production's.
	o.noteStep("platform")
	return rec.Run("platform-env", func() error {
		var perr error
		p.platform, perr = platformEnvFor(ctx, s.dbProv, p.branch)
		return perr
	})
}

// prepareBuild runs the build phase with the values the database side has
// produced. The serial path runs it after that side; the overlapped path runs
// it again only when the speculative build has to be thrown away.
func (o *Orchestrator) prepareBuild(ctx context.Context, s *session, rec *phasetime.Recorder, p *prepared) error {
	return rec.RunDetail("build", func() (string, error) {
		var berr error
		p.specs, p.built, p.cached, berr = o.buildServices(ctx, s, p.providedStores, p.platform)
		if berr != nil {
			return "", berr
		}
		return fmt.Sprintf("%d built, %d cached", p.built, p.cached), nil
	})
}

// prepareOverlapped starts the build in its own goroutine, before the database
// side, and runs the database side here exactly as the serial path does.
//
// The build is given the predicted store names and no platform. Both are
// checked once the database side has finished. If the real store names differ,
// or a platform appeared, the speculative build is thrown away and the build
// runs again serially with the real values. Images are cached by tag, so the
// second pass costs little.
//
// The two sides use two contexts. A failure in the build cancels nothing on the
// database side: a branch that is half created when its context is cancelled
// is the resource the journal exists to keep track of, so the database side
// always runs to its own end. A failure on the database side cancels the build,
// then waits for it, so no build outlives this call.
//
// The mail clear and the build, and why the overlap cannot hand the build a
// branch value. The clear runs inside prepareDatabases, so on this path it is
// recorded beside the speculative build, not before it. That is safe because
// the build holds no branch value and makes no branch call:
//   - buildServices receives the predicted store names and a nil platform. It
//     receives no branch, no connection string and no provider reference.
//   - The build request carries the manifest's build arguments (static text from
//     the manifest), the context files on disk, the generated Dockerfile when
//     there is one, and the environment's identifier as an image label. The
//     identifier is derived from the branch name when the orchestrator is made,
//     before any database call, and it is not an address, key or reference.
//   - With a nil platform, publicBuildEnv returns no names and platformBuild
//     adds no argument and no Dockerfile line, so no branch value can be
//     injected. A build container gets no environment variable from the session.
//   - The provider that needs platform values (ServiceEnvProvider) takes the
//     serial path, so its build starts only after prepareDatabases has returned,
//     and therefore after the clear. Supabase is the only provider in the tree
//     that can clear mail, and it implements ServiceEnvProvider.
//   - A provider that could clear mail without the platform capability would
//     take this path, and its clear would run beside the build. The list above
//     still holds for it: the build gets no branch value.
func (o *Orchestrator) prepareOverlapped(
	ctx context.Context, s *session, rec *phasetime.Recorder, p *prepared,
) (*prepared, error) {
	predicted := o.predictedStores()

	buildCtx, cancelBuild := context.WithCancel(ctx)
	defer cancelBuild()
	dbCtx, cancelDB := context.WithCancel(ctx)
	defer cancelDB()

	type speculative struct {
		specs         []provider.ServiceSpec
		built, cached int
		err           error
	}
	done := make(chan speculative, 1)
	go func() {
		var out speculative
		out.err = rec.RunDetail("build", func() (string, error) {
			var berr error
			out.specs, out.built, out.cached, berr = o.buildServices(buildCtx, s, predicted, nil)
			if berr != nil {
				return "", berr
			}
			return fmt.Sprintf("%d built, %d cached", out.built, out.cached), nil
		})
		done <- out
	}()

	if err := o.prepareDatabases(dbCtx, s, rec, p); err != nil {
		// The build is only a speculation now, so it is cancelled and waited
		// for. Returning first would leave a build running after af up had
		// given up, and the error returned is the database's, not the build's
		// cancellation.
		cancelBuild()
		<-done
		return p, err
	}
	if !sameNames(predicted, p.providedStores) || p.platform != nil {
		cancelBuild()
		<-done
		return p, o.prepareBuild(ctx, s, rec, p)
	}

	out := <-done
	if out.err != nil {
		return p, out.err
	}
	p.specs, p.built, p.cached = out.specs, out.built, out.cached
	return p, nil
}

// predictedStores is the list of stores the overlapped build assumes the
// environment will provide. Tests replace it to make the prediction wrong.
func (o *Orchestrator) predictedStores() []string {
	if o.predictStores != nil {
		return o.predictStores(o.opts.Manifest)
	}
	return goldenDatastoreNames(o.opts.Manifest)
}

// sameNames reports whether two lists hold the same names in the same order.
func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// recordBranchWarning says what is wrong with a database that works, in the
// same three places as recordPersonaFailure.
func (o *Orchestrator) recordBranchWarning(ctx context.Context, s *session, result *Result, b provider.Branch) {
	p, ok := s.dbProv.(interface {
		BranchWarning(context.Context, provider.Branch) (said string, open bool)
	})
	if !ok || b.ProviderRef == "" {
		return
	}
	msg, open := p.BranchWarning(ctx, b)
	o.recordWarning(s, result, msg, open)
}

// recordStoreWarnings does the same for the servers of the other stores. Two
// stores can be on one server, which is then named once.
func (o *Orchestrator) recordStoreWarnings(s *session, result *Result) {
	for _, h := range s.stores {
		if !slices.Contains(result.OpenDatabases, h.warning) {
			o.recordWarning(s, result, h.warning, true)
		}
	}
}

// recordOldGolden puts a refresh that did not finish beside the other warnings. Its line
// was printed when it happened.
func (o *Orchestrator) recordOldGolden(s *session, result *Result) {
	if s.oldGolden != "" {
		o.emit(s, events.LevelWarn, events.Warning, s.oldGolden)
		result.Degraded = append(result.Degraded, s.oldGolden)
	}
}

func (o *Orchestrator) recordWarning(s *session, result *Result, msg string, open bool) {
	msg = o.opts.Redactor.String(msg)
	if msg == "" {
		return
	}
	if open {
		result.OpenDatabases = append(result.OpenDatabases, msg)
	}
	o.progress(msg)
	o.emit(s, events.LevelWarn, events.Warning, msg)
	result.Degraded = append(result.Degraded, msg)
}

// recordPersonaFailure says, three ways, that the accounts could not be made:
// a progress line, a warning event, and the result's Degraded list that every
// front end prints. A progress line alone scrolled past under the build output
// and the run ended "ok" with nobody able to sign in.
func (o *Orchestrator) recordPersonaFailure(s *session, result *Result, perr error) {
	msg := "the test users could not be created, so signing in will not work: " +
		o.opts.Redactor.String(perr.Error())
	o.progress(msg)
	o.emit(s, events.LevelWarn, events.Warning, msg)
	result.Degraded = append(result.Degraded, msg)
}

// codeOf reports the engine error code carried by err, or the empty string.
//
// The code travels on the failure event so that a consumer can react to
// AF-DB-001 rather than to a sentence written for a terminal, which is the
// difference between a dashboard that can group failures and one that shows a
// list of English.
// readyFields is the payload of the environment.ready event.
//
// A function rather than a literal inside Up so that the one decision it makes
// can be tested without a Docker daemon. What it decides is whether to send
// preview_url at all.
//
// Omitted rather than sent empty. Result.URL is documented as empty when the
// manifest declares no web service, and a consumer reading preview_url cannot
// tell an empty string from a field somebody forgot to set: one means "there
// is nothing to open" and the other means "this is broken", and they want
// opposite responses. An absent key says the first and cannot be rendered as a
// link by accident.
//
// This will matter more than it does today. Lane 4 reports that a Kubernetes
// environment with no runtime.domain configured has no reachable address for
// any service, so empty becomes the ordinary case there rather than the
// unusual one. The runtime name is a parameter for the same reason: there is
// one runtime on this branch and there is about to be more than one.
func readyFields(res *Result, runtime string, seconds float64) []events.Field {
	fields := []events.Field{
		events.F("golden_version", res.Golden),
		events.F("runtime", runtime),
		events.F("seconds", seconds),
		events.F("proxied", res.Proxied),
	}
	// Two keys for one value, deliberately, because two consumers already
	// disagree about the name and both are shipped. The dashboard reads `url`
	// (internal/hud/model.go, and its committed golden frames assert it). The
	// control plane reads `preview_url` and writes it to the environments row
	// (web/apps/api/src/ingest.ts). Emitting one of them silently empties the
	// other: the dashboard would draw no address, or the column the web
	// application serves would stay null forever.
	//
	// They should converge on one name. That is a change to a stored column and
	// a rendered frame at once, so it belongs to whoever owns both rather than
	// to a merge, and this carries the cost of the disagreement in the meantime.
	if res.URL != "" {
		fields = append(fields,
			events.F("url", res.URL),
			events.F("preview_url", res.URL))
	}
	return fields
}

func codeOf(err error) aferrors.Code {
	var e *aferrors.Error
	if aferrors.As(err, &e) {
		return e.Code()
	}
	return ""
}

// nonEmpty builds fields from key and value pairs, leaving out the values that
// are empty.
//
// Variadic strings rather than a map so the order is the caller's: the display
// sorts by key, but the NDJSON sink and anything reading the file get them as
// written, and "service" first is what a person scanning a log wants.
func nonEmpty(kv ...string) []events.Field {
	out := make([]events.Field, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] == "" {
			continue
		}
		out = append(out, events.F(kv[i], kv[i+1]))
	}
	return out
}

// serviceField attaches a service name to a runtime progress line when the
// line names one.
//
// The runtime writes "web: running migrations", so the name is the prefix. It
// is matched against the services this environment actually has rather than
// split on the first colon, because "error: something" is not a service called
// error and a row named for one would be a row nobody can explain.
func serviceField(line string, names map[string]bool) []events.Field {
	name, _, ok := strings.Cut(line, ": ")
	if !ok || !names[name] {
		return nil
	}
	return []events.Field{events.F("service", name)}
}

// database makes sure a verified golden exists and branches it.
// database branches the golden and returns the two connection strings that
// come out of it.
//
// Two, because they are for different things. An application should use the
// pooled endpoint where the provider has one; a migration must not, because a
// transaction pooler does not support the session level features migrations
// use. A provider with no pool returns the same string twice, which is the
// honest answer for it.
//
// The last result says whether the golden it chose was built from nothing.
// It is decided from the provenance the golden was selected by rather than
// from the manifest alone, so a golden reused from an earlier run answers for
// what it holds and not for what the manifest says today.
func (o *Orchestrator) database(ctx context.Context, s *session) (string, provider.Branch, secrets.Value, secrets.Value, bool, error) {
	var zero provider.Branch

	goldens, err := s.dbProv.ListGoldens(ctx)
	if err != nil {
		return "", zero, secrets.Value{}, secrets.Value{}, false, err
	}
	o.MarkOldGoldens(goldens)
	s.goldens = goldens

	// Whose golden it is, not merely that something produced it.
	//
	// The pool is shared. The Docker provider keeps goldens as images on a
	// machine wide daemon, and a configured store is shared by a fleet on
	// purpose, so selecting the newest verified golden and nothing else means
	// a preview of one project branches a masked copy of another project's
	// database. That happened twice. First with no filter at all: bringing the
	// control plane up branched a golden an example had refreshed thirty
	// seconds earlier. Then again with a filter on the masking rules digest,
	// which looks like a project key and is not one, because two projects with
	// no masking.yaml declare identical rules and hash to the same value.
	//
	// The identity that does separate projects is built in provenance.go, out
	// of the manifest name, the variable naming production, the seed command,
	// the masking digest, the subset and the major version. It is exact
	// equality rather than a prefix or a subset match: a golden either was
	// made for this work or it was not.
	prov, provErr := o.provenanceOf()
	if provErr != nil {
		return "", zero, secrets.Value{}, secrets.Value{}, false, provErr
	}
	want := prov.digest()
	if s.keep {
		// The database is there and stays, so which golden is newest and whether one
		// is due says nothing about it.
		version, _, err := o.branchGolden(ctx, s)
		if err != nil {
			return "", zero, secrets.Value{}, secrets.Value{}, false, err
		}
		return withEmpty(prov.empty())(o.branchFrom(ctx, s, version, "which this app copy has already"))
	}
	if o.opts.SeedRoot != "" {
		// One that is there was filled by the old version of another change.
		goldens = nil
	}
	version, refused := pickGolden(goldens, want)
	// A configured source and nothing to branch is a refusal rather than an
	// empty database.
	//
	// The fallback below makes an empty golden and says so in its comment: "No
	// source database is configured, so the golden is an empty one". That
	// condition was never checked. A manifest naming a source and reaching
	// this line got an empty database, the migrations ran against it, and the
	// environment came up looking correct with none of production's shape or
	// volume in it, which is the one thing a preview is for.
	if version == "" && o.opts.Manifest.Database != nil && o.opts.Manifest.Database.SourceURLEnv != "" {
		// Which of the two refusals this is depends on whether the source can
		// be read at all, and the more specific one wins.
		//
		// AF-DB-012 says no golden here was made for this project and names
		// how many were made for something else, which is the right answer
		// when the source is there and a refresh has simply not run. When the
		// variable naming production holds nothing, that sentence is a count
		// of other people's goldens in front of a reader whose actual problem
		// is one unset variable, and its next step sends them to
		// 'af golden refresh' to be told so by the second command instead of
		// the first.
		source, sourceErr := o.sourceURL(ctx)
		if sourceErr == nil && source.IsZero() {
			// A machine that only pulls copies never has the source, and setting it is
			// not what its user has to do.
			if old := o.goldenFromOldDefaults(goldens, "", o.opts.Manifest.Database.SourceURLEnv); old != nil {
				return "", zero, secrets.Value{}, secrets.Value{}, false, old
			}
		}
		if sourceErr != nil {
			return "", zero, secrets.Value{}, secrets.Value{}, false, sourceErr
		}
		if source.IsZero() {
			return "", zero, secrets.Value{}, secrets.Value{}, false,
				aferrors.Coded(aferrors.AFDB016,
					"variable", o.opts.Manifest.Database.SourceURLEnv)
		}
		for _, g := range goldens {
			if g.RefreshReason != "" && g.Provenance == want {
				return "", zero, secrets.Value{}, secrets.Value{}, false, pgurldb.RefreshRequired(g.ID, g.RefreshReason)
			}
		}
		if old := o.goldenFromOldDefaults(goldens, "", ""); old != nil {
			return "", zero, secrets.Value{}, secrets.Value{}, false, old
		}
		return "", zero, secrets.Value{}, secrets.Value{}, false,
			aferrors.Coded(aferrors.AFDB012, "count", fmt.Sprint(refused))
	}

	// A pinned version replaces the choice and skips the refresh below.
	// Refused rather than fallen back on when it is gone or unverified: the
	// caller pinned it because a second environment already branched it, and
	// quietly using a different one would produce a comparison between two
	// databases that were never the same. That is the failure mode the
	// rehearsal branch in insights.go carries the same warning about.
	if pinned := o.opts.PinGolden; pinned != "" {
		version = ""
		for _, g := range goldens {
			// The provenance is checked on this path too. A pin says which of
			// this project's goldens to use, not that the check is waived, and
			// the only thing standing between a pin and another project's data
			// is that today's only caller happens to pass a version it made
			// itself. That is a property of the caller and not of this code,
			// and the next caller will not know it was load bearing.
			if g.ID == pinned && g.Verified && g.Provenance == want {
				version = g.ID
				break
			}
			if g.ID == pinned && g.FromOlderAF {
				old := aferrors.Coded(aferrors.AFORC009, "version", pinned)
				old.Entry.Message = "The database copy " + pinned + " that this comparison needs was made by an earlier version of af and is not used any more."
				old.Entry.NextStep = o.howToReplace(ctx, goldens) + " Then run the comparison again."
				return "", zero, secrets.Value{}, secrets.Value{}, false, old
			}
		}
		if version == "" {
			return "", zero, secrets.Value{}, secrets.Value{}, false, aferrors.Coded(
				aferrors.AFORC009, "version", pinned)
		}
		o.progress("branching the database from " + version + ", pinned by the caller")
		// Announced on this path too. A pinned golden used to reach branchFrom
		// without an event, so the one run most likely to be a compliance
		// rehearsal, where the version is pinned precisely so two environments
		// share it, was the run the control plane heard nothing about.
		o.announceGolden(s, goldens, version, "database copy "+version+" is pinned")
		o.noteEmptySource(prov)
		return withEmpty(prov.empty())(o.branchFrom(ctx, s, version,
			"pinned by the caller, "+prov.describe()))
	}

	// A cron expression on a laptop has nothing to fire it, so the next
	// command that would use a golden asks whether one was due since the last
	// refresh. That is what makes database.golden.schedule and max_age
	// settings rather than documentation: without this they parse, validate,
	// take defaults, print under `af explain`, and change nothing.
	//
	// A refresh here reads production, which is slow and which the person
	// running `af up` did not explicitly ask for, so the reason is printed
	// before it starts rather than after.
	if version != "" {
		why, dueErr := o.RefreshDue(ctx, s, goldens)
		if dueErr != nil {
			return "", zero, secrets.Value{}, secrets.Value{}, false, dueErr
		}
		if why != "" {
			o.progress("refreshing the golden first: " + why)
			res, refreshErr := o.refreshWithin(ctx, s)
			switch {
			case errors.Is(refreshErr, provider.ErrKeepDatabase):
				// The new copy may be production itself. Nobody may go on as if
				// that were a refresh that did not work today.
				return "", zero, secrets.Value{}, secrets.Value{}, false, refreshErr
			case refreshErr != nil:
				// Not fatal. An environment branched from yesterday's golden
				// is worth more than no environment at all, and the reason it
				// could not be refreshed is said rather than swallowed.
				s.oldGolden = o.opts.Redactor.String("the refresh did not finish, so this app copy " +
					"uses the database copy that is already there: " + refreshErr.Error())
				o.progress(s.oldGolden)
			case res.Version != "":
				version = res.Version
			}
		}
	}

	if version == "" {
		o.progress("no database copy yet, creating one")
		// Said here, where the golden is made, and not only in the report.
		// An empty golden and a masked copy of production produce the same
		// progress lines, the same events and the same green environment,
		// and the difference is every row.
		o.event(s, events.GoldenRefreshing, "no database copy yet, creating one",
			events.F("phase", "refreshing"), events.F("empty_source", prov.empty()))
		seed := ""
		if o.opts.Manifest.Database != nil {
			seed = o.opts.Manifest.Database.Seed
		}
		// The masking key and the rules, read before the refresh rather than
		// inside the callback, so a manifest with an unreadable masking.yaml
		// fails before a candidate database exists rather than halfway
		// through building one.
		key, keyErr := o.MaskingKey(ctx, s)
		if keyErr != nil {
			return "", zero, secrets.Value{}, secrets.Value{}, false, keyErr
		}
		rules, hash, rulesErr := o.rules()
		if rulesErr != nil {
			return "", zero, secrets.Value{}, secrets.Value{}, false, rulesErr
		}

		gv, refreshErr := o.makeGolden(ctx, s,
			o.seedGoldenSpec(s, seed, key, rules, hash, want))
		if refreshErr != nil {
			return "", zero, secrets.Value{}, secrets.Value{}, false, refreshErr
		}
		version = gv.ID
		if o.opts.SeedRoot != "" {
			o.filled = version
		}
		o.event(s, events.GoldenReady, "database copy "+version+" is ready", o.goldenFields(gv)...)
	} else {
		// Reported even though nothing was done, because the display cannot
		// tell a verified golden from an unverified one by its absence, and
		// calling a verified golden unverified on every ordinary run is worse
		// than one extra event.
		o.announceGolden(s, goldens, version, "database copy "+version+" is ready")
	}
	o.noteEmptySource(prov)
	return withEmpty(prov.empty())(o.branchFrom(ctx, s, version, prov.describe()))
}

// EmptySourceSentence is what af up prints and af ci reports when the golden
// was built from nothing. One sentence, the same in both places, so a reader
// who saw it in a terminal recognises it on a pull request.
const EmptySourceSentence = "This ran on an empty database. antifailure.yaml names no production database " +
	"and no seed command, so the migrations built the schema and it has no rows. " +
	"There are three ways to get rows. " +
	"(1) Set database.seed to a command that creates and fills the tables. " +
	"(2) Set database.source_url_env: PRODUCTION_DATABASE_URL and add that secret " +
	"to the repository. " +
	"(3) On your machine, use the masked copy that a teammate publishes: set " +
	"database.golden.storage and storage_url, name that variable without giving it a value, " +
	"and run af golden pull. A CI runner needs the same pull before the check."

// noteEmptySource prints the sentence once per run, before the branch is
// made, when the golden about to be branched holds no production data.
func (o *Orchestrator) noteEmptySource(p provenance) {
	if p.empty() {
		o.progress(EmptySourceSentence)
	}
}

// withEmpty threads the empty source answer through branchFrom's five results
// so the two branching paths cannot disagree about it.
func withEmpty(empty bool) func(string, provider.Branch, secrets.Value, secrets.Value, error) (string, provider.Branch, secrets.Value, secrets.Value, bool, error) {
	return func(v string, b provider.Branch, d, m secrets.Value, err error) (string, provider.Branch, secrets.Value, secrets.Value, bool, error) {
		return v, b, d, m, empty, err
	}
}

// branchFrom creates this environment's branch of a chosen golden.
//
// Split out of database so that a pinned version takes exactly the same path
// as a chosen one. Two copies of the journal, branch and connection string
// sequence would be two places to forget to record an intent, and a branch
// created before its journal entry is a branch teardown cannot find.
//
// origin says where the golden came from, in a clause a person can check. The
// line used to be "branching the database from gv_20260901033741_74234e98" and
// nothing else, which reads exactly the same when the choice is right as when
// it is wrong: the run that branched an unrelated project's production data
// printed that sentence and looked correct. A decision nobody can check is one
// refactor away from an incorrect one nobody notices.
func (o *Orchestrator) branchFrom(
	ctx context.Context, s *session, version, origin string,
) (string, provider.Branch, secrets.Value, secrets.Value, error) {
	var zero provider.Branch
	o.progress("branching the database from " + version + ", " + origin)
	o.event(s, events.DBBranching, "branching from "+version,
		events.F("phase", "branching"), events.F("version", version),
		events.F("origin", origin))

	// Recorded against the provider that is about to create it, not against
	// "docker". The provider name is the first half of the key the compensating
	// deleter is looked up by, so a record naming a provider that did not make
	// the branch is a record nothing can ever delete. It said "docker"
	// unconditionally, which was invisible while nothing replayed the journal
	// and would have been a leak per environment on Neon the moment something
	// did.
	var rec journal.Record
	begunHere := false // the record is this call's own, and not one an earlier run left open
	began := s.began
	before := func(c context.Context) error {
		earlier, e := o.mayHaveMadeBranch(c, s, o.envID)
		begunHere = e == nil && !earlier
		rec, e = s.journal.Intent(
			c, o.envID, s.dbProv.Name(), journal.KindDatabaseBranch, o.envID, nil)
		s.began = began || e == nil
		return e
	}
	branch, kept, err := o.guardedBranch(ctx, s, version, o.envID, true, before)
	if pin := o.opts.PinGolden; err == nil && pin != "" && branch.From != pin {
		// Never replaced here. Another machine may be using it. A record from an
		// earlier run stays, because af down removes this checkout's copy by it.
		if rec.ID != 0 && begunHere {
			journalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = s.journal.Compensated(journalCtx, rec.ID)
			cancel()
		}
		return "", zero, secrets.Value{}, secrets.Value{}, fmt.Errorf("the existing database is from %q, but this run requires %q. Run af down before retrying", branch.From, pin)
	}
	if err != nil {
		if branch.ProviderRef == "" && refusedBeforeMaking(err) {
			s.began = began
		}
		if rec.ID != 0 && branch.ProviderRef != "" {
			journalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			commitErr := s.journal.Commit(journalCtx, rec.ID, branch.ProviderRef)
			cancel()
			if commitErr != nil {
				return "", zero, secrets.Value{}, secrets.Value{}, fmt.Errorf("branch failed (%w) and its partial resource could not be journalled: %w", err, commitErr)
			}
		} else if rec.ID != 0 && begunHere && branch.ProviderRef == "" && refusedBeforeMaking(err) {
			// Refused: the intent was recorded but nothing was created, so no later
			// replay may try to delete the branch by name. Its error is ignored; the
			// refusal is what the caller sees.
			journalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = s.journal.Compensated(journalCtx, rec.ID)
			cancel()
		}
		return "", zero, secrets.Value{}, secrets.Value{}, err
	}
	// The provider's own reference for the branch, which for a hosted provider
	// is not derivable from the environment identifier. Without it a
	// compensating delete has nothing to address.
	// What was said of the views of the database before this one is not true of it. Not every
	// provider says that it found one, so only its own word that it made this one counts.
	if branch.New {
		if err := o.noteViewsLeft(ctx, s, o.envID, false); err != nil {
			return "", zero, secrets.Value{}, secrets.Value{}, err
		}
	}
	if !kept {
		if err := s.journal.Commit(context.WithoutCancel(ctx), rec.ID, branch.ProviderRef); err != nil {
			return "", zero, secrets.Value{}, secrets.Value{}, err
		}
	}
	if branch.From != "" && branch.From != version {
		o.progress("The database of this environment is still the copy of " + branch.From + ", so this run tests that one. For " +
			version + " run af down first.")
		version = branch.From
	}
	for _, g := range s.goldens {
		if g.ID == version && g.FromOlderAF {
			o.progress(fmt.Sprintf(oldCopyInUse, "The database", o.howToReplace(ctx, s.goldens)))
		}
	}
	direct, err := s.dbProv.ConnString(ctx, branch, provider.ConnDirect)
	if err != nil {
		return "", zero, secrets.Value{}, secrets.Value{}, err
	}
	// Every value that reaches a log goes through the redactor, and the
	// connection string is registered so that it is redacted wherever it
	// appears rather than wherever somebody remembered to.
	o.opts.Redactor.Register(direct.Reveal())

	o.event(s, events.DBBranched, "made from database copy "+version,
		events.F("phase", "branched"), events.F("version", version))

	pooled := direct
	if s.dbProv.Capabilities().PooledEndpoints {
		p, err := s.dbProv.ConnString(ctx, branch, provider.ConnPooled)
		if err != nil {
			// Declared and not delivered. Falling back would hand every
			// service a direct connection and hide the fact, so it is an
			// error: the provider said it had a pool.
			return "", zero, secrets.Value{}, secrets.Value{}, err
		}
		pooled = p
		o.opts.Redactor.Register(pooled.Reveal())
	}
	return version, branch, pooled, direct, nil
}

// buildParallelDefault is how many service builds run at once when the
// orchestrator does not say otherwise. Four overlaps the slow parts of
// separate images without starting every build of a large manifest at once
// and saturating the daemon.
const buildParallelDefault = 4

// say writes lines to the progress sink as one block. The lock is held for
// all of them, so the lines of a failed build's log stay together when other
// builds are printing at the same time.
func (o *Orchestrator) say(lines ...string) {
	o.progressMu.Lock()
	defer o.progressMu.Unlock()
	for _, line := range lines {
		o.progress(line)
	}
}

// notStartedWhy says why af up starts nothing for a service. Empty means that it
// starts one.
type notStartedWhy string

const (
	// scheduledRoute is a platform cron. It is a route of a web service and has no
	// process of its own. It used to be built and started as a second copy of that
	// service which nothing ever called, so the environment reported the scheduled
	// part of the pipeline ready while it was untested.
	scheduledRoute notStartedWhy = "a scheduled route"
	// providedStore is a service the environment provides as a datastore. That is
	// how the store used to be declared, before a datastore could be, and the two
	// mean the same thing: an image of ClickHouse with nothing in it, versus a
	// masked copy of production's events. Building it as well would spend a pull and
	// a container to start the empty one beside the full one, under the same name.
	providedStore notStartedWhy = "a datastore"
)

// notStarted is the one place that decides which services af up leaves out.
// provided holds the names of the datastores the environment provides.
func notStarted(svc schema.Service, provided []string) notStartedWhy {
	switch {
	case svc.IsHTTPCron():
		return scheduledRoute
	case slices.Contains(provided, svc.Name):
		return providedStore
	}
	return ""
}

// StartedServices lists the services af up starts a container for, so that nobody
// waits for one that is never made.
func StartedServices(m *schema.Manifest) []schema.Service {
	provided := goldenDatastoreNames(m)
	var out []schema.Service
	for _, svc := range m.Services {
		if notStarted(svc, provided) == "" {
			out = append(out, svc)
		}
	}
	return out
}

// buildServices builds an image for every service in the manifest.
//
// The skip decisions come first, one service at a time in manifest order, so
// the explanations print in the same order as they always did and before any
// build starts. The builds that remain run concurrently, at most buildParallel
// at a time. Each result is kept at its service's index, so the specs come back
// in manifest order however the builds finish.
//
// The first real build failure cancels the rest. Every goroutine is waited for
// before this returns, so no build outlives the call. The error returned is the
// one for the earliest service in the manifest that failed for real, not the
// context error the cancelled siblings return. The counts are the builds that
// completed.
func (o *Orchestrator) buildServices(
	ctx context.Context, s *session, provided []string, platform *provider.ServiceEnv,
) ([]provider.ServiceSpec, int, int, error) {
	o.noteStep("build")
	ig, err := readIgnore(o.buildRoot())
	if err != nil {
		return nil, 0, 0, err
	}

	var todo []schema.Service
	for _, svc := range o.opts.Manifest.Services {
		switch notStarted(svc, provided) {
		case scheduledRoute:
			o.progress(fmt.Sprintf("%s is a scheduled route, not a process, so nothing is started for it: "+
				"fire it with af cron run %s", svc.Name, svc.Name))
			continue
		case providedStore:
			o.progress(fmt.Sprintf(
				"the app copy provides %s as a datastore, holding a masked copy of "+
					"production, so the service declaring it is not started and %s still "+
					"resolves to the store", svc.Name, svc.Name))
			continue
		}
		todo = append(todo, svc)
	}
	if len(todo) == 0 {
		return nil, 0, 0, nil
	}

	parallel := o.buildParallel
	if parallel <= 0 {
		parallel = buildParallelDefault
	}
	if parallel > len(todo) {
		parallel = len(todo)
	}

	// The builds run under their own context, so a failure can stop the rest
	// without touching the caller's context.
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type outcome struct {
		image  string
		cached bool
		done   bool
	}
	results := make([]outcome, len(todo))
	failures := make([]error, len(todo))
	// The semaphore is what bounds the concurrency. Each goroutine waits for a
	// slot, so at most parallel builds are inside buildOne at once.
	slots := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for i, svc := range todo {
		wg.Add(1)
		go func(i int, svc schema.Service) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-runCtx.Done():
				return
			}
			defer func() { <-slots }()
			if runCtx.Err() != nil {
				return
			}
			image, wasCached, err := o.buildOne(runCtx, s, svc, ig, platform)
			if err != nil {
				// A build that stopped only because the shared context was
				// cancelled is a consequence of a failure already recorded, or of
				// the caller going away. Its own error is not a failure, so it is
				// not recorded and does not cancel anything again.
				if runCtx.Err() == nil || !isContextStop(err) {
					failures[i] = err
					if !svc.Optional {
						cancel()
					}
				}
				return
			}
			results[i] = outcome{image: image, cached: wasCached, done: true}
		}(i, svc)
	}
	wg.Wait()

	var specs []provider.ServiceSpec
	built, cached := 0, 0
	allDone := true
	for i, svc := range todo {
		if svc.Optional && failures[i] != nil {
			spec := serviceSpec(svc, "")
			spec.SkipReason = buildReason(failures[i])
			specs = append(specs, spec)
			failures[i] = nil
			continue
		}
		if !results[i].done {
			allDone = false
			continue
		}
		if results[i].cached {
			cached++
		} else {
			built++
		}
		spec := serviceSpec(svc, results[i].image)
		spec.Migrate = svc.Migrate
		spec.CreateIfEmpty = svc.CreateIfEmpty
		specs = append(specs, spec)
	}
	for _, err := range failures {
		if err != nil {
			return nil, built, cached, err
		}
	}
	// The caller went away with builds still to do, and nothing failed for
	// real, so the context error is the answer.
	if !allDone && ctx.Err() != nil {
		return nil, built, cached, ctx.Err()
	}
	return specs, built, cached, nil
}

// The build message already includes the failed step. The wrapped
// error repeats it, sometimes with the full build log.
func buildReason(err error) string {
	var coded *aferrors.Error
	if aferrors.As(err, &coded) {
		if reason := coded.Fields["reason"]; reason != "" {
			// Docker puts a long cache key before a missing file.
			if strings.Contains(reason, "failed to calculate checksum") && strings.HasSuffix(reason, ": not found") {
				if i := strings.LastIndex(reason, `: "`); i >= 0 {
					return "missing file " + strings.TrimSuffix(reason[i+2:], ": not found")
				}
			}
			return reason
		}
		return coded.Message()
	}
	return err.Error()
}

// isContextStop reports whether err is the error a build returns when its
// context is cancelled, as opposed to a failure of its own.
func isContextStop(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// serviceSpec is the manifest service, as the runtime receives it.
//
// One function rather than the field list written out at each call site, and
// that is the whole reason it exists. There were two of these, here and in
// buildPreviousRelease, and they had drifted: every field a manifest can
// declare has to be copied into BOTH or the one that was forgotten is silently
// discarded at exactly this boundary. Nothing in the compiler notices a field
// left out of a struct literal, and no manifest level check can see it either,
// because the field IS read, several lines earlier, by validation.
//
// health_timeout was such a field. It was validated, defaulted, printed by
// af explain and reported over MCP, and never once assigned into the spec, so
// both runtimes fell back to their own default and a service given ten minutes
// to start was killed after three. It is set here now.
//
// Migrate is deliberately NOT set here. buildPreviousRelease runs the previous
// commit's services against a database the current commit has already
// migrated, so running the old migration again is the one thing it must not
// do. Its caller sets it; this one does not.
func serviceSpec(svc schema.Service, image string) provider.ServiceSpec {
	spec := provider.ServiceSpec{
		Name:        svc.Name,
		Image:       image,
		Kind:        string(orDefault(string(svc.Kind), "worker")),
		Command:     svc.Command,
		Args:        svc.Args,
		Port:        svc.Port,
		PortGuessed: svc.PortGuessed,
		HealthPath:  svc.HealthPath,
		DependsOn:   svc.DependsOn,
		Optional:    svc.Optional,
		Env:         serviceEnv(svc),
		Replicas:    svc.Replicas,
	}
	for _, v := range svc.Env {
		if v.PublicURL {
			spec.PublicURLNames = append(spec.PublicURLNames, v.Name)
		}
	}
	// The size, resolved here so that neither runtime parses a manifest
	// string for itself. A quantity that will not parse is refused at
	// validation, so an unparseable one here is a manifest that never reached
	// this function; unlike the health timeout above, a value that somehow did
	// is dropped rather than defaulted, because there is no safe default for a
	// cap and running uncapped is what the manifest was written to stop.
	if r := svc.Resources; r != nil {
		if r.CPU != "" {
			if milli, err := schema.ParseMilliCPU(r.CPU); err == nil {
				spec.CPUMillis = milli
			}
		}
		if r.Memory != "" {
			if bytes, err := schema.ParseMemoryBytes(r.Memory); err == nil {
				spec.MemoryBytes = bytes
			}
		}
	}
	// A timeout that will not parse is refused at validation, so an
	// unparseable one here is a manifest that never reached this function.
	// Falling back to the runtime's default rather than failing the run is
	// still the right answer for it: the value is a bound on a wait, and no
	// bound at all beats no environment.
	if d, err := manifest.ParseDuration(svc.HealthTimeout); err == nil && d > 0 {
		spec.HealthTimeout = d
	}
	return spec
}

func orDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// applyResolved hands each service the values it declared: its own where it
// has one, and the environment's otherwise.
//
// Keyed by the service's name as well as the variable's. Keyed by the variable
// alone, which is what this was, Supabase's storage and supavisor both read
// DATABASE_URL from one flat map and both received whichever credential the
// resolver had kept, with nothing anywhere saying one of them was wrong.
func applyResolved(services []provider.ServiceSpec, resolved *secrets.Resolved) {
	for i := range services {
		resolveInto(services[i].Name, services[i].Env, resolved)
	}
}

// resolveInto replaces each variable one service declared with what the
// resolver found for that service.
//
// Shared by af up, the previous version's spec and the migration rehearsal,
// because the rehearsal building its environment on its own is how it came to
// run with every secret the service declared set to an empty string.
func resolveInto(service string, env map[string]secrets.Value, resolved *secrets.Resolved) {
	for name := range env {
		if value, ok := resolved.Lookup(service, name); ok {
			env[name] = value
		}
	}
}

func serviceEnv(svc schema.Service) map[string]secrets.Value {
	out := map[string]secrets.Value{}
	for _, e := range svc.Env {
		if !e.PublicURL {
			out[e.Name] = secrets.New(e.Value)
		}
	}
	return out
}

func readIgnore(root string) (*build.Ignore, error) {
	f, err := os.Open(filepath.Join(root, ".dockerignore"))
	if err != nil {
		if os.IsNotExist(err) {
			return build.ParseIgnore(nil)
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()
	ig, err := build.ParseIgnore(f)
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFBLD002,
			"service", "every service", "line", "see below", "detail", err.Error())
	}
	return ig, nil
}

// buildOne resolves how a service is built and builds it.
func (o *Orchestrator) buildOne(
	ctx context.Context, s *session, svc schema.Service, ig *build.Ignore,
	platform *provider.ServiceEnv,
) (string, bool, error) {
	return o.buildOneFrom(ctx, s, o.buildRoot(), svc, ig, platform)
}

// buildOneFrom builds a service out of a tree that is not necessarily this
// repository's working copy.
//
// The root is a parameter because the rolling deploy check builds the PREVIOUS
// commit's services out of an exported copy of that commit. Everything else
// about the build is identical, including the image reference, which is
// derived from the build context's digest and so distinguishes the two trees
// without anybody naming them differently.
//
// platform is the branch's own platform environment, or nil. Its public
// variables are part of the build of a service that reads them, so every
// caller that builds for a branch passes that branch's: a build made without
// it produces a different image, and for a service with a browser bundle a
// bundle that carries some other project's address.
func (o *Orchestrator) buildOneFrom(
	ctx context.Context, s *session, root string, svc schema.Service, ig *build.Ignore,
	platform *provider.ServiceEnv,
) (string, bool, error) {
	dir := strings.Trim(filepath.ToSlash(svc.Path), "/")
	o.event(s, events.BuildStarted, svc.Name+": build starting", events.F("service", svc.Name))

	// build.context, which until now was validated, printed by af explain, and
	// read by nothing: every service got the whole repository whatever the
	// manifest said. That is the worst of the three possible behaviours,
	// because a user who set it believed something was happening.
	//
	// The directory is relative to the repository root, as the schema says.
	// Everything else in the manifest stays relative to the root as well, so
	// the paths a person writes do not change meaning depending on a field
	// somewhere else in the file; they are translated into the context below.
	contextRoot := root
	if svc.Build != nil && svc.Build.Context != "" {
		contextRoot = filepath.Join(root, filepath.FromSlash(
			strings.TrimPrefix(filepath.ToSlash(svc.Build.Context), "./")))
	}

	if svc.Build != nil && svc.Build.Strategy == schema.BuildImage {
		if svc.Build.Image == "" {
			err := noWayToBuild(svc.Name, dir)
			o.eventErr(s, events.BuildFailed, err.Error(), events.F("service", svc.Name))
			return "", false, err
		}
		// Nothing to build. A prebuilt image is a promise the user made and
		// the runtime keeps.
		o.event(s, events.BuildFinished, svc.Name+": image was supplied, nothing to build",
			events.F("service", svc.Name), events.F("cached", true))
		return svc.Build.Image, true, nil
	}

	// Paths in the manifest are relative to the repository; paths in a build
	// are relative to its context. Where those differ, translate once here
	// rather than at each of the three places below that needs it.
	inContext := func(repoRelative string) (string, bool) {
		if contextRoot == root {
			return repoRelative, true
		}
		abs := filepath.Join(root, filepath.FromSlash(repoRelative))
		rel, relErr := filepath.Rel(contextRoot, abs)
		if relErr != nil {
			return "", false
		}
		rel = filepath.ToSlash(rel)
		// A path outside the context is not a path the daemon can be asked
		// for. Docker refuses the same thing, and the reason is the same: a
		// build that reads outside its context is not reproducible anywhere
		// else.
		if rel == ".." || strings.HasPrefix(rel, "../") {
			return "", false
		}
		return rel, true
	}

	// Whether this build will run a Dockerfile Antifailure writes, decided
	// before the context is walked, because the answer changes what the walk
	// leaves out. The same three questions the switch below asks of the
	// context, asked of the disk with the same ignore file, so the two cannot
	// disagree about a Dockerfile the ignore file excludes.
	program, inputs := detect.GoProgramDockerfile(contextRoot, svc, ig)
	if inputs != ig {
		o.say(svc.Name + ": the release needs a compiled program. Including source files excluded by * in .dockerignore.")
		ig = inputs
	}
	if program != "" || generatesDockerfile(contextRoot, svc, dir, ig, inContext) {
		withDefaults, igErr := ig.With(build.GeneratedBuildExcludes...)
		if igErr != nil {
			return "", false, igErr
		}
		ig = withDefaults
	}

	bctx, err := build.NewContext(build.ContextOptions{Root: contextRoot, Ignore: ig, Service: svc.Name})
	if err != nil {
		return "", false, err
	}
	if n := len(bctx.Worktrees); n > 0 {
		// Named, a few of them, because a build that silently sends less
		// than the tree is as confusing as one that sends more.
		shown := bctx.Worktrees
		if n > 3 {
			shown = append(append([]string{}, shown[:3]...), fmt.Sprintf("and %d more", n-3))
		}
		o.say(fmt.Sprintf("%s: left %s out of the build, checked out inside this repository: %s",
			svc.Name, plural(n, "git worktree", "git worktrees"), strings.Join(shown, ", ")))
	}

	// A context nobody meant to send. Said out loud, because the whole cost of
	// it is invisible: it is walked, hashed, held in memory and streamed to
	// the daemon on every build, and the only symptom is that a build which
	// takes forty seconds by hand takes half an hour here. The refusal at two
	// gigabytes does not catch this. Six hundred megabytes builds, slowly,
	// every time, and says nothing.
	//
	// A warning rather than a failure: a repository with a legitimate corpus
	// in it is somebody's real situation, and refusing their build over a
	// number would be worse than the number. It names the directory, because
	// the fix is one line in .dockerignore and that line needs a name.
	if bctx.Oversized() {
		o.say(fmt.Sprintf("%s: the build context is %s", svc.Name, bctx.Explain()))
		o.say(fmt.Sprintf(
			"%s: that is sent to the builder on every build. Exclude what the image does not read in .dockerignore, which currently excludes %d paths",
			svc.Name, bctx.Excluded))
		o.event(s, events.Progress, svc.Name+": the build context is "+bctx.Explain(),
			events.F("service", svc.Name),
			events.F("contextBytes", bctx.Bytes),
			events.F("contextFiles", len(bctx.Files)),
			events.F("contextLargest", bctx.Largest))
	}

	explained := false
	var generated *build.Buildpack
	req := build.Request{Service: svc.Name, Context: bctx, EnvID: o.envID}
	// Every build line reaches the event stream, and only reaches the terminal
	// when verbose was asked for. A dashboard has a pane for seventeen lines
	// per layer; a terminal running two other services does not, which is why
	// the quiet default stayed quiet and the HUD still gets the whole log.
	req.Progress = func(line string) {
		o.event(s, events.BuildLog, line, events.F("service", svc.Name))
		if o.opts.Verbose {
			o.say(svc.Name + ": " + line)
		}
	}
	req.Notice = func(line string) { o.say(svc.Name + ": " + line) }
	if svc.Build != nil {
		req.Target = svc.Build.Target
		req.Args = svc.Build.Args
	}

	switch {
	case program != "":
		req.Dockerfile, req.DockerfilePath = program, "Dockerfile"
		o.say(svc.Name + ": building the Go program the Dockerfile copies")
		explained = true
	case svc.Build != nil && svc.Build.Dockerfile != "":
		named := strings.TrimPrefix(filepath.ToSlash(svc.Build.Dockerfile), "./")
		translated, inside := inContext(named)
		if !inside {
			err := aferrors.Coded(aferrors.AFBLD012,
				"service", svc.Name, "dockerfile", named, "context", svc.Build.Context)
			o.eventErr(s, events.BuildFailed, err.Error(), events.F("service", svc.Name))
			return "", false, err
		}
		req.DockerfilePath = translated
		if !bctx.Has(req.DockerfilePath) {
			req.Dockerfile = ignoredDockerfile(contextRoot, req.DockerfilePath, ig)
			if req.Dockerfile == "" {
				err := aferrors.Coded(aferrors.AFBLD011,
					"service", svc.Name, "dockerfile", req.DockerfilePath)
				o.eventErr(s, events.BuildFailed, err.Error(), events.F("service", svc.Name))
				return "", false, err
			}
		}
	case bctx.Has(serviceDir(inContext, dir, "Dockerfile")):
		req.DockerfilePath = serviceDir(inContext, dir, "Dockerfile")
	case dir == "" && bctx.Has("Dockerfile"):
		req.DockerfilePath = "Dockerfile"
	default:
		detectIn, inside := inContext(dir)
		if !inside {
			detectIn = dir
		}
		bp, ok := build.DetectBuildpack(bctx, detectIn, svc.Command, svc.Port)
		if !ok {
			err := noWayToBuild(svc.Name, dir)
			o.eventErr(s, events.BuildFailed, err.Error(), events.F("service", svc.Name))
			return "", false, err
		}
		o.say(fmt.Sprintf("%s: no Dockerfile, so %s", svc.Name, lowerFirst(bp.Why)))
		req.Dockerfile = bp.Dockerfile
		generated = bp
		explained = true
	}

	// After the Dockerfile is settled and before the image is named, because
	// the build arguments are part of the name.
	buildDir, inside := inContext(dir)
	if !inside {
		buildDir = dir
	}
	// A generated build looks for the names on disk, because its context no
	// longer holds the dotenv files that name them. See buildEnvFiles.
	files := buildEnvFiles(generated, bctx, contextRoot)
	if missing := platformBuild(&req, platform, svc, files, buildDir, generated); len(missing) > 0 {
		o.say(fmt.Sprintf(
			"%s: its Dockerfile declares no ARG for %s, so the image is built without this "+
				"app copy's own value and a browser bundle built there keeps whatever the "+
				"build finds. Add an ARG and an ENV line for each before the build step",
			svc.Name, strings.Join(missing, ", ")))
	}

	if !explained {
		o.say(svc.Name + ": building")
	}
	// Which builder, said out loud, once per service.
	//
	// The legacy builder costs roughly twenty five seconds a step on a modern
	// daemon, so a thirty four step Dockerfile spends a quarter of an hour
	// before it does any work. Falling back to it silently would be a
	// regression that looks exactly like a slow machine, and Docker is
	// removing it, so the day it disappears the message is already there.
	if s.builder != nil && s.builder.OldBuilderNotice() != "" {
		o.say(svc.Name + ": " + s.builder.OldBuilderNotice())
		o.event(s, events.Warning, svc.Name+": building with the legacy builder",
			events.F("service", svc.Name), events.F("builder", "legacy"))
	}
	res, err := o.runBuild(ctx, s, req)
	if err != nil {
		// The build output is the only thing that explains a failed build, so
		// it is printed here whether or not verbose was asked for. Withholding
		// it would leave somebody with a code and no reason.
		if !o.opts.Verbose && !svc.Optional {
			o.say(res.Log...)
		}
		o.eventErr(s, events.BuildFailed, err.Error(), events.F("service", svc.Name))
		return "", false, err
	}
	if res.Cached {
		o.say(svc.Name + ": image is unchanged, nothing to build")
	} else {
		o.say(fmt.Sprintf("%s: built in %s", svc.Name, res.Duration.Round(time.Second)))
	}
	o.event(s, events.BuildFinished, svc.Name+": built in "+res.Duration.Round(time.Second).String(),
		events.F("service", svc.Name), events.F("cached", res.Cached),
		events.F("seconds", res.Duration.Seconds()))

	return res.ImageRef, res.Cached, nil
}

// runBuild hands one request to the builder.
//
// The indirection is for the one thing about a build that cannot be checked
// any other way without a daemon: what the request holds by the time it is
// sent. The build arguments and the generated Dockerfile are assembled over a
// hundred lines by three functions, and a value dropped anywhere along them
// produces an image that builds, runs and carries the wrong project's address.
func (o *Orchestrator) runBuild(ctx context.Context, s *session, req build.Request) (build.Result, error) {
	if o.buildWith != nil {
		return o.buildWith(ctx, req)
	}
	return s.builder.Build(ctx, req)
}

// lowerFirst makes a sentence read as a clause after "so".
func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	// Only when the first word is not a name. "package.json" stays as it is,
	// and so does "Gemfile", because lowercasing a filename makes it a
	// different filename.
	first := strings.Fields(s)[0]
	if strings.ContainsAny(first, ".") || strings.ToUpper(first[:1]) != first[:1] {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func joinPath(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// Teardown is what Down removed and what it could not.
type Teardown struct {
	EnvID   string
	Removed int
	Pending []provider.PendingResource
	// held is this environment's own database, when it can still hold real sessions.
	held *HeldDatabaseError
	// unsure says that nobody could tell whose environment it is.
	unsure bool
}

// removalCommand is the one command that goes on without a store it refused.
const removalCommand = "af down"

// sayWhatTheStoreWasNotAskedFor reports a removal that ran without the cleanup
// log. What is on the local Docker is found by its label, so with a local
// database nothing is left and af down exits 0. A database at a hosted provider
// may only be named in the log, and only the log says who made a branch at a
// registered datastore provider. With one of those nobody can say that all is gone, and af down exits
// 10.
func (o *Orchestrator) sayWhatTheStoreWasNotAskedFor(s *session, td *Teardown) {
	if s.refused == nil {
		return
	}
	o.progress(s.refused.Error())
	var coded *aferrors.Error
	if errors.As(s.refused, &coded) {
		o.progress(coded.NextStep())
	}
	if s.dbProv != nil && s.dbProv.Name() != "docker" {
		td.Pending = append(td.Pending, provider.PendingResource{Kind: "database", ID: td.EnvID,
			Reason: "the cleanup log was not used, so look at your database provider for a branch of this environment"})
	}
	// A registered provider's branch does not say who made it, so without the log
	// it stays.
	for _, ds := range datastoreDeclarations(o.opts.Manifest) {
		if _, registered := o.extensions().DatastoreProviderNamed(ds.Provider); registered && isGoldenStore(ds) {
			td.Pending = append(td.Pending, provider.PendingResource{Kind: "datastore/" + ds.Name, ID: td.EnvID,
				Reason: "the cleanup log was not used, so look in this datastore for a branch of this environment"})
		}
	}
}

// Down removes the environment and everything it created.
//
// It never stops at the first failure. A provider that is unreachable must not
// strand the other resources, so each is attempted and what could not be
// removed is returned, which is what makes the difference between exit 0 and
// exit 10 meaningful.
//
// It goes on with what this checkout has of the branch under another name. See
// downEarlier.
func (o *Orchestrator) Down(ctx context.Context) (*Teardown, error) {
	o.settleName(ctx)
	td, err := o.down(ctx)
	if err == nil {
		o.downEarlier(ctx, td)
	}
	return td, err
}

func (o *Orchestrator) down(ctx context.Context) (*Teardown, error) {
	s, err := o.openLocking(ctx, removalCommand, o.envID)
	if err != nil {
		return nil, err
	}
	defer s.close()
	ctx = s.tel.StartCommand(ctx, "af down")
	if o.opts.TakeOver {
		ctx = dockerutil.TakeOver(ctx)
	}
	// Before the events, which would tell the control plane that the other
	// checkout's environment is gone, with its egress log as this one's. Without
	// an answer no event goes out either. See emit.
	var refusal error
	if refusal, s.unsure = o.whose(ctx, s, o.envID); refusal != nil {
		td := leftAlone(o.envID, refusal)
		o.sayWhatTheStoreWasNotAskedFor(s, td)
		return td, nil
	}
	if s.unsure == nil {
		s.unsure = o.unnamed()
	}

	o.event(s, events.EnvDestroying, "removing "+o.envID)

	// Before the teardown, because the sidecar holds the egress log and the
	// teardown removes the sidecar. This is the one place the decisions are
	// reported: the bus stamps a random identifier on every event, so the
	// control plane cannot tell a resend from a second report, and the
	// console's network page counts rows. Sending them from two places would
	// double every number on it.
	//
	// Not without an answer about the owner, because it may be another checkout's
	// log. Nothing is lost: teardown leaves the sidecar then, and the next af down
	// that gets an answer reports it.
	if s.unsure == nil {
		o.ReportDecisions(ctx, s)
	}

	td := o.teardown(ctx, s, o.envID, o.finishCommand())
	td.unsure = s.unsure != nil
	o.sayWhatTheStoreWasNotAskedFor(s, td)

	// Ordering, and it is load bearing rather than stylistic: the replay inside
	// teardown can append to td.Pending, and the event below reports
	// len(td.Pending). Emitting first would publish a count taken before the
	// last thing that can change it.
	// Emitted before observe and before the return, so it is still inside the
	// session and the bus is still open. A teardown that left resources behind
	// still says destroyed, with the count, because the environment is gone as
	// far as anybody looking at it is concerned and the pending list is what
	// says otherwise.
	o.event(s, events.EnvDestroyed, "removed "+o.envID,
		append(o.identity(),
			events.F("removed", td.Removed), events.F("pending", len(td.Pending)))...)

	if s.unsure == nil {
		o.observe(ctx, extension.LifecycleEvent{
			Repository: o.opts.Manifest.Name,
			EnvID:      o.envID,
			Kind:       "environment.torn_down",
		})
	}
	// After the teardown rather than before it, and its failures are swallowed
	// by o.audit rather than returned. Both halves of that are the contract the
	// AuditSink interface states: a sink observes and cannot alter, and a
	// forwarding outage that stopped an environment being destroyed would turn
	// a logging problem into a resource leak. The pending count travels with
	// the entry because a teardown that left resources behind is the thing
	// somebody reading this log later will want to have been told.
	detail := o.auditDetail()
	detail["removed"] = td.Removed
	detail["pending"] = len(td.Pending)
	// Another action when nobody could say whose environment it is, because a
	// receiver counts and searches by the action and not by the outcome.
	action := "environment.torn_down"
	detail["outcome"] = "removed"
	switch {
	case s.unsure != nil:
		action = "environment.teardown_unconfirmed"
		detail["outcome"] = "not confirmed"
		detail["code"] = string(codeOf(s.unsure))
	case len(td.Pending) > 0:
		detail["outcome"] = "incomplete"
	}
	o.audit(ctx, extension.AuditEntry{
		Action:     action,
		TargetType: "environment",
		TargetID:   o.envID,
		Detail:     detail,
	})
	return td, nil
}

// finishCommand is what to run again when a removal was not finished.
func (o *Orchestrator) finishCommand() string {
	if branch := o.Branch(); branch != "" {
		return removalCommand + " --branch " + shellQuote(branch)
	}
	return removalCommand
}

// runtimePendingReason builds the pending reason sentence for a dead runtime.
// It returns a single plain sentence with the exact command to finish teardown.
func runtimePendingReason(err error, runtimeName, finish string) string {
	msg := err.Error()
	// Truncate at first newline to drop any NextStep line from coded errors.
	if idx := strings.Index(msg, "\n"); idx >= 0 {
		msg = msg[:idx]
	}
	if runtimeName == "local" {
		return "the container runtime did not answer (" + msg + "), so this environment's containers, networks and volumes were not removed and are still recorded. Start Docker, then run: " + finish
	}
	return "the " + runtimeName + " runtime did not answer (" + msg + "), so this environment's containers, networks and volumes were not removed and are still recorded. Make it reachable again, then run: " + finish
}

// teardown removes one environment and everything recorded against it.
//
// Separate from Down and taking the environment id rather than reading
// o.envID, because the reaper tears down an environment this orchestrator did
// not create and cannot name: an environment id is a project and a branch run
// through a hash, and there is no way back from the id to the branch. Down
// passes its own id and gets what it always got.
//
// The order is the whole contract. The database branch and the datastores
// are provider side, paid and remote, and they must not queue behind a daemon
// that is not answering. So provider side goes first. The runtime sweep
// is bounded by a probe, so a daemon that accepts and never answers turns an
// unbounded wait into a bounded one. The journal replay runs last and
// compensates what the sweep missed. When the runtime is down, the replay
// skips the Docker client path entirely and drops the runtime's own container,
// network and volume records from the pending list because the single runtime
// sentence covers them.
func (o *Orchestrator) teardown(ctx context.Context, s *session, envID string, finish string) *Teardown {
	td := &Teardown{EnvID: envID}

	// a. Provider side first: database branch (paid, remote, billed by the hour).
	if err := o.destroyDatabase(ctx, s, envID); errors.Is(err, errNoBranchMadeHere) {
		o.progress("no database was made here for this app copy, so none was removed")
	} else if err != nil {
		o.keptDatabase(ctx, s, envID, td, err)
	} else {
		td.Removed++
		o.progress("removed the database branch")
	}

	// b. Datastores, each bounded by storeDestroyWait so a local Docker-backed
	// store cannot hold the rest forever.
	o.datastoreTeardown(ctx, s, envID, td, finish)

	// c. Runtime sweep: bounded probe then label sweep.
	//
	// Not when it could not say whose environment this is. It may answer again by
	// now, and would take the egress log away before anybody reported it.
	var rt provider.Teardown
	err := s.unsure
	if err == nil {
		rt, err = s.runtime.Down(ctx, envID)
	}
	td.Removed += rt.Removed
	td.Pending = append(td.Pending, rt.Pending...)
	dockerDown := err != nil
	if dockerDown {
		// Build the single clear sentence with the exact command to finish.
		runtimeName := s.runtime.Name()
		td.Pending = append(td.Pending, provider.PendingResource{
			Kind: "runtime", ID: envID, Reason: runtimePendingReason(err, runtimeName, finish),
		})
	}
	o.progress(fmt.Sprintf("removed %d runtime resources", rt.Removed))

	// d. Rolling deploy check's environments. Their database destroy always runs;
	// their runtime Down only when the main runtime was reachable.
	o.rollingDown(ctx, s, envID, td, !dockerDown)

	// e. Journal replay. When dockerDown is true, skip the Docker client path
	// entirely and drop the runtime's own container/network/volume Skipped
	// records from the pending list because the single runtime sentence covers them.
	o.reconcile(ctx, s, envID, td, dockerDown, finish)

	// The words are those of providers and drivers, which can hold an address with its
	// password.
	if len(td.Pending) > 0 && o.opts.Redactor != nil {
		o.learnSecrets(context.WithoutCancel(ctx), nil)
		for i := range td.Pending {
			td.Pending[i].Reason = o.hide(td.Pending[i].Reason)
		}
	}
	return td
}

// keptDatabase says why a database was not removed. One on an own server that this
// checkout cannot prove it made stays for good, so its record is closed: the replay would
// only be refused again, and name it twice.
func (o *Orchestrator) keptDatabase(ctx context.Context, s *session, envID string, td *Teardown, err error) {
	kept := provider.PendingResource{Kind: "database", ID: envID, Reason: err.Error(), Unproven: unproven(err)}
	if _, ok := s.dbProv.(branchOwner); ok && asRefusal(err) != nil {
		o.closeBranchRecords(ctx, s, envID)
		kept.Reason = reasonOf(err)
	}
	var held *HeldDatabaseError
	if errors.As(err, &held) {
		// What may be somebody else's does not count against the change. This does.
		kept.Reason, kept.Sessions, kept.Unproven = held.Error(), true, false
		if envID == td.EnvID {
			td.held = held
		}
	}
	td.Pending = append(td.Pending, kept)
}

// observe reports a lifecycle event to whatever is registered.
//
// Failures are reported through progress and never returned. A metering
// pipeline that is down must not prevent a teardown, or a billing outage
// becomes a resource leak, which is a strictly worse problem than a missing
// meter reading.
func (o *Orchestrator) observe(ctx context.Context, event extension.LifecycleEvent) {
	registry := o.extensions()
	if registry.Empty() {
		return
	}
	for _, problem := range registry.Observe(ctx, event) {
		o.progress(fmt.Sprintf("lifecycle hook: %v", problem))
	}
}

// A removed container cannot tell status why it failed. Read the last
// start for this branch, but never let it override a live service.
func (o *Orchestrator) restoreSkipped(ctx context.Context, env *provider.Env) error {
	if o.opts.Manifest == nil || !slices.ContainsFunc(o.opts.Manifest.Services, func(s schema.Service) bool { return s.Optional }) {
		return nil
	}
	db, err := state.Open(ctx, filepath.Join(o.opts.Root, StateDir))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	data, err := db.Meta(ctx, "not-started/"+o.envID)
	if err != nil || data == "" {
		return err
	}
	var missed map[string]string
	if err := json.Unmarshal([]byte(data), &missed); err != nil {
		return err
	}
	for _, s := range env.Services {
		delete(missed, s.Name)
	}
	for _, s := range o.opts.Manifest.Services {
		if reason, ok := missed[s.Name]; ok && s.Optional {
			env.Services = append(env.Services, provider.RunningService{Name: s.Name, Kind: string(s.Kind), State: provider.NotStarted, Detail: reason})
		}
	}
	return nil
}

// Status reports what is currently running.
func (o *Orchestrator) Status(ctx context.Context) (*Result, error) {
	o.settleName(ctx)
	if err := o.unnamed(); err != nil {
		return nil, err
	}
	rt, err := o.newRuntime(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rt.Close() }()

	// Deliberately no lock. Asking what is running must not block behind an af
	// up that is halfway through, because that is exactly the moment somebody
	// wants to know.
	env, err := rt.Status(ctx, o.envID)
	if err != nil {
		return nil, err
	}
	// Status sorts by name, which is a reasonable default for a runtime that
	// has no manifest and the wrong one for a caller that does: the manifest is
	// where the author says which service the product is.
	if env.ProxyReady || len(env.Services) > 0 {
		if err := o.restoreSkipped(ctx, &env); err != nil {
			return nil, err
		}
	}
	o.orderByManifest(env.Services)
	res := &Result{
		EnvID: o.envID, URL: o.openedURL(env), Services: env.Services,
		Proxied: env.ProxyReady,
	}
	// Best effort, and never a reason to fail the answer above: a journal
	// that cannot be read leaves the count at zero, which is what every
	// release before this one reported.
	if records, jErr := o.journaled(ctx); jErr == nil {
		res.Standing = len(records)
	}
	return res, nil
}

// openedURL is the address of the service a run opens, the same one whose pages
// coverage lists.
func (o *Orchestrator) openedURL(env provider.Env) string {
	_, url := openedService(o.opts.Manifest, env.Services)
	return url
}

// orderByManifest puts running services into the order they were declared in.
//
// Every reader of this list wants that order, the status table and the pull
// request comment among them. The address to open does not depend on it. Neither the
// dependency sort that starts them nor an alphabetical one says anything about
// which service somebody came to look at.
func (o *Orchestrator) orderByManifest(running []provider.RunningService) {
	position := make(map[string]int, len(o.opts.Manifest.Services))
	for i, s := range o.opts.Manifest.Services {
		position[s.Name] = i
	}
	sort.SliceStable(running, func(i, j int) bool {
		pi, oki := position[running[i].Name]
		pj, okj := position[running[j].Name]
		switch {
		case oki && okj:
			return pi < pj
		case oki:
			return true
		case okj:
			return false
		}
		// A service the manifest no longer declares, which happens when a
		// branch is checked out over a running environment. Left where it was
		// found rather than given an invented position.
		return false
	})
}

// Decisions returns what the environment's egress proxy has decided.
func (o *Orchestrator) Decisions(ctx context.Context, limit int) ([]local.Decision, error) {
	return evenLate(ctx, func(ctx context.Context) ([]local.Decision, error) {
		rt, err := o.sidecarRuntime(ctx)
		if err != nil {
			return nil, err
		}
		defer rt.close()
		// No lock, for the same reason Status takes none: the moment somebody most
		// wants to know what the environment reached is while it is doing it.
		return rt.Decisions(ctx, o.envID, limit)
	})
}

// lateRead is how long evidence may take to read once a run's own time is up.
const lateRead = 30 * time.Second

// evenLate reads evidence, and reads it once more when the run's time limit was
// what stopped the reading. A run that is out of time still has to say what
// happened in it, and its environment is up until that is written. A run that
// somebody stopped is not read again.
func evenLate[T any](ctx context.Context, read func(context.Context) (T, error)) (T, error) {
	got, err := read(ctx)
	if err == nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return got, err
	}
	late, cancel := context.WithTimeout(context.WithoutCancel(ctx), lateRead)
	defer cancel()
	return read(late)
}

// Messages returns what the environment captured instead of sending. Only a check, which
// asks for all of them with a negative limit, reads once more when the run's time is up.
// Somebody who waits for a mail has a time limit of their own.
func (o *Orchestrator) Messages(ctx context.Context, limit int) ([]local.Message, error) {
	read := func(ctx context.Context) ([]local.Message, error) {
		rt, err := o.sidecarRuntime(ctx)
		if err != nil {
			return nil, err
		}
		defer rt.close()
		return rt.Messages(ctx, o.envID, limit)
	}
	if limit < 0 {
		return evenLate(ctx, read)
	}
	return read(ctx)
}

// Recordings returns the responses the egress sidecar kept for rules that ask
// for it, sanitized in the sidecar before they were written to the log.
func (o *Orchestrator) Recordings(ctx context.Context) ([]local.Recording, error) {
	rt, err := o.sidecarRuntime(ctx)
	if err != nil {
		return nil, err
	}
	defer rt.close()
	return rt.Recordings(ctx, o.envID)
}

// WaitForMessage blocks until a matching message arrives.
// It keeps its signature and calls WaitForMessageSince with since=nil, mint=true.
func (o *Orchestrator) WaitForMessage(
	ctx context.Context, to, subject string, timeout time.Duration,
) (local.Message, error) {
	return o.WaitForMessageSince(ctx, to, subject, nil, true, timeout)
}

// DeliverWebhook sends a signed event into the environment.
func (o *Orchestrator) DeliverWebhook(
	ctx context.Context, service, path string, body []byte, headers map[string]string,
) (local.Delivery, error) {
	rt, err := o.sidecarRuntime(ctx)
	if err != nil {
		return local.Delivery{}, err
	}
	defer rt.close()
	return rt.Deliver(ctx, o.envID, service, path, body, headers)
}

// Logs returns recent output from the environment's services.
//
// A name is checked against the manifest before the runtime is asked. The
// runtime filters by a label and answers an unknown name with zero lines and no
// error, which is the same answer as a service that has written nothing, so
// `af logs database` in a project whose database is its database block, with
// the environment up and serving, printed "Nothing has been written yet" and
// told the reader to bring up an environment that was already up.
func (o *Orchestrator) Logs(ctx context.Context, service string, tail int) ([]provider.LogLine, error) {
	if err := o.unreadableService(service); err != nil {
		return nil, err
	}
	rt, err := o.newRuntime(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rt.Close() }()

	reader, ok := rt.(provider.LogReader)
	if !ok {
		return nil, aferrors.Coded(aferrors.AFRUN044, "detail", fmt.Sprintf(
			"the %s runtime cannot read logs", rt.Name()))
	}
	return reader.Logs(ctx, o.envID, service, tail)
}

// databaseNames are what somebody types when they mean the manifest's
// database block. None of them is a service unless the manifest declares one
// by that name, and a declared service always wins.
var databaseNames = map[string]bool{
	"database": true, "db": true, "postgres": true, "postgresql": true, "primary": true,
}

// unreadableService refuses a name Logs has nothing to read for.
//
// Empty reads every service, and the egress sidecar is allowed by its alias
// because the local runtime returns its log when, and only when, it is asked
// for by name. Anything else has to be a service the manifest declares. The
// database and the datastores are refused with their own sentence, because
// they are declared, just not as services, and "no such service" would send
// somebody looking for a typo that is not there.
func (o *Orchestrator) unreadableService(service string) error {
	if service == "" || service == local.ProxyAlias {
		return nil
	}
	m := o.opts.Manifest
	if m == nil {
		return nil
	}
	declared := make([]string, 0, len(m.Services))
	for _, s := range m.Services {
		if s.Name == service {
			return nil
		}
		declared = append(declared, s.Name)
	}
	names := listNames(declared)
	for _, d := range m.Datastores {
		if d.Name == service {
			return aferrors.Coded(aferrors.AFRUN051, "service", service,
				"what", fmt.Sprintf("a %s datastore the manifest declares", d.Engine),
				"declared", names)
		}
	}
	if m.HasPostgres() && databaseNames[strings.ToLower(service)] {
		return aferrors.Coded(aferrors.AFRUN051, "service", service,
			"what", "the manifest's database block", "declared", names)
	}
	return aferrors.Coded(aferrors.AFRUN050, "service", service, "declared", names)
}

// sidecarObserver is a runtime whose egress sidecar can be questioned.
//
// Optional rather than part of provider.Runtime, because these four are the
// engine asking the sidecar what it saw and what it captured, and how you
// reach a sidecar is the thing that differs most between a container on this
// machine and a pod in a cluster. A runtime that cannot answer says so by not
// implementing it, and the command that wanted an answer names the runtime
// that could not give one. That is the whole point of the interface: the
// alternative, which is what this code did before, was to build a local
// runtime regardless and quietly report on the wrong machine's containers.
type sidecarObserver interface {
	Decisions(ctx context.Context, envID string, limit int) ([]local.Decision, error)
	OwnDecisions(ctx context.Context, envID string, limit int) ([]local.Decision, error)
	Messages(ctx context.Context, envID string, limit int) ([]local.Message, error)
	Recordings(ctx context.Context, envID string) ([]local.Recording, error)
	WaitForMessage(ctx context.Context, envID string, match func(local.Message) bool,
		timeout time.Duration) (local.Message, error)
	Deliver(ctx context.Context, envID, service, path string, body []byte,
		headers map[string]string) (local.Delivery, error)
}

// observingRuntime is a sidecarObserver with the runtime it came from, so the
// caller can close it.
type observingRuntime struct {
	sidecarObserver
	close func()
}

// sidecarRuntime builds the selected runtime and requires that it can answer
// questions about its sidecar.
func (o *Orchestrator) sidecarRuntime(ctx context.Context) (observingRuntime, error) {
	rt, err := o.newRuntime(ctx)
	if err != nil {
		return observingRuntime{}, err
	}
	observer, ok := rt.(sidecarObserver)
	if !ok {
		_ = rt.Close()
		return observingRuntime{}, aferrors.Coded(aferrors.AFRUN044, "detail", fmt.Sprintf(
			"the %s runtime cannot report what its egress sidecar decided or captured, "+
				"so af net log, af inbox and af webhook trigger have nothing to read",
			rt.Name()))
	}
	return observingRuntime{sidecarObserver: observer, close: func() { _ = rt.Close() }}, nil
}

// serviceDir resolves a file inside a service's directory, as the build
// context sees it.
// generatesDockerfile reports whether a service's build will use a Dockerfile
// Antifailure generates rather than one in the repository.
func generatesDockerfile(
	contextRoot string, svc schema.Service, dir string, ig *build.Ignore,
	inContext func(string) (string, bool),
) bool {
	if svc.Build != nil && svc.Build.Dockerfile != "" {
		return false
	}
	present := func(rel string) bool {
		if drop, _ := ig.Excluded(rel, false); drop {
			return false
		}
		info, err := os.Stat(filepath.Join(contextRoot, filepath.FromSlash(rel)))
		return err == nil && info.Mode().IsRegular()
	}
	if present(serviceDir(inContext, dir, "Dockerfile")) {
		return false
	}
	return dir != "" || !present("Dockerfile")
}

// noWayToBuild is AF-BLD-010 with the folder a Dockerfile would go in.
func noWayToBuild(service, dir string) error {
	if dir == "" || dir == "." {
		dir = "the repository root"
	}
	return aferrors.Coded(aferrors.AFBLD010, "service", service, "path", dir)
}

func serviceDir(inContext func(string) (string, bool), dir, name string) string {
	rel, ok := inContext(joinPath(dir, name))
	if !ok {
		return joinPath(dir, name)
	}
	return rel
}

// seedGoldenSpec is the golden a project with no production database gets.
//
// Extracted so that the two hooks can be reached by a test. They are the whole
// masking guarantee on this path and they were both wrong: Mask ran the seed
// command instead of the masker, and Verify returned the literal {"rows":0}
// without opening a connection, while four lines above them a comment said
// masking and verification still run either way. The docker provider then
// reports Verified as `spec.Verify != nil`, which is true, so a database
// nothing had read was published as verified.
//
// The README says a scanner reads back every column of every table and signs
// an attestation, that an unverified golden cannot be branched, and that this
// is enforced in code rather than in a checklist. On this path it was a
// checklist. A customer whose seed.sql is a trimmed production export got no
// scan and a green light, and af fidelity later read the {"rows":0} back,
// found no public key in it, and told them their attestation had been changed
// after it was signed: an accusation about a document the product wrote.
//
// An ordinary seed is not refused by this. verify/detect.go treats
// example.com, example.org, example.net and the reserved test domains as
// synthetic, so a seed full of fake addresses passes and a seed carrying real
// ones does not, which is the whole claim.
func (o *Orchestrator) seedGoldenSpec(
	s *session, seed string, key *masking.Key, rules *masking.RuleSet, hash string,
	provDigest string,
) provider.GoldenSpec {
	// The provider's platform tables as they were before the candidate was
	// written to, for maskDatabase to compare, as on the refresh path.
	var baseline map[string]string
	return provider.GoldenSpec{
		Baseline:  func(fp map[string]string) { baseline = fp },
		Version:   databaseVersion(o.opts.Manifest),
		RulesHash: seedRulesHash(seed),
		// Recorded here as well as on the refresh path, and it is what
		// makes this golden reusable at all. Before provenance existed
		// this branch stamped seedRulesHash(seed), which for a project
		// with no seed is the literal string "empty", while selection
		// asked for the digest of an empty rule set. Those two never
		// matched, so a project with no production database built a fresh
		// golden on every single `af up` and branched it once. The fix for
		// the leak is also the fix for that: one identity, written by
		// every path that publishes and read by the path that selects.
		Provenance: provDigest,
		// No source database is configured, so the golden is built from
		// nothing. Where the manifest names a seed command, that command
		// is what puts data in it; otherwise the schema arrives with the
		// migrations and the golden is empty.
		//
		// Then the same mask and the same scan the refresh path runs, on
		// the same candidate, because this comment used to say masking and
		// verification still run either way and four lines below it the
		// Mask hook ran the seed command and the Verify hook returned the
		// literal {"rows":0} without opening a connection. The provider
		// then reports Verified: spec.Verify != nil, which is true, so a
		// database nothing had read was published as verified.
		//
		// The README says a scanner reads back every column of every table
		// and signs an attestation, that an unverified golden cannot be
		// branched, and that this is enforced in code rather than in a
		// checklist. On this path it was a checklist. A customer whose
		// seed.sql is a trimmed production export got no scan and a green
		// light, and af fidelity later read the {"rows":0} back, found no
		// public key in it, and told them their attestation had been
		// changed after it was signed: an accusation about a document the
		// product itself wrote.
		//
		// An ordinary seed is not refused by this. verify/detect.go treats
		// example.com, example.org, example.net and the reserved test
		// domains as synthetic, so a seed full of fake addresses passes
		// and a seed carrying real ones does not, which is the whole
		// claim.
		Mask: func(ctx context.Context, candidate secrets.Value) error {
			if seedErr := o.runSeed(ctx, s, seed, candidate); seedErr != nil {
				return seedErr
			}
			// Declared rules applied to seeded data. A manifest that names
			// a rule and a seed together meant the rule silently did
			// nothing; there is no reason a seed should be the one input
			// masking is not allowed to touch.
			_, _, maskErr := o.maskDatabase(ctx, s, candidate, key, rules, hash, baseline)
			return maskErr
		},
		// The provenance is signed into the attestation, not just stamped on
		// the golden. main made it an argument to verifyDatabase for the two
		// paths that already had one, and a seeded golden whose attestation
		// named no provenance would be the one publish that could not be
		// traced back to the work it was made for.
		Verify: func(ctx context.Context, candidate secrets.Value) (string, error) {
			report, att, verifyErr := o.verifyDatabase(ctx, s, candidate, hash, provDigest)
			if verifyErr != nil {
				return "", verifyErr
			}
			// The same guard the refresh path carries, and it belongs on both
			// for the reason every duplicated check in this repository
			// belongs on both: a project reaches one path or the other by
			// whether it has a golden yet, which is not a property anybody
			// chooses. A seed that runs and writes nothing produces an empty
			// golden here exactly as it does there.
			if emptyErr := refuseEmptyGolden(provenance{Seed: seed}, report); emptyErr != nil {
				return "", emptyErr
			}
			return att, nil
		},
	}
}

// seedRulesHash identifies a golden built from a seed command.
//
// A golden is chosen by the rules that produced it, and a seeded one is
// produced by a command rather than by a rule set. Hashing the command gives
// the same property: change the seed, and the next `af up` refuses the golden
// the old one made instead of quietly branching stale data.
func seedRulesHash(seed string) string {
	if seed == "" {
		return "empty"
	}
	sum := sha256.Sum256([]byte("seed\x00" + seed))
	return "seed-" + hex.EncodeToString(sum[:5])
}

// runSeed executes the manifest's database.seed command against a candidate.
//
// The field was validated, refused alongside source_url_env, printed by
// `af explain`, and executed by nothing, so a project with no production
// database got an empty environment and no indication that the command it
// configured had not run. Silently ignoring configuration is worse than not
// offering it.
//
// It runs against the candidate rather than against each branch, which is what
// makes it the counterpart of source_url_env: the seed pays once, at refresh,
// and every branch after that is a copy. The command sees DATABASE_URL, the
// same name a migration sees, so one script can serve both.
func (o *Orchestrator) runSeed(
	ctx context.Context, s *session, seed string, candidate secrets.Value,
) error {
	if strings.TrimSpace(seed) == "" {
		return nil
	}
	o.progress("seeding the database copy with the command in antifailure.yaml")
	o.event(s, events.MaskProgress, "seeding the database copy", events.F("phase", "seed"))

	if o.seedLimit > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, o.seedLimit)
		defer stop()
	}
	dir := orDefault(o.opts.SeedRoot, o.opts.Root)
	vars := append(o.seedEnviron(os.Environ()), "DATABASE_URL="+candidate.Reveal())
	cmd, err := hostshell.CommandIn(ctx, seed, dir, vars)
	if err != nil {
		return aferrors.Coded(aferrors.AFDB013, "command", seed, "detail", err.Error())
	}
	if o.seedLimit > 0 {
		kill := personas.KillWithChildren(cmd)
		defer func() { _ = kill() }()
	}
	began := o.opts.Clock.Now()
	out, err := seedOutput(ctx, cmd)
	o.seededAt, o.seedTook = o.opts.Clock.Now(), o.opts.Clock.Since(began)
	// Cut before a line is taken, because a value can hold a line break.
	said := o.hide(redact.PlainText(string(out)))
	shared := redact.Log(said)
	if InCI(o.getenv) {
		said = shared
	}
	for _, line := range strings.Split(strings.TrimRight(said, "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		// Through the redactor, because a seed script prints connection
		// strings and the golden's own URL is in its environment.
		o.progress("  " + o.opts.Redactor.String(line))
	}
	if err != nil && o.seedLimit > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return whyNot(fmt.Sprintf("the command did not end within %s", o.seedLimit.Round(time.Second)))
	}
	if err != nil {
		return aferrors.Coded(aferrors.AFDB013,
			"command", seed, "detail", o.opts.Redactor.String(strings.TrimSpace(lastLine(shared))))
	}
	return nil
}

// lastLine returns the final non-empty line, which is where a script that
// failed says why.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			return lines[i]
		}
	}
	return "the command produced no output"
}

// branchChecker is what a database provider offers when it can say whether an
// environment's branch is still there.
type branchChecker interface {
	BranchExists(ctx context.Context, b provider.Branch) (bool, error)
}

// refusedBeforeMaking reports whether err says that a branch was refused before the
// provider was asked to make one: it belongs to another checkout, the masked copy is
// gone or unverified, the limit is reached, or the branches could not be listed. Any other failure may have left one.
func refusedBeforeMaking(err error) bool {
	var notAsked *provider.NotAskedError
	if errors.As(err, &notAsked) {
		return true
	}
	switch codeOf(err) {
	case aferrors.AFDB051, aferrors.AFDB004, aferrors.AFDB006, aferrors.AFMSK001:
		return true
	}
	return false
}

// errNoBranchMadeHere is destroyDatabase leaving the account alone: this checkout
// never began a database for the environment, so there is nothing of its to remove.
var errNoBranchMadeHere = errors.New("this checkout made no database for this environment")

// accountSearcher is what a database provider offers when Destroy, given no
// reference, looks through the whole account for the environment's branch and
// deletes what it finds.
type accountSearcher interface {
	DestroySearchesAccount() bool
}

// openBranchRecord finds the oldest record in this checkout's journal of a branch of
// envID that is not known to be gone: one it made, or one it began to make and
// never heard back about. A journal that cannot be read answers neither, so the
// caller says so instead of deleting on a guess.
func (o *Orchestrator) openBranchRecord(ctx context.Context, s *session, envID string) (journal.Record, bool, error) {
	j := s.journal
	if j == nil && s.db != nil {
		j = journal.New(s.db, o.opts.Clock, nil)
	}
	if j == nil {
		return journal.Record{}, false, nil
	}
	records, err := j.All(ctx, envID)
	if err != nil {
		return journal.Record{}, false, fmt.Errorf("what this checkout made could not be read, so no database branch was looked for: %w", err)
	}
	for _, rec := range records {
		if rec.Kind == journal.KindDatabaseBranch && rec.State != journal.StateCompensated &&
			(s.dbProv == nil || rec.Provider == s.dbProv.Name()) {
			return rec, true, nil
		}
	}
	return journal.Record{}, false, nil
}

// mayHaveMadeBranch reports whether openBranchRecord finds one.
func (o *Orchestrator) mayHaveMadeBranch(ctx context.Context, s *session, envID string) (bool, error) {
	_, open, err := o.openBranchRecord(ctx, s, envID)
	return open, err
}

// notProvenError is why a database was left that this checkout may have made.
type notProvenError string

func (e notProvenError) Error() string { return string(e) }

func mayBeOurs(names []string) error {
	return notProvenError("af may have made the database " + strings.Join(names, ", ") + ", but it could not make sure, so it was not deleted. " +
		"Look for that name where your databases are hosted. If nobody uses it, delete it there and run 'af down' again.")
}

// unproven reports whether err leaves something only because nobody can say that this
// checkout made it.
func unproven(err error) bool {
	var not notProvenError
	return errors.As(err, &not) || asRefusal(err) != nil
}

// leftAlone answers a removal that found branches and did not take them. When the log
// says that this checkout only found them, or has no record of one, there is nothing of
// its to remove, and they are only named. Otherwise one may be its own, which is an error
// until it is gone.
func (o *Orchestrator) leftAlone(ctx context.Context, s *session, envID string, err error) error {
	var left *provider.LeftAloneError
	if !errors.As(err, &left) {
		return err
	}
	rec, open, err := o.openBranchRecord(ctx, s, envID)
	if err != nil {
		return err
	}
	if open && !rec.Found() {
		return mayBeOurs(left.Names)
	}
	o.progress("The database branch " + strings.Join(left.Names, ", ") + " has this app copy's name and was not made by this checkout, " +
		"so it was left alone. If nobody uses it, delete it where your databases are hosted.")
	return errNoBranchMadeHere
}

// findEarlierDatabase is for a manifest that says database.provider is none. The
// environment can still hold a database from before somebody wrote that, and a
// hosted one keeps costing money.
func (o *Orchestrator) findEarlierDatabase(ctx context.Context, s *session, envID string) error {
	rec, open, err := o.openBranchRecord(ctx, s, envID)
	if err != nil {
		return err
	}
	if !open || rec.Found() {
		return errNoBranchMadeHere
	}
	if rec.Provider != string(schema.DBDocker) {
		return fmt.Errorf("this app copy still has a database at %s from before database.provider was none. "+
			"Put the old database settings back, run 'af down', and then change them again", rec.Provider)
	}
	s.dbProv, err = o.dockerDatabases()
	return err
}

// destroyDatabase removes an environment's database branch by the provider's
// own reference, from the journal, and checks afterwards where the provider can
// that the branch is no longer listed. Destroy answers nil for "deleted" and
// for "never found", and af down printed "removed the database branch" for both,
// which hid a paid branch that survived (P4-11): a branch that is still listed
// after Destroy is an error, not a removal.
//
// One that can still hold real people's sessions is an error as long as it is there.
func (o *Orchestrator) destroyDatabase(ctx context.Context, s *session, envID string) error {
	return o.stillHeld(ctx, s, envID, o.destroyOwnDatabase(ctx, s, envID))
}

func (o *Orchestrator) destroyOwnDatabase(ctx context.Context, s *session, envID string) error {
	if s.dbProv == nil {
		if err := o.findEarlierDatabase(ctx, s, envID); err != nil {
			return err
		}
	}
	b := o.branchFor(ctx, s, envID)
	// An environment's identifier is made from the project and the git branch, so
	// a second run of one pull request has the same one. A run that stopped before
	// it made a database would otherwise find the live database of the first run by
	// that identifier, and delete it.
	if as, ok := s.dbProv.(accountSearcher); ok && as.DestroySearchesAccount() &&
		b.ProviderRef == "" {
		rec, mine, err := o.openBranchRecord(ctx, s, envID)
		if err != nil {
			return err
		}
		if !mine {
			return errNoBranchMadeHere
		}
		b.CreatedAt = rec.CreatedAt
	}
	err := o.guardedDestroy(ctx, s, envID, b.ProviderRef, func(c context.Context) error {
		if err := s.dbProv.Destroy(c, b); err != nil {
			return err
		}
		if chk, ok := s.dbProv.(branchChecker); ok {
			exists, err := chk.BranchExists(c, b)
			if err != nil {
				return fmt.Errorf("the database branch was deleted but could not be confirmed gone: %w", err)
			}
			if exists {
				return fmt.Errorf("the database branch is still listed after it was deleted, so it may still be running and billed")
			}
		}
		return nil
	})
	return o.leftAlone(ctx, s, envID, err)
}
