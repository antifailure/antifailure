// Package docker is the local database provider, and the reference
// implementation of the provider interface.
//
// It is the provider that needs no account, no credential, and no network:
// everything happens against a Docker daemon the developer already has. That
// makes it the one that has to be right, because it is what a person tries
// first and what every conformance run exercises on every pull request.
//
// The model is deliberately simple. A golden version is a committed image: a
// Postgres container is started, seeded from the source, masked, verified, and
// then committed, so the version is an immutable artifact the daemon already
// knows how to store and reference. A branch is a container started from that
// image, so two branches share nothing, which is what makes isolation a
// property of the design rather than a thing to police.
package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/lock"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Labels the provider stamps on everything it creates.
//
// The leak detector finds resources by these rather than by name, so a
// container an older version created with a different naming scheme is still
// found and cleaned up. A resource with no label is not ours and is never
// touched, which is what keeps the provider from deleting a developer's own
// Postgres container.
// They are aliases rather than copies. Three components create Docker
// resources and the leak detector finds them all by these labels; if each
// declared its own, the one the detector did not know about would be the one
// that leaked.
const (
	LabelManaged = dockerutil.LabelManaged
	LabelKind    = dockerutil.LabelKind
	LabelEnv     = dockerutil.LabelEnv
	LabelGolden  = dockerutil.LabelGolden
	LabelCreated = dockerutil.LabelCreated
	// LabelBranchImage is which database build a branch was asked to run, and
	// the empty string for the golden's own. Read by findBranch, which is what
	// stops a branch already up on one build being adopted for a run that
	// asked for another.
	LabelBranchImage = dockerutil.LabelBranchImage
	// LabelProject, LabelOwnerHost and LabelOwnerPID scope a candidate to the
	// project and the process that started it. See sweepCandidates.
	LabelProject   = dockerutil.LabelProject
	LabelOwnerHost = dockerutil.LabelOwnerHost
	LabelOwnerPID  = dockerutil.LabelOwnerPID
)

// ImageRepo is where golden versions are committed. Using one repository with
// the version as the tag means docker images already lists them in a readable
// form, and docker image rm already knows how to remove one.
const ImageRepo = "antifailure/golden"

// Provider is the Docker backed database provider.
type Provider struct {
	cli   *client.Client
	clock clock.Clock
	// version is the Postgres major to run.
	version int
	// portFrom is where published ports are allocated.
	portFrom int
	// seedSQL is applied to a golden candidate when there is no source
	// database, which is the case for a project that has not connected one yet.
	seedSQL string
	// image, when set, replaces the stock Postgres image this provider would
	// otherwise build from version.
	image string
	// branchImage, when set, is the image branches of a golden run, with the
	// golden's data directory copied onto it, instead of the golden itself.
	//
	// Separate from image and never defaulted from it, because the two say
	// different things. image is what a golden is BUILT on, and it is part of
	// what makes the golden what it is. branchImage is what OPENS a golden
	// somebody else built, which is a comparison's question and nobody else's,
	// so nothing infers it: a provider that quietly rebased whenever the
	// manifest's image had moved since the golden was made would change what
	// every existing project branches, silently, on an upgrade.
	branchImage string
	// extensions are created in a golden candidate before the source is
	// copied into it.
	extensions []string
	// preload are the libraries every container in this chain loads at server
	// start, beyond the statistics module.
	preload []string
	// storageBytes is how large a filesystem the branch's data directory gets
	// of its own. Zero is the layout every manifest written before the key
	// existed asks for: the data directory on the container's writable layer,
	// which is the daemon's own disk.
	storageBytes int64

	// ports remembers what this process allocated, so two branches created in
	// the same run cannot be handed the same port between the probe and the
	// bind.
	ports *dockerutil.PortAllocator

	// project is the ProjectScope of the project this provider works for. Empty
	// means unscoped, and an unscoped provider never sweeps a labelled candidate.
	project string
	// owner is the checkout this provider works for.
	owner *dockerutil.Owner
	// inflight holds the names of candidates this process is building right
	// now, so that a sweep in this process never removes one of them.
	inflight sync.Map
}

// Options configure the provider.
type Options struct {
	// Version is the Postgres major version.
	Version int
	// PortFrom is where to start allocating published ports. Zero resolves
	// AF_PORT_RANGE_START, and the default under that.
	PortFrom int
	// Getenv reads the environment, so that a test can move the port range
	// without moving the process's. Nil reads the process environment.
	Getenv func(string) string
	// SeedSQL initialises a golden candidate when no source is configured.
	SeedSQL string
	// Image is the container image to run Postgres from, instead of the stock
	// one this provider builds from Version.
	//
	// It is what makes a schema using PostGIS, pgvector, TimescaleDB, pg_cron
	// or a table access method out of an extension copyable at all: the stock
	// image carries the contrib modules and nothing else, so the restore stops
	// on the first object whose extension is not there. The declared Version
	// is still checked against what the image's server reports.
	Image string
	// BranchImage is the image branches of a golden run instead of the golden
	// itself, with the golden's data directory copied onto it.
	//
	// It is how one build's data directory is opened by another build, which is
	// what comparing two databases over one golden means: two goldens would be
	// two sets of rows and then every difference is a difference in the data.
	// Empty, which is every caller but a comparison, runs the golden as it
	// always has.
	BranchImage string
	// Extensions are created in a golden candidate, in order, before the
	// source is copied into it. An extension the image carries and nobody
	// created has no types, no operators and no table access methods, so
	// naming an image is half the answer and this is the other half.
	Extensions []string
	// PreloadLibraries are added to shared_preload_libraries, never a
	// replacement for it. An extension such as timescaledb, citus or pg_cron
	// is loaded by the postmaster before any database exists, and a server
	// carrying its catalog entries without its library refuses to start.
	PreloadLibraries []string
	// StorageBytes gives the branch's data directory a filesystem of its own,
	// of this size, instead of leaving it on the container's writable layer.
	//
	// It exists for the disk_fill fault, which is refused before it acts when
	// the data directory sits on the daemon's disk, because filling that would
	// fill the machine rather than the environment. Zero is the layout every
	// manifest written before this key existed asks for.
	StorageBytes int64
	// Project identifies the project the provider works for, as
	// dockerutil.ProjectScope names it. Candidates this provider starts carry
	// it, and its sweep removes only candidates carrying the same value.
	// Empty means unscoped: the provider starts unlabelled candidates and never
	// sweeps a labelled one.
	Project string
	// Owner is the checkout this provider works for. It is written on a branch
	// and its storage, and another checkout's branch is neither used nor
	// removed. Nil checks nothing.
	Owner *dockerutil.Owner
	// Clock is the time source.
	Clock clock.Clock
}

