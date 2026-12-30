package env

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// A provider says which database is the copy, and it can be wrong. So everything that
// removes, empties, resets or changes a database asks first whether that may be production
// itself. mustStay is the one question, and it has three parts: what the provider says of
// that very database now, what an earlier look found, and a comparison of the two addresses
// whenever that of production is known.
//
// What it cannot tell: on a machine without the login of production there is nothing to
// compare, and a provider can fail to give the address of its database. When no earlier
// look found anything either, a database that this checkout has recorded as made by it is
// removed as any other. Otherwise nobody without that login could clean up, and copies
// that cost money would stay.

// sourceKey is a key of its own, so that a run which only knows that the sessions are gone
// can never overwrite what another one found out about the address.
func sourceKey(envID string) string { return "may_be_production:" + envID }

// unsureNote is the value under sourceKey for an address that could not be compared.
// Anything else there says that the address was that of production.
const unsureNote = "unsure"

// heldNoteOf reads what is remembered of a database. What cannot be read may have said
// that it is production.
func (o *Orchestrator) heldNoteOf(ctx context.Context, s *session, envID string) (heldNote, bool) {
	var note heldNote
	if s.db == nil || envID == "" {
		return note, false
	}
	// A run that was cancelled can still read, and must not take that for an unreadable note.
	ctx = context.WithoutCancel(ctx)
	raw, err := s.db.Meta(ctx, heldKey(envID))
	source, serr := s.db.Meta(ctx, sourceKey(envID))
	unreadable := err != nil || serr != nil
	if raw != "" && json.Unmarshal([]byte(raw), &note) != nil {
		note, unreadable = heldNote{}, true
	}
	note.Source = unreadable || source != ""
	note.Unsure = !unreadable && source == unsureNote
	return note, raw != "" || note.Source
}

// doubt is why a database may be production itself. It is empty when nothing says so.
type doubt struct {
	why string
	// unsure says that the two addresses could not be compared. It ends when they can. That
	// they were the same never ends as long as the database is there: the same server has
	// other names, and one of them is not another place.
	unsure bool
}

// mayBeProduction compares the address of a database with that of production, and knows
// what an earlier look found.
func (o *Orchestrator) mayBeProduction(ctx context.Context, s *session, envID, ref string, address func(provider.Branch) (secrets.Value, error)) doubt {
	note, _ := o.heldNoteOf(ctx, s, envID)
	if note.Source && !note.Unsure {
		return doubt{why: "an earlier start found that the copy has the address of the production database, so nothing in it was touched"}
	}
	if ref == "" {
		ref = note.Ref
	}
	if from := o.knownSource(ctx); !from.IsZero() && s.dbProv != nil {
		if at, err := address(provider.Branch{EnvID: envID, ProviderRef: ref}); err == nil {
			switch samePlace(from.Reveal(), at.Reveal()) {
			case placeSame:
				return doubt{why: "the copy has the same address as the database it was copied from, so nothing in it was touched"}
			case placeUnknown:
				return doubt{"the address of the copy could not be compared with that of the database it was copied from, so nothing in it was touched. " +
					"Correct the address in " + o.opts.Manifest.Database.SourceURLEnv, true}
			}
			if note.Source {
				// When this cannot be written, the next look compares again.
				_ = o.noteHeld(ctx, s, envID, &heldNote{Ref: ref})
				_ = s.db.SetMeta(context.WithoutCancel(ctx), sourceKey(envID), "")
			}
			return doubt{}
		}
	}
	if note.Source {
		return doubt{"an earlier start could not compare the address of the copy with that of the production database, so nothing in it was touched. " +
			"Set the address of production, so that the two can be compared", true}
	}
	return doubt{}
}

// whereabouts is what is known of one database, looked for by its reference.
type whereabouts struct {
	ref  string
	name string // as it is called now
	gone bool
	// other says why it is not to be taken for the copy any more: a sentence for a person.
	other string
	// unseen is why nobody can say whether it is there.
	unseen error
	// noWay is set beside it for a provider that cannot look for one database.
	noWay bool
}

// errMoved says that the settings do not lead any more to where a database was made.
type errMoved struct{ says string }

func (e errMoved) Error() string { return e.says }

// useOldSettings is how somebody who changed them on purpose gets rid of the old database.
const useOldSettings = "If you changed the settings on purpose, run 'af down' once with the old ones."

var errNoReference = errors.New("this checkout does not know any more which database it was, and none has the name of this app copy")

