package supabase

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// On 2026-12-10 a refresh was run against a real project that had never had a
// branch. Supabase answered the create with the project's own default branch,
// carrying the name that was asked for, and made no preview project. The
// provider took that row as its golden candidate, dialed production's database
// to load, mask and verify it, and sent a delete for the row when the dial
// failed. Production was untouched because the host had no route and Supabase
// kept the row.
//
// Everything here is that row, met at each place the provider could act on
// it. The fake applies a rename or a delete sent to the default row instead of
// refusing it, so that a test passes only because the client sent nothing.

const (
	theProject = "proj"
	defaultRow = "default-row"
)

// projectRow is one branch of the fake project.
type projectRow struct {
	ID         string
	Name       string
	Ref        string
	Default    bool
	Persistent bool
	GitBranch  string
	Created    time.Time
}

func (r projectRow) listing() map[string]any {
	return map[string]any{
		"id": r.ID, "name": r.Name,
		"project_ref": r.Ref, "parent_project_ref": theProject,
		"is_default": r.Default, "persistent": r.Persistent, "with_data": false,
		"git_branch": r.GitBranch, "status": "FUNCTIONS_DEPLOYED",
		"preview_project_status": "ACTIVE_HEALTHY",
		"created_at":             r.Created.UTC().Format(time.RFC3339),
	}
}

// projectAPI is a Supabase project that keeps its branches, and answers a
// create the way the real project did.
type projectAPI struct {
	mu    sync.Mutex
	rows  []projectRow
	calls []string
	next  int
	// detailStatus answers the detail of one branch with a status instead.
	detailStatus map[string]int
	// createStatus answers every create with a status instead.
	createStatus int
}

func newProjectAPI(t *testing.T) (*projectAPI, *Provider) {
	t.Helper()
	f := &projectAPI{detailStatus: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(srv.Close)
	p, err := New(Options{
		BaseURL: srv.URL, Token: secrets.New("sbp_test"), ProjectRef: theProject,
		Clock: clock.NewFake(time.Now()), Version: 17,
	})
	require.NoError(t, err)
	p.client.Sleep = func(context.Context, time.Duration) error { return nil }
	p.client.PollInterval = time.Millisecond
	p.client.PollTimeout = 10 * time.Second
	p.client.VisibleTimeout = 10 * time.Second
	return f, p
}

func (f *projectAPI) handle(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if r.Method == http.MethodPost || r.Method == http.MethodPatch {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)

	answer := func(code int, v any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	message := func(code int, text string) { answer(code, map[string]string{"message": text}) }

	branches := "/projects/" + theProject + "/branches"
	id := strings.TrimPrefix(r.URL.Path, "/branches/")
	at := -1
	for i := range f.rows {
		if f.rows[i].ID == id {
			at = i
		}
	}

	switch {
	case r.Method == http.MethodGet && r.URL.Path == branches:
		out := make([]map[string]any, 0, len(f.rows))
		for _, row := range f.rows {
			out = append(out, row.listing())
		}
		answer(http.StatusOK, out)

	case r.Method == http.MethodPost && r.URL.Path == branches:
		if f.createStatus != 0 {
			message(f.createStatus, "boom")
			return
		}
		name, _ := body["branch_name"].(string)
		git, _ := body["git_branch"].(string)
		persistent, _ := body["persistent"].(bool)
		registered := false
		for _, row := range f.rows {
			if row.Name == name {
				message(http.StatusConflict, "Branch name already exists")
				return
			}
			registered = registered || row.Default
		}
		row := projectRow{Name: name, Persistent: persistent, GitBranch: git, Created: time.Now()}
		if !registered {
			// What the real project answered. The first branch request it had
			// ever received registered production itself as the default
			// branch, under the requested name, and made no preview project.
			row.ID, row.Ref, row.Default = defaultRow, theProject, true
		} else {
			// Not observed on the real project. That a later create makes a
			// preview branch is an assumption, and no test here rests a claim
			// about safety on it.
			f.next++
			row.ID, row.Ref = fmt.Sprintf("br-%d", f.next), fmt.Sprintf("preview%d", f.next)
		}
		f.rows = append(f.rows, row)
		answer(http.StatusCreated, row.listing())

	case !strings.HasPrefix(r.URL.Path, "/branches/"):
		message(http.StatusNotFound, "Not Found")

	case r.Method == http.MethodGet:
		if code := f.detailStatus[id]; code != 0 {
			message(code, http.StatusText(code))
			return
		}
		if at < 0 {
			message(http.StatusNotFound, "Not Found")
			return
		}
		row := f.rows[at]
		detail := map[string]any{
			"ref": row.Ref, "status": "ACTIVE_HEALTHY",
			"db_host": "db." + row.Ref + ".supabase.co", "db_port": 5432,
			"postgres_version": "17", "postgres_engine": "17",
		}
		if !row.Default {
			// The default branch's detail carried neither, on the real project.
			detail["db_user"], detail["db_pass"] = "postgres", "branch-password"
		}
		answer(http.StatusOK, detail)

	case at < 0:
		message(http.StatusNotFound, "Not Found")

	case r.Method == http.MethodPatch:
		if name, ok := body["branch_name"].(string); ok {
			f.rows[at].Name = name
		}
		if persistent, ok := body["persistent"].(bool); ok {
			f.rows[at].Persistent = persistent
		}
		answer(http.StatusOK, f.rows[at].listing())

	case r.Method == http.MethodDelete:
		if f.rows[at].Persistent {
			message(http.StatusUnprocessableEntity, "Cannot delete persistent branch.")
			return
		}
		f.rows = append(f.rows[:at], f.rows[at+1:]...)
		message(http.StatusOK, "ok")

	default:
		message(http.StatusMethodNotAllowed, "Method Not Allowed")
	}
}

func (f *projectAPI) seed(rows ...projectRow) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range rows {
		if row.Created.IsZero() {
			row.Created = time.Now()
		}
		f.rows = append(f.rows, row)
	}
}

// production is the default row, as a project that already has one lists it.
func production(name string) projectRow {
	return projectRow{ID: defaultRow, Name: name, Ref: theProject, Default: true}
}

// preview is a real branch of the project: a project of its own.
func preview(id, name string) projectRow {
	return projectRow{ID: id, Name: name, Ref: "previewof" + strings.ReplaceAll(id, "-", ""), Persistent: true}
}

func (f *projectAPI) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.calls...)
}