// DefaultPortFrom is where this provider starts allocating when nothing moves
// it. The reasoning about the ephemeral range is on the constant it takes.
const DefaultPortFrom = dockerutil.DefaultPortFrom

// New returns a provider talking to the local Docker daemon.
func New(opts Options) (*Provider, error) {
	if opts.Version == 0 {
		opts.Version = 17
	}
	if opts.PortFrom == 0 {
		from, err := dockerutil.PortRangeFrom(opts.Getenv)
		if err != nil {
			return nil, err
		}
		opts.PortFrom = from
	}
	if opts.Clock == nil {
		opts.Clock = clock.New()
	}
	cli, err := dockerutil.Client()
	if err != nil {
		return nil, err
	}
	return &Provider{
		cli: cli, clock: opts.Clock, version: opts.Version,
		portFrom: opts.PortFrom, seedSQL: opts.SeedSQL,
		image: opts.Image, branchImage: opts.BranchImage,
		extensions: opts.Extensions, preload: opts.PreloadLibraries,
		storageBytes: opts.StorageBytes,
		ports:        dockerutil.NewPortAllocator(opts.PortFrom, cli.ContainerList),
		project:      opts.Project,
		owner:        opts.Owner,
	}, nil
}

// Name identifies the provider.
func (p *Provider) Name() string { return "docker" }

// Capabilities describes what this provider can do.
func (p *Provider) Capabilities() provider.Caps {
	return provider.Caps{
		Branching: true,
		// Reset is destroy and recreate from the same image, which is exact
		// rather than approximate: the sequences come back too, because they
		// are part of the committed filesystem.
		Reset: true,
		// Each branch is its own container with its own writable layer, so
		// storage is copied on write by the daemon's storage driver rather
		// than by anything this provider does.
		CopyOnWrite:     true,
		ProviderMasking: false,
		PooledEndpoints: false,
		// A candidate here is an empty Postgres container that the provider
		// fills, so a subset can be loaded into it instead of the whole source.
		Subsetting: true,
		// The daemon imposes no branch limit. Disk and memory do, and those
		// surface as AF-DB-010 and AF-RUN-020 from the daemon itself, with the
		// numbers the user needs.
		MaxConcurrentBranches: 0,
		ExpectedBranchLatency: 15 * time.Second,
		// Every major the stock postgres image is published for. A golden
		// here is that image with the data committed into it, so the set is
		// the registry's rather than this provider's, and leaving 18 out of it
		// walled off everybody whose production is on the current release with
		// advice that could not be followed: "use a provider that supports
		// Postgres 18" named no such provider, and "upgrade the source" is the
		// wrong direction.
		SupportedVersions: []int{14, 15, 16, 17, 18},
	}
}

// Close releases the daemon client.
func (p *Provider) Close() error {
	if p.cli == nil {
		return nil
	}
	err := p.cli.Close()
	p.cli = nil
	if err != nil {
		return fmt.Errorf("db.docker: close the daemon client: %w", err)
	}
	return nil
}

