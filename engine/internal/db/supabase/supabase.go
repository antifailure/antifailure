package supabase

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/supabasenames"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Branch name prefixes.
//
// The prefix, and not the annotation, is what says whether a golden is
// published, for the same reason it is on Neon: the attestation does not exist
// until the candidate has been masked and scanned, which is after the branch was
// created, and a rename is the one atomic thing available at that moment.
//
// Unlike Neon, the exact identifier fits in the name. Supabase accepts
// underscores and long names, so af-gv- plus a golden version is the version
// verbatim and reversibly, which matters because a listing is the only place a
// version can be recovered from.
const (
	PrefixCandidate = "af-cand-"
	PrefixGolden    = "af-gv-"
	PrefixEnv       = "af-env-"
)

// MetaSchema is where the attestation is written inside the golden itself.
//
// In the database rather than beside it, because a verification statement is
// about that data and should travel with it. A branch restored from a golden
// carries the row, so anybody holding an environment can read what was scanned
// and what was found without asking this process or the Supabase API.
const MetaSchema = "_antifailure"

// annotationPrefix marks the git_branch field as ours.
//
// Supabase branches have no annotations, which is the one place its API is
// poorer than Neon's for this purpose: a listing returns a name and nothing
// else that a caller can write. git_branch is a free text field that is
// accepted on create, returned by the listing, updatable by PATCH and untouched
// by a rename, which makes it the only durable per branch metadata available.
// It is used for the facts a name cannot carry: which golden an environment
// came from, and which masking rules produced a golden.
//
// The value is deliberately not a plausible git branch name. A project that is
// later connected to GitHub matches branches by this field, and a value like
// "main" would hand our environment to somebody's pull request.
const annotationPrefix = "antifailure/"

// candidateMaxAge is the age past which a candidate can only be an orphan.
//
// A candidate exists for the minute between creating a branch and publishing
// it, and nothing ever branches from one, so removing an old one is
// unconditionally safe. That is what lets the provider heal itself rather than
// wait for somebody to read a leak report. It matters more here than on Neon:
// an orphaned Supabase branch is a running project billed by the hour.
const candidateMaxAge = 2 * time.Hour

// readyTimeout is how long a new branch has to answer a query once Supabase has
// called its project healthy.
const readyTimeout = 180 * time.Second

// Provider is the Supabase implementation of provider.Database.
type Provider struct {
	client       *Client
	clock        clock.Clock
	seedSQL      string
	maxBranches  int
	engine       string
	region       string
	instanceSize string
	// hasIPv4 reports whether a host has an IPv4 address. It is injected so
	// tests can run without DNS, and nil means the default lookup below.
	hasIPv4 func(ctx context.Context, host string) bool
	// hasIPv6Route reports whether this machine has an IPv6 route to the
	// internet. It is injected so tests can run without dialing anything, and
	// nil means the default probe below.
	hasIPv6Route func() bool
	// restoreStage is an optional override for the restore stage. It is set in
	// tests to simulate failures and retries without hitting a real database.
	restoreStage func(ctx context.Context, source, target secrets.Value) error
	// connOverride is a test only hook that replaces the connection string
	// built from a branch's Detail. It is set from Options.ConnOverride in New.
	connOverride func(d Detail) secrets.Value
}

// Options configure a provider.
type Options struct {
	// Token is a Supabase Management API personal access token. Required.
	Token secrets.Value
	// ProjectRef is the Supabase project branches are created in. Required:
	// this provider does not create projects, because a project is a billing
	// boundary and creating one on somebody's behalf is not this tool's call.
	ProjectRef string
	// BaseURL overrides Supabase's API root, for a test server.
	BaseURL string
	Clock   clock.Clock
	// SeedSQL is applied to a candidate when no source database is configured.
	SeedSQL string
	// Version is the Postgres major version to ask branches for.
	Version int
	// Region and InstanceSize default to the parent project's when empty.
	Region       string
	InstanceSize string
	// MaxBranches is the concurrent branch limit. Zero means unlimited. It is
	// configuration rather than something read from the API, because the limit
	// is a property of the plan and Supabase does not report it anywhere this
	// provider can rely on.
	MaxBranches int
	// PollInterval and PollTimeout bound waiting for a branch to come up.
	PollInterval time.Duration
	PollTimeout  time.Duration
	// ConnOverride is a test only hook that replaces the connection string
	// built from a branch's Detail so a test can aim the provider at a local
	// Postgres. Nothing in the manifest, the environment or
	// env.newDatabaseProvider sets it, and TestConnOverrideIsSetOnlyByTests
	// enforces that.
	ConnOverride func(d Detail) secrets.Value
}

// New builds a provider.
func New(opts Options) (*Provider, error) {
	if opts.Token.IsZero() {
		return nil, errors.New("db.supabase: a Management API token is required")
	}
	if opts.ProjectRef == "" {
		return nil, errors.New("db.supabase: a project reference is required")
	}
	c := opts.Clock
	if c == nil {
		c = clock.New()
	}
	engine := ""
	if opts.Version > 0 {
		engine = strconv.Itoa(opts.Version)
	}
	return &Provider{
		client: &Client{
			BaseURL:      opts.BaseURL,
			Key:          opts.Token,
			ProjectRef:   opts.ProjectRef,
			Sleep:        c.Sleep,
			PollInterval: opts.PollInterval,
			PollTimeout:  opts.PollTimeout,
		},
		clock:        c,
		seedSQL:      opts.SeedSQL,
		maxBranches:  opts.MaxBranches,
		engine:       engine,
		region:       opts.Region,
		instanceSize: opts.InstanceSize,
		connOverride: opts.ConnOverride,
	}, nil
}

// ReportProgressTo is provider.ProgressReporting. The engine calls it once after
// opening the provider, and the client then reports each branch auth request
// before it is sent. There was no progress mechanism on this provider before,
// so this is the only one.
func (p *Provider) ReportProgressTo(report func(line string)) {
	p.client.progress = report
}

var _ provider.ProgressReporting = (*Provider)(nil)
var _ provider.BranchInspector = (*Provider)(nil)

// ipv4Available reports whether host has an IPv4 address, using the injected
// probe when one is set and the default lookup otherwise.
//
// The lookup goes through airgap.LookupHost because a DNS query is an outbound
// packet too: LookupHost checks the name against the air gap before resolving
// it, which is the leak this guard exists to stop. airgap.LookupHost takes no
// context, so the lookup runs in a goroutine and the existing 3 second bound
// is kept with a select on ctx.Done and a timer. The channel is buffered with
// size 1 so the goroutine can always send its result and exit, which keeps it
// from leaking when the select returns before the lookup finishes.
func (p *Provider) ipv4Available(ctx context.Context, host string) bool {
	if p.hasIPv4 != nil {
		return p.hasIPv4(ctx, host)
	}
	type lookupResult struct {
		ips []string
		err error
	}
	ch := make(chan lookupResult, 1)
	go func() {
		ips, err := airgap.LookupHost(airgap.SiteSupabase, host)
		ch <- lookupResult{ips: ips, err: err}
	}()
	select {
	case <-ctx.Done():
		return false
	case <-time.After(3 * time.Second):
		return false
	case r := <-ch:
		if r.err != nil {
			return false
		}
		for _, ip := range r.ips {
			if parsed := net.ParseIP(ip); parsed != nil && parsed.To4() != nil {
				return true
			}
		}
		return false
	}
}

