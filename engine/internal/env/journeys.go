package env

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"golang.org/x/net/html"
)

// Journey records one extra navigation, not a second verdict on the task.
// Parent is a one-based index, zero for a choice on the original task.
type Journey struct {
	Task        int    `json:"task"`
	Parent      int    `json:"parent"`
	Status      int    `json:"status"`
	Destination string `json:"destination,omitempty"`
}

func viewDigest(path string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(path)))
}

var (
	localCopy = regexp.MustCompile(`^http://127\.0\.0\.1:[1-9][0-9]{0,4}$`)
	startPage = regexp.MustCompile(`^(/[a-z]+(-[a-z]+)*)*/?$`)
	viewName  = regexp.MustCompile(`^[a-z]+(-[a-z]+)*$`)
)

func localJourneys(m *schema.Manifest, base string) bool {
	if !localCopy.MatchString(base) || len(m.Datastores) > 1 ||
		m.Runtime != nil && m.Runtime.Provider != "" && m.Runtime.Provider != schema.RuntimeLocal ||
		m.Database != nil && (m.Database.SourceURLEnv != "" || m.HasPostgres() && m.Database.Provider != "" && m.Database.Provider != schema.DBDocker) {
		return false
	}
	// The loader adds one primary entry even for an empty Docker database.
	if len(m.Datastores) == 1 {
		d := m.Datastores[0]
		if !m.HasPostgres() || d.Name != schema.PrimaryDatastore || d.Engine != "postgres" ||
			d.Provider != string(schema.DBDocker) || d.Stance != schema.StanceGolden || d.SourceURLEnv != "" || d.From != "" {
			return false
		}
	}
	e := egressConfigOf(m)
	if e.Default != "" && e.Default != schema.ModeBlock && e.Default != schema.ModeMock {
		return false
	}
	for _, r := range e.Rules {
		if r.Mode != schema.ModeBlock && r.Mode != schema.ModeMock {
			return false
		}
	}
	return true
}

// A service can keep state in a file even without a database. Only the
// selected, single local service can opt in to making independent copies.
func choiceService(m *schema.Manifest, status *Result) string {
	if m == nil || status == nil {
		return ""
	}
	mode := "local-v1"
	if m.HasPostgres() {
		if m.Database == nil || m.Database.Provider != schema.DBDocker || len(m.Datastores) != 1 {
			return ""
		}
		mode = "postgres-v1"
	} else if len(m.Datastores) != 0 {
		return ""
	} else if len(m.Services) == 0 && len(status.Services) == 0 && status.URL == "" {
		return "none"
	}
	if len(m.Services) != 1 || len(status.Services) != 1 || !localJourneys(m, status.URL) {
		return ""
	}
	name, url := openedService(m, status.Services)
	s := status.Services[0]
	if name == "" || name != m.OpenedService() || url != status.URL || !s.Ready || s.Instances > 1 {
		return ""
	}
	selected := ""
	for _, v := range m.Services[0].Env {
		if v.Name == "AF_CHOICE_COPIES" {
			if selected != "" || v.Value != mode {
				return ""
			}
			selected = mode
		}
	}
	return selected
}

func (o *Orchestrator) driveTasks(ctx context.Context, job runnerJob, alternatives bool) (*TestReport, error) {
	m := o.opts.Manifest
	local := alternatives && localJourneys(m, job.BaseURL)
	safe, _ := o.SafeRoutes()
	for i, w := range job.Workflows {
		job.Workflows[i].Alternatives = local && visitorJourney(m, w)
		job.Workflows[i].DiscoverViews = job.Workflows[i].Alternatives && sectionAllowed(w, safe)
	}
	r, err := o.driveRunner(ctx, job)
	if err == nil && alternatives {
		o.followJourneys(ctx, job.BaseURL, job.Workflows, r)
	}
	return r, err
}

