package env

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	"github.com/antifailure/antifailure/engine/internal/db/pgurl"
	supabasedb "github.com/antifailure/antifailure/engine/internal/db/supabase"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/golden"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/subset"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// A golden is a masked, verified copy of production that branches are made
// from. Refreshing one is the only place unmasked data is ever touched, and it
// happens on the machine that already has the credential for it.
//
// The order is the guarantee: copy, mask, verify, and only then publish. A
// golden that fails verification is not published, so it cannot be branched,
// so no environment can ever hold it. That is enforced by the provider
// contract rather than by remembering to check.

// MaskingKeyEnv is where a shared masking key is read from.
//
// Set it in CI so that every runner produces the same mapping and two goldens
// can be compared. Left unset, a key is generated once per machine and kept in
// the local state, which is right for a laptop and wrong for a fleet.
const MaskingKeyEnv = "AF_MASKING_KEY"

// maskingKeyMeta is where a generated key is kept.
const maskingKeyMeta = "masking.key"

// MaskingKey returns the key this project masks with.
func (o *Orchestrator) MaskingKey(ctx context.Context, s *session) (*masking.Key, error) {
	getenv := o.opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if raw := getenv(MaskingKeyEnv); raw != "" {
		key, err := masking.NewKey(secrets.New(raw))
		if err != nil {
			return nil, aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
		}
		o.opts.Redactor.Register(raw)
		return key, nil
	}

	stored, err := s.db.Meta(ctx, maskingKeyMeta)
	if err != nil {
		return nil, err
	}
	if stored == "" {
		// Generated once and kept, so that two runs on this machine produce
		// the same mapping. Regenerating per run would make every golden
		// incomparable with the last one, which is most of what a masked copy
		// is for.
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return nil, aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
		}
		// Two runs can both find no key. The one that was stored first is that of both.
		if stored, err = s.db.SetMetaOnce(ctx, maskingKeyMeta, base64.StdEncoding.EncodeToString(buf)); err != nil {
			return nil, err
		}
	}
	o.opts.Redactor.Register(stored)
	key, err := masking.NewKey(secrets.New(stored))
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
	}
	return key, nil
}

// rules returns the compiled masking rules for this project.
//
// The manifest is read defensively here and nowhere else in this file, because
// this is the one place reached without one. Every other caller of a manifest
// field in this file runs inside a command that loaded a project, so a nil
// there would be a bug worth crashing on. rules is now also called from
// verifyDatabase, by way of planOf, and verification is the step that
// runs against a database somebody else masked: a branch, a published golden,
// a pull. A missing manifest means the same thing a missing rules file already
// meant, which is the built in rule set, so it is answered rather than
// refused. Before this guard existed, verifyDatabase on an orchestrator with
// no manifest was a nil dereference.
func (o *Orchestrator) rules() (*masking.RuleSet, string, error) {
	declared, err := o.declaredRules()
	if err != nil {
		return nil, "", err
	}
	rs, err := masking.NewRuleSet(declared)
	if err != nil {
		return nil, "", aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
	}
	return o.withProviderFacts(rs), rulesHash(declared), nil
}

// declaredRules reads the rules the project wrote, and none when it wrote none.
func (o *Orchestrator) declaredRules() ([]masking.Rule, error) {
	var declared []masking.Rule
	if o.opts.Manifest != nil && o.opts.Manifest.Database != nil &&
		o.opts.Manifest.Database.MaskingRules != "" {
		path := filepath.Join(o.opts.Root,
			filepath.FromSlash(strings.TrimPrefix(o.opts.Manifest.Database.MaskingRules, "./")))
		body, err := os.ReadFile(path)
		switch {
		case os.IsNotExist(err):
			// The manifest names a default path whether or not anybody wrote
			// the file. A missing one means the built in rules, which is the
			// common case and not an error; a file that exists and does not
			// parse is.
			body = nil
		case err != nil:
			return nil, aferrors.Wrap(err, aferrors.AFMSK010,
				"detail", "reading the masking rules at "+o.opts.Manifest.Database.MaskingRules)
		}
		var file struct {
			Rules []masking.Rule `yaml:"rules" json:"rules"`
		}
		if err := yaml.Unmarshal(body, &file); body != nil && err != nil {
			return nil, aferrors.Wrap(err, aferrors.AFMSK010,
				"detail", "the masking rules at "+o.opts.Manifest.Database.MaskingRules+" are not valid: "+err.Error())
		}
		declared = file.Rules
	}
	return declared, nil
}

// withProviderFacts tells a rule set what the database provider says about the
// copy it makes. Only Supabase says anything: its goldens carry the rows of
// auth.users and auth.identities and no other platform table's. With any other
// provider nothing is assumed and every rule applies to every table.
func (o *Orchestrator) withProviderFacts(rs *masking.RuleSet) *masking.RuleSet {
	if m := o.opts.Manifest; m != nil && m.Database != nil && m.Database.Provider == schema.DBSupabase {
		return rs.WithCarriedTables(supabasedb.CarriedPlatformTables())
	}
	return rs
}

// rulesHash identifies a rule set, so a golden records what it was masked with
// and a changed rule set shows up as a different golden rather than as the
// same one behaving differently.
func rulesHash(rules []masking.Rule) string { return rulesHashOf(rules, masking.DefaultsVersion) }

// rulesHashOf is what the same rules hashed to under an earlier DefaultsVersion, which
// is how a copy made then is recognised. Version 1 was not written down.
func rulesHashOf(rules []masking.Rule, defaults int) string {
	sorted := append([]masking.Rule(nil), rules...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Table+sorted[i].Column+sorted[i].Transform <
			sorted[j].Table+sorted[j].Column+sorted[j].Transform
	})
	body, err := json.Marshal(sorted)
	if err != nil {
		return "unknown"
	}
	// What the built in decisions do to a column no rule names is part of what a
	// golden was masked with, so their version is part of its identity.
	if defaults > 1 {
		body = append(body, "\ndefaults "+strconv.Itoa(defaults)...)
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:8])
}

// GoldenResult is what a refresh produced.
type GoldenResult struct {
	Version  string
	Verified bool
	Rows     int64
	Tables   int
	Duration time.Duration
	Report   verify.Report
	// Attestation is the signed statement, as JSON.
	Attestation string
	// Subset is what the subsetter did, when the manifest asked for one. Nil
	// when it did not, which is how a caller tells "took a slice of nothing"
	// from "took the whole thing".
	Subset *subset.Stats
	// SubsetPlan is the plan that was run, for the explanation.
	SubsetPlan *subset.Plan
	// Published names the store the golden was copied to, empty when this
	// project publishes nowhere.
	Published string
	// Datastores is what each declared datastore's refresh did, in manifest
	// order. Empty when the manifest declares none, which is every project
	// whose twin is one Postgres.
	Datastores []DatastoreGolden
	// PublishError is why the copy did not happen, when a store was
	// configured. It is reported rather than returned: the golden exists and
	// can be branched here, and failing the whole refresh would throw away the
	// part that read production.
	PublishError string
	// Phases is where the time went: one entry per stage of the refresh, named
	// golden/<stage>. It is set on a failed refresh too, so the stage it
	// reached is still reported.
	Phases []phasetime.Timing `json:"phases,omitempty"`
}

// subsetConfig turns the manifest's subset block into the subsetter's config,
// and reports whether one was asked for at all.
func (o *Orchestrator) subsetConfig() (subset.Config, bool) {
	db := o.opts.Manifest.Database
	if db == nil || db.Subset == nil || !db.Subset.Enabled {
		return subset.Config{}, false
	}
	cfg := subset.Config{
		SeedTable: db.Subset.SeedTable,
		SeedWhere: db.Subset.SeedWhere,
		MaxRows:   db.Subset.MaxRows,
	}
	if db.Subset.FollowDependents != nil {
		cfg.FollowDependents = *db.Subset.FollowDependents
	}
	for _, r := range db.Subset.VirtualRelationships {
		// The manifest writes a relationship as schema.table.column on each
		// side, which is the same shape the masking rules use and the only one
		// the validator accepts. Composite virtual relationships are not
		// expressible in that form; the schema's own composite keys are read
		// from the catalog and are unaffected.
		from, fromCol, okFrom := splitRef(r.From)
		to, toCol, okTo := splitRef(r.To)
		if !okFrom || !okTo {
			continue
		}
		cfg.Virtual = append(cfg.Virtual, subset.ForeignKey{
			Name:        "virtual",
			From:        from,
			FromColumns: []string{fromCol},
			To:          to,
			ToColumns:   []string{toCol},
		})
	}
	return cfg, true
}

// splitRef reads schema.table.column, and table.column as public.table.column,
// which is what somebody writes when every table they have is in public.
func splitRef(ref string) (table, column string, ok bool) {
	parts := strings.Split(ref, ".")
	switch len(parts) {
	case 3:
		return parts[0] + "." + parts[1], parts[2], true
	case 2:
		return "public." + parts[0], parts[1], true
	default:
		return "", "", false
	}
}

