package env

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/detect"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// notBuiltCause is the cause of a workflow whose pass could not have been about
// the change.
const notBuiltCause = "not-built-from-the-change"

// UntestedServices names each gap without copying container logs into reports.
func UntestedServices(running []provider.RunningService) []string {
	var notes []string
	for _, s := range running {
		if s.State == provider.NotStarted {
			notes = append(notes, s.Name+" did not start, so features that need it were not checked.")
		}
	}
	return notes
}

// markNotBuilt is why a published image cannot pass a change. A service that runs
// what a registry holds is the same whatever the change does, so when a workflow
// opens one, and nothing built from this checkout is behind it, its pass is not
// about the change. A login page that threw on load passed that way.
//
// Only a pass is changed. A failure is still worth reading, and says so itself.
// An image beside the application is named in a note, and which note depends on
// who makes it: see imageNotes.
func (o *Orchestrator) markNotBuilt(report *TestReport, running []provider.RunningService) {
	services := o.opts.Manifest.Services
	images := map[string]string{}
	missing := map[string]bool{}
	for _, svc := range running {
		if svc.State == provider.NotStarted {
			missing[svc.Name] = true
		}
	}
	if len(missing) > 0 {
		report.Notes = append(report.Notes, UntestedServices(running)...)
		services = slices.DeleteFunc(slices.Clone(services), func(s schema.Service) bool { return missing[s.Name] })
	}
	for _, s := range services {
		if image, ok := o.publishedImage(s); ok {
			images[s.Name] = image
		}
	}
	opened, _ := openedService(o.opts.Manifest, running)
	known := hasService(o.opts.Manifest, opened)
	if known && reachesTheChange(services, images, opened) {
		report.Notes = append(report.Notes, o.imageNotes(images)...)
		return
	}
	why := fmt.Sprintf("The environment opens %s, and antifailure.yaml has no service of that name, so nobody "+
		"knows what it runs. Run af down, then af up.", opened)
	if opened == "" {
		why = "Nobody knows which service the environment opens. Run af down, then af up."
	}
	if known {
		why = fmt.Sprintf("The environment opens %s, which runs the published image %s, and no page in it is "+
			"built from this repository. In antifailure.yaml, give that service strategy: dockerfile and a "+
			"Dockerfile that builds it from the code here.", opened, detect.ShownImage(images[opened]))
	}
	browser := map[string]bool{}
	for _, w := range o.opts.Manifest.Workflows {
		browser[w.Name] = w.Surface == "" || w.Surface == schema.SurfaceWeb
	}
	changed := 0
	for i := range report.Results {
		r := &report.Results[i]
		r.cannotCompare = true
		if r.Outcome.Verdict != "pass" || !browser[r.Workflow] {
			continue
		}
		changed++
		report.Passed--
		report.Unverified++
		r.Outcome.Verdict = "unverified"
		r.Outcome.Cause = notBuiltCause
		r.Outcome.Detail = "This task passed, and that says nothing about this change. " + why
		r.Outcome.Reproduction = nil
	}
	switch {
	case !known:
		// There is no page of the manifest's to judge. Test stops earlier when no web
		// service answers, and the images are named for any caller that does not.
		report.Notes = append(report.Notes, o.imageNotes(images)...)
	case changed == 0:
		// No workflow carries the sentence, so the run does.
		report.Notes = append(report.Notes, "nothing here was built from this repository. "+why)
	}
}

const (
	// ownImageNote opens the note about an image that is, or may be, this
	// project's own. A change to it was not checked, so it is not among
	// internal/report's expected notes and a report with it is not ready to merge.
	ownImageNote = "not checked, because these services run a published image that this repository makes or may make: "
	// otherImageNote opens the note about an image that nothing ties to this
	// repository, such as a mail catcher. internal/report expects it.
	otherImageNote = "these services run a published image, and nothing here says that this repository makes it: "
)