func visitorJourney(m *schema.Manifest, w workflowDoc) bool {
	if len(w.AlternativeControls) > 0 || w.surface != "" && w.surface != string(schema.SurfaceWeb) || len(w.Personas) > 0 || w.OpenOnly ||
		len(w.StartPath) > 80 || !startPage.MatchString(w.StartPath) {
		return false
	}
	if len(m.Personas) == 0 {
		return w.Persona == ""
	}
	for i, p := range m.Personas {
		if w.Persona == p.Name || w.Persona == "" && i == 0 {
			return p.Login == schema.LoginNone
		}
	}
	return false
}

const journeyLimit = 8
const viewCandidateLimit = 32 // Match the browser menu before ranking allowed reads.

// Only a plain navigation label can extend the task start path.
// Never use an address from a document as a request target.
func destination(w workflowDoc, name string) string {
	if len(name) < 3 || len(name) > 40 || !viewName.MatchString(name) {
		return ""
	}
	return strings.TrimSuffix(w.StartPath, "/") + "/" + name
}

func sectionAllowed(w workflowDoc, safe []string) bool {
	prefix := strings.TrimSuffix(w.StartPath, "/")
	return prefix != "" && slices.Contains(safe, "GET "+prefix+"/*")
}

// Preference changes which permitted reads fit the budget, never the
// permission itself. Preserve observation order within each group.
func actorViews(w workflowDoc, personality string, views []string) []string {
	var named, discovered []string
	for _, view := range views {
		if namedView(w, view) {
			named = append(named, view)
		} else {
			discovered = append(discovered, view)
		}
	}
	switch personality {
	case "explorer", "edge_case":
		return append(discovered, named...)
	default:
		return append(named, discovered...)
	}
}

func namedView(w workflowDoc, name string) bool {
	label := strings.ReplaceAll(name, "-", " ")
	words := strings.FieldsFunc(strings.ToLower(w.Description), func(r rune) bool { return r < 'a' || r > 'z' })
	return strings.Contains(" "+strings.Join(words, " ")+" ", " "+label+" ")
}