// loadSubset is what a provider calls instead of copying the whole source.
//
// It is a method on the orchestrator rather than a closure built inline
// because it is the one place the plan and the execution meet, and because a
// caller reading RefreshGolden should see that the manifest's subset block
// reaches a provider rather than having to work out whether it does.
func (o *Orchestrator) loadSubset(
	ctx context.Context, cfg subset.Config, sourceURL, candidateURL secrets.Value,
) (*subset.Plan, *subset.Stats, error) {
	// The structure first, and none of the rows. The rows are what a subset
	// exists not to copy, so copying them and then narrowing would be doing
	// the expensive part anyway.
	o.progress("copying the schema into the candidate")
	if err := pgcopy.CopySchema(ctx, sourceURL, candidateURL); err != nil {
		return nil, nil, aferrors.Wrap(err, aferrors.AFDB002, "host", "the source database")
	}

	src, err := pgx.Connect(ctx, sourceURL.Reveal())
	if err != nil {
		return nil, nil, aferrors.Wrap(err, aferrors.AFDB002, "host", "the source database")
	}
	cat, err := subset.ReadCatalog(ctx, src)
	closeErr := src.Close(context.WithoutCancel(ctx))
	if err != nil {
		return nil, nil, aferrors.Wrap(err, aferrors.AFDB011, "detail", err.Error())
	}
	_ = closeErr

	plan, err := subset.Build(cat, cfg)
	if err != nil {
		return nil, nil, aferrors.Coded(aferrors.AFDB011, "detail", err.Error())
	}
	for _, w := range plan.Warnings {
		o.progress("subset: " + w)
	}
	if len(plan.Unreachable) > 0 {
		// Reported, not refused. A table nothing reaches arrives empty, and a
		// table that arrives empty and should not have is a bug somebody finds
		// three days later in a test that returns nothing.
		o.progress(fmt.Sprintf(
			"subset: nothing connects %d tables to the seed, so they arrive empty: %s",
			len(plan.Unreachable), strings.Join(plan.Unreachable, ", ")))
	}

	stats, err := subset.Execute(ctx, subset.Options{
		SourceURL: sourceURL.Reveal(),
		TargetURL: candidateURL.Reveal(),
		Plan:      plan,
		Progress:  func(line string) { o.progress("subset: " + line) },
		Now:       o.opts.Clock.Now,
	})
	if err != nil {
		return &plan, stats, aferrors.Coded(aferrors.AFDB011, "detail", err.Error())
	}
	return &plan, stats, nil
}

// RefreshGolden copies, masks, verifies, and publishes a golden.
func (o *Orchestrator) RefreshGolden(ctx context.Context) (*GoldenResult, error) {
	s, err := o.open(ctx, "af golden refresh")
	if err != nil {
		return nil, err
	}
	defer s.close()
	return o.refreshWithin(ctx, s)
}

// refreshWithin does the refresh on a session that is already open.
//
// Split out because `af up` refreshes a stale golden before branching it, and
// it is already holding the session. Opening a second would take the same lock
// and wait on the one this call is holding, which is a deadlock that looks
// exactly like another process being in the way.
//
// That lock is also what makes two refreshes not overlap: a second process
// that tries while one is running does not start a competing copy of
// production, it waits or is refused.
func (o *Orchestrator) refreshWithin(ctx context.Context, s *session) (*GoldenResult, error) {
	key, err := o.MaskingKey(ctx, s)
	if err != nil {
		return nil, err
	}
	rules, hash, err := o.rules()
	if err != nil {
		return nil, err
	}
	prov, err := o.provenanceOf()
	if err != nil {
		return nil, err
	}

	result := &GoldenResult{}
	rec := phasetime.New(o.opts.Clock, o.phaseEmitter(s, "af golden refresh"))
	ctx = phasetime.WithStages(ctx, rec, "golden")
	defer func() { result.Phases = rec.Timings() }()
	started := o.opts.Clock.Now()
	source, err := o.sourceURL(ctx)
	if err != nil {
		return result, err
	}

	// A manifest that names production and a shell that does not hold it is a
	// refusal rather than an empty golden.
	//
	// This is the same defect `af up` already refuses with AF-DB-012, arriving
	// through the other door. A refresh with the variable unset copied nothing,
	// masked nothing, verified nothing, published a golden whose provenance is
	// indistinguishable from a real one, exited 0 and printed "Bring an
	// environment up from it with: af up". The next `af up` then found a golden
	// for this project, branched an empty database, ran the migrations against
	// it, and produced an environment that looks correct and holds none of
	// production's shape or volume. It is the one failure a preview environment
	// exists to prevent, and the run that caused it reported success.
	//
	// It is not hypothetical and it is not a typo. A pull request from a fork
	// gets no secrets, so the variable is empty in exactly the runs nobody
	// watches.
	if o.opts.Manifest.Database != nil &&
		o.opts.Manifest.Database.SourceURLEnv != "" && source.IsZero() {
		return result, aferrors.Coded(aferrors.AFDB016,
			"variable", o.opts.Manifest.Database.SourceURLEnv)
	}

	spec := o.refreshGoldenSpec(s, key, rules, hash, prov, source, result)

	if cfg, wanted := o.subsetConfig(); wanted {
		switch {
		case source.IsZero():
			// Nothing to take a slice of. Refusing would make `af up` on a
			// project that has not connected production yet impossible, and
			// the golden it gets is empty anyway, so the block is reported as
			// having no effect rather than silently having none.
			o.progress("antifailure.yaml asks for a subset and no source database is set, " +
				"so there is nothing to take a slice of; set database.source_url_env")
		case !s.dbProv.Capabilities().Subsetting:
			// The manifest asked for something this provider cannot do.
			// Accepting it and copying everything is exactly the failure this
			// whole change exists to remove: a key that reads as
			// configuration and behaves as decoration.
			return result, aferrors.Coded(aferrors.AFDB011,
				"detail", fmt.Sprintf(
					"the provider %q builds a golden by branching the source rather than by "+
						"filling an empty database, so there is nowhere to load a slice into. "+
						"Remove database.subset, or use a provider that can: %s",
					s.dbProv.Name(), "docker"))
		default:
			spec.Load = func(ctx context.Context, src, candidate secrets.Value) error {
				plan, stats, loadErr := o.loadSubset(ctx, cfg, src, candidate)
				result.SubsetPlan, result.Subset = plan, stats
				return loadErr
			}
		}
	}

	store, err := o.goldenStore()
	if err != nil {
		return result, err
	}

	gv, err := o.makeGolden(ctx, s, spec)
	result.Version, result.Verified = gv.ID, gv.Verified
	result.Duration = o.opts.Clock.Since(started)
	if err != nil {
		return result, err
	}
	if err := o.recordRefresh(ctx, s); err != nil {
		return result, err
	}
	// Said out loud, because a refresh is the only way a golden comes into
	// existence and this path emitted nothing. `af golden refresh` produced a
	// masked, verified, attested version and the control plane never heard of
	// it, so the row the compliance pack reads was written by nobody. The
	// attestation is taken from the result when the provider did not put it on
	// the version, because Verify's return value is where it is produced and
	// only some providers copy it back.
	if gv.Attestation == "" {
		gv.Attestation = result.Attestation
	}
	o.event(s, events.GoldenReady, "database copy "+gv.ID+" is ready", o.goldenFields(gv)...)
	// Published after the version exists locally, never instead of it. A
	// publish that fails leaves a golden this machine can still branch, and
	// the failure is reported rather than turned into a failed refresh: the
	// expensive part, reading production, already succeeded.
	if store != nil {
		if pubErr := o.publishGolden(ctx, s, store, gv, result.Attestation); pubErr != nil {
			result.PublishError = pubErr.Error()
			o.progress("the database copy was made and could not be published: " + pubErr.Error())
		} else {
			result.Published = store.Name()
		}
	}
	// The rest of the twin. A project whose events are the point would
	// otherwise have a command that refreshes its metadata and no command at
	// all for its events, and `af up` would refuse to branch a store nothing
	// could make a golden of.
	if err := o.refreshDatastores(ctx, s, result); err != nil {
		result.Duration = o.opts.Clock.Since(started)
		return result, err
	}
	result.Duration = o.opts.Clock.Since(started)
	return result, nil
}