// RefreshGolden builds a new golden version.
//
// The sequence is the whole point and the order is not negotiable: start a
// candidate, load the data, mask it, verify it, and only then commit. A
// provider that commits before verifying has published an unverified copy, and
// a provider that verifies before masking has attested to the unmasked data,
// which is worse than not verifying at all.
func (p *Provider) RefreshGolden(ctx context.Context, spec provider.GoldenSpec) (_ provider.GoldenVersion, failed error) {
	if !p.Capabilities().Supports(spec.Version) {
		return provider.GoldenVersion{}, aferrors.Coded(aferrors.AFDB003,
			"found", strconv.Itoa(spec.Version),
			"supported", joinInts(p.Capabilities().SupportedVersions))
	}

	// Sweep orphaned candidates first.
	//
	// A candidate exists only while a refresh is building it, and nothing ever
	// branches from one. The deferred removal below handles the ordinary paths,
	// but a killed process, a machine that slept, or a daemon restart leaves
	// one behind, and a leaked Postgres container holds a port and a few
	// hundred megabytes. The sweep heals that, but only ever removes a
	// candidate that is genuinely abandoned: it is project scoped, it checks
	// that the refresh which started the candidate is no longer running, and
	// it requires the candidate to be old. Those three together decide, not
	// age alone, because a refresh of a large database can run far longer than
	// any fixed age and an age-only sweep would kill it mid-build.
	p.sweepCandidates(ctx)

	candidate := fmt.Sprintf("af-candidate-%d", clock.Stamp(p.clock))
	img := p.imageFor(spec.Version)
	// Registered before the start, so that a sweep in this process cannot
	// remove the candidate this refresh is about to create. Deferred so that
	// it is released on every path, after the container removal below.
	p.inflight.Store(candidate, struct{}{})
	defer p.inflight.Delete(candidate)
	c, err := p.start(ctx, candidate, img, p.candidateLabels(), p.preload, nil)
	if err != nil {
		return provider.GoldenVersion{}, err
	}
	// The candidate is removed whatever happens. A failed refresh that leaves
	// a running Postgres behind is exactly the kind of leak the journal exists
	// to catch, and not creating it is better than catching it. The wait is
	// bounded so that a dead daemon does not make an interrupt wait forever.
	defer func() {
		if errors.Is(failed, provider.ErrKeepDatabase) {
			return
		}
		cleanupCtx, cancel := dockerutil.CleanupContext(ctx)
		defer cancel()
		_ = p.remove(cleanupCtx, c.id)
	}()

	conn := p.connString(c.port, c.password)
	if err := spec.AskToWrite(ctx, conn); err != nil {
		return provider.GoldenVersion{}, err
	}
	if err := p.openWithOwnPassword(ctx, conn, c.id, c.password); err != nil {
		return provider.GoldenVersion{}, err
	}
	// Both of these run against the candidate and before anything is loaded
	// into it, which is the only point at which either is cheap. A version
	// mismatch discovered after the copy has cost the whole copy, and an
	// extension created after the restore is too late for the restore that
	// needed it.
	if err := p.versionMatches(ctx, conn, spec.Version, img); err != nil {
		return provider.GoldenVersion{}, err
	}
	if err := p.createExtensions(ctx, conn, img); err != nil {
		return provider.GoldenVersion{}, err
	}
	if err := p.loadSource(ctx, conn, spec); err != nil {
		return provider.GoldenVersion{}, err
	}

	if spec.Mask != nil {
		if err := spec.Mask(ctx, conn); err != nil {
			return provider.GoldenVersion{}, fmt.Errorf("db.docker: mask the golden candidate: %w", err)
		}
	}
	attestation := ""
	if spec.Verify != nil {
		attestation, err = spec.Verify(ctx, conn)
		if err != nil {
			// Nothing is committed. The candidate is removed by the deferred
			// call above, so a failed verification leaves no artifact anyone
			// could branch by accident.
			return provider.GoldenVersion{}, fmt.Errorf("db.docker: verify the golden candidate: %w", err)
		}
	}

	// A clean shutdown flushes Postgres's buffers before the commit. Without
	// it the image holds a database that has to recover on every start, which
	// turns a two second branch into a fifteen second one.
	if err := p.stop(ctx, c.id); err != nil {
		return provider.GoldenVersion{}, err
	}

	version := provider.NewGoldenVersionID(p.clock.Now(), spec.RulesHash)
	tag := ImageRepo + ":" + version
	// The metadata goes on the image, because the image is the only part of a
	// golden that outlives the process that made it. Without this, a version
	// read back by ListGoldens carries only what its tag encodes, so the rules
	// digest is empty and the attestation is gone, and everything downstream
	// that reads either one is silently inert.
	//
	// The attestation is a signed JSON document, and a label holds a string,
	// so it is encoded rather than embedded: a raw one carries quotes and
	// newlines through a Dockerfile LABEL instruction, which is a parser this
	// has no reason to argue with.
	changes := []string{
		`LABEL ` + LabelManaged + `=` + dockerutil.ManagedValue,
		`LABEL ` + LabelKind + `=golden`,
		// A storage helper made from this image publishes no port.
		`LABEL ` + dockerutil.LabelHostPort + `=""`,
		// The candidate's own password, which the commit would otherwise keep
		// in the golden's configuration.
		`ENV POSTGRES_PASSWORD=`,
	}
	if spec.RulesHash != "" {
		changes = append(changes, `LABEL `+dockerutil.LabelRules+`=`+spec.RulesHash)
	}
	if spec.Provenance != "" {
		changes = append(changes, `LABEL `+dockerutil.LabelProvenance+`=`+spec.Provenance)
	}
	// What this golden's server was started with, so that a branch of it can
	// be started the same way. A library like timescaledb is loaded by the
	// postmaster and a server holding its catalog entries without it refuses
	// to start, so a branch taken by a tree whose manifest has since stopped
	// naming the library would be a container that never comes up, out of a
	// golden that is perfectly good. Written even when the list is empty is
	// wrong, hence the guard: an absent label and a label meaning "nothing"
	// are different for a golden built before this existed, and only the
	// absent one should fall back to what the manifest says.
	if len(p.preload) > 0 {
		changes = append(changes, `LABEL `+dockerutil.LabelPreload+`=`+strings.Join(p.preload, ","))
	}
	if attestation != "" {
		changes = append(changes, attestationLabels(attestation)...)
	}
	if _, err := p.cli.ContainerCommit(ctx, c.id, client.ContainerCommitOptions{
		Reference: tag,
		Comment:   "Antifailure golden " + version,
		Changes:   changes,
	}); err != nil {
		return provider.GoldenVersion{}, fmt.Errorf("db.docker: commit the golden image: %w", err)
	}

	gv := provider.GoldenVersion{
		ID: version, CreatedAt: p.clock.Now().UTC(), RulesHash: spec.RulesHash,
		Provenance: spec.Provenance,
		Verified:   spec.Verify != nil, Attestation: attestation, ProviderRef: tag,
	}
	if info, err := p.cli.ImageInspect(ctx, tag); err == nil {
		gv.SizeBytes = info.Size
	}
	return gv, nil
}

// candidateLabels are the labels every candidate carries: what it is, the
// project it belongs to, and the process building it, which is what a later
// sweep reads to tell a running refresh from an abandoned one.
func (p *Provider) candidateLabels() map[string]string {
	labels := map[string]string{LabelKind: "candidate"}
	if p.project != "" {
		labels[LabelProject] = p.project
	}
	host, _ := os.Hostname()
	labels[LabelOwnerHost] = host
	labels[LabelOwnerPID] = strconv.Itoa(os.Getpid())
	return labels
}

const (
	// abandonedAfter is how old a candidate must be before its owner can be
	// considered gone. It is only the second condition: a candidate younger
	// than this is never removed, whatever its owner, and an older one is
	// removed only when its owner is also gone. It is not a limit on how long a
	// refresh may run. A large database can take well over this, which is why
	// the owner check, not the age, is what protects a refresh in progress.
	abandonedAfter = 15 * time.Minute
	// candidateHardCap is the age past which a candidate is removed whatever
	// its owner says. No refresh runs for a day. The cap also covers a process
	// id the operating system has since handed to something else, and an owner
	// on another host, which liveness cannot judge.
	candidateHardCap = 24 * time.Hour
)

