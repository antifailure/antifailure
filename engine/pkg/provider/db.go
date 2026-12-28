// Package provider declares the interfaces that make Antifailure extensible.
//
// A provider is the main extension point, and it is meant to be written by
// people outside this repository. Each interface ships with a conformance
// suite that any implementation runs, so "conformant" is a thing a test says
// rather than a thing a maintainer judges. The suite's README is generated
// from its subtest names, which means the documentation of what conformance
// requires cannot drift from what is actually checked.
package provider

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// GoldenVersion identifies one masked, verified copy of a database.
//
// Versions are immutable. A refresh produces a new one rather than mutating an
// existing one, because an environment that branched an hour ago must keep
// seeing the data it branched from; otherwise a test that passed becomes a
// test that fails for a reason nobody can reproduce.
type GoldenVersion struct {
	// ID has the form gv_<timestamp>_<hash>, so that sorting by name sorts by
	// age and the hash makes two refreshes in the same second distinct.
	ID string
	// CreatedAt is when the refresh finished.
	CreatedAt time.Time
	// SizeBytes is the version's size where the provider reports one.
	SizeBytes int64
	// RulesHash identifies the masking rules that produced it, so that a rules
	// change can be detected without re-reading the data.
	RulesHash string
	// Provenance identifies the project this version was made for and the
	// inputs that produced it, so that selection can refuse a golden belonging
	// to somebody else.
	//
	// A golden pool is shared: the Docker provider keeps versions as images on
	// a machine wide daemon, and a configured store is shared by a fleet on
	// purpose. RulesHash alone cannot answer whether a version may be branched
	// here, because two unrelated projects that declare no masking rules
	// declare the SAME rules and hash to the same value. Empty means the
	// version predates this field or arrived some other way, and the engine
	// refuses to branch it rather than guessing.
	Provenance string
	// Verified reports whether the verification scanner passed. Branch refuses
	// an unverified version; that rule is the product's central promise and it
	// is enforced here rather than in a checklist.
	Verified bool
	// SealUnknown means the provider cannot authenticate an existing seal.
	// Retention must not treat this as proof the copy was never scanned.
	SealUnknown bool
	// RefreshReason explains why the provider needs a fresh masked copy.
	RefreshReason string
	// FromOlderAF means that an earlier version of af made this copy for the same
	// project, and that it may hold what that version did not replace. The engine sets
	// it when it lists copies, and never branches one. A provider leaves it alone.
	FromOlderAF bool
	// Attestation is the signed statement of what was scanned and found.
	Attestation string
	// ProviderRef is the provider's own identifier for the version, opaque to
	// the engine.
	ProviderRef string
}

// Branch is one environment's database.
type Branch struct {
	// EnvID is the environment this branch belongs to.
	EnvID string
	// From is the golden version it was created from.
	From string
	// ProviderRef is the provider's own identifier.
	ProviderRef string
	// CreatedAt is when it was created.
	CreatedAt time.Time
	// New reports that this call created it, and did not find it there. Set it also
	// beside an error, when the database exists. af down and af up --fresh delete a
	// database only when this said so, and when Inventory lists it with the same
	// CreatedAt, unless the provider keeps the owner itself.
	New bool
}

// createWindow is how long after its record a branch may appear and still be the one
// that record was written for. A create waits minutes, not hours.
const createWindow = 15 * time.Minute

// FromRecord reports whether a branch created at created can be the one a checkout
// began when it wrote its record at recorded. Two runs of one pull request share an
// environment identifier, so a branch that was there before the record, or that came
// long after it, is another run's. A time that is not known proves nothing.
func FromRecord(created, recorded time.Time) bool {
	if created.IsZero() || recorded.IsZero() {
		return false
	}
	// Two seconds for clocks that differ, and for a service that keeps whole seconds.
	return !created.Before(recorded.Add(-2*time.Second)) && created.Before(recorded.Add(createWindow))
}

// NotAskedError wraps a failure of Branch from before the service was asked to make
// anything, so that nobody later looks for a branch that was never requested.
type NotAskedError struct{ Err error }

func (e *NotAskedError) Error() string { return e.Err.Error() }
func (e *NotAskedError) Unwrap() error { return e.Err }

// LeftAloneError says that branches carrying the environment's identifier were found
// and not removed, because nothing shows that this checkout made them.
type LeftAloneError struct{ Names []string }

func (e *LeftAloneError) Error() string {
	return "left alone, because another run may be using it: " + strings.Join(e.Names, ", ")
}