// refreshGoldenSpec is what a refresh asks the provider to build.
//
// Extracted from refreshWithin so that the two hooks can be reached by a test,
// which is the same reason seedGoldenSpec is a function and was written on the
// same discovery: the hooks are the whole of the guarantee, and both of
// seedGoldenSpec's were wrong for months while every caller of the path around
// them was green. These two were wrong in the other direction. Mask ran the
// masker and not the seed, so `af golden refresh` on a project whose only
// source of data is database.seed published a golden with nothing in it, and
// Verify then signed an attestation saying so and called it verified.
//
// result is written through rather than returned because the caller needs the
// counts whether or not the refresh finishes: a refresh that fails in
// verification still reports what masking did.
func (o *Orchestrator) refreshGoldenSpec(
	s *session, key *masking.Key, rules *masking.RuleSet, hash string,
	prov provenance, source secrets.Value, result *GoldenResult,
) provider.GoldenSpec {
	// What the provider's own platform tables held before anything was written
	// to the candidate, learned once it was ready. maskDatabase compares it with
	// what they hold when masking starts.
	var baseline map[string]string
	return provider.GoldenSpec{
		Version:    databaseVersion(o.opts.Manifest),
		RulesHash:  hash,
		Provenance: prov.digest(),
		SourceURL:  source,
		Baseline:   func(fp map[string]string) { baseline = fp },
		Mask: func(ctx context.Context, url secrets.Value) error {
			// The seed, on the path that exists to make goldens.
			//
			// `af up` ran it and `af golden refresh` did not, and the two are
			// the same operation reached through different doors. A project
			// with no production database declares database.seed and nothing
			// else; running `af golden refresh` on one published a golden
			// holding no tables at all, reported "0 rows across 0 tables
			// masked", exited 0, printed "Bring an environment up from it
			// with: af up", and the next `af up` found a golden whose
			// provenance matched this project exactly and branched it. The
			// seed command was validated, refused alongside source_url_env,
			// printed by `af explain`, and executed by nothing.
			//
			// In the Mask hook rather than in Load because Load is reached
			// only when a source URL is configured, and a manifest that names
			// a seed may not name one: the validator refuses the two keys
			// together. seedGoldenSpec puts it here for that reason, and this
			// is the same call, so the two paths now seed identically.
			if seedErr := phasetime.Stage(ctx, "seed", func() error {
				return o.runSeed(ctx, s, prov.Seed, url)
			}); seedErr != nil {
				return seedErr
			}
			var rows int64
			var tables int
			maskErr := phasetime.StageDetail(ctx, "mask", func() (string, error) {
				var err error
				rows, tables, err = o.maskDatabase(ctx, s, url, key, rules, hash, baseline)
				return fmt.Sprintf("%d rows", rows), err
			})
			result.Rows, result.Tables = rows, tables
			return maskErr
		},
		Verify: func(ctx context.Context, url secrets.Value) (string, error) {
			if s != nil && s.dbProv != nil && holdsLongRecord(s.dbProv.Name()) {
				o.limits = o.productionLimits(ctx, source)
			}
			var report verify.Report
			var att string
			verifyErr := phasetime.Stage(ctx, "verify", func() error {
				var err error
				report, att, err = o.verifyDatabase(ctx, s, url, hash, prov.digest())
				return err
			})
			result.Report = report
			result.Attestation = att
			if verifyErr != nil {
				return "", verifyErr
			}
			if emptyErr := refuseEmptyGolden(prov, report); emptyErr != nil {
				return "", emptyErr
			}
			return att, nil
		},
	}
}

// lastRefreshMeta is when a refresh last finished, so that a schedule can be
// honoured on a laptop with no daemon to run it: the next command that would
// use a golden asks whether one was due since then.
const lastRefreshMeta = "golden.last_refresh"

// recordRefresh notes that a refresh finished.
func (o *Orchestrator) recordRefresh(ctx context.Context, s *session) error {
	return s.db.SetMeta(ctx, lastRefreshMeta,
		o.opts.Clock.Now().UTC().Format(time.RFC3339))
}

// lastRefresh reads when one last did, and the zero time when none has.
func (o *Orchestrator) lastRefresh(ctx context.Context, s *session) time.Time {
	raw, err := s.db.Meta(ctx, lastRefreshMeta)
	if err != nil || raw == "" {
		return time.Time{}
	}
	when, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}
	}
	return when
}

// GoldenPolicy is the manifest's lifecycle settings, read once and validated.
//
// The manifest validator already refuses a schedule that is not a cron
// expression and a maximum age that is not a duration, so a failure to parse
// here would mean the two disagreed. It is still returned rather than ignored,
// because "the validator would have caught it" is how a second parser drifts
// from the first.
type GoldenPolicy struct {
	Schedule golden.Schedule
	MaxAge   time.Duration
	Retain   int
	// OldSeed is what a golden records that af ci had the version before a change fill.
	OldSeed string
}

// GoldenPolicy reads the lifecycle settings out of the manifest.
func (o *Orchestrator) GoldenPolicy() (GoldenPolicy, error) {
	var p GoldenPolicy
	db := o.opts.Manifest.Database
	if db != nil && db.Seed != "" {
		var err error
		if p.OldSeed, err = o.oldSeedIdentity(); err != nil {
			return p, err
		}
	}
	if db == nil || db.Golden == nil {
		return p, nil
	}
	if db.Golden.Schedule != "" {
		s, err := golden.ParseSchedule(db.Golden.Schedule)
		if err != nil {
			return p, aferrors.Coded(aferrors.AFDB011, "detail", err.Error())
		}
		p.Schedule = s
	}
	if db.Golden.MaxAge != "" {
		d, err := manifest.ParseDuration(db.Golden.MaxAge)
		if err != nil {
			return p, aferrors.Coded(aferrors.AFDB011, "detail",
				fmt.Sprintf("the golden's max_age %q is not a duration: %v", db.Golden.MaxAge, err))
		}
		p.MaxAge = d
	}
	p.Retain = db.Golden.Retain
	return p, nil
}

// RefreshDue reports whether the schedule or the maximum age says a refresh
// should happen before this environment comes up, and why.
//
// This is what a cron expression means on a laptop. There is no daemon to fire
// it, so the next command that would use a golden asks whether one was due
// since the last refresh, which gives a project the refresh it asked for
// without a background process nobody started.
func (o *Orchestrator) RefreshDue(
	ctx context.Context, s *session, versions []provider.GoldenVersion,
) (string, error) {
	policy, err := o.GoldenPolicy()
	if err != nil {
		return "", err
	}
	source, err := o.sourceURL(ctx)
	if err != nil {
		return "", err
	}
	if source.IsZero() {
		// No production to refresh from. The empty golden `af up` makes is not
		// stale in any meaningful sense, and refreshing it on a timer would be
		// a message about nothing.
		return "", nil
	}

	var known []golden.Version
	for _, v := range versions {
		known = append(known, golden.Version{ID: v.ID, CreatedAt: v.CreatedAt, Verified: v.Verified})
	}
	newest, haveOne := golden.Newest(known)

	if policy.MaxAge > 0 && haveOne &&
		golden.Stale(newest.CreatedAt, policy.MaxAge, o.opts.Clock.Now()) {
		return fmt.Sprintf("the newest golden is %s old and max_age is %s",
			o.opts.Clock.Now().Sub(newest.CreatedAt).Round(time.Minute), policy.MaxAge), nil
	}
	if !policy.Schedule.Zero() {
		last := o.lastRefresh(ctx, s)
		if last.IsZero() && haveOne {
			// A golden exists from before this was recorded. Its creation time
			// is the honest stand-in, and using the zero time instead would
			// refresh once, immediately, for every existing project.
			last = newest.CreatedAt
		}
		if policy.Schedule.Due(last, o.opts.Clock.Now()) {
			return "the schedule " + policy.Schedule.String() + " came due", nil
		}
	}
	return "", nil
}

// sourceURL is the production database to copy, when one is configured.
//
// Looked up through the same chain as every other variable the manifest names,
// which is what the secrets guide has always said happens. That page opens with
// source_url_env as its example and then lists four places a value is looked
// up: this shell, .env, the encrypted local store, and the system keyring. This
// function read the first of those and no others, so a project that put the
// production URL in .env, next to the STRIPE_SECRET_KEY that `af up` finds
// there, was told the variable held nothing.
//
// The chain also carries the two places a production credential actually
// belongs. `af secret set PRODUCTION_DATABASE_URL` writes to an encrypted store
// and the keyring holds it across repositories, and neither was reachable for
// this one value.
func (o *Orchestrator) sourceURL(ctx context.Context) (secrets.Value, error) {
	if o.opts.Manifest.Database == nil || o.opts.Manifest.Database.SourceURLEnv == "" {
		return secrets.Value{}, nil
	}
	value, _, found, err := o.secretChain().Lookup(ctx, o.opts.Manifest.Database.SourceURLEnv)
	if err != nil {
		// Reported rather than treated as absent. A keyring that will not open
		// is not a variable that is unset, and calling it one would send the
		// reader to export something they had already stored.
		return secrets.Value{}, aferrors.Wrap(err, aferrors.AFSEC005,
			"name", o.opts.Manifest.Database.SourceURLEnv, "detail", err.Error())
	}
	if !found || strings.TrimSpace(value.Reveal()) == "" {
		return secrets.Value{}, nil
	}
	// Registered before it is used, so that it is redacted everywhere rather
	// than everywhere somebody remembered.
	o.opts.Redactor.Register(value.Reveal())

	// A URL is parsed here, once, before anything connects with it. pgx reports
	// one that does not parse with the inner half of net/url's error, and that
	// half quotes pieces of the address: the start of a password holding a
	// slash, or the bytes after a stray percent sign. The whole value is
	// registered with the redactor above, and a piece of it is not the whole
	// value. The keyword form is not a URL and is left to the driver.
	//
	// The value comes back with the error, so a caller that asks only whether
	// production is named, as the fidelity report does, is still told it is.
	if s := value.Reveal(); strings.HasPrefix(s, "postgres://") || strings.HasPrefix(s, "postgresql://") {
		if _, err := secret.ParseURL(s); err != nil {
			return value, aferrors.Coded(aferrors.AFDB024, "detail", err.Error())
		}
	}
	return value, nil
}