// imageNotes sorts the images beside the application by who makes them. The
// repository is asked, because the manifest can be older than af init's question.
func (o *Orchestrator) imageNotes(images map[string]string) []string {
	var own, may, unread, other []string
	for _, s := range o.opts.Manifest.Services {
		image, ok := images[s.Name]
		if !ok {
			continue
		}
		said := fmt.Sprintf("%s (%s)", s.Name, detect.ShownImage(image))
		tie, err := detect.ImageTie(os.DirFS(o.opts.Root), o.opts.Root, image)
		switch {
		case err != nil || tie == detect.Unreadable:
			unread = append(unread, s.Name)
			own = append(own, said)
		case tie == detect.NotTied || tie == detect.MayBeOurs && s.Build != nil && s.Build.External:
			other = append(other, said)
		case tie == detect.MayBeOurs:
			may = append(may, s.Name)
			own = append(own, said)
		default:
			own = append(own, said)
		}
	}
	var out []string
	if len(own) > 0 {
		note := ownImageNote + strings.Join(own, ", ") + ". In antifailure.yaml, give each one strategy: " +
			"dockerfile and the Dockerfile that builds it."
		if len(may) > 0 {
			note += " If the image of " + strings.Join(may, ", ") + " is not built from this repository, set external: true under its build."
		}
		if len(unread) > 0 {
			note += " The image of " + strings.Join(unread, ", ") + " could not be told from its name, so write the whole name."
		}
		out = append(out, note)
	}
	if len(other) > 0 {
		out = append(out, otherImageNote+strings.Join(other, ", "))
	}
	return out
}

// publishedImage is the image a service runs when nothing in it comes from the
// checkout: the one the manifest names, or the one its Dockerfile starts from and
// adds nothing of ours to.
func (o *Orchestrator) publishedImage(s schema.Service) (string, bool) {
	if s.Build != nil && s.Build.Strategy == schema.BuildImage {
		return s.Build.Image, true
	}
	file, target, args := filepath.Join(s.Path, "Dockerfile"), "", map[string]string(nil)
	if s.Build != nil {
		target, args = s.Build.Target, s.Build.Args
		if s.Build.Dockerfile != "" {
			file = s.Build.Dockerfile
		}
	}
	body, err := os.ReadFile(filepath.Join(o.buildRoot(), filepath.FromSlash(file)))
	if err != nil {
		// No Dockerfile is a generated one, which copies the service.
		return "", false
	}
	takes, base := detect.TakesCheckout(string(body), target, args)
	return base, !takes
}

// openedService is the service that a run opens, and its address: the one the manifest
// says, and no other of the manifest's when that one is not running, since its pages
// would be looked for in the wrong application.
//
// An environment from before a change of the manifest can hold none of its web services.
// Then the first one with an address is opened, and markNotBuilt says that nobody knows
// what it runs.
func openedService(m *schema.Manifest, running []provider.RunningService) (name, url string) {
	if m == nil {
		return "", ""
	}
	want := m.OpenedService()
	if at := (provider.Env{Services: running}).URLOf(want); at != "" {
		return want, at
	}
	for _, r := range running {
		if r.Kind != string(schema.ServiceWeb) || r.URL == "" {
			continue
		}
		if hasService(m, r.Name) {
			return "", ""
		}
		if name == "" {
			name, url = r.Name, r.URL
		}
	}
	return name, url
}

func hasService(m *schema.Manifest, name string) bool {
	return slices.ContainsFunc(m.Services, func(s schema.Service) bool { return s.Name == name })
}

// reachesTheChange reports whether something built from this checkout can have
// answered a workflow that opened the named service: the service itself, one it
// depends on, as an application behind a gateway image is, or another web
// service, which a page can call without the manifest saying so.
func reachesTheChange(services []schema.Service, images map[string]string, opened string) bool {
	byName := make(map[string]schema.Service, len(services))
	for _, s := range services {
		byName[s.Name] = s
		if _, published := images[s.Name]; s.Kind == schema.ServiceWeb && !published {
			return true
		}
	}
	seen := map[string]bool{}
	var visit func(string) bool
	visit = func(name string) bool {
		s, ok := byName[name]
		if !ok || seen[name] {
			return false
		}
		seen[name] = true
		if _, published := images[name]; !published {
			return true
		}
		for _, dep := range s.DependsOn {
			if visit(dep) {
				return true
			}
		}
		return false
	}
	return visit(opened)
}

// An older draft can mark the checkout optional and open a registry
// image. A running helper alone cannot make that start a success.
func (o *Orchestrator) missingCheckout(running []provider.RunningService) error {
	if o.opts.Manifest == nil {
		return nil
	}
	ready := map[string]bool{}
	for _, s := range running {
		ready[s.Name] = s.Ready && s.State != provider.NotStarted
	}
	var missing []string
	for _, s := range StartedServices(o.opts.Manifest) {
		if s.Kind == schema.ServiceCron {
			continue
		}
		if _, published := o.publishedImage(s); published {
			continue
		}
		if ready[s.Name] {
			return nil
		}
		missing = append(missing, s.Name)
	}
	if len(missing) == 0 {
		return nil
	}
	return aferrors.Coded(aferrors.AFRUN040, "detail", "No service built from this repository started. Check "+strings.Join(missing, ", ")+".")
}