// ConnMode selects which connection string to hand out.
type ConnMode string

// DatabaseTrust optionally supplies the public CA certificates an application's
// runtime needs to verify this branch. ConnString remains usable by the engine
// itself; the orchestrator installs this bundle and rewrites its certificate
// file reference for service containers. No private key belongs in this bundle.
type DatabaseTrust interface {
	TrustBundle(context.Context, Branch) (string, error)
}

// ProgressReporting is optionally implemented by a database provider whose
// operations can wait a long time on something the engine cannot see, such as
// a cloud control plane taking a new server's first backup.
//
// The engine calls ReportProgressTo once, after opening the provider, with a
// function that publishes each line as an engine.progress event and prints it,
// which is what the runtime's own long steps use. A provider calls it when such
// a wait starts, while it lasts, and when it ends, so a first af up after a
// refresh is not silent for as long as the wait takes. A provider that never
// waits need not implement it.
type ProgressReporting interface {
	ReportProgressTo(report func(line string))
}

const (
	// ConnDirect is a direct connection, which is what migrations and
	// pg_restore need because they use session level features a pooler in
	// transaction mode does not support.
	ConnDirect ConnMode = "direct"
	// ConnPooled is a pooled connection, which is what an application should
	// use.
	ConnPooled ConnMode = "pooled"
)

// Caps describes what a provider can do.
//
// Capabilities exist so that the conformance suite can skip a behavior
// explicitly, naming the missing capability, rather than pass silently. A
// silent skip is how a provider ends up claiming conformance it does not have.
type Caps struct {
	// Branching reports whether the provider can create branches at all. A
	// provider without it is not a database provider.
	Branching bool
	// Reset reports whether a branch can be returned to its golden state
	// without being destroyed and recreated.
	Reset bool
	// CopyOnWrite reports whether a branch shares storage with its golden, and
	// therefore whether branch time is independent of database size.
	CopyOnWrite bool
	// ProviderMasking reports whether the provider can apply masking rules
	// itself. The engine still runs its own verification scan afterwards,
	// because a provider's masking is a claim and verification is a check.
	ProviderMasking bool
	// SharedAddress reports that the provider answers for many databases at
	// one network address and picks one from what the client says, as Neon does
	// from the server name in TLS. An environment's traffic then goes through
	// only when it names the environment's own branch.
	SharedAddress bool
	// PooledEndpoints reports whether ConnPooled is available.
	PooledEndpoints bool
	// Subsetting reports whether the provider can start a refresh from an
	// EMPTY candidate, which is what taking a production shaped slice needs.
	//
	// It is a real distinction rather than a preference. A provider whose
	// candidate is a copy-on-write branch of the source, as Neon's and
	// Supabase's are, has the whole database the moment the candidate exists
	// and there is nothing to load into; subsetting there could only mean
	// deleting down, which copies everything first and so saves nothing on the
	// provider where branching was already free. A provider that starts an
	// empty Postgres and fills it, as the Docker one does, can be given the
	// slice instead of the whole thing.
	//
	// A manifest asking for a subset on a provider that does not declare this
	// is refused, naming the provider. The alternative, accepting it and
	// copying everything, is a manifest key that reads as configuration and
	// behaves as decoration.
	Subsetting bool
	// MaxConcurrentBranches is the provider's limit. Zero means unlimited.
	MaxConcurrentBranches int
	// ExpectedBranchLatency is what the provider expects branching to take on
	// the conformance dataset. The suite asserts against it, so a provider
	// that gets slower fails rather than quietly degrading.
	ExpectedBranchLatency time.Duration
	// SupportedVersions lists the Postgres majors the provider handles.
	SupportedVersions []int
}

// Supports reports whether a Postgres major version is supported.
func (c Caps) Supports(major int) bool {
	for _, v := range c.SupportedVersions {
		if v == major {
			return true
		}
	}
	return false
}