// checkMasking asks the registered hooks whether this plan may run.
//
// The community build registers nothing, so this returns nil after one pass
// over an empty slice, and the community suite runs byte for byte as it did
// before the call existed. The socket is here rather than in the enterprise
// edition for the same reason the policy socket is: a hook that only exists in
// a build nobody runs is a hook nobody has tested.
func (o *Orchestrator) checkMasking(
	ctx context.Context, tables []masking.Table, plan masking.Plan,
) error {
	registry := o.opts.Extensions
	if registry == nil {
		registry = extension.Default
	}
	if registry.Empty() {
		return nil
	}
	return registry.CheckMasking(ctx, o.maskingRequest(tables, plan))
}

// maskingRequest describes a plan in the two lists a hook needs.
//
// Split out and pure so that the mapping is testable without a database, and
// because getting it wrong is silent: a request whose MaskedColumns were built
// from the rules rather than from the plan would name columns no executor is
// going to touch, and a hook reading it would approve a database that still
// holds them.
//
// Every column carries its schema. The alternative, a bare table.column, is
// ambiguous the moment two schemas hold a table of the same name, and a policy
// that cannot tell public.users.email from staging.users.email is a policy
// about whichever one the map iterated first.
func (o *Orchestrator) maskingRequest(
	tables []masking.Table, plan masking.Plan,
) extension.MaskingRequest {
	req := extension.MaskingRequest{
		Branch:    o.opts.Branch,
		EnvID:     o.envID,
		RulesHash: plan.RulesHash,
	}
	if o.opts.Manifest != nil {
		req.Repository = o.opts.Manifest.Name
	}
	// The plan is what will run, so this is the list of columns that are about
	// to be rewritten and not a wider one. A table the plan skipped
	// contributes nothing here even though its columns were assigned, which is
	// correct: a skipped table is a table whose data survives.
	for _, tp := range plan.Tables {
		if tp.Skipped != "" {
			continue
		}
		for _, col := range tp.Columns {
			req.MaskedColumns = append(req.MaskedColumns,
				tp.Table.String()+"."+col.Column.Name)
		}
	}
	sort.Strings(req.MaskedColumns)

	// The whole catalogue, from the catalogue rather than from the plan. The
	// plan holds only the tables it will rewrite, so a database whose email
	// column matched no rule contributes that column to neither list if this
	// is read off the plan, and a hook cannot then tell an absent column from
	// an unmasked one.
	for _, t := range tables {
		for _, col := range t.Columns {
			req.CatalogColumns = append(req.CatalogColumns, t.String()+"."+col.Name)
		}
	}
	sort.Strings(req.CatalogColumns)
	return req
}

// maskDatabase applies the rules to a database.
//
// It takes the session because masking is the longest and least visible part of
// a refresh, and because the dashboard's database pane is drawn entirely from
// the mask events below. The pane existed before any of them were emitted: the
// catalog documented mask.planned, mask.progress, mask.applied, mask.verifying,
// mask.verified and mask.finding, the reference page generated from that
// catalog told a customer they could filter on all six, and this function
// reported its work with o.progress alone, which reaches a terminal and no sink.
func (o *Orchestrator) maskDatabase(
	ctx context.Context, s *session, url secrets.Value,
	key *masking.Key, rules *masking.RuleSet, hash string, baseline map[string]string,
) (int64, int, error) {
	// Decided here, where every caller passes through, and after everything
	// that writes to the candidate (the copy, and the seed the Mask hooks run
	// first). A caller that has no baseline exempts nothing.

	// Capture changed platform tables before adjusting rules. A changed platform
	// table is one the copy wrote to; production rows may have reached it. If
	// any such table has columns that no rule classified (Unmatched) and the
	// default could not empty, those columns would be copied unchanged with
	// production data. We refuse rather than let that happen.
	var changedTables []string
	if rules.LeavesTablesAlone() && baseline != nil {
		after, err := supabasedb.PlatformFingerprints(ctx, url)
		if err == nil {
			changedTables = supabasedb.ChangedPlatformTables(baseline, after)
		}
	}

	rules = platformRulesAfterCopy(ctx, url, rules, baseline)
	conn, err := connectCopy(ctx, url.Reveal(), "the database copy being masked")
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = conn.Close(context.Background()) }()

	// First of all, before anything is written to the candidate. A foreign partition or a
	// trigger of the application can carry a write from here to production.
	removed, err := masking.CutOff(ctx, conn)
	if err != nil {
		return 0, 0, maskingFailure(err, interruptedRefresh)
	}
	o.tellLeftovers(masking.Leftovers{Removed: removed})

	// Before the masking, which would only spend time on these rows. Every golden
	// passes here, so no path that branches one has to remember it.
	if err := o.emptyGoldenSessions(ctx, conn); err != nil {
		return 0, 0, err
	}

	tables, err := masking.ReadCatalog(ctx, conn)
	if err != nil {
		return 0, 0, aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
	}
	// Deferred keys on: the refresh runs this plan on the copy it fills, and the executor below has AllowDeferredKeys on.
	assignments := rules.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables)
	plan := masking.BuildPlan(tables, assignments, hash)
	if !plan.Runnable() {
		return 0, 0, aferrors.Coded(aferrors.AFMSK010,
			"detail", masking.DescribeProblems(plan.Problems))
	}

	// Refuse if a changed platform table has unmatched columns that would be
	// copied unchanged. These are columns no rule (user, preset, or built in)
	// classified, and the fail closed default could not empty them. Production
	// rows reached the table during the copy, so copying them unchanged is not
	// acceptable. No baseline means no new refusal (the existing behaviour
	// applies all rules to all tables).
	if len(changedTables) > 0 {
		changedSet := make(map[string]bool, len(changedTables))
		for _, t := range changedTables {
			changedSet[t] = true
		}
		var problematic []masking.Assignment
		for _, a := range plan.CopiedUnchanged() {
			if changedSet[a.Table.String()] {
				problematic = append(problematic, a)
			}
		}
		if len(problematic) > 0 {
			var details []string
			for _, a := range problematic {
				details = append(details, a.Table.String()+"."+a.Column.Name)
			}
			return 0, 0, aferrors.Coded(aferrors.AFMSK010,
				"detail", fmt.Sprintf("production rows reached platform table(s) during the copy and no rule can mask the column(s): %s", strings.Join(details, ", ")))
		}
	}

	columns := 0
	for _, t := range plan.Tables {
		columns += len(t.Columns)
	}
	o.event(s, events.MaskPlanned,
		fmt.Sprintf("masking %d columns across %d tables", columns, len(plan.Tables)),
		events.F("tables", len(plan.Tables)), events.F("columns", columns),
		events.F("unclassified", len(plan.Unclassified)), events.F("percent", 0))

	if len(plan.Unclassified) > 0 {
		// Reported, not refused. Refusing would make the first run of a real
		// schema impossible; saying nothing would let the columns ship.
		o.progress(fmt.Sprintf(
			"%d columns matched no rule and may hold something: %s",
			len(plan.Unclassified), masking.DescribeColumns(plan.Unclassified, 6)))
	}

	// Asked here and nowhere else, because here is the only place the answer
	// is a fact. The policy hook runs before anything is created and is given
	// a manifest, which names no columns; this is given a catalogue that was
	// read from the database eleven lines up and a plan assigned against it.
	//
	// Before the executor rather than after it, so a refusal costs the rows
	// nothing: the candidate is not masked, not verified and never published,
	// and provider.Branch refuses a version that was not published. A hook
	// that answered after Apply would be reviewing a database it could no
	// longer stop anybody from branching.
	if err := o.checkMasking(ctx, tables, plan); err != nil {
		return 0, 0, err
	}
	o.noteLoginColumns(tables, plan)
	if copied := plan.CopiedUnchanged(); len(copied) > 0 {
		// The half of that list the default could not empty. These hold
		// exactly what production holds, and the sentence above did not
		// distinguish them from the ones that were emptied.
		o.progress(fmt.Sprintf(
			"%d columns copied unchanged with no rule: %s",
			len(copied), masking.DescribeColumns(copied, 6)))
	}

	// Counted here rather than read off the executor because the callback is
	// what the percentage has to be derived from, and it reports one table at a
	// time. Apply serializes the callback, even when parallel workers report
	// from their own goroutines, so a plain counter is safe here.
	finished := 0
	exec, err := masking.NewExecutor(masking.ExecutorOptions{
		Key: key, Clock: o.opts.Clock,
		// The golden copy is the only database this executor writes, and the
		// refresh is filling it. Only here, and not on MaskApply, which writes a
		// branch.
		AllowDeferredKeys: true,
		CutOff:            removed,
		Emptied:           o.goldenSessions != nil && len(o.goldenSessions.Touched) > 0,
		// Four tables at once, each on its own connection to the same copy. Only
		// the refresh asks for this: MaskApply writes a branch and stays serial.
		Parallel: 4,
		Connect: func(ctx context.Context) (*pgx.Conn, error) {
			return connectCopy(ctx, url.Reveal(), "the database copy being masked")
		},
		Progress: func(p masking.Progress) {
			if !p.Finished {
				return
			}
			finished++
			percent := 100
			if len(plan.Tables) > 0 {
				percent = finished * 100 / len(plan.Tables)
			}
			o.event(s, events.MaskProgress,
				fmt.Sprintf("masked %s (%d rows)", p.Table, p.Rows),
				events.F("table", p.Table), events.F("rows", p.Rows),
				events.F("percent", percent))
			o.progress(fmt.Sprintf("masked %s (%d rows)", p.Table, p.Rows))
		},
	})
	if err != nil {
		return 0, 0, aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
	}
	res, err := exec.Apply(ctx, conn, plan)
	if err != nil {
		return res.Rows, res.Tables, maskingFailure(err, interruptedRefresh)
	}
	o.event(s, events.MaskApplied,
		fmt.Sprintf("masked %d rows across %d tables", res.Rows, res.Tables),
		events.F("rows", res.Rows), events.F("tables", res.Tables),
		events.F("percent", 100))

	if note := masking.DescribeNotLooked(res.NotLooked); note != "" {
		o.progress(note)
	}
	o.tellLeftovers(res.Left)
	o.replacedKeys = exec.Replaced()
	o.tellReplacedKeys(o.replacedKeys)
	o.applied = verify.PackApplied(masking.AppliedRules(assignments))
	return res.Rows, res.Tables, nil
}