// ipv6Routed reports whether this machine has an IPv6 route, using the
// injected probe when one is set and a udp6 dial to a public DNS address
// otherwise. The dial goes through airgap.Dial so the attempt is checked
// against the air gap before the socket is opened; the dial only proves a
// route exists, the connection is closed and nothing is sent.
func (p *Provider) ipv6Routed() bool {
	if p.hasIPv6Route != nil {
		return p.hasIPv6Route()
	}
	conn, err := airgap.Dial(airgap.SiteSupabase, "udp6", "[2001:4860:4860::8888]:53", 2*time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// Name identifies the provider in a manifest.
func (p *Provider) Name() string { return "supabase" }

// Capabilities describes what Supabase can do.
func (p *Provider) Capabilities() provider.Caps {
	return provider.Caps{
		Branching: true,
		// Reset is real and is this provider's own: Supabase's branch reset
		// returns a branch to its migration history, which is not the golden's
		// state and would throw away the data an environment was given. Reset
		// here empties the branch and restores the golden, which is the same
		// path a first branch takes, sequences included because pg_restore
		// carries their values.
		Reset: true,
		// A branch is a separate project with its own storage, so branch time
		// is the time to copy the golden's rows and grows with the database.
		// Declaring this true because branching is fast would be declaring the
		// wrong reason: Supabase branches are quick to create and the copy is
		// not free.
		CopyOnWrite: false,
		// The engine's rules are the single implementation of masking, and a
		// provider's masking is a claim where verification is a check.
		ProviderMasking:       false,
		PooledEndpoints:       true,
		MaxConcurrentBranches: p.maxBranches,
		// Measured against the real API: a branch reports healthy in about six
		// seconds and answers a query in about nine, and then the golden has to
		// be copied into it. Generous enough for a cold start across the public
		// internet, tight enough that a hung call fails a test rather than a
		// job.
		ExpectedBranchLatency: 90 * time.Second,
		// Supabase offers 15 and 17 as branch engines. Asking for anything else
		// is refused here rather than by the API, so the message names the
		// versions that would work.
		SupportedVersions: []int{15, 17},
	}
}

// Close releases nothing: the client holds no pool of its own.
func (p *Provider) Close() error { return nil }

// ---------------------------------------------------------------------------
// Goldens
// ---------------------------------------------------------------------------

// RefreshGolden builds a new masked, verified golden version.
func (p *Provider) RefreshGolden(ctx context.Context, spec provider.GoldenSpec) (_ provider.GoldenVersion, failed error) {
	if !p.Capabilities().Supports(spec.Version) {
		return provider.GoldenVersion{}, aferrors.Coded(aferrors.AFDB003,
			"found", strconv.Itoa(spec.Version),
			"supported", joinInts(p.Capabilities().SupportedVersions))
	}

	p.sweepCandidates(ctx)

	version := provider.NewGoldenVersionID(p.clock.Now(), spec.RulesHash)
	created := p.clock.Now().UTC()

	candidate, err := stageValue(ctx, "create", func() (Branch, error) {
		return p.client.CreateBranch(ctx, CreateBranchRequest{
			Name:           PrefixCandidate + version,
			Region:         p.region,
			InstanceSize:   p.instanceSize,
			PostgresEngine: p.engine,
			// Written at create, not at publish. Both facts are known before the
			// branch exists, and an annotation that has to be added afterwards is
			// one more call that can fail between verifying a golden and being able
			// to say which rules produced it.
			Annotation: annotation{
				Rules: spec.RulesHash, Provenance: spec.Provenance, CreatedAt: created,
			},
		})
	})
	if err != nil {
		// Returned before the cleanup below is registered, and for AF-DB-047
		// that order is the point. Supabase answered a project's first create
		// with the project's own default branch, and the cleanup then sent a
		// delete for production's row. A create that failed made nothing of
		// ours, so there is nothing here to remove.
		return provider.GoldenVersion{}, err
	}

	// Removed unless the refresh gets all the way to the rename. A failed
	// verification that left a branchable copy of unmasked production behind
	// would be the worst possible outcome here, and on Supabase it would also
	// be a running project nobody is watching.
	published := false
	defer func() {
		if !published && !errors.Is(failed, provider.ErrKeepDatabase) {
			_ = p.client.DeleteBranch(context.WithoutCancel(ctx), candidate.ID)
		}
	}()

	detail, err := stageValue(ctx, "wait-healthy", func() (Detail, error) {
		return p.client.WaitReady(ctx, candidate.ID)
	})
	if err != nil {
		return provider.GoldenVersion{}, err
	}
	conn := p.directConn(ctx, detail)
	if err := spec.AskToWrite(ctx, conn); err != nil {
		return provider.GoldenVersion{}, err
	}
	if err := p.prepareBranch(ctx, candidate.ID, conn); err != nil {
		return provider.GoldenVersion{}, err
	}
	// What the branch's own platform tables hold before anything is written to
	// it, handed on so that masking, which runs after the copy and after any
	// seed, can ask whether production rows reached them. Their rules are
	// skipped on the provider's word that none do, and that word is checked
	// rather than trusted (sixth Posthouse proof: an emptiness check refused
	// every golden, because a branch's own ledgers are never empty).
	if spec.Baseline != nil {
		baseline, fpErr := PlatformFingerprints(ctx, conn)
		if fpErr != nil {
			return provider.GoldenVersion{}, fpErr
		}
		spec.Baseline(baseline)
	}
	if err := phasetime.Stage(ctx, "load", func() error {
		return p.loadSource(ctx, conn, spec)
	}); err != nil {
		return provider.GoldenVersion{}, err
	}

	if spec.Mask != nil {
		if err := spec.Mask(ctx, conn); err != nil {
			return provider.GoldenVersion{}, fmt.Errorf("db.supabase: mask the golden candidate: %w", err)
		}
	}
	attestation := ""
	if spec.Verify != nil {
		attestation, err = spec.Verify(ctx, conn)
		if err != nil {
			return provider.GoldenVersion{}, fmt.Errorf("db.supabase: verify the golden candidate: %w", err)
		}
	}

	if err := p.writeMeta(ctx, conn, version, spec.RulesHash, attestation, created); err != nil {
		return provider.GoldenVersion{}, err
	}

	// The publish. Everything above can fail and leave nothing branchable;
	// after this the version exists.
	// The publish and the wait for the listing to agree, as one stage.
	var gv provider.GoldenVersion
	err = phasetime.Stage(ctx, "publish", func() error {
		if err := p.client.Rename(ctx, candidate.ID, PrefixGolden+version); err != nil {
			return fmt.Errorf("db.supabase: publish the golden: %w", err)
		}
		// Set before the wait below, not after. The rename is what publishes, so
		// from here the golden exists and the deferred cleanup must not remove it,
		// whatever happens next.
		published = true

		gv = provider.GoldenVersion{
			ID:          version,
			CreatedAt:   created,
			RulesHash:   spec.RulesHash,
			Provenance:  spec.Provenance,
			Verified:    spec.Verify != nil,
			Attestation: attestation,
			ProviderRef: candidate.ID,
		}

		// Returned only once the listing agrees the golden is there. Supabase
		// acknowledges a rename before its branch listing reflects it, and a caller
		// that branched in that window was told its golden was unverified. Returned
		// WITH the version on failure rather than without, so a caller that has to
		// give up still holds the identifier it needs to destroy what was made.
		return p.client.WaitNamed(ctx, PrefixGolden+version)
	})
	if !published {
		return provider.GoldenVersion{}, err
	}
	return gv, err
}

// ListGoldens returns published versions, newest first.
func (p *Provider) ListGoldens(ctx context.Context) ([]provider.GoldenVersion, error) {
	branches, err := p.client.ownBranches(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]provider.GoldenVersion, 0, len(branches))
	for _, b := range branches {
		if !strings.HasPrefix(b.Name, PrefixGolden) {
			continue
		}
		ann := parseAnnotation(b.GitBranch)
		gv := provider.GoldenVersion{
			ID:          strings.TrimPrefix(b.Name, PrefixGolden),
			RulesHash:   ann.Rules,
			Provenance:  ann.Provenance,
			ProviderRef: b.ID,
			// A branch carries the golden prefix only because a refresh renamed
			// it after verification returned without an error. The attestation
			// itself is in the branch's own database, because it did not exist
			// when the branch was created.
			Verified:  true,
			CreatedAt: b.CreatedAt,
		}
		if !ann.CreatedAt.IsZero() {
			gv.CreatedAt = ann.CreatedAt
		}
		out = append(out, gv)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// DestroyGolden removes a version. Removing one that does not exist succeeds.
func (p *Provider) DestroyGolden(ctx context.Context, version string) error {
	branches, err := p.client.ownBranches(ctx)
	if err != nil {
		return err
	}
	golden, ok := findNamed(branches, PrefixGolden+version)
	if !ok {
		return nil
	}

	// Refused while anything came from it. Supabase would not refuse, because
	// a branch of a golden is not its child here: an environment is an
	// independent database that the golden's rows were copied into, and the
	// platform has no idea they are related. So the refusal is entirely this
	// provider's, and without it deleting a golden would silently orphan every
	// environment's ability to reset.
	referencing := 0
	for _, b := range branches {
		if !strings.HasPrefix(b.Name, PrefixEnv) {
			continue
		}
		if parseAnnotation(b.GitBranch).From == version {
			referencing++
		}
	}
	if referencing > 0 {
		return aferrors.Coded(aferrors.AFDB005,
			"version", version, "count", strconv.Itoa(referencing))
	}
	return p.client.DeleteBranch(ctx, golden.ID)
}

// ---------------------------------------------------------------------------
// Branches
// ---------------------------------------------------------------------------

// Branch creates a database for an environment from a golden version.
func (p *Provider) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	// The one place the unfiltered listing is read, to look for one thing: the
	// project's own default branch carrying the name this environment would
	// take. That is what an earlier create leaves behind when Supabase answers
	// it with production's row. The row is not this environment's, so the
	// lookup below would not find it, and the create after that would be
	// refused with a bare 409 that says nothing about why.
	listed, err := stageValue(ctx, "list", func() ([]Branch, error) {
		return p.client.ListBranches(ctx)
	})
	if err != nil {
		return provider.Branch{}, err
	}
	name := PrefixEnv + branchSafe(envID)
	branches := make([]Branch, 0, len(listed))
	for _, b := range listed {
		if p.client.isParent(b) && b.Name == name {
			return provider.Branch{}, aferrors.Coded(aferrors.AFDB048,
				"branch", b.ID, "project", p.client.ProjectRef,
				"action", "use as the database of environment "+envID)
		}
		if p.client.owns(b) {
			branches = append(branches, b)
		}
	}

	// The golden presence check MUST run before any found-branch handling,
	// because a reset needs the golden to exist. A stale listing would tell
	// somebody their verified golden had failed verification, so we refresh
	// once if the golden is not found.
	if _, ok := findNamed(branches, PrefixGolden+version); !ok {
		fresh, refreshErr := p.client.ownBranches(ctx)
		if refreshErr == nil {
			branches = fresh
		}
		if _, ok := findNamed(branches, PrefixGolden+version); !ok {
			if _, unpublished := findNamed(branches, PrefixCandidate+version); unpublished {
				return provider.Branch{}, aferrors.Coded(aferrors.AFMSK001, "version", version)
			}
			return provider.Branch{}, aferrors.Coded(aferrors.AFDB004, "version", version)
		}
	}

	// Idempotent by environment. The engine retries after a timeout, and a
	// retry that creates a second branch is how an orphan is made, which here
	// is a second running project billed by the hour.
	//
	// A found environment branch is NEVER returned as is. The holdsVersion
	// check used to distinguish a retry (empty branch) from a used branch
	// (branch the application wrote to), but it cannot: a branch that holds
	// the golden's version marker may still have been written to after the
	// fill. A retry after a timeout and a used branch are now treated the
	// same way: the branch is reset (emptied and restored from the CURRENT
	// golden `version` through the same fill path a new branch uses). This
	// costs one restore and can never hand back a used database.
	if existing, ok := findNamed(branches, name); ok {
		if err := p.mayTakeOver(ctx, existing); err != nil {
			return provider.Branch{}, err
		}
		return p.resetFound(ctx, existing, version, envID)
	}

	if p.maxBranches > 0 {
		live := 0
		for _, b := range branches {
			if strings.HasPrefix(b.Name, PrefixEnv) {
				live++
			}
		}
		if live >= p.maxBranches {
			return provider.Branch{}, aferrors.Coded(aferrors.AFDB006,
				"limit", strconv.Itoa(p.maxBranches))
		}
	}

	// The golden's dump starts here, before the branch exists, so the slowest
	// read of the copy runs while the create and its waits are running. Every
	// refusal above has already happened, so nothing is dumped for a request
	// that would not have created a branch. discard stops the dump and removes
	// what it made on every return path, including a failed create.
	dump := p.startGoldenDump(ctx, version)
	defer dump.discard()

	ann := annotation{From: version, EnvID: envID}
	if owner, ok := provider.OwnerFrom(ctx); ok {
		ann = annotationFromOwner(owner)
		ann.From = version
		ann.EnvID = envID
	}

	created, err := stageValue(ctx, "create", func() (Branch, error) {
		return p.client.CreateBranch(ctx, CreateBranchRequest{
			Name:           name,
			Region:         p.region,
			InstanceSize:   p.instanceSize,
			PostgresEngine: p.engine,
			Annotation:     ann,
		})
	})
	if err != nil {
		if Conflict(err) {
			// Somebody else won the race between the listing above and this
			// create. Their branch is the one that exists, so it is handled the
			// way a found branch is: reset to the golden, or refused when it belongs
			// to another owner.
			if again, listErr := p.client.ownBranches(ctx); listErr == nil {
				if existing, ok := findNamed(again, name); ok {
					// Somebody else won the race. The same rule as a found branch
					// decides whether this call may reset it.
					if err := p.mayTakeOver(ctx, existing); err != nil {
						return provider.Branch{}, err
					}
					return p.resetFound(ctx, existing, version, envID)
				}
			}
		}
		// Left in place rather than cleaned up. Inventory reports it, so the
		// leak detector can see it; deleting it here would hide the evidence.
		//
		// Returned with no ProviderRef, which for AF-DB-047 is what keeps the
		// engine from journaling production's row as this environment's
		// branch and addressing it again at teardown.
		return provider.Branch{}, err
	}

	b := provider.Branch{
		EnvID: envID, From: version, ProviderRef: created.ID, CreatedAt: created.CreatedAt, New: true,
	}
	if err := p.fill(ctx, b, version, dump); err != nil {
		// The branch exists and is empty. It is reported by Inventory and it
		// carries the environment's identity, so the caller can destroy it and
		// the leak detector can see it if the caller does not.
		return b, err
	}
	return b, nil
}

// mayTakeOver decides whether this call may reset a branch it found in the
// listing, which belongs to whoever created it. Two machines can both see the
// environment as absent and then both reach the branch, so the decision cannot
// be left to the order of the calls. A reset is allowed only when the branch
// still belongs to the owner the caller decided against (WithExpectedOwner), or
// when it is already this owner's own branch from an earlier create or retry.
// A caller with no owner in its context is refused: it cannot say who it is.
//
// The refusal is AF-DB-051 with no reference, and it happens before any write,
// dump or fill, so nothing journals or destroys the branch.
func (p *Provider) mayTakeOver(ctx context.Context, found Branch) error {
	ann := parseAnnotation(found.GitBranch)
	// Without an owner the caller cannot say who it is, so nothing below applies.
	if owner, ok := provider.OwnerFrom(ctx); ok {
		if ann.OwnerHash != "" && ann.OwnerHash == owner.OwnerHash {
			return nil
		}
		if expected, ok := provider.ExpectedOwnerFrom(ctx); ok && ann.OwnerHash == expected {
			return nil
		}
	}
	return anotherCheckout(ann)
}

// anotherCheckout is the AF-DB-051 refusal for a branch that belongs to another
// owner. It names the expiry the other owner recorded, when there is one.
func anotherCheckout(ann annotation) error {
	expiry := "unknown"
	if !ann.Expires.IsZero() {
		expiry = ann.Expires.Format(time.RFC3339)
	}
	return aferrors.Coded(aferrors.AFDB051, "checkout", "another checkout", "expiry", expiry)
}

// resetFound resets a branch this provider already made for an environment: it
// is emptied and restored from the golden version. When ctx carries an owner,
// the branch's annotation is first changed to that owner, and the reset fails
// closed if that cannot be recorded, so nothing is emptied under an owner that
// was never written down. Without an owner in ctx the annotation is left alone.
func (p *Provider) resetFound(ctx context.Context, existing Branch, version, envID string) (provider.Branch, error) {
	b := provider.Branch{
		EnvID:       envID,
		From:        version, // the golden version actually restored
		ProviderRef: existing.ID,
		CreatedAt:   existing.CreatedAt,
	}

	if owner, ok := provider.OwnerFrom(ctx); ok {
		ann := annotationFromOwner(owner)
		ann.From = version
		ann.EnvID = envID
		if err := p.client.SetAnnotation(ctx, existing.ID, ann); err != nil {
			// No reference is returned, so nothing journals or destroys the branch.
			return provider.Branch{}, fmt.Errorf("supabase: record the new owner on branch %s: %w", existing.ID, err)
		}
		// Two machines can both PATCH this branch, and the last write wins. Read
		// the annotation back once and fill only when it still names this owner.
		// Anything else, or a read that fails, refuses with no reference. This
		// narrows the window and does not close it: if both PATCHes land before
		// either read, the later PATCH loses at its read, but a taker whose
		// PATCH and read both finish before the other's PATCH still fills.
		if err := p.requireOwnerRecorded(ctx, existing.ID, owner.OwnerHash); err != nil {
			return provider.Branch{}, err
		}
	}

	// Start the golden dump before the reset, same as the create path.
	dump := p.startGoldenDump(ctx, version)
	defer dump.discard()

	// Reset the branch: empty it and restore the golden.
	if err := p.fill(ctx, b, version, dump); err != nil {
		// The branch exists and may be partially restored. It is reported
		// by Inventory and it carries the environment's identity, so the
		// caller can destroy it and the leak detector can see it if the
		// caller does not. Return the branch AND the error, exactly like
		// the create path does.
		return b, err
	}
	return b, nil
}

// requireOwnerRecorded re-reads the branch with the given ID and checks that its
// annotation still names ownerHash. It fails closed: a read error, a branch
// that is gone, or an annotation naming another owner all refuse, and the
// refusal carries no branch reference.
func (p *Provider) requireOwnerRecorded(ctx context.Context, id, ownerHash string) error {
	branches, err := p.client.ownBranches(ctx)
	if err != nil {
		return fmt.Errorf("supabase: re-read branch %s after recording the owner: %w", id, err)
	}
	for _, b := range branches {
		if b.ID != id {
			continue
		}
		ann := parseAnnotation(b.GitBranch)
		if ownerHash == "" || ann.OwnerHash != ownerHash {
			return anotherCheckout(ann)
		}
		return nil
	}
	return fmt.Errorf("supabase: branch %s is gone after recording the owner", id)
}

// holdsVersion reports whether a branch already holds the golden it should.
//
// The golden writes its own version into _antifailure.golden before it is
// published, and a copy carries that schema along with everything else, so an
// environment branch that was filled says which version filled it. That makes
// "was this branch ever filled" a question with an answer, rather than
// something a caller has to assume.

// fill copies a golden into a branch, which is what makes it an environment's
// database rather than an empty project. A non-nil dump is the golden's dump
// started by Branch while the branch was being created; fill waits for it and
// restores it, and when it failed the copy dumps the golden itself, as it
// always has.
func (p *Provider) fill(ctx context.Context, b provider.Branch, version string, dump *goldenDump) error {
	target, err := p.branchConn(ctx, b.ProviderRef)
	if err != nil {
		return err
	}
	if err := p.prepareBranch(ctx, b.ProviderRef, target); err != nil {
		return err
	}
	golden, err := stageValue(ctx, "golden-conn", func() (secrets.Value, error) {
		return p.goldenConn(ctx, version)
	})
	if err != nil {
		return err
	}
	return p.restore(ctx, golden, target, dump.take())
}

// goldenDump is a dump of a golden started while a branch is being created. It
// runs on its own goroutine with a context of its own, so the caller decides
// when it stops and when its archive is removed.
type goldenDump struct {
	cancel  context.CancelFunc
	done    chan struct{}
	archive *pgcopy.Archive // set when the dump succeeded
	err     error           // set when it failed; the restore then dumps for itself
}

// startGoldenDump starts dumping the golden for version. The context keeps the
// values of ctx, so the dump is recorded under the caller's phase recorder.
func (p *Provider) startGoldenDump(ctx context.Context, version string) *goldenDump {
	dctx, cancel := context.WithCancel(ctx)
	d := &goldenDump{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(d.done)
		d.archive, d.err = p.dumpGolden(dctx, version)
	}()
	return d
}

// dumpGolden resolves the golden and dumps it with the options restoreOnce
// uses. It reads only the golden, never the branch being created.
func (p *Provider) dumpGolden(ctx context.Context, version string) (*pgcopy.Archive, error) {
	golden, err := p.findGolden(ctx, version)
	if err != nil {
		return nil, err
	}
	detail, err := p.client.WaitReady(ctx, golden.ID)
	if err != nil {
		return nil, err
	}
	conn := p.directConn(ctx, detail)
	excluded, err := p.managedSchemasIn(ctx, conn)
	if err != nil {
		return nil, err
	}
	return pgcopy.DumpArchive(ctx, conn, restoreCopyOptions(excluded))
}

// take waits for the dump to finish and returns its archive. It returns nil
// when there is no dump, or when the dump failed, so the caller restores
// exactly as it would have without one.
func (d *goldenDump) take() *pgcopy.Archive {
	if d == nil {
		return nil
	}
	<-d.done
	if d.err != nil {
		return nil
	}
	return d.archive
}

// discard stops the dump if it is still running, waits until its goroutine has
// returned, which means its pg_dump process has been reaped, and removes the
// archive. It is safe on a nil dump and to call more than once.
func (d *goldenDump) discard() {
	if d == nil {
		return
	}
	d.cancel()
	<-d.done
	_ = d.archive.Close()
}

// Reset returns a branch to its golden's state, sequences included.
func (p *Provider) Reset(ctx context.Context, b provider.Branch) error {
	version := b.From
	if version == "" {
		// A caller that has been through a process restart may hold a branch it
		// read back from the journal, and af up and af test are separate
		// processes. The annotation is the durable copy of the same fact, so it
		// answers when the caller cannot.
		branches, err := p.client.ownBranches(ctx)
		if err != nil {
			return err
		}
		for _, existing := range branches {
			if existing.ID == b.ProviderRef {
				version = parseAnnotation(existing.GitBranch).From
			}
		}
	}
	if version == "" {
		// Neither the caller nor the branch itself knows which golden this came
		// from, so there is nothing to reset it to. Naming the branch rather
		// than a version nobody has, because the branch is the thing the
		// operator can actually go and look at.
		return aferrors.Coded(aferrors.AFDB004,
			"version", "the one branch "+b.ProviderRef+" was created from, which it does not record")
	}
	return p.fill(ctx, b, version, nil)
}

// Destroy removes a branch. Removing one that is already gone succeeds.
//
// The reference comes from the caller's journal, not from a listing, so
// nothing here has shown it to be ours. DeleteBranch reads it first and refuses
// the project's own default branch, which is what an environment recorded
// before a create's answer was checked can hold.
func (p *Provider) Destroy(ctx context.Context, b provider.Branch) error {
	if b.ProviderRef == "" {
		// A caller that knows only the environment id (the reaper, a teardown
		// of an environment recorded before its reference was kept) used to get
		// nil here, af down said "removed the database branch", and the paid
		// branch stayed. The branch is named after the environment, so it can be
		// found; one that is not listed is already gone, which is success.
		found, ok, err := p.branchOf(ctx, b)
		if err != nil || !ok {
			return err
		}
		return p.client.DeleteBranch(ctx, found.ID)
	}
	return p.client.DeleteBranch(ctx, b.ProviderRef)
}

// BranchExists reports whether the environment's branch is still listed, found
// by the provider's reference when there is one and by the environment's name
// when there is not. A teardown asks it after Destroy so that "removed" is only
// said when the API no longer lists the branch.
func (p *Provider) BranchExists(ctx context.Context, b provider.Branch) (bool, error) {
	_, ok, err := p.branchOf(ctx, b)
	return ok, err
}

// BranchByRef implements provider.BranchFinder. What Supabase answers about one branch has
// no name in it, so this does not say when the branch was renamed.
func (p *Provider) BranchByRef(ctx context.Context, b provider.Branch, _ string) (provider.BranchState, error) {
	state := provider.BranchState{Account: "the project " + p.client.ProjectRef}
	_, err := p.client.GetDetail(ctx, b.ProviderRef)
	if NotFound(err) {
		// A project that this token does not reach gives the same answer.
		all, err := p.client.ListBranches(ctx)
		if err != nil {
			return state, err
		}
		state.There = slices.ContainsFunc(all, func(x Branch) bool { return x.ID == b.ProviderRef })
		return state, nil
	}
	state.There = err == nil
	return state, err
}

// Existing implements provider.BranchInspector. It returns the environment
// branch for envID, its parsed owner, and whether an owner was present.
// Read only: no statement on the branch, no write to the API.
// It refuses with AF-DB-048 when the named row is the parent branch.
// It ignores rows the provider does not own.
func (p *Provider) Existing(ctx context.Context, envID string) (provider.ExistingBranch, bool, error) {
	listed, err := p.client.ListBranches(ctx)
	if err != nil {
		return provider.ExistingBranch{}, false, err
	}
	name := PrefixEnv + branchSafe(envID)
	for _, b := range listed {
		if p.client.isParent(b) && b.Name == name {
			return provider.ExistingBranch{}, false, aferrors.Coded(aferrors.AFDB048,
				"branch", b.ID, "project", p.client.ProjectRef,
				"action", "inspect as the database of environment "+envID)
		}
		if p.client.owns(b) && b.Name == name {
			ann := parseAnnotation(b.GitBranch)
			return provider.ExistingBranch{
				Branch: provider.Branch{
					EnvID:       envID,
					From:        ann.From,
					ProviderRef: b.ID,
					CreatedAt:   b.CreatedAt,
				},
				Owner: ownerFromAnnotation(ann),
				HasOwner: ann.OwnerHash != "" || ann.HostHash != "" || ann.PID != 0 || !ann.Expires.IsZero() ||
					ann.Family != "" || ann.RunID != 0 || ann.Attempt != 0 || ann.Job != "",
			}, true, nil
		}
	}
	return provider.ExistingBranch{}, false, nil
}

// branchOf finds the branch a provider.Branch stands for among ours.
func (p *Provider) branchOf(ctx context.Context, b provider.Branch) (Branch, bool, error) {
	if b.ProviderRef == "" && b.EnvID == "" {
		return Branch{}, false, nil
	}
	branches, err := p.client.ownBranches(ctx)
	if err != nil {
		return Branch{}, false, err
	}
	if b.ProviderRef != "" {
		for _, x := range branches {
			if x.ID == b.ProviderRef {
				return x, true, nil
			}
		}
		return Branch{}, false, nil
	}
	found, ok := findNamed(branches, PrefixEnv+branchSafe(b.EnvID))
	return found, ok, nil
}

// ConnString returns a connection string for a branch, as a secret.
func (p *Provider) ConnString(ctx context.Context, b provider.Branch, mode provider.ConnMode) (secrets.Value, error) {
	detail, err := p.client.GetDetail(ctx, b.ProviderRef)
	if err != nil {
		return secrets.Value{}, err
	}
	if mode != provider.ConnPooled {
		return p.directConn(ctx, detail), nil
	}
	entries, err := p.client.PoolerConfig(ctx, detail.Ref)
	if err != nil {
		return secrets.Value{}, err
	}
	pooler, ok := primaryPooler(entries)
	if !ok {
		return secrets.Value{}, fmt.Errorf(
			"db.supabase: branch %s reports no primary pooler, so there is no pooled "+
				"connection string to hand out", b.ProviderRef)
	}
	return pooledConnString(pooler, detail.DBPass), nil
}

// Inventory lists everything this provider holds, which the leak detector
// compares against the journal.
func (p *Provider) Inventory(ctx context.Context) ([]provider.Resource, error) {
	branches, err := p.client.ownBranches(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]provider.Resource, 0, len(branches))
	for _, b := range branches {
		// Only ours reach here. A Supabase project holds branches somebody
		// made by hand, and the default branch, which stands for production
		// itself and can carry one of our names. Reporting those as leaks is
		// how a leak report becomes something people learn to ignore, and
		// acting on them would be very much worse.
		kind := ""
		switch {
		case strings.HasPrefix(b.Name, PrefixGolden):
			kind = "golden"
		case strings.HasPrefix(b.Name, PrefixCandidate):
			kind = "candidate"
		default:
			kind = "branch"
		}
		ann := parseAnnotation(b.GitBranch)
		out = append(out, provider.Resource{
			Kind:      kind,
			ID:        b.ID,
			EnvID:     ann.EnvID,
			CreatedAt: b.CreatedAt,
			Labels: map[string]string{
				"name":    b.Name,
				"ref":     b.ProjectRef,
				"from":    ann.From,
				"state":   b.PreviewStatus,
				"stage":   b.Status,
				"version": strings.TrimPrefix(b.Name, PrefixGolden),
			},
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Health reports whether a branch is reachable.
func (p *Provider) Health(ctx context.Context, b provider.Branch) (provider.Health, error) {
	start := p.clock.Now()
	conn, err := p.ConnString(ctx, b, provider.ConnDirect)
	if err != nil {
		// A branch that is gone is unreachable, not an error. Teardown checks
		// health, and erroring here would make a successful teardown look like
		// a failure.
		return provider.Health{Reachable: false, Detail: "no connection string: " + err.Error()}, nil
	}
	attempt, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := pgcopy.Ping(attempt, conn); err != nil {
		return provider.Health{Reachable: false, Detail: err.Error()}, nil
	}
	return provider.Health{Reachable: true, Latency: p.clock.Now().Sub(start)}, nil
}

// The variables a Supabase application reads, by what each one holds. The
// lists live in supabasenames so that detection can read the same ones without
// importing this package; these names are the local spellings of them.
var (
	urlVars         = supabasenames.URL
	anonVars        = supabasenames.Anon
	publishableVars = supabasenames.Publishable
	serviceRoleVars = supabasenames.ServiceRole
	secretVars      = supabasenames.Secret
	pooledURLVars   = supabasenames.PooledURL
	directURLVars   = supabasenames.DirectURL
	removedVars     = supabasenames.Removed
)

// ServiceEnv says what an application needs to reach this branch's own
// project, and which names it must not keep.
//
// A branch is a whole Supabase project: its own API address, its own keys, its
// own Auth users and Storage buckets. Until this existed the engine told an
// environment only the branch's connection string, so the address and keys an
// application read came from the secret chain, which holds production's. A
// supabase-js application in an environment then signed users in against
// production, uploaded to production's buckets and ran its REST calls there,
// while its DATABASE_URL pointed at the branch and every report said the
// environment was isolated.
//
// Every name on the lists above is accounted for in the result, one way or
// the other: set to this branch's value, or listed to be removed because this
// branch has no such key. None is left alone, because what a name is left
// holding is production's value.
func (p *Provider) ServiceEnv(ctx context.Context, b provider.Branch) (provider.ServiceEnv, error) {
	detail, err := p.client.GetDetail(ctx, b.ProviderRef)
	if err != nil {
		return provider.ServiceEnv{}, err
	}
	// Checked before it is put into a host name and an address. Everything
	// below is built from this one string, and a reference that is not a
	// reference would produce an allowed host that is somebody's guess.
	if !validRef(detail.Ref) {
		return provider.ServiceEnv{}, fmt.Errorf(
			"db.supabase: branch %s reports no project reference of its own, so there is no "+
				"address to give the application and nothing to confine it to", b.ProviderRef)
	}
	if detail.Ref == p.client.ProjectRef {
		// The row Supabase keeps for the default branch points at the parent.
		// An environment is never that branch, and handing out its keys would
		// be handing out production's with this provider's name on them.
		return provider.ServiceEnv{}, fmt.Errorf(
			"db.supabase: branch %s resolves to the project environments are branched from, "+
				"which is production, and its keys are not handed to an environment", b.ProviderRef)
	}

	// The keys are read for the branch's own project reference. The branch id
	// names the branch among the parent's branches and is not a project.
	keys, err := p.client.GetAPIKeys(ctx, detail.Ref)
	if err != nil {
		if NotFound(err) || forbidden(err) {
			return provider.ServiceEnv{}, fmt.Errorf(
				"db.supabase: the access token cannot read the API keys of branch project %s, "+
					"so the application cannot be given its own and is not given production's "+
					"instead; use a token that can read the project's API keys: %w",
				detail.Ref, err)
		}
		return provider.ServiceEnv{}, err
	}
	if keys.public(false).IsZero() && keys.private(false).IsZero() {
		return provider.ServiceEnv{}, fmt.Errorf(
			"db.supabase: branch project %s lists no usable API key, so the application has "+
				"nothing to reach its own project with and is not given production's instead",
			detail.Ref)
	}

	apiURL := secrets.New("https://" + detail.Ref + ".supabase.co")
	env := provider.ServiceEnv{Vars: map[string]secrets.Value{}}
	place := func(names []string, value secrets.Value) {
		for _, name := range names {
			if value.IsZero() {
				env.Unset = append(env.Unset, name)
				continue
			}
			env.Vars[name] = value
		}
	}
	place(urlVars, apiURL)
	place(anonVars, keys.public(false))
	place(publishableVars, keys.public(true))
	place(serviceRoleVars, keys.private(false))
	place(secretVars, keys.private(true))
	env.Unset = append(env.Unset, removedVars...)
	env.PooledURL = append([]string(nil), pooledURLVars...)
	env.DirectURL = append([]string(nil), directURLVars...)

	// What a browser bundle may carry: the address and the public key, under
	// the prefixed names a framework inlines at build time. Never the key that
	// bypasses row level security, under any name.
	for _, name := range append(append(append([]string(nil), urlVars...), anonVars...), publishableVars...) {
		if _, set := env.Vars[name]; set && publicName(name) {
			env.Public = append(env.Public, name)
		}
	}

	scope, ok := policy.PlatformScope(schema.DBSupabase, []string{detail.Ref}, p.client.ProjectRef)
	if !ok {
		return provider.ServiceEnv{}, errors.New(
			"db.supabase: the egress engine has no scope for Supabase, so the environment " +
				"cannot be confined to its own project")
	}
	env.Scope = &provider.HostScope{
		Platform: scope.Platform, Hosts: scope.Hosts, Suffixes: scope.Suffixes,
		Shared: scope.Shared, Origin: scope.Origin,
	}
	return env, nil
}

// AuthAdmin is where a branch's auth admin API is and the key that opens it.
//
// It is for minting a persona's sign in code when the branch cannot send mail.
// The key is the branch project's own service role key, read for the branch's
// reference, and a branch that resolves to production is refused for the same
// reason ServiceEnv refuses it: this key bypasses row level security.
func (p *Provider) AuthAdmin(ctx context.Context, b provider.Branch) (string, secrets.Value, error) {
	detail, err := p.client.GetDetail(ctx, b.ProviderRef)
	if err != nil {
		return "", secrets.Value{}, err
	}
	if !validRef(detail.Ref) || detail.Ref == p.client.ProjectRef {
		return "", secrets.Value{}, fmt.Errorf(
			"db.supabase: branch %s has no project of its own to mint a sign in code from", b.ProviderRef)
	}
	keys, err := p.client.GetAPIKeys(ctx, detail.Ref)
	if err != nil {
		return "", secrets.Value{}, err
	}
	key := keys.private(false)
	if key.IsZero() {
		return "", secrets.Value{}, fmt.Errorf(
			"db.supabase: branch project %s lists no service role key", detail.Ref)
	}
	return "https://" + detail.Ref + ".supabase.co", key, nil
}

// publicName reports whether a framework compiles a variable into the bundle
// it sends to a browser.
func publicName(name string) bool {
	for _, prefix := range []string{"NEXT_PUBLIC_", "VITE_", "PUBLIC_", "EXPO_PUBLIC_"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// validRef reports whether a string is a Supabase project reference, which is
// twenty lower case letters.
func validRef(ref string) bool {
	if len(ref) != 20 {
		return false
	}
	for i := 0; i < len(ref); i++ {
		if ref[i] < 'a' || ref[i] > 'z' {
			return false
		}
	}
	return true
}

// forbidden reports whether Supabase refused an action the token is not
// allowed, as distinct from refusing the token.
func forbidden(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.Status == http.StatusForbidden
}

// ---------------------------------------------------------------------------
// Internals
// ---------------------------------------------------------------------------

func (p *Provider) waitAnswering(ctx context.Context, conn secrets.Value) error {
	err := pgcopy.WaitReady(ctx, conn, readyTimeout, p.clock.Now, p.clock.Sleep)
	if err == nil || ctx.Err() != nil {
		return err
	}
	return aferrors.Wrap(err, aferrors.AFDB002, "host", "supabase")
}

// stageValue runs fn as the named sub phase of ctx's parent and returns its
// result. Without a recorder on ctx it is a plain call.
func stageValue[T any](ctx context.Context, name string, fn func() (T, error)) (T, error) {
	var out T
	err := phasetime.Stage(ctx, name, func() error {
		var err error
		out, err = fn()
		return err
	})
	return out, err
}

// prepareBranch waits for Supabase to finish writing to a branch, then for
// the database to answer a query, then for the postmaster start time to
// stabilize. It replaces the two places that called waitAnswering after
// WaitReady, because both failures happened after the API said healthy:
//
//  1. The branch restarts its Postgres after the API says healthy, killing the
//     first restore (SQLSTATE 57P01). waitAnswering alone did not catch this
//     because a single successful ping is not proof the database is stable.
//     WaitSettled with its three consecutive checks does.
//
//  2. The application schema restore failed with function "claim_free" already
//     exists because Supabase's replay recreated objects AFTER emptyTarget ran.
//     WaitMigrationsDone waits until the status field says the replay has stopped
//     (MIGRATIONS_PASSED, MIGRATIONS_FAILED, FUNCTIONS_DEPLOYED, or
//     FUNCTIONS_FAILED), so emptyTarget runs after Supabase has finished writing.
func (p *Provider) prepareBranch(ctx context.Context, id string, conn secrets.Value) error {
	if err := phasetime.Stage(ctx, "migration-wait", func() error {
		return p.client.WaitMigrationsDone(ctx, id)
	}); err != nil {
		return err
	}
	if err := phasetime.Stage(ctx, "answering", func() error {
		return p.waitAnswering(ctx, conn)
	}); err != nil {
		return err
	}
	err := phasetime.Stage(ctx, "settle", func() error {
		return pgcopy.WaitSettled(ctx, conn, pgcopy.DefaultSettlePolicy(), p.clock.Now, p.clock.Sleep)
	})
	if err == nil || ctx.Err() != nil {
		return err
	}
	return aferrors.Wrap(err, aferrors.AFDB002, "host", "supabase")
}

func (p *Provider) branchConn(ctx context.Context, id string) (secrets.Value, error) {
	detail, err := stageValue(ctx, "wait-healthy", func() (Detail, error) {
		return p.client.WaitReady(ctx, id)
	})
	if err != nil {
		return secrets.Value{}, err
	}
	return p.directConn(ctx, detail), nil
}

func (p *Provider) goldenConn(ctx context.Context, version string) (secrets.Value, error) {
	golden, err := p.findGolden(ctx, version)
	if err != nil {
		return secrets.Value{}, err
	}
	return p.branchConn(ctx, golden.ID)
}

// findGolden returns the golden branch published under version.
func (p *Provider) findGolden(ctx context.Context, version string) (Branch, error) {
	branches, err := p.client.ownBranches(ctx)
	if err != nil {
		return Branch{}, err
	}
	golden, ok := findNamed(branches, PrefixGolden+version)
	if !ok {
		return Branch{}, aferrors.Coded(aferrors.AFDB004, "version", version)
	}
	return golden, nil
}

func (p *Provider) loadSource(ctx context.Context, target secrets.Value, spec provider.GoldenSpec) error {
	if spec.SourceURL.IsZero() || strings.Contains(spec.SourceURL.Reveal(), "@source/") {
		// No real source. A project that has not connected production yet still
		// needs a schema to branch, and the seed is what provides it.
		return pgcopy.Exec(ctx, target, p.seedSQL)
	}
	return p.restore(ctx, spec.SourceURL, target, nil)
}

// writeMeta records what was verified, inside the golden itself.
func (p *Provider) writeMeta(ctx context.Context, conn secrets.Value, version, rules, attestation string, at time.Time) error {
	db, err := pgcopy.OpenDB(conn)
	if err != nil {
		return fmt.Errorf("db.supabase: open the candidate: %w", err)
	}
	defer func() { _ = db.Close() }()

	script := `
		CREATE SCHEMA IF NOT EXISTS ` + MetaSchema + `;
		CREATE TABLE IF NOT EXISTS ` + MetaSchema + `.golden (
			version     text PRIMARY KEY,
			rules_hash  text NOT NULL,
			attestation text NOT NULL,
			created_at  timestamptz NOT NULL
		);`
	if _, err := db.ExecContext(ctx, script); err != nil {
		return fmt.Errorf("db.supabase: create the golden metadata table: %w", err)
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO `+MetaSchema+`.golden (version, rules_hash, attestation, created_at)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (version) DO UPDATE SET
		   rules_hash = EXCLUDED.rules_hash,
		   attestation = EXCLUDED.attestation,
		   created_at = EXCLUDED.created_at`,
		version, rules, attestation, at)
	if err != nil {
		return fmt.Errorf("db.supabase: record the attestation: %w", err)
	}
	return nil
}

// Attestation reads back what a golden was verified as holding.
//
// Not part of the provider interface, because reading it means connecting to
// the golden and no caller on the hot path needs it. It is here so that the
// claim in a listing can be checked against the golden itself.
func (p *Provider) Attestation(ctx context.Context, version string) (string, error) {
	conn, err := p.goldenConn(ctx, version)
	if err != nil {
		return "", err
	}
	var attestation string
	err = pgcopy.RetryRead(ctx, pgcopy.DefaultConnectPolicy(), func(ctx context.Context) error {
		db, err := pgcopy.OpenDB(conn)
		if err != nil {
			return fmt.Errorf("db.supabase: open the golden: %w", err)
		}
		defer func() { _ = db.Close() }()

		return db.QueryRowContext(ctx,
			`SELECT attestation FROM `+MetaSchema+`.golden WHERE version = $1`, version).Scan(&attestation)
	})
	if err != nil {
		return "", fmt.Errorf("db.supabase: read the attestation for %s: %w", version, err)
	}
	return attestation, nil
}

// sweepCandidates removes candidates old enough that they can only be orphans.
func (p *Provider) sweepCandidates(ctx context.Context) {
	branches, err := p.client.ownBranches(ctx)
	if err != nil {
		return
	}
	cutoff := p.clock.Now().Add(-candidateMaxAge)
	for _, b := range branches {
		if !strings.HasPrefix(b.Name, PrefixCandidate) {
			continue
		}
		if b.CreatedAt.After(cutoff) {
			continue
		}
		_ = p.client.DeleteBranch(ctx, b.ID)
	}
}

func findNamed(branches []Branch, name string) (Branch, bool) {
	for _, b := range branches {
		if b.IsOurs() && b.Name == name {
			return b, true
		}
	}
	return Branch{}, false
}

// branchSafe turns an identifier into something Supabase accepts as a branch
// name and a human can still read.
//
// Unlike Neon's equivalent, underscores survive, which is why a golden version
// round trips through a name exactly. Environment identifiers are compared
// rather than reversed, so a character this drops costs nothing as long as the
// mapping is stable.
func branchSafe(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	// Long enough for any identifier the engine generates, short enough to stay
	// inside what the API accepted when this was measured.
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func joinInts(vs []int) string {
	parts := make([]string, len(vs))
	for i, v := range vs {
		parts[i] = strconv.Itoa(v)
	}
	return strings.Join(parts, ", ")
}

// Renew implements provider.OwnerRenewer. It refreshes the owner record on the
// environment's branch, so the owner's lease does not lapse while it works. It
// changes nothing else about the branch: the golden it came from and the
// environment it belongs to are kept. It refuses a branch that belongs to
// another owner, sending no write, and it is a no-op when no branch exists.
// Like Existing, it refuses the project's default branch with AF-DB-048.
//
// A renewal never shortens the lease. When the expiry already recorded is later
// than the one given, the recorded one is written back, so a renewal from a
// shorter lease cannot cut a longer one. The PATCH is still sent in that case,
// so the other owner fields are refreshed from the given record.
func (p *Provider) Renew(ctx context.Context, envID string, owner provider.OwnerRecord) error {
	listed, err := p.client.ListBranches(ctx)
	if err != nil {
		return err
	}
	name := PrefixEnv + branchSafe(envID)
	for _, b := range listed {
		if p.client.isParent(b) && b.Name == name {
			return aferrors.Coded(aferrors.AFDB048,
				"branch", b.ID, "project", p.client.ProjectRef,
				"action", "renew the owner record of environment "+envID)
		}
		if !p.client.owns(b) || b.Name != name {
			continue
		}
		ann := parseAnnotation(b.GitBranch)
		// An empty owner hash never renews, even on an unowned branch.
		if owner.OwnerHash == "" || ann.OwnerHash != owner.OwnerHash {
			return anotherCheckout(ann)
		}
		if ann.Expires.After(owner.Expires) {
			owner.Expires = ann.Expires
		}
		next := annotationFromOwner(owner)
		next.From = ann.From
		next.EnvID = ann.EnvID
		if err := p.client.SetAnnotation(ctx, b.ID, next); err != nil {
			return fmt.Errorf("supabase: renew the owner record on branch %s: %w", b.ID, err)
		}
		return nil
	}
	return nil
}

var _ provider.OwnerRenewer = (*Provider)(nil)
