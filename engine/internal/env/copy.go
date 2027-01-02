package env

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/lastrun"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Sameness is an answer that can be missing. Same and Different are proof.
// Unknown is not, and a caller that would leave something out on Same does not on
// Unknown.
type Sameness int

const (
	Unknown Sameness = iota
	Same
	Different
)

// RunningCopy is what a copy that is already up was made from. af up knows this
// when it returns. A command that finds the copy up has to ask.
type RunningCopy struct {
	// Golden is the masked copy its database was branched from. Empty when the
	// provider does not record it or that masked copy is gone, and Why says which.
	Golden string
	Why    string
	// Database says whether that masked copy was made the way antifailure.yaml and
	// the masking rules say now: the same source, rules, subset and version.
	Database Sameness
	// EmptySource says the database holds no copy of production.
	EmptySource bool
	// Containers are the ids of what runs its services, and nil when the runtime
	// has no container of its own for each.
	Containers []string
	// Oldest is when the first of them was made, and Newest the last. Zero when one
	// does not say.
	Oldest, Newest time.Time
	// Now is when this was read, on the clock that wrote those times and the time of each
	// call in the network log. A moment to compare them with comes from here and never
	// from the clock of this process. Zero when the runtime does not say.
	Now time.Time
	// Images is what the containers of each service were made from. A runtime that does
	// not say leaves a service out.
	Images map[string][]string

	// proxy says that the container of the network proxy runs, and stopped that
	// something this copy needs does not.
	proxy, stopped bool
}

// RunningCopy reads it. It takes no lock, as Status takes none.
func (o *Orchestrator) RunningCopy(ctx context.Context) (RunningCopy, error) {
	var c RunningCopy
	if o.opts.Manifest.HasPostgres() {
		s, err := o.openReading(ctx)
		if err != nil {
			return c, err
		}
		defer s.close()
		if c.Golden, c.Why, err = o.environmentGolden(ctx, s); err != nil {
			return c, err
		}
		prov, err := o.provenanceOf()
		if err != nil {
			return c, err
		}
		c.EmptySource = prov.empty()
		goldens, err := s.dbProv.ListGoldens(ctx)
		if err != nil {
			return c, err
		}
		for _, g := range goldens {
			if c.Golden == "" || g.ID != c.Golden || g.Provenance == "" {
				continue
			}
			c.Database = Different
			if g.Provenance == prov.digest() {
				c.Database = Same
			}
		}
	}
	err := o.readContainers(ctx, &c)
	return c, err
}

// runs is the part of RunningCopy that says what runs. The database takes a second to
// ask about, and nothing that brings a copy up to date needs it.
func (o *Orchestrator) runs(ctx context.Context) (RunningCopy, error) {
	var c RunningCopy
	err := o.readContainers(ctx, &c)
	return c, err
}

func (o *Orchestrator) readContainers(ctx context.Context, c *RunningCopy) error {
	rt, err := o.newRuntime(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = rt.Close() }()
	if clock, ok := rt.(interface {
		Now(context.Context) (time.Time, error)
	}); ok {
		now, err := clock.Now(ctx)
		if err != nil {
			return err
		}
		// Docker says in whole seconds when a container was made. One that is made from
		// here on must not look older than this moment.
		c.Now = now.Truncate(time.Second)
	}
	resources, err := rt.Inventory(ctx)
	if err != nil {
		return err
	}
	unknown := false
	for _, r := range resources {
		if r.EnvID == o.envID && strings.HasPrefix(r.Kind, "container/") {
			running := r.Labels["state"] == "running"
			c.proxy = c.proxy || (running && r.Kind == "container/"+dockerutil.KindSidecar)
			c.stopped = c.stopped || !running
		}
		if r.EnvID == o.envID && r.Labels["service"] != "" && strings.HasPrefix(r.Kind, "container/service") {
			c.Containers = append(c.Containers, r.ID)
			unknown = unknown || r.CreatedAt.IsZero()
			if c.Oldest.IsZero() || r.CreatedAt.Before(c.Oldest) {
				c.Oldest = r.CreatedAt
			}
			if r.CreatedAt.After(c.Newest) {
				c.Newest = r.CreatedAt
			}
			if image := r.Labels["image"]; image != "" {
				if c.Images == nil {
					c.Images = map[string][]string{}
				}
				c.Images[r.Labels["service"]] = append(c.Images[r.Labels["service"]], image)
			}
		}
	}
	if unknown {
		c.Oldest, c.Newest = time.Time{}, time.Time{}
	}
	return nil
}

// ErrNotUp says that this branch has no copy that is up.
var ErrNotUp = errors.New("no environment is up for this branch")

// CopyIsUp reports whether anything of this branch is running.
func CopyIsUp(status *Result) bool {
	if status == nil {
		return false
	}
	return status.URL != "" ||
		slices.ContainsFunc(status.Services, func(s provider.RunningService) bool { return s.Ready })
}

