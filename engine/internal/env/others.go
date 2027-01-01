package env

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/urlshape"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Whether one user can open what belongs to another, with nothing set up. The runner
// opens the pages of the first user, and asks for each address with an id on them as a
// second user and as nobody. Both versions get this pass, and the two are compared
// address by address. An id never leaves the runner. A digest stands in for it.

// OthersReport is what the pass saw on one version.
type OthersReport struct {
	// Owners are the ones whose pages were opened.
	Owners []string       `json:"owners"`
	Asked  []OthersAnswer `json:"asked"`
	// Left counts kinds of address there was no time for.
	Left int `json:"left"`
	// Missing is the one thing without which nothing could be asked, or that the second
	// user was not let in.
	Missing string `json:"missing"`
	// NeedsAccount says that the missing thing is a second account.
	NeedsAccount bool `json:"-"`
	// First and Second are who was used.
	First, Second schema.Persona `json:"-"`
}

// OthersAnswer is what the second user and a visitor got for one address: got,
// refused or unclear. Digest pairs it with the other version, and stays in memory.
type OthersAnswer struct {
	Owner string `json:"owner"`
	Kind  string `json:"kind"`
	// Group is the same for all addresses of one kind. Kind can be cut short, and is
	// only for reading.
	Group   string `json:"group"`
	Digest  string `json:"digest"`
	Other   string `json:"other"`
	Visitor string `json:"visitor"`
	// Why and VisitorWhy are the reason that Other or Visitor is unclear, in one word, or
	// little when so little came back that it is not sure whose it is, and alone when there
	// was no second record to compare with.
	Why        string `json:"why"`
	VisitorWhy string `json:"visitorWhy"`
	// More says that there were more addresses of this kind than were asked for.
	More bool `json:"more"`
}

type othersDoc struct {
	Owners []string      `json:"owners"`
	Other  string        `json:"other"`
	Start  []string      `json:"start"`
	Unsafe []string      `json:"unsafe"`
	Seen   []seenAddress `json:"seen"`
	Paired []string      `json:"paired"`
	MaxMs  int64         `json:"maxMs"`
	Nonce  string        `json:"nonce"`
}

// othersNonce keys the digests, so one says nothing outside of this process.
var othersNonce = rand.Text()

const (
	othersTime  = time.Minute
	othersPages = 4
	// dataOwner is a user the test data came with. The address stays in this process.
	dataOwner = "a user of the test data"
)

// seenAddress is an address with an id that a person was shown while the run did
// something else.
type seenAddress struct {
	Persona string `json:"persona"`
	Path    string `json:"path"`
	Data    bool   `json:"data"`
}

// seenAddresses holds them in memory for one run, on both versions together. They come
// through the private pipe of pages.go, and reach no file, report or log.
type seenAddresses struct {
	mu   sync.Mutex
	list []seenAddress
}

func (s *seenAddresses) add(a seenAddress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.list) < 2000 && strings.HasPrefix(a.Path, "/") && !slices.Contains(s.list, a) {
		s.list = append(s.list, a)
	}
}

func (s *seenAddresses) of(people []string) (out []seenAddress) {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.list {
		if slices.Contains(people, a.Persona) {
			out = append(out, a)
		}
	}
	return out
}

// OpenAsOthers runs the pass. base is what the other version answered, when it was
// asked first, so that this one is asked for the same. It does not fail: what stopped it
// is in Missing.
func (o *Orchestrator) OpenAsOthers(ctx context.Context, runner string, ran []WorkflowResult, base *OthersReport) *OthersReport {
	// Signing in and opening pages come on top of the time for asking.
	ctx, cancel := context.WithTimeout(ctx, 4*othersTime)
	defer cancel()
	out, err := o.openAsOthers(ctx, runner, ran, base)
	if err != nil {
		out.Missing = "It could not be done: " + strings.TrimSuffix(o.hide(err.Error()), ".") + "."
	}
	return out
}

