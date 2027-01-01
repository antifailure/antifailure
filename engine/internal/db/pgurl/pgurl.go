// Package pgurl is the database provider for a Postgres nobody wrote a
// provider for.
//
// Every other provider in this repository is a provider for one product:
// Neon's branches, Supabase's branches, the Database Lab Engine's clones, a
// Docker daemon's images. That leaves out most of the Postgres in the world.
// A self hosted cluster, a machine at Hetzner or Scaleway or OVH, a managed
// Postgres whose vendor has no provider here, an internal server behind a
// bastion: none of them can be a source today, and all of them are reachable
// by URL.
//
// So this provider knows nothing about any product. It needs two connection
// strings and a role that may create databases:
//
//   - the SOURCE, which the engine already resolves from
//     database.source_url_env, read once per refresh and never stored.
//   - the HOST SERVER, named by database.api_key_env, which is where the
//     goldens and the branches live. It is not the source, and it should not
//     be the production server: this provider creates a database per golden
//     and a database per environment on it.
//
// The model is the one Postgres itself provides. A golden is a database,
// filled from the source through pgcopy, masked, verified, and then marked
// IS_TEMPLATE. A branch is CREATE DATABASE ... TEMPLATE, which is a server
// side file copy, so a branch is a real, separate database that shares nothing
// with the golden. Two properties follow and both are declared rather than
// implied: branching is NOT copy on write, so branch time grows with the
// database, and a template cannot be dropped while it is a template, so a
// golden cannot be removed by accident by anything that does not first ask
// this provider to unmark it.
//
// Nothing here is dropped or renamed on the strength of its name alone. Every
// database this provider creates carries a JSON marker in its comment, and
// every destructive path reads that marker first. The failure that rule exists
// for is a user whose own database happens to be called af_g_something: a
// provider that trusted the prefix would drop it during a routine garbage
// collection and the person would have no way to know what had done it.
package pgurl

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the pgx driver

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/db/managed"
	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// The database name prefixes this provider owns, one per kind of thing it
// makes.
//
// Short on purpose. A Postgres identifier is 63 bytes and an environment
// identifier is not this package's to shorten, so every byte spent on a prefix
// is a byte an environment name cannot have.
const (
	goldenPrefix    = "af_g_"
	branchPrefix    = "af_b_"
	candidatePrefix = "af_c_"
)

// marker is the value of the "antifailure" key in the comment JSON. It is what
// separates a database this provider made from one that merely shares a name.
const marker = "pgurl"

// candidateAge is how old a candidate has to be before it can only be an
// orphan. A refresh that is still running holds one for as long as the copy
// takes, which on a large database is far more than a few minutes, so this is
// deliberately generous: removing a candidate another process is filling would
// turn one slow refresh into a corrupt one.
const candidateAge = 6 * time.Hour

// readyTimeout bounds the wait for a database to answer.
const readyTimeout = 2 * time.Minute

// meta is what this provider records in a database's comment.
//
// The comment is the only place a provider like this one can keep metadata: it
// survives the process, it is shared catalog state so every connection sees
// it, and it costs no table in anybody's schema. The Docker provider uses
// image labels for exactly the same reason and the fields are the same fields.
type meta struct {
	// Antifailure carries the marker. A comment without it is somebody else's.
	Antifailure string `json:"antifailure"`
	// Kind is golden, branch or candidate.
	Kind string `json:"kind"`
	// Version is the golden version identifier: its own for a golden, the one
	// it came from for a branch.
	Version string `json:"version,omitempty"`
	// EnvID is the environment a branch belongs to.
	EnvID string `json:"env,omitempty"`
	// Rules identifies the masking rules that produced a golden.
	Rules string `json:"rules,omitempty"`
	// Provenance identifies the project the golden was made for.
	Provenance string `json:"provenance,omitempty"`
	// Seal authenticates the verifier's report and the database it belongs to.
	Seal        string `json:"seal,omitempty"`
	Attestation string `json:"attestation,omitempty"`
	// Login is the role a branch is opened with, written when that role owns
	// everything in it. Empty on a branch that is opened with the admin login.
	Login string `json:"login,omitempty"`
	// Pending marks a branch whose login is still being made.
	Pending bool `json:"pending,omitempty"`
	// CreatedAt is when the resource was published.
	CreatedAt time.Time `json:"created"`
	// Labels say which checkout made a branch. See dockerutil.Owner.
	Labels map[string]string `json:"labels,omitempty"`
}

// Provider is the database provider for any reachable Postgres.
type Provider struct {
	owner    *dockerutil.Owner
	loginKey func() []byte
	register func(string) bool
	progress func(string)
	// admin is the connection string of the host server, pointing at the
	// database CREATE DATABASE and DROP DATABASE are issued from.
	admin secrets.Value
	// variable is the name of the manifest named variable admin came from, so
	// that a refusal can say which one to fix rather than describing it.
	variable string
	// hostport is the host and port, with no credential in it, for messages.
	hostport string
	// major is the host server's Postgres major, read from the server rather
	// than taken from the manifest. This provider cannot choose a version: a
	// golden here is a database on that server, so the server's version is the
	// only version there is.
	major int
	// superuser and mayCreateRole are what the admin login may do.
	superuser, mayCreateRole bool
	// seedSQL fills a candidate when there is no source, which is a project
	// that has not connected production yet.
	seedSQL string
	// maxBranches is the ceiling the manifest declared. Zero means the
	// provider imposes none, which is honest: the limits on this server are
	// disk and max_connections, and both surface as the server's own errors.
	maxBranches int
	clock       clock.Clock
}

// Options configure the provider.
type Options struct {
	Register func(string) bool
	// AdminURL is the host server's connection string. Required.
	AdminURL secrets.Value
	// Variable names the environment variable AdminURL was read from.
	Variable string
	// SeedSQL initialises a golden candidate when no source is configured.
	SeedSQL string
	// MaxBranches is the concurrent branch ceiling, or zero for none.
	MaxBranches int
	// Clock is the time source.
	Clock clock.Clock
	// Owner is the checkout that af works for. It is written on every branch.
	Owner *dockerutil.Owner
}

// New checks connectivity and CREATEDB before the refresh reads production.
func New(ctx context.Context, opts Options) (*Provider, error) {
	if opts.Clock == nil {
		opts.Clock = clock.New()
	}
	variable := opts.Variable
	if variable == "" {
		variable = DefaultVariable
	}
	if opts.AdminURL.IsZero() {
		return nil, aferrors.Coded(aferrors.AFSEC001, "names", variable, "sources", "the manifest")
	}
	admin, hostport, err := normalize(opts.AdminURL, variable)
	if err != nil {
		return nil, err
	}

	p := &Provider{
		register: opts.Register, admin: admin, variable: variable, hostport: hostport,
		seedSQL: opts.SeedSQL, maxBranches: opts.MaxBranches, clock: opts.Clock, owner: opts.Owner,
	}
	p.loginKey = sync.OnceValue(p.deriveLoginKey)

	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	db, err := p.open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	var versionNum int
	var role string
	var mayCreate, superuser, mayCreateRole bool
	err = db.QueryRowContext(probeCtx, `
		SELECT current_setting('server_version_num')::int,
		       current_user,
		       (SELECT rolcreatedb OR rolsuper FROM pg_catalog.pg_roles WHERE rolname = current_user),
		       (SELECT rolsuper FROM pg_catalog.pg_roles WHERE rolname = current_user),
		       (SELECT rolcreaterole OR rolsuper FROM pg_catalog.pg_roles WHERE rolname = current_user)`,
	).Scan(&versionNum, &role, &mayCreate, &superuser, &mayCreateRole)
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFDB034,
			"variable", variable, "host", hostport, "detail", shortError(err))
	}
	if !mayCreate {
		// Refused here rather than at the first CREATE DATABASE. This provider
		// makes one database per golden and one per environment, so a role
		// without CREATEDB cannot do any part of its job, and saying so before
		// anything reads production is the difference between a sentence and a
		// wasted dump.
		return nil, refuseCreateDB(role, hostport, variable)
	}
	p.major = versionNum / 10000
	p.superuser, p.mayCreateRole = superuser, mayCreateRole
	return p, nil
}