// ReplacedServices names the services that ran before and run in another container now.
func ReplacedServices(before, after []provider.RunningService) []string {
	was := map[string]string{}
	for _, s := range before {
		was[s.Name] = s.ContainerID
	}
	var out []string
	for _, s := range after {
		if id := was[s.Name]; id != "" && s.ContainerID != "" && id != s.ContainerID {
			out = append(out, s.Name)
		}
	}
	return out
}

// CurrentSince is a moment since which only the code that runs now has run, and zero
// when none is known. What was called before it was called by code that is gone. was and
// is are the copy on both sides of an update, so was.Now is before anything was replaced.
// The moment is kept for a later command, which finds the same containers and could not
// tell any more.
func CurrentSince(root, envID string, was, is RunningCopy) time.Time {
	var since time.Time
	if allReplaced(was.Containers, is.Containers) {
		since = was.Now
	} else if len(is.Containers) > 0 {
		// What replaced one of them was made in this run, so a moment that held for the
		// ones before holds for these. It cannot be later than this run.
		limit := was.Oldest
		if was.Now.Before(limit) {
			limit = was.Now
		}
		since = lastrun.LogStart(root, envID, was.Containers, limit)
	}
	if !since.IsZero() {
		_ = lastrun.SaveLogStart(root, envID, since, is.Containers)
	}
	return since
}

// DecisionsSince keeps the decisions at or after a time. Nil stays nil, because every
// reader takes nil for a log that could not be read. A decision with no time on
// it is kept.
func DecisionsSince(ds []local.Decision, from time.Time) []local.Decision {
	if ds == nil || from.IsZero() {
		return ds
	}
	out := []local.Decision{}
	for _, d := range ds {
		if d.At.IsZero() || !d.At.Before(from) {
			out = append(out, d)
		}
	}
	return out
}

// allReplaced reports that nothing which ran before still runs, which takes
// knowing what ran on both sides.
func allReplaced(before, after []string) bool {
	return len(before) > 0 && len(after) > 0 &&
		!slices.ContainsFunc(before, func(id string) bool { return slices.Contains(after, id) })
}

// UpToDate is a copy that was compared with the code on disk, and what that changed.
type UpToDate struct {
	// Replaced are the services that were rebuilt or restarted for it.
	Replaced []string
	// Copy is what runs now.
	Copy RunningCopy
	// Since is CurrentSince.
	Since time.Time

	code   string
	images map[string]string
}

// BringUpToDate makes the copy that is up run the code on disk. It goes through Up, so
// a service whose code and settings are the same keeps running, and the database stays.
// It starts nothing: a branch with no copy up is ErrNotUp. After any other error nobody
// can say which code runs.
func (o *Orchestrator) BringUpToDate(ctx context.Context) (*UpToDate, error) {
	if o.opts.Manifest.ChecksOnly() {
		return nil, ErrNotUp
	}
	status, err := o.Status(ctx)
	if err != nil {
		return nil, err
	}
	if !CopyIsUp(status) {
		return nil, ErrNotUp
	}
	was, err := o.runs(ctx)
	if err != nil {
		return nil, err
	}
	if up := o.unchangedSinceUp(ctx, status, was); up != nil {
		up.Copy, up.Since = was, CurrentSince(o.opts.Root, o.envID, was, was)
		return up, nil
	}
	// Read before the build reads it, so an edit in between counts as one made later.
	code, _ := change.Fingerprint(ctx, o.opts.Root)
	up, err := o.up(ctx, true, nil)
	if err != nil {
		return nil, err
	}
	is, err := o.runs(ctx)
	if err != nil {
		return nil, err
	}
	return &UpToDate{
		Replaced: up.Replaced, Copy: is,
		Since: CurrentSince(o.opts.Root, o.envID, was, is),
		code:  code, images: up.Images,
	}, nil
}

// madeUp is what the last af up of a branch in this process made. Comparing with it
// takes a moment, and an af up that changes nothing takes many seconds.
type madeUp struct {
	services map[string]string
	proxied  bool
	images   map[string]string
	settings [sha256.Size]byte
}

var lastMadeUp sync.Map

func (o *Orchestrator) rememberUp(up *Result, resolved *secrets.Resolved) {
	lastMadeUp.Store(o.opts.Root+"\x00"+o.envID,
		madeUp{containerOf(up.Services), up.Proxied, up.Images, o.settingsSum(resolved)})
}

// unchangedSinceUp is the copy as this process last made it, when the same containers
// are all ready and the code, the settings and the secrets are the same. Nil means that
// it takes an af up to know.
func (o *Orchestrator) unchangedSinceUp(ctx context.Context, status *Result, runs RunningCopy) *UpToDate {
	kept, ok := lastMadeUp.Load(o.opts.Root + "\x00" + o.envID)
	if !ok {
		return nil
	}
	made := kept.(madeUp)
	if runs.stopped || (made.proxied && !status.Proxied && !runs.proxy) || !maps.Equal(made.services, containerOf(status.Services)) ||
		slices.ContainsFunc(status.Services, func(s provider.RunningService) bool { return !s.Ready }) {
		return nil
	}
	resolved, err := o.resolveSecrets(ctx)
	if err != nil || o.settingsSum(resolved) != made.settings {
		return nil
	}
	code, _ := change.Fingerprint(ctx, o.opts.Root)
	images, err := o.imagesOnDisk(ctx)
	if err != nil || !maps.Equal(images, made.images) {
		return nil
	}
	return &UpToDate{Replaced: nil, code: code, images: images}
}