func (o *Orchestrator) followJourneys(ctx context.Context, base string, workflows []workflowDoc, r *TestReport) {
	safe, unsafe := o.SafeRoutes()
	allowed := map[string]workflowDoc{}
	for _, w := range workflows {
		if w.Alternatives && localJourneys(o.opts.Manifest, base) && visitorJourney(o.opts.Manifest, w) {
			allowed[w.Name] = w
		}
	}
	r.Journeys = nil
	if len(allowed) == 0 && slices.ContainsFunc(workflows, func(w workflowDoc) bool { return visitorJourney(o.opts.Manifest, w) }) {
		r.Notes = append(r.Notes, report.AlternativeViewLimit)
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	seen := map[string]bool{}
	type branch struct {
		path   string
		parent int
		index  int
	}
	var queue []branch
	scheduled := map[*WorkflowResult]int{}
	add := func(index int, parent int, name string) {
		result := &r.Results[index]
		if len(queue) >= journeyLimit {
			return
		}
		w := allowed[result.Workflow]
		if w.MaxSteps > 0 && visitorActions(result.Steps)+scheduled[result] >= w.MaxSteps {
			return
		}
		path := destination(w, name)
		if seen[path] || !pagePath(path) {
			return
		}
		shape := load.Shape{Routes: []load.Route{{Method: "GET", Path: path, Weight: 1}}}
		permitted, _ := shape.Safe(safe, unsafe)
		if len(permitted.Routes) == 0 {
			return
		}
		// An explicit permission for this section also covers a new view
		// only the reply revealed. A project-wide default does not.
		if !namedView(w, name) && (!sectionAllowed(w, safe) || parent == 0 && !w.DiscoverViews) {
			return
		}
		seen[path] = true
		scheduled[result]++
		queue = append(queue, branch{path, parent, index})
	}
	for i := range r.Results {
		result := &r.Results[i]
		for _, u := range result.Visited {
			path, _, _ := strings.Cut(strings.TrimPrefix(u, base), "?")
			seen[path] = true
		}
	}
	candidates := make([][]string, len(r.Results))
	for i := range r.Results {
		result := &r.Results[i]
		choices := result.Alternatives
		result.Alternatives = nil
		if _, ok := allowed[result.Workflow]; !ok || result.Outcome.Verdict != "pass" || len(result.ServerErrors) > 0 {
			continue
		}
		w := allowed[result.Workflow]
		candidates[i] = actorViews(w, result.Personality, choices[:min(len(choices), viewCandidateLimit)])
	}
	// Give each actor a turn before one actor spends the shared budget.
	for more := true; more && len(queue) < journeyLimit; {
		more = false
		for i, views := range candidates {
			before := len(queue)
			for len(views) > 0 && len(queue) == before {
				add(i, 0, views[0])
				views = views[1:]
			}
			candidates[i] = views
			more = more || len(views) > 0
		}
	}
	for i := 0; i < len(queue); i++ {
		b := queue[i]
		result := &r.Results[b.index]
		w := allowed[result.Workflow]
		deadline := start.Add(3 * time.Second)
		if w.MaxMs > 0 {
			remaining := max(0, w.MaxMs-max(0, result.DurationMs))
			deadline = start.Add(time.Duration(min(remaining, 3000)) * time.Millisecond)
		}
		step, stop := context.WithDeadline(ctx, deadline)
		if step.Err() != nil {
			stop()
			continue
		}
		status, children := readView(step, base+b.path, w)
		stop()
		r.Journeys = append(r.Journeys, Journey{b.index + 1, b.parent, status, viewDigest(b.path)})
		if status >= 500 {
			result.ServerErrors = append(result.ServerErrors, ServerError{Page: o.hide(b.path), Status: status, Opened: true})
		}
		if b.parent == 0 {
			for _, name := range actorViews(w, result.Personality, children) {
				add(b.index, i+1, name)
			}
		}
	}
}

// No proxy, cookies, redirects, scripts or subresources. Read only the
// navigation links in the first 64 KiB of a successful HTML response.
func readView(ctx context.Context, address string, w workflowDoc) (int, []string) {
	ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	if ctx.Err() != nil {
		return 0, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, nil
	}
	client := airgap.SameOriginClient(airgap.SiteServiceProbe, 750*time.Millisecond, 0)
	// A copy, because the transport under it is shared with the other probes.
	if shared, ok := client.Transport.(*http.Transport); ok {
		own := shared.Clone()
		own.Proxy, own.DisableKeepAlives, own.DisableCompression = nil, true, true
		own.MaxResponseHeaderBytes = 16384
		client.Transport = own
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.EqualFold(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]), "text/html") {
		return resp.StatusCode, nil
	}
	doc, err := html.Parse(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return resp.StatusCode, nil
	}
	var choices []string
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || n.Data != "a" || n.FirstChild == nil || n.FirstChild != n.LastChild || n.FirstChild.Type != html.TextNode {
			continue
		}
		if len(n.Attr) != 1 || n.Attr[0].Key != "href" {
			continue
		}
		if !inNavigation(n) {
			continue
		}
		name := strings.Join(strings.Fields(strings.ToLower(n.FirstChild.Data)), "-")
		path := destination(w, name)
		if path != "" && n.Attr[0].Val == path && !slices.Contains(choices, name) {
			choices = append(choices, name)
			if len(choices) == viewCandidateLimit {
				break
			}
		}
	}
	return resp.StatusCode, choices
}

func inNavigation(n *html.Node) bool {
	for p := range n.Ancestors() {
		if p.Type == html.ElementNode && p.Data == "nav" {
			return true
		}
	}
	return false
}

// The runner records setup before starting its action budget.
func visitorActions(steps []string) int {
	if len(steps) > 0 && strings.HasPrefix(steps[0], "Sign in as ") {
		steps = steps[1:]
	}
	if len(steps) > 0 && strings.HasPrefix(steps[0], "Open ") {
		steps = steps[1:]
	}
	return len(steps)
}