// recognize names the vendor a host belongs to. It is a variable so that a test
// can drive New against a local Postgres and still reach the vendor branch: no
// local server answers to a vendor's hostname, and without this the only proof
// that New reaches AF-DB-037 would be a test of refuseCreateDB on its own, which
// stays green if New stops calling it.
var recognize = managed.Recognize

// refuseCreateDB is the refusal for a host server whose role may not create
// databases, and it is two refusals because the remedy is not the same one.
//
// AF-DB-035 says "Run: ALTER ROLE {role} CREATEDB", which is the right answer
// on a server you administer and is IMPOSSIBLE on most of the managed Postgres
// this engine gets pointed at. Heroku Postgres provisions one database per add
// on and hands out no superuser, so there is no role that could run that
// statement; a Tiger Cloud service holds exactly one database and says so in
// its own troubleshooting page. Printing an instruction the reader cannot carry
// out is worse than printing nothing, because it costs them the time to try it
// before they conclude the tool is wrong about their vendor.
//
// The second refusal is only reached for a vendor whose OWN documentation says
// the grant is unavailable, and it quotes where that was read. A vendor this
// repository has not checked, or has checked and found silent, gets the general
// message: an unverified guess dressed as a vendor specific answer would be the
// same defect in the other direction.
//
// What it does NOT do is refuse before trying. The role probe above is
// empirical and this function only decides how to describe a refusal the server
// itself just made, so a vendor that starts granting CREATEDB tomorrow is
// simply never refused and never reads either message.
func refuseCreateDB(role, hostport, variable string) error {
	if v, ok := recognize(hostport); ok && v.HostServer.Answer == managed.No {
		return aferrors.Coded(aferrors.AFDB037,
			"role", role,
			"host", hostport,
			"variable", variable,
			"vendor", v.Display,
			"reason", v.HostServer.Reason,
			"citation", v.HostServer.Citation.URL+", read on "+v.HostServer.Citation.Retrieved)
	}
	return aferrors.Coded(aferrors.AFDB035,
		"role", role, "host", hostport, "variable", variable)
}

// DefaultVariable is the variable this provider reads when the manifest names
// none. It holds the host server's connection string, not an API key: for this
// provider the URL is the credential, which is why it is named rather than
// written into a manifest that gets committed.
const DefaultVariable = "PGURL_ADMIN_URL"

// Name identifies the provider, and is what appears in a manifest.
func (p *Provider) Name() string { return "pgurl" }

// ReportProgressTo sends cleanup notes to the engine's progress sink.
func (p *Provider) ReportProgressTo(report func(string)) { p.progress = report }

// Capabilities describes what this provider can do.
//
// Two of these are the honest answers rather than the flattering ones.
//
// CopyOnWrite is FALSE. CREATE DATABASE ... TEMPLATE copies the files, so
// branch time grows with the database: seconds for a small one and minutes for
// a large one. Declaring it true would make the conformance suite skip nothing
// and would make every published branch time a lie by a factor that grows with
// the customer.
//
// SupportedVersions is the ONE version the host server runs, read from the
// server. A provider that listed every major it had heard of would accept a
// manifest asking for Postgres 18, build the golden on a Postgres 16 server,
// and hand the application a database whose behaviour differs from production
// in ways that only appear under load.
func (p *Provider) Capabilities() provider.Caps {
	return provider.Caps{
		Branching: true,
		// Reset drops the branch and recreates it from the same template, so
		// it is exact rather than approximate: sequences, statistics and the
		// visibility map all come back, because they are file copies of the
		// golden's.
		Reset:           true,
		CopyOnWrite:     false,
		ProviderMasking: false,
		PooledEndpoints: false,
		// A candidate here is an empty database this provider creates, so a
		// subset can be loaded into it instead of the whole source.
		Subsetting:            true,
		MaxConcurrentBranches: p.maxBranches,
		// What branching the conformance dataset costs, which is the dataset
		// the field is defined against. It is not a claim about a customer's
		// database: that number is proportional to size and is published per
		// gigabyte in the benchmark report instead.
		ExpectedBranchLatency: 10 * time.Second,
		SupportedVersions:     []int{p.major},
	}
}

// Close has no work because each operation closes its own connections.
func (p *Provider) Close() error { return nil }