func (o *Orchestrator) openAsOthers(ctx context.Context, runner string, ran []WorkflowResult, base *OthersReport) (*OthersReport, error) {
	out := &OthersReport{}
	at := slices.IndexFunc(o.opts.Manifest.Personas, signsIn)
	if at < 0 {
		out.Missing = "No account signs in."
		return out, nil
	}
	out.First = o.opts.Manifest.Personas[at]
	status, err := o.Status(ctx)
	if err != nil {
		return out, err
	}
	provisioned := o.people
	if provisioned == nil {
		if provisioned, err = o.ProvisionPersonas(ctx); err != nil {
			return out, err
		}
	}
	if provisioned.VisitorOnly() {
		out.Missing = report.NoUsersTable
		return out, nil
	}
	people := o.personaDocs(provisioned)
	owners, second, added, err := o.pickOthers(ctx, out.First)
	if second.Name == "" {
		out.NeedsAccount = true
		out.Missing = "It needs a second account, and one can only be added by itself when the accounts are in the app's own database."
		if err != nil {
			out.Missing = "It needs a second account, and adding one did not work: " + strings.TrimSuffix(o.hide(err.Error()), ".") + "."
		}
		return out, nil
	}
	out.Second = second

	doc := &othersDoc{Owners: owners, Other: second.Name, MaxMs: othersTime.Milliseconds(), Nonce: othersNonce,
		Seen: o.seen.of(owners)}
	if base != nil {
		for _, a := range base.Asked {
			doc.Paired = append(doc.Paired, a.Digest)
		}
	}
	_, doc.Unsafe = o.SafeRoutes()
	for _, w := range ran {
		for _, path := range w.Visited {
			if pagePath(path) && !slices.Contains(doc.Start, path) && len(doc.Start) < othersPages {
				doc.Start = append(doc.Start, path)
			}
		}
	}
	job := jobDocument{
		BaseURL: status.URL, Artifacts: filepath.Join(o.opts.Root, StateDir, "artifacts", o.envID),
		Personas: append(people, added...), Others: doc, WorkDir: o.opts.Root, Headless: true,
	}
	if self, err := os.Executable(); err == nil {
		job.AF = self
	}
	raw, err := o.invokeRunner(ctx, runner, job)
	if err != nil {
		return out, err
	}
	var got struct{ Others *OthersReport }
	if err := json.Unmarshal(raw, &got); err != nil || got.Others == nil {
		return out, fmt.Errorf("the runner gave no answer")
	}
	out.Owners, out.Asked, out.Left, out.Missing = got.Others.Owners, got.Others.Asked, got.Others.Left, o.hide(got.Others.Missing)
	for i := range out.Asked {
		out.Asked[i].Kind = urlshape.Reduce(out.Asked[i].Kind)
	}
	return out, nil
}

func signsIn(p schema.Persona) bool { return p.Login != schema.LoginNone }

// pickOthers chooses whose pages are opened, in the order to try, and who asks for
// them. A user of the test data that owns something comes first, because a new account
// often owns nothing. The second user has the role of the first when that can be had.
//
// Accounts are only added where they are rows in the database of this copy. The error
// is why that did not work, and matters only when there is no second user.
func (o *Orchestrator) pickOthers(ctx context.Context, first schema.Persona) (owners []string, second schema.Persona, added []personaDoc, err error) {
	all := o.opts.Manifest.Personas
	owners = []string{first.Name}
	other := func(same bool) schema.Persona {
		for _, p := range all {
			if signsIn(p) && p.Name != first.Name && (!same || p.Role == first.Role) {
				return p
			}
		}
		return schema.Persona{}
	}
	second = other(true)
	if first.Login != schema.LoginSession {
		var data *personaDoc
		data, added, err = o.addAccounts(ctx, first, second.Name == "")
		if len(added) > 0 {
			second = SecondPersona(all, first)
		}
		if data != nil {
			added = append(added, *data)
			owners = []string{data.Name, first.Name}
		}
	}
	if second.Name == "" {
		second = other(false)
	}
	if second.Name == "" && len(owners) > 1 {
		second, owners = first, owners[:1]
	}
	return owners, second, added, err
}

