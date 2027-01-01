package env

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/datastore/clickhouse"
	"github.com/antifailure/antifailure/engine/internal/datastore/mysql"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The second store, brought up beside the first.
//
// Everything in env.go about a database is about ONE database, because
// schema.Database is one struct and it is Postgres. A manifest can now declare
// datastores, and until this file existed nothing read that list at run time:
// the validator refused a store with no stance and the report named it, and an
// `af up` did nothing about it at all. An analytics product's twin therefore
// still held a masked Postgres and zero events.
//
// What this does is the same six steps the database gets, per declared store:
// choose a golden made for this project, refresh one when there is none, mask
// it, verify it, branch it, and hand the branch's address to the services. The
// steps are not re-implemented; the provider interface is the same one, the
// masking rules are the same rules, and the verification is the same scanner.

// datastoreURLPrefix and datastoreURLSuffix bracket the variable a service
// reads a store's address from.
//
// AF_DATASTORE_EVENTS_URL for a store called events. One predictable rule
// rather than a per engine convention, because the engine's job is to say
// where the store is and the application's job is to know what to do with it,
// and a name invented per engine would be a list this file has to keep in step
// with every application's configuration.
const (
	datastoreURLPrefix = "AF_DATASTORE_"
	datastoreURLSuffix = "_URL"
)

