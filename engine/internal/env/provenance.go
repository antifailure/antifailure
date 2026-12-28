package env

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Which project a golden was made for, and out of what.
//
// A golden pool is shared. The Docker provider keeps goldens as images on the
// daemon, and a daemon is machine wide, so every project on a laptop draws
// from one pool; a configured golden store is shared on purpose, by a fleet.
// Selection therefore has to answer "may this environment branch that golden",
// and until this file existed it answered a different question.
//
// What it answered was "were the two masked under the same rules". That is a
// real question and the answer is still needed, but it is not the same
// question, and the gap between them is the whole defect: a project with no
// masking.yaml declares no rules, json.Marshal of a nil slice is the four
// bytes `null`, and every project on the machine without a masking.yaml
// therefore hashed to 74234e98afe7498f and shared one pool. The discriminator
// separated masking configurations. It did not separate projects, and the
// common configuration is no configuration.
//
// Reproduced before it was fixed, with the released binary and two ordinary
// Express repositories: acme-billing declared a production database and ran
// `af golden refresh`; nova-shop declared none, said in its own manifest that
// "branches will start empty", and came up holding acme-billing's customers
// and regions tables with acme-billing's rows in them. Copying one project's
// data into another project's preview is the failure this product is sold to
// prevent.
//
// So a golden now records the identity of the work that produced it, and
// selection is equality on that identity. The parts, and why each one is
// stable across the reuse that has to keep working:
//
//   - project, the manifest name. It travels with the repository, so it is the
//     same on a laptop, on every branch, on a CI runner with a fresh checkout,
//     and on a second machine that pulls from the store. The repository root
//     path has none of those properties: CI checks out somewhere new every
//     run, a git worktree per branch is a different root, and the machine that
//     pulls a published golden has never seen the publisher's disk at all.
//     Keying on the path would cost a full refresh on every one of those,
//     which is a pool that never matches, which people route around.
//   - source, the NAME of the variable holding production's connection string,
//     never the string. The resolved host and database would discriminate
//     harder, and it is exactly the wrong choice: the runner that pulls a
//     published golden has no production credential, which is the entire point
//     of publishing, so it cannot resolve the variable and would compute a
//     different identity from the machine that made the golden. The declared
//     name is in the manifest, so both sides read the same thing. It also
//     keeps a production hostname out of a label and out of a shared bucket.
//   - seed, the command that fills a golden when there is no production to
//     copy. Change the command and the next run refuses the golden the old one
//     made rather than branching stale data.
//   - rules, the masking digest that used to be the whole of this. Still here,
//     still doing its own job: a golden of the right database masked under
//     rules somebody has since changed is a golden whose attestation answers a
//     different question from the one being asked.
//   - subset, because a slice of a database and the whole of it are different
//     content, and a manifest that turns subsetting on has changed what a
//     golden IS rather than how it was made.
//   - postgres, the major version. Branching a 16 golden into a project that
//     asks for 17 is a preview of a server the project does not run.
//
// The schema of the golden itself is deliberately not part of this. It is
// tempting, and it cannot work as an acceptance test: the golden holds
// production's schema, the project's own migrations have not run yet, and
// there is nothing on this side to compare it against without running them
// first. A fingerprint is good provenance to display and a bad key to match
// on, and matching on it would make every pool empty for one migration.
//
// What this deliberately does NOT separate: two projects that declare the same
// name, the same source variable, the same seed, the same rules, the same
// subset and the same major version. Those two goldens were made from the same
// inputs, and there is nothing observable that tells them apart. Separating
// them needs an identifier a person assigns, and the manifest has no field for
// one today. It is recorded here rather than left to be rediscovered.
type provenance struct {
	// Project is the manifest name.
	Project string
	// Source is the variable naming production, or the empty string.
	Source string
	// Seed is the manifest's seed command, or the empty string.
	Seed string
	// Rules is the masking rules digest, the same value GoldenVersion.RulesHash
	// carries.
	Rules string
	// Subset describes the slice the manifest asks for, or the empty string.
	Subset string
	// Postgres is the major version the golden holds.
	Postgres int
	// OldSeed is a golden that the version before a change filled, for one run.
	OldSeed bool
	// Sessions is how the tables that hold sign ins were emptied: the version of that
	// and what the manifest says about them. A golden made before it was done has no
	// such line, and is not branched.
	Sessions string
}

