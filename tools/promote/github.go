package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxPages stops a listing that never ends. A repository with this many
// releases is a repository that needs a different tool, and the honest answer
// is to stop, not to keep paging.
const maxPages = 500

// Release is the part of a GitHub release this command reads.
type Release struct {
	ID         int64     `json:"id"`
	Tag        string    `json:"tag_name"`
	Draft      bool      `json:"draft"`
	Prerelease bool      `json:"prerelease"`
	CreatedAt  time.Time `json:"created_at"`
}

// gitRef is the object a git ref or tag object points at. Both endpoints use
// the same shape, which is why one type reads both.
type gitRef struct {
	Object struct {
		SHA  string `json:"sha"`
		Type string `json:"type"`
	} `json:"object"`
}

// apiError is any answer outside the 2xx range. The status is kept as a
// number so callers can decide that a 404 is an answer rather than a failure.
type apiError struct {
	Method string
	Path   string
	Status int
	Body   string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("GitHub answered %d to %s %s: %s", e.Status, e.Method, e.Path, e.Body)
}

func isStatus(err error, status int) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.Status == status
}

// gh is the small slice of the GitHub REST API this command uses. It is plain
// net/http on purpose: the tools module should not need the gh CLI, and the
// tests point base at a fake server.
type gh struct {
	base  string
	repo  string
	token string
	http  *http.Client
}

// do sends one request. in is marshalled as JSON when set, and out receives the
// decoded answer when set. A body that does not decode is an error, because
// acting on a half-read answer is how a promotion goes wrong.
func (c *gh) do(method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Authorization", "Bearer "+c.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &apiError{Method: method, Path: path, Status: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("reading the answer to %s %s: %w", method, path, err)
		}
	}
	return nil
}