// writes are the calls that could have changed something.
func (f *projectAPI) writes() []string {
	out := []string{}
	for _, c := range f.recorded() {
		if !strings.HasPrefix(c, "GET ") {
			out = append(out, c)
		}
	}
	return out
}

// naming are the calls addressed to one branch.
func (f *projectAPI) naming(id string) []string {
	out := []string{}
	for _, c := range f.recorded() {
		if strings.HasSuffix(c, "/branches/"+id) {
			out = append(out, c)
		}
	}
	return out
}

func (f *projectAPI) row(id string) (projectRow, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.rows {
		if row.ID == id {
			return row, true
		}
	}
	return projectRow{}, false
}

func TestTheParentIsKnownByEitherSign(t *testing.T) {
	c := &Client{ProjectRef: theProject}
	require.True(t, c.isParent(Branch{IsDefault: true, ProjectRef: "anotherproject"}), "the default flag alone")
	require.True(t, c.isParent(Branch{ProjectRef: theProject}), "the project reference alone")
	require.False(t, c.isParent(Branch{ProjectRef: "previewone"}))

	// A row that names no project is not production because nothing was
	// configured either: two empty strings are not a match.
	require.False(t, (&Client{}).isParent(Branch{}))

	// And a name of ours does not make the parent ours.
	require.False(t, c.owns(Branch{Name: PrefixCandidate + "gv_1", ProjectRef: theProject}))
	require.False(t, c.owns(Branch{Name: PrefixCandidate + "gv_1", IsDefault: true, ProjectRef: "x"}))
	require.True(t, c.owns(Branch{Name: PrefixCandidate + "gv_1", ProjectRef: "previewone"}))
}