// sessionsRecipe goes up when a golden made by the version before holds sessions that
// this one would have removed.
const sessionsRecipe = "1"

// provenanceScheme prefixes every digest.
//
// A version rather than a bare hash, so that changing what goes into the
// recipe is a visible refusal of every older golden rather than a silent one.
// Anybody who bumps it should expect one refresh per project and should say so
// in the changelog.
const provenanceScheme = "gp1"

// digest is the value a golden records and selection compares.
//
// The canonical form names every field rather than relying on the order of a
// struct or of a JSON encoder. Reordering the fields of a Go struct is a
// refactor, and a refactor that silently invalidates every golden on every
// machine is the kind of change nobody connects to the refresh it causes.
func (p provenance) digest() string {
	var b strings.Builder
	write := func(k, v string) {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(v)
		b.WriteByte('\n')
	}
	write("project", p.Project)
	write("source", orNone(p.Source))
	write("seed", orNone(shortHash("seed", p.Seed)))
	write("rules", orNone(p.Rules))
	write("subset", orNone(p.Subset))
	write("postgres", strconv.Itoa(p.Postgres))
	if p.OldSeed {
		// Only then, so that every other golden keeps its identity.
		write("seeded by", "the version before a change")
	}
	if p.Sessions != "" {
		write("sessions", p.Sessions)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return provenanceScheme + "-" + hex.EncodeToString(sum[:10])
}

// describe says in one clause where a golden came from.
//
// It exists because the run used to print only "branching the database from
// gv_20260901033741_74234e98", an opaque identifier and nothing else, which is
// exactly as convincing when the choice is right as when it is wrong. A
// correct decision nobody can check is one refactor away from an incorrect one
// nobody notices.
//
// It describes THIS project's inputs, and it is only ever printed about a
// golden whose recorded identity is equal to this project's, so the two
// descriptions are the same description. The pinned path prints it too. It
// may, because a pin now requires that same equality: naming a version says
// which of this project's goldens to use, not that the check is waived.
func (p provenance) describe() string {
	parts := make([]string, 0, 3)
	parts = append(parts, "made for "+p.Project)
	switch {
	case p.Source != "":
		parts = append(parts, "from the database named by "+p.Source)
	case p.Seed != "":
		parts = append(parts, "from this project's seed command")
	default:
		parts = append(parts, "from no production database, so it holds no rows")
	}
	if p.Rules != "" {
		parts = append(parts, "under masking rules "+p.Rules)
	}
	return strings.Join(parts, ", ")
}

// empty reports that a golden with this provenance holds no production
// data: nothing named a source and nothing seeded it, so it is the schema the
// migrations built and no rows.
func (p provenance) empty() bool { return p.Source == "" && p.Seed == "" }

// origin names the manifest key that says where this golden's data comes from,
// and is empty when the manifest names neither.
//
// The source is named first because the two cannot both be set: the validator
// refuses database.source_url_env beside database.seed.
func (p provenance) origin() string {
	switch {
	case p.Source != "":
		return "database.source_url_env"
	case p.Seed != "":
		return "database.seed"
	default:
		return ""
	}
}

// refuseEmptyGolden stops a golden that holds nothing from being published as
// verified, when the manifest said where its contents were supposed to come
// from.
//
// The second, independent guard. The bug it was written beside was one route
// to an empty golden: `af golden refresh` never ran database.seed, so a
// project with no production database published a golden with no tables in it,
// called it verified, and `af up` branched it. Making the refresh run the seed
// closes that route. It closes only that route. A seed script that exits 0
// having written nothing, a source database that is empty because the variable
// points at the wrong one, and whatever the next one turns out to be, all
// arrive here looking exactly the same, and the product's own answer to all of
// them was the word verified.
//
// Tables rather than rows, and that distinction is the whole of why this can
// be a refusal rather than a warning. The masker's count is rows it rewrote,
// which is legitimately 0 for a database with data and no rules, so it cannot
// tell empty from unmasked. The verification's Tables is the count of tables
// its catalog read carried, which is 0 only when there is not one user table
// in the database. A seed that creates tables and inserts no rows is a
// judgement nobody should make for the person who wrote it; a seed that
// creates nothing at all is not a judgement.
//
// A project that declares neither key is never refused: an empty golden is
// what it asked for, it is documented as what it gets, and provenance.empty
// already names that state.
func refuseEmptyGolden(p provenance, report verify.Report) error {
	origin := p.origin()
	if origin == "" || report.Tables > 0 {
		return nil
	}
	return aferrors.Coded(aferrors.AFDB041, "origin", origin)
}

// provenanceOf is the identity of the golden this project may branch.
func (o *Orchestrator) provenanceOf() (provenance, error) {
	_, rules, err := o.rules()
	if err != nil {
		return provenance{}, err
	}
	p := provenance{
		Project:  o.opts.Manifest.Name,
		Rules:    rules,
		Postgres: databaseVersion(o.opts.Manifest),
	}
	if db := o.opts.Manifest.Database; db != nil {
		p.Source = db.SourceURLEnv
		p.Seed = db.Seed
		p.OldSeed = db.Seed != "" && o.opts.SeedRoot != ""
		p.Subset = subsetIdentity(db.Subset)
	}
	tables := o.sessionRules()
	list := func(names []string) string {
		names = slices.Clone(names)
		slices.Sort(names)
		return strings.Join(names, ",")
	}
	p.Sessions = sessionsRecipe + " adapter " + strings.Join(tables.Adapters, ",") + " empty " + list(tables.Named) + " keep " + list(tables.Kept)
	return p, nil
}

// leftByDefaults is what a copy made under an earlier masking.DefaultsVersion still holds.
var leftByDefaults = map[int]string{
	1: "copied text as it was where no rule named the column and it could not be empty",
	2: "could leave a name as it was in a column of phone numbers or codes",
	3: "could empty or change the shape of text without a rule and give the wrong migration result",
	4: "could reveal sensitive answers through their length or frequency",
	5: "could erase order states and other words your app needs",
	6: "could change a shared code prefix your app needs",
	7: "could reveal the number of digits in a private measurement",
	8: "could leave a private status such as a failed application readable",
}

// madeBefore is the recipe of a golden that an earlier version made: its version of the
// built in decisions, and whether it removed the sessions of real people.
type madeBefore struct {
	defaults int
	sessions bool
}

// left is what such a golden can still hold. Only the database's sessions are removed,
// so a new copy of a datastore has as many as the old one.
func (m madeBefore) left(store string) string {
	said := leftByDefaults[m.defaults]
	switch {
	case m.sessions || (store != "" && said != ""):
		return said
	case store != "":
		return "wrote down nothing about sessions"
	case said == "":
		return "did not remove the sessions of real people"
	}
	return said + ", and did not remove the sessions of real people"
}

// goldenFromOldDefaults says that a golden here was made for this project by a
// version whose built in decisions let something stand. It is not branched, because
// its recipe is another one, and a refusal that says only that no golden fits, or that
// the source is not set, would not tell anybody why. store is the name of a datastore,
// or empty for the primary database, and source is the variable that names production
// when this machine does not hold it. Nil when there is no such golden.
func (o *Orchestrator) goldenFromOldDefaults(goldens []provider.GoldenVersion, store, source string) error {
	old := o.oldGoldenIdentities()
	for _, g := range goldens {
		made, ours := old[strings.TrimSuffix(g.Provenance, storeSuffix(store))]
		if !ours || !strings.HasSuffix(g.Provenance, storeSuffix(store)) {
			continue
		}
		said := aferrors.Coded(aferrors.AFMSK001, "version", g.ID)
		said.Entry.Message = "The safe database copy " + g.ID + " was made by an earlier version of af, which " + made.left(store) +
			". It is not used any more."
		said.Entry.NextStep = o.howToRenew(store, source) + " Then delete the old one with 'af golden gc --yes'."
		return said
	}
	return nil
}

// howToRenew says how this machine gets a new copy. source is the variable that names
// production when this machine does not hold it. Only the database's copies are
// published, so a datastore is always refreshed here.
func (o *Orchestrator) howToRenew(store, source string) string {
	if source == "" {
		return "Run 'af golden refresh' to make a new one."
	}
	if published, err := o.goldenStore(); store == "" && err == nil && published != nil {
		return "Run 'af golden refresh' with this version of af on the machine that publishes, then 'af golden pull' here."
	}
	return "Set " + source + " here, then run 'af golden refresh'."
}

// oldCopyInUse is said of a database that an app copy keeps. It is not refused, because
// somebody may be working in it.
const oldCopyInUse = "%s of this app copy was made from a copy by an earlier version of af and can hold real people's sessions and names. %s"

// howToReplace says how an app copy gets off an old copy of the database. While there is
// no new one, 'af down' would only take a working app copy away, so that comes first.
func (o *Orchestrator) howToReplace(ctx context.Context, goldens []provider.GoldenVersion) string {
	const swap = "Run 'af down', then 'af up'"
	db := o.opts.Manifest.Database
	want, err := o.GoldenIdentity()
	if usable, _ := SelectGolden(goldens, want); err != nil || usable != nil || db == nil || db.SourceURLEnv == "" {
		return swap + "."
	}
	missing := ""
	if url, err := o.sourceURL(ctx); err == nil && url.IsZero() {
		missing = db.SourceURLEnv
	}
	return o.howToRenew("", missing) + " When it is there: " + swap + "."
}

// storeSuffix is what a datastore's goldens carry behind the project's identity.
func storeSuffix(store string) string {
	if store == "" {
		return ""
	}
	return ":" + store
}

// MarkOldGoldens marks the goldens an earlier version made for this project.
func (o *Orchestrator) MarkOldGoldens(goldens []provider.GoldenVersion) {
	old := o.oldGoldenIdentities()
	for i := range goldens {
		_, goldens[i].FromOlderAF = old[goldens[i].Provenance]
	}
}

// oldGoldenIdentities is what this project's goldens recorded under each earlier
// version of the built in decisions, and before the sessions of real people were
// removed. It is empty when the rules cannot be read, which every caller refuses on its
// own.
func (o *Orchestrator) oldGoldenIdentities() map[string]madeBefore {
	p, err := o.provenanceOf()
	if err != nil {
		return nil
	}
	declared, err := o.declaredRules()
	if err != nil {
		return nil
	}
	out := map[string]madeBefore{}
	for v := 1; v <= masking.DefaultsVersion; v++ {
		p.Rules = rulesHashOf(declared, v)
		without := p
		without.Sessions = ""
		out[without.digest()] = madeBefore{defaults: v}
		if v < masking.DefaultsVersion {
			out[p.digest()] = madeBefore{defaults: v, sessions: true}
		}
	}
	return out
}

// subsetIdentity describes the slice a manifest asks for, and is empty when it
// asks for none.
//
// A disabled subset block and an absent one produce the same golden, so they
// produce the same identity. The relationships are sorted because a manifest
// listing the same two in the other order asks for the same slice, and a
// refresh forced by moving a line is a refresh nobody can explain.
func subsetIdentity(s *schema.Subset) string {
	if s == nil || !s.Enabled {
		return ""
	}
	follow := "default"
	if s.FollowDependents != nil {
		follow = strconv.Itoa(*s.FollowDependents)
	}
	virtual := make([]string, 0, len(s.VirtualRelationships))
	for _, r := range s.VirtualRelationships {
		virtual = append(virtual, r.From+">"+r.To)
	}
	sort.Strings(virtual)
	return shortHash("subset", fmt.Sprintf("%s|%s|%d|%s|%s",
		s.SeedTable, s.SeedWhere, s.MaxRows, follow, strings.Join(virtual, ",")))
}

// shortHash digests one component under its own domain separator, so that a
// seed command and a subset description can never collide with each other.
func shortHash(domain, body string) string {
	if body == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(domain + "\x00" + body))
	return hex.EncodeToString(sum[:8])
}

// orNone spells an absent component rather than leaving it blank, so that
// "declares no source" and "declares a source named the empty string" cannot
// hash to the same thing.
func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// GoldenIdentity is the value a golden has to record for this project to be
// allowed to branch it.
//
// Exported for the commands that have to reason about the same pool the
// selector does. `af golden gc` is the sharp one: it used to sweep every
// golden the daemon held, so running it in one project deleted another
// project's goldens, which is the same shared pool defect pointing the other
// way. `af golden list` uses it to say which rows are this project's rather
// than presenting a machine's worth of goldens as though they were all
// available here.
func (o *Orchestrator) GoldenIdentity() (string, error) {
	p, err := o.provenanceOf()
	if err != nil {
		return "", err
	}
	return p.digest(), nil
}

// oldSeedIdentity is what a golden records that af ci had the version before a
// change fill. The run deletes it, so one that is there was left by a run that was
// killed, or belongs to one that goes on. af golden gc removes the first kind.
func (o *Orchestrator) oldSeedIdentity() (string, error) {
	p, err := o.provenanceOf()
	if err != nil {
		return "", err
	}
	p.OldSeed = true
	return p.digest(), nil
}