// DatastoreURLVar is the variable a service reads one store's address from.
func DatastoreURLVar(name string) string {
	var b strings.Builder
	b.WriteString(datastoreURLPrefix)
	for _, r := range strings.ToUpper(name) {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	b.WriteString(datastoreURLSuffix)
	return b.String()
}

// datastoreHandle is one declared store and the provider serving it.
type datastoreHandle struct {
	decl schema.Datastore
	prov provider.Datastore
	// server is the local container this store lives on, when it lives on
	// one, and serverRef names it. It is what the runtime attaches to the
	// environment's network so a service can reach the store by name.
	server    local.Attachable
	serverRef string
	// warning says that other containers can open the server.
	warning string
	// kept says that the teardown now running left this store's branch and gave
	// the reason, so the replay of the log does not try it or name it again.
	kept bool
}

// datastoreDeclarations returns the stores a manifest declares other than the
// primary.
//
// The primary is the entry database: normalizes into, and it is brought up by
// o.database. Bringing it up twice would branch two databases and hand the
// services the second one.
func datastoreDeclarations(m *schema.Manifest) []schema.Datastore {
	if m == nil {
		return nil
	}
	out := make([]schema.Datastore, 0, len(m.Datastores))
	for _, ds := range m.Datastores {
		if ds.Name == schema.PrimaryDatastore {
			continue
		}
		out = append(out, ds)
	}
	return out
}

// isGoldenStore is the one test for whether a declared store is provided by
// the environment as a golden. openDatastores and goldenDatastoreNames both
// ask it, so the names predicted before the database exists cannot drift from
// the stores actually opened.
func isGoldenStore(ds schema.Datastore) bool {
	return ds.Stance == schema.StanceGolden
}

// goldenDatastoreNames returns, in declaration order, the names of the stores
// the environment will provide as goldens. The overlapped build uses them as
// its providedStores before the database exists, because a store the
// environment provides is never also built as a service. The real names only
// exist once datastores has opened every store, so prepare compares the two
// and discards the speculative build when they differ. Opening can drop a
// declaration only when it is asked to find an existing server, which the
// bring up never does, so the two agree in practice and the comparison is
// the guard for the day they do not.
func goldenDatastoreNames(m *schema.Manifest) []string {
	var names []string
	for _, ds := range datastoreDeclarations(m) {
		if isGoldenStore(ds) {
			names = append(names, ds.Name)
		}
	}
	return names
}

// openDatastores opens a provider per declared store, once per session.
//
// Lazily, and only from the two commands that need one. Opening a ClickHouse
// or a MySQL datastore starts the machine's server if it is not already running, and
// doing that on every `af status` would make a read only command wait a minute
// on a container it never asks anything.
func (o *Orchestrator) openDatastores(ctx context.Context, s *session, mustExist bool) error {
	if s.stores != nil {
		return nil
	}
	decls := datastoreDeclarations(o.opts.Manifest)
	if len(decls) == 0 {
		s.stores = []*datastoreHandle{}
		return nil
	}
	stores := make([]*datastoreHandle, 0, len(decls))
	for _, ds := range decls {
		if !isGoldenStore(ds) {
			// A provider is what makes a GOLDEN: it refreshes one, masks it,
			// verifies it, branches it and destroys the branch again. A store
			// declared empty, derived or topics_only has none of those things
			// done to it, and every user of s.stores below is one of them.
			//
			// Skipped here rather than at each of those five call sites,
			// because opening is what refuses. newDatastoreProvider knows how
			// to provide clickhouse and mysql and nothing else, so a Kafka declared
			// topics_only used to fail `af up` outright with a message about
			// there being no provider for kafka, which is true and is beside
			// the point: nothing was ever going to branch it. Its container is
			// the service of its own name, which validation now requires.
			continue
		}
		h, err := o.newDatastoreProvider(ctx, ds, mustExist)
		if err != nil {
			for _, opened := range stores {
				_ = opened.prov.Close()
			}
			return err
		}
		if h == nil {
			continue
		}
		stores = append(stores, h)
	}
	s.stores = stores
	return nil
}

// newDatastoreProvider builds the provider for one declared store, or nil when
// there is nothing to open.
//
// A registered provider is consulted after the built in one and never before
// it, which is the rule newDatabaseProvider follows and for the same reason: a
// registration adds a provider and can never take one over.
func (o *Orchestrator) newDatastoreProvider(
	ctx context.Context, ds schema.Datastore, mustExist bool,
) (*datastoreHandle, error) {
	if p, ok := o.extensions().DatastoreProviderNamed(ds.Provider); ok && ds.Provider != "" {
		built, err := p.Open(ctx, extension.DatastoreConfig{
			Root: o.opts.Root, Name: ds.Name, Datastore: ds,
			StateDir: o.opts.Root + "/" + StateDir,
			Now:      o.opts.Clock.Now, Lookup: o.lookupForProvider,
		})
		if err != nil {
			return nil, err
		}
		if built == nil {
			// The same explicit nil check newDatabaseProvider makes: a nil
			// pointer in a non-nil interface passes every guard and crashes
			// in Close.
			return nil, aferrors.Coded(aferrors.AFEXT002,
				"socket", extension.SocketDatastoreProvider, "name", ds.Provider)
		}
		return &datastoreHandle{decl: ds, prov: built}, nil
	}

	switch ds.Engine {
	case "clickhouse":
		server, err := clickhouse.EnsureLocalServer(ctx, clickhouse.LocalServerOptions{
			Getenv:        o.opts.Getenv,
			Progress:      o.progress,
			OnlyIfPresent: mustExist,
		})
		if err != nil {
			if mustExist && errorsIsNoLocalServer(err) {
				// Nothing to tear down. The store lived on a container that
				// is not there, and everything it held went with it.
				return nil, nil
			}
			return nil, err
		}
		o.hideAddress(server.URL)
		p, err := clickhouse.New(clickhouse.Options{
			ServerURL: server.URL, Name: ds.Name,
			// The admin of an older server cannot always make users, and
			// everybody knows its password anyway.
			OwnUsers: !server.Public,
			Clock:    o.opts.Clock, Progress: o.progress, Owner: o.Owner(),
		})
		if err != nil {
			return nil, err
		}
		return &datastoreHandle{decl: ds, prov: p, server: &server,
			serverRef: server.ContainerRef, warning: server.Warning}, nil
	case "mysql":
		server, err := mysql.EnsureLocalServer(ctx, mysql.LocalServerOptions{
			Getenv:        o.opts.Getenv,
			Progress:      o.progress,
			OnlyIfPresent: mustExist,
		})
		if err != nil {
			if mustExist && errorsIsNoLocalServer(err) {
				return nil, nil
			}
			return nil, err
		}
		o.hideAddress(server.URL)
		p, err := mysql.New(mysql.Options{
			ServerURL: server.URL, Name: ds.Name,
			// The admin of an older server cannot always make users, and
			// everybody knows its password anyway.
			OwnUsers: !server.Public,
			Clock:    o.opts.Clock, Progress: o.progress, Owner: o.Owner(),
		})
		if err != nil {
			return nil, err
		}
		return &datastoreHandle{decl: ds, prov: p, server: &server,
			serverRef: server.ContainerRef, warning: server.Warning}, nil
	default:
		// Named and not built here, and saying so beats every alternative. A
		// silent skip would leave the store empty in an environment whose
		// manifest says it holds a masked copy, which is the exact failure
		// the datastores list was added to stop.
		return nil, aferrors.Coded(aferrors.AFMAN002,
			"path", o.opts.Root+"/antifailure.yaml",
			"detail", fmt.Sprintf(
				"the datastore %q declares the engine %q and this build has no provider for "+
					"it. The engines it can provide are: %s. Remove the datastore, or "+
					"register a provider for %q and name it in the datastore's provider key",
				ds.Name, ds.Engine,
				strings.Join(provider.BuiltInDatastoreEngines(), ", "), ds.Engine))
	}
}

// hideAddress keeps an address, and the password in it alone, out of everything that is printed.
func (o *Orchestrator) hideAddress(address secrets.Value) {
	o.opts.Redactor.Register(address.Reveal())
	if u, err := url.Parse(address.Reveal()); err == nil {
		if password, ok := u.User.Password(); ok {
			o.opts.Redactor.Register(password)
		}
	}
}

func errorsIsNoLocalServer(err error) bool {
	return strings.Contains(err.Error(), clickhouse.ErrNoLocalServer.Error()) ||
		strings.Contains(err.Error(), mysql.ErrNoLocalServer.Error())
}

// datastores brings every declared store to the state its stance asks for, and
// returns the variables the services read them through.
//
// The names it returns beside them are the stores the ENVIRONMENT provides. A
// manifest that declares both a datastore called events and a service called
// events is declaring one thing twice: the service is how the store used to be
// started and the datastore is what it holds. Starting both would put two
// ClickHouses on one network under one name, and Docker would answer half the
// application's queries with the empty one.
func (o *Orchestrator) datastores(
	ctx context.Context, s *session,
) (vars map[string]secrets.Value, provided []string, err error) {
	if err := o.openDatastores(ctx, s, false); err != nil {
		return nil, nil, err
	}
	if len(s.stores) == 0 {
		return nil, nil, nil
	}
	vars = map[string]secrets.Value{}

	for _, h := range s.stores {
		// Every handle here is a golden. openDatastores opens a provider for
		// that stance alone, because a provider is what refreshes, masks,
		// verifies, branches and destroys one, and the other three stances
		// have none of those done to them. They are jobs instead, built by
		// stanceJobs and run by the runtime once every service is up.
		url, err := o.datastoreGolden(ctx, s, h)
		if err != nil {
			return nil, nil, err
		}
		vars[DatastoreURLVar(h.decl.Name)] = url
		provided = append(provided, h.decl.Name)
	}
	return vars, provided, nil
}

// datastoreVersion chooses the golden for one store. No version and no error means that
// there is none yet and one may be made here.
func (o *Orchestrator) datastoreVersion(ctx context.Context, h *datastoreHandle) (version, want string, goldens []provider.GoldenVersion, refused int, err error) {
	prov, err := o.provenanceOf()
	if err != nil {
		return "", "", nil, 0, err
	}
	// The project's identity AND the store's name. A golden pool is shared,
	// and the lesson pickGolden's comment records cost two environments their
	// data: selecting the newest verified version and nothing else branches
	// somebody else's production. A digest that did not name the store would
	// make one store's golden selectable for another's, which is the same
	// mistake one level down.
	want = prov.digest() + ":" + h.decl.Name

	goldens, err = h.prov.ListGoldens(ctx)
	if err != nil {
		return "", "", nil, 0, err
	}
	version, refused = pickGolden(goldens, want)
	if version == "" && h.decl.SourceURLEnv != "" {
		// A configured source and nothing to branch is a refusal rather than
		// an empty store, which is the rule the primary database already has
		// and the reason it has it: a refresh reads production, it is slow,
		// and the person running `af up` did not ask for one. Reading
		// production silently on an ordinary up is the surprise; being told to
		// run `af golden refresh`, which now refreshes this store too, is not.
		//
		// The more specific refusal wins. A variable that names production and
		// holds nothing is one unset variable, and answering that with a count
		// of other people's goldens sends somebody to the wrong command.
		if _, srcErr := o.datastoreSource(ctx, h.decl); srcErr != nil {
			if old := o.goldenFromOldDefaults(goldens, h.decl.Name, h.decl.SourceURLEnv); old != nil {
				return "", "", nil, 0, old
			}
			return "", "", nil, 0, srcErr
		}
		if old := o.goldenFromOldDefaults(goldens, h.decl.Name, ""); old != nil {
			return "", "", nil, 0, old
		}
		return "", "", nil, 0, aferrors.Coded(aferrors.AFDB012, "count", fmt.Sprint(refused))
	}
	return version, want, goldens, refused, nil
}

// datastoreGolden chooses or makes a golden for one store, branches it, and
// returns the branch's address on this machine.
func (o *Orchestrator) datastoreGolden(
	ctx context.Context, s *session, h *datastoreHandle,
) (secrets.Value, error) {
	version, want, goldens, refused, err := o.datastoreVersion(ctx, h)
	if err != nil {
		return secrets.Value{}, err
	}
	if version == "" {
		o.progress(fmt.Sprintf("no database copy for the datastore %s yet, creating one", h.decl.Name))
		made, refreshErr := o.refreshDatastore(ctx, s, h, want)
		if refreshErr != nil {
			return secrets.Value{}, refreshErr
		}
		version = made.Version
	} else {
		o.progress(fmt.Sprintf("the datastore %s uses database copy %s. %d other versions were "+
			"made for something else", h.decl.Name, version, refused))
	}

	gone := false
	if o.wantsFresh(s) {
		if gone, err = o.removeStoreForFresh(ctx, s, h); err != nil {
			return secrets.Value{}, err
		}
	}
	earlier, err := inOwnLog(ctx, s, o.envID, h.recordedBy(o.envID))
	if err != nil {
		return secrets.Value{}, err
	}
	rec, err := s.journal.Intent(ctx, o.envID, h.prov.Name(),
		journal.KindDatastoreBranch, o.envID+"/"+h.decl.Name, nil)
	if err != nil {
		return secrets.Value{}, err
	}
	asked := o.opts.Clock.Now()
	branch, err := h.prov.Branch(ctx, version, o.envID)
	if err != nil {
		return secrets.Value{}, oldOneIsGone(gone, err)
	}
	_, registered := o.extensions().DatastoreProviderNamed(h.decl.Provider)
	found := wasFound(branch, registered, asked)
	if found && o.wantsFresh(s) {
		if !earlier {
			_ = s.journal.Compensated(ctx, rec.ID)
		}
		return secrets.Value{}, oldOneIsGone(gone, notReplaced(madeMeanwhile, waitForIt))
	}
	// The database is there by now, also when the run was cancelled meanwhile.
	noteCtx := context.WithoutCancel(ctx)
	if err := s.journal.Commit(noteCtx, rec.ID, branch.ProviderRef); err != nil {
		return secrets.Value{}, err
	}
	if branch.New {
		if err := s.journal.NoteMade(noteCtx, rec.ID, branch.ProviderRef, branch.CreatedAt, o.Owner().Hash); err != nil {
			return secrets.Value{}, err
		}
	}
	url, err := h.prov.ConnString(ctx, branch)
	if err != nil {
		return secrets.Value{}, err
	}
	o.hideAddress(url)
	for _, g := range goldens {
		if g.ID == branch.From && o.goldenFromOldDefaults([]provider.GoldenVersion{g}, h.decl.Name, "") != nil {
			o.progress(fmt.Sprintf(oldCopyInUse, "The datastore "+h.decl.Name, "Run 'af down', then 'af up'."))
		}
	}
	o.event(s, events.Progress,
		fmt.Sprintf("the datastore %s is made from database copy %s", h.decl.Name, branch.From))
	return url, nil
}

// refreshDatastore makes a golden of one store.
//
// The masking and the verification are the engine's, not the provider's, the
// same inversion of control the database has: the provider produces a
// candidate and calls back, so the rules have one implementation and a
// provider cannot choose to skip them. What differs per engine is only the
// dialect, and the engine refuses a store it has no dialect for rather than
// publishing an unmasked golden of it.
func (o *Orchestrator) refreshDatastore(
	ctx context.Context, s *session, h *datastoreHandle, want string,
) (DatastoreGolden, error) {
	if _, err := masking.DialectFor(h.decl.Engine); err != nil {
		return DatastoreGolden{}, aferrors.Coded(aferrors.AFMSK010, "detail", fmt.Sprintf(
			"the datastore %s declares stance golden and this build has no masking dialect "+
				"for %s, so a copy of it could be neither masked nor verified. Declare "+
				"stance: empty with a because, or use an engine this build can mask: %s",
			h.decl.Name, h.decl.Engine, strings.Join(masking.DialectNames(), ", ")))
	}
	key, err := o.MaskingKey(ctx, s)
	if err != nil {
		return DatastoreGolden{}, err
	}
	rules, hash, err := o.rules()
	if err != nil {
		return DatastoreGolden{}, err
	}
	source, err := o.datastoreSource(ctx, h.decl)
	if err != nil {
		return DatastoreGolden{}, err
	}
	if source.IsZero() {
		// The sentence the primary database prints for the same case, about
		// the store this wave exists for. An empty analytics store is a
		// legitimate starting point and an unannounced one is how somebody
		// ends up trusting a blank ClickHouse.
		o.progress(fmt.Sprintf(
			"the datastore %s has no source, so its database copy holds no rows. Set "+
				"source_url_env on it and add that secret to the repository.", h.decl.Name))
	}

	var masked maskedStore
	var report verify.Report
	gv, err := h.prov.RefreshGolden(ctx, provider.GoldenSpec{
		SourceURL: source, RulesHash: hash, Provenance: want,
		Mask: func(ctx context.Context, candidate secrets.Value) error {
			// maskErr rather than the err this function already has. Both the
			// closure and the statement it is an argument to would write that
			// one, and a reader cannot tell which assignment wins by looking.
			var maskErr error
			masked, maskErr = o.maskStore(ctx, h.decl, candidate, source, key, rules, hash)
			for _, r := range masked.ReplacedKeys {
				o.progress("the datastore " + h.decl.Name + ": " + r.String())
			}
			return maskErr
		},
		Verify: func(ctx context.Context, candidate secrets.Value) (string, error) {
			var scanErr error
			report, scanErr = o.scanStore(ctx, h.decl, candidate, masked)
			if scanErr != nil {
				return "", aferrors.Wrap(scanErr, aferrors.AFMSK002,
					"detector", "scan", "table", "any", "column", "any")
			}
			o.tellKept("the datastore "+h.decl.Name+": ", report)
			if !report.Clean() {
				// The refusal the whole product rests on, arriving for the
				// second store. A golden that fails here is never published,
				// so it can never be branched, so no environment can hold it.
				if len(report.Findings) > 0 {
					f := report.Findings[0]
					return "", aferrors.Coded(aferrors.AFMSK002,
						"detector", f.Detector, "table", f.Schema+"."+f.Table,
						"column", f.Column)
				}
				table, column, detail := describeSkip(report.Skipped[0])
				return "", aferrors.Coded(aferrors.AFMSK011,
					"table", table, "column", column, "detail", detail)
			}
			report.ReplacedKeys = masked.ReplacedKeys
			return signDatastoreReport(report, hash, want)
		},
	})
	if err != nil {
		return DatastoreGolden{}, err
	}
	o.progress(storeScanSummary(h.decl.Name, gv.ID, masked, report))
	return DatastoreGolden{
		Name: h.decl.Name, Version: gv.ID, Rows: masked.Rows,
		Tables: masked.Tables, Columns: report.Columns, Empty: source.IsZero(),
	}, nil
}

func storeScanSummary(name, version string, masked maskedStore, report verify.Report) string {
	scan := report.NothingToScan()
	if scan == "" {
		scan = fmt.Sprintf("It passed the scan of %d columns.", report.Columns)
	}
	return fmt.Sprintf("The datastore %s copy %s holds %d rows across %d tables. %s",
		name, version, masked.Rows, masked.Tables, scan)
}

// maskedStore is what masking one store's candidate did, in the terms the
// refresh reports and the scan needs, whichever engine did it.
type maskedStore struct {
	Rows            int64
	Tables          int
	CopiedUnchanged []string
	ReplacedKeys    []verify.ReplacedKeys
	Masked          *verify.Masked
}

// maskStore masks a golden candidate with the engine's own executor.
//
// The rules, the key and the hash are the same for every engine. What differs
// is the loop that reads and rewrites rows, which belongs with each engine's
// provider for the reason masking.Dialect gives.
func (o *Orchestrator) maskStore(
	ctx context.Context, ds schema.Datastore, candidate, source secrets.Value,
	key *masking.Key, rules *masking.RuleSet, hash string,
) (maskedStore, error) {
	progress := func(line string) { o.progress(line) }
	switch ds.Engine {
	case "clickhouse":
		res, err := clickhouse.Mask(ctx, candidate, clickhouse.MaskOptions{
			Key: key, Rules: rules, RulesHash: hash, Progress: progress,
		})
		return maskedStore{Rows: res.Rows, Tables: res.Tables, CopiedUnchanged: res.CopiedUnchanged, ReplacedKeys: res.ReplacedKeys, Masked: res.Masked}, err
	case "mysql":
		// The schema masking derives every key from is the source database's
		// name, so the same address masks the same way on every refresh. A
		// store with no source has nothing in it to mask, and its own name is
		// as stable as anything.
		schemaName := mysql.DatabaseOf(source)
		if schemaName == "" {
			schemaName = ds.Name
		}
		res, err := mysql.Mask(ctx, candidate, mysql.MaskOptions{
			Key: key, Rules: rules, RulesHash: hash, Schema: schemaName, Progress: progress,
		})
		return maskedStore{Rows: res.Rows, Tables: res.Tables, CopiedUnchanged: res.CopiedUnchanged, ReplacedKeys: res.ReplacedKeys, Masked: res.Masked}, err
	default:
		return maskedStore{}, fmt.Errorf(
			"the datastore %s declares the engine %s and this build has no masking executor for it",
			ds.Name, ds.Engine)
	}
}

// scanStore reads a masked candidate back with the shared detectors.
func (o *Orchestrator) scanStore(
	ctx context.Context, ds schema.Datastore, candidate secrets.Value, masked maskedStore,
) (verify.Report, error) {
	progress := func(line string) { o.progress("verification: " + line) }
	switch ds.Engine {
	case "clickhouse":
		return clickhouse.Scan(ctx, candidate, clickhouse.ScanOptions{
			Unruled: masked.CopiedUnchanged, Masked: masked.Masked, Now: o.opts.Clock.Now, Progress: progress,
		})
	case "mysql":
		return mysql.Scan(ctx, candidate, mysql.ScanOptions{
			Unruled: masked.CopiedUnchanged, Masked: masked.Masked, Now: o.opts.Clock.Now, Progress: progress,
		})
	default:
		return verify.Report{}, fmt.Errorf(
			"the datastore %s declares the engine %s and this build has no scanner for it",
			ds.Name, ds.Engine)
	}
}

// DatastoreGolden is what one store's refresh did.
type DatastoreGolden struct {
	// Name is the store's name in the manifest.
	Name string
	// Version is the golden that was published.
	Version string
	// Rows and Tables are what the masking rewrote.
	Rows   int64
	Tables int
	// Columns is what the verification scan read back.
	Columns int
	// Empty reports that the store declares no source, so the golden holds no
	// rows. It is carried rather than inferred from Rows, because a source
	// that exists and holds nothing is a different fact from no source at all
	// and only one of them is somebody's mistake.
	Empty bool
}

// refreshDatastores refreshes a golden for every declared store.
//
// Called from the same place the database's refresh happens, so that
// `af golden refresh` refreshes the whole twin rather than the part of it that
// existed first. A project whose events are the point would otherwise have one
// command that refreshes the metadata and no command at all for the events.
func (o *Orchestrator) refreshDatastores(
	ctx context.Context, s *session, result *GoldenResult,
) error {
	if err := o.openDatastores(ctx, s, false); err != nil {
		return err
	}
	prov, err := o.provenanceOf()
	if err != nil {
		return err
	}
	for _, h := range s.stores {
		if h.decl.Stance != schema.StanceGolden {
			continue
		}
		made, err := o.refreshDatastore(ctx, s, h, prov.digest()+":"+h.decl.Name)
		if err != nil {
			return err
		}
		result.Datastores = append(result.Datastores, made)
	}
	return nil
}

// signDatastoreReport produces the attestation a golden is published on.
//
// The same two calls verifyDatabase makes and in the same order, because the
// attestation is what ListGoldens reads Verified back out of, and a golden
// carrying an empty one is a golden nothing may branch.
func signDatastoreReport(report verify.Report, hash, provenance string) (string, error) {
	_, priv, err := verify.GenerateKey()
	if err != nil {
		return "", err
	}
	att, err := verify.Sign(report, "", hash, provenance, priv)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(att)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// datastoreSource resolves the variable naming a store's production address.
func (o *Orchestrator) datastoreSource(
	ctx context.Context, ds schema.Datastore,
) (secrets.Value, error) {
	if ds.SourceURLEnv == "" {
		return secrets.Value{}, nil
	}
	value, _, found, err := o.secretChain().Lookup(ctx, ds.SourceURLEnv)
	if err != nil {
		return secrets.Value{}, err
	}
	if !found || value.IsZero() {
		// A manifest that NAMES production and a shell that does not hold it
		// is a refusal rather than an empty golden. This is AF-DB-016
		// arriving for the second store, and the failure it prevents is the
		// same one: a pull request from a fork gets no secrets, so the
		// variable is empty in exactly the runs nobody watches, and the
		// environment comes up looking correct with none of production's
		// shape in it.
		return secrets.Value{}, aferrors.Coded(aferrors.AFDB016, "variable", ds.SourceURLEnv)
	}
	o.opts.Redactor.Register(value.Reveal())
	return value, nil
}

// UnseenStores says which datastores could not be asked for their goldens. What the
// others hold comes back beside it.
type UnseenStores struct{ Names, Reasons []string }

func (e *UnseenStores) Error() string {
	return "these datastores could not be looked at: " + strings.Join(e.Reasons, "; ")
}

// GoldensToSweep lists the goldens af golden gc decides about: the database's, and
// after them this project's in each datastore, whose versions are named store.version
// here and in DestroyGolden. A datastore that does not answer is named in an
// UnseenStores, beside the list of the rest.
func (o *Orchestrator) GoldensToSweep(ctx context.Context) ([]provider.GoldenVersion, error) {
	all, err := o.Goldens(ctx)
	if err != nil {
		return nil, err
	}
	mine, err := o.GoldenIdentity()
	if err != nil {
		return nil, err
	}
	unseen := &UnseenStores{}
	for _, ds := range datastoreDeclarations(o.opts.Manifest) {
		if !isGoldenStore(ds) {
			continue
		}
		var goldens []provider.GoldenVersion
		if err := o.withDatastore(ctx, ds, func(p provider.Datastore) (err error) {
			goldens, err = p.ListGoldens(ctx)
			return err
		}); err != nil {
			unseen.Names = append(unseen.Names, ds.Name)
			unseen.Reasons = append(unseen.Reasons, ds.Name+": "+o.hidden(ctx, err).Error())
			continue
		}
		for i := range goldens {
			identity, ours := strings.CutSuffix(goldens[i].Provenance, storeSuffix(ds.Name))
			if ours {
				goldens[i].Provenance = identity
			}
		}
		o.MarkOldGoldens(goldens)
		for _, g := range goldens {
			if g.Provenance == mine || g.FromOlderAF {
				g.ID = ds.Name + "." + g.ID
				all = append(all, g)
			}
		}
	}
	if len(unseen.Names) > 0 {
		return all, unseen
	}
	return all, nil
}

// withDatastore opens one datastore for do, so that another one that does not answer is
// not in the way. A server that is not there holds nothing, and do is not called.
func (o *Orchestrator) withDatastore(ctx context.Context, ds schema.Datastore, do func(provider.Datastore) error) error {
	h, err := o.newDatastoreProvider(ctx, ds, true)
	if err != nil || h == nil {
		return err
	}
	defer func() { _ = h.prov.Close() }()
	return do(h.prov)
}

// datastoreTeardown removes every declared store's branch for an environment.
//
// It runs after the runtime sweep and beside the database's, for the same
// reason the database's does: a service still running against a store that has
// been taken away produces a page of errors that has nothing to do with why
// the environment went away.
func (o *Orchestrator) datastoreTeardown(ctx context.Context, s *session, envID string, td *Teardown, finish string) {
	// mustExist, so that a teardown does not START a ClickHouse in order to
	// drop databases that went away with the container.
	if err := o.openDatastores(ctx, s, true); err != nil {
		td.Pending = append(td.Pending, provider.PendingResource{
			Kind: "datastore", ID: envID, Reason: err.Error(),
		})
		return
	}
	for _, h := range s.stores {
		pend := func(why error) {
			td.Pending = append(td.Pending, provider.PendingResource{
				Kind: "datastore/" + h.decl.Name, ID: envID, Reason: reasonOf(why), Unproven: unproven(why),
			})
		}
		mine, err := inOwnLog(ctx, s, envID, h.recordedBy(envID))
		if err != nil {
			pend(err)
			continue
		}
		// Bound each store's calls so a local Docker-backed store cannot hold the
		// rest of teardown forever.
		destroyCtx, cancel := context.WithTimeout(ctx, storeDestroyWait)
		there, why := o.storeHere(destroyCtx, s, h, envID, mine, finish)
		h.kept = why != nil
		if why == nil && there {
			why = h.prov.Destroy(destroyCtx, o.datastoreBranchFor(ctx, s, h, envID))
		}
		cancel()
		if why != nil {
			pend(why)
			continue
		}
		if there {
			td.Removed++
			o.progress("removed the " + h.decl.Name + " datastore branch")
		}
	}
}

// branchOwner is a datastore that keeps the owner in the branch's own record.
type branchOwner interface {
	CheckBranch(ctx context.Context, envID string) (there bool, err error)
}

// foreignBranch refuses a start while a built in store holds a branch of this
// environment that another checkout made, or that nobody can name the owner of.
//
// The branch has its rows, and a start would use them as its own. It is asked
// before anything is made, because a start that stopped halfway would leave a
// database and a network that keep the branch's own checkout out. A store that
// does not answer is no refusal here: the start opens it again and says why, and
// Branch asks for the owner once more.
func (o *Orchestrator) foreignBranch(ctx context.Context) error {
	for _, ds := range datastoreDeclarations(o.opts.Manifest) {
		if _, registered := o.extensions().DatastoreProviderNamed(ds.Provider); registered || !isGoldenStore(ds) {
			continue
		}
		h, err := o.newDatastoreProvider(ctx, ds, true)
		if err != nil || h == nil {
			continue
		}
		if checker, ok := h.prov.(branchOwner); ok {
			_, err = checker.CheckBranch(ctx, o.envID)
		}
		_ = h.prov.Close()
		if refusal := asRefusal(err); refusal != nil {
			return refusal
		}
	}
	return nil
}

// storeHere reports whether a teardown has a branch to remove in this store,
// and why it leaves one alone.
//
// The branch itself says whose it is, so a later CI job in a new clone can remove
// what an earlier one made. A registered provider's branch does not say that, and
// there only this checkout's own log does.
func (o *Orchestrator) storeHere(
	ctx context.Context, s *session, h *datastoreHandle, envID string, mine bool, finish string,
) (bool, error) {
	checker, knows := h.prov.(branchOwner)
	there := mine
	if knows {
		found, err := checker.CheckBranch(ctx, envID)
		if err != nil {
			return true, err
		}
		there = there || found
	}
	if there && s.unsure != nil && h.server != nil {
		return true, errors.New(unsureReason(s.unsure, finish))
	}
	if knows || s.refused != nil {
		return there, nil
	}
	held, err := h.prov.Inventory(ctx)
	if err != nil {
		return false, err
	}
	if held, err = o.notOfAnother(ctx, s, h, envID, held); err != nil {
		return true, err
	}
	for _, r := range held {
		if r.EnvID != envID {
			continue
		}
		made, err := inOwnLog(ctx, s, envID, func(rec journal.Record) bool { return h.recordedBy(envID)(rec) && o.begun(rec, r) })
		if err != nil {
			return true, err
		}
		if !made {
			return true, notProvenError("the cleanup log does not say that this checkout made " + nameOf(r) +
				", so it was left alone. If it is yours, remove it there")
		}
	}
	return mine, nil
}

// notOfAnother leaves out what this checkout made for another store at the same
// provider, which can list the branches of all of them.
func (o *Orchestrator) notOfAnother(
	ctx context.Context, s *session, h *datastoreHandle, envID string, held []provider.Resource,
) ([]provider.Resource, error) {
	records, err := s.journal.Pending(ctx, envID)
	return slices.DeleteFunc(slices.Clone(held), func(r provider.Resource) bool {
		return slices.ContainsFunc(records, func(rec journal.Record) bool {
			return rec.Kind == journal.KindDatastoreBranch && rec.Provider == h.prov.Name() &&
				!h.recordedBy(envID)(rec) && rec.Made(r.ID, r.CreatedAt, o.Owner().Hash)
		})
	}), err
}

// recordedBy matches the log's record of a store's branch.
func (h *datastoreHandle) recordedBy(envID string) func(journal.Record) bool {
	return func(rec journal.Record) bool {
		return rec.Kind == journal.KindDatastoreBranch && rec.Provider == h.prov.Name() &&
			rec.IdemKey == envID+"/"+h.decl.Name
	}
}

// inOwnLog reports whether this checkout's own log has a live record that
// matches. A log that was refused is not in the session, so it names nothing.
func inOwnLog(ctx context.Context, s *session, envID string, match func(journal.Record) bool) (bool, error) {
	records, err := s.journal.Pending(ctx, envID)
	return slices.ContainsFunc(records, match), err
}

// datastoreDeleters registers the compensating delete for a store's branch.
//
// Destroying a branch twice must succeed, which the datastore conformance
// suite checks, so this is safe to run after the ordinary teardown has already
// destroyed it. Several stores can share a provider, and with it the deleter, so
// that one looks for the store the record is about. A store that was kept has
// its reason, and the replay must not go around it.
func (o *Orchestrator) datastoreDeleters(reg *journal.Registry, s *session) *journal.Registry {
	for _, h := range s.stores {
		reg.Register(h.prov.Name(), journal.KindDatastoreBranch,
			journal.DeleterFunc(func(ctx context.Context, rec journal.Record) error {
				h := s.storeOf(rec)
				if h == nil {
					return journal.ErrNoDeleter
				}
				return h.prov.Destroy(ctx, provider.Branch{
					EnvID: rec.Env, ProviderRef: rec.ExternalID,
				})
			}))
	}
	return reg
}

// storeOf is the store that a record's branch may be deleted through. A branch
// of a store that is no longer in the manifest goes through another one of its
// provider, when that provider can say whose the branches are.
func (s *session) storeOf(rec journal.Record) *datastoreHandle {
	var other *datastoreHandle
	for _, h := range s.stores {
		if h.prov.Name() != rec.Provider {
			continue
		}
		if h.recordedBy(rec.Env)(rec) {
			if h.kept {
				return nil
			}
			return h
		}
		if _, knows := h.prov.(branchOwner); knows && !h.kept {
			other = h
		}
	}
	return other
}

// attachDatastores puts every local store on the environment's network and
// rewrites its address to the name a service resolves it by.
//
// The same move the database gets, arriving for the second store. A datastore
// that is not a container on this machine is left alone: its address already
// works from wherever the services run, which is what the provider's own
// interface says and this is where that becomes true rather than a comment.
func (o *Orchestrator) attachDatastores(
	ctx context.Context, s *session, vars map[string]secrets.Value,
	recordIntent func(kind, id string) error,
) (map[string]secrets.Value, error) {
	onThisMachine := 0
	for _, h := range s.stores {
		if h.server != nil {
			onThisMachine++
		}
	}
	if onThisMachine == 0 {
		return vars, nil
	}
	if !s.runtime.Capabilities().AttachesLocalDatabase {
		// A store that is a container on this machine and a runtime that is
		// not on this machine. Every service would come up holding an address
		// inside a daemon its cluster cannot route to, and the failure would
		// arrive later as an application that cannot reach its analytics
		// store, which sends people looking at their own code.
		return nil, aferrors.Coded(aferrors.AFRUN044, "detail", fmt.Sprintf(
			"the datastores are containers on this machine and the %s runtime cannot reach "+
				"them. Bring them up on a store the environment can already reach",
			s.runtime.Name()))
	}
	networked, ok := s.runtime.(interface {
		EnsureNetworks(context.Context, string, func(string, string) error) (string, error)
		AttachStore(context.Context, local.Attachable, string, string, string, secrets.Value) (secrets.Value, error)
	})
	if !ok {
		return nil, aferrors.Coded(aferrors.AFRUN044, "detail", fmt.Sprintf(
			"the %s runtime declares that it attaches local stores and does not implement it",
			s.runtime.Name()))
	}
	// Idempotent, and called again here rather than threaded down from the
	// database's attach, because a project may branch its database at a cloud
	// provider and still hold its events on this machine. The network is the
	// environment's either way.
	networkID, err := networked.EnsureNetworks(ctx, o.envID, recordIntent)
	if err != nil {
		return nil, err
	}

	out := make(map[string]secrets.Value, len(vars))
	for name, value := range vars {
		out[name] = value
	}
	for _, h := range s.stores {
		if h.server == nil {
			continue
		}
		name := DatastoreURLVar(h.decl.Name)
		host, ok := out[name]
		if !ok {
			continue
		}
		inside, err := networked.AttachStore(
			ctx, h.server, h.serverRef, networkID, h.decl.Name, host)
		if err != nil {
			return nil, err
		}
		o.opts.Redactor.Register(inside.Reveal())
		out[name] = inside
	}
	return out, nil
}

// datastoreBranchFor is the branch a store made for an environment, with the
// provider's own reference from the journal, for the same reason branchFor reads
// one for the database: a hosted provider cannot find a branch by the
// environment id alone, and Destroy given none answered success.
func (o *Orchestrator) datastoreBranchFor(ctx context.Context, s *session, h *datastoreHandle, envID string) provider.Branch {
	b := provider.Branch{EnvID: envID}
	j := s.journal
	if j == nil && s.db != nil {
		j = journal.New(s.db, o.opts.Clock, nil)
	}
	if j == nil {
		return b
	}
	records, err := j.All(ctx, envID)
	if err != nil {
		return b
	}
	for _, rec := range records {
		if rec.Kind == journal.KindDatastoreBranch && rec.Provider == h.prov.Name() &&
			rec.IdemKey == envID+"/"+h.decl.Name && rec.State == journal.StateCommitted && rec.ExternalID != "" {
			b.ProviderRef = rec.ExternalID
		}
	}
	return b
}