// tellLeftovers says what was cleaned outside the tables, because a file that
// is empty or a table that is gone is something a person will look for.
func (o *Orchestrator) tellLeftovers(left masking.Leftovers) {
	if left.LargeObjects > 0 {
		o.progress(fmt.Sprintf("emptied %d large objects, because no rule can say what is in them", left.LargeObjects))
	}
	if len(left.Removed) > 0 {
		o.progress("removed, because the copy could reach another server through it: " + strings.Join(left.Removed, ", "))
	}
}

// tellReplacedKeys names each column that the app may not be able to read now.
func (o *Orchestrator) tellReplacedKeys(replaced []verify.ReplacedKeys) {
	for _, r := range replaced {
		o.progress(r.String())
	}
}

// verifyDatabase reads a database back and signs what it found.
//
// The provenance is signed alongside the report rather than only stamped on
// the provider's own copy, because a published golden is read by a machine
// that has only the store: an annotation on a Docker image never leaves the
// daemon that holds it, and a claim about whose data a dump is has to be one
// the puller can check.
func (o *Orchestrator) verifyDatabase(
	ctx context.Context, s *session, url secrets.Value, hash, prov string,
) (verify.Report, string, error) {
	conn, err := connectCopy(ctx, url.Reveal(), "the masked database copy")
	if err != nil {
		return verify.Report{}, "", err
	}
	defer func() { _ = conn.Close(context.Background()) }()

	o.event(s, events.MaskVerifying, "reading the masked copy back",
		events.F("phase", "verifying"))

	plan, err := o.planOf(ctx, conn)
	if err != nil {
		return verify.Report{}, "", err
	}
	report, err := verify.Scan(ctx, conn, verify.Options{
		Now:      func() time.Time { return o.opts.Clock.Now() },
		Progress: func(line string) { o.progress("verification: " + line) },
		Unruled:  plan.CopiedUnchangedNames(),
		Masked:   plan.Masked(""),
	})
	if err != nil {
		return report, "", aferrors.Wrap(err, aferrors.AFMSK002,
			"detector", "scan", "table", "any", "column", "any")
	}

	report.ReplacedKeys = o.replacedKeys
	if s != nil && s.dbProv != nil && holdsLongRecord(s.dbProv.Name()) {
		report.Applied, report.Limits = o.applied, o.limits
	}
	report.Sessions, o.goldenSessions = o.goldenSessions, nil

	_, priv, err := verify.GenerateKey()
	if err != nil {
		return report, "", err
	}
	att, err := verify.Sign(report, "", hash, prov, priv)
	if err != nil {
		return report, "", err
	}
	body, err := json.Marshal(att)
	if err != nil {
		return report, "", err
	}

	o.tellKept("", report)
	if !report.Clean() {
		// The refusal that the whole product rests on. A golden that fails
		// here is never published, so it can never be branched, so no
		// environment can hold it.
		//
		// One event per finding, at error level, because the refusal below
		// names only the first and the pane counts them. Somebody looking at a
		// failed refresh wants to know whether one column leaked or forty.
		for _, f := range report.Findings {
			o.eventErr(s, events.MaskFinding,
				fmt.Sprintf("%s found %s in %s.%s.%s",
					f.Detector, f.Column, f.Schema, f.Table, f.Column),
				events.F("detector", f.Detector),
				events.F("table", f.Schema+"."+f.Table), events.F("column", f.Column))
		}
		// A skip with no findings reaches here now, and it did not before, so
		// this index was safe and is not. Clean() used to ignore Skipped, which
		// meant every path into this branch had at least one finding;
		// report.Findings[0] on a report whose only problem is an unreadable
		// column is an index out of range, and the fix for a silent pass would
		// have been a panic. Findings first, because a column the scan READ and
		// disliked is the more specific answer.
		if len(report.Findings) > 0 {
			first := report.Findings[0]
			return report, string(body), aferrors.Coded(aferrors.AFMSK002,
				"detector", first.Detector, "table", first.Schema+"."+first.Table,
				"column", first.Column)
		}
		for _, skipped := range report.Skipped {
			o.eventErr(s, events.MaskFinding,
				"verification could not read "+skipped,
				events.F("skipped", skipped))
		}
		// Safe because !Clean() with no findings means Skipped is non empty,
		// which is Clean()'s definition and not an assumption about the caller.
		table, column, detail := describeSkip(report.Skipped[0])
		return report, string(body), aferrors.Coded(aferrors.AFMSK011,
			"table", table, "column", column, "detail", detail)
	}
	msg := report.NothingToScan()
	if msg == "" {
		msg = fmt.Sprintf("verified %d columns across %d tables", report.Columns, report.Tables)
	}
	o.event(s, events.MaskVerified, msg,
		events.F("tables", report.Tables), events.F("columns", report.Columns),
		events.F("rows_sampled", report.RowsSampled), events.F("verified", true),
		events.F("columns_unread", len(report.Unread)),
		events.F("columns_unruled", len(report.Unruled)))
	if len(report.Unruled) > 0 {
		o.progress(fmt.Sprintf("%d columns copied unchanged with no rule", len(report.Unruled)))
	}
	return report, string(body), nil
}

// tellKept names the columns that hold real values, and for each one that stops the
// copy the line that keeps it.
func (o *Orchestrator) tellKept(store string, report verify.Report) {
	for _, k := range report.Kept {
		o.progress(store + k.String())
	}
	for _, f := range report.Findings {
		if f.Keep != "" {
			o.progress(store + f.String())
		}
	}
}

// planOf is the plan for a copy, for the verification scan to carry which columns
// masking left as they are.
//
// Computed here, beside the scan, rather than handed down from the masking
// step, because three of the four paths that verify a database never masked
// it: af mask verify reads a branch somebody already masked, af golden verify
// reads a published golden, and a pull reads what another machine published.
// The rules file on this machine is the one thing all four have, and a plan
// built from it against the database being scanned is exactly the list af
// mask plan would print at the bottom.
func (o *Orchestrator) planOf(ctx context.Context, conn *pgx.Conn) (masking.Plan, error) {
	rules, hash, err := o.rules()
	if err != nil {
		return masking.Plan{}, err
	}
	tables, err := masking.ReadCatalog(ctx, conn)
	if err != nil {
		return masking.Plan{}, aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
	}
	// Deferred keys on: this reports what the refresh copied unchanged, so it must read the same plan the refresh runs.
	return masking.BuildPlan(tables, rules.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables), hash), nil
}