// escapeRef escapes a git ref name for a URL path while keeping its slashes.
// A tag named keep/<id> must reach GitHub as keep/<id>, not keep%2F<id>.
func escapeRef(name string) string {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// latestRelease reads the release the latest pointer names. A 404 means there
// is no latest yet, which is an answer and not an error.
func (c *gh) latestRelease() (*Release, error) {
	var r Release
	err := c.do("GET", "/repos/"+c.repo+"/releases/latest", nil, &r)
	if isStatus(err, http.StatusNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// releaseByTag finds a release by its tag, drafts included. A missing release
// is reported as nil, not as an error, so the caller can say which tag is
// missing.
func (c *gh) releaseByTag(tag string) (*Release, error) {
	var r Release
	err := c.do("GET", "/repos/"+c.repo+"/releases/tags/"+escapeRef(tag), nil, &r)
	if isStatus(err, http.StatusNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// commitOf resolves the commit a tag points at. An annotated tag points at a
// tag object, which points at the commit, so that case takes a second read.
// Anything that is not a commit at the end is an error.
func (c *gh) commitOf(tag string) (string, error) {
	var ref gitRef
	if err := c.do("GET", "/repos/"+c.repo+"/git/ref/tags/"+escapeRef(tag), nil, &ref); err != nil {
		return "", fmt.Errorf("reading tag %s: %w", tag, err)
	}
	switch ref.Object.Type {
	case "commit":
		return ref.Object.SHA, nil
	case "tag":
		var obj gitRef
		if err := c.do("GET", "/repos/"+c.repo+"/git/tags/"+ref.Object.SHA, nil, &obj); err != nil {
			return "", fmt.Errorf("reading the annotated tag object behind %s: %w", tag, err)
		}
		if obj.Object.Type != "commit" {
			return "", fmt.Errorf("tag %s points at a %s through an annotated tag, not a commit", tag, obj.Object.Type)
		}
		return obj.Object.SHA, nil
	default:
		return "", fmt.Errorf("tag %s points at a %q, not a commit", tag, ref.Object.Type)
	}
}

// currentLatest reads the latest release and the commit its tag names. Nil
// means there is no latest release at all.
func (c *gh) currentLatest() (*Latest, error) {
	rel, err := c.latestRelease()
	if err != nil || rel == nil {
		return nil, err
	}
	sha, err := c.commitOf(rel.Tag)
	if err != nil {
		return nil, err
	}
	return &Latest{ReleaseID: rel.ID, Tag: rel.Tag, SHA: sha}, nil
}

// relation asks GitHub how head sits against base. The answer is one of ahead,
// behind, identical or diverged, and is passed to Decide unchanged.
func (c *gh) relation(base, head string) (string, error) {
	var cmp struct {
		Status string `json:"status"`
	}
	if err := c.do("GET", "/repos/"+c.repo+"/compare/"+base+"..."+head, nil, &cmp); err != nil {
		return "", err
	}
	return cmp.Status, nil
}

// publish makes a release the latest one, and takes it out of draft and
// prerelease. The string "true" is what the API expects for make_latest.
func (c *gh) publish(id int64) error {
	return c.do("PATCH", fmt.Sprintf("/repos/%s/releases/%d", c.repo, id), map[string]any{
		"make_latest": "true",
		"prerelease":  false,
		"draft":       false,
	}, nil)
}

// moveTag points a git tag at sha. It updates the tag when it exists, and
// creates it when it does not. GitHub answers a missing ref with 404 on some
// paths and 422 on others, so both mean "create it". A 422 that is about
// something else falls through to the create, which fails with its own message
// and writes nothing new.
func (c *gh) moveTag(name, sha string) error {
	err := c.do("PATCH", "/repos/"+c.repo+"/git/refs/tags/"+escapeRef(name), map[string]any{
		"sha":   sha,
		"force": true,
	}, nil)
	if err == nil {
		return nil
	}
	if !isStatus(err, http.StatusNotFound) && !isStatus(err, http.StatusUnprocessableEntity) {
		return err
	}
	return c.do("POST", "/repos/"+c.repo+"/git/refs", map[string]any{
		"ref": "refs/tags/" + name,
		"sha": sha,
	}, nil)
}

// tagExists reports whether a git tag is there. Any answer other than 200 or
// 404 is an error, because a pin check that cannot tell yes from no must not
// be read as no.
func (c *gh) tagExists(name string) (bool, error) {
	var ref gitRef
	err := c.do("GET", "/repos/"+c.repo+"/git/ref/tags/"+escapeRef(name), nil, &ref)
	if isStatus(err, http.StatusNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// listReleases reads every release by walking pages until one comes back
// empty. It does not stop on a short page, because the API is allowed to return
// fewer than per_page rows and an early stop would silently miss old builds.
func (c *gh) listReleases() ([]Release, error) {
	var all []Release
	for page := 1; page <= maxPages; page++ {
		var batch []Release
		path := fmt.Sprintf("/repos/%s/releases?per_page=100&page=%d", c.repo, page)
		if err := c.do("GET", path, nil, &batch); err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			return all, nil
		}
		all = append(all, batch...)
	}
	return nil, fmt.Errorf("the release list ran past %d pages, which is more than this command will walk", maxPages)
}

// deleteRelease removes a release and then its tag. A tag that is already gone
// is fine, and that is what makes a second run of prune harmless.
func (c *gh) deleteRelease(r Release) error {
	if err := c.do("DELETE", fmt.Sprintf("/repos/%s/releases/%d", c.repo, r.ID), nil, nil); err != nil {
		return err
	}
	err := c.do("DELETE", "/repos/"+c.repo+"/git/refs/tags/"+escapeRef(r.Tag), nil, nil)
	if err != nil && !isStatus(err, http.StatusNotFound) {
		return err
	}
	return nil
}

// defaultHTTP is the client every live call uses. The timeout keeps a stuck
// connection from holding a promotion open, and a timed out write is reported
// as an error rather than retried silently.
func defaultHTTP() *http.Client {
	return &http.Client{Timeout: 60 * time.Second}
}