// RefreshGolden loads, masks and verifies a candidate before publishing it.
func (p *Provider) RefreshGolden(ctx context.Context, spec provider.GoldenSpec) (_ provider.GoldenVersion, failed error) {
	if !p.Capabilities().Supports(spec.Version) {
		return provider.GoldenVersion{}, aferrors.Coded(aferrors.AFDB003,
			"found", strconv.Itoa(spec.Version), "supported", strconv.Itoa(p.major))
	}

	if p.password() == "" {
		return provider.GoldenVersion{}, fmt.Errorf("db.pgurl: %s needs a password to authenticate goldens. Set one and run af golden refresh", p.variable)
	}
	p.sweepCandidates(ctx)
	if err := p.sweepLogins(ctx); err != nil {
		if !errors.Is(err, errUnprovenRole) {
			return provider.GoldenVersion{}, err
		}
		if p.progress != nil {
			p.progress(err.Error())
		}
	}
	guard, err := p.open()
	if err != nil {
		return provider.GoldenVersion{}, err
	}
	defer func() { _ = guard.Close() }()
	if _, err = guard.ExecContext(ctx, "SELECT pg_advisory_lock_shared(17181001,1)"); err != nil {
		return provider.GoldenVersion{}, err
	}

	candidate := fmt.Sprintf("%s%d", candidatePrefix, clock.Stamp(p.clock))
	if err := p.createDatabase(ctx, candidate, "", meta{Antifailure: marker, Kind: "candidate", CreatedAt: p.clock.Now().UTC()}); err != nil {
		return provider.GoldenVersion{}, err
	}
	// The candidate goes whatever happens. A failed refresh that leaves a
	// database holding a copy of production on somebody's server is worse than
	// any error this function can return.
	published := false
	defer func() {
		if !published && !errors.Is(failed, provider.ErrKeepDatabase) {
			_ = p.dropDatabase(context.WithoutCancel(ctx), candidate)
		}
	}()

	conn := p.urlFor(candidate)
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
			return provider.GoldenVersion{}, fmt.Errorf("db.pgurl: mask the golden candidate: %w", err)
		}
	}
	attestation := ""
	if spec.Verify != nil {
		var err error
		attestation, err = spec.Verify(ctx, conn)
		if err != nil {
			// Nothing is published. The deferred drop removes the candidate,
			// so a failed verification leaves nothing anybody could branch.
			return provider.GoldenVersion{}, fmt.Errorf("db.pgurl: verify the golden candidate: %w", err)
		}
	}

	version := provider.NewGoldenVersionID(p.clock.Now(), spec.RulesHash)
	created := p.clock.Now().UTC()
	// The comment is written BEFORE the rename, so that the crash window holds
	// a candidate carrying a golden's metadata rather than a golden carrying a
	// candidate's. The first is swept; the second would be invisible to the
	// listing and invisible to the sweep, which is a leaked copy of production
	// that nothing ever removes.
	r, found, err := p.lookup(ctx, candidate)
	if err != nil {
		return provider.GoldenVersion{}, err
	}
	if !found {
		return provider.GoldenVersion{}, fmt.Errorf("db.pgurl: candidate disappeared before publication")
	}
	record := meta{
		Antifailure: marker, Kind: "golden", Version: version,
		Rules: spec.RulesHash, Provenance: spec.Provenance,
		Attestation: attestation, CreatedAt: created,
	}
	record.Seal = p.goldenSeal(r.oid, record)
	if spec.Verify != nil && record.Seal == "" {
		return provider.GoldenVersion{}, aferrors.Coded(aferrors.AFMSK001, "version", version, "detail", "the verifier returned no usable attestation")
	}
	if err := p.comment(ctx, candidate, record); err != nil {
		return provider.GoldenVersion{}, err
	}
	name := goldenPrefix + version
	if err := p.terminate(ctx, candidate); err != nil {
		return provider.GoldenVersion{}, err
	}
	if err := p.exec(ctx, fmt.Sprintf("ALTER DATABASE %s RENAME TO %s",
		quoteIdent(candidate), quoteIdent(name))); err != nil {
		return provider.GoldenVersion{}, fmt.Errorf("db.pgurl: publish the golden: %w", err)
	}
	published = true
	// IS_TEMPLATE is what makes the golden branchable by a role that does not
	// own it, and it is also the accidental drop guard: Postgres refuses to
	// drop a template database, so DestroyGolden has to unmark one on purpose
	// before it can remove it. ALLOW_CONNECTIONS false is the other half: a
	// golden nobody can connect to cannot drift from what was verified, and
	// CREATE DATABASE ... TEMPLATE refuses while any session is connected to
	// the template, so a stray psql would otherwise break every branch on the
	// machine until somebody found it.
	for _, stmt := range []string{
		fmt.Sprintf("ALTER DATABASE %s ALLOW_CONNECTIONS false", quoteIdent(name)),
		fmt.Sprintf("ALTER DATABASE %s IS_TEMPLATE true", quoteIdent(name)),
	} {
		if err := p.exec(ctx, stmt); err != nil {
			return provider.GoldenVersion{}, fmt.Errorf("db.pgurl: seal the golden: %w", err)
		}
	}

	gv := provider.GoldenVersion{
		ID: version, CreatedAt: created, RulesHash: spec.RulesHash,
		Provenance: spec.Provenance, Verified: record.Seal != "",
		Attestation: attestation, ProviderRef: name,
	}
	gv.SizeBytes = p.sizeOf(ctx, name)
	return gv, nil
}

// loadSource fills a candidate from the source, or from the seed when there is
// no source.
//
// The @source/ test is the same one the Docker provider makes and it is here
// for the same reason: the conformance suite hands every provider a source URL
// that does not resolve, because what it is testing is the provider and not
// pg_dump.
func (p *Provider) loadSource(ctx context.Context, target secrets.Value, spec provider.GoldenSpec) error {
	fake := spec.SourceURL.IsZero() || strings.Contains(spec.SourceURL.Reveal(), "@source/")
	if spec.Load != nil && !fake {
		// The engine is loading this one, because the manifest asked for a
		// slice rather than the whole database. This provider's job was to
		// produce the empty candidate, which it has.
		return spec.Load(ctx, spec.SourceURL, target)
	}
	if fake {
		return pgcopy.Exec(ctx, target, p.seedSQL)
	}
	return pgcopy.Copy(ctx, spec.SourceURL, target)
}

// Sweep only when no refresh is active. A slow refresh can outlive the
// age threshold. Keep the exclusive lock until all drops have finished.
func (p *Provider) sweepCandidates(ctx context.Context) {
	db, err := p.open()
	if err != nil {
		return
	}
	defer func() { _ = db.Close() }()
	var exclusive bool
	if err := db.QueryRowContext(ctx, "SELECT pg_try_advisory_lock(17181001,1)").Scan(&exclusive); err != nil || !exclusive {
		return
	}
	names, err := texts(ctx, db, `SELECT datname FROM pg_database WHERE NOT datallowconn AND datname ~ '^af_c_[0-9]+_[a-f0-9]{32}$'`)
	if err == nil {
		for _, stage := range names {
			name, _, _ := strings.Cut(strings.TrimPrefix(stage, candidatePrefix), "_")
			ns, e := strconv.ParseInt(name, 10, 64)
			if e == nil && time.Unix(0, ns).Before(p.clock.Now().Add(-candidateAge)) && stage == p.stageName(candidatePrefix+name) {
				_ = p.removeStage(ctx, stage)
			}
		}
	}
	rows, err := p.list(ctx, candidatePrefix)
	if err != nil {
		return
	}
	cutoff := p.clock.Now().Add(-candidateAge)
	// Verification branches have their own reserved environment names.
	// A slow scan may still be connected after the age cutoff.
	checks, err := p.list(ctx, branchPrefix+"verify_")
	if err == nil {
		for _, r := range checks {
			if r.meta.Kind != "branch" || !strings.HasPrefix(r.meta.EnvID, "verify/") || r.meta.CreatedAt.IsZero() || !r.meta.CreatedAt.Before(cutoff) {
				continue
			}
			var idle bool
			if err := db.QueryRowContext(ctx, "SELECT NOT EXISTS(SELECT FROM pg_stat_activity WHERE datname=$1)", r.name).Scan(&idle); err == nil && idle {
				_ = p.dropDatabase(ctx, r.name)
			}
		}
	}
	for _, r := range rows {
		if r.meta.CreatedAt.IsZero() || r.meta.CreatedAt.Before(cutoff) {
			_ = p.dropDatabase(ctx, r.name)
		}
	}
}