// GoldenSpec describes a refresh.
type GoldenSpec struct {
	// SourceURL is the read only connection string of the source database. It
	// is read once, during the refresh, and never stored.
	SourceURL secret.Value
	// Version is the Postgres major version to create.
	Version int
	// RulesHash identifies the masking rules being applied.
	RulesHash string
	// Provenance identifies the project the golden is being made for. A
	// provider records it alongside the version and returns it from
	// ListGoldens; it is opaque to the provider and is never parsed by one.
	Provenance string
	// Load fills the candidate from the source, and REPLACES the provider's
	// own copy when it is set.
	//
	// It is set when the manifest asks for a subset, because a subset is a
	// different copy rather than a filter applied after one. The point of
	// taking a slice of a two hundred gigabyte database is not moving the
	// other hundred and ninety, so a provider that copied everything and then
	// let something delete most of it would have done the expensive part
	// anyway and would then need a VACUUM FULL to give the space back.
	//
	// Same inversion of control as Mask and Verify below, and for the same
	// reason: the closure over foreign keys is the part that must not vary
	// between providers, so it has exactly one implementation and the provider
	// supplies only the empty database to put the result in.
	//
	// A provider that cannot produce an empty candidate declares
	// Caps.Subsetting false and will never be given this.
	Load func(ctx context.Context, sourceURL, candidateURL secret.Value) error
	// Baseline, when set, is given a fingerprint of the provider's own platform
	// tables (ones it does not copy from production by design) taken once the
	// candidate is ready and before anything is written to it, keyed by
	// schema.table. The masking rules leave such a table alone on the
	// provider's word that no production rows are in it, and that word is
	// checked at masking time by fingerprinting again and comparing, after the
	// copy AND after anything else that writes (a seed). A provider with no such
	// tables never calls it, and a caller that never receives one exempts no
	// table.
	Baseline func(fingerprints map[string]string)
	// MayWrite, when set, says whether the database at this address may be
	// written to at all. The answer is no when it may be production itself, and
	// then the error holds ErrKeepDatabase. A provider asks through AskToWrite
	// as soon as it knows the address of a candidate, before anything connects
	// to it to change it.
	MayWrite func(ctx context.Context, candidateURL secret.Value) error
	// Mask applies the masking rules to a candidate, and is called by the
	// provider once the candidate holds data.
	//
	// Inverting the control this way is what lets a provider choose where the
	// masking runs. Neon masks during its own anonymized branch creation;
	// Docker masks a container it just restored into. Both call this, so the
	// rules have exactly one implementation.
	Mask func(ctx context.Context, candidateURL secret.Value) error
	// Verify scans a candidate and returns a signed attestation. A provider
	// must call it and must not publish a version if it returns an error.
	Verify func(ctx context.Context, candidateURL secret.Value) (string, error)
}

// AskToWrite asks MayWrite, and a spec without one has no objection.
func (s GoldenSpec) AskToWrite(ctx context.Context, candidateURL secret.Value) error {
	if s.MayWrite == nil {
		return nil
	}
	return s.MayWrite(ctx, candidateURL)
}

// ErrKeepDatabase is in the error of MayWrite, Load, Mask or Verify when the
// database that the provider made for a refresh may be production itself. A
// provider removes what a failed refresh leaves behind, and it must not remove
// this one.
var ErrKeepDatabase = errors.New("provider: this database may be production itself, so it must not be removed")

// Resource is one thing a provider created, as the leak detector sees it.
type Resource struct {
	// Kind is the provider's own resource type, for example "branch" or
	// "snapshot".
	Kind string
	// ID is the provider's identifier.
	ID string
	// EnvID is the environment it belongs to, when the provider records one.
	EnvID string
	// CreatedAt is when it was created, where the provider reports it.
	CreatedAt time.Time
	// Labels carry whatever else the provider knows, for diagnosis.
	Labels map[string]string
}

// Health describes whether a branch is usable.
type Health struct {
	Reachable bool
	Detail    string
	Latency   time.Duration
}

