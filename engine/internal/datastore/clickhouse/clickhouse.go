package clickhouse

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/datastore"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// engineName is what a manifest datastore declares to reach this, and what the
// masking and verification dialects are registered under.
//
// One constant rather than three literals, and a test requires the other two
// packages to answer to it. A dialect registered under a name nothing looks up
// is a dialect that never runs.
const engineName = "clickhouse"

// The identifiers this provider owns on a server.
//
// Everything it creates is a database whose name begins with one of these and
// whose comment carries the marker below. Nothing else is ever touched: a
// server holding a golden also holds whatever the developer put there, and a
// provider that swept by name alone would eventually drop somebody's data.
const (
	goldenPrefix    = "af_golden_"
	candidatePrefix = "af_cand_"
	branchPrefix    = "af_env_"
	// marker opens the comment of every database this provider made. It is
	// the label the Docker provider stamps on a container, arriving in the one
	// place ClickHouse offers for it, and it is what makes ownership a fact
	// rather than a guess about a name.
	marker = "antifailure:1:"
)

// prefixOf says how the databases of each kind are called.
var prefixOf = map[string]string{
	"golden": goldenPrefix, "candidate": candidatePrefix, "branch": branchPrefix,
}

// Provider implements provider.Datastore, which is asserted here rather than
// discovered at a call site: a method whose signature drifted from the
// interface would otherwise be a provider nothing can be given.
var _ provider.Datastore = (*Provider)(nil)

// Provider is the ClickHouse datastore.
//
// One server holds everything: goldens are databases on it, branches are
// databases on it, and a branch is made by attaching the golden's partitions,
// which ClickHouse implements as a hardlink when both are on one disk. That is
// the whole reason the model is a database rather than a container per branch
// the way the Docker Postgres provider works. A ClickHouse image is most of a
// gigabyte and an events table is not, so a committed image per golden would
// spend a gigabyte to store a hundred megabytes, and starting one per branch
// would spend a minute of memory and startup on a store that answers in
// milliseconds once it is up.
type Provider struct {
	ownUsers bool
	name     string
	server   *client
	clock    clock.Clock
	// progress receives a line per step of a refresh, and may be nil.
	progress func(string)
	owner    *dockerutil.Owner
}

// Options configure the provider.
type Options struct {
	// ServerURL is the admin connection to the ClickHouse that holds the
	// goldens and the branches. Required: this provider does not start a
	// server, it uses one.
	ServerURL secrets.Value
	// OwnUsers gives each branch a user that sees that branch alone, and its
	// address names that user. The admin of ServerURL has to be able to make
	// users. Without it a branch's address is the admin's.
	OwnUsers bool
	// Name is what this store is called in the environment and in the
	// fidelity report, such as "events". Empty uses the engine name.
	Name string
	// Clock is the time source.
	Clock clock.Clock
	// Progress receives a line per step, and may be nil.
	Progress func(string)
	// Owner is the checkout this works for. It is written on every branch, and a
	// branch of another checkout is neither used nor dropped. Nil checks nothing.
	Owner *dockerutil.Owner
}

// New returns a provider against one server.
func New(opts Options) (*Provider, error) {
	c, err := parseURL(opts.ServerURL)
	if err != nil {
		return nil, err
	}
	name := opts.Name
	if name == "" {
		name = engineName
	}
	if opts.Clock == nil {
		opts.Clock = clock.New()
	}
	progress := opts.Progress
	if progress == nil {
		progress = func(string) {}
	}
	return &Provider{
		ownUsers: opts.OwnUsers, name: name, server: c, clock: opts.Clock, progress: progress, owner: opts.Owner,
	}, nil
}

// Name identifies the datastore in output and in errors.
func (p *Provider) Name() string { return p.name }

// Capabilities declares what this datastore can do.
func (p *Provider) Capabilities() provider.DatastoreCaps {
	return provider.DatastoreCaps{
		Engine:    engineName,
		Branching: true,
		Golden:    true,
		// FALSE, and measured rather than assumed in either direction.
		//
		// ATTACH PARTITION FROM hardlinks the golden's parts when the source
		// and the destination are on one disk, and a branch of ten thousand
		// rows and a branch of a million take the same few hundred
		// milliseconds here because of it. What this provider cannot see from
		// the client is the server's storage policy: with a multi disk policy,
		// or a source and destination on different volumes, ClickHouse copies
		// the parts instead and branch time becomes proportional to size.
		//
		// So the measurement is published beside the capability rather than
		// inside it. A capability is a promise the engine acts on, and
		// promising size independence on a server whose disks this cannot see
		// would be a promise about somebody else's hardware.
		CopyOnWrite: false,
	}
}

