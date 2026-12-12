// Package supabase implements the database provider backed by Supabase.
//
// Three things about Supabase decide the shape of everything here, and all
// three were established by running against the real Management API rather
// than by reading its specification.
//
// A branch is a whole separate project, not a copy on write clone of another
// branch, and it is created EMPTY on purpose: "New branches do not start with
// any data from your main project". So a branch cannot be a child of a golden
// the way Neon's is. The golden's rows are copied in by this provider, which
// makes branches independent databases, isolation free, and branching bounded
// by how long a copy takes rather than by how large the database is.
//
// A branch has no annotations. Neon carries identity in a string map that
// survives renames; Supabase gives a listing nothing but the name. So identity
// lives in the name, which accepts underscores and at least eighty characters,
// and therefore carries a golden version verbatim and reversibly. Publishing is
// still a rename, for the same reason it is on Neon: the attestation does not
// exist until the candidate has been masked and scanned, and a rename is the
// one atomic thing available at that moment.
//
// A persistent branch cannot be deleted. DELETE answers 422 "Cannot delete
// persistent branch" until the branch has been made non persistent, and
// branches must be created persistent because an ephemeral one is auto paused
// on inactivity and auto deleted when its pull request closes, neither of which
// an environment has. So every delete here is two calls, and a provider that
// sends one and reads the 422 as "already gone" leaks a branch at $0.01344 an
// hour, forever.
package supabase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// DefaultBaseURL is Supabase's Management API root.
const DefaultBaseURL = "https://api.supabase.com/v1"

// Client talks to the Supabase Management API.
type Client struct {
	BaseURL string
	// Key is a secrets.Value so that it renders as redacted anywhere a client
	// is printed, including in a test failure that dumps a struct.
	//
	// A Supabase personal access token is account wide: there is no per project
	// Management API credential. The containment is here rather than in the
	// credential, so every call this client makes names ProjectRef, and every
	// resource it will act on is filtered by the prefixes in supabase.go.
	Key        secrets.Value
	ProjectRef string
	HTTP       *http.Client
	// Sleep is how the client waits between polls. Injected so a test does not
	// spend real seconds proving that polling works.
	Sleep func(context.Context, time.Duration) error
	// PollInterval and PollTimeout bound waiting for a branch to come up.
	PollInterval time.Duration
	PollTimeout  time.Duration
	// MigrationQuiet is how long a branch must keep reporting a status that
	// does not say whether its migration replay finished (FUNCTIONS_DEPLOYED,
	// FUNCTIONS_FAILED or none) before WaitMigrationsDone believes Supabase has
	// stopped writing. Zero means 45 seconds.
	MigrationQuiet time.Duration
	// Retries bounds attempts at an idempotent request. Zero uses four.
	Retries int
	// VisibleTimeout bounds waiting for a write Supabase has already
	// acknowledged to become readable: a branch that answers 404 seconds after
	// it was created, or a rename the branch listing has not caught up with.
	// Zero uses a minute.
	//
	// Separate from PollTimeout because it is a different kind of waiting. That
	// one is a project being provisioned and is measured in minutes; this is a
	// read catching up with a write, and if it has not happened in a minute
	// then something else is wrong and waiting longer will not fix it.
	VisibleTimeout time.Duration
	// progress receives one plain line per auth request the client is about
	// to make, so a slow or stuck af up says what it is waiting on. Nil is
	// allowed and silent: a client built by a test or by any caller that does
	// not report progress must work without it. Lines name the purpose and the
	// field names only, never a value, URL, id, key or response body.
	progress func(string)
}

// say publishes one progress line when a reporter is attached. It is nil safe
// so that the request path never has to check whether anyone is listening.
func (c *Client) say(format string, args ...any) {
	if c.progress == nil {
		return
	}
	c.progress(fmt.Sprintf(format, args...))
}

// Branch is the subset of Supabase's branch object this provider uses.
//
// It is what a listing returns. The credentials are not here: they come from
// Detail, a different endpoint, which is the first surprise for anybody porting
// a provider from Neon.
type Branch struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	ProjectRef       string    `json:"project_ref"`
	ParentProjectRef string    `json:"parent_project_ref"`
	IsDefault        bool      `json:"is_default"`
	Persistent       bool      `json:"persistent"`
	WithData         bool      `json:"with_data"`
	CreatedAt        time.Time `json:"created_at"`
	// GitBranch is Supabase's field for the git branch a preview belongs to,
	// and this provider's only durable per branch metadata. See
	// annotationPrefix in supabase.go for why it is used and how it is kept
	// from colliding with a real one.
	GitBranch string `json:"git_branch"`
	// Status is the branch's deployment workflow: CREATING_PROJECT through
	// MIGRATIONS_PASSED to FUNCTIONS_DEPLOYED. Supabase marks it deprecated in
	// favour of listing action runs, and it is read here anyway because it is
	// the only signal a plain listing carries about whether the branch's
	// migrations have finished. Waiting is done on PreviewStatus and on a real
	// query; this is used to say why something is not ready yet.
	Status string `json:"status"`
	// PreviewStatus is the branch project's own lifecycle: COMING_UP,
	// ACTIVE_HEALTHY, PAUSING and so on.
	PreviewStatus string `json:"preview_project_status"`
}