// Database creates and destroys the databases environments use.
//
// Every method must be idempotent by its identifying argument. Creating a
// branch for an environment that already has one returns the existing branch;
// destroying one that is already gone succeeds. Both are load bearing: the
// engine retries after timeouts, and a retry that creates a second resource is
// how an orphan is made.
//
// Every method takes a context and must honor cancellation. A cancelled create
// must leave either no resource or one the journal already knows about.
type Database interface {
	// Name identifies the provider, and is what appears in a manifest.
	Name() string

	// Capabilities describes what this provider can do.
	Capabilities() Caps

	// RefreshGolden builds a new masked, verified golden version.
	//
	// It must ask spec.AskToWrite before it changes anything through the address
	// of the new database, and it must not remove a database whose refresh ended
	// with ErrKeepDatabase.
	//
	// It must call spec.Mask and then spec.Verify, and must not return a
	// version whose Verified field is false. A provider that publishes an
	// unverified version has broken the product's central guarantee.
	RefreshGolden(ctx context.Context, spec GoldenSpec) (GoldenVersion, error)

	// ListGoldens returns known versions, newest first.
	ListGoldens(ctx context.Context) ([]GoldenVersion, error)

	// DestroyGolden removes a version. Removing one that does not exist
	// succeeds.
	DestroyGolden(ctx context.Context, version string) error

	// Branch creates a database for an environment from a golden version.
	//
	// It must refuse an unverified version with AF-MSK-001. Calling it twice
	// with the same environment identifier returns the same branch.
	Branch(ctx context.Context, version string, envID string) (Branch, error)

	// Reset returns a branch to its golden state, including sequences.
	// Providers without the Reset capability return ErrUnsupported.
	Reset(ctx context.Context, b Branch) error

	// Destroy removes a branch. Removing one that is already gone succeeds.
	Destroy(ctx context.Context, b Branch) error

	// ConnString returns a connection string for a branch.
	//
	// The result is a secret.Value, so it renders as [redacted] everywhere
	// text is produced and cannot reach a log by accident.
	ConnString(ctx context.Context, b Branch, mode ConnMode) (secret.Value, error)

	// Inventory lists everything this provider currently holds, which the leak
	// detector compares against the journal. A provider that cannot enumerate
	// its own resources cannot be checked for leaks, so this is required.
	Inventory(ctx context.Context) ([]Resource, error)

	// Health reports whether a branch is reachable.
	Health(ctx context.Context, b Branch) (Health, error)

	// Close releases the provider's own resources, such as connection pools.
	Close() error
}

// ErrUnsupported is returned by a method whose capability the provider does
// not declare.
var ErrUnsupported = fmt.Errorf("provider: this provider does not support that operation")

// Factory builds a provider from its configuration. Registration uses it so
// that a provider is only constructed when a manifest names it.
type Factory func(ctx context.Context, cfg Config) (Database, error)

// Config carries what a provider needs to start.
type Config struct {
	// Version is the Postgres major version from the manifest.
	Version int
	// StateDir is where a provider may keep local files.
	StateDir string
	// Secret resolves a named credential. Providers never read the process
	// environment directly, so that every credential a provider uses is
	// declared and auditable.
	Secret func(name string) (secret.Value, bool)
	// Settings carries provider specific values from the manifest.
	Settings map[string]string
}

// NewGoldenVersionID builds an identifier from a timestamp and a hash.
//
// The format sorts by age as a string, which means a directory listing, a
// database index, and a human reading a list all agree on the order without
// parsing anything.
//
// The timestamp carries microseconds, and those six digits are the whole point
// rather than precision for its own sake. The hash is a digest of the masking
// rules, so two goldens built from the SAME rules are SUPPOSED to carry the
// same one: it is provenance, not identity. That leaves the timestamp as the
// only thing telling two goldens apart, and at one second resolution two
// refreshes inside one second were handed ONE identifier. What followed
// depended on the store: Postgres refused the second CREATE DATABASE with
// "already exists", and a store that overwrites rather than refusing would have
// published one golden over another.
//
// Two suites had already worked around it, engine/conformance and
// internal/masking, by minting a random rules hash per call. That fixed those
// two and left the edge exactly where it was, and conformance said so in a
// comment: two refreshes in one second is not something only a test does. The
// fake Postgres provider still walked into it and reddened the engine job of a
// pull request that changed four files, none of them Go.
//
// Microseconds rather than milliseconds because the pattern the MCP server
// publishes for this identifier allows eight to twenty digits, and twenty is
// exactly a microsecond timestamp. It does not make two calls in the same
// microsecond distinct and nothing without state could: a refresh creates a
// database, seeds it and masks it, so consecutive ones are milliseconds apart
// at the very least, and two of THOSE not colliding is the guarantee this
// needs.
//
// A copy made by a seed command has a label in place of a hash. A database
// server and the MCP server both refuse some of its characters in a name.
func NewGoldenVersionID(at time.Time, hash string) string {
	if strings.Trim(hash, "0123456789abcdef") != "" {
		hash = fmt.Sprintf("%x", sha256.Sum256([]byte(hash)))
	}
	if len(hash) > 8 {
		hash = hash[:8]
	}
	for len(hash) < 8 {
		hash += "0"
	}
	at = at.UTC()
	return fmt.Sprintf("gv_%s%06d_%s", at.Format("20060102150405"), at.Nanosecond()/1000, hash)
}

var versionName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// ValidVersion reports whether a golden version read from a database service
// may be shown. Anyone with access to the service can edit it there.
func ValidVersion(version string) bool { return versionName.MatchString(version) }