// describeSkip splits one of verify.Scan's skipped lines into the fields the
// error catalogue names.
//
// The line is "schema.table.column: reason", so the column is what follows the
// LAST dot rather than the first: a schema qualified name has two, and cutting
// on the first turns public.customers.notes into table "public" and column
// "customers.notes". Written as its own function because that off by one is
// invisible in an error nobody has triggered yet.
func describeSkip(line string) (table, column, detail string) {
	where, detail, _ := strings.Cut(line, ": ")
	table, column = where, ""
	if i := strings.LastIndex(where, "."); i >= 0 {
		table, column = where[:i], where[i+1:]
	}
	return table, column, detail
}

// PlanResult is what af mask plan produced.
type PlanResult struct {
	Plan      masking.Plan
	RulesHash string
	// Source names the database the schema was read from, for the caller to
	// print. A plan is about a schema, and which schema is not obvious when
	// there are two it could have been.
	Source string
	// Definitions names the parts of the schema that hold what looks like real
	// data. Masking changes rows and leaves them as they are.
	Definitions []string
}

// MaskPlan reads a database and reports what masking would do to it.
//
// The environment's own branch when there is one, so somebody iterating on
// rules sees the effect on the schema they actually have rather than on a
// description of it.
//
// The configured source when there is not, and that fallback is the whole
// point of this comment. `af mask plan` in a fresh checkout is the first thing
// anybody does with masking, before `af up` has ever run, and it used to fail
// there: no branch exists, so the connection was refused, and what it said was
// that a golden with no name no longer existed. Three things wrong at once.
// The schema a plan is about is the source's schema, which the golden is a
// copy of, so reading it from the source is not a lesser answer. It is the
// same answer one step earlier, which is where somebody fixing a masking rule
// wants it.
//
// With neither, the refusal says so plainly rather than describing a database
// that was never configured.
func (o *Orchestrator) MaskPlan(ctx context.Context) (*PlanResult, error) {
	rules, hash, err := o.rules()
	if err != nil {
		return nil, err
	}

	conn, closeConn, source, err := o.connectForPlan(ctx)
	if err != nil {
		return nil, err
	}
	defer closeConn()

	tables, err := masking.ReadCatalog(ctx, conn)
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
	}
	// Not a reason to withhold a plan, and never passed over: a list that could not
	// be made says so.
	definitions, err := verify.Definitions(ctx, conn)
	if err != nil {
		definitions = []string{"the definitions could not be read, so nothing looked for real data in them"}
	}
	return &PlanResult{
		Definitions: definitions,
		// Deferred keys on: the plan the person reads is the plan MaskApply runs.
		Plan:      masking.BuildPlan(tables, rules.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables), hash),
		RulesHash: hash,
		Source:    source,
	}, nil
}

// maskedNoteColumns is how many columns the note names before it counts the rest.
const maskedNoteColumns = 12

// MaskedByDefaultNote names the columns of this environment's database whose
// text was replaced only because no rule names them, for a report about an
// application that did not work. It is empty when there are none, or when the
// database cannot be read: a guess about the cause is worse than no guess.
//
// Names only. A replaced value is made up, and it is still nobody's business.
func (o *Orchestrator) MaskedByDefaultNote(ctx context.Context) string {
	if !o.opts.Manifest.HasPostgres() {
		return ""
	}
	conn, closeConn, err := o.connectBranch(ctx)
	if err != nil {
		return ""
	}
	defer closeConn()
	rules, hash, err := o.rules()
	if err != nil {
		return ""
	}
	tables, err := masking.ReadCatalog(ctx, conn)
	if err != nil {
		return ""
	}
	plan := masking.BuildPlan(tables, rules.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables), hash)
	return maskedByDefaultNote(plan.ReplacedByDefault())
}

func maskedByDefaultNote(columns []string) string {
	if len(columns) == 0 {
		return ""
	}
	named, more := columns, ""
	if len(named) > maskedNoteColumns {
		named = named[:maskedNoteColumns]
		more = fmt.Sprintf(" and %d more ('af mask plan' lists all)", len(columns)-maskedNoteColumns)
	}
	return fmt.Sprintf("masking replaced %d columns that no rule names, and an application that needs a real value in one of them fails for that reason and not because of the change: %s%s. "+
		"Keep one that holds nothing about a person with 'af mask decide %s preserve --why \"...\"'",
		len(columns), strings.Join(named, ", "), more, columns[0])
}

// DraftResult is what MaskDraft read, for the command that writes it down.
type DraftResult struct {
	Tables []masking.Table
	// Assignments are what the built in rules alone decided, column by
	// column, which is what a fresh masking.yaml is written from.
	Assignments []masking.Assignment
	// Source names the database the schema was read from.
	Source string
	// Refused are drafted rules the plan will refuse, found by reading the draft
	// back the way the plan does. The draft keeps those rules, so `af mask plan`
	// still refuses them; init lists them so the person decides before that.
	Refused []masking.Assignment
}

// MaskDraft reads a schema and classifies it with the built in rules alone.
//
// The built in rules alone, deliberately, and not the rule set the manifest
// names. This is what `af mask init` writes masking.yaml from, and a draft
// that read the file it is about to replace would be a draft of the wrong
// thing: a rule somebody wrote and then asked to have regenerated would come
// back restated as though the defaults had chosen it.
func (o *Orchestrator) MaskDraft(ctx context.Context) (*DraftResult, error) {
	rules, err := masking.NewRuleSet(nil)
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
	}
	rules = o.withProviderFacts(rules)
	conn, closeConn, source, err := o.connectForPlan(ctx)
	if err != nil {
		return nil, err
	}
	defer closeConn()

	tables, err := masking.ReadCatalog(ctx, conn)
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
	}
	// Deferred keys on: init shows the decisions and refusals the plan will make.
	assignments := rules.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables)
	refused, err := masking.DraftRefusals(tables, assignments, func(rs *masking.RuleSet) (*masking.RuleSet, error) {
		return o.withProviderFacts(rs), nil
	}, masking.NewPostgresProber(conn))
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
	}
	return &DraftResult{Tables: tables, Assignments: assignments, Source: source, Refused: refused}, nil
}

// MaskingRulesPath is where the manifest says the rules live, resolved
// against the repository root.
func (o *Orchestrator) MaskingRulesPath() string {
	rules := manifest.DefaultMaskingRules
	if o.opts.Manifest.Database != nil && o.opts.Manifest.Database.MaskingRules != "" {
		rules = o.opts.Manifest.Database.MaskingRules
	}
	return filepath.Join(o.opts.Root, filepath.FromSlash(strings.TrimPrefix(rules, "./")))
}

// connectForPlan opens the branch if there is one and the source if there is
// not, and says which it opened.
//
// The branch is tried first and its failure is not reported when a source is
// available, because "there is no environment yet" is the normal state for
// this command rather than an error worth interrupting somebody with.
func (o *Orchestrator) connectForPlan(
	ctx context.Context,
) (conn *pgx.Conn, done func(), source string, err error) {
	conn, done, branchErr := o.connectBranch(ctx)
	if branchErr == nil {
		return conn, done, "this environment's branch", nil
	}

	url, urlErr := o.sourceURL(ctx)
	if urlErr != nil {
		return nil, nil, "", urlErr
	}
	if url.IsZero() {
		// Nothing to fall back to, so the branch's own failure is the honest
		// answer and it is passed through rather than replaced.
		return nil, nil, "", branchErr
	}

	conn, err = pgx.Connect(ctx, url.Reveal())
	if err != nil {
		// The variable's name rather than the value. A connection string is a
		// credential, and the reader needs to know which setting to look at
		// rather than what is currently in it.
		return nil, nil, "", aferrors.Wrap(err, aferrors.AFDB002,
			"host", "the source named by "+o.opts.Manifest.Database.SourceURLEnv)
	}
	return conn, func() { _ = conn.Close(context.Background()) },
		"the source named by " + o.opts.Manifest.Database.SourceURLEnv, nil
}

// MaskApply applies the plan to the environment's branch.
func (o *Orchestrator) MaskApply(ctx context.Context) (masking.Result, error) {
	s, err := o.open(ctx, "af mask apply")
	if err != nil {
		return masking.Result{}, err
	}
	defer s.close()

	return withUnmaskedBranch(ctx, s.dbProv, o.environmentBranch(ctx, s), func() (masking.Result, error) {
		return o.applyUnmasked(ctx, s)
	})
}