// lookFor asks the provider for one database by its reference. A listing does not answer
// that: a database that somebody renamed, or made the main one of its project, is not
// listed under the name of the app copy, and deleting it by its reference still works.
//
// Only a clear answer that it is not there means that it is gone.
func (o *Orchestrator) lookFor(ctx context.Context, s *session, envID, ref string, note heldNote, noted bool) (w whereabouts) {
	about := noted && (ref == "" || note.Ref == "" || note.Ref == ref) // the note is about this one
	if ref == "" && about {
		ref = note.Ref
	}
	w.ref, w.name = ref, cmp.Or(ref, envID)
	if s.dbProv == nil {
		w.unseen = errMoved{"antifailure.yaml names no database any more"}
		return w
	}
	if about && note.Provider != "" && note.Provider != s.dbProv.Name() {
		w.unseen = errMoved{"it is at " + note.Provider + ", and antifailure.yaml names " + s.dbProv.Name() + " now"}
		return w
	}
	ctx, cancel := context.WithTimeout(ctx, addressTimeout)
	defer cancel()
	if ref == "" {
		// The provider would look for it by its name, and the one that has it can be the main
		// database of the project by now. A provider that writes the owner on a database looks
		// at that itself.
		_, asks := s.dbProv.(provider.BranchFinder)
		_, owns := s.dbProv.(branchOwner)
		_, checks := s.dbProv.(ownerChecker)
		if !noted && (owns || checks || !asks) {
			return w
		}
		listed, there, err := o.listedAs(ctx, s, envID)
		if err == nil && !there && !noted {
			return w
		}
		if err == nil && !there {
			err = errNoReference
		}
		if err != nil {
			w.unseen = err
			return w
		}
		ref, w.ref, w.name = listed, listed, listed
	}
	id := ""
	if about {
		id = note.ID
	}
	state, err := branchByRef(ctx, s, envID, ref, id)
	switch {
	case errors.Is(err, provider.ErrUnsupported):
		if !about {
			return w
		}
		var there bool
		if w.name, there, w.unseen = o.hostedName(ctx, s, envID, ref); w.unseen == nil && !there {
			w.unseen, w.noWay = errors.New(s.dbProv.Name()+" does not list it any more, and cannot be asked for one database"), true
		}
		return w
	case err != nil:
		w.unseen = err
		return w
	case about && note.Account != "" && state.Account != "" && note.Account != state.Account:
		w.unseen = errMoved{"it is in " + note.Account + ", and the settings name " + state.Account + " now"}
		return w
	case !state.There && about && note.Source && !note.Unsure && note.Account == "" && state.Account != "":
		// It may be production, and may be somewhere else than where this looked.
		w.unseen = errMoved{"it is not in " + state.Account + ", and an earlier start could not find out where it is"}
		return w
	case !state.There, id != "" && state.ID != "" && id != state.ID:
		w.gone = true
		return w
	}
	w.name = cmp.Or(state.Name, w.name)
	switch {
	case state.Main:
		w.other = "It is the main database of its project now."
	case state.Renamed:
		w.other = "It has this name now, and Antifailure gave it another one."
	case about && state.Name == "":
		// This provider does not say how it is called now.
		if _, there, err := o.hostedName(ctx, s, envID, ref); err != nil {
			w.unseen = err
		} else if !there {
			w.other = "It does not have the name of this app copy any more."
		}
	}
	return w
}

func branchByRef(ctx context.Context, s *session, envID, ref, id string) (provider.BranchState, error) {
	finder, ok := s.dbProv.(provider.BranchFinder)
	if !ok {
		return provider.BranchState{}, provider.ErrUnsupported
	}
	return finder.BranchByRef(ctx, provider.Branch{EnvID: envID, ProviderRef: ref}, id)
}

// identify adds to a note what tells this database from another one, so that a later look
// does not take the next database of the same name for it, nor another account for its own.
func (o *Orchestrator) identify(ctx context.Context, s *session, envID string, note *heldNote) {
	if note.Ref == "" {
		return
	}
	was, _ := o.heldNoteOf(ctx, s, envID)
	known := was.Ref == note.Ref && was.Provider != ""
	if known {
		note.Provider, note.Account, note.ID = was.Provider, was.Account, was.ID
	}
	if s.dbProv == nil {
		return // The settings name no database any more, and what was known stays.
	}
	if known && (was.Provider != s.dbProv.Name() || was.Account != "" && was.ID != "") {
		return
	}
	note.Provider = s.dbProv.Name()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), identifyTimeout)
	defer cancel()
	state, err := branchByRef(ctx, s, envID, note.Ref, "")
	there := err == nil && state.There
	if !known {
		// The run that writes this used the database with these settings, so they say where it
		// is also when the provider does not answer.
		note.Account = state.Account
	} else if there && note.Account == "" {
		note.Account = state.Account // Later on only the database itself proves that.
	}
	if there && note.Account == state.Account {
		note.ID = state.ID
	}
}