// IsOurs reports whether a branch is one this provider created.
//
// The check is the name prefix, and the default branch is excluded twice over.
// The first branch anybody ever creates on a project also registers a `main`
// row whose project_ref is the PRODUCTION project, and it appears in every
// listing from then on. A sweep that iterates branches and deletes would delete
// production's row.
//
// This is half of the rule and is not enough by itself. It knows a row only by
// its flag and its name, and the row for production can carry one of our names:
// Supabase answered a project's first create with the default branch, renamed
// to what was asked for. Client.owns adds the half that needs the configured
// project, and it is what the provider filters every listing with.
func (b Branch) IsOurs() bool {
	if b.IsDefault {
		return false
	}
	return strings.HasPrefix(b.Name, PrefixGolden) ||
		strings.HasPrefix(b.Name, PrefixCandidate) ||
		strings.HasPrefix(b.Name, PrefixEnv)
}

// isParent reports whether a listing row is the project environments are
// branched from, which is production.
//
// Either sign is enough. The default flag is what Supabase calls the row, and
// the project reference is what the row is: a preview branch is a project of
// its own, so a row that names the configured project is not one. Both were
// set on the row a real project returned, and neither is documented as the
// definition, so neither is trusted to be the only one that ever is.
func (c *Client) isParent(b Branch) bool {
	return b.IsDefault || (b.ProjectRef != "" && b.ProjectRef == c.ProjectRef)
}

// owns reports whether a branch is one this provider created: it carries one
// of the prefixes and it is not the parent, whatever it is called.
func (c *Client) owns(b Branch) bool {
	return b.IsOurs() && !c.isParent(b)
}

// ownBranches lists the branches this provider created and nothing else.
//
// Everything the provider does to a branch it found in a listing starts here,
// so a row that is production cannot be selected as a golden, an environment
// or a candidate, counted, swept or reported, by any caller.
func (c *Client) ownBranches(ctx context.Context) ([]Branch, error) {
	branches, err := c.ListBranches(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Branch, 0, len(branches))
	for _, b := range branches {
		if c.owns(b) {
			out = append(out, b)
		}
	}
	return out, nil
}

// Detail is a branch's own project reference and its credentials.
//
// DBPass is a secrets.Value, which is load bearing rather than decorative: this
// struct is the one place a branch password exists in this process, and a test
// failure that prints a Detail prints the redaction marker.
type Detail struct {
	Ref             string        `json:"ref"`
	PostgresVersion string        `json:"postgres_version"`
	PostgresEngine  string        `json:"postgres_engine"`
	Status          string        `json:"status"`
	DBHost          string        `json:"db_host"`
	DBPort          int           `json:"db_port"`
	DBUser          string        `json:"db_user"`
	DBPass          secrets.Value `json:"db_pass"`
}

// APIKey is one entry of a project's API keys, as the Management API lists
// them.
//
// The response is a JSON array at the top level, and of everything in an
// entry only the name is guaranteed. That shape was read from Supabase's
// published OpenAPI document and from a real project, not inferred, because
// the first version of this decoder was written against an invented object
// with a "keys" member and a fake that served the same invention: every test
// passed and the first real project would have decoded to nothing.
//
// The key is a secrets.Value so that an entry printed by a failing test or an
// error prints the redaction marker. A service role key is a credential that
// bypasses row level security.
type APIKey struct {
	// Name is "anon" or "service_role" for the two legacy keys. For the newer
	// kinds it is whatever the project called the key, and "default" for the
	// pair every project starts with, so the name says nothing about what a
	// newer key is. Type does.
	Name string `json:"name"`
	// Type is "legacy", "publishable" or "secret". It is absent on responses
	// from before the newer kinds existed, where every key is a legacy one.
	Type string `json:"type"`
	// Key is the zero value for a key the project has disabled, which the API
	// lists with a null where the key would be.
	Key secrets.Value
}

