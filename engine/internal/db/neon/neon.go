package neon

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Branch name prefixes.
//
// The prefix, and not the annotation, is what says whether a golden is
// published. Neon accepts an annotation when a branch is created and ignores
// one sent afterwards, and the attestation does not exist until the candidate
// has been masked and scanned, which is after the branch was created. A rename
// is the one atomic thing available at the right moment, so publishing is a
// rename and nothing else.
const (
	PrefixCandidate = "af-cand-"
	PrefixGolden    = "af-gv-"
	PrefixEnv       = "af-env-"
)

// MetaSchema is where the attestation is written inside the golden itself.
//
// In the database rather than beside it, because a verification statement is
// about that data and should travel with it. A branch of a golden inherits the
// row for free, so anybody holding an environment can read what was scanned and
// what was found without asking this process.
const MetaSchema = "_antifailure"

// readyTimeout is how long a new compute has to start answering.
const readyTimeout = 120 * time.Second

// candidateMaxAge is the age past which a candidate can only be an orphan.
//
// A candidate exists for the minutes between creating a branch and publishing
// it, and nothing ever branches from one, so removing an old one is
// unconditionally safe. That is what lets the provider heal itself rather than
// wait for somebody to read a leak report.
const candidateMaxAge = 2 * time.Hour

// Provider is the Neon implementation of provider.Database.
type Provider struct {
	proof       func(context.Context, secrets.Value, string, secrets.Value, bool) (bool, error)
	client      *Client
	clock       clock.Clock
	seedSQL     string
	database    string
	role        string
	maxBranches int
}

// Options configure a provider.
type Options struct {
	// APIKey is a Neon API key. Required.
	APIKey secrets.Value
	// ProjectID is the Neon project branches are created in. Required: this
	// provider does not create projects, because a project is a billing
	// boundary and creating one on somebody's behalf is not this tool's call.
	ProjectID string
	// BaseURL overrides Neon's API root, for a test server.
	BaseURL string
	Clock   clock.Clock
	// SeedSQL is applied to a candidate when no source database is configured.
	SeedSQL string
	// Database and Role default to what Neon creates with a project.
	Database string
	Role     string
	// MaxBranches is the plan's concurrent branch limit. Zero means unlimited.
	// It is configuration rather than something read from the API, because the
	// limit is a property of the plan and Neon does not report it on a path
	// this provider can rely on.
	MaxBranches int
	// PollInterval and PollTimeout bound waiting for Neon's asynchronous
	// operations.
	PollInterval time.Duration
	PollTimeout  time.Duration
}

// New builds a provider.
func New(opts Options) (*Provider, error) {
	if opts.APIKey.IsZero() {
		return nil, errors.New("db.neon: an API key is required")
	}
	if opts.ProjectID == "" {
		return nil, errors.New("db.neon: a project id is required")
	}
	c := opts.Clock
	if c == nil {
		c = clock.New()
	}
	database := opts.Database
	if database == "" {
		database = "neondb"
	}
	role := opts.Role
	if role == "" {
		role = "neondb_owner"
	}
	return &Provider{proof: pgcopy.LoginProof,
		client: &Client{
			BaseURL:      opts.BaseURL,
			Key:          opts.APIKey,
			ProjectID:    opts.ProjectID,
			Sleep:        c.Sleep,
			PollInterval: opts.PollInterval,
			PollTimeout:  opts.PollTimeout,
		},
		clock:       c,
		seedSQL:     opts.SeedSQL,
		database:    database,
		role:        role,
		maxBranches: opts.MaxBranches,
	}, nil
}

// Name identifies the provider in a manifest.
func (p *Provider) Name() string { return "neon" }