// sweepCandidates removes candidate containers that no refresh is still
// building. It is run at the start of every refresh and is best effort: a
// failed listing leaves the candidates alone, and the next refresh tries
// again.
//
// The sweep is scoped to the project. The daemon is shared by every project on
// the machine, so a candidate another project started is never touched, even
// when it is old. A candidate with no project label was started by a release
// that did not record an owner, so nothing can say whether it is still in use;
// it is removed only past candidateHardCap. A labelled candidate of this
// project is removed when it is older than abandonedAfter and its owner
// process is gone on this host, and always once it passes candidateHardCap.
func (p *Provider) sweepCandidates(ctx context.Context) {
	list, err := p.listContainers(ctx, "candidate")
	if err != nil {
		return // sweeping is opportunistic; a refresh must not fail because of it
	}
	now := p.clock.Now()
	for _, c := range list {
		if p.candidateAbandoned(c, now) {
			_ = p.remove(ctx, c.ID)
		}
	}
}

// candidateAbandoned reports whether a candidate container may be removed at
// the given instant. It is the whole decision sweepCandidates makes, so that it
// can be tested without a daemon.
//
// A candidate is removed only when every one of these holds. It is not being
// built by this process. It belongs to this project, or it is an unlabelled
// legacy candidate. It is older than abandonedAfter, or past candidateHardCap
// whatever its owner. Its owner is not alive, unless it is past the hard cap.
// Each condition guards against a different way of killing a refresh that is
// still running, so dropping any one of them reintroduces that failure.
func (p *Provider) candidateAbandoned(c container.Summary, now time.Time) bool {
	name, _, _ := strings.Cut(strings.TrimSpace(dockerutil.FirstName(c.Names)), anotherAttempt)
	if _, inflight := p.inflight.Load(name); inflight {
		return false
	}
	// The hard cap comes before the project check: a candidate holds a copy
	// of data, and one whose project never runs again must still go.
	age := now.Sub(candidateCreated(c))
	if age > candidateHardCap {
		return true
	}
	owner := c.Labels[LabelProject]
	if owner != "" && owner != p.project {
		return false
	}
	if owner == "" {
		// Legacy: nothing records who is building it, so it waits for the cap.
		return false
	}
	if age <= abandonedAfter {
		return false
	}
	if o, ok := candidateOwner(c); ok && lock.Alive(o) {
		return false
	}
	return true
}

// candidateCreated is when a candidate was started. The label is the
// provider's own record and is preferred. When it is missing or does not parse,
// the daemon's creation time is used instead. An unreadable label must never
// make a candidate look ancient, which is why there is no zero-value fallback.
func candidateCreated(c container.Summary) time.Time {
	if created, err := time.Parse(time.RFC3339, c.Labels[LabelCreated]); err == nil {
		return created
	}
	return time.Unix(c.Created, 0)
}

// candidateOwner is the process that started a candidate, as far as its
// labels say. The second result is false when the labels do not name one.
func candidateOwner(c container.Summary) (lock.Owner, bool) {
	pid, err := strconv.Atoi(c.Labels[LabelOwnerPID])
	if err != nil || pid <= 0 {
		return lock.Owner{}, false
	}
	return lock.Owner{PID: pid, Host: c.Labels[LabelOwnerHost]}, true
}

// loadSource fills a candidate from the source database, or from the seed when
// there is no source.
func (p *Provider) loadSource(ctx context.Context, target secrets.Value, spec provider.GoldenSpec) error {
	if spec.Load != nil && !spec.SourceURL.IsZero() &&
		!strings.Contains(spec.SourceURL.Reveal(), "@source/") {
		// The engine is loading this one, because the manifest asked for a
		// slice rather than the whole database. The provider's job was to
		// produce the empty candidate, which it has.
		return spec.Load(ctx, spec.SourceURL, target)
	}
	if spec.SourceURL.IsZero() || strings.Contains(spec.SourceURL.Reveal(), "@source/") {
		// No real source. A project that has not connected production yet
		// still needs a schema to branch, and the seed is what provides it.
		if p.seedSQL == "" {
			return nil
		}
		return p.execSQL(ctx, target, p.seedSQL)
	}
	return p.copyDatabase(ctx, spec.SourceURL, target)
}