// addAccounts gives the user of the test data that owns the most a password of ours,
// and adds a second account when one is wanted. It empties no session table.
func (o *Orchestrator) addAccounts(ctx context.Context, first schema.Persona, wantSecond bool) (data *personaDoc, second []personaDoc, err error) {
	if !o.opts.Manifest.HasPostgres() {
		return nil, nil, nil
	}
	if a := o.opts.Manifest.Auth; a != nil && !slices.Contains([]schema.AuthAdapter{"", schema.AuthAuto, schema.AuthDirect, schema.AuthSupabase, schema.AuthNextAuth}, a.Adapter) {
		return nil, nil, nil
	}
	s, err := o.open(ctx, "af personas")
	if err != nil {
		return nil, nil, err
	}
	defer s.close()
	adapter, done, err := o.personaAdapter(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	defer done()
	sql, ok := adapter.(*personas.SQLAdapter)
	if !ok {
		return nil, nil, nil
	}
	deriver := personas.NewDeriver(o.envID, o.personaPolicy())
	add := func(p schema.Persona) (*personaDoc, error) {
		res, err := personas.Provision(ctx, sql, deriver, []schema.Persona{p})
		if err != nil {
			return nil, err
		}
		a := res.Accounts[0]
		return &personaDoc{Name: p.Name, Email: a.Email, Phone: a.Phone, Password: a.Password.Reveal(), Role: p.Role,
			Login: string(a.Login), SignInPath: p.SignInPath, TOTPSecret: a.TOTPSecret.Reveal()}, nil
	}
	var known []string
	for _, p := range o.opts.Manifest.Personas {
		known = append(known, strings.ToLower(p.Email))
	}
	// A text message goes to a number, and a real number is not ours to use.
	if email, err := sql.BusiestUser(ctx, first.Role, known); err == nil && email != "" && first.Login != schema.LoginSMSCode {
		if o.opts.Redactor != nil {
			o.opts.Redactor.Register(email)
		}
		// Whether this user can sign in is seen when they do.
		data, _ = add(schema.Persona{Name: dataOwner, Email: email, Login: first.Login, SignInPath: first.SignInPath})
	}
	if wantSecond {
		doc, addErr := add(SecondPersona(o.opts.Manifest.Personas, first))
		if addErr != nil {
			return data, nil, addErr
		}
		second = []personaDoc{*doc}
	}
	return data, second, nil
}

// SecondPersona is an account that signs in the way the first one does, under a name no
// persona has. What has to differ between two accounts differs, and the attributes are
// left out, because only the project knows which of them have to.
func SecondPersona(all []schema.Persona, first schema.Persona) schema.Persona {
	p := first
	p.Name, p.Attributes = "second-user", nil
	for n := 2; slices.ContainsFunc(all, func(x schema.Persona) bool { return x.Name == p.Name || x.Email == p.Name+"@example.test" }); n++ {
		p.Name = fmt.Sprintf("second-user-%d", n)
	}
	p.Email = p.Name + "@example.test"
	if first.Phone != "" {
		// The inbox routes a text by its number, so two accounts cannot share one.
		for n := 50; ; n++ {
			p.Phone = fmt.Sprintf("%s%02d", manifest.DefaultPersonaPhonePrefix, n)
			if !slices.ContainsFunc(all, func(x schema.Persona) bool { return x.Phone == p.Phone }) {
				break
			}
		}
	}
	return p
}

// betweenUsers runs the pass on the base, after everything that is counted was read.
// What the pass itself tried to reach is added to the decisions, because the change
// makes the same calls.
func (t *BaselineTwin) betweenUsers(ctx context.Context, base *Orchestrator, runner string) {
	t.Others = base.OpenAsOthers(ctx, runner, t.Workflows, nil)
	if all, err := base.Decisions(ctx, -1); err == nil {
		t.OthersDecisions = all
	}
}

// Tried is all that the base tried to reach, with the calls of that pass.
func (t *BaselineTwin) Tried() []local.Decision {
	if len(t.OthersDecisions) > 0 {
		return t.OthersDecisions
	}
	return t.Decisions
}