func TestTheFirstCreateOnAProjectWithNoBranchesIsNotAGoldenCandidate(t *testing.T) {
	// The incident itself. The refresh must stop at the create's answer:
	// nothing waited for, nothing dialed, nothing masked, and above all no
	// delete sent for the row afterwards.
	f, p := newProjectAPI(t)

	touched := []string{}
	gv, err := p.RefreshGolden(context.Background(), provider.GoldenSpec{
		Version: 17, RulesHash: "sha256:rules",
		Mask: func(context.Context, secrets.Value) error {
			touched = append(touched, "mask")
			return nil
		},
		Verify: func(context.Context, secrets.Value) (string, error) {
			touched = append(touched, "verify")
			return "attested", nil
		},
	})

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB047))
	require.Contains(t, err.Error(), PrefixCandidate, "the error names the branch that was asked for")
	require.Equal(t, provider.GoldenVersion{}, gv)
	require.Equal(t, []string{"POST /projects/proj/branches"}, f.writes(),
		"the create is the only thing sent: no delete and no change of persistence followed it")
	require.Empty(t, f.naming(defaultRow), "production's row was never read, so nothing was built to dial it with")
	require.Empty(t, touched)

	row, ok := f.row(defaultRow)
	require.True(t, ok)
	require.True(t, strings.HasPrefix(row.Name, PrefixCandidate), "the fake answered the way the real project did")
}

func TestACreateAnsweredWithTheDefaultBranchIsNotAnEnvironment(t *testing.T) {
	// The same answer, met while creating an environment. A golden exists and
	// no default row is registered, so the create is the request that
	// registers one. The branch handed back must carry no reference: the
	// engine journals what it is given, and teardown deletes what it journaled.
	f, p := newProjectAPI(t)
	f.seed(preview("br-golden", PrefixGolden+"gv_1"))

	b, err := p.Branch(context.Background(), "gv_1", "env_1")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB047))
	require.Contains(t, err.Error(), PrefixEnv+"env_1")
	require.Equal(t, provider.Branch{}, b)
	require.Equal(t, []string{"POST /projects/proj/branches"}, f.writes())
	require.Empty(t, f.naming(defaultRow), "production's row was never filled, or read in order to fill it")
}

func TestTheSweepLeavesTheDefaultBranchAloneWhateverItIsCalled(t *testing.T) {
	// After the incident the default branch is called af-cand-<version> and
	// grows old, which is exactly what the sweep removes. Beside it is a real
	// orphan of the same age, so the sweep is shown to have run.
	f, p := newProjectAPI(t)
	old := time.Now().Add(-3 * time.Hour)
	stale := production(PrefixCandidate + "gv_incident")
	stale.Created = old
	orphan := preview("br-orphan", PrefixCandidate+"gv_orphan")
	orphan.Created = old
	f.seed(stale, orphan)

	p.sweepCandidates(context.Background())

	_, there := f.row("br-orphan")
	require.False(t, there, "the real orphan was swept")
	require.Empty(t, f.naming(defaultRow))
	_, there = f.row(defaultRow)
	require.True(t, there)
}

func TestTheSweepLeavesARowOfTheConfiguredProjectAloneWithoutTheFlag(t *testing.T) {
	// The other sign by itself. A row that names the configured project is
	// production whether or not Supabase also flags it as the default.
	f, p := newProjectAPI(t)
	old := time.Now().Add(-3 * time.Hour)
	f.seed(
		projectRow{ID: "unflagged", Name: PrefixCandidate + "gv_x", Ref: theProject, Persistent: true, Created: old},
		projectRow{ID: "br-orphan", Name: PrefixCandidate + "gv_orphan", Ref: "previeworphan", Created: old},
	)

	p.sweepCandidates(context.Background())

	_, there := f.row("br-orphan")
	require.False(t, there, "the real orphan was swept")
	require.Empty(t, f.naming("unflagged"))
}