func (o *Orchestrator) applyUnmasked(ctx context.Context, s *session) (masking.Result, error) {
	key, err := o.MaskingKey(ctx, s)
	if err != nil {
		return masking.Result{}, err
	}
	rules, hash, err := o.rules()
	if err != nil {
		return masking.Result{}, err
	}

	// Connected through the session already open, rather than opening another.
	// Opening a second would take the branch lock a second time and wait on
	// the one this call is already holding, which is a deadlock that looks
	// exactly like another process being in the way.
	conn, err := connectSession(ctx, o, s)
	if err != nil {
		return masking.Result{}, err
	}
	defer func() { _ = conn.Close(context.Background()) }()

	tables, err := masking.ReadCatalog(ctx, conn)
	if err != nil {
		return masking.Result{}, aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
	}
	// Deferred keys on: this writes the environment's branch, a copy af created, and
	// the executor below has AllowDeferredKeys on, so the plan the person read and
	// the plan that runs are the same plan. See the matching note on the executor.
	plan := masking.BuildPlan(tables, rules.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables), hash)
	if !plan.Runnable() {
		return masking.Result{Refused: true}, aferrors.Coded(aferrors.AFMSK010,
			"detail", masking.DescribeProblems(plan.Problems))
	}

	// AllowDeferredKeys matches the planner option above: the branch is a copy af
	// created, so keys the plan defers run in one transaction on it.
	exec, err := masking.NewExecutor(masking.ExecutorOptions{
		Key: key, Clock: o.opts.Clock,
		AllowDeferredKeys: true,
		Progress: func(p masking.Progress) {
			if p.Finished {
				o.progress(fmt.Sprintf("masked %s (%d rows)", p.Table, p.Rows))
			}
		},
	})
	if err != nil {
		return masking.Result{}, err
	}
	res, err := exec.Apply(ctx, conn, plan)
	var interrupted *masking.InterruptedError
	var masked *masking.AfterRewriteError
	if aferrors.As(err, &interrupted) || aferrors.As(err, &masked) {
		return res, applyFailure(err)
	}
	if err == nil {
		o.tellLeftovers(res.Left)
		o.tellReplacedKeys(exec.Replaced())
	}
	return res, err
}

// maskingFailure codes an error out of the masking executor.
//
// An interrupted run is AF-MSK-016 and exits as interrupted. It used to be
// AF-MSK-010, "Masking could not run", which exits 3 as a configuration error: a
// control C during `af golden refresh` printed that with "unexpected EOF" after
// it, and neither the configuration nor the database was wrong.
//
// advice is the sentence about what to do next, and it differs by command. A
// refresh that is run again starts from a fresh copy of the source, so running
// it again is the answer. A branch that was interrupted is partly masked, and
// masking it again masks the rows already written a second time: the transforms
// are deterministic, so a value masked twice no longer matches the same value
// masked once in every other table, and every join across them breaks quietly.
func maskingFailure(err error, advice string) error {
	var interrupted *masking.InterruptedError
	if aferrors.As(err, &interrupted) {
		return aferrors.Wrap(err, aferrors.AFMSK016, "detail", interrupted.Error()+". "+advice)
	}
	return aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
}

// interruptedRefresh and interruptedApply are what an interrupted refresh and an
// interrupted af mask apply say to do next.
const (
	interruptedRefresh = "The half made database copy is thrown away, and running the refresh again starts from a fresh copy of the source"
	failedAfterApply   = "Every table of this branch is already masked: recreate it before masking again, with 'af down' and then 'af up', because masking a value that is already masked changes it"
	interruptedApply   = "This branch is now partly masked: recreate it before masking again, with 'af down' and then 'af up', because masking a value that is already masked changes it"
)

// applyFailure codes an error out of the executor for af mask apply.
//
// A run that failed after its last table left a branch that is masked, so its
// error says that as well: the remedy in it is for the next branch.
func applyFailure(err error) error {
	var masked *masking.AfterRewriteError
	if aferrors.As(err, &masked) {
		return aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error()+". "+failedAfterApply)
	}
	return maskingFailure(err, interruptedApply)
}

// MaskVerify reads the environment's branch back and reports what still looks
// real.
func (o *Orchestrator) MaskVerify(ctx context.Context) (verify.Report, error) {
	conn, closeConn, err := o.connectBranch(ctx)
	if err != nil {
		return verify.Report{}, err
	}
	defer closeConn()

	return o.scanCopy(ctx, conn)
}

func (o *Orchestrator) scanCopy(ctx context.Context, conn *pgx.Conn) (verify.Report, error) {
	plan, err := o.planOf(ctx, conn)
	if err != nil {
		return verify.Report{}, err
	}
	opts := verify.Options{Now: o.opts.Clock.Now, Unruled: plan.CopiedUnchangedNames(), Masked: plan.Masked("")}
	if db := o.opts.Manifest.Database; db != nil && db.Provider == schema.DBPgURL {
		return pgurl.ScanCopy(ctx, conn, opts)
	}
	return verify.Scan(ctx, conn, opts)
}

// connectBranch opens a reading session and a connection to this
// environment's database, and returns a function that closes both.
//
// Its callers, the mask plan and the mask verification, read the branch and
// write nothing, so the session holds no lock. MaskApply, which writes, opens
// its own locked session and connects through that.
func (o *Orchestrator) connectBranch(ctx context.Context) (*pgx.Conn, func(), error) {
	s, err := o.openReading(ctx)
	if err != nil {
		return nil, nil, err
	}
	conn, err := connectSession(ctx, o, s)
	if err != nil {
		s.close()
		return nil, nil, err
	}
	return conn, func() {
		_ = conn.Close(context.Background())
		s.close()
	}, nil
}

func connectCopy(ctx context.Context, address, target string) (*pgx.Conn, error) {
	conn, err := pgx.Connect(ctx, address)
	if err != nil {
		return nil, pgcopy.Unreachable(target, err)
	}
	return conn, nil
}

// connectSession connects using a session that is already open.
func connectSession(ctx context.Context, o *Orchestrator, s *session) (*pgx.Conn, error) {
	url, err := s.dbProv.ConnString(ctx, o.environmentBranch(ctx, s), provider.ConnDirect)
	if err != nil {
		return nil, err
	}
	o.opts.Redactor.Register(url.Reveal())

	conn, err := connectCopy(ctx, url.Reveal(), "the app copy's database")
	if err != nil {
		return nil, err
	}
	// A diagnostic read must fail if it would silently see only some rows.
	// This setting does not bypass a policy or change the service login.
	if s.dbProv.Name() == "pgurl" {
		if _, err := conn.Exec(ctx, "SET row_security = off"); err != nil {
			_ = conn.Close(context.WithoutCancel(ctx))
			return nil, err
		}
	}
	return conn, nil
}

// Goldens lists what exists.
//
// A read, so it takes no lock: the list is most wanted while af up is
// branching one of them.
func (o *Orchestrator) Goldens(ctx context.Context) ([]provider.GoldenVersion, error) {
	s, err := o.openReading(ctx)
	if err != nil {
		return nil, err
	}
	defer s.close()
	goldens, err := s.dbProv.ListGoldens(ctx)
	o.MarkOldGoldens(goldens)
	return goldens, err
}

// goldensInUseWithin is the internal version of GoldensInUse that takes a
// session, for testing.
func (o *Orchestrator) goldensInUseWithin(ctx context.Context, s *session) ([]GoldenUse, error) {
	resources, err := s.dbProv.Inventory(ctx)
	if err != nil {
		return nil, err
	}

	// Group environments by golden version from the "from" label.
	useMap := make(map[string]map[string]struct{})
	for _, r := range resources {
		if r.Kind == "golden" || r.Kind == "candidate" {
			continue
		}
		if r.EnvID == "" {
			continue
		}
		from, ok := r.Labels["from"]
		if !ok || from == "" {
			continue
		}
		if _, ok := useMap[from]; !ok {
			useMap[from] = make(map[string]struct{})
		}
		useMap[from][r.EnvID] = struct{}{}
	}

	// Convert to sorted slice.
	var out []GoldenUse
	for version, envs := range useMap {
		envList := make([]string, 0, len(envs))
		for env := range envs {
			envList = append(envList, env)
		}
		sort.Strings(envList)
		out = append(out, GoldenUse{Version: version, Environments: envList})
	}
	// Sort by version then by environment id (already sorted envs)
	sort.Slice(out, func(i, j int) bool {
		return out[i].Version < out[j].Version
	})
	return out, nil
}

// GoldenUse describes one golden version and the environments that use it as
// their source.
type GoldenUse struct {
	Version      string
	Environments []string
}

// GoldensInUse reports which golden versions are currently the source of one
// or more environments, grouped by version.
//
// It opens a reading session the way Goldens does (openReading), calls
// dbProv.Inventory, and for every resource whose Kind is not "golden" and not
// "candidate" and whose EnvID is non empty and whose Labels["from"] is non
// empty, groups EnvID by that version. Sorted by version then environment id,
// deduplicated.
//
// A provider that does not record "from" gives an empty result, and that is
// documented here: the provider's own AF-DB-005 refusal at destroy time stays
// the authority, this is only the early look.
func (o *Orchestrator) GoldensInUse(ctx context.Context) ([]GoldenUse, error) {
	s, err := o.openReading(ctx)
	if err != nil {
		return nil, err
	}
	defer s.close()
	return o.goldensInUseWithin(ctx, s)
}