// UnmarshalJSON decodes one entry.
//
// Written out rather than left to a struct tag on Key, because the secret
// type keeps whatever bytes it is given: a null would become a four letter
// key reading "null", which is not empty, would be handed to an application
// as its service role key, and would fail there instead of here.
func (k *APIKey) UnmarshalJSON(b []byte) error {
	var wire struct {
		Name string  `json:"name"`
		Type *string `json:"type"`
		Key  *string `json:"api_key"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		return err
	}
	*k = APIKey{Name: wire.Name}
	if wire.Type != nil {
		k.Type = *wire.Type
	}
	if wire.Key != nil {
		k.Key = secrets.New(*wire.Key)
	}
	return nil
}

// The kinds of API key, as Supabase spells them.
const (
	keyTypeLegacy      = "legacy"
	keyTypePublishable = "publishable"
	keyTypeSecret      = "secret"

	legacyAnon        = "anon"
	legacyServiceRole = "service_role"
)

// APIKeys are a project's keys, sorted into the two things an application
// uses them as. A field is the zero value when the project has no such key.
type APIKeys struct {
	// Anon and ServiceRole are the legacy pair, which are signed tokens.
	Anon        secrets.Value
	ServiceRole secrets.Value
	// Publishable and Secret are the newer pair, which are opaque strings.
	Publishable secrets.Value
	Secret      secrets.Value
}

// public is the key a browser may hold, in the form asked for first.
func (k APIKeys) public(preferNewer bool) secrets.Value {
	return firstSet(preferNewer, k.Publishable, k.Anon)
}

// private is the key that bypasses row level security.
func (k APIKeys) private(preferNewer bool) secrets.Value {
	return firstSet(preferNewer, k.Secret, k.ServiceRole)
}

func firstSet(preferNewer bool, newer, legacy secrets.Value) secrets.Value {
	if preferNewer {
		if !newer.IsZero() {
			return newer
		}
		return legacy
	}
	if !legacy.IsZero() {
		return legacy
	}
	return newer
}

// Pooler is one entry of a branch's pooler configuration.
type Pooler struct {
	Identifier   string `json:"identifier"`
	DatabaseType string `json:"database_type"`
	DBUser       string `json:"db_user"`
	DBHost       string `json:"db_host"`
	DBPort       int    `json:"db_port"`
	DBName       string `json:"db_name"`
	PoolMode     string `json:"pool_mode"`
	// ConnectionString is read for its shape and never handed out. Supabase
	// returns it with the literal text [YOUR-PASSWORD] where the password
	// belongs, so a provider that passed it through would declare pooled
	// endpoints and hand out a string that cannot connect. The usable string is
	// assembled from the fields above plus the password from Detail.
	ConnectionString string `json:"connection_string"`
}

// APIError is a non-2xx response, carrying enough to tell a missing resource
// apart from a rejected one without matching on prose.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("supabase: %d: %s", e.Status, e.Message)
}

// NotFound reports whether an error is Supabase saying the thing is not there.
// Used by every destroy, because destroying something already gone has to
// succeed: teardown retries.
func NotFound(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.Status == http.StatusNotFound
}

// Conflict reports whether an error is Supabase refusing to create a second
// branch with a name that is taken.
//
// It is the outcome of the race this provider's idempotency check cannot close:
// two callers look, both see nothing, both create. Supabase answers the loser
// with 409, which is the right answer and the reason a second branch is never
// made.
func Conflict(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.Status == http.StatusConflict
}

// Unauthorized reports whether Supabase rejected the token itself.
//
// 401 alone, and the boundary was measured against the real API rather than
// reasoned about. A token that is not a real one, a token that is well formed
// and revoked, and no Authorization header at all all answer 401, the first of
// them with "JWT could not be decoded" rather than "Unauthorized". A token that
// is valid but cannot see the project answers 404. So there is no observed case
// where Supabase says 403, and folding one in here would attach the advice
// "your token was rejected" to a refusal that has nothing to do with the token.
func Unauthorized(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.Status == http.StatusUnauthorized
}

// rejectedToken says what to do about a token Supabase will not accept.
//
// This is the commonest way this provider fails on a first run, and a bare
// "supabase: 401: Unauthorized" from whichever request happened to go first
// tells somebody nothing about which of the two things is wrong or where to fix
// it. Every request goes through do, so the advice arrives the same way
// wherever the rejection is noticed.
//
// The APIError is kept wrapped: NotFound, Conflict and Unauthorized all read
// through errors.As, and a caller that stops being able to ask what the status
// was would be a worse error for a better message.
func rejectedToken(err error) error {
	return fmt.Errorf(
		"db.supabase: Supabase rejected the access token, so it is revoked, expired, "+
			"or not the one this project expects; issue a new one at "+
			"supabase.com/dashboard/account/tokens and put it in SUPABASE_ACCESS_TOKEN "+
			"or whichever variable database.api_key_env names: %w", err)
}

// persistentRefusal reports whether a delete was refused because the branch is
// still marked persistent.
//
// Matched on the status and the prose together. The status alone is too broad,
// since 422 is Supabase's general refusal, and the prose alone would break the
// moment somebody rewords a message. Getting this wrong in the safe direction
// costs one wasted PATCH; getting it wrong in the unsafe direction leaks a
// branch that bills by the hour.
func persistentRefusal(err error) bool {
	var api *APIError
	if !errors.As(err, &api) || api.Status != http.StatusUnprocessableEntity {
		return false
	}
	return strings.Contains(strings.ToLower(api.Message), "persistent")
}

// branchAlreadyGone is a sentinel error returned by clearPersistenceIfNeeded when
// the PATCH returns 404, meaning the branch was already deleted. It is not a
// real error - the caller should treat it as success and not attempt a DELETE.
type branchAlreadyGone struct{}

func (branchAlreadyGone) Error() string { return "branch already gone" }

// clearPersistenceIfNeeded attempts to clear the persistence flag on a branch.
// It returns nil if the PATCH succeeded, branchAlreadyGone{} if the branch was
// already gone (PATCH returned 404), or an error if the PATCH failed for any
// other reason. The error is wrapped with context about which branch and
// operation.
func (c *Client) clearPersistenceIfNeeded(ctx context.Context, id string) error {
	err := c.setPersistent(ctx, id, false)
	if err == nil {
		return nil
	}
	if NotFound(err) {
		// The branch was already deleted by someone else between our read and this PATCH.
		return branchAlreadyGone{}
	}
	return fmt.Errorf("supabase: clear persistence before deleting branch %s: %w", id, err)
}

func (c *Client) base() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return DefaultBaseURL
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return airgap.Client(airgap.SiteSupabase, 60*time.Second)
}

func (c *Client) sleep(ctx context.Context, d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) pollInterval() time.Duration {
	if c.PollInterval > 0 {
		return c.PollInterval
	}
	return time.Second
}

// firstPollWait is the shortest wait between two polls of a branch that is
// still coming up. A branch that is a moment from healthy should not cost a
// full poll interval of idle time on every create, so the waits start here and
// double.
const firstPollWait = 100 * time.Millisecond

// pollBackoff is the wait before poll number attempt, counting from zero. It
// starts at the smaller of firstPollWait and the poll interval, doubles on each
// poll, and never exceeds the poll interval. With the default one second
// interval the waits are 100ms, 200ms, 400ms, 800ms and then 1s.
func (c *Client) pollBackoff(attempt int) time.Duration {
	ceiling := c.pollInterval()
	d := firstPollWait
	if d > ceiling {
		d = ceiling
	}
	for i := 0; i < attempt && d < ceiling; i++ {
		d *= 2
	}
	if d > ceiling {
		d = ceiling
	}
	return d
}

func (c *Client) pollTimeout() time.Duration {
	if c.PollTimeout > 0 {
		return c.PollTimeout
	}
	return 5 * time.Minute
}

const defaultRetries = 4

func (c *Client) retries() int {
	if c.Retries > 0 {
		return c.Retries
	}
	return defaultRetries
}

// do performs a request, retrying the ones that are safe to retry.
//
// GET, DELETE and PATCH are retried; POST is not. That asymmetry is the whole
// point. A create that timed out may have reached Supabase, and sending it
// again would make a second branch, which is exactly the orphan this provider
// exists to avoid. Idempotency for creates lives in the caller instead, which
// looks for an existing branch by name before making one.
//
// PATCH is on the retried side because every PATCH this client sends assigns a
// fixed value to a field: a name, or persistent false. Sending it twice reaches
// the same state as sending it once. That is a property of these calls and not
// of the verb, so it is asserted here rather than assumed.
//
// What counts as worth retrying: a transport failure, because a DNS blip or a
// reset connection says nothing about the request; 429, because Supabase is
// asking; and 5xx, because it is Supabase's side.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	// A branch URL built from an empty id is GET /v1/branches/, which Supabase
	// answers 404 Cannot GET, and a PATCH or DELETE of it would be worse. It was
	// what the personas step sent, from a caller that never knew the id.
	if emptyBranchID(path) {
		return aferrors.Coded(aferrors.AFDB049, "action", strings.ToLower(method))
	}
	attempts := 1
	switch method {
	case http.MethodGet, http.MethodDelete, http.MethodPatch:
		attempts = c.retries()
	}

	var last error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			backoff := c.pollInterval() << (attempt - 1)
			if err := c.sleep(ctx, backoff); err != nil {
				return err
			}
		}
		err := c.attempt(ctx, method, path, body, out)
		if err == nil {
			return nil
		}
		if Unauthorized(err) {
			return rejectedToken(err)
		}
		if !worthRetrying(err) {
			return err
		}
		last = err
	}
	return last
}

// worthRetrying reports whether an error says nothing about whether the request
// would fail again.
func worthRetrying(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var api *APIError
	if errors.As(err, &api) {
		return api.Status == http.StatusTooManyRequests || api.Status >= 500
	}
	// Anything that is not an answer from Supabase is a transport failure: a
	// name that did not resolve, a connection that was reset, a TLS handshake
	// that timed out. None of those is a verdict on the request.
	var syntax *json.SyntaxError
	return !errors.As(err, &syntax)
}

func (c *Client) attempt(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("supabase: encode request: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.base()+path, reader)
	if err != nil {
		return fmt.Errorf("supabase: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Key.Reveal())
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		// The URL is in the error and the token is not, because the token is in
		// a header. Worth keeping that way.
		return fmt.Errorf("supabase: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	payload, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("supabase: read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		api := &APIError{Status: resp.StatusCode, Message: strings.TrimSpace(string(payload))}
		var structured struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(payload, &structured) == nil && structured.Message != "" {
			api.Message = structured.Message
		}
		return api
	}

	if out == nil {
		return nil
	}
	// A 2xx with no body at all is a success, and decoding it as JSON is how
	// "destroying something already gone succeeds" stops being true. This bit
	// the Neon provider first; it is here because the same shape of API makes
	// the same shape of mistake available.
	if len(bytes.TrimSpace(payload)) == 0 {
		return nil
	}
	if err := json.Unmarshal(payload, out); err != nil {
		return fmt.Errorf("supabase: decode %s %s: %w", method, path, err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Branches
// ---------------------------------------------------------------------------

// CreateBranchRequest describes a branch to create.
type CreateBranchRequest struct {
	Name string
	// Region and InstanceSize default to the parent project's when empty.
	Region       string
	InstanceSize string
	// PostgresEngine is the major version, as Supabase spells it: "15" or "17".
	PostgresEngine string
	// Annotation is the metadata to attach, carried in git_branch.
	Annotation annotation
}

type createBranchBody struct {
	BranchName     string `json:"branch_name"`
	Region         string `json:"region,omitempty"`
	InstanceSize   string `json:"desired_instance_size,omitempty"`
	PostgresEngine string `json:"postgres_engine,omitempty"`
	GitBranch      string `json:"git_branch,omitempty"`
	// Persistent is always true. An ephemeral preview branch is auto paused
	// after inactivity and auto deleted when its pull request closes; an
	// environment has no pull request, and a paused branch is an environment
	// whose database silently stops answering.
	Persistent bool `json:"persistent"`
	// WithData is always false, and this is a masking guarantee rather than a
	// default. The parent of a branch is the customer's PRODUCTION project, so
	// asking Supabase to carry its data across would put unmasked production
	// into an environment and walk straight around the verification this
	// product exists to enforce. Everything a branch holds arrives from a
	// golden that has been masked and scanned.
	WithData bool `json:"with_data"`
}

// CreateBranch creates a branch. It does not wait; WaitReady does that.
func (c *Client) CreateBranch(ctx context.Context, req CreateBranchRequest) (Branch, error) {
	body := createBranchBody{
		BranchName:     req.Name,
		Region:         req.Region,
		InstanceSize:   req.InstanceSize,
		PostgresEngine: req.PostgresEngine,
		GitBranch:      req.Annotation.String(),
		Persistent:     true,
		WithData:       false,
	}
	var out Branch
	if err := c.do(ctx, http.MethodPost, "/projects/"+c.ProjectRef+"/branches", body, &out); err != nil {
		return Branch{}, err
	}
	// A 201 is not proof that a branch was made. On a project that had never
	// had a branch, Supabase answered this request with the project's own
	// default branch, is_default set and project_ref the parent's, carrying
	// the name that was asked for, and created no preview project. The caller
	// took the row as its golden candidate, dialed production's database, and
	// sent a delete for the row when that failed.
	//
	// Refused rather than retried. The published description of this endpoint
	// (api.supabase.com/api/v1-json, read 2026-12-10) says only "Creates a
	// database branch from the specified project" and that 201 carries a
	// branch. It says nothing about a first call answering with the default
	// branch, or about the next call making the preview branch, so a second
	// POST from here would be a guess made against somebody's production
	// project. The operator is told to run the command again instead.
	if c.isParent(out) {
		return Branch{}, aferrors.Coded(aferrors.AFDB047, "name", req.Name, "project", c.ProjectRef)
	}
	return out, nil
}

// ListBranches returns every branch of the project, including the default one
// that stands for production. Callers filter with Branch.IsOurs.
func (c *Client) ListBranches(ctx context.Context) ([]Branch, error) {
	var out []Branch
	if err := c.do(ctx, http.MethodGet, "/projects/"+c.ProjectRef+"/branches", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// rawDetail reads a branch's detail and hands it back whatever it is. Only
// the two guards call it, because they are the ones deciding what it is.
func (c *Client) rawDetail(ctx context.Context, id string) (Detail, error) {
	var out Detail
	if err := c.do(ctx, http.MethodGet, "/branches/"+url.PathEscape(id), nil, &out); err != nil {
		return Detail{}, err
	}
	return out, nil
}

// GetDetail reads a branch's own project reference, status and credentials.
//
// It refuses a detail whose reference is the configured project. That detail
// is production's: its host is production's database. Every path that turns a
// branch into something to connect to reads the host and password here, the
// wait for a new branch, the connection string, the fill, the health check,
// so refusing here is what keeps any of them from holding production's.
func (c *Client) GetDetail(ctx context.Context, id string) (Detail, error) {
	// The path takes a project reference where a branch id goes, and the
	// configured one names production directly, so it is refused unsent.
	if id == c.ProjectRef {
		return Detail{}, aferrors.Coded(aferrors.AFDB048, "branch", id, "project", c.ProjectRef, "action", "read the connection details of")
	}
	detail, err := c.rawDetail(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	if detail.Ref != "" && detail.Ref == c.ProjectRef {
		return Detail{}, aferrors.Coded(aferrors.AFDB048, "branch", id, "project", c.ProjectRef, "action", "read the connection details of")
	}
	return detail, nil
}

// GetAPIKeys reads the API keys of one project, by the project's own
// reference. For a branch that is Detail.Ref and never the branch's id: the
// keys endpoint is addressed by project, and a branch id there is not found.
//
// reveal=true is not optional. Without it Supabase returns a secret key with
// most of its characters replaced by a mask, which is a string of the right
// length that authenticates nothing, and an application handed one fails on
// its first privileged call with an error about a key nobody can see is wrong.
// So a key that still arrives masked is treated as a key this token may not
// read, and dropped here, rather than passed on.
func (c *Client) GetAPIKeys(ctx context.Context, ref string) (APIKeys, error) {
	var entries []APIKey
	path := "/projects/" + url.PathEscape(ref) + "/api-keys?reveal=true"
	if err := c.do(ctx, http.MethodGet, path, nil, &entries); err != nil {
		return APIKeys{}, err
	}
	return sortAPIKeys(entries), nil
}

// sortAPIKeys files each entry under what it is.
//
// By type, because the name of a newer key is the project's to choose. A
// legacy entry is told apart by name, which for those two is fixed, and an
// entry with no type at all is a legacy one from before the field existed.
// Where a project has several keys of one newer kind, the one named default
// wins and otherwise the first listed, so the choice does not move between
// two calls.
func sortAPIKeys(entries []APIKey) APIKeys {
	var out APIKeys
	take := func(slot *secrets.Value, e APIKey) {
		if slot.IsZero() || e.Name == "default" {
			*slot = e.Key
		}
	}
	for _, e := range entries {
		if e.Key.IsZero() || masked(e.Key) {
			continue
		}
		switch e.Type {
		case keyTypePublishable:
			take(&out.Publishable, e)
		case keyTypeSecret:
			take(&out.Secret, e)
		case keyTypeLegacy, "":
			switch e.Name {
			case legacyAnon:
				out.Anon = e.Key
			case legacyServiceRole:
				out.ServiceRole = e.Key
			}
		}
	}
	return out
}

// masked reports whether a key came back with characters hidden. A real key of
// either kind is printable ASCII throughout, and the mask is not.
func masked(key secrets.Value) bool {
	for _, r := range key.Reveal() {
		if r < 0x21 || r > 0x7e {
			return true
		}
	}
	return false
}

// refuseParent says whether a write addressed by branch id would land on the
// project environments are branched from, and it is asked before every one.
//
// A branch id proves nothing about what it names. An id arrives from a create
// response, from a listing, or from a journal written by an earlier run, and
// the one that mattered arrived from a create: Supabase answered with the
// default branch, and the cleanup sent DELETE and the PATCH that clears
// persistence at production's own row. So a write does not rely on where its
// id came from. It reads what the id names, and sends nothing when that is
// production or when it cannot tell.
func (c *Client) refuseParent(ctx context.Context, id, action string) error {
	// A project reference is accepted where a branch id goes.
	if id == c.ProjectRef {
		return aferrors.Coded(aferrors.AFDB048, "branch", id, "project", c.ProjectRef, "action", action)
	}
	detail, err := c.rawDetail(ctx, id)
	if err == nil {
		if detail.Ref != "" && detail.Ref == c.ProjectRef {
			return aferrors.Coded(aferrors.AFDB048, "branch", id, "project", c.ProjectRef, "action", action)
		}
		return nil
	}
	// Not found is not an answer to this question. A branch created seconds
	// ago can answer 404 on its detail while the listing already has it, and
	// the row in the incident was seconds old. The listing carries both signs,
	// so it decides. A branch in neither place is gone, and the delete that
	// follows is the ordinary delete of something already gone.
	if NotFound(err) {
		branches, lerr := c.ListBranches(ctx)
		if lerr != nil {
			return lerr
		}
		for _, b := range branches {
			if b.ID == id && c.isParent(b) {
				return aferrors.Coded(aferrors.AFDB048, "branch", id, "project", c.ProjectRef, "action", action)
			}
		}
		return nil
	}
	// Anything else leaves the question open, and an open question is not
	// permission to delete.
	return err
}

// Rename gives a branch a new name, which is how a candidate becomes a golden.
// The default branch is refused: renaming it to a golden's name would publish
// production as a masked, verified copy of itself.
func (c *Client) Rename(ctx context.Context, id, name string) error {
	if err := c.refuseParent(ctx, id, "rename"); err != nil {
		return err
	}
	body := map[string]string{"branch_name": name}
	return c.do(ctx, http.MethodPatch, "/branches/"+url.PathEscape(id), body, nil)
}

// setPersistent is the PATCH alone. DeleteBranch has already asked what the
// id names by the time it clears persistence, and does not ask twice.
func (c *Client) setPersistent(ctx context.Context, id string, persistent bool) error {
	body := map[string]bool{"persistent": persistent}
	return c.do(ctx, http.MethodPatch, "/branches/"+url.PathEscape(id), body, nil)
}

// SetPersistent marks a branch persistent or ephemeral. The default branch is
// refused, because clearing persistence is the first half of deleting it.
func (c *Client) SetPersistent(ctx context.Context, id string, persistent bool) error {
	if err := c.refuseParent(ctx, id, "change the persistence of"); err != nil {
		return err
	}
	return c.setPersistent(ctx, id, persistent)
}

// SetAnnotation writes the annotation a branch carries in its git_branch field,
// which is how a found branch is handed to the owner that is resetting it. The
// default branch is refused, because its git_branch is production's own.
func (c *Client) SetAnnotation(ctx context.Context, id string, a annotation) error {
	if err := c.refuseParent(ctx, id, "change the annotation of"); err != nil {
		return err
	}
	body := map[string]string{"git_branch": a.String()}
	return c.do(ctx, http.MethodPatch, "/branches/"+url.PathEscape(id), body, nil)
}

// DeleteBranch removes a branch. Deleting one that is already gone succeeds.
//
// The order is: refuseParent (read), then PATCH persistent=false, then DELETE.
// Every branch this provider makes is persistent, so asking first is one call
// fewer than the refuse-then-retry path and it makes the order the same
// everywhere. A PATCH answering 404 means the branch is already gone: return
// nil without a DELETE.
//
// The existing reactive path is kept as a fallback: if the DELETE still answers
// the persistent 422 (a race, a branch made persistent again), PATCH once more
// and DELETE once more, exactly once, no loop. A DELETE answering 404 is
// success. Any other PATCH failure is returned wrapped as it is today
// ("supabase: clear persistence before deleting branch %s: %w").
//
// Before any write, one read of what the id names. The project's own default
// branch is refused and neither call is sent, which costs every delete a
// request and is the difference between a failed refresh and a delete
// addressed to production.
func (c *Client) DeleteBranch(ctx context.Context, id string) error {
	if err := c.refuseParent(ctx, id, "delete"); err != nil {
		return err
	}

	// First, clear persistence. Every branch this provider creates is persistent,
	// so asking first avoids a wasted DELETE that would answer 422.
	if err := c.clearPersistenceIfNeeded(ctx, id); err != nil {
		// If the branch was already gone (404 from PATCH), return success.
		var gone branchAlreadyGone
		if errors.As(err, &gone) {
			return nil
		}
		return err
	}

	// Now try to delete.
	err := c.do(ctx, http.MethodDelete, "/branches/"+url.PathEscape(id), nil, nil)
	if err == nil || NotFound(err) {
		return nil
	}

	// Fallback: if the DELETE still says persistent (a race, or the branch was
	// made persistent again), try the PATCH+DELETE sequence once more, exactly
	// once, no loop.
	if !persistentRefusal(err) {
		return err
	}

	if clearErr := c.clearPersistenceIfNeeded(ctx, id); clearErr != nil {
		var gone branchAlreadyGone
		if errors.As(clearErr, &gone) {
			return nil
		}
		return clearErr
	}
	err = c.do(ctx, http.MethodDelete, "/branches/"+url.PathEscape(id), nil, nil)
	if err == nil || NotFound(err) {
		return nil
	}
	return err
}

// WaitNamed waits until a branch with this name appears in the project's
// listing.
//
// Renaming a branch answers 200 with the new name and the LISTING can still
// carry the old one for a few seconds. That gap is not cosmetic: publishing a
// golden is a rename, and a caller that looks a moment later finds a candidate
// where a golden should be, which this provider reports as AF-MSK-001, "has no
// valid verification attestation". The golden was verified. The listing had not
// caught up, and the operator would have been told their masking failed.
//
// Bounded tightly and separately from PollTimeout, because this is a cache
// catching up rather than a project being provisioned. If it has not happened
// in a minute, something else is wrong and waiting five more will not fix it.
//
// Only a branch of ours counts. The default branch can carry any name, and
// one carrying the awaited name is not a golden that has been published.
func (c *Client) WaitNamed(ctx context.Context, name string) error {
	deadline := time.Now().Add(c.visibleTimeout())
	for attempt := 0; ; attempt++ {
		branches, err := c.ownBranches(ctx)
		if err != nil {
			return err
		}
		for _, b := range branches {
			if b.Name == name {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf(
				"supabase: branch %s did not appear in the project's branch listing within %s",
				name, c.visibleTimeout())
		}
		if err := c.sleep(ctx, c.pollBackoff(attempt)); err != nil {
			return err
		}
	}
}

// defaultVisibleTimeout bounds waiting for a read to catch up with a write that
// has already been acknowledged.
const defaultVisibleTimeout = 60 * time.Second

func (c *Client) visibleTimeout() time.Duration {
	if c.VisibleTimeout > 0 {
		return c.VisibleTimeout
	}
	return defaultVisibleTimeout
}

// PoolerConfig returns the pooler entries for a branch's own project.
func (c *Client) PoolerConfig(ctx context.Context, ref string) ([]Pooler, error) {
	var out []Pooler
	err := c.do(ctx, http.MethodGet, "/projects/"+url.PathEscape(ref)+"/config/database/pooler", nil, &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// WaitReady polls until a branch's project reports itself healthy.
//
// Reporting healthy is necessary and not sufficient: it says the project exists
// and is running, not that Postgres will answer a query. The caller follows this
// with a real query, which is what actually decides. Both are needed, because
// waiting only on the query would hide a branch that failed to provision behind
// a connection timeout.
func (c *Client) WaitReady(ctx context.Context, id string) (Detail, error) {
	start := time.Now()
	deadline := start.Add(c.pollTimeout())
	var last Detail
	for attempt := 0; ; attempt++ {
		detail, err := c.GetDetail(ctx, id)
		if err != nil {
			// A branch that was created seconds ago is not always readable
			// yet. Creating one answers 201 with an identifier, and asking for
			// that identifier can answer 404 for the next few seconds, which is
			// the write being acknowledged before it is readable rather than
			// anything being wrong.
			//
			// Tolerated only for a short grace period rather than until the
			// provisioning deadline, so that asking about a branch which really
			// is gone still fails in seconds instead of hanging for minutes.
			if NotFound(err) && time.Since(start) < c.visibleTimeout() {
				if err := c.sleep(ctx, c.pollBackoff(attempt)); err != nil {
					return Detail{}, err
				}
				continue
			}
			return Detail{}, err
		}
		last = detail
		switch detail.Status {
		case "ACTIVE_HEALTHY":
			return detail, nil
		case "INIT_FAILED", "RESTORE_FAILED", "PAUSE_FAILED", "REMOVED":
			return detail, fmt.Errorf(
				"supabase: branch %s reached %s and will not come up", id, detail.Status)
		}
		if time.Now().After(deadline) {
			return last, fmt.Errorf("supabase: branch %s was still %s after %s",
				id, last.Status, c.pollTimeout())
		}
		if err := c.sleep(ctx, c.pollBackoff(attempt)); err != nil {
			return last, err
		}
	}
}

// WaitMigrationsDone waits until Supabase has stopped writing to a branch.
//
// Supabase replays the project's recorded migrations into a new branch in the
// background after the create answers 201, and the listing's status field is
// the only signal about that replay. CREATING_PROJECT and RUNNING_MIGRATIONS
// mean it is still writing. MIGRATIONS_PASSED and MIGRATIONS_FAILED mean it has
// finished.
//
// FUNCTIONS_DEPLOYED, FUNCTIONS_FAILED and an empty status do NOT mean that. A
// real run showed a branch reach FUNCTIONS_DEPLOYED and report
// MIGRATIONS_FAILED ten seconds later, the replay still creating objects in
// between, which recreated public.claim_free after the branch had been emptied
// (function "claim_free" already exists, intermittently, because it depended on
// how long the replay took). So those statuses count only once they have held
// unchanged for MigrationQuiet, and any other status resets the count. The field
// is deprecated and may vanish, so an absent status is treated the same way
// rather than blocking for ever.
//
// A branch missing from the listing after having been seen once is gone, not
// hidden between polls: that is an error. Missing on the first poll keeps
// polling until the timeout, because listings lag a write.
func (c *Client) WaitMigrationsDone(ctx context.Context, id string) error {
	deadline := time.Now().Add(c.pollTimeout())
	quiet := c.MigrationQuiet
	if quiet <= 0 {
		quiet = 45 * time.Second
	}
	needed := int(quiet / c.pollInterval())
	if needed < 1 {
		needed = 1
	}
	var seen bool
	var status string
	held := 0
	for {
		branches, err := c.ownBranches(ctx)
		if err != nil {
			return err
		}
		found := false
		for _, b := range branches {
			if b.ID != id {
				continue
			}
			found = true
			seen = true
			switch b.Status {
			case "MIGRATIONS_PASSED":
				return nil
			case "MIGRATIONS_FAILED":
				// Supabase's own word for a failed replay is alarming next to an
				// ok verdict, so say once, here where the status is read, what it
				// means. The wait returns right after, so the line prints once.
				c.say("Supabase lists this branch as MIGRATIONS_FAILED. That is expected: it replays your project's migrations on a new branch and the replay fails, then Antifailure empties the branch and fills it from the golden. Nothing here needs fixing.")
				return nil
			case "FUNCTIONS_DEPLOYED", "FUNCTIONS_FAILED", "":
				if b.Status == status {
					held++
				} else {
					held = 1
				}
				if held >= needed {
					return nil
				}
			}
			status = b.Status
		}
		if !found && seen {
			return fmt.Errorf("supabase: branch %s disappeared while its migrations ran", id)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("supabase: branch %s was still %s after %s, so Supabase is still writing to it",
				id, status, c.pollTimeout())
		}
		if err := c.sleep(ctx, c.pollInterval()); err != nil {
			return err
		}
	}
}

// emptyBranchID reports whether path addresses a single branch and names none:
// "/branches/" with nothing after it, or "/branches//...".
func emptyBranchID(path string) bool {
	const marker = "/branches/"
	i := strings.Index(path, marker)
	if i < 0 {
		return false
	}
	rest := path[i+len(marker):]
	return rest == "" || strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "?")
}