func TestTheDefaultBranchNamedAsAGoldenIsNeitherListedNorCollected(t *testing.T) {
	// A golden is branchable because it was masked and verified. Production
	// carrying a golden's name is neither, and removing "that version" must
	// not reach it. The real golden beside it is the control.
	//
	// Twice over, once for each sign: the row Supabase flags as the default,
	// and a row that names the configured project without the flag.
	f, p := newProjectAPI(t)
	f.seed(
		production(PrefixGolden+"gv_2"),
		projectRow{ID: "unflagged", Name: PrefixGolden + "gv_3", Ref: theProject, Persistent: true},
		preview("br-golden", PrefixGolden+"gv_1"),
	)

	goldens, err := p.ListGoldens(context.Background())
	require.NoError(t, err)
	require.Len(t, goldens, 1)
	require.Equal(t, "gv_1", goldens[0].ID)

	for _, version := range []string{"gv_2", "gv_3"} {
		require.NoError(t, p.DestroyGolden(context.Background(), version),
			"there is no golden %s, and removing what is not there succeeds", version)
	}
	require.Empty(t, f.writes())
	require.Empty(t, f.naming("unflagged"))

	require.NoError(t, p.DestroyGolden(context.Background(), "gv_1"))
	_, there := f.row("br-golden")
	require.False(t, there, "the real golden is still removable")
	require.Empty(t, f.naming(defaultRow))
}

func TestAnEnvironmentRecordedAsTheDefaultBranchIsNotDestroyed(t *testing.T) {
	// What a journal written before the create's answer was checked can hold:
	// an environment whose branch is production's row. Teardown reads the
	// journal, not a listing.
	f, p := newProjectAPI(t)
	f.seed(production(PrefixEnv + "env_1"))

	err := p.Destroy(context.Background(), provider.Branch{EnvID: "env_1", ProviderRef: defaultRow})

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	require.Contains(t, err.Error(), "delete")
	require.Empty(t, f.writes())
	_, there := f.row(defaultRow)
	require.True(t, there)
}

func TestADeleteAddressedByTheProjectReferenceSendsNothing(t *testing.T) {
	// The path takes a project reference where a branch id goes, and the
	// configured one is production by definition. Not even the read is sent.
	f, p := newProjectAPI(t)
	f.seed(production("main"))

	err := p.client.DeleteBranch(context.Background(), theProject)

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	require.Empty(t, f.recorded())
}

func TestTheProjectReferenceIsNotReadAsABranch(t *testing.T) {
	// The same door on the read side: asking for the "branch" whose id is the
	// project reference returns production's host.
	f, p := newProjectAPI(t)
	f.seed(production("main"))

	_, err := p.client.GetDetail(context.Background(), theProject)

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	require.Empty(t, f.recorded())
}

func TestNothingIsBranchedOrReadFromARowOfTheConfiguredProjectNamedAsAGolden(t *testing.T) {
	// A row of the configured project under a golden's name is not a golden
	// to copy from. An environment asked for from that version is told the
	// version does not exist, before any create, and so is a reader of its
	// attestation, before any connection.
	f, p := newProjectAPI(t)
	f.seed(projectRow{ID: "unflagged", Name: PrefixGolden + "gv_9", Ref: theProject, Persistent: true})

	_, err := p.Branch(context.Background(), "gv_9", "env_1")
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB004))
	require.Empty(t, f.writes())

	_, err = p.Attestation(context.Background(), "gv_9")
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB004))
	require.Empty(t, f.naming("unflagged"))
}

func TestTheDefaultBranchIsNotRenamed(t *testing.T) {
	// Publishing a golden is a rename. Renaming production's row to a
	// golden's name would publish production.
	f, p := newProjectAPI(t)
	f.seed(production(PrefixCandidate + "gv_1"))

	err := p.client.Rename(context.Background(), defaultRow, PrefixGolden+"gv_1")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	require.Contains(t, err.Error(), "rename")
	require.Empty(t, f.writes())
	row, _ := f.row(defaultRow)
	require.Equal(t, PrefixCandidate+"gv_1", row.Name)
}