// identifyTimeout is short, because the run stops anyway and somebody waits for that.
const identifyTimeout = 15 * time.Second

// mustStay is the one question before a database is deleted, replaced, reset or changed. It
// looks for that very database first, and compares the addresses then. It returns nil when
// nothing speaks against it. What was remembered of one that is gone is forgotten here.
func (o *Orchestrator) mustStay(ctx context.Context, s *session, envID, ref string) (*leftDatabase, error) {
	note, noted := o.heldNoteOf(ctx, s, envID)
	forget := func() error {
		note, noted = heldNote{}, false
		return o.forgetHeld(ctx, s, envID)
	}
	if noted && ref != "" && note.Ref != "" && note.Ref != ref && o.lookFor(ctx, s, envID, note.Ref, note, true).gone {
		if err := forget(); err != nil {
			return nil, err
		}
	}
	w := o.lookFor(ctx, s, envID, ref, note, noted)
	if w.gone && noted && (ref == "" || note.Ref == "" || note.Ref == ref) {
		// The next one can have the same reference, and the old one was looked for by its id.
		// Without an answer about that nothing is forgotten.
		if w = o.lookFor(ctx, s, envID, ref, heldNote{}, false); w.unseen == nil {
			if err := forget(); err != nil {
				return nil, err
			}
		}
	}
	kept := &leftDatabase{Name: w.name, ref: w.ref, noted: noted, Source: note.Source, Unsure: note.Unsure, other: w.other, unseen: w.unseen}
	if w.unseen != nil {
		return kept, nil
	}
	if d := o.mayBeProduction(ctx, s, envID, ref, o.addressOf(ctx, s)); d.why != "" {
		kept.noted, kept.Source, kept.Unsure, kept.why = true, true, d.unsure, d.why
		return kept, nil
	}
	if w.other != "" {
		return kept, nil
	}
	return nil, nil
}

// listedAs is the reference under which the provider lists the database of an environment.
func (o *Orchestrator) listedAs(ctx context.Context, s *session, envID string) (ref string, there bool, err error) {
	if insp, ok := s.dbProv.(provider.BranchInspector); ok {
		ex, there, err := insp.Existing(ctx, envID)
		return ex.Branch.ProviderRef, there, err
	}
	held, err := s.dbProv.Inventory(ctx)
	for _, r := range held {
		if r.EnvID == envID && r.Kind != "golden" && r.Kind != "candidate" {
			return r.ID, true, nil
		}
	}
	return "", false, err
}

// knownSource is the address of production, or nothing. The error is not looked at.
// Without the login of the source there is no address to compare, and that is no reason to
// stop: an environment can start from a finished golden on a machine that has no way to
// production. An address that is there and cannot be read comes back beside its error, and
// then nobody can tell.
func (o *Orchestrator) knownSource(ctx context.Context) secrets.Value {
	if o.opts.Manifest == nil {
		return secrets.Value{}
	}
	from, _ := o.sourceURL(ctx)
	return from
}

// addressTimeout bounds the question for an address. A provider that does not answer is
// one that cannot give it.
const addressTimeout = time.Minute

// errNothingThere says that no database has the name of the environment.
var errNothingThere = errors.New("there is no database to compare")

// addressOf asks the provider for the address of a database.
func (o *Orchestrator) addressOf(ctx context.Context, s *session) func(provider.Branch) (secrets.Value, error) {
	return func(b provider.Branch) (secrets.Value, error) {
		ctx, cancel := context.WithTimeout(ctx, addressTimeout)
		defer cancel()
		if b.ProviderRef == "" {
			// A run that was killed can leave a database whose reference the log does not have.
			listed, there, err := o.listedAs(ctx, s, b.EnvID)
			if err == nil && !there {
				return secrets.Value{}, errNothingThere
			}
			b.ProviderRef = listed
		}
		at, err := s.dbProv.ConnString(ctx, b, provider.ConnDirect)
		if err == nil {
			o.opts.Redactor.Register(at.Reveal())
		}
		return at, err
	}
}