// ListGoldens returns published versions, newest first.
func (p *Provider) ListGoldens(ctx context.Context) ([]provider.GoldenVersion, error) {
	images, err := p.cli.ImageList(ctx, client.ImageListOptions{
		Filters: make(client.Filters).Add("reference", ImageRepo+":*"),
	})
	if err != nil {
		return nil, fmt.Errorf("db.docker: list golden images: %w", err)
	}
	var out []provider.GoldenVersion
	for _, img := range images.Items {
		for _, tag := range img.RepoTags {
			id, ok := strings.CutPrefix(tag, ImageRepo+":")
			if !ok {
				continue
			}
			gv := provider.GoldenVersion{
				ID: id, CreatedAt: time.Unix(img.Created, 0).UTC(),
				SizeBytes: img.Size, ProviderRef: tag,
				RulesHash:  img.Labels[dockerutil.LabelRules],
				Provenance: img.Labels[dockerutil.LabelProvenance],
			}
			gv.Attestation = attestationFrom(img.Labels)
			// Read from the attestation rather than assumed.
			//
			// This said Verified: true for every image, with a comment
			// reasoning that a committed image only exists because
			// verification passed. Half of that is true: a verification that
			// fails never commits. The half that is not is that a refresh with
			// no verifier at all commits too, and RefreshGolden records that
			// honestly as Verified: false. Nothing read the honest value:
			// pickGolden reads this path, so the false was overwritten with
			// true on the way back in and an unverified golden was branched by
			// af up exactly as if it had been checked.
			//
			// The attestation is the durable record, written as a label at
			// commit time and only ever produced by a verifier that ran and
			// returned. So no new label and no migration: a golden that was
			// verified stays verified, and one that never was now says so and
			// costs its owner the one refresh pickGolden's comment describes.
			gv.Verified = gv.Attestation != ""
			out = append(out, gv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// describeGoldens names the versions that exist, for a message about one that
// does not.
//
// Best effort and never an error: this runs on a path that has already failed,
// and a listing that fails too must not replace the caller's problem with its
// own.
func (p *Provider) describeGoldens(ctx context.Context) string {
	versions, err := p.ListGoldens(ctx)
	if err != nil {
		return "the available versions could not be listed: " + err.Error()
	}
	if len(versions) == 0 {
		return "no golden versions exist on this daemon"
	}
	ids := make([]string, 0, len(versions))
	for _, v := range versions {
		ids = append(ids, v.ID)
	}
	// Newest first, and capped. A daemon holding fifty goldens should not turn
	// one error into a page.
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	if len(ids) > 5 {
		return fmt.Sprintf("%s and %d more", strings.Join(ids[:5], ", "), len(ids)-5)
	}
	return strings.Join(ids, ", ")
}

// DestroyGolden removes a version, refusing one a branch still depends on.
func (p *Provider) DestroyGolden(ctx context.Context, version string) error {
	tag := ImageRepo + ":" + version
	branches, err := p.listContainers(ctx, "branch")
	if err != nil {
		return err
	}
	for _, c := range branches {
		if c.Labels[LabelGolden] == version {
			// Removing the image underneath a running container would leave an
			// environment whose data disappears when it restarts.
			return aferrors.Coded(aferrors.AFDB005, "version", version, "count", "1")
		}
	}
	// The copies of this version's data directory onto other builds go with it.
	//
	// PruneChildren does not reach them and cannot: a copy is built FROM the
	// other build's image, so the golden is not its parent. Without this a
	// destroyed golden leaves a full sized image per build that ever opened it,
	// labelled managed, which is a leak the detector would report against this
	// provider and nothing would ever collect.
	//
	// THE LISTING'S OWN FAILURE IS RAISED HERE, and treating it as "no copies"
	// was the defect. This is the only moment anything can find them: the copies
	// are labelled with the golden version, and the version is about to stop
	// existing, so a daemon that would not list for one second turns a transient
	// failure into a permanent leak of a full sized image per build that ever
	// opened this golden. The inventory caller below wants the opposite and still
	// gets it.
	copies, err := p.rebasedOrError(ctx, version)
	if err != nil {
		return fmt.Errorf("db.docker: the copies of golden %s onto other builds could not be "+
			"listed, so the golden is not removed: removing it now would leave them with "+
			"nothing left to find them by: %w", version, err)
	}
	for _, r := range copies {
		if _, rerr := p.cli.ImageRemove(ctx, r.ref, client.ImageRemoveOptions{}); rerr != nil &&
			!cerrdefs.IsNotFound(rerr) {
			return fmt.Errorf("db.docker: remove the copy %s of golden %s: %w", r.ref, version, rerr)
		}
	}
	_, err = p.cli.ImageRemove(ctx, tag, client.ImageRemoveOptions{PruneChildren: true})
	if err != nil && !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("db.docker: remove the golden image %s: %w", version, err)
	}
	return nil
}

// rebasedImage is one copy of a golden's data directory onto another build.
type rebasedImage struct {
	ref     string
	version string
	created time.Time
}

// rebased names the copies of goldens onto other builds, all of them when
// version is empty and one golden's when it is not, and never fails.
//
// THE TWO CALLERS WANT OPPOSITE THINGS FROM "I COULD NOT LOOK", and the first
// version of this gave them the same thing. For the INVENTORY, which is only
// ever adding to a list of what exists, an empty answer from a daemon that would
// not list is the honest reading: it describes what it could see and no decision
// turns on it. For DESTROY it is the opposite, because destroy ACTS on the
// answer: it is the last moment anything can find these copies, since they are
// labelled with a golden version that is about to stop existing, so reading a
// failed listing as "there are none" leaks them forever. So the inventory keeps
// this, and destroy uses rebasedOrError.
func (p *Provider) rebased(ctx context.Context, version string) []rebasedImage {
	out, err := p.rebasedOrError(ctx, version)
	if err != nil {
		return nil
	}
	return out
}

// rebasedOrError is the same listing for the caller that acts on it.
func (p *Provider) rebasedOrError(ctx context.Context, version string) ([]rebasedImage, error) {
	filters := []string{LabelKind, rebaseKind}
	if version != "" {
		filters = append(filters, LabelGolden, version)
	}
	images, err := p.cli.ImageList(ctx, client.ImageListOptions{
		Filters: dockerutil.Filter(filters...),
	})
	if err != nil {
		return nil, fmt.Errorf("list the copies of goldens onto other builds: %w", err)
	}
	var out []rebasedImage
	for _, img := range images.Items {
		for _, tag := range img.RepoTags {
			if !strings.HasPrefix(tag, RebaseRepo+":") {
				continue
			}
			out = append(out, rebasedImage{
				ref: tag, version: img.Labels[LabelGolden],
				created: time.Unix(img.Created, 0).UTC(),
			})
		}
	}
	return out, nil
}

// Branch creates a database for an environment from a golden version.
func (p *Provider) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	// Idempotency first. A retry after a timeout must find the branch this
	// call may already have created, or the first attempt's container becomes
	// an orphan nobody has an identifier for.
	if existing, ok, err := p.findBranch(ctx, envID); err != nil {
		return provider.Branch{}, err
	} else if ok {
		// An engine that was killed between the start and the password leaves a
		// running branch that answers to its golden's password only.
		if err := p.adoptPassword(ctx, existing.ProviderRef); err != nil {
			return provider.Branch{}, err
		}
		return existing, nil
	}

	tag := ImageRepo + ":" + version
	info, err := p.cli.ImageInspect(ctx, tag)
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			// What DOES exist, at the moment the missing one was asked for.
			//
			// For a person this is the difference between "that version is
			// gone" and being told which versions they could have asked for
			// instead, without running a second command.
			//
			// It is also the evidence the conformance suite's intermittent
			// "the golden version no longer exists" has never produced. That
			// failure has survived two repairs, and the thing nobody has is a
			// listing taken at the instant it happened: whether the image is
			// absent, or present under a different tag, or one of several that
			// look alike. A flake that reappears with this attached is a bug
			// with evidence rather than a third guess.
			// Wrapped rather than added as a catalog field. The message
			// template fills a missing field by printing the placeholder
			// verbatim, and six other call sites raise this code without an
			// "available" value, so putting it in the template would show
			// those callers a literal {available}.
			return provider.Branch{}, fmt.Errorf("%w Available: %s",
				aferrors.Coded(aferrors.AFDB004, "version", version),
				p.describeGoldens(ctx))
		}
		return provider.Branch{}, fmt.Errorf("db.docker: inspect the golden image: %w", err)
	}

	// Which image this branch's server comes out of. The golden's own unless a
	// caller asked for a different build to open it, in which case the golden's
	// data directory is copied onto that build first and the branch starts from
	// the result. The golden's LABELS are still read from the golden itself,
	// above: a copy carries the files and not the record of how the server that
	// wrote them was started, and starting a branch without a library the
	// postmaster needs produces a server that refuses to start at all.
	run := tag
	if p.branchImage != "" {
		run, err = p.rebase(ctx, tag, version)
		if err != nil {
			return provider.Branch{}, err
		}
	}

	// The data directory's own filesystem, when the manifest asked for one.
	//
	// Before the container, because the container mounts it: a branch created
	// first and given the volume afterwards would have spent its first start
	// on the writable layer, which is the layout this key exists to leave.
	//
	// AFTER THE COPY ONTO THE OTHER BUILD AND FILLED FROM ITS RESULT, which is
	// the one thing these two features have to agree about. A declared
	// filesystem is mounted over the data directory, so it is the volume and not
	// the image layer that the branch's server actually opens: filling it from
	// the golden while the branch ran another build would leave the pairing
	// resting on two images that agree by coincidence. They do hold byte
	// identical data directories today, so nothing observable turns on it, and
	// one statement of where this branch's data comes from still beats two.
	// Safe because the anchor bypasses the image's entrypoint and never starts a
	// postmaster, so a build that cannot open this data directory refuses it at
	// branchReady, where the refusal is the designed finding, rather than inside
	// a volume fill that would report it as a failed copy.
	var storage string
	if p.storageBytes > 0 {
		storage, err = p.ensureStorage(ctx, envID, run)
		if err != nil {
			return provider.Branch{}, err
		}
	}

	name := branchName(envID)
	c, err := p.start(ctx, name, run, p.owner.Mark(map[string]string{
		LabelKind:   "branch",
		LabelEnv:    envID,
		LabelGolden: version,
		// Which build was ASKED for, not the rebased tag the container was
		// actually started from. The tag carries a digest of the reference and
		// nobody chose it; the answer findBranch needs is whether a branch
		// already up is the one this caller asked for, and that question is
		// about the image the caller named.
		LabelBranchImage: p.branchImage,
	}), p.branchPreload(goldenLabels(info)), p.storageMount(storage))
	if err != nil {
		return provider.Branch{}, err
	}
	b := provider.Branch{
		EnvID: envID, From: version, ProviderRef: c.id, CreatedAt: p.clock.Now().UTC(), New: true,
	}
	conn := p.connString(c.port, c.password)
	if err := p.branchReady(ctx, conn, c.id, version, c.password); err != nil {
		// Removed, because it may still answer to its golden's password. The
		// branch is returned all the same, so that the caller's record of it is
		// settled and whatever else belongs to it is torn down.
		cleanupCtx, cancel := dockerutil.CleanupContext(ctx)
		defer cancel()
		_ = p.remove(cleanupCtx, c.id)
		return b, err
	}
	// The manifest's extensions, on the path everybody is actually on.
	//
	// Creating them in the candidate is necessary and is not sufficient, and
	// the gap between those two was the whole of this bug. A project builds
	// one golden and branches it for the rest of its life, the golden's
	// identity does not depend on the extension list, and `extensions:` is
	// added on the branch where the migration that needs it is being written.
	// So the ordinary sequence was: golden exists, manifest gains postgis,
	// `af up` branches the golden it already had, and the environment came up
	// green with the extension simply absent. AF-DB-040 fired on the first
	// golden, which is the run nobody takes twice, and never again.
	//
	// It names the image the MANIFEST declares rather than the golden's own
	// tag, because that is the one in the remedy and the only one anybody can
	// act on: antifailure/golden:gv_... is a commit of it and changing it is
	// not a thing a person can do.
	//
	// IF NOT EXISTS carries the cost of the ordinary case, which is a golden
	// that already has every one of them: one statement each that finds the
	// extension present and writes nothing.
	if err := p.createExtensions(ctx, conn, p.branchImageOrDeclared()); err != nil {
		// The branch is returned with the error for the same reason the
		// readiness failure above returns it: the container exists, and a
		// refusal that leaks the container it refused on is a leak nobody is
		// holding an identifier for.
		return b, err
	}
	return b, nil
}