// OwnerRecord identifies the owner of a branch.
// It carries only hashes and opaque identifiers, never a path, user name, or raw host name.
type OwnerRecord struct {
	// OwnerHash is a hash of the owner's identity.
	OwnerHash string
	// HostHash is a hash of the host the branch runs on.
	HostHash string
	// PID is the process ID that created the branch.
	PID int
	// Created is when the branch was created.
	Created time.Time
	// Expires is when the branch lease expires.
	Expires time.Time
	// Family is a hash of the CI family the run belongs to, empty outside CI.
	// Like every field here it is a hash or a number, never a name or a path.
	Family string
	// RunID is the CI run's numeric identifier, zero outside CI.
	RunID int64
	// Attempt is the CI run attempt number, zero outside CI.
	Attempt int
	// Job is a hash of the job discriminator within the run, empty outside CI.
	// Hashes and numbers only: never a job name, a path or a branch name.
	Job string
}

// ownerKey is the unexported context key for OwnerRecord.
type ownerKey struct{}

// WithOwner returns a new context carrying the owner record.
func WithOwner(ctx context.Context, o OwnerRecord) context.Context {
	return context.WithValue(ctx, ownerKey{}, o)
}

// OwnerFrom retrieves the owner record from ctx, if present.
func OwnerFrom(ctx context.Context) (OwnerRecord, bool) {
	o, ok := ctx.Value(ownerKey{}).(OwnerRecord)
	return o, ok
}

// ExistingBranch pairs a branch with its owner information.
type ExistingBranch struct {
	// Branch is the environment's branch.
	Branch Branch
	// Owner is the owner record parsed from the branch's annotation.
	Owner OwnerRecord
	// HasOwner reports whether the branch carried an owner annotation.
	HasOwner bool
}

// BranchInspector is a read-only interface for looking up an existing branch
// by environment identifier. It never changes the branch, runs no statement on
// the branch, and writes nothing to the provider's API.
type BranchInspector interface {
	// Existing returns the branch for envID, its parsed owner, and whether an
	// owner was present. It returns (zero, false, nil) when no branch exists.
	Existing(ctx context.Context, envID string) (ExistingBranch, bool, error)
}

// BranchFinder is what a provider offers that can look for one database by its reference
// alone. A listing goes by names, and a database that somebody renamed is still there.
type BranchFinder interface {
	// BranchByRef looks for the database that has b.ProviderRef. id is the ID of an earlier
	// answer about it, or empty. There is false only when the account answered and has no
	// such database. Whatever cannot be told is an error, and ErrUnsupported says that this
	// provider has no way to look.
	BranchByRef(ctx context.Context, b Branch, id string) (BranchState, error)
}

// BranchState is one database as its provider has it now.
type BranchState struct {
	There bool
	// Name is what it is called now, where its databases have names of their own.
	Name string
	// Renamed says that this is not the name that Branch gave it for b.EnvID.
	Renamed bool
	// Main says that it is the main database of its project.
	Main bool
	// ID tells it from another one that gets the same reference later. It is empty for a
	// provider that never uses a reference twice, or cannot tell.
	ID string
	// Account says in a few words where the provider looked, without a password.
	Account string
}

// expectedOwnerKey is the unexported context key for the expected owner hash.
type expectedOwnerKey struct{}

// WithExpectedOwner returns a new context recording the owner hash the caller
// decided against. The caller has looked at a branch and seen that it belonged
// to ownerHash; a provider may reset that branch for the caller only while it
// still belongs to ownerHash. An empty ownerHash means the caller decided
// against an unowned legacy branch, and only an unowned branch matches it.
func WithExpectedOwner(ctx context.Context, ownerHash string) context.Context {
	return context.WithValue(ctx, expectedOwnerKey{}, ownerHash)
}

// ExpectedOwnerFrom retrieves the expected owner hash from ctx. The boolean
// reports whether an expectation was recorded at all, which is different from
// whether it is empty.
func ExpectedOwnerFrom(ctx context.Context) (string, bool) {
	h, ok := ctx.Value(expectedOwnerKey{}).(string)
	return h, ok
}

// OwnerRenewer is optionally implemented by a database provider whose branches
// carry an owner lease. Renew refreshes the expiry the owner recorded on its
// branch. It refuses when the branch is owned by somebody else, and it changes
// nothing else about the branch. Renewing an environment with no branch is a
// no-op.
type OwnerRenewer interface {
	Renew(ctx context.Context, envID string, owner OwnerRecord) error
}