// destroyEnvironmentDatabasesWithin is the internal version of
// DestroyEnvironmentDatabases that takes a session, for testing.
func (o *Orchestrator) destroyEnvironmentDatabasesWithin(ctx context.Context, s *session, envIDs []string) (removed int, err error) {
	resources, err := s.dbProv.Inventory(ctx)
	if err != nil {
		return 0, err
	}

	// Build a lookup from EnvID to resource for non-golden, non-candidate resources.
	envToResource := make(map[string]provider.Resource)
	for _, r := range resources {
		if r.Kind == "golden" || r.Kind == "candidate" {
			continue
		}
		if r.EnvID != "" {
			envToResource[r.EnvID] = r
		}
	}

	var errs []error
	for _, envID := range envIDs {
		res, ok := envToResource[envID]
		if !ok {
			errs = append(errs, fmt.Errorf("af golden gc: no database branch is recorded for environment %s", envID))
			continue
		}
		branch := provider.Branch{EnvID: envID, ProviderRef: res.ID}
		if destroyErr := o.guardedDestroy(ctx, s, envID, branch.ProviderRef, func(c context.Context) error { return s.dbProv.Destroy(c, branch) }); destroyErr != nil {
			errs = append(errs, fmt.Errorf("af golden gc: removing the database of environment %s: %w", envID, destroyErr))
			continue
		}
		removed++
	}

	if len(errs) > 0 {
		return removed, errors.Join(errs...)
	}
	return removed, nil
}

// DestroyEnvironmentDatabases removes the database for each environment id in
// envIDs. It opens a session the way DestroyGolden does ("af golden gc"), takes
// the PUBLICATION lock the same way DestroyGolden does, and for each env id
// looks up its Inventory resource (Kind not golden/candidate, EnvID equal) and
// calls dbProv.Destroy(ctx, provider.Branch{EnvID: id, ProviderRef:
// resource.ID}). It never stops at the first failure; it returns how many went
// and a joined error naming each failure.
func (o *Orchestrator) DestroyEnvironmentDatabases(ctx context.Context, envIDs []string) (removed int, err error) {
	unlock, lockErr := o.ReplayStore().LockPublication(ctx)
	if lockErr != nil {
		return 0, lockErr
	}
	defer unlock()

	s, err := o.open(ctx, "af golden gc")
	if err != nil {
		return 0, err
	}
	defer s.close()
	return o.destroyEnvironmentDatabasesWithin(ctx, s, envIDs)
}

// SelectGolden is the golden af up would branch, out of a listing, for the
// project whose identity is want. It returns nil when none is usable, and
// beside it the number of verified goldens that were refused because they were
// made for something else.
//
// Exported so that af start answers "is there a golden" with the SAME rule the
// run uses rather than a paraphrase of it. The doctor lists the Docker
// provider's images directly, because Goldens above goes through open and
// takes this branch's lock, and a status command that copied the selection
// rule into its own file would be one refactor away from reporting a golden
// the run then refuses: unverified, or another project's.
func SelectGolden(goldens []provider.GoldenVersion, want string) (*provider.GoldenVersion, int) {
	id, refused := pickGolden(goldens, want)
	if id == "" {
		return nil, refused
	}
	for i := range goldens {
		if goldens[i].ID == id {
			return &goldens[i], refused
		}
	}
	return nil, refused
}

// DestroyGolden removes one.
func (o *Orchestrator) DestroyGolden(ctx context.Context, version string) error {
	unlock, lockErr := o.ReplayStore().LockPublication(ctx)
	if lockErr != nil {
		return lockErr
	}
	defer unlock()
	if err := o.checkReplayGoldenPin(version); err != nil {
		return err
	}
	s, err := o.open(ctx, "af golden gc")
	if err != nil {
		return err
	}
	defer s.close()
	for _, ds := range datastoreDeclarations(o.opts.Manifest) {
		if own, ok := strings.CutPrefix(version, ds.Name+"."); ok {
			return o.hidden(ctx, o.withDatastore(ctx, ds, func(p provider.Datastore) error { return p.DestroyGolden(ctx, own) }))
		}
	}
	return o.hidden(ctx, s.dbProv.DestroyGolden(ctx, version))
}

// hiddenError is an error whose text shows no address or password, and which is still
// the same error to everything that asks what it is.
type hiddenError struct {
	said string
	err  error
}

func (e hiddenError) Error() string { return e.said }
func (e hiddenError) Unwrap() error { return e.err }

// hidden is for the words of a provider or a driver, which can hold the address it
// called, with the user and the password in it.
func (o *Orchestrator) hidden(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	o.learnSecrets(context.WithoutCancel(ctx), nil)
	return hiddenError{o.hide(err.Error()), err}
}

// PreviewRow is one row before and after masking.
type PreviewRow struct {
	Column string
	Before string
	After  string
}

// MaskPreview shows what a few rows would look like after masking.
//
// It reads, transforms in memory, and writes nothing. Somebody iterating on
// rules needs to see the output before committing to it, and the alternative,
// applying and looking, is irreversible on a branch they may want to keep.
func (o *Orchestrator) MaskPreview(ctx context.Context, table string, rows int) ([][]PreviewRow, error) {
	if rows <= 0 {
		rows = 3
	}
	s, err := o.open(ctx, "af mask preview")
	if err != nil {
		return nil, err
	}
	defer s.close()

	key, err := o.MaskingKey(ctx, s)
	if err != nil {
		return nil, err
	}
	rules, hash, err := o.rules()
	if err != nil {
		return nil, err
	}
	conn, err := connectSession(ctx, o, s)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.Background()) }()

	tables, err := masking.ReadCatalog(ctx, conn)
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFMSK010, "detail", err.Error())
	}
	// Deferred keys on, so the preview shows the values apply writes: the plan that
	// preview reads is the one MaskApply runs.
	plan := masking.BuildPlan(tables, rules.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables), hash)

	for _, tp := range plan.Tables {
		if table != "" && tp.Table.Name != table && tp.Table.String() != table {
			continue
		}
		previewed, previewErr := masking.Preview(ctx, conn, tp, key, rows)
		if previewErr != nil {
			return nil, previewErr
		}
		out := make([][]PreviewRow, 0, len(previewed))
		for _, row := range previewed {
			converted := make([]PreviewRow, 0, len(row))
			for _, cell := range row {
				converted = append(converted, PreviewRow(cell))
			}
			out = append(out, converted)
		}
		return out, nil
	}
	if table != "" {
		return nil, aferrors.Coded(aferrors.AFMSK010,
			"detail", "no table called "+table+" is being masked; 'af mask plan' lists the ones that are")
	}
	return nil, nil
}

// VerifyGolden re-checks a published golden.
//
// Worth doing because a golden published under one set of rules is not
// verified under another, and because an import path will eventually let a
// golden arrive without ever having been checked here.
func (o *Orchestrator) VerifyGolden(ctx context.Context, version string) (verify.Report, error) {
	s, err := o.open(ctx, "af golden verify")
	if err != nil {
		return verify.Report{}, err
	}
	defer s.close()

	verifyEnv := o.envID + "-verify"
	branch, err := o.scratchBranch(ctx, s, version, verifyEnv, nil)
	if err != nil {
		return verify.Report{}, err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		// Removed whether or not the check passed. A verification branch that
		// outlives the check is a copy of the data nobody is watching.
		o.dropAndSay(c, s, branch)
	}()

	// The check connects and reads this branch, so its mail provider comes off
	// first. The deferred destroy above removes the branch on refusal.
	if merr := o.clearMailOnBranch(ctx, s, branch); merr != nil {
		return verify.Report{}, merr
	}

	url, err := s.dbProv.ConnString(ctx, branch, provider.ConnDirect)
	if err != nil {
		return verify.Report{}, err
	}
	o.opts.Redactor.Register(url.Reveal())

	conn, err := connectCopy(ctx, url.Reveal(), "the masked database copy")
	if err != nil {
		return verify.Report{}, err
	}
	defer func() { _ = conn.Close(context.Background()) }()

	return o.scanCopy(ctx, conn)
}

// platformRulesAfterCopy decides which platform tables the rules may leave
// alone, from what the copy and the seed did to them.
//
// A table is left alone only on positive knowledge: the provider handed over a
// fingerprint of it before anything was written, and it is the same now. A table
// that changed has rows somebody wrote, so its rules apply (production rows may
// have arrived), and with no fingerprint at all, or none that can be read, no
// table is exempt. Only a Supabase provider declares tables to leave alone, so
// anything else returns its rules untouched.
func platformRulesAfterCopy(
	ctx context.Context, url secrets.Value, rules *masking.RuleSet, baseline map[string]string,
) *masking.RuleSet {
	if !rules.LeavesTablesAlone() {
		return rules
	}
	if baseline == nil {
		return rules.WithoutLeftAlone()
	}
	after, err := supabasedb.PlatformFingerprints(ctx, url)
	if err != nil {
		return rules.WithoutLeftAlone()
	}
	return rules.AlsoCarried(supabasedb.ChangedPlatformTables(baseline, after))
}