// ListGoldens returns published versions, newest first.
func (p *Provider) ListGoldens(ctx context.Context) ([]provider.GoldenVersion, error) {
	rows, err := p.list(ctx, goldenPrefix)
	if err != nil {
		return nil, err
	}
	out := make([]provider.GoldenVersion, 0, len(rows))
	for _, r := range rows {
		if r.meta.Kind != "golden" || r.name != goldenPrefix+r.meta.Version {
			// Ignore unfinished publications.
			continue
		}
		verified, reason := p.sealStatus(r)
		out = append(out, provider.GoldenVersion{
			ID: r.meta.Version, CreatedAt: r.meta.CreatedAt, SizeBytes: r.size,
			RulesHash: r.meta.Rules, Provenance: r.meta.Provenance,
			Attestation: r.meta.Attestation, Verified: verified, RefreshReason: reason,
			SealUnknown: !verified && (r.meta.Seal != "" || r.meta.Attestation != ""),
			ProviderRef: r.name,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// DestroyGolden removes a version, refusing one a branch still depends on.
func (p *Provider) DestroyGolden(ctx context.Context, version string) error {
	name := goldenPrefix + version
	row, found, err := p.lookup(ctx, name)
	if err != nil {
		return err
	}
	if !found {
		// Removing something already gone succeeds, because retention runs
		// again after a partial failure and a second pass must not fail on
		// what the first one removed.
		return nil
	}
	branches, err := p.list(ctx, branchPrefix)
	if err != nil {
		return err
	}
	count := 0
	for _, b := range branches {
		if b.meta.Version == version {
			count++
		}
	}
	if count > 0 {
		// Dropping it would take the branch's data with it, because a branch
		// is a copy and not a reference. Postgres would refuse anyway once the
		// template is in use, but a coded refusal names the environments and
		// the daemon's would not.
		return aferrors.Coded(aferrors.AFDB005,
			"version", version, "count", strconv.Itoa(count))
	}
	_ = row
	return p.dropDatabase(ctx, name)
}

// Branch creates a database for an environment from a golden version.
func (p *Provider) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	name, err := branchName(envID)
	if err != nil {
		return provider.Branch{}, err
	}

	// Idempotency first. A retry after a timeout must find the branch this
	// call may already have created, or the first attempt's database becomes
	// an orphan nobody has an identifier for.
	if row, found, lookupErr := p.lookup(ctx, name); lookupErr != nil {
		return provider.Branch{}, lookupErr
	} else if found {
		if row.meta.Antifailure != marker || row.meta.Kind != "branch" || row.meta.EnvID != envID {
			return provider.Branch{}, p.notOurs(name)
		}
		from := row.meta.Version
		if from == "" {
			from = version
		}
		if row.meta.Login == "" && row.meta.Pending {
			// The run that made it died before its login was ready, and nobody
			// was given its address.
			if err := p.finishBranch(ctx, name, row.meta); err != nil {
				return provider.Branch{EnvID: envID, From: from, ProviderRef: name, CreatedAt: row.meta.CreatedAt}, err
			}
		}
		return provider.Branch{
			EnvID: envID, From: from, ProviderRef: name, CreatedAt: row.meta.CreatedAt,
		}, nil
	}

	golden := goldenPrefix + version
	row, found, err := p.lookup(ctx, golden)
	if err != nil {
		return provider.Branch{}, err
	}
	if !found || row.meta.Kind != "golden" || row.meta.Antifailure != marker {
		return provider.Branch{}, fmt.Errorf("%w Available: %s",
			aferrors.Coded(aferrors.AFDB004, "version", version), p.describeGoldens(ctx))
	}
	if valid, reason := p.sealStatus(row); !valid {
		return provider.Branch{}, RefreshRequired(version, reason)
	}

	if p.maxBranches > 0 {
		existing, listErr := p.list(ctx, branchPrefix)
		if listErr != nil {
			return provider.Branch{}, listErr
		}
		if len(existing) >= p.maxBranches {
			return provider.Branch{}, aferrors.Coded(aferrors.AFDB006,
				"limit", strconv.Itoa(p.maxBranches))
		}
	}

	if why := p.noLogin(); why != "" {
		return provider.Branch{}, fmt.Errorf("db.pgurl: %s", why)
	}
	if err := p.closeOlder(ctx); err != nil {
		return provider.Branch{}, err
	}
	// Somebody who deletes a database by hand leaves its login, which is proven to be of that
	// database and would not be taken for the new one's.
	if err := p.dropRole(ctx, name); err != nil && !errors.Is(err, errUnprovenRole) {
		return provider.Branch{}, err
	}
	created := p.clock.Now().UTC()
	record := meta{
		Antifailure: marker, Kind: "branch", Version: version,
		EnvID: envID, CreatedAt: created, Pending: true, Labels: p.owner.Mark(map[string]string{}),
	}
	err = p.createDatabase(ctx, name, golden, record)
	if err == nil {
		err = p.finishBranch(ctx, name, record)
	}
	if err != nil {
		// The database exists and the caller is told what it is called, so
		// teardown can remove it. Returning only the error would leave a
		// database nothing names.
		return provider.Branch{EnvID: envID, From: version, ProviderRef: name, CreatedAt: created, New: true}, err
	}
	return provider.Branch{EnvID: envID, From: version, ProviderRef: name, CreatedAt: created, New: true}, nil
}

// finishBranch gives a branch its login and writes that down. The record comes
// last, so a login in it is one that works.
func (p *Provider) finishBranch(ctx context.Context, name string, record meta) error {
	if why := p.noLogin(); why != "" {
		return fmt.Errorf("db.pgurl: %s", why)
	}
	if err := p.giveLogin(ctx, name); err != nil {
		return err
	}
	record.Login, record.Pending = name, false
	return p.comment(ctx, name, record)
}

// Reset returns a branch to its golden state.
//
// Drop and recreate from the same template rather than replaying a dump, which
// makes the result exact: the sequences come back, because they are part of
// the files being copied. A reset that rewinds rows but not sequences produces
// a primary key collision on the next insert, which surfaces as an application
// bug nobody can reproduce.
func (p *Provider) Reset(ctx context.Context, b provider.Branch) error {
	if b.From == "" {
		return fmt.Errorf("db.pgurl: the branch does not record which golden it came from")
	}
	r, found, err := p.lookup(ctx, goldenPrefix+b.From)
	if err != nil {
		return err
	}
	if valid, _ := p.sealStatus(r); !found || !valid {
		return fmt.Errorf("db.pgurl: cannot reset from this golden. Run af golden refresh, then af down and af up")
	}
	if err := p.Destroy(ctx, b); err != nil {
		return err
	}
	_, err = p.Branch(ctx, b.From, b.EnvID)
	return err
}

// CheckBranch reports whether an environment has a branch here, and refuses one that
// this checkout did not make. The server is shared, and the name of a branch is made from
// the environment's, which two checkouts can have in common.
func (p *Provider) CheckBranch(ctx context.Context, envID string) (bool, error) {
	name, err := branchName(envID)
	if err != nil {
		return false, err
	}
	r, found, err := p.lookup(ctx, name)
	if err != nil || !found {
		return false, err
	}
	return true, p.refuse(ctx, r)
}

// refuse is the answer to who made a branch, from the record on it.
func (p *Provider) refuse(ctx context.Context, r row) error {
	if r.meta.Antifailure != marker || r.meta.Kind != "branch" {
		return p.notOurs(r.name)
	}
	return p.owner.CheckShared(ctx, r.meta.Labels, "the database "+r.name)
}

// Sessions counts the connections to an environment's branch. The server's own cleanup
// also has one at times, and is nobody: it has no user. A login without the right to read
// other sessions is not told what kind they are, so each one with a user counts.
func (p *Provider) Sessions(ctx context.Context, envID string) (n int, err error) {
	name, err := branchName(envID)
	if err != nil {
		return 0, err
	}
	db, err := p.open()
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }()
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pg_catalog.pg_stat_activity WHERE datname = $1 AND (backend_type = 'client backend' OR backend_type IS NULL AND usesysid IS NOT NULL)", name).Scan(&n); err != nil {
		return 0, p.wrap(err, "count the sessions on "+name)
	}
	return n, nil
}

// Destroy removes a branch. Removing one that is already gone succeeds. One that this
// checkout cannot prove it made stays, and the error says whose it is: every removal goes
// through here, and all of them only have a name, which another checkout can share.
func (p *Provider) Destroy(ctx context.Context, b provider.Branch) error {
	names := map[string]bool{}
	if b.ProviderRef != "" {
		names[b.ProviderRef] = true
	}
	if b.EnvID != "" {
		// The derived name as well as the recorded one. They are the same
		// today, and the recorded one is what a journal written by an older
		// build carries; teardown that silently missed one would leave a copy
		// of production on the server for ever.
		derived, err := branchName(b.EnvID)
		if err != nil {
			return err
		}
		names[derived] = true
	}
	if len(names) == 0 {
		return fmt.Errorf("db.pgurl: the branch has neither an identifier nor an environment")
	}
	var refused error
	for name := range names {
		var no error
		err := askAgain(changedMeanwhile, func() error {
			return p.dropDatabaseOnce(ctx, name, func(r row) error {
				no = p.refuse(ctx, r)
				return no
			})
		})
		if err != nil && no == nil {
			return err
		}
		refused = errors.Join(refused, no)
	}
	return refused
}

// ConnString returns a connection string for a branch.
func (p *Provider) ConnString(ctx context.Context, b provider.Branch, mode provider.ConnMode) (secrets.Value, error) {
	if mode == provider.ConnPooled {
		// Declaring a capability this provider does not have would make the
		// conformance suite pass a behavior it should skip. A pooler in front
		// of this server is the operator's to run and this provider would be
		// guessing at its address.
		return secrets.Value{}, provider.ErrUnsupported
	}
	name := b.ProviderRef
	if name == "" {
		if b.EnvID == "" {
			return secrets.Value{}, aferrors.Coded(aferrors.AFDB014, "env", b.EnvID)
		}
		derived, err := branchName(b.EnvID)
		if err != nil {
			return secrets.Value{}, err
		}
		name = derived
	}
	r, found, err := p.lookup(ctx, name)
	if err != nil {
		return secrets.Value{}, err
	}
	if !found {
		// Which of the two this is depends on what was asked for, and getting
		// it wrong sends somebody to the wrong command: a missing branch is
		// answered by af up, a missing golden by af golden refresh.
		if b.From == "" {
			return secrets.Value{}, aferrors.Coded(aferrors.AFDB014, "env", b.EnvID)
		}
		return secrets.Value{}, aferrors.Coded(aferrors.AFDB004, "version", b.From)
	}
	if r.meta.Pending {
		return secrets.Value{}, fmt.Errorf("db.pgurl: the login of %s is not ready. Run af up again", name)
	}
	if r.meta.Kind != "branch" || r.meta.Antifailure != marker || (b.EnvID != "" && b.EnvID != r.meta.EnvID) || !strings.HasPrefix(name, branchPrefix) {
		return secrets.Value{}, p.notOurs(name)
	}
	if why := p.noLogin(); why != "" {
		return secrets.Value{}, fmt.Errorf("db.pgurl: %s", why)
	}
	if r.meta.Login == "" {
		return secrets.Value{}, fmt.Errorf("db.pgurl: this copy was made before copies had a login of their own. Run af down and af up")
	}
	if r.meta.Login != name {
		return secrets.Value{}, p.notOurs(name)
	}
	db, err := p.open()
	if err != nil {
		return secrets.Value{}, err
	}
	defer func() { _ = db.Close() }()
	if err := auditLogin(ctx, db, name, true); err != nil {
		return secrets.Value{}, err
	}
	nonce, _, err := p.roleRecord(ctx, db, name)
	if err != nil {
		return secrets.Value{}, err
	}
	if nonce == "" {
		return secrets.Value{}, p.notOurs(name)
	}
	u, err := url.Parse(p.urlFor(name).Reveal())
	if err != nil {
		return secrets.Value{}, err
	}
	// sslcert and sslkey name files on the operator's machine. A server
	// may require a certificate alongside the copy's own password.
	u.User = url.UserPassword(name, p.loginPassword(name+":"+nonce))
	return secrets.NewFrom(u.String(), "pgurl"), nil
}

// Inventory lists everything this provider currently holds.
//
// By marker rather than by name. A database that merely looks like ours is not
// reported, because the leak detector's output is a list of things somebody is
// about to delete.
func (p *Provider) Inventory(ctx context.Context) ([]provider.Resource, error) {
	var out []provider.Resource
	for _, prefix := range []string{goldenPrefix, branchPrefix, candidatePrefix} {
		rows, err := p.list(ctx, prefix)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			out = append(out, provider.Resource{
				Kind:      "database/" + r.meta.Kind,
				ID:        r.name,
				EnvID:     r.meta.EnvID,
				CreatedAt: r.meta.CreatedAt,
				Labels: map[string]string{
					"version": r.meta.Version,
					"golden":  r.meta.Version,
					"size":    strconv.FormatInt(r.size, 10),
					"host":    p.hostport,
				},
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Health reports whether a branch is reachable.
//
// Gone is an answer rather than a fault: teardown asks for health, and a
// provider that errors on a branch it has just removed makes a successful
// teardown look like a failure.
func (p *Provider) Health(ctx context.Context, b provider.Branch) (provider.Health, error) {
	start := p.clock.Now()
	conn, err := p.ConnString(ctx, b, provider.ConnDirect)
	if err != nil {
		detail := err.Error()
		if errors.Is(err, aferrors.Coded(aferrors.AFDB014)) || errors.Is(err, aferrors.Coded(aferrors.AFDB004)) {
			detail = "the branch database does not exist"
		}
		return provider.Health{Reachable: false, Detail: detail}, nil
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pgcopy.Ping(pingCtx, conn); err != nil {
		return provider.Health{Reachable: false, Detail: shortError(err)}, nil
	}
	return provider.Health{
		Reachable: true, Detail: "accepting connections", Latency: p.clock.Since(start),
	}, nil
}

// row is one database this provider found on the server.
type row struct {
	oid    uint32
	sealed bool
	name   string
	size   int64
	meta   meta
}

// list returns the databases with a prefix that carry this provider's marker.
//
// A database that somebody drops while this reads is the one case that turns a
// correct listing into an error, and it is not rare: every golden refresh and
// every teardown drops one, and a second client on the same server is the
// normal state of a shared database. It surfaced on a Windows runner, where
// every package's tests share one server, and it is the same race anywhere.
// The query below narrows it as far as SQL can, and what is left of it, a
// database gone between two catalog reads in one statement, is retried.
func (p *Provider) list(ctx context.Context, prefix string) ([]row, error) {
	var out []row
	err := askAgainWhenDropped(func() (err error) { out, err = p.listOnce(ctx, prefix); return err })
	return out, err
}

func askAgainWhenDropped(ask func() error) error { return askAgain(droppedWhileListed, ask) }

// askAgain repeats a question when the answer has one of the codes that again
// names. The third such answer is returned.
func askAgain(again func(code string) bool, ask func() error) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		err := ask()
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || !again(pgErr.Code) {
			return err
		}
		lastErr = err
	}
	return lastErr
}

// droppedWhileListed reports whether a listing failed because a database it
// read was being dropped at the time, which asking again resolves.
//
// 3D000, undefined_database: a database the snapshot still listed was gone by
// the time a function looked it up.
//
// 42704, undefined_object: what Postgres 18 calls the same thing.
//
// 58P01, undefined_file: pg_database_size was walking the database's
// directory while DROP DATABASE deleted it. On Linux a directory removed under
// a reader ends the walk early and the size reads as zero, but on Windows the
// half deleted directory cannot be read and the server raises "could not read
// directory base/<oid>". It is the same drop, reported by the file system
// instead of the catalog, and it failed TestAListingSurvivesADatabaseDroppedWhileItReads
// on the Windows runner. A file genuinely missing from a database nobody is
// dropping fails all three attempts and is returned, so it is not hidden.
func droppedWhileListed(code string) bool {
	return code == "3D000" || code == "58P01" || code == "42704"
}

// changedMeanwhile reports whether a statement failed because another run
// changed the same login or database after this one had looked at it. Every
// step that asks again on it starts with its own look, so what is gone counts
// as gone, and what now belongs to somebody else is not touched.
//
// 42704, undefined_object: the login was removed before the statement.
//
// 3D000, undefined_database: the database was.
//
// XX000, internal_error: both statements ran at once. Postgres has no code of
// its own for that and says "tuple concurrently deleted", "tuple concurrently
// updated" or "could not find tuple for role". An internal error that is
// something else comes back every time and is returned.
func changedMeanwhile(code string) bool {
	return code == "42704" || code == "3D000" || code == "XX000"
}

// pg_database_size is guarded, because it raises for a database this role
// cannot connect to. One such database on the server would otherwise turn
// every listing into an error, and the database causing it need not be
// ours at all.
//
// By oid rather than by name, because the name is looked up again in the
// current catalog, and a database dropped after this statement's snapshot
// raised "does not exist" from the middle of the listing; the oid form of
// has_database_privilege answers NULL instead, which the CASE treats as no.
// And coalesced, because pg_database_size answers NULL rather than raising
// for a database whose files are already gone, which is one being dropped
// right now, and a NULL in an int64 was a Scan error that failed the whole
// listing.
const databaseRows = `
		SELECT d.datname, d.oid, d.datistemplate AND NOT d.datallowconn,
		       coalesce(CASE WHEN pg_catalog.has_database_privilege(d.oid, 'CONNECT')
		            THEN pg_catalog.pg_database_size(d.oid) ELSE 0 END, 0),
		       coalesce(pg_catalog.shobj_description(d.oid, 'pg_database'), '')
		FROM pg_catalog.pg_database d
		`

func (p *Provider) listOnce(ctx context.Context, prefix string) ([]row, error) {
	db, err := p.open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	rows, err := db.QueryContext(ctx, databaseRows+`WHERE d.datname LIKE $1 || '%'`, prefix)
	if err != nil {
		return nil, p.wrap(err, "list the databases")
	}
	defer func() { _ = rows.Close() }()

	var out []row
	for rows.Next() {
		var r row
		var comment string
		if err := rows.Scan(&r.name, &r.oid, &r.sealed, &r.size, &comment); err != nil {
			return nil, p.wrap(err, "read the database listing")
		}
		if err := json.Unmarshal([]byte(comment), &r.meta); err != nil {
			continue // not ours: a comment that is not our JSON was written by somebody else
		}
		if r.meta.Antifailure != marker {
			continue
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, p.wrap(err, "read the database listing")
	}
	return out, nil
}

// lookup returns one database by name, whether or not it is ours.
//
// The distinction matters: a database that exists and is NOT ours must stop a
// destructive path rather than be treated as absent, because treating it as
// absent is how a provider creates a golden over the top of somebody's data.
func (p *Provider) lookup(ctx context.Context, name string) (row, bool, error) {
	var r row
	var found bool
	err := askAgainWhenDropped(func() (err error) { r, found, err = p.lookupOnce(ctx, `WHERE d.datname = $1`, name); return err })
	return r, found, err
}

func (p *Provider) lookupOnce(ctx context.Context, where, name string) (row, bool, error) {
	db, err := p.open()
	if err != nil {
		return row{}, false, err
	}
	defer func() { _ = db.Close() }()

	var r row
	var comment string
	err = db.QueryRowContext(ctx, databaseRows+where, name).Scan(&r.name, &r.oid, &r.sealed, &r.size, &comment)
	if errors.Is(err, sql.ErrNoRows) {
		return row{}, false, nil
	}
	if err != nil {
		return row{}, false, p.wrap(err, "look for the database "+name)
	}
	if err := json.Unmarshal([]byte(comment), &r.meta); err != nil {
		r.meta = meta{}
	}
	return r, true, nil
}

// BranchByRef implements provider.BranchFinder. The reference is the name of the database,
// which the next one of the same environment gets as well, and which somebody can change.
// The number that the server gives it is never used again, so with that one it is asked for.
func (p *Provider) BranchByRef(ctx context.Context, b provider.Branch, id string) (provider.BranchState, error) {
	state := provider.BranchState{Account: "the server " + p.hostport}
	where, value := `WHERE d.datname = $1`, b.ProviderRef
	if id != "" {
		where, value = `WHERE d.oid::text = $1`, id
	}
	var r row
	err := askAgainWhenDropped(func() (err error) { r, state.There, err = p.lookupOnce(ctx, where, value); return err })
	if err != nil || !state.There {
		return state, err
	}
	state.Name, state.Renamed, state.ID = r.name, r.name != b.ProviderRef, strconv.FormatUint(uint64(r.oid), 10)
	return state, nil
}

// createDatabase creates one, from a template when one is named.
func (p *Provider) createDatabase(ctx context.Context, name, template string, records ...meta) error {
	if err := checkName(name); err != nil {
		return err
	}
	if existing, found, err := p.lookup(ctx, name); err != nil {
		return err
	} else if found && existing.meta.Antifailure != marker {
		return p.notOurs(name)
	}
	stage := p.stageName(name)
	if err := p.removeStage(ctx, stage); err != nil {
		return err
	}
	stmt := "CREATE DATABASE " + quoteIdent(stage)
	if template != "" {
		if err := checkName(template); err != nil {
			return err
		}
		stmt += " TEMPLATE " + quoteIdent(template)
	}
	// Closed until it is taken from everybody. A new database lets every login
	// connect, and this one can hold rows from the moment it exists.
	if err := p.exec(ctx, stmt+" ALLOW_CONNECTIONS false"); err != nil {
		return p.wrap(err, "create the database "+name)
	}
	if err := p.closeToOthers(ctx, stage); err != nil {
		return err
	}
	record := meta{Antifailure: marker, Kind: "branch", Pending: true, CreatedAt: p.clock.Now().UTC()}
	if len(records) > 0 {
		record = records[0]
	}
	if err := p.comment(ctx, stage, record); err != nil {
		return err
	}
	db, err := p.open()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, "ALTER DATABASE "+quoteIdent(stage)+" RENAME TO "+quoteIdent(name)); err != nil {
		return p.wrap(err, "publish "+name)
	}
	if _, err = tx.ExecContext(ctx, "ALTER DATABASE "+quoteIdent(name)+" ALLOW_CONNECTIONS true"); err != nil {
		return p.wrap(err, "open "+name)
	}
	var ready bool
	if err := tx.QueryRowContext(ctx, `SELECT datallowconn AND datdba=current_user::regrole AND NOT EXISTS(SELECT FROM aclexplode(coalesce(datacl,acldefault('d',datdba))) a WHERE a.grantee=0) FROM pg_database WHERE datname=$1`, name).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return fmt.Errorf("db.pgurl: cannot isolate %s", name)
	}
	return tx.Commit()
}

// CREATE DATABASE cannot join a transaction. A keyed temporary name marks
// it from its first instant. Only a closed database owned by this admin can
// be removed under that name. The final name and access change together.
func (p *Provider) stageName(name string) string {
	tag := p.loginPassword("stage:" + name)[:32]
	if strings.HasPrefix(name, candidatePrefix) {
		return "af_c_" + strings.TrimPrefix(name, candidatePrefix)[:min(19, len(name)-len(candidatePrefix))] + "_" + tag
	}
	return "af_c_b_" + tag
}

func (p *Provider) removeStage(ctx context.Context, stage string) error {
	if p.password() == "" {
		return fmt.Errorf("db.pgurl: a password is required to identify unfinished copies")
	}
	db, err := p.open()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var ours bool
	err = db.QueryRowContext(ctx, `SELECT NOT datallowconn AND NOT datistemplate AND datdba=current_user::regrole FROM pg_database WHERE datname=$1`, stage).Scan(&ours)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !ours {
		return p.notOurs(stage)
	}
	_, err = db.ExecContext(ctx, "DROP DATABASE IF EXISTS "+quoteIdent(stage))
	return err
}

// dropDatabase removes one, and refuses a database this provider did not make.
//
// The refusal is the point of the marker. Names collide: a user with their own
// af_g_ database, two projects sharing a server, an environment identifier
// somebody reused. A provider that dropped on the strength of a name would
// eventually destroy data it had never created, and the person would have no
// way to find out what had done it.
func (p *Provider) dropDatabase(ctx context.Context, name string) error {
	return askAgain(changedMeanwhile, func() error { return p.dropDatabaseOnce(ctx, name, nil) })
}

// dropDatabaseOnce asks may, if there is one, about the database it has just looked up.
func (p *Provider) dropDatabaseOnce(ctx context.Context, name string, may func(row) error) error {
	if err := checkName(name); err != nil {
		return err
	}
	r, found, err := p.lookup(ctx, name)
	if err != nil {
		return err
	}
	if !found {
		// Already gone, which is a success: teardown retries. Its login may not
		// be, when the run before this one died in between.
		if strings.HasPrefix(name, branchPrefix) {
			if err := p.removeStage(ctx, p.stageName(name)); err != nil {
				return err
			}
		}
		return p.dropRole(ctx, name)
	}
	if r.meta.Antifailure != marker {
		return p.notOurs(name)
	}
	if may != nil {
		if err := may(r); err != nil {
			return err
		}
	}
	// A golden is a template and Postgres refuses to drop one, so the mark
	// comes off first. Each statement is its own round trip because DROP
	// DATABASE cannot run inside a transaction block and a multi statement
	// exec is sent as one.
	if err := p.exec(ctx, fmt.Sprintf("ALTER DATABASE %s IS_TEMPLATE false", quoteIdent(name))); err != nil {
		return p.wrap(err, "unmark the template "+name)
	}
	if err := p.stopRole(ctx, name); err != nil {
		return err
	}
	if err := p.terminate(ctx, name); err != nil {
		return err
	}
	if err := p.dropNow(ctx, name); err != nil {
		return p.wrap(err, "drop the database "+name)
	}
	return p.dropRole(ctx, name)
}

// notAllowed is what Postgres answers a login that may not end a session. Its own
// automatic cleanup is such a session for everybody but a superuser, and a managed
// server gives nobody a superuser.
func notAllowed(err error) bool {
	var refused *pgconn.PgError
	return errors.As(err, &refused) && refused.Code == "42501"
}

// dropNow drops a database and closes the sessions still on it. Where FORCE is not
// allowed, the plain statement stops a cleanup by itself and waits a few seconds for
// the other sessions. One that stays is named.
func (p *Provider) dropNow(ctx context.Context, name string) error {
	drop := "DROP DATABASE IF EXISTS " + quoteIdent(name)
	err := p.exec(ctx, drop+" WITH (FORCE)")
	if !notAllowed(err) {
		return err
	}
	if err = p.exec(ctx, drop); err == nil {
		return nil
	}
	db, openErr := p.open()
	if openErr != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	who, readErr := texts(ctx, db, `
		SELECT DISTINCT coalesce(usename, 'the server itself') FROM pg_catalog.pg_stat_activity
		WHERE datname = $1 ORDER BY 1`, name)
	if readErr != nil || len(who) == 0 {
		return err
	}
	return fmt.Errorf("%w. Still connected, and not ours to close: %s", err, strings.Join(who, ", "))
}

// terminate closes the sessions on a database, so that a rename or a copy is
// not refused by one forgotten psql. A session it may not close is left to the
// statement that follows, which waits for it and says so when it stays.
func (p *Provider) terminate(ctx context.Context, name string) error {
	db, err := p.open()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	pids, err := texts(ctx, db, `
		SELECT pid::text FROM pg_catalog.pg_stat_activity
		WHERE datname = $1 AND pid <> pg_catalog.pg_backend_pid()`, name)
	if err != nil {
		return p.wrap(err, "list the sessions on "+name)
	}
	for _, pid := range pids {
		_, err := db.ExecContext(ctx, "SELECT pg_catalog.pg_terminate_backend($1::int)", pid)
		if err != nil && !notAllowed(err) {
			return p.wrap(err, "close the sessions on "+name)
		}
	}
	return nil
}

// comment records this provider's metadata on a database.
func (p *Provider) comment(ctx context.Context, name string, m meta) error {
	if err := checkName(name); err != nil {
		return err
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("db.pgurl: encode the database metadata: %w", err)
	}
	db, err := p.open()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	// standard_conforming_strings is set rather than assumed. It has been the
	// default since Postgres 9.1, and an attestation is somebody else's JSON
	// with backslashes in it: on a server where the setting was turned off,
	// doubling the quotes would not be enough and the comment would be written
	// with the escapes interpreted.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL standard_conforming_strings = on"); err != nil {
		return p.wrap(err, "prepare the metadata write")
	}
	stmt := fmt.Sprintf("COMMENT ON DATABASE %s IS %s", quoteIdent(name), quoteLiteral(string(encoded)))
	if _, err := tx.ExecContext(ctx, stmt); err != nil {
		return p.wrap(err, "record the metadata on "+name)
	}
	var stored string
	if err := tx.QueryRowContext(ctx, "SELECT shobj_description(oid,'pg_database') FROM pg_database WHERE datname=$1", name).Scan(&stored); err != nil {
		return err
	}
	if stored != string(encoded) {
		return p.notOurs(name)
	}
	// Publish the record and enable the login in the same commit.
	if m.Kind == "branch" && m.Login == name && !m.Pending {
		if _, err := tx.ExecContext(ctx, "ALTER ROLE "+quoteIdent(name)+" LOGIN"); err != nil {
			return err
		}
		if err := auditLogin(ctx, tx, name, true); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// exec runs one statement on the host server.
func (p *Provider) exec(ctx context.Context, stmt string) error {
	db, err := p.open()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	_, err = db.ExecContext(ctx, stmt)
	return err
}

// open returns a connection to the admin database.
func (p *Provider) open() (*sql.DB, error) {
	// One connection. Everything this provider does is a single statement and
	// a pool would hold connections on somebody else's server for the life of
	// the process.
	db, err := p.openAt(p.admin)
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFDB034,
			"variable", p.variable, "host", p.hostport, "detail", shortError(err))
	}
	return db, nil
}

func (p *Provider) waitReady(ctx context.Context, conn secrets.Value) error {
	err := pgcopy.WaitReady(ctx, conn, readyTimeout, p.clock.Now, p.clock.Sleep)
	if err == nil || ctx.Err() != nil {
		return err
	}
	return aferrors.Wrap(err, aferrors.AFDB002, "host", p.hostport)
}

func (p *Provider) wrap(err error, doing string) error {
	return fmt.Errorf("db.pgurl: %s on %s: %w", doing, p.hostport, err)
}

// notOurs is the refusal a name collision produces.
func (p *Provider) notOurs(name string) error {
	return aferrors.Coded(aferrors.AFDB036, "database", name, "host", p.hostport)
}

// sizeOf is best effort: a size that cannot be read is a missing number in a
// listing, not a failed refresh.
func (p *Provider) sizeOf(ctx context.Context, name string) int64 {
	r, found, err := p.lookup(ctx, name)
	if err != nil || !found {
		return 0
	}
	return r.size
}

// describeGoldens names the versions that exist, for a message about one that
// does not. Best effort and never an error: this runs on a path that has
// already failed.
func (p *Provider) describeGoldens(ctx context.Context) string {
	versions, err := p.ListGoldens(ctx)
	if err != nil {
		return "the available versions could not be listed: " + err.Error()
	}
	if len(versions) == 0 {
		return "no golden versions exist on " + p.hostport
	}
	ids := make([]string, 0, len(versions))
	for _, v := range versions {
		ids = append(ids, v.ID)
	}
	if len(ids) > 5 {
		return fmt.Sprintf("%s and %d more", strings.Join(ids[:5], ", "), len(ids)-5)
	}
	return strings.Join(ids, ", ")
}

// urlFor is the admin URL pointing at another database on the same server.
func (p *Provider) urlFor(name string) secrets.Value {
	u, err := url.Parse(p.admin.Reveal())
	if err != nil {
		// Unreachable: New parsed it. Returning the admin URL unchanged would
		// hand somebody a connection to the wrong database, so this is empty
		// instead and the caller's connection fails saying so.
		return secrets.Value{}
	}
	u.Path = "/" + name
	return secrets.NewFrom(u.String(), "pgurl")
}

// nameOK is what a database name this provider creates may contain. It is
// checked before the name reaches a statement, because a name is the one part
// of these statements that cannot be a parameter.
const namePattern = `^af_[gbc]_[a-z0-9_]{1,57}$`

var nameOK = regexp.MustCompile(namePattern)

func checkName(name string) error {
	if !nameOK.MatchString(name) {
		return fmt.Errorf("db.pgurl: %q is not a name this provider creates, so it will not be "+
			"created or dropped; this is a bug in the provider rather than in your configuration", name)
	}
	return nil
}

// branchName is derived from the environment identifier, so that a retry after
// a crash finds the same database without the journal being intact.
//
// Postgres identifiers are 63 bytes and an environment identifier is not this
// package's to shorten, so a long one is truncated and given a suffix from its
// own hash. Deterministic, because idempotency by environment depends on this
// function returning the same answer every time.
func branchName(envID string) (string, error) {
	if strings.TrimSpace(envID) == "" {
		return "", fmt.Errorf("db.pgurl: an environment identifier is required to name a branch")
	}
	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		default:
			return '_'
		}
	}, envID)
	const room = 63 - len(branchPrefix)
	if len(safe) > room {
		digest := fnv1a(envID)
		safe = safe[:room-9] + "_" + digest
	}
	return branchPrefix + safe, nil
}