// Capabilities describes what Neon can do.
func (p *Provider) Capabilities() provider.Caps {
	return provider.Caps{
		Branching: true,
		// Neon restores a branch to another branch's state, which is exactly a
		// reset to the golden, sequences included.
		Reset: true,
		// Branches share storage with their parent, so branch time does not
		// grow with database size. This is the reason to use Neon at all.
		CopyOnWrite: true,
		// Neon can create an anonymized branch, but this provider does not use
		// it: the engine's own rules are the single implementation of masking,
		// and a provider's masking is a claim where verification is a check.
		ProviderMasking: false,
		// A candidate here is a branch of the production project's default
		// branch, so it holds the whole database the moment it exists and
		// there is no empty database to load a slice into. Subsetting would
		// have to mean deleting down, which copies everything first and so
		// saves nothing on the one provider where the copy was already free.
		// Declared false rather than left to look like an oversight.
		Subsetting:            false,
		PooledEndpoints:       true,
		SharedAddress:         true,
		MaxConcurrentBranches: p.maxBranches,
		// Generous, because it crosses the public internet to a compute that
		// may be starting cold. Tight enough that a hung call fails the test
		// rather than the job.
		ExpectedBranchLatency: 60 * time.Second,
		SupportedVersions:     []int{14, 15, 16, 17},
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

	parent, err := p.client.DefaultBranch(ctx)
	if err != nil {
		return provider.GoldenVersion{}, err
	}

	version := provider.NewGoldenVersionID(p.clock.Now(), spec.RulesHash)
	created := p.clock.Now().UTC()
	candidateName := PrefixCandidate + branchSafe(version)
	candidate, _, err := p.client.CreateBranch(ctx, CreateBranchRequest{
		Name:         candidateName,
		ParentID:     parent.ID,
		WithEndpoint: true,
		Annotation: map[string]string{
			AnnKind:       "golden",
			AnnVersion:    version,
			AnnRulesHash:  spec.RulesHash,
			AnnProvenance: spec.Provenance,
			AnnCreatedAt:  created.Format(time.RFC3339),
		},
	})
	if err != nil {
		p.discard(context.WithoutCancel(ctx), candidate.ID, candidateName, parent.ID)
		return provider.GoldenVersion{}, err
	}

	// Removed unless the refresh gets all the way to the rename. A failed
	// verification that left a branchable copy of unmasked production behind
	// would be the worst possible outcome here.
	published := false
	defer func() {
		if !published && !errors.Is(failed, provider.ErrKeepDatabase) {
			p.discard(context.WithoutCancel(ctx), candidate.ID, candidateName, parent.ID)
		}
	}()

	// Every environment is a branch of this one, so what it opens with matters
	// as much as what it holds.
	if err := p.checkCopy(ctx, candidate.ID, candidateName, parent.ID); err != nil {
		return provider.GoldenVersion{}, err
	}
	if err := p.resetLogin(ctx, candidate.ID); err != nil {
		return provider.GoldenVersion{}, err
	}
	conn, err := p.checkedURI(ctx, candidate.ID, candidateName, "", false)
	if err != nil {
		return provider.GoldenVersion{}, err
	}
	if err := spec.AskToWrite(ctx, conn); err != nil {
		return provider.GoldenVersion{}, err
	}
	if err := p.waitReady(ctx, conn); err != nil {
		return provider.GoldenVersion{}, err
	}
	if err := p.loadSource(ctx, conn, spec); err != nil {
		return provider.GoldenVersion{}, err
	}

	if spec.Mask != nil {
		if err := spec.Mask(ctx, conn); err != nil {
			return provider.GoldenVersion{}, fmt.Errorf("db.neon: mask the golden candidate: %w", err)
		}
	}
	attestation := ""
	if spec.Verify != nil {
		attestation, err = spec.Verify(ctx, conn)
		if err != nil {
			return provider.GoldenVersion{}, fmt.Errorf("db.neon: verify the golden candidate: %w", err)
		}
	}

	if err := p.writeMeta(ctx, conn, version, spec.RulesHash, attestation, created); err != nil {
		return provider.GoldenVersion{}, err
	}

	// The publish. Everything above can fail and leave nothing branchable;
	// after this the version exists.
	if err := p.rename(ctx, candidate.ID, PrefixGolden+branchSafe(version)); err != nil {
		return provider.GoldenVersion{}, err
	}
	published = true

	gv := provider.GoldenVersion{
		ID: version, CreatedAt: created, RulesHash: spec.RulesHash,
		Provenance: spec.Provenance,
		Verified:   spec.Verify != nil, Attestation: attestation, ProviderRef: candidate.ID,
	}
	if fresh, err := p.client.GetBranch(ctx, candidate.ID); err == nil {
		gv.SizeBytes = fresh.LogicalSize
	}
	return gv, nil
}

// ListGoldens returns published versions, newest first.
func (p *Provider) ListGoldens(ctx context.Context) ([]provider.GoldenVersion, error) {
	branches, err := p.client.ListBranches(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]provider.GoldenVersion, 0, len(branches))
	for _, b := range branches {
		if !published(b) {
			continue
		}
		gv := p.goldenFrom(b)
		if !provider.ValidVersion(gv.ID) {
			gv.ID = strings.TrimPrefix(b.Name, PrefixGolden)
		}
		if provider.ValidVersion(gv.ID) {
			out = append(out, gv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

func (p *Provider) goldenFrom(b Branch) provider.GoldenVersion {
	gv := provider.GoldenVersion{
		ID:          b.Annotation[AnnVersion],
		RulesHash:   b.Annotation[AnnRulesHash],
		Provenance:  b.Annotation[AnnProvenance],
		SizeBytes:   b.LogicalSize,
		ProviderRef: b.ID,
		// A branch carries the golden prefix only because a refresh renamed it
		// after verification returned without an error. The attestation itself
		// is in the branch's own database, because it did not exist when the
		// annotation was written and Neon ignores an annotation sent later.
		Verified: true,
	}
	if gv.ID == "" {
		gv.ID = strings.TrimPrefix(b.Name, PrefixGolden)
	}
	if at, err := time.Parse(time.RFC3339, b.Annotation[AnnCreatedAt]); err == nil {
		gv.CreatedAt = at
	} else {
		gv.CreatedAt = b.CreatedAt
	}
	return gv
}

// DestroyGolden removes a version. Removing one that does not exist succeeds.
func (p *Provider) DestroyGolden(ctx context.Context, version string) error {
	branches, err := p.client.ListBranches(ctx)
	if err != nil {
		return err
	}
	golden, ok := findGolden(branches, version)
	if !ok {
		return nil
	}

	// Refused while anything came from it. Neon would refuse the delete too,
	// but with its own message about children, and a coded error naming the
	// count is what the operator can act on.
	referencing := 0
	for _, b := range branches {
		if b.ParentID == golden.ID && strings.HasPrefix(b.Name, PrefixEnv) {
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
	branches, err := p.client.ListBranches(ctx)
	if err != nil {
		return provider.Branch{}, &provider.NotAskedError{Err: err}
	}

	// A refresh changes the version for new environments. A running
	// environment still belongs to the golden it was copied from.
	want := PrefixEnv + branchSafe(envID)
	for _, b := range branches {
		if !envBranch(b, envID) {
			continue
		}
		parent, ok := publishedParent(branches, b.ParentID)
		if !ok {
			return provider.Branch{}, fmt.Errorf("db.neon: environment %q has the wrong parent. Its copy does not come from a published golden. Run af down and then af up", envID)
		}
		if err := p.checkCopy(ctx, b.ID, want, parent.ID); err != nil {
			return provider.Branch{}, err
		}
		from := p.goldenFrom(parent).ID
		if !provider.ValidVersion(from) {
			return provider.Branch{}, fmt.Errorf("db.neon: could not read which golden environment %q came from. Run af down and then af up", envID)
		}
		return provider.Branch{
			EnvID: envID, From: from,
			ProviderRef: b.ID, CreatedAt: b.CreatedAt,
		}, p.ownLogin(ctx, b.ID)
	}

	golden, ok := findGolden(branches, version)
	if !ok {
		// A candidate under this version means the refresh did not finish, so
		// it was never verified. Saying "unverified" rather than "missing"
		// tells the operator which of the two problems they have.
		if _, unpublished := findCandidate(branches, version); unpublished {
			return provider.Branch{}, aferrors.Coded(aferrors.AFMSK001, "version", version)
		}
		return provider.Branch{}, aferrors.Coded(aferrors.AFDB004, "version", version)
	}

	if p.maxBranches > 0 {
		live := countPrefix(branches, PrefixEnv)
		if live >= p.maxBranches {
			return provider.Branch{}, aferrors.Coded(aferrors.AFDB006,
				"limit", strconv.Itoa(p.maxBranches))
		}
	}

	created, _, err := p.client.CreateBranch(ctx, CreateBranchRequest{
		Name:         want,
		ParentID:     golden.ID,
		WithEndpoint: true,
		Annotation: map[string]string{
			AnnKind:      "branch",
			AnnEnvID:     envID,
			AnnFrom:      version,
			AnnCreatedAt: p.clock.Now().UTC().Format(time.RFC3339),
		},
	})
	if err != nil {
		// Neon's own ceiling, which is the real one: the configured limit
		// above is what this provider was told, and the plan is what actually
		// decides. Both arrive as AF-DB-006 so an operator gets one answer.
		if LimitExceeded(err) {
			limit := p.maxBranches
			if limit == 0 {
				limit = countPrefix(branches, PrefixEnv)
			}
			return provider.Branch{}, aferrors.Wrap(err, aferrors.AFDB006,
				"limit", strconv.Itoa(limit))
		}
		// Left in place rather than cleaned up. Inventory reports it, so the
		// leak detector can see it; deleting it here would hide the evidence.
		// Its id goes back with the error when Neon made it, which is how the
		// engine records it beside the failure and af down removes it.
		if created.ID == "" {
			return provider.Branch{}, err
		}
		return provider.Branch{
			EnvID: envID, From: version, ProviderRef: created.ID, New: true,
			CreatedAt: created.CreatedAt,
		}, err
	}

	if err := p.checkCopy(ctx, created.ID, want, golden.ID); err != nil {
		// It exists and is billed, so its id goes back with the error and af down
		// can remove it. A branch that is not this copy is never handed over.
		if errors.Is(err, errNotThisCopy) {
			return provider.Branch{}, err
		}
		return provider.Branch{
			EnvID: envID, From: version, ProviderRef: created.ID, New: true,
			CreatedAt: created.CreatedAt,
		}, err
	}
	// Returned with the branch on a failure, so that teardown can remove it.
	// No connection string is handed out for it: see checkedURI.
	return provider.Branch{
		EnvID: envID, From: version, ProviderRef: created.ID, New: true,
		CreatedAt: created.CreatedAt,
	}, p.giveOwnLogin(ctx, created.ID)
}

// Reset returns a branch to its golden's state, sequences included.
func (p *Provider) Reset(ctx context.Context, b provider.Branch) error {
	branches, err := p.client.ListBranches(ctx)
	if err != nil {
		return err
	}
	golden, ok := findGolden(branches, b.From)
	if !ok {
		return aferrors.Coded(aferrors.AFDB004, "version", b.From)
	}
	if err := p.checkCopy(ctx, b.ProviderRef, PrefixEnv+branchSafe(b.EnvID), golden.ID); err != nil {
		return err
	}
	if err := p.client.RestoreBranch(ctx, b.ProviderRef, golden.ID); err != nil {
		return err
	}
	// Neon does not say what a restore does to passwords, and a golden made by
	// an earlier version still holds the one it was copied with.
	return p.giveOwnLogin(ctx, b.ProviderRef)
}

// Destroy removes a branch. Removing one that is already gone succeeds.
//
// b.CreatedAt is when the caller recorded that it began the branch, and only a branch
// created from then on is removed (provider.FromRecord). Another is named and left.
//
// A branch with no reference is looked for, not assumed absent. The engine
// records a branch's Neon id only once Branch has returned it, so a create
// that failed after Neon made the branch, an af up stopped in between, or
// state from a build that kept no reference leave a branch the caller knows
// only by its environment. Answering nil for those is how af down said it
// removed a branch that was still billed and still held a copy of the
// golden's data. It is found the way Branch finds one for a retry, and when
// Neon cannot be asked the error names the branch to delete by hand.
func (p *Provider) Destroy(ctx context.Context, b provider.Branch) error {
	if b.ProviderRef != "" {
		return p.client.DeleteBranch(ctx, b.ProviderRef)
	}
	if b.EnvID == "" {
		return errors.New("db.neon: the branch to remove carries neither a Neon branch id nor an " +
			"environment, so there is nothing to find it by")
	}
	branches, err := p.client.ListBranches(ctx)
	if err != nil {
		return fmt.Errorf("db.neon: no Neon branch id is recorded for environment %s, and its "+
			"branch could not be looked for, so it may still exist: %w. Run af down again, or "+
			"delete the branch %s of Neon project %s by hand", b.EnvID, err,
			PrefixEnv+branchSafe(b.EnvID), p.client.ProjectID)
	}
	var left []string
	for _, found := range branches {
		if !envBranch(found, b.EnvID) {
			continue
		}
		if !provider.FromRecord(found.CreatedAt, b.CreatedAt) {
			left = append(left, found.Name)
			continue
		}
		if err := p.client.DeleteBranch(ctx, found.ID); err != nil {
			return fmt.Errorf("db.neon: remove the branch %s (%s) of environment %s: %w",
				found.Name, found.ID, b.EnvID, err)
		}
	}
	if len(left) > 0 {
		return &provider.LeftAloneError{Names: left}
	}
	return nil
}

// BranchByRef implements provider.BranchFinder.
func (p *Provider) BranchByRef(ctx context.Context, b provider.Branch, _ string) (provider.BranchState, error) {
	state := provider.BranchState{Account: "the project " + p.client.ProjectID}
	found, err := p.client.GetBranch(ctx, b.ProviderRef)
	if NotFound(err) {
		// A project that this key does not reach gives the same answer. Every project that it
		// does reach has a branch.
		all, err := p.client.ListBranches(ctx)
		if err != nil {
			return state, err
		}
		if len(all) == 0 {
			return state, errors.New("db.neon: the project lists no branch at all")
		}
		i := slices.IndexFunc(all, func(x Branch) bool { return x.ID == b.ProviderRef })
		if i < 0 {
			return state, nil
		}
		found = all[i]
	} else if err != nil {
		return state, err
	}
	if found.ID != b.ProviderRef || found.Name == "" {
		return state, errors.New("db.neon: the answer about the branch " + b.ProviderRef + " cannot be read")
	}
	state.There, state.Name = true, found.Name
	state.Renamed = found.Name != PrefixEnv+branchSafe(b.EnvID)
	state.Main = found.Default || found.Primary || found.ParentID == ""
	return state, nil
}

// DestroySearchesAccount says that Destroy without a Neon branch id deletes
// whatever branch carries the environment's identifier, whoever made it, so the
// engine asks for that only when this checkout began a branch of its own.
func (p *Provider) DestroySearchesAccount() bool { return true }

// ConnString returns a connection string for a branch, as a secret.
func (p *Provider) ConnString(ctx context.Context, b provider.Branch, mode provider.ConnMode) (secrets.Value, error) {
	return p.checkedURI(ctx, b.ProviderRef, PrefixEnv+branchSafe(b.EnvID), b.From, mode == provider.ConnPooled)
}

// Inventory lists everything this provider holds, which the leak detector
// compares against the journal.
func (p *Provider) Inventory(ctx context.Context) ([]provider.Resource, error) {
	branches, err := p.client.ListBranches(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]provider.Resource, 0, len(branches))
	for _, b := range branches {
		kind := ""
		switch {
		case strings.HasPrefix(b.Name, PrefixGolden):
			kind = "golden"
		case strings.HasPrefix(b.Name, PrefixCandidate):
			kind = "candidate"
		case strings.HasPrefix(b.Name, PrefixEnv):
			kind = "branch"
		default:
			// Not ours. A Neon project can hold branches somebody made by
			// hand, and reporting those as leaks is how a leak report becomes
			// something people learn to ignore.
			continue
		}
		out = append(out, provider.Resource{
			Kind:      kind,
			ID:        b.ID,
			EnvID:     b.Annotation[AnnEnvID],
			CreatedAt: b.CreatedAt,
			Labels: map[string]string{
				"name":    b.Name,
				"version": b.Annotation[AnnVersion],
				"from":    b.Annotation[AnnFrom],
				"state":   b.CurrentState,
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
	return provider.Health{
		Reachable: true,
		Latency:   p.clock.Now().Sub(start),
	}, nil
}

// ---------------------------------------------------------------------------
// Internals
// ---------------------------------------------------------------------------

func (p *Provider) waitReady(ctx context.Context, conn secrets.Value) error {
	err := pgcopy.WaitReady(ctx, conn, readyTimeout, p.clock.Now, p.clock.Sleep)
	if err == nil || ctx.Err() != nil {
		return err
	}
	return aferrors.Wrap(err, aferrors.AFDB002, "host", "neon")
}

func (p *Provider) loadSource(ctx context.Context, target secrets.Value, spec provider.GoldenSpec) error {
	if spec.SourceURL.IsZero() || strings.Contains(spec.SourceURL.Reveal(), "@source/") {
		// No real source. A project that has not connected production yet
		// still needs a schema to branch, and the seed is what provides it.
		return pgcopy.Exec(ctx, target, p.seedSQL)
	}
	return pgcopy.Copy(ctx, spec.SourceURL, target)
}

// writeMeta records what was verified, inside the golden itself.
func (p *Provider) writeMeta(ctx context.Context, conn secrets.Value, version, rules, attestation string, at time.Time) error {
	db, err := sql.Open("pgx", conn.Reveal())
	if err != nil {
		return fmt.Errorf("db.neon: open the candidate: %w", err)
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
		return fmt.Errorf("db.neon: create the golden metadata table: %w", err)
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
		return fmt.Errorf("db.neon: record the attestation: %w", err)
	}
	return nil
}

// Attestation reads back what a golden was verified as holding.
//
// Not part of the provider interface, because reading it means waking the
// golden's compute and no caller on the hot path needs it. It is here so that
// the claim in a listing can be checked against the golden itself.
func (p *Provider) Attestation(ctx context.Context, version string) (string, error) {
	branches, err := p.client.ListBranches(ctx)
	if err != nil {
		return "", err
	}
	golden, ok := findGolden(branches, version)
	if !ok {
		return "", aferrors.Coded(aferrors.AFDB004, "version", version)
	}
	conn, err := p.client.ConnectionURI(ctx, golden.ID, p.database, p.role, false)
	if err != nil {
		return "", err
	}
	db, err := sql.Open("pgx", conn.Reveal())
	if err != nil {
		return "", fmt.Errorf("db.neon: open the golden: %w", err)
	}
	defer func() { _ = db.Close() }()

	var attestation string
	err = db.QueryRowContext(ctx,
		`SELECT attestation FROM `+MetaSchema+`.golden WHERE version = $1`, version).Scan(&attestation)
	if err != nil {
		return "", fmt.Errorf("db.neon: read the attestation for %s: %w", version, err)
	}
	return attestation, nil
}

func (p *Provider) rename(ctx context.Context, id, name string) error {
	var env struct {
		Operations []Operation `json:"operations"`
	}
	body := map[string]any{"branch": map[string]string{"name": name}}
	if err := p.client.do(ctx, "PATCH",
		"/projects/"+p.client.ProjectID+"/branches/"+id, body, &env); err != nil {
		return fmt.Errorf("db.neon: publish the golden: %w", err)
	}
	return p.client.Await(ctx, env.Operations)
}

// sweepCandidates removes candidates old enough that they can only be orphans.
func (p *Provider) sweepCandidates(ctx context.Context) {
	branches, err := p.client.ListBranches(ctx)
	if err != nil {
		return
	}
	cutoff := p.clock.Now().Add(-candidateMaxAge)
	for _, b := range branches {
		if !ours(b) || !strings.HasPrefix(b.Name, PrefixCandidate) {
			continue
		}
		if b.CreatedAt.After(cutoff) {
			continue
		}
		_ = p.client.DeleteBranch(ctx, b.ID)
	}
}

// envBranch reports whether b is the branch made for envID.
//
// By the annotation, which holds the identifier exactly, and not by the name,
// which holds it folded: two environments whose identifiers differ only in a
// character branchSafe folds would otherwise each take the other's branch, and
// Destroy would remove another environment's database.
func envBranch(b Branch, envID string) bool {
	return strings.HasPrefix(b.Name, PrefixEnv) && b.Annotation[AnnEnvID] == envID
}

func findGolden(branches []Branch, version string) (Branch, bool) {
	for _, b := range branches {
		if !published(b) {
			continue
		}
		if b.Annotation[AnnVersion] == version || b.Name == PrefixGolden+branchSafe(version) {
			return b, true
		}
	}
	return Branch{}, false
}

func findCandidate(branches []Branch, version string) (Branch, bool) {
	for _, b := range branches {
		if !strings.HasPrefix(b.Name, PrefixCandidate) {
			continue
		}
		if b.Annotation[AnnVersion] == version || b.Name == PrefixCandidate+branchSafe(version) {
			return b, true
		}
	}
	return Branch{}, false
}

// branchSafe turns an identifier into something Neon accepts as a branch name
// and a human can still read. The exact value is kept in the annotation, so
// this only has to be stable and unambiguous, not reversible.
func branchSafe(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func joinInts(vs []int) string {
	parts := make([]string, len(vs))
	for i, v := range vs {
		parts[i] = strconv.Itoa(v)
	}
	return strings.Join(parts, ", ")
}

func countPrefix(branches []Branch, prefix string) int {
	n := 0
	for _, b := range branches {
		if strings.HasPrefix(b.Name, prefix) {
			n++
		}
	}
	return n
}