func TestThePersistenceOfTheDefaultBranchIsNotCleared(t *testing.T) {
	// Clearing persistence is the first half of a delete, and it is the call
	// that did land on the real project.
	f, p := newProjectAPI(t)
	row := production("main")
	row.Persistent = true
	f.seed(row)

	err := p.client.SetPersistent(context.Background(), defaultRow, false)

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	require.Empty(t, f.writes())
	after, _ := f.row(defaultRow)
	require.True(t, after.Persistent)
}

func TestTheDefaultBranchIsNotWaitedFor(t *testing.T) {
	// Waiting for a branch ends by handing back its host and password. For
	// this row that is production's host, so the wait refuses on the first
	// answer instead of polling until it is "ready".
	f, p := newProjectAPI(t)
	f.seed(production(PrefixCandidate + "gv_1"))

	detail, err := p.client.WaitReady(context.Background(), defaultRow)

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	require.Equal(t, Detail{}, detail, "production's host is not handed back with the refusal")
	require.Equal(t, []string{"GET /branches/" + defaultRow}, f.recorded())
}

func TestTheDefaultBranchYieldsNoConnectionString(t *testing.T) {
	// Every path that connects to a branch asks for this string: the fill,
	// the health check, the question of which golden filled it.
	f, p := newProjectAPI(t)
	f.seed(production(PrefixEnv + "env_1"))
	b := provider.Branch{EnvID: "env_1", ProviderRef: defaultRow}

	for _, mode := range []provider.ConnMode{provider.ConnDirect, provider.ConnPooled} {
		conn, err := p.ConnString(context.Background(), b, mode)
		require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
		require.True(t, conn.IsZero())
	}
	for _, c := range f.recorded() {
		require.NotContains(t, c, "/config/database/pooler", "production's pooler was asked for")
	}

	// A real branch still yields one, so the refusal is about the row.
	f.seed(preview("br-env", PrefixEnv+"env_2"))
	conn, err := p.ConnString(context.Background(), provider.Branch{ProviderRef: "br-env"}, provider.ConnDirect)
	require.NoError(t, err)
	require.Contains(t, conn.Reveal(), "db.previewofbrenv.supabase.co")
}

func TestADeleteWhoseReadIsNotFoundStillRefusesTheDefaultBranch(t *testing.T) {
	// A branch created seconds ago can answer 404 on its detail, and the row
	// in the incident was seconds old. Not found is not "not production".
	f, p := newProjectAPI(t)
	f.seed(production(PrefixCandidate + "gv_1"))
	f.detailStatus[defaultRow] = http.StatusNotFound

	err := p.client.DeleteBranch(context.Background(), defaultRow)

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	require.Empty(t, f.writes())
}

func TestADeleteWhoseReadIsNotFoundStillRemovesARealBranch(t *testing.T) {
	// The other side of the same fallback: a real branch whose detail is not
	// readable yet is still removed, or a failed refresh leaks a project
	// billed by the hour.
	f, p := newProjectAPI(t)
	f.seed(production("main"), preview("br-1", PrefixCandidate+"gv_1"))
	f.detailStatus["br-1"] = http.StatusNotFound

	require.NoError(t, p.client.DeleteBranch(context.Background(), "br-1"))
	_, there := f.row("br-1")
	require.False(t, there)
}

func TestADeleteThatCannotTellWhatItNamesSendsNothing(t *testing.T) {
	// An answer that is neither the branch nor "not found" leaves the
	// question open, and an open question is not permission to delete.
	f, p := newProjectAPI(t)
	f.seed(production("main"), preview("br-1", PrefixEnv+"env_1"))
	f.detailStatus["br-1"] = http.StatusForbidden

	err := p.client.DeleteBranch(context.Background(), "br-1")

	require.Error(t, err)
	require.Empty(t, f.writes())
	_, there := f.row("br-1")
	require.True(t, there)
}

func TestARealBranchIsStillDeletedInTwoStepsAfterOneRead(t *testing.T) {
	f, p := newProjectAPI(t)
	f.seed(production("main"), preview("br-1", PrefixEnv+"env_1"))

	require.NoError(t, p.client.DeleteBranch(context.Background(), "br-1"))

	require.Equal(t, []string{
		"GET /branches/br-1",
		"DELETE /branches/br-1",
		"PATCH /branches/br-1",
		"DELETE /branches/br-1",
	}, f.recorded())
	_, there := f.row("br-1")
	require.False(t, there)
}