// goldenLabels reads an inspected image's labels, which live under its config
// rather than beside it the way a container listing's do. Nil config is an
// image the daemon described without one, and an empty map is the honest
// reading of that.
func goldenLabels(info client.ImageInspectResult) map[string]string {
	if info.Config == nil {
		return nil
	}
	return info.Config.Labels
}

// branchPreload is what a branch of this golden loads at server start.
//
// The golden's own record wins over what the manifest currently says, and that
// ordering is the whole reason the label exists. A golden built with
// timescaledb preloaded holds an extension whose library the postmaster loads
// before any database is opened; start a container from that image without the
// library and Postgres refuses to start with "the extension must be loaded via
// shared_preload_libraries", so removing the line from the manifest would
// break every branch of every golden built before the removal, which is a
// worse answer than the golden being out of date.
//
// A golden with no such label is one built before this was recorded, or one
// built with nothing extra. Both fall back to the manifest, which is the only
// other source there is, and neither can be made worse by it: the fallback can
// only ADD libraries to a server, and a library the image does not carry fails
// loudly at start rather than producing a golden that looks right.
func (p *Provider) branchPreload(labels map[string]string) []string {
	recorded := strings.Split(labels[dockerutil.LabelPreload], ",")
	var out []string
	for _, lib := range recorded {
		if lib = strings.TrimSpace(lib); lib != "" {
			out = append(out, lib)
		}
	}
	if len(out) == 0 {
		return p.preload
	}
	return out
}