func containerOf(services []provider.RunningService) map[string]string {
	out := map[string]string{}
	for _, s := range services {
		out[s.Name] = s.ContainerID
	}
	return out
}

// settingsSum is antifailure.yaml as this process read it, with every value a service
// or the sidecar gets. It never leaves the memory of this process.
func (o *Orchestrator) settingsSum(resolved *secrets.Resolved) [sha256.Size]byte {
	values := map[string]string{}
	add := func(part string, from map[string]secrets.Value) {
		for name, v := range from {
			values[part+"\x00"+name] = v.Reveal()
		}
	}
	if resolved != nil {
		add("", resolved.Service)
		add("sidecar", resolved.Sidecar)
		for service, own := range resolved.Scoped {
			add("service\x00"+service, own)
		}
	}
	body, err := json.Marshal([]any{o.opts.Manifest, values})
	if err != nil {
		// Never equal to another one, so af up decides.
		return sha256.Sum256([]byte(time.Now().String()))
	}
	return sha256.Sum256(body)
}

// Drift is what happened to a copy since it was brought up to date.
type Drift struct {
	// Edited are the services whose code on disk is no longer what the copy runs.
	Edited []string
	// Replaced says that other containers run now, so something else changed the copy.
	Replaced bool
}

// Drifted compares the copy and the code with what they were then. An error means that
// nobody can say.
func (o *Orchestrator) Drifted(ctx context.Context, then *UpToDate) (Drift, error) {
	var d Drift
	now, err := o.runs(ctx)
	if err != nil {
		return d, err
	}
	d.Replaced = !slices.Equal(slices.Sorted(slices.Values(then.Copy.Containers)),
		slices.Sorted(slices.Values(now.Containers)))
	// A run writes files of its own, and the ones git ignores are not an edit. Without
	// git the images decide alone.
	if code, err := change.Fingerprint(ctx, o.opts.Root); err == nil && code != "" && code == then.code {
		return d, nil
	}
	images, err := o.imagesOnDisk(ctx)
	if err != nil {
		return d, err
	}
	for _, name := range slices.Sorted(maps.Keys(images)) {
		if images[name] != then.images[name] {
			d.Edited = append(d.Edited, name)
		}
	}
	return d, nil
}

// OlderThanCode names the services of the running copy that were built from other code
// than is on disk. It changes nothing. A change to a setting is not seen, and a copy that
// does not say what it was built from is an error. No copy is ErrNotUp.
func (o *Orchestrator) OlderThanCode(ctx context.Context) ([]string, error) {
	c, err := o.runs(ctx)
	if err != nil {
		return nil, err
	}
	if len(c.Containers) == 0 {
		if status, err := o.Status(ctx); err != nil || !CopyIsUp(status) {
			return nil, errors.Join(ErrNotUp, err)
		}
	}
	images, err := o.imagesOnDisk(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(images)) {
		runs := c.Images[name]
		if len(runs) == 0 {
			return nil, fmt.Errorf("the runtime does not say what %s was built from", name)
		}
		if slices.ContainsFunc(runs, func(image string) bool { return image != images[name] }) {
			out = append(out, name)
		}
	}
	return out, nil
}

// imagesOnDisk names the image each service would be built into now. An image is named
// after what goes into it, so this builds nothing.
func (o *Orchestrator) imagesOnDisk(ctx context.Context) (map[string]string, error) {
	opts := o.opts
	opts.Progress, opts.envID = nil, o.envID
	quiet, err := New(opts)
	if err != nil {
		return nil, err
	}
	quiet.buildWith = func(_ context.Context, req build.Request) (build.Result, error) {
		return build.Result{ImageRef: build.ImageRef(req), Cached: true}, nil
	}
	s := &session{}
	var platform *provider.ServiceEnv
	if o.opts.Manifest.HasPostgres() {
		if s, err = o.openReading(ctx); err != nil {
			return nil, err
		}
		defer s.close()
		if platform, err = platformEnvFor(ctx, s.dbProv, o.environmentBranch(ctx, s)); err != nil {
			return nil, err
		}
	}
	specs, _, _, err := quiet.buildServices(ctx, s, o.predictedStores(), platform)
	return imagesOf(specs), err
}

func imagesOf(specs []provider.ServiceSpec) map[string]string {
	out := make(map[string]string, len(specs))
	for _, s := range specs {
		out[s.Name] = s.Image
	}
	return out
}