// refuseToTouch remembers why a database was left alone, and is the error of the run. The
// refusal stands also when nothing can be written down.
func (o *Orchestrator) refuseToTouch(ctx context.Context, s *session, envID, why string, note heldNote) error {
	if err := o.noteHeld(ctx, s, envID, &note); err != nil {
		why += ". This could not be written down either: " + err.Error()
	}
	return aferrors.Coded(aferrors.AFDB053, "reason", o.opts.Redactor.String(why))
}

// notProduction refuses to go on with a database that must stay as it is.
func (o *Orchestrator) notProduction(ctx context.Context, s *session, b provider.Branch) error {
	kept, err := o.mustStay(ctx, s, b.EnvID, b.ProviderRef)
	switch {
	case err != nil:
		return err
	case kept == nil:
		return nil
	case !kept.noted:
		return kept
	}
	why := kept.why
	switch {
	case kept.unseen != nil:
		why = "nobody can say whether the copy of an earlier start is still there: " + kept.unseen.Error()
		if errors.As(kept.unseen, new(errMoved)) {
			why += ". " + useOldSettings
		}
	case kept.other != "":
		why = "the copy of an earlier start is still there and is called " + kept.Name + " now, so nothing in it was touched"
	}
	note, _ := o.heldNoteOf(ctx, s, b.EnvID)
	return o.refuseToTouch(ctx, s, b.EnvID, why, heldNote{Ref: cmp.Or(b.ProviderRef, note.Ref, kept.ref), Source: kept.Source, Unsure: kept.Unsure})
}

// notToReplace is notProduction for the database that an environment has, before a
// provider is asked for one: it can reset what it finds, and it makes a new one beside one
// that was renamed.
func (o *Orchestrator) notToReplace(ctx context.Context, s *session, envID string) error {
	note, noted := o.heldNoteOf(ctx, s, envID)
	if !noted {
		return nil
	}
	return o.notProduction(ctx, s, provider.Branch{EnvID: envID, ProviderRef: note.Ref})
}

// unlessProduction wraps a removal, so that it asks right before it removes.
func (o *Orchestrator) unlessProduction(s *session, envID, ref string, destroy func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		kept, err := o.mustStay(ctx, s, envID, ref)
		if err != nil {
			return err
		}
		if kept == nil {
			return destroy(ctx)
		}
		if !kept.noted {
			return kept
		}
		note, _ := o.heldNoteOf(ctx, s, envID)
		held := kept.held()
		if err := o.noteHeld(ctx, s, envID, &heldNote{Ref: cmp.Or(ref, note.Ref, kept.ref), Source: kept.Source, Unsure: kept.Unsure}); err != nil {
			held.said += " This could not be written down, so a later command may not know it: " + o.opts.Redactor.String(err.Error())
		}
		return held
	}
}

// dropAndSay is dropCopy where the outcome of a check does not depend on it. A database
// that can still hold real people's sessions is said all the same.
func (o *Orchestrator) dropAndSay(ctx context.Context, s *session, b provider.Branch) {
	var held *HeldDatabaseError
	var kept *leftDatabase
	if err := o.dropCopy(ctx, s, b); errors.As(err, &held) || errors.As(err, &kept) {
		o.progress(o.hide(err.Error()))
	}
}

// makeGolden has the provider build a masked copy, and is the only way to ask for one. The
// provider hands out the address of what it has just made, and that can be wrong too: the
// copy would then be loaded, masked and, after a failure, deleted over production.
//
// The provider asks as soon as it knows the address. Load and Mask ask once more, because
// a provider from outside may not know the question.
func (o *Orchestrator) makeGolden(ctx context.Context, s *session, spec provider.GoldenSpec) (provider.GoldenVersion, error) {
	from := o.knownSource(ctx)
	mayWrite := func(_ context.Context, at secrets.Value) error {
		return o.newCopyIsNotProduction(s.dbProv.Name(), from, at)
	}
	spec.MayWrite = mayWrite
	if load := spec.Load; load != nil {
		spec.Load = func(ctx context.Context, source, candidate secrets.Value) error {
			if err := mayWrite(ctx, candidate); err != nil {
				return err
			}
			return load(ctx, source, candidate)
		}
	}
	if mask := spec.Mask; mask != nil {
		spec.Mask = func(ctx context.Context, candidate secrets.Value) error {
			if err := mayWrite(ctx, candidate); err != nil {
				return err
			}
			return mask(ctx, candidate)
		}
	}
	return s.dbProv.RefreshGolden(ctx, spec)
}