// Close releases the provider's own resources. The HTTP client holds idle
// connections, which is what there is to release.
func (p *Provider) Close() error {
	if p.server != nil {
		p.server.http.CloseIdleConnections()
	}
	return nil
}

// meta is what a database this provider made carries in its comment.
//
// The comment rather than a table of metadata beside the databases, for the
// reason the Docker provider puts a golden's metadata in an image label: it is
// the only part of a golden that outlives the process that made it, and a
// record kept anywhere else can disagree with what exists. Dropping the
// database takes its metadata with it, which is exactly the behaviour a
// separate table would get wrong.
type meta struct {
	Kind        string    `json:"kind"`
	Version     string    `json:"version,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	RulesHash   string    `json:"rules_hash,omitempty"`
	Provenance  string    `json:"provenance,omitempty"`
	Attestation string    `json:"attestation,omitempty"`
	// Tables are the tables the database holds, which a branch reads to know
	// what to attach.
	Tables []string `json:"tables,omitempty"`
	// Skipped are the source tables the golden does NOT hold, with the reason.
	// A golden that is a subset of production is legitimate and an undeclared
	// one is the blank store this whole wave exists to stop.
	Skipped []skipped `json:"skipped,omitempty"`
	// EnvID and From describe a branch.
	EnvID string `json:"env_id,omitempty"`
	From  string `json:"from,omitempty"`
	// Labels hold the checkout that made a branch, as they do on a container. See
	// dockerutil.LabelOwner.
	Labels map[string]string `json:"labels,omitempty"`
}

func (m meta) encode() string {
	body, err := json.Marshal(m)
	if err != nil {
		// Every field is a string, a time or a slice of them, so this cannot
		// fail. Written rather than ignored because a comment that silently
		// became empty would make a golden unreadable afterwards.
		return marker
	}
	return marker + base64.StdEncoding.EncodeToString(body)
}

func decodeMeta(comment string) (meta, bool) {
	rest, ok := strings.CutPrefix(comment, marker)
	if !ok {
		return meta{}, false
	}
	body, err := base64.StdEncoding.DecodeString(rest)
	if err != nil {
		return meta{}, false
	}
	var m meta
	if err := json.Unmarshal(body, &m); err != nil {
		return meta{}, false
	}
	return m, true
}

// database is one database this provider owns.
type database struct {
	name string
	meta meta
}

// ours lists the databases this provider made, with their metadata.
//
// The marker in the comment and the name have to agree. A developer's own
// database called af_golden_things has no marker, and a marker that says golden
// on a branch is not one that this provider wrote.
func (p *Provider) ours(ctx context.Context) ([]database, error) {
	var out []database
	err := p.server.rows(ctx,
		"SELECT name, comment FROM system.databases ORDER BY name", nil, func(r [][]byte) error {
			m, ok := decodeMeta(string(r[1]))
			if !ok || !strings.HasPrefix(string(r[0]), prefixOf[m.Kind]) || prefixOf[m.Kind] == "" {
				return nil
			}
			out = append(out, database{name: string(r[0]), meta: m})
			return nil
		})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RefreshGolden builds a new masked, verified copy.
//
// The order is the guarantee and it is not negotiable: create an empty
// candidate, copy the source into it, mask it, verify it, and only then
// publish. Publishing is the tables moving into a database whose comment
// records the attestation, so a version that exists is one that was verified,
// and a verification that fails leaves nothing anything can branch.
func (p *Provider) RefreshGolden(
	ctx context.Context, spec provider.GoldenSpec,
) (provider.GoldenVersion, error) {
	p.sweepCandidates(ctx)

	candidate := candidatePrefix + shortHash(fmt.Sprint(p.clock.Now().UnixNano()))
	if err := p.createDatabase(ctx, candidate, meta{
		Kind: "candidate", CreatedAt: p.clock.Now().UTC(),
	}); err != nil {
		return provider.GoldenVersion{}, err
	}
	// Removed whatever happens. A failed refresh that leaves a database full
	// of production's own data on a shared server is worse than any other
	// failure this function has.
	defer func() { _ = p.dropDatabase(context.WithoutCancel(ctx), candidate) }()

	cand := p.server.in(candidate)
	skips, err := p.loadSource(ctx, cand, spec)
	if err != nil {
		return provider.GoldenVersion{}, err
	}

	if spec.Mask != nil {
		if err := spec.Mask(ctx, cand.url()); err != nil {
			return provider.GoldenVersion{}, fmt.Errorf(
				"datastore.clickhouse: mask the golden candidate: %w", err)
		}
	}
	attestation := ""
	if spec.Verify != nil {
		attestation, err = spec.Verify(ctx, cand.url())
		if err != nil {
			return provider.GoldenVersion{}, fmt.Errorf(
				"datastore.clickhouse: verify the golden candidate: %w", err)
		}
	}

	tables, _, err := readCatalog(ctx, cand)
	if err != nil {
		return provider.GoldenVersion{}, err
	}
	names := make([]string, 0, len(tables))
	for _, t := range tables {
		names = append(names, t.name)
	}

	version := provider.NewGoldenVersionID(p.clock.Now(), spec.RulesHash)
	golden := goldenPrefix + shortHash(version)
	if err := p.createDatabase(ctx, golden, meta{
		Kind: "golden", Version: version, CreatedAt: p.clock.Now().UTC(),
		RulesHash: spec.RulesHash, Provenance: spec.Provenance,
		Attestation: attestation, Tables: names, Skipped: skips,
	}); err != nil {
		return provider.GoldenVersion{}, err
	}
	for _, name := range names {
		if err := p.server.exec(ctx, fmt.Sprintf("RENAME TABLE %s.%s TO %s.%s",
			quoteIdent(candidate), quoteIdent(name),
			quoteIdent(golden), quoteIdent(name)), nil); err != nil {
			// The half published golden is removed rather than left. A
			// database holding some of a version's tables is one a branch
			// would copy and nothing would say was incomplete.
			_ = p.dropDatabase(context.WithoutCancel(ctx), golden)
			return provider.GoldenVersion{}, err
		}
	}

	gv := provider.GoldenVersion{
		ID: version, CreatedAt: p.clock.Now().UTC(), RulesHash: spec.RulesHash,
		Provenance: spec.Provenance, Verified: attestation != "",
		Attestation: attestation, ProviderRef: golden,
	}
	gv.SizeBytes = p.sizeOf(ctx, golden)
	return gv, nil
}

// loadSource copies the source database into the candidate.
//
// A source that is not a ClickHouse URL leaves the candidate empty, which is
// the same answer the Docker Postgres provider gives a project that has not
// connected production: there is a golden, it holds no rows, and whoever asked
// is told so rather than being refused. What is NOT allowed is a source that
// names a server and cannot be read: that is an error, because the alternative
// is publishing an empty golden that looks exactly like a full one.
func (p *Provider) loadSource(
	ctx context.Context, cand *client, spec provider.GoldenSpec,
) ([]skipped, error) {
	if spec.SourceURL.IsZero() || !isHTTPURL(spec.SourceURL) {
		return nil, nil
	}
	src, err := parseURL(spec.SourceURL)
	if err != nil {
		return nil, err
	}
	tables, skips, err := readCatalog(ctx, src)
	if err != nil {
		return nil, err
	}
	for _, t := range tables {
		p.progress(fmt.Sprintf("copying %s (%d rows) into the new database copy", t.name, t.rows))
		if err := copyTable(ctx, src, cand, t); err != nil {
			return skips, err
		}
	}
	for _, s := range skips {
		p.progress(fmt.Sprintf("the database copy does not hold %s: %s", s.Name, s.Reason))
	}
	return skips, nil
}

// isHTTPURL reports whether a source names a server this can read.
//
// The conformance suite passes antifailure://conformance/source, and a project
// with no ClickHouse source passes nothing at all. Both mean the same thing
// here, and neither is an error.
func isHTTPURL(v secrets.Value) bool {
	s := v.Reveal()
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// sweepCandidates removes candidate databases old enough that they can only be
// orphans.
//
// A candidate exists for the minutes between an empty database and a published
// golden, and nothing ever branches one, so removing an old one is
// unconditionally safe. A killed process or a machine that slept leaves one
// holding a copy of production, which is the one kind of leak here that
// matters.
func (p *Provider) sweepCandidates(ctx context.Context) {
	list, err := p.ours(ctx)
	if err != nil {
		return // opportunistic; a refresh must not fail because of it
	}
	cutoff := p.clock.Now().Add(-15 * time.Minute)
	for _, d := range list {
		if d.meta.Kind != "candidate" || !d.meta.CreatedAt.Before(cutoff) {
			continue
		}
		_ = p.dropDatabase(ctx, d.name)
	}
}

// ListGoldens returns published versions, newest first.
func (p *Provider) ListGoldens(ctx context.Context) ([]provider.GoldenVersion, error) {
	list, err := p.ours(ctx)
	if err != nil {
		return nil, err
	}
	var out []provider.GoldenVersion
	for _, d := range list {
		if d.meta.Kind != "golden" {
			continue
		}
		out = append(out, provider.GoldenVersion{
			ID: d.meta.Version, CreatedAt: d.meta.CreatedAt, RulesHash: d.meta.RulesHash,
			Provenance: d.meta.Provenance, Attestation: d.meta.Attestation,
			// Read from the attestation rather than assumed, the way the
			// Docker provider learned to: a refresh with no verifier publishes
			// too, and a golden nothing scanned must not come back saying it
			// was.
			Verified:    d.meta.Attestation != "",
			ProviderRef: d.name,
			SizeBytes:   p.sizeOf(ctx, d.name),
		})
	}
	sortGoldensNewestFirst(out)
	return out, nil
}

// DestroyGolden removes a version, refusing one a branch still depends on.
func (p *Provider) DestroyGolden(ctx context.Context, version string) error {
	list, err := p.ours(ctx)
	if err != nil {
		return err
	}
	name := ""
	for _, d := range list {
		if d.meta.Kind == "branch" && d.meta.From == version {
			// Refused rather than dropped. The branch's parts are hardlinks
			// to the golden's, so dropping the golden is survivable on one
			// filesystem and is not something to rely on across every storage
			// policy a server can have.
			return aferrors.Coded(aferrors.AFDB005, "version", version, "count", "1")
		}
		if d.meta.Kind == "golden" && d.meta.Version == version {
			name = d.name
		}
	}
	if name == "" {
		// Removing one that is already gone succeeds, which is the same
		// contract Destroy has and for the same reason: teardown retries.
		return nil
	}
	return p.dropDatabase(ctx, name)
}

// CheckBranch reports whether an environment has a branch here, and refuses one
// that another checkout made.
//
// The name of a branch is made from the environment's, which two checkouts can
// share. A branch without an owner was made by an older af and is refused too:
// nobody can say whose rows it holds. A database of that name that this provider
// has no record of counts as one without an owner.
func (p *Provider) CheckBranch(ctx context.Context, envID string) (bool, error) {
	return p.check(ctx, branchPrefix+shortHash(envID))
}

// refuse is the answer to who made a branch, from the record on it.
func (p *Provider) refuse(ctx context.Context, name string, m meta) error {
	if m.Kind != "branch" {
		m.Labels = nil
	}
	return p.owner.Check(ctx, m.Labels, "the database "+name+" of the datastore "+p.name)
}

func (p *Provider) check(ctx context.Context, name string) (there bool, err error) {
	record, there, err := p.record(ctx, name)
	if err != nil || !there {
		return false, err
	}
	m, _ := decodeMeta(record)
	return true, p.refuse(ctx, name, m)
}

// record reads the comment of one database.
func (p *Provider) record(ctx context.Context, name string) (comment string, there bool, err error) {
	err = p.server.rows(ctx, "SELECT comment FROM system.databases WHERE name = {db:String}",
		map[string]string{"db": name}, func(r [][]byte) error {
			comment, there = string(r[0]), true
			return nil
		})
	return comment, there, err
}

// dropBranch drops a branch that is this checkout's to drop.
//
// The server has no lock that two checkouts could share, and its DROP takes a
// name and no condition. So the record is read again right before the drop. What
// stays open is the time between those two statements: when, in that time, this
// branch is removed by somebody else and another checkout makes one of the same
// name, that new branch is dropped. Moving the database to a private name first
// would close it, but would take a stranger's branch away to look at it.
func (p *Provider) dropBranch(ctx context.Context, name string) error {
	record, there, err := p.record(ctx, name)
	if err != nil {
		return err
	}
	if there {
		m, _ := decodeMeta(record)
		if err := p.refuse(ctx, name, m); err != nil {
			return err
		}
	}
	// First, so that an interrupted run leaves the database, by which the
	// next one finds the rest. It goes without a database too: a user that an
	// earlier run left opens nothing.
	if err := p.dropUser(ctx, name); err != nil {
		return err
	}
	if there {
		err = p.dropSame(ctx, name, record)
	} else if _, now, readErr := p.record(ctx, name); readErr != nil {
		err = readErr
	} else if now {
		err = errMadeAgain
	}
	if errors.Is(err, errMadeAgain) {
		// The user dropped above can be the new branch's. Its password follows from
		// its name, so this makes the same user.
		err = errors.Join(err, p.ensureUser(ctx, name))
	}
	return err
}

var errMadeAgain = errors.New("it was made again by another af in the meantime, so it was left alone")

// dropSame drops a database while it still has the record that was read or
// written before. A record has the nanosecond in which its database was made, so
// no two databases have the same one.
func (p *Provider) dropSame(ctx context.Context, name, record string) error {
	switch now, there, err := p.record(ctx, name); {
	case err != nil:
		return err
	case !there:
		return nil
	case now != record:
		return fmt.Errorf("datastore.clickhouse: dropping %s: %w", name, errMadeAgain)
	}
	return p.dropDatabase(ctx, name)
}

// Branch creates this environment's copy of a golden.
//
// A fresh database with the golden's tables attached to it. ATTACH PARTITION
// FROM is what makes that cheap: the parts of a MergeTree are immutable, so
// the server hardlinks them into the new table when both sit on one disk, and
// anything the environment writes afterwards is written into new parts of its
// own. Two branches of one golden therefore share storage and cannot see each
// other's writes.
func (p *Provider) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	if envID == "" {
		return provider.Branch{}, fmt.Errorf("datastore.clickhouse: a branch needs an environment")
	}
	if _, err := p.CheckBranch(ctx, envID); err != nil {
		return provider.Branch{}, err
	}
	list, err := p.ours(ctx)
	if err != nil {
		return provider.Branch{}, err
	}
	name := branchPrefix + shortHash(envID)
	var golden database
	for _, d := range list {
		switch {
		case d.name == name:
			// The record in this listing is the one that counts. Another checkout can
			// have made the branch since the check above.
			if err := p.refuse(ctx, name, d.meta); err != nil {
				return provider.Branch{}, err
			}
			// Idempotency first. A retry after a timeout must find the branch
			// this call may already have created, or the first attempt's
			// database becomes an orphan nobody has an identifier for.
			// Its user is made again as well, because that attempt can have
			// ended before it.
			if err := p.letIn(ctx, name, d.meta); err != nil {
				return provider.Branch{}, err
			}
			return provider.Branch{
				EnvID: envID, From: d.meta.From, ProviderRef: d.name,
				CreatedAt: d.meta.CreatedAt,
			}, nil
		case d.meta.Kind == "golden" && d.meta.Version == version:
			golden = d
		}
	}
	if golden.name == "" {
		return provider.Branch{}, aferrors.Coded(aferrors.AFDB004, "version", version)
	}
	if golden.meta.Attestation == "" {
		// The refusal the whole product rests on, enforced in the provider
		// rather than in a checklist: an unverified golden is one nothing may
		// branch, because that branch would hold production's own data and
		// nothing scanned it.
		return provider.Branch{}, aferrors.Coded(aferrors.AFMSK001, "version", version)
	}

	created := p.clock.Now().UTC()
	made := meta{
		Kind: "branch", CreatedAt: created, EnvID: envID, From: version,
		Labels: p.owner.Mark(map[string]string{}),
		Tables: golden.meta.Tables, RulesHash: golden.meta.RulesHash,
	}
	if err := p.createDatabase(ctx, name, made); err != nil {
		return provider.Branch{}, err
	}
	if err := p.fillBranch(ctx, golden, name); err != nil {
		// A half attached branch is removed rather than handed back. An environment
		// holding four of a golden's five tables is one whose queries fail in a way
		// that reads as an application bug. Only the database made above is removed,
		// and not one that another checkout has made since.
		_ = p.dropSame(context.WithoutCancel(ctx), name, made.encode())
		return provider.Branch{}, err
	}
	if err := p.letIn(ctx, name, made); err != nil {
		return provider.Branch{}, err
	}
	return provider.Branch{
		EnvID: envID, From: version, ProviderRef: name, CreatedAt: created, New: true,
	}, nil
}

// fillBranch attaches the golden's tables to a new and empty branch.
func (p *Provider) fillBranch(ctx context.Context, golden database, name string) error {
	// A user that an earlier branch of this name left. It goes after the database
	// is made and not before, because until then the name can be another checkout's.
	if err := p.dropUser(ctx, name); err != nil {
		return err
	}
	tables, err := p.server.value(ctx, "SELECT toString(count()) FROM system.tables WHERE database = {db:String}",
		map[string]string{"db": name})
	if err != nil {
		return err
	}
	if strings.TrimSpace(tables) != "0" {
		return fmt.Errorf("datastore.clickhouse: something made a table in %s before it was filled", name)
	}
	for _, t := range golden.meta.Tables {
		create := fmt.Sprintf("CREATE TABLE %s.%s AS %s.%s",
			quoteIdent(name), quoteIdent(t), quoteIdent(golden.name), quoteIdent(t))
		attach := fmt.Sprintf("ALTER TABLE %s.%s ATTACH PARTITION ALL FROM %s.%s",
			quoteIdent(name), quoteIdent(t), quoteIdent(golden.name), quoteIdent(t))
		for _, sql := range []string{create, attach} {
			if err := p.server.exec(ctx, sql, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// Destroy removes a branch. Removing one that is already gone succeeds.
//
// Both the recorded reference and the name derived from the environment are
// removed, because a caller holding a branch from before something replaced it
// has a reference to a database that is gone while the replacement is still
// there. Teardown by the stale reference alone would report success over a
// database that is still holding data.
func (p *Provider) Destroy(ctx context.Context, b provider.Branch) error {
	names := map[string]bool{}
	if b.ProviderRef != "" {
		names[b.ProviderRef] = true
	}
	if b.EnvID != "" {
		names[branchPrefix+shortHash(b.EnvID)] = true
	}
	if len(names) == 0 {
		return fmt.Errorf(
			"datastore.clickhouse: the branch has neither an identifier nor an environment")
	}
	for name := range names {
		if !strings.HasPrefix(name, branchPrefix) {
			// Never a golden and never something a person made. A Destroy
			// given a golden's reference would take the version and every
			// branch of it with one statement.
			return fmt.Errorf(
				"datastore.clickhouse: %q is not a branch of this provider and will not be "+
					"dropped", name)
		}
		if err := p.dropBranch(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// ConnString returns how to reach a branch.
func (p *Provider) ConnString(ctx context.Context, b provider.Branch) (secrets.Value, error) {
	name, err := p.branchName(ctx, b)
	if err != nil {
		return secrets.Value{}, err
	}
	return p.asBranch(name).url(), nil
}

// asBranch is a branch as its own user reaches it.
func (p *Provider) asBranch(name string) *client {
	branch := p.server.in(name)
	if p.ownUsers {
		branch.user, branch.password = name, datastore.UserPassword(p.server.password, name)
	}
	return branch
}

// branchRights are what the user of a branch may do in its database. Making,
// dropping and altering the database itself are not among them, because af keeps
// its own record on it.
const branchRights = "SHOW, SELECT, INSERT, ALTER TABLE, ALTER VIEW, CREATE TABLE, CREATE VIEW, " +
	"CREATE DICTIONARY, DROP TABLE, DROP VIEW, DROP DICTIONARY, TRUNCATE, OPTIMIZE, CHECK, " +
	"SYSTEM MERGES, SYSTEM TTL MERGES, SYSTEM VIEWS, dictGet"

// branchEngines are the kinds of table the user of a branch may make. Each keeps
// its rows in its own database. The server refuses an engine that is not here.
var branchEngines = []string{
	"MergeTree", "ReplacingMergeTree", "SummingMergeTree", "AggregatingMergeTree",
	"CollapsingMergeTree", "VersionedCollapsingMergeTree", "GraphiteMergeTree",
	"Memory", "Log", "TinyLog", "StripeLog", "Null", "Set", "Join", "View", "MaterializedView",
}

// letIn makes the user of the branch that the record m is on, and then reads the
// record again. The user of another checkout's branch is the same one, so making it
// changes nothing there. When the branch is gone, the user stays without a database
// until the next af down of this checkout or the next branch of this name removes it.
// A branch that is replaced after the last read here is not noticed.
func (p *Provider) letIn(ctx context.Context, name string, m meta) error {
	if err := p.ensureUser(ctx, name); err != nil {
		return err
	}
	record, there, err := p.record(ctx, name)
	if err != nil {
		return err
	}
	now, _ := decodeMeta(record)
	if there {
		if err := p.refuse(ctx, name, now); err != nil {
			return err
		}
	}
	if !there || !now.CreatedAt.Equal(m.CreatedAt) {
		return fmt.Errorf("datastore.clickhouse: %s was removed or made again by another af in the meantime; run the command again", name)
	}
	return nil
}

// ensureUser makes the user of a branch, which is called what its database is.
// The rights are one statement that replaces what the user had, so that it never
// has more than these, not even for a moment.
func (p *Provider) ensureUser(ctx context.Context, name string) error {
	if !p.ownUsers {
		return nil
	}
	// The hash and not the password, so that no log of the server has it.
	hash := sha256.Sum256([]byte(datastore.UserPassword(p.server.password, name)))
	how := " IDENTIFIED WITH sha256_hash BY " + quoteString(hex.EncodeToString(hash[:])) +
		" DEFAULT DATABASE " + quoteIdent(name)
	// Tools follow a change in system.parts and system.mutations. The server shows
	// each user only the rows of what it may see, which it does not do in its logs.
	rights := branchRights + " ON " + quoteIdent(name) + ".*, SELECT ON system.parts, SELECT ON system.mutations"
	for _, engine := range branchEngines {
		rights += ", TABLE ENGINE ON " + quoteIdent(engine)
	}
	for _, stmt := range []string{
		"CREATE USER IF NOT EXISTS " + quoteIdent(name) + how,
		"ALTER USER " + quoteIdent(name) + how,
		"GRANT " + rights + " TO " + quoteIdent(name) + " WITH REPLACE OPTION",
	} {
		if err := p.server.exec(ctx, stmt, nil); err != nil {
			return fmt.Errorf("datastore.clickhouse: making the user of %s: %w", name, err)
		}
	}
	return nil
}

func (p *Provider) dropUser(ctx context.Context, name string) error {
	if !p.ownUsers {
		return nil
	}
	if err := p.server.exec(ctx, "DROP USER IF EXISTS "+quoteIdent(name), nil); err != nil {
		return fmt.Errorf("datastore.clickhouse: dropping the user of %s: %w", name, err)
	}
	return nil
}

// branchName resolves a branch to the database that holds it.
func (p *Provider) branchName(ctx context.Context, b provider.Branch) (string, error) {
	list, err := p.ours(ctx)
	if err != nil {
		return "", err
	}
	want := map[string]bool{}
	if b.EnvID != "" {
		want[branchPrefix+shortHash(b.EnvID)] = true
	}
	if b.ProviderRef != "" {
		want[b.ProviderRef] = true
	}
	for _, d := range list {
		if d.meta.Kind == "branch" && want[d.name] {
			return d.name, nil
		}
	}
	if b.EnvID != "" {
		return "", aferrors.Coded(aferrors.AFDB014, "env", b.EnvID)
	}
	return "", aferrors.Coded(aferrors.AFDB004, "version", b.From)
}

// Inventory lists everything this provider holds.
//
// Databases with this provider's marker in their comment and nothing else,
// which is what keeps a leak report from proposing to drop a developer's own
// database on a server they also use for something real.
//
// A branch also carries what it HOLDS, and that is what the fidelity report
// reads. The alternative was a method of its own on the datastore interface,
// and this is the smaller change for the same answer: the engine already asks
// every provider for an inventory, the primary database already reports which
// golden a branch came from through a label of exactly this kind, and a
// provider that cannot say gets a report that says so rather than one that
// guesses.
func (p *Provider) Inventory(ctx context.Context) ([]provider.Resource, error) {
	list, err := p.ours(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]provider.Resource, 0, len(list))
	for _, d := range list {
		labels := map[string]string{"engine": engineName}
		if d.meta.Version != "" {
			labels["version"] = d.meta.Version
		}
		if d.meta.From != "" {
			labels["golden"] = d.meta.From
		}
		if d.meta.Kind == "branch" {
			if tables, rows, ok := p.contentsOf(ctx, d.name); ok {
				labels["tables"] = strconv.Itoa(tables)
				labels["rows"] = strconv.FormatInt(rows, 10)
			}
		}
		out = append(out, provider.Resource{
			Kind:      "database/" + d.meta.Kind,
			ID:        d.name,
			EnvID:     d.meta.EnvID,
			CreatedAt: d.meta.CreatedAt,
			Labels:    labels,
		})
	}
	return out, nil
}

// Health reports whether a branch is reachable.
//
// A branch that is gone is unreachable rather than an error, because teardown
// asks for health and an error here turns a completed teardown into a stuck
// one.
func (p *Provider) Health(ctx context.Context, b provider.Branch) (provider.Health, error) {
	start := p.clock.Now()
	name, err := p.branchName(ctx, b)
	if err != nil {
		return provider.Health{Reachable: false, Detail: "the branch database does not exist"}, nil
	}
	ping, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := p.server.in(name).value(ping, "SELECT toString(1)", nil); err != nil {
		return provider.Health{Reachable: false, Detail: err.Error()}, nil
	}
	return provider.Health{
		Reachable: true, Detail: "answering queries", Latency: p.clock.Since(start),
	}, nil
}

// createDatabase makes one of this provider's databases, with its metadata in
// the comment.
//
// Atomic named rather than left to the server's default, because RENAME TABLE
// between databases and EXCHANGE TABLES both need it, and a server configured
// with Ordinary as its default would fail at the end of a refresh rather than
// at the start of one.
func (p *Provider) createDatabase(ctx context.Context, name string, m meta) error {
	return p.server.exec(ctx, fmt.Sprintf("CREATE DATABASE %s ENGINE = Atomic COMMENT %s",
		quoteIdent(name), quoteString(m.encode())), nil)
}

func (p *Provider) dropDatabase(ctx context.Context, name string) error {
	// A dictionary of another environment can name a table of this one, and must not
	// keep it from being removed.
	if err := p.server.exec(ctx, "DROP DATABASE IF EXISTS "+quoteIdent(name)+
		" SETTINGS check_table_dependencies = 0", nil); err != nil {
		return fmt.Errorf("datastore.clickhouse: dropping %s: %w", name, err)
	}
	return nil
}

// contentsOf reports the tables a branch holds and the rows in them, and false
// when the server would not say.
//
// Read from the server rather than from the metadata the branch was created
// with. That metadata records the tables the golden had at the moment they
// were attached, and a branch is a database an environment then writes to, so
// a report built from it would keep printing the golden's numbers over a store
// whose contents had moved. That is the same defect one level down as the one
// that made a full store read as absent.
//
// Both numbers or neither, because a table count with no row count renders as
// a store that came up empty and the reader cannot tell that from a store that
// really did. Answering false leaves the report saying the provider does not
// record it, which is a sentence somebody can act on.
//
// total_rows is what the server keeps for a MergeTree, exact from its parts,
// so nothing here walks the rows. A table whose engine keeps none, a view or a
// Dictionary, is not counted as a table either: a branch holds the golden's
// MergeTree tables, and a view is a statement rather than data. Only the kinds
// that keep their rows are counted, because the rows of any other kind are not
// this branch's own.
func (p *Provider) contentsOf(ctx context.Context, name string) (tables int, rows int64, ok bool) {
	var found bool
	err := p.asBranch(name).rows(ctx,
		"SELECT toString(count()), toString(ifNull(sum(total_rows), 0)) FROM system.tables "+
			"WHERE database = {db:String} AND total_rows IS NOT NULL AND "+
			"(engine LIKE '%MergeTree' OR engine IN ('Memory', 'Log', 'TinyLog', 'StripeLog', 'Set', 'Join'))",
		map[string]string{"db": name}, func(r [][]byte) error {
			if len(r) != 2 {
				return nil
			}
			t, convErr := strconv.Atoi(strings.TrimSpace(string(r[0])))
			if convErr != nil {
				return convErr
			}
			n, convErr := strconv.ParseInt(strings.TrimSpace(string(r[1])), 10, 64)
			if convErr != nil {
				return convErr
			}
			tables, rows, found = t, n, true
			return nil
		})
	if err != nil || !found {
		return 0, 0, false
	}
	return tables, rows, true
}

// sizeOf reports the bytes a database occupies, and zero when it cannot be
// read.
//
// Best effort on purpose: it is reported to a person and nothing decides
// anything on it, so a server that will not answer system.parts must not turn
// a successful refresh into a failed one.
func (p *Provider) sizeOf(ctx context.Context, name string) int64 {
	v, err := p.server.value(ctx,
		"SELECT toString(sum(bytes_on_disk)) FROM system.parts WHERE active AND database = "+
			"{db:String}", map[string]string{"db": name})
	if err != nil {
		return 0
	}
	var n int64
	if _, err := fmt.Sscan(strings.TrimSpace(v), &n); err != nil {
		return 0
	}
	return n
}

// sortGoldensNewestFirst orders versions the way every caller reads them.
//
// By identifier, which sorts by age because a version identifier begins with
// its timestamp, and that is the same rule the Docker provider uses.
func sortGoldensNewestFirst(v []provider.GoldenVersion) {
	sort.Slice(v, func(i, j int) bool { return v[i].ID > v[j].ID })
}