func TestAGoldenIsNotPublishedBecauseTheDefaultBranchCarriesItsName(t *testing.T) {
	// The wait that follows a publish looks for the golden's name in the
	// listing. Production carrying that name is not the golden.
	f, p := newProjectAPI(t)
	f.seed(production(PrefixGolden + "gv_1"))
	p.client.VisibleTimeout = 30 * time.Millisecond
	p.client.Sleep = func(context.Context, time.Duration) error {
		time.Sleep(10 * time.Millisecond)
		return nil
	}

	require.Error(t, p.client.WaitNamed(context.Background(), PrefixGolden+"gv_1"))

	// A real one under the name ends the wait.
	f.seed(preview("br-golden", PrefixGolden+"gv_2"))
	require.NoError(t, p.client.WaitNamed(context.Background(), PrefixGolden+"gv_2"))
}

func TestAnEnvironmentWhoseNameTheDefaultBranchCarriesIsRefusedBeforeACreate(t *testing.T) {
	// Left behind by an earlier create that was answered with production's
	// row. The next attempt would be refused by Supabase with a bare 409; it
	// is refused here first, with the reason.
	f, p := newProjectAPI(t)
	f.seed(production(PrefixEnv+"env_1"), preview("br-golden", PrefixGolden+"gv_1"))

	b, err := p.Branch(context.Background(), "gv_1", "env_1")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	require.Contains(t, err.Error(), "env_1")
	require.Equal(t, provider.Branch{}, b)
	require.Empty(t, f.writes())
	require.Empty(t, f.naming(defaultRow), "it was not read as the environment's existing branch")
}

func TestTheDefaultBranchIsNotInTheInventory(t *testing.T) {
	// The inventory is what the leak check compares with the journal, and a
	// leak is something to remove.
	f, p := newProjectAPI(t)
	f.seed(production(PrefixEnv+"env_1"), preview("br-env", PrefixEnv+"env_2"))

	held, err := p.Inventory(context.Background())

	require.NoError(t, err)
	require.Len(t, held, 1)
	require.Equal(t, "br-env", held[0].ID)
}

func TestTheDefaultBranchDoesNotCountAgainstTheBranchLimit(t *testing.T) {
	// With a limit of one and production named like an environment, a first
	// real environment must still get as far as the create. The create is
	// made to fail so that nothing is filled.
	f, p := newProjectAPI(t)
	p.maxBranches = 1
	f.seed(production(PrefixEnv+"env_1"), preview("br-golden", PrefixGolden+"gv_1"))
	f.createStatus = http.StatusInternalServerError

	_, err := p.Branch(context.Background(), "gv_1", "env_2")

	require.Error(t, err)
	require.NotErrorIs(t, err, aferrors.Coded(aferrors.AFDB006))
	require.Equal(t, []string{"POST /projects/proj/branches"}, f.writes())

	// One real environment is the limit, as before.
	f.seed(preview("br-env", PrefixEnv+"env_3"))
	_, err = p.Branch(context.Background(), "gv_1", "env_4")
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB006))
}

func TestAResetDoesNotLearnItsGoldenFromTheDefaultBranch(t *testing.T) {
	// A reset with no golden recorded reads the branch's annotation from the
	// listing. The default row carries the annotation the create asked for,
	// and following it would fill production from a golden.
	f, p := newProjectAPI(t)
	row := production(PrefixEnv + "env_1")
	row.GitBranch = annotation{From: "gv_1", EnvID: "env_1"}.String()
	f.seed(row, preview("br-golden", PrefixGolden+"gv_1"))

	err := p.Reset(context.Background(), provider.Branch{EnvID: "env_1", ProviderRef: defaultRow})

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB004), "there is no golden on record for it to be reset to")
	require.Empty(t, f.naming(defaultRow))
	require.Empty(t, f.naming("br-golden"), "no golden was opened to copy from")
}