// newCopyIsNotProduction compares the address of a copy that was just made with that of
// production. Without the login of production there is nothing to compare.
func (o *Orchestrator) newCopyIsNotProduction(name string, from, at secrets.Value) error {
	if from.IsZero() {
		return nil
	}
	copied := "the new copy from the provider " + name
	if c, err := pgx.ParseConfig(at.Reveal()); err == nil {
		copied += ", which is " + net.JoinHostPort(c.Host, strconv.Itoa(int(c.Port))) + "/" + c.Database + ","
	}
	var why string
	switch samePlace(from.Reveal(), at.Reveal()) {
	case placeOther:
		return nil
	case placeSame:
		why = copied + " has the address of the production database"
	case placeUnknown:
		why = "the address of " + copied + " could not be compared with that of the production database. " +
			"Correct the address in " + o.opts.Manifest.Database.SourceURLEnv
	}
	why += ". Antifailure changed nothing in its tables and did not delete it. If your provider now lists a new copy, " +
		"delete it there, but only after you have made sure that it is not production"
	return aferrors.Wrap(aferrors.ReportedCause(provider.ErrKeepDatabase, why), aferrors.AFDB053, "reason", why)
}

// place is what samePlace answers.
type place int

const (
	placeUnknown place = iota
	placeSame
	placeOther
)

// samePlace says whether two connection strings lead to one database, or that this
// cannot be told, because one of them cannot be read. An address can be a list of
// servers, and one that both have is enough.
//
// Two things it cannot see, and it answers "other" to both: a server under its name in
// one address and under its number, or another name, in the other, and one that is reached
// through a pooler of its own at another port. A port is a server of its own here, because
// a copy on one's own machine differs from its source in nothing else. It does not ask the
// servers who they are, because the thin copies of Neon and Database Lab give the same
// answer as their source.
func samePlace(a, b string) place {
	x, xDatabase, errX := serversOf(a)
	y, yDatabase, errY := serversOf(b)
	if errX != nil || errY != nil {
		return placeUnknown
	}
	if xDatabase != yDatabase {
		return placeOther
	}
	is := placeOther
	for _, s := range x {
		for _, t := range y {
			switch {
			case (s == someSupabase || t == someSupabase) && strings.HasPrefix(s, supabaseProject) && strings.HasPrefix(t, supabaseProject):
				is = placeUnknown
			case s == t:
				return placeSame
			}
		}
	}
	return is
}

// serversOf are the servers that an address names, and the database on them.
func serversOf(url string) (servers []string, database string, err error) {
	c, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, "", err
	}
	database = c.Database
	if database == "" {
		database = c.User // as the server does
	}
	user := c.User
	if project := inOptions.FindStringSubmatch(c.RuntimeParams["options"]); project != nil && !strings.Contains(user, ".") {
		user += "." + project[1]
	}
	servers = append(servers, serverOf(c.Host, c.Port, user))
	for _, f := range c.Fallbacks {
		servers = append(servers, serverOf(f.Host, f.Port, user))
	}
	return servers, database, nil
}

// A project of Supabase, and one that an address does not name.
const (
	supabaseProject = "supabase "
	someSupabase    = supabaseProject + "?"
)

// inOptions is the project of Supabase in an address whose user does not name it.
var inOptions = regexp.MustCompile(`(?:^|\s)reference=(\w+)`)

// serverOf is one name for a server that has several.
func serverOf(host string, port uint16, user string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		host = "this machine"
	}
	first, domain, _ := strings.Cut(host, ".")
	switch {
	case strings.HasSuffix(host, ".pooler.supabase.com"):
		// Every project of a region has this address, and the user names the project.
		i := strings.LastIndex(user, ".")
		if i < 0 {
			return someSupabase
		}
		return supabaseProject + user[i+1:]
	case first == "db" && strings.HasSuffix(domain, ".supabase.co"):
		return supabaseProject + strings.TrimSuffix(domain, ".supabase.co")
	case strings.HasSuffix(host, ".neon.tech"):
		host = strings.TrimSuffix(first, "-pooler") + "." + domain
	}
	return net.JoinHostPort(host, strconv.Itoa(int(port)))
}
