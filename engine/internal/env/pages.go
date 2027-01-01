package env

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/urlshape"
)

// PageVisits lasts for one check. Session headers never enter a result,
// an artifact, or the environment of a child process.
type PageVisits struct {
	mu        sync.Mutex
	pages     map[pageKey]http.Header
	signIn    []string
	base      string
	workflows []WorkflowResult
	release   func() []Leftover
}

type pageKey struct{ origin, workflow, path string }

// Release removes the shared base after both checks have finished.
func (v *PageVisits) Release() []Leftover {
	if v.release == nil {
		return nil
	}
	closeBase := v.release
	v.release = nil
	return closeBase()
}

type visitsKey struct{}

// Record scopes collection to the workflows of this check.
func (v *PageVisits) Record(ctx context.Context) context.Context {
	return context.WithValue(ctx, visitsKey{}, v)
}

// A private pipe instead of stdout, which a caller may keep as evidence.
// Older runners simply leave the pipe empty.
func pagePipe(ctx context.Context, cmd *exec.Cmd, job jobDocument, seen *seenAddresses) func() {
	v, _ := ctx.Value(visitsKey{}).(*PageVisits)
	if len(job.Workflows) == 0 {
		v = nil
	}
	if job.UI == nil && job.Others == nil && len(job.Workflows) == 0 {
		seen = nil
	}
	if v == nil && seen == nil || job.Gate == nil || runtime.GOOS == "windows" {
		return func() {}
	}
	read, write, err := os.Pipe()
	if err != nil {
		return func() {}
	}
	job.Gate.Seen = seen != nil
	if v != nil {
		job.Gate.Pages = job.BaseURL
	}
	cmd.ExtraFiles = []*os.File{write}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = read.Close() }()
		scan := bufio.NewScanner(read)
		for scan.Scan() {
			var page struct {
				Workflow, Path, Cookie string
				SignIn                 []string
				Seen                   *seenAddress
			}
			if json.Unmarshal(scan.Bytes(), &page) != nil {
				continue
			}
			if page.Seen != nil && seen != nil {
				seen.add(*page.Seen)
				continue
			}
			if v == nil || !pagePath(page.Path) {
				continue
			}
			headers := http.Header{}
			if page.Cookie != "" {
				headers.Set("Cookie", page.Cookie)
			}
			v.mu.Lock()
			for _, path := range page.SignIn {
				if !slices.Contains(v.signIn, path) {
					v.signIn = append(v.signIn, path)
				}
			}
			if v.pages == nil {
				v.pages = map[pageKey]http.Header{}
			}
			if len(v.pages) < 512 {
				v.pages[pageKey{job.BaseURL, page.Workflow, page.Path}] = headers
			}
			v.mu.Unlock()
		}
	}()
	return func() {
		_ = write.Close()
		_ = read.SetReadDeadline(time.Now().Add(time.Second))
		<-done
	}
}

var plainPage = regexp.MustCompile(`^/([a-zA-Z0-9._~-]+/)*[a-zA-Z0-9._~-]*$`)
var actionPage = regexp.MustCompile(`(?i)(sign[-_]?up|auth|callback|verify|delete|remove|reset|destroy|unsubscribe|confirm|activate|approve|cancel|checkout|purchase|charge|revoke|send|update|create|toggle|clear|flush|execute|trigger)`)

func accountPath(path string, configured []string) bool {
	normalize := func(s string) string {
		return strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(strings.TrimRight(s, "/")))
	}
	path = normalize(path)
	for _, part := range strings.Split(path, "/") {
		switch part {
		case "login", "signin", "sso", "logout", "signout", "logoff":
			return true
		}
	}
	for _, p := range configured {
		form, _, _ := strings.Cut(p, "?")
		if normalize(form) == path {
			return true
		}
	}
	return false
}

func pagePath(path string) bool {
	return len(path) <= 512 && plainPage.MatchString(path) && !strings.Contains(path, "/.") && !accountPath(path, nil) && !actionPage.MatchString(path) && urlshape.Reduce(path) == path
}

// Intersect actual GET navigations with the pages the runner kept.
// A login, an iframe and a submitted form are not evidence of a readable page.
func (v *PageVisits) shape(origin string, workflows []WorkflowResult) (load.Shape, map[string]http.Header, map[string]http.Header, int) {
	shape := load.Shape{Source: "workflow pages"}
	current, prior := map[string]http.Header{}, map[string]http.Header{}
	seen := map[string]bool{}
	common := map[pageKey]bool{}
	for _, w := range v.workflows {
		for _, path := range w.Visited {
			common[pageKey{v.base, w.Workflow, path}] = true
		}
	}
	for _, w := range workflows {
		for _, path := range w.Visited {
			seen[path] = true
			h, ok := v.pages[pageKey{origin, w.Workflow, path}]
			key := pageKey{v.base, w.Workflow, path}
			if !ok || !pagePath(path) || v.base != "" && (!common[key] || v.pages[key] == nil) {
				continue
			}
			r := load.Route{Method: "GET", Path: path, Weight: 1}
			if current[r.String()] != nil {
				continue
			}
			current[r.String()] = h
			prior[r.String()] = v.pages[key]
			shape.Routes = append(shape.Routes, r)
		}
	}
	return shape, current, prior, len(seen)
}