// Reset returns a branch to its golden state.
//
// It destroys and recreates from the same image rather than replaying a dump,
// which makes the result exact: the sequences, the visibility map, and the
// planner statistics all come back, because they are part of the committed
// filesystem. A reset that rewinds rows but not sequences produces a primary
// key collision on the next insert, which surfaces as an application bug
// nobody can reproduce.
func (p *Provider) Reset(ctx context.Context, b provider.Branch) error {
	if err := p.Destroy(ctx, b); err != nil {
		return err
	}
	_, err := p.Branch(ctx, b.From, b.EnvID)
	return err
}

// Destroy removes a branch. Removing one that is already gone succeeds.
//
// Both the recorded reference and the deterministic name are removed, and that
// is not belt and braces. Reset replaces the container, so a caller holding a
// branch from before a reset has a reference to something already gone while
// the replacement is still running. Teardown by the stale reference alone
// would report success and leave a Postgres container behind, which is exactly
// the leak the whole journal exists to prevent.
func (p *Provider) Destroy(ctx context.Context, b provider.Branch) error {
	refs := map[string]bool{}
	if b.ProviderRef != "" {
		refs[b.ProviderRef] = true
	}
	if b.EnvID != "" {
		refs[branchName(b.EnvID)] = true
	}
	if len(refs) == 0 {
		return fmt.Errorf("db.docker: the branch has neither an identifier nor an environment")
	}
	for ref := range refs {
		if err := p.remove(ctx, ref); err != nil {
			return err
		}
	}
	// The anchor and the volume go with the branch, and they go unconditionally
	// rather than only when this process was the one that asked for them. A
	// teardown by a build that has the key switched off must still collect what
	// a build with it on created, or the leak is a running container and a
	// volume holding somebody's data directory.
	if b.EnvID != "" {
		if err := p.removeStorage(ctx, b.EnvID); err != nil {
			return err
		}
	}
	return nil
}

// CheckOwner refuses an environment whose branch or storage another checkout
// made. An environment with neither is refused to nobody.
func (p *Provider) CheckOwner(ctx context.Context, envID string) error {
	if p.owner == nil {
		return nil
	}
	containers, err := p.listContainers(ctx, "")
	if err != nil {
		return err
	}
	for _, c := range containers {
		if c.Labels[LabelEnv] == envID && ofBranch(c.Labels) {
			if err := p.owner.Check(ctx, c.Labels, "the environment "+envID); err != nil {
				return err
			}
		}
	}
	return nil
}

// ofBranch reports whether a container is a branch or holds one's storage.
// Every other container of this provider is a golden being made, which has no
// environment.
func ofBranch(labels map[string]string) bool {
	return labels[LabelKind] == dockerutil.KindBranch || labels[LabelKind] == dockerutil.KindStorage
}

// ConnString returns a connection string for a branch.
func (p *Provider) ConnString(ctx context.Context, b provider.Branch, mode provider.ConnMode) (secrets.Value, error) {
	if mode == provider.ConnPooled {
		// Declaring a capability this provider does not have would make the
		// conformance suite pass a behavior it should skip.
		return secrets.Value{}, provider.ErrUnsupported
	}

	// The deterministic name is tried first, and the recorded reference second.
	//
	// Reset destroys the container and creates a new one, so a caller holding
	// a Branch from before the reset has a provider reference that no longer
	// exists. The name is derived from the environment identifier and survives,
	// which is the whole reason it is derived rather than generated.
	var refs []string
	if b.EnvID != "" {
		refs = append(refs, branchName(b.EnvID))
	}
	if b.ProviderRef != "" {
		refs = append(refs, b.ProviderRef)
	}

	var lastErr error
	for _, ref := range refs {
		info, err := p.cli.ContainerInspect(ctx, ref, client.ContainerInspectOptions{})
		if err != nil {
			lastErr = err
			continue
		}
		port, perr := publishedPort(info.Container.NetworkSettings.Ports)
		if perr != nil {
			lastErr = perr
			continue
		}
		// The password is this container's own, read back from the environment
		// it was started with rather than held anywhere. A container started by
		// an older release carries the former shared constant in the same
		// variable, so this connects to that one too.
		password, ok := passwordFromContainer(info.Container.Config)
		if !ok {
			lastErr = fmt.Errorf("db.docker: the branch container %s declares no password", ref)
			continue
		}
		return p.connString(port, password), nil
	}
	if lastErr != nil && cerrdefs.IsNotFound(lastErr) {
		// Which of the two this is depends on what was asked for, and getting
		// it wrong sends somebody to the wrong command.
		//
		// A branch asked for by environment carries no From, so reporting a
		// missing GOLDEN here printed "The golden version  no longer exists"
		// with a hole where the name goes, and told the reader to run
		// `af golden list` about a golden that was never the problem. The
		// problem is that nothing has been branched yet, and the answer is
		// `af up`. Found by running `af mask plan` in a fresh checkout, which
		// is the first thing anybody would try.
		if b.From == "" {
			return secrets.Value{}, aferrors.Coded(aferrors.AFDB014, "env", b.EnvID)
		}
		return secrets.Value{}, aferrors.Coded(aferrors.AFDB004, "version", b.From)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("the branch has no identifier")
	}
	return secrets.Value{}, fmt.Errorf("db.docker: resolve the branch connection: %w", lastErr)
}

// BranchByRef implements provider.BranchFinder. Docker takes a name as well as an id, and a
// container that only has the name is another one.
func (p *Provider) BranchByRef(ctx context.Context, b provider.Branch, _ string) (provider.BranchState, error) {
	state := provider.BranchState{Account: "Docker at " + p.cli.DaemonHost()}
	info, err := p.cli.ContainerInspect(ctx, b.ProviderRef, client.ContainerInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return state, nil
	}
	if err != nil {
		return state, fmt.Errorf("db.docker: look for the container %s: %w", b.ProviderRef, err)
	}
	state.There = strings.HasPrefix(info.Container.ID, b.ProviderRef)
	return state, nil
}