// fnv1a is eight hex characters of a hash, used only to keep a truncated name
// distinct from another truncation of the same prefix.
func fnv1a(s string) string {
	const offset, prime = uint32(2166136261), uint32(16777619)
	h := offset
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= prime
	}
	return fmt.Sprintf("%08x", h)
}

// quoteIdent quotes an identifier the way Postgres does.
func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// quoteLiteral quotes a string literal. Correct under
// standard_conforming_strings, which comment sets on the session first.
func quoteLiteral(s string) string {
	return `'` + strings.ReplaceAll(s, `'`, `''`) + `'`
}

// shortError is the last line of a driver error, which is where the actual
// reason is, and never the connection string.
func shortError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
		msg = msg[i+1:]
	}
	return strings.TrimSpace(msg)
}

// HostPortOf is the host and port of a connection string, with no credential
// in it, or the empty string when the value is not a URL.
//
// It exists so that a command can PRINT where the goldens live. The value it
// reads is a connection string with a password in it, and af status prints
// this line, so the redaction is the point rather than a nicety.
func HostPortOf(v secrets.Value) string {
	_, hostport, err := normalize(v, DefaultVariable)
	if err != nil {
		return ""
	}
	return hostport
}

// normalize strips redundant identity options before the URL is reused for a copy.
func normalize(raw secrets.Value, variable string) (secrets.Value, string, error) {
	u, err := secret.ParseURL(raw.Reveal())
	if err != nil {
		return secrets.Value{}, "", aferrors.Coded(aferrors.AFDB024, "detail", shortError(err))
	}
	if (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" {
		return secrets.Value{}, "", aferrors.Coded(aferrors.AFDB024, "detail", variable+" needs a postgres:// URL with a host")
	}
	if strings.Trim(u.Path, "/") == "" {
		u.Path = "/postgres"
	}
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = "5432"
	}
	db := strings.TrimPrefix(u.Path, "/")
	password, _ := u.User.Password()
	same := map[string]string{"user": u.User.Username(), "password": password, "database": db, "dbname": db, "host": host, "hostaddr": host, "port": port, "service": "", "servicefile": "", "passfile": ""}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return secrets.Value{}, "", aferrors.Coded(aferrors.AFDB024, "detail", "invalid connection options")
	}
	for key, values := range q {
		if want, ok := same[strings.ToLower(key)]; ok {
			for _, value := range values {
				if want == "" || value != want {
					return secrets.Value{}, "", aferrors.Coded(aferrors.AFDB024, "detail", "connection options must not override the server, database or login")
				}
			}
			q.Del(key)
		}
	}
	u.RawQuery = q.Encode()
	return secrets.NewFrom(u.String(), variable), net.JoinHostPort(host, port), nil
}