// Inventory lists what this provider currently holds.
//
// It reports containers and images by label rather than by name, so a resource
// an older version created under a different naming scheme is still found. A
// resource with no label is not ours and never appears here, which is what
// keeps the leak detector from proposing to delete a developer's own database.
func (p *Provider) Inventory(ctx context.Context) ([]provider.Resource, error) {
	var out []provider.Resource

	containers, err := p.listContainers(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, c := range containers {
		switch c.Labels[LabelKind] {
		// The storage anchor is this provider's too, and it has to appear
		// here. A container the leak detector cannot see is one that leaks
		// silently, and this one holds a volume open as well, so the volume
		// would leak behind it.
		case "golden", "candidate", "branch", dockerutil.KindStorage:
		default:
			// Only what this provider owns. The label set is shared with the
			// runtime, so listing every managed container would report the
			// environment's own services as database resources, and a leak
			// check comparing before and after would blame this provider for
			// containers another one created. That is exactly what happened
			// the first time the suites ran in parallel.
			continue
		}
		out = append(out, provider.Resource{
			Kind:      "container/" + c.Labels[LabelKind],
			ID:        c.ID,
			EnvID:     c.Labels[LabelEnv],
			CreatedAt: time.Unix(c.Created, 0).UTC(),
			Labels: map[string]string{
				"name":   strings.TrimPrefix(dockerutil.FirstName(c.Names), "/"),
				"golden": c.Labels[LabelGolden],
				"state":  string(c.State),
			},
		})
	}

	// The data directory volumes, for the same reason. A volume is the one
	// resource in this provider that holds data, so a leaked one is not just
	// space: it is somebody's data directory sitting on a machine after the
	// environment that made it is gone.
	volumes, err := p.cli.VolumeList(ctx, client.VolumeListOptions{Filters: dockerutil.Filter()})
	if err != nil {
		return nil, fmt.Errorf("db.docker: list volumes: %w", err)
	}
	for _, v := range volumes.Items {
		if v.Labels[LabelKind] != dockerutil.KindVolume {
			continue
		}
		created, _ := time.Parse(time.RFC3339, v.CreatedAt)
		out = append(out, provider.Resource{
			Kind: "volume/data", ID: v.Name, EnvID: v.Labels[LabelEnv], CreatedAt: created.UTC(),
			Labels: map[string]string{"name": v.Name, "size": v.Options["o"]},
		})
	}

	goldens, err := p.ListGoldens(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range goldens {
		out = append(out, provider.Resource{
			Kind: "image/golden", ID: g.ProviderRef, CreatedAt: g.CreatedAt,
			Labels: map[string]string{"version": g.ID, "size": strconv.FormatInt(g.SizeBytes, 10)},
		})
	}
	// The copies of goldens onto other builds, reported as resources of their
	// own, because they are full sized images this provider created and a
	// resource a leak detector cannot see is a resource that leaks.
	//
	// ONE listing for all of them rather than one per golden: a daemon holding
	// thirty goldens would otherwise make thirty calls to answer a question that
	// one call answers, and `af env list` runs this.
	for _, r := range p.rebased(ctx, "") {
		out = append(out, provider.Resource{
			Kind: "image/rebased", ID: r.ref, CreatedAt: r.created,
			Labels: map[string]string{"version": r.version},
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
		return provider.Health{Reachable: false, Detail: "the branch container does not exist"}, nil
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := p.ping(pingCtx, conn); err != nil {
		return provider.Health{Reachable: false, Detail: err.Error()}, nil
	}
	return provider.Health{Reachable: true, Detail: "accepting connections", Latency: p.clock.Since(start)}, nil
}

// branchName is derived from the environment identifier, so that a retry after
// a crash finds the same container without needing the journal to be intact.
func branchName(envID string) string { return "af-db-" + envID }

func joinInts(v []int) string {
	parts := make([]string, len(v))
	for i, n := range v {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}

func publishedPort(ports network.PortMap) (int, error) {
	for _, bindings := range ports {
		for _, b := range bindings {
			if n, err := strconv.Atoi(b.HostPort); err == nil && n > 0 {
				return n, nil
			}
		}
	}
	return 0, fmt.Errorf("db.docker: the branch container publishes no port")
}

// freePort delegates to the shared allocator, which remembers what this
// process handed out so that two branches created in one run cannot be given
// the same port between the probe and the bind.
func (p *Provider) freePort(ctx context.Context) (int, error) { return p.ports.Free(ctx) }

// AttachToNetwork connects a branch's container to a network under an alias.
//
// It exists because the connection string this provider hands out points at
// the host's loopback address, and a service running in a container is not on
// the host's loopback. Rather than teach the provider about environments, the
// runtime asks it to join a network and says what to call it there.
//
// Idempotent: a container already on the network is left alone, because Up
// runs again on every push and reconnecting would be an error every time
// after the first.
func (p *Provider) AttachToNetwork(ctx context.Context, ref, networkID, alias string) (int, error) {
	insp, err := p.cli.ContainerInspect(ctx, ref, client.ContainerInspectOptions{})
	if err != nil {
		return 0, pgcopy.Unreachable("the app copy's database", fmt.Errorf("inspect the container with Docker: %w", err))
	}
	if insp.Container.Config == nil || !dockerutil.IsOurs(insp.Container.Config.Labels) {
		return 0, fmt.Errorf("%w: container %s", dockerutil.ErrNotOurs, dockerutil.ShortID(ref))
	}

	already := false
	if insp.Container.NetworkSettings != nil {
		for id, ep := range insp.Container.NetworkSettings.Networks {
			if id == networkID || (ep != nil && ep.NetworkID == networkID) {
				already = true
				break
			}
		}
	}
	if !already {
		_, err = p.cli.NetworkConnect(ctx, networkID, client.NetworkConnectOptions{
			Container: ref,
			EndpointConfig: &network.EndpointSettings{
				Aliases: []string{alias},
			},
		})
		if err != nil && !strings.Contains(err.Error(), "already exists") {
			return 0, pgcopy.Unreachable("the app copy's database", fmt.Errorf("connect the container to the network with Docker: %w", err))
		}
	}
	// The port inside the network, which is Postgres's own rather than the
	// published one. Two branches publish on different host ports and both
	// listen on 5432 inside, and a service is talking to the inside.
	return 5432, nil
}
