package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/net/idna"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/db/pgurl"
	"github.com/antifailure/antifailure/engine/internal/db/xata"
	"github.com/antifailure/antifailure/engine/internal/oracle"
	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/livekey"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// validate applies every semantic rule the JSON Schema cannot express: cross
// references between sections, path confinement, dependency cycles, and the rules that keep a read only statement read only.
//
// Problems are collected rather than returned one at a time, because fixing a
// manifest by rerunning the command eight times is an experience a validator
// can trivially avoid.
func validate(m *schema.Manifest, doc *yaml.Node, root string) []Problem {
	v := &validator{doc: doc, root: root}

	v.services(m)
	v.envScopes(m)
	v.database(m)
	v.datastores(m)
	v.egress(m)
	v.personas(m)
	v.auth(m)
	v.workflows(m)
	v.terminalWorkflows(m)
	v.checks(m)
	v.desktop(m)
	v.mobile(m)
	v.diversity(m)
	v.invariants(m)
	v.oracle(m)
	v.explore(m)
	v.ui(m)
	v.load(m)
	v.policy(m)
	v.insights(m)
	v.fidelity(m)
	v.runtime(m)
	v.infrastructure(m)
	v.change(m)
	v.github(m)
	v.security(m)
	v.chaos(m)

	// Last, so that a hand written message wins wherever both would speak.
	v.boundsPass()

	if v.suppressed > 0 {
		v.problems = append(v.problems, Problem{
			Message: fmt.Sprintf("There are %d more problems, not listed.", v.suppressed),
			Hint:    "Fix these first; the rest are often the same mistake repeated.",
		})
	}
	return v.problems
}

type validator struct {
	doc      *yaml.Node
	root     string
	problems []Problem
	// suppressed counts problems past the cap, so that the report can say how
	// many it is not showing rather than pretending there are none.
	suppressed int
}

func (v *validator) add(path, msg, hint string) {
	v.addCoded("", path, msg, hint)
}

// addCoded is add for a problem with a stable code, which a test or a reader
// can match without parsing the message.
func (v *validator) addCoded(code, path, msg, hint string) {
	// Past the cap, stop locating problems as well as reporting them. Locating
	// walks the document, so an unbounded report is quadratic in the size of a
	// hostile manifest.
	if len(v.problems) >= maxProblems {
		v.suppressed++
		return
	}
	p := Problem{Code: code, Path: path, Message: msg, Hint: hint}
	if n := nodeAt(v.doc, path); n != nil {
		p.Line, p.Column = n.Line, n.Column
	}
	v.problems = append(v.problems, p)
}

// pathExists reports whether a repository relative path exists. With no root,
// which the schema example tests use, everything is treated as present.
func (v *validator) pathExists(p string) bool {
	if v.root == "" || p == "" {
		return true
	}
	_, err := os.Stat(filepath.Join(v.root, filepath.FromSlash(p)))
	return err == nil
}

// dirIsAFile reports that a repository relative path exists and is not a
// directory.
//
// Written as the positive of the wrong answer rather than as "is a directory",
// so that the three states stay distinct: absent is pathExists' business and
// carries its own message, present and a directory is fine, and present and a
// file is the one case this names. With no root, which the schema example
// tests use, nothing is a file, for the same reason pathExists treats
// everything as present: there is no tree to ask.
func (v *validator) dirIsAFile(p string) bool {
	if v.root == "" || p == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(v.root, filepath.FromSlash(p)))
	return err == nil && !info.IsDir()
}

func (v *validator) services(m *schema.Manifest) {
	if len(m.Services) == 0 {
		// A checks-only project has no process to run, so no service is the
		// right shape for it. Every other manifest still needs one: nothing else
		// it declares can be exercised without a running application.
		if m.ChecksOnly() {
			return
		}
		v.add("services",
			"antifailure.yaml lists no services.",
			"Run 'af init' to detect them, or add at least one service by hand.")
		return
	}

	names := map[string]int{}
	for i := range m.Services {
		s := &m.Services[i]
		base := fmt.Sprintf("services[%d]", i)

		if prev, dup := names[s.Name]; dup {
			v.add(base+".name",
				fmt.Sprintf("Two services are both named %q.", s.Name),
				fmt.Sprintf("The first is services[%d]. Names appear in hostnames and container names, so they must be unique.", prev))
		}
		names[s.Name] = i

		if _, ok := confine(s.Path); !ok {
			v.add(base+".path",
				fmt.Sprintf("The path %q resolves outside the repository.", s.Path),
				"Use a path relative to the repository root, with no leading slash and no parent segments.")
		} else if !v.pathExists(s.Path) {
			v.add(base+".path",
				fmt.Sprintf("The directory %q does not exist.", s.Path),
				"Check the spelling, or remove the key to use the repository root.")
		}

		if declaredAt(v.doc, base+".create_if_empty") {
			if !m.HasPostgres() {
				v.add(base+".create_if_empty", "Remove create_if_empty when database.provider is none.", "")
			} else if strings.TrimSpace(s.CreateIfEmpty) == "" || strings.TrimSpace(s.Migrate) == "" || s.IsHTTPCron() {
				v.add(base+".create_if_empty", "Creating tables needs a database and a migration.", "Set create_if_empty and migrate on the service that owns the tables.")
			}
		}
		if s.CreateIfEmpty != "" && strings.TrimSpace(s.CreateIfEmpty) == strings.TrimSpace(s.Migrate) {
			v.add(base+".create_if_empty", "The create command also runs as the migration.", "Keep the create command only in create_if_empty.")
		}
		if s.Method != "" && s.Kind != schema.ServiceCron {
			v.add(base+".method",
				fmt.Sprintf("Service %q is not a cron service and declares a method.", s.Name),
				"A method is the HTTP method a platform cron sends. Remove it, or change kind to cron.")
		}
		switch s.Kind {
		case schema.ServiceWeb:
			if s.Port == 0 {
				v.add(base+".port",
					fmt.Sprintf("Service %q is a web service and lists no port.", s.Name),
					"Add the port it listens on. Detection fills this in when it can recognise the framework.")
			}
			if s.Schedule != "" {
				v.add(base+".schedule",
					fmt.Sprintf("Service %q is a web service and declares a schedule.", s.Name),
					"A schedule belongs on a service of kind cron.")
			}
		case schema.ServiceCron:
			if s.Schedule == "" {
				v.add(base+".schedule",
					fmt.Sprintf("Service %q is a cron service and lists no schedule.", s.Name),
					"Add a cron expression, optionally prefixed with CRON_TZ=Area/City.")
			} else if err := validateCron(s.Schedule); err != nil {
				v.add(base+".schedule",
					fmt.Sprintf("The schedule for %q is not valid: %s", s.Name, err),
					"A cron expression has five fields: minute, hour, day of month, month, day of week.")
			}
			if s.Method != "" && s.Method != "GET" && s.Method != "POST" {
				v.add(base+".method",
					fmt.Sprintf("The method %q for %q is not GET or POST.", s.Method, s.Name),
					"A platform cron sends GET, or POST for a Vercel schedule that says so. Use one of them, in capitals.")
			}
			if s.IsHTTPCron() && !strings.HasPrefix(s.HealthPath, "/") {
				v.add(base+".health_path",
					fmt.Sprintf("The path %q for the cron service %q does not start with a slash.", s.HealthPath, s.Name),
					"A cron service with no command calls this path on a web service, so it is a path such as /api/cron/tick.")
			}
			if s.Command == "" && len(s.Args) == 0 && s.HealthPath == "" {
				v.add(base+".command",
					fmt.Sprintf("Service %q is a cron service and declares neither a command nor a path.", s.Name),
					"A cron service either runs a command or calls an HTTP path on the schedule. Platform crons, such as the ones declared in vercel.json, are the second kind.")
			}
		case schema.ServiceWorker:
			if s.Port != 0 {
				v.add(base+".port",
					fmt.Sprintf("Service %q is a worker and declares a port.", s.Name),
					"A worker receives no traffic. Change kind to web if it should.")
			}
		}

		if s.Command != "" && s.Args != nil {
			v.add(base+".args", "Use either args or command for this service.", "")
		}
		v.build(base, s)
		v.env(base, s)
		v.resources(base, s)
		v.replicas(base, s)

		// Empty is allowed on a scheduled route, which has no default (see
		// normalize): CronTimeout supplies one.
		if _, err := ParseDuration(s.HealthTimeout); err != nil && (s.HealthTimeout != "" || !s.IsHTTPCron()) {
			v.add(base+".health_timeout",
				fmt.Sprintf("The health timeout %q is not a duration.", s.HealthTimeout),
				"Use a number with a unit, for example 180s or 3m.")
		}
	}

	v.dependencies(m, names)
}

// replicas checks the instance count a service asks for.
//
// The field was refused outright until both runtimes honoured it, and the two
// rules that remain are the two a runtime cannot rescue.
//
// A count outside the range is refused rather than clamped. schemas/
// manifest.v1.json carries the same bounds, but nothing validates a manifest
// against the JSON Schema at parse time, so the schema alone would let
// "replicas: 0" through to a runtime that has to decide what nothing means.
// Zero and one are not the same statement: an omitted key says the author
// never thought about it and one instance is the answer, and a written zero
// says they want none, which is a service they should delete rather than one
// the engine should silently start.
//
// A cron service may not ask for more than one. A scheduled job is a side
// effect the author expects to happen once, and three instances of it happen
// three times: three invoices, three charges, three nightly emails. That is
// the exact class of bug instance counts exist to expose, and reproducing it
// on purpose in the twin is useful, while shipping it as the meaning of a
// manifest key is not.
func (v *validator) replicas(base string, s *schema.Service) {
	if !declaredAt(v.doc, base+".replicas") {
		return
	}
	if s.Replicas < 1 || s.Replicas > schema.MaxReplicas {
		v.add(base+".replicas",
			fmt.Sprintf("Service %q asks for %d instances.", s.Name, s.Replicas),
			fmt.Sprintf("The count runs from 1 to %d. Remove the key to run one.", schema.MaxReplicas))
		return
	}
	if s.Kind == schema.ServiceCron && s.Replicas > 1 {
		v.add(base+".replicas",
			fmt.Sprintf("Service %q is a cron service and asks for %d instances.", s.Name, s.Replicas),
			"Every instance runs the schedule, so three instances send the nightly email three "+
				"times. Run one, or move the work into a worker that claims it before doing it.")
	}
}

// resources checks the size a service asks for.
//
// The two keys were REFUSED outright until this lane, and the refusal was the
// right answer for exactly as long as they did nothing: schemas/
// manifest.v1.json documented both, the reference rendered both, a manifest
// carrying them parsed without a word, and neither runtime emitted a resource
// requirement at all, so a cap written here was enforced nowhere and the
// service carrying it ran with none. That is the same judgement replicas got,
// and it is lifted here for the same reason replicas' was: both runtimes apply
// the value now.
//
// What is left is the pair of rules a runtime cannot rescue.
//
// A quantity that will not parse is refused rather than dropped, because
// dropping it is the silence this key was refused for wearing a different
// hat. Nothing validates a manifest against the JSON Schema at parse time, so
// the pattern in schemas/manifest.v1.json does not stand between an author and
// this function; a manifest can arrive from a caller that never saw the schema.
//
// A quantity under the floor is refused where the floor is not the manifest's
// to choose. Six megabytes is the Docker daemon's own minimum, and a manifest
// asking for less fails several seconds into an af up with a message about a
// daemon constant rather than about the line somebody wrote.
//
// THERE IS NO CEILING HERE, on purpose. A ceiling would have to be a constant,
// and a constant cannot know the machine: 64Gi is absurd on a laptop and
// unremarkable on a cluster node. The runtime refuses what it cannot place, in
// capacity.Fits, against the free space it actually read, and names the
// shortfall. That is a better answer than a number picked here, and it is the
// difference between "the manifest may not say that" and "this cluster does
// not have that".
//
// Only a value somebody wrote is checked. normalize fills neither in, so an
// empty resources block promises nothing and is accepted: the refusal is keyed
// on the leaf, never on the parent.
func (v *validator) resources(base string, s *schema.Service) {
	r := s.Resources
	if r == nil {
		return
	}
	if declaredAt(v.doc, base+".resources.cpu") {
		milli, err := schema.ParseMilliCPU(r.CPU)
		switch {
		case errors.Is(err, schema.ErrTooFine):
			// Its own arm rather than folded into the one below, because the
			// two are different mistakes and the generic message is wrong
			// about this one: 0.0001 IS a quantity, and telling its author it
			// is not sends them looking for a typo that is not there. What is
			// wrong with it is that a thousandth of a core is the finest thing
			// either runtime can express, so the value would round to no cap
			// at all, which is the silence this key was refused for.
			v.add(base+".resources.cpu",
				fmt.Sprintf("Service %q asks for %q of CPU, which is a fraction of a "+
					"thousandth of a core.", s.Name, r.CPU),
				fmt.Sprintf("A thousandth is the finest share either runtime can hold, "+
					"so this would round to no cap at all. The smallest is %s.",
					schema.FormatMilliCPU(schema.MinMilliCPU)))
		case err != nil:
			v.add(base+".resources.cpu",
				fmt.Sprintf("Service %q asks for %q of CPU, which is not a quantity.", s.Name, r.CPU),
				"Write a number of cores, for example 2 or 0.5, or thousandths with an m, "+
					"for example 500m.")
		case milli < schema.MinMilliCPU:
			v.add(base+".resources.cpu",
				fmt.Sprintf("Service %q asks for %q of CPU, which is no CPU at all.", s.Name, r.CPU),
				fmt.Sprintf("The smallest share is %s. Remove the key to leave the service uncapped.",
					schema.FormatMilliCPU(schema.MinMilliCPU)))
		}
	}
	if declaredAt(v.doc, base+".resources.memory") {
		bytes, err := schema.ParseMemoryBytes(r.Memory)
		switch {
		case err != nil:
			v.add(base+".resources.memory",
				fmt.Sprintf("Service %q asks for %q of memory, which is not a quantity.", s.Name, r.Memory),
				"Write a number and a unit, for example 512Mi or 2Gi. A bare number is not "+
					"bytes here, it is refused, because nobody who writes 512 means 512 bytes.")
		case bytes < schema.MinMemoryBytes:
			v.add(base+".resources.memory",
				fmt.Sprintf("Service %q asks for %q of memory, which is under what a container may have.",
					s.Name, r.Memory),
				fmt.Sprintf("The Docker daemon refuses anything below %s, so this would fail on "+
					"the local runtime whatever the cluster allows.",
					schema.FormatMemoryBytes(schema.MinMemoryBytes)))
		}
	}
}

func (v *validator) build(base string, s *schema.Service) {
	b := s.Build
	if b == nil {
		return
	}
	if b.Strategy == schema.BuildImage && b.Image == "" {
		v.add(base+".build.image",
			fmt.Sprintf("Service %q uses the image strategy and names no image.", s.Name),
			"Add the image reference, pinned by digest if you can.")
	}
	if b.Strategy != schema.BuildImage && b.Image != "" {
		v.add(base+".build.image",
			fmt.Sprintf("Service %q names an image but does not use the image strategy.", s.Name),
			"Set build.strategy to image, or remove build.image.")
	}
	if b.Dockerfile != "" {
		if _, ok := confine(b.Dockerfile); !ok {
			v.add(base+".build.dockerfile",
				fmt.Sprintf("The Dockerfile path %q resolves outside the repository.", b.Dockerfile), "")
		} else if !v.pathExists(b.Dockerfile) {
			v.add(base+".build.dockerfile",
				fmt.Sprintf("The Dockerfile %q does not exist.", b.Dockerfile), "")
		}
		if b.Strategy == schema.BuildBuildpack {
			v.add(base+".build.dockerfile",
				fmt.Sprintf("Service %q names a Dockerfile and uses the buildpack strategy.", s.Name),
				"Set build.strategy to dockerfile, or remove build.dockerfile.")
		}
	}
	if b.Context != "" {
		if _, ok := confine(b.Context); !ok {
			v.add(base+".build.context",
				fmt.Sprintf("The build context %q resolves outside the repository.", b.Context), "")
		} else if !v.pathExists(b.Context) {
			v.add(base+".build.context",
				fmt.Sprintf("The build context %q does not exist.", b.Context), "")
		}
	}
	// A build argument is recorded in image metadata and is readable by anyone
	// who can pull the image. Naming one like a secret is almost always a
	// mistake, and it is a mistake with a real cost.
	for k, val := range b.Args {
		if looksLikeSecretName(k) {
			v.add(base+".build.args",
				fmt.Sprintf("The build argument %q is named like a secret.", k),
				"Build arguments are recorded in image metadata and readable by anyone who can pull the image. Declare it under env instead, where it is mounted rather than baked in.")
		}
		if looksLikeCredentialValue(val) {
			v.add(base+".build.args",
				fmt.Sprintf("The build argument %q holds a value shaped like a credential.", k),
				"Move it to env so that it is mounted at run time and redacted from logs.")
		}
	}
	for _, h := range b.AllowHosts {
		if !validHostPattern(h) {
			// Redacted, because a host this check rejects is exactly where a
			// pasted credential lands: a URL with a user and password copied into
			// a field that wants a hostname. RedactURL keeps the host, so the
			// reader still sees which entry to fix, and leaves a plain typo alone.
			v.add(base+".build.allow_hosts",
				fmt.Sprintf("The host %q is not a valid hostname or wildcard.", secret.RedactURL(h)),
				"Use a hostname, or a wildcard such as *.example.com.")
		}
	}
}

func (v *validator) env(base string, s *schema.Service) {
	seen := map[string]bool{}
	for i, e := range s.Env {
		p := fmt.Sprintf("%s.env[%d]", base, i)
		if seen[e.Name] {
			v.add(p+".name", fmt.Sprintf("The variable %q is declared twice.", e.Name), "")
		}
		seen[e.Name] = true

		if e.Value != "" && looksLikeCredentialValue(e.Value) {
			v.add(p+".value",
				fmt.Sprintf("The variable %q has a literal value shaped like a credential.", e.Name),
				"antifailure.yaml is committed. Remove the value and let the secrets subsystem supply it.")
		}
		if e.PublicURL {
			if e.Name == "DATABASE_URL" {
				v.add(p+".name", "DATABASE_URL belongs to the app database.", "Choose a different name for the public URL.")
			}
			if s.Kind != schema.ServiceWeb || s.Port == 0 {
				v.add(p+".public_url", "Only a web service has a public URL.", "Set a web port or remove public_url.")
			}
			if declaredAt(v.doc, p+".value") || declaredAt(v.doc, p+".from") || e.Sandbox || e.Scope != "" {
				v.add(p+".public_url", "A public URL cannot also have a value, source or secret settings.", "Keep only name and public_url.")
			}
		}
		if declaredAt(v.doc, p+".value") && declaredAt(v.doc, p+".from") {
			v.add(p, fmt.Sprintf("The variable %q sets both value and from.", e.Name),
				"Use one or the other.")
		}
		if e.Sandbox && e.HasValue() {
			v.add(p, fmt.Sprintf("The variable %q is marked sandbox and has a literal value.", e.Name),
				"A sandbox credential comes from the secrets subsystem so that it can be checked against the live key formats.")
		}
	}
}

// envScopes refuses a scope the resolver could not honour.
//
// A value scoped to one service is looked up under a name spelled from the
// service, and the promise is that no other service can read it. The spelling
// is made of the characters a variable name already uses, so the promise can be
// broken by a coincidence of names: another service reading the same stored
// name without a scope, or a second service whose scoped spelling lands on the
// same one. Both are refused here, naming both services, rather than left to
// hand one service another's credential.
func (v *validator) envScopes(m *schema.Manifest) {
	type reader struct{ path, service, name string }
	plain := map[string]reader{}
	scoped := map[string]reader{}
	var order []string

	for i := range m.Services {
		s := &m.Services[i]
		for j, e := range s.Env {
			p := fmt.Sprintf("services[%d].env[%d]", i, j)
			switch e.Scope {
			case "":
				if stored := e.StoredName(s.Name); stored != "" {
					if _, seen := plain[stored]; !seen {
						plain[stored] = reader{p, s.Name, e.Name}
					}
				}
				continue
			case schema.ScopeService:
			default:
				v.add(p+".scope",
					fmt.Sprintf("The variable %q has the scope %q, which is not a scope.", e.Name, string(e.Scope)),
					"The one scope is service, which makes the value this service's own. Leave scope out for a value every service shares.")
				continue
			}
			if e.HasValue() {
				v.add(p+".scope",
					fmt.Sprintf("The variable %q is scoped to %s and has a literal value.", e.Name, s.Name),
					"A literal is written under this service already, so it is this service's own. Scope is for a value looked up from a secret source; remove one or the other.")
				continue
			}
			stored := e.StoredName(s.Name)
			if first, seen := scoped[stored]; seen {
				if first.service != s.Name {
					v.add(p+".scope",
						fmt.Sprintf("The variable %q is scoped to %s and is stored as %s, which is also where %s's %q is stored.",
							e.Name, s.Name, stored, first.service, first.name),
						"A value scoped to one service must not be readable by another. Rename the variable, or the service, so that the two spell different names.")
				}
				continue
			}
			scoped[stored] = reader{p, s.Name, e.Name}
			order = append(order, stored)
		}
	}

	for _, stored := range order {
		own := scoped[stored]
		other, clash := plain[stored]
		if !clash {
			continue
		}
		v.add(own.path+".scope",
			fmt.Sprintf("The variable %q is scoped to %s and is stored as %s, and %s reads %s without a scope.",
				own.name, own.service, stored, other.service, stored),
			"A value scoped to one service must not be readable by another. Rename the variable one of them reads.")
	}
}

func (v *validator) dependencies(m *schema.Manifest, names map[string]int) {
	main := m.OpenedService()
	graph := map[string][]string{}
	for i := range m.Services {
		s := &m.Services[i]
		base := fmt.Sprintf("services[%d]", i)
		if s.Optional && s.Name == main && s.Kind == schema.ServiceWeb {
			v.add(base+".optional", fmt.Sprintf("The main web service %q cannot be optional.", s.Name), "Remove optional or set it to false.")
		}
		for _, dep := range s.DependsOn {
			if _, ok := names[dep]; !ok {
				v.add(base+".depends_on",
					fmt.Sprintf("Service %q depends on %q, which is not declared.", s.Name, dep),
					"Check the spelling against the service names above.")
				continue
			}
			if dep == s.Name {
				v.add(base+".depends_on",
					fmt.Sprintf("Service %q depends on itself.", s.Name), "")
				continue
			}
			if !s.Optional && m.Services[names[dep]].Optional {
				v.add(base+".depends_on", fmt.Sprintf("Service %q needs %q, so %q cannot be optional.", s.Name, dep, dep), "Remove optional or set it to false.")
			}
			graph[s.Name] = append(graph[s.Name], dep)
		}
	}
	if cycle := findCycle(graph); len(cycle) > 0 {
		v.add("services",
			fmt.Sprintf("The services %s depend on each other in a cycle.", strings.Join(cycle, " to ")),
			"Nothing could start first. Break the cycle by removing one dependency.")
	}
}

// findCycle returns a cycle as a readable chain, or nil.
func findCycle(graph map[string][]string) []string {
	const (
		white = 0
		grey  = 1
		black = 2
	)
	color := map[string]int{}
	var stack []string
	var result []string

	var visit func(n string) bool
	visit = func(n string) bool {
		color[n] = grey
		stack = append(stack, n)
		for _, next := range graph[n] {
			switch color[next] {
			case grey:
				// Found it. Report from the first appearance of next.
				for i, s := range stack {
					if s == next {
						result = append(append([]string{}, stack[i:]...), next)
						return true
					}
				}
				result = append(append([]string{}, stack...), next)
				return true
			case white:
				if visit(next) {
					return true
				}
			}
		}
		stack = stack[:len(stack)-1]
		color[n] = black
		return false
	}

	// Sorted iteration so that the reported cycle is stable across runs.
	keys := make([]string, 0, len(graph))
	for k := range graph {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if color[k] == white && visit(k) {
			return result
		}
	}
	return nil
}

func (v *validator) database(m *schema.Manifest) {
	d := m.Database
	if d == nil {
		return
	}
	if !m.HasPostgres() {
		if db := nodeAt(v.doc, "database"); db != nil {
			for _, key := range topLevelKeys(db) {
				if key != "provider" {
					v.add("database."+key, "Remove database."+key+" when database.provider is none.", "")
				}
			}
		}
		return
	}
	if d.SourceURLEnv != "" && d.Seed != "" {
		v.add("database",
			"The database declares both a source and a seed command.",
			"A database copy is built either from production or from a seed, not both. Remove one.")
	}
	if d.Provider == schema.DBPgURL {
		admin := d.APIKeyEnv
		if admin == "" {
			admin = pgurl.DefaultVariable
		}
		for i, svc := range m.Services {
			for j, e := range svc.Env {
				if strings.EqualFold(e.StoredName(svc.Name), admin) {
					v.add(fmt.Sprintf("services[%d].env[%d]", i, j), "A service requests the pgurl admin login.", "Remove this variable. The service receives its own database login.")
				}
			}
		}
	}
	if d.Provider == schema.DBPgURL && d.Project != "" {
		// Refused rather than ignored, which is the rule this repository
		// learned from replicas, resources.cpu and resources.memory: a field
		// the engine accepts and never reads is a field somebody writes,
		// commits, and believes. pgurl has no account and therefore no
		// project; the server it uses is named by api_key_env, because for
		// this provider the connection string IS the credential.
		v.add("database.project",
			"The pgurl provider has no project, and antifailure.yaml sets one.",
			"Remove database.project. Name the server that holds the database copies and the branches "+
				"with database.api_key_env, which is the variable holding its connection string.")
	}
	if d.Provider == schema.DBXata {
		// Refused rather than accepted and failed later. Xata addresses a
		// project by an organization AND a project identifier, both of them
		// path segments of every call the provider makes, and neither can be
		// discovered from the other. A manifest holding only one of them is a
		// manifest that validates, commits, and fails at the first refresh
		// with a 404 about a path nobody wrote.
		org, project, ok := strings.Cut(d.Project, "/")
		if !ok || org == "" || project == "" || strings.Contains(project, "/") {
			v.add("database.project",
				"The xata provider addresses a project by organization and project, and this "+
					"antifailure.yaml does not give exactly both.",
				"Set database.project to '<organization>/<project>', both as they appear in the "+
					"Xata console.")
		}
	}
	// The image, the extensions and the preloaded libraries are the docker
	// provider's, and only the docker provider's.
	//
	// Refused rather than ignored, which is the rule this repository learned
	// from replicas, resources.cpu and resources.memory: a field the engine
	// accepts and never reads is a field somebody writes, commits, and
	// believes. Here the belief is specifically dangerous, because what they
	// believe is that the golden carries PostGIS. A hosted provider's Postgres
	// is the provider's to furnish: there is no container for this engine to
	// choose an image for, no server it may load a library into, and asking it
	// to create an extension would be this engine reaching into somebody's
	// managed instance.
	if d.Provider != "" && d.Provider != schema.DBDocker {
		named := ""
		switch {
		case d.Image != "":
			named = "database.image"
		case len(d.Extensions) > 0:
			named = "database.extensions"
		case len(d.PreloadLibraries) > 0:
			named = "database.preload_libraries"
		case d.DataFilesystem != nil:
			named = "database.data_filesystem"
		}
		if named != "" {
			v.add(named,
				fmt.Sprintf("%s configures the Postgres container the docker provider starts, and antifailure.yaml selects the %s provider.", named, d.Provider),
				fmt.Sprintf("Remove %s, or set database.provider to docker. A hosted provider furnishes its own Postgres, so the extensions available in it are that service's to enable and not this engine's to install.", named))
		}
	}
	if _, ok := confine(d.MaskingRules); !ok {
		v.add("database.masking_rules",
			fmt.Sprintf("The masking rules path %q resolves outside the repository.", d.MaskingRules), "")
	}
	if d.Golden != nil {
		if d.Golden.Schedule != "" {
			if err := validateCron(d.Golden.Schedule); err != nil {
				v.add("database.golden.schedule",
					fmt.Sprintf("The schedule for refreshing the database copy is not valid: %s", err), "")
			}
		}
		if _, err := ParseDuration(d.Golden.MaxAge); err != nil {
			v.add("database.golden.max_age",
				fmt.Sprintf("The maximum age %q is not a duration.", d.Golden.MaxAge),
				"Use a number of hours or days, for example 168h or 7d.")
		}
		if d.Golden.Storage != schema.StorageLocal && d.Golden.StorageURL == "" {
			v.add("database.golden.storage_url",
				fmt.Sprintf("Storage is set to %s and no URL is given.", d.Golden.Storage),
				"Add the container or bucket URL. Credentials come from the secrets subsystem, never from the URL.")
		}
	}
	if d.Volume != nil {
		if strings.TrimSpace(d.Volume.Profile) == "" {
			v.add("database.volume.profile",
				"The volume block names no profile.",
				"Give the path to the committed profile, relative to the repository root, "+
					"for example .antifailure/volume.json. Record one with af volume record.")
		} else if c, ok := confine(d.Volume.Profile); !ok || c == "" {
			v.add("database.volume.profile",
				fmt.Sprintf("The volume profile %q is not a file inside the repository.", d.Volume.Profile),
				"Use a path relative to the repository root, not the root itself and not a path outside it.")
		}
		if _, err := ParseDuration(d.Volume.MaxAge); err != nil {
			v.add("database.volume.max_age",
				fmt.Sprintf("The maximum age %q is not a duration.", d.Volume.MaxAge),
				"Use a number of hours or days, for example 720h or 30d.")
		}
	}
	if d.Migrations != nil {
		mg := d.Migrations
		if strings.TrimSpace(mg.Dir) == "" {
			v.add("database.migrations.dir",
				"The migrations block names no directory.",
				"Give the directory of .sql files, relative to the repository root, for example db/migrations.")
		} else if c, ok := confine(mg.Dir); !ok || c == "" {
			v.add("database.migrations.dir",
				fmt.Sprintf("The migrations directory %q is not a directory inside the repository.", mg.Dir),
				"Use a path relative to the repository root, not the root itself and not a path outside it.")
		}
		if mg.Format != "" && mg.Format != "sql" {
			v.add("database.migrations.format",
				fmt.Sprintf("The migrations format %q is not one the rehearsal can read.", mg.Format),
				"Only sql exists: a directory of .sql files applied in filename order.")
		}
		if mg.Table != "" && !ledgerTableName.MatchString(mg.Table) {
			v.add("database.migrations.table",
				fmt.Sprintf("The ledger table %q is not a table name.", mg.Table),
				"Use a bare or schema qualified identifier, for example schema_migrations or app.migrations.")
		}
	}
	if d.Subset != nil && d.Subset.Enabled {
		if d.Subset.SeedTable == "" {
			v.add("database.subset.seed_table",
				"Subsetting is enabled and no seed table is named.",
				"Name the table the selection starts from, usually the tenant or account table.")
		}
		for i, r := range d.Subset.VirtualRelationships {
			p := fmt.Sprintf("database.subset.virtual_relationships[%d]", i)
			for field, val := range map[string]string{"from": r.From, "to": r.To} {
				if !strings.Contains(val, ".") {
					v.add(p+"."+field,
						fmt.Sprintf("The reference %q is not in table.column form.", val), "")
				}
			}
		}
	}
}

// datastores refuses a store whose stance nobody chose.
//
// THE REFUSAL THIS FUNCTION EXISTS FOR is the missing stance, and it is worth
// saying why it is a refusal rather than a default. An analytics product's
// twin held a masked Postgres and zero events. Nobody decided that. The events
// live in ClickHouse, ClickHouse came up empty, and every query path that
// mattered was tested against a store with nothing in it while the run went
// green. A default stance of empty would reproduce that silently, once per
// manifest; a default of golden would try to clone a cache and call the noise
// fidelity. Neither is the answer, because the answer differs per store and
// only the person who wrote the manifest knows it.
//
// So empty is a legitimate answer here and an INVISIBLE empty is not, which is
// the same shape as the rest of this file: a manifest key that reads as
// configuration and behaves as decoration is the defect, not the value it
// holds.
func (v *validator) datastores(m *schema.Manifest) {
	names := map[string]int{}
	for i := range m.Datastores {
		d := m.Datastores[i]
		p := fmt.Sprintf("datastores[%d]", i)

		if !m.HasPostgres() && d.Name == schema.PrimaryDatastore {
			v.add(p+".name", "There is no primary datastore when database.provider is none.", "")
			continue
		}
		if d.Name == "" {
			v.add(p+".name", "The datastore has no name.",
				"Name it after what the store holds, for example events or cache. Other services reach it by that name.")
		} else if !validName.MatchString(d.Name) {
			v.add(p+".name",
				fmt.Sprintf("The datastore name %q is not usable as a hostname.", d.Name),
				"Use lower case letters, digits and hyphens, starting and ending with a letter or digit.")
		} else if first, seen := names[d.Name]; seen {
			v.add(p+".name",
				fmt.Sprintf("Two datastores are both named %q.", d.Name),
				fmt.Sprintf("The first is datastores[%d]. Names have to be unique, because that is how one store is told from another.", first))
		} else {
			names[d.Name] = i
		}

		if d.Engine == "" {
			v.add(p+".engine", "The datastore names no engine.",
				"Say what it runs, for example clickhouse, redis, kafka or elasticsearch.")
		} else if !validEngine.MatchString(d.Engine) {
			v.add(p+".engine",
				fmt.Sprintf("The engine %q is not an engine name.", d.Engine),
				"Use lower case letters, digits, hyphens and underscores, for example clickhouse or elasticsearch.")
		}

		v.datastoreStance(p, d, m)
		v.datastoreSource(p, d, m)

		if d.Name == schema.PrimaryDatastore {
			v.primaryDatastore(p, d, m)
		}
	}

	// A derived store names the one it is rebuilt from, and that one has to
	// exist. Checked after every name is known, because a manifest is allowed
	// to declare the source below the store that derives from it.
	for i := range m.Datastores {
		d := m.Datastores[i]
		if d.Stance != schema.StanceDerived || d.From == "" {
			continue
		}
		p := fmt.Sprintf("datastores[%d].from", i)
		if !m.HasPostgres() && d.From == schema.PrimaryDatastore {
			v.add(p, "A store cannot read from primary when database.provider is none.", "")
			continue
		}
		if d.From == d.Name {
			v.add(p, fmt.Sprintf("The datastore %q is derived from itself.", d.Name),
				"A derived store is rebuilt from another one after that one is ready. Name the store it reads.")
			continue
		}
		if _, ok := names[d.From]; !ok {
			v.add(p, fmt.Sprintf("No datastore is named %q.", d.From),
				"A derived store names the store it is rebuilt from, and the name has to be one antifailure.yaml declares.")
		}
	}
}

// datastoreStance is the half of the check that refuses a silent default.
func (v *validator) datastoreStance(p string, d schema.Datastore, m *schema.Manifest) {
	if d.Stance == "" {
		v.add(p+".stance",
			fmt.Sprintf("The datastore %q lists no stance.", orUnnamed(d.Name)),
			"Say what happens to its contents: golden for a masked, verified copy, empty for a store that is correct to start with nothing, derived to rebuild it from another store, or topics_only for a broker. There is no default, because an empty store nobody chose is how somebody ends up trusting a blank ClickHouse.")
		return
	}
	if !knownStance(d.Stance) {
		v.add(p+".stance",
			fmt.Sprintf("The stance %q is not one this engine knows.", d.Stance),
			"Use golden, empty, derived or topics_only.")
		return
	}

	switch d.Stance {
	case schema.StanceEmpty:
		if d.Because == "" {
			v.add(p+".because",
				fmt.Sprintf("The datastore %q starts empty and does not say why.", orUnnamed(d.Name)),
				"Write the reason, for example: a cache is rebuilt from the primary and a copy would be noise. It is carried into the report on how closely the copy matches, as written, and it is the only thing that tells a decision apart from an oversight.")
		}
	case schema.StanceDerived:
		if d.From == "" {
			v.add(p+".from",
				fmt.Sprintf("The datastore %q is derived and does not say what from.", orUnnamed(d.Name)),
				"Name the datastore it is rebuilt from, usually primary. A search index built from the branch cannot go stale against it; a clone of one can.")
		}
	}

	v.datastoreRebuild(p, d, m)
	v.datastoreTopics(p, d)
	v.datastoreIsRunBySomething(p, d, m)

	if d.Stance != schema.StanceDerived && d.From != "" {
		v.add(p+".from",
			fmt.Sprintf("The datastore %q names a source and its stance is %s.", orUnnamed(d.Name), d.Stance),
			"Only a derived store is rebuilt from another one. Either set the stance to derived or remove from.")
	}
}

// datastoreSource refuses a source_url_env that is not the name of an
// environment variable.
//
// A variable NAME, and the refusal says which of the two it was given, because
// the mistake this catches is somebody pasting the connection string itself.
// That mistake writes a production credential into a file that is committed,
// and a message saying only that the value is invalid would leave them looking
// for a typo in a URL that should not be there at all.
//
// IT NAMES THE FIELD THEY WROTE, not the field it read. The primary's entry is
// made by normalization out of the database: block, so a credential pasted
// into database.source_url_env arrives here as datastores[N].source_url_env,
// which is a key that is not in their file. Being sent to look at something
// they did not write, about a value they have to treat as exposed, is the
// worst possible minute to be given the wrong line number.
//
// This is also the only check on that field. The JSON Schema carries the same
// pattern, and validate.go says elsewhere why that is not a gate: nothing
// validates a manifest against the schema at parse time. So the primary's
// value reaching this function through the normalized entry is the thing
// refusing it at all, rather than a duplicate of a check somewhere else.
func (v *validator) datastoreSource(p string, d schema.Datastore, m *schema.Manifest) {
	if d.SourceURLEnv == "" {
		return
	}
	if validEnvName.MatchString(d.SourceURLEnv) {
		return
	}
	field, subject := p+".source_url_env", fmt.Sprintf("The datastore %q gives", orUnnamed(d.Name))
	if d.Name == schema.PrimaryDatastore && m.Database != nil &&
		d.SourceURLEnv == m.Database.SourceURLEnv {
		field, subject = "database.source_url_env", "The database: block gives"
	}
	v.add(field,
		fmt.Sprintf("%s %q as source_url_env, which is not the name of an environment variable.", subject, redactURLish(d.SourceURLEnv)),
		"This field takes the NAME of a variable, such as CLICKHOUSE_URL, and never the connection string itself. The value is read on the machine that already holds it and is never written into antifailure.yaml. If a connection string was pasted here, treat it as exposed.")
}

// redactURLish keeps a refusal from printing back a credential somebody pasted.
//
// The message names the field and has to say something about the value, and
// the one value this check exists to catch is a connection string with a
// password in it. So a value carrying a scheme separator is reported as its
// shape rather than its content. A plain typo is short and harmless and is
// printed, because a message that hides the actual typo helps nobody.
func redactURLish(value string) string {
	if strings.Contains(value, "://") || strings.Contains(value, "@") {
		return "a connection string"
	}
	return value
}

// datastoreRebuild refuses a derived store that names no command, and a
// command on a store that derives from nothing.
//
// The rebuild is what makes derived a stance rather than a label. Without a
// command the engine has a store declared as rebuilt from the branch and no
// way to rebuild it, which is an empty search index in an environment whose
// manifest says it holds one, and that is the failure the whole stance key
// exists to stop, one level down.
func (v *validator) datastoreRebuild(p string, d schema.Datastore, m *schema.Manifest) {
	if d.Stance != schema.StanceDerived {
		if d.Rebuild != nil {
			v.add(p+".rebuild",
				fmt.Sprintf("The datastore %q declares a rebuild and its stance is %s.", orUnnamed(d.Name), d.Stance),
				"Only a derived store is rebuilt from another one. Either set the stance to derived or remove rebuild.")
		}
		return
	}
	if d.Rebuild == nil {
		v.add(p+".rebuild",
			fmt.Sprintf("The datastore %q is derived and nothing says how to rebuild it.", orUnnamed(d.Name)),
			"Add rebuild with a service whose image the command runs in and the command itself, for example the index command your application already has. It runs once the branch is ready, inside the app copy, and a non-zero exit fails the app copy rather than leaving an index nobody built.")
		return
	}
	if d.Rebuild.Command == "" {
		v.add(p+".rebuild.command",
			fmt.Sprintf("The rebuild of the datastore %q has no command.", orUnnamed(d.Name)),
			"Write the command that builds this store from the one it reads.")
	}
	switch {
	case d.Rebuild.Service == "":
		v.add(p+".rebuild.service",
			fmt.Sprintf("The rebuild of the datastore %q names no service.", orUnnamed(d.Name)),
			"Name the service whose image the command runs in. It is usually the application's own, because the code that knows how to index this product's rows is the product's code.")
	case !hasService(m, d.Rebuild.Service):
		v.add(p+".rebuild.service",
			fmt.Sprintf("No service is named %q.", d.Rebuild.Service),
			"The rebuild runs in a service's image, so the name has to be one antifailure.yaml declares.")
	}
}

// datastoreTopics refuses a broker with no declared shape, and topics on a
// store that is not one.
//
// A topics_only store whose topics nobody listed is a broker the environment
// starts and creates nothing in, which is indistinguishable from the empty
// stance and is not what the manifest said. The stance's whole content is the
// list.
func (v *validator) datastoreTopics(p string, d schema.Datastore) {
	if d.Stance != schema.StanceTopicsOnly {
		if len(d.Topics) > 0 {
			v.add(p+".topics",
				fmt.Sprintf("The datastore %q declares topics and its stance is %s.", orUnnamed(d.Name), d.Stance),
				"Only a topics_only store is created with topics. Either set the stance to topics_only or remove topics.")
		}
		return
	}
	if len(d.Topics) == 0 {
		v.add(p+".topics",
			fmt.Sprintf("The datastore %q is topics_only and lists no topics.", orUnnamed(d.Name)),
			"List the topics the app copy needs, with the partitions each has and the consumer groups that read it. A broker with nothing in it is the empty stance, and this one says the shape is reproduced.")
		return
	}
	seen := map[string]int{}
	for i, t := range d.Topics {
		tp := fmt.Sprintf("%s.topics[%d]", p, i)
		first, dup := seen[t.Name]
		switch {
		case t.Name == "":
			v.add(tp+".name", "The topic has no name.",
				"Name it the way production names it. A consumer subscribing to a name that is not there reads nothing and says nothing.")
		case dup:
			v.add(tp+".name", fmt.Sprintf("Two topics are both named %q.", t.Name),
				fmt.Sprintf("The first is %s.topics[%d]. One topic is created once.", p, first))
		default:
			seen[t.Name] = i
		}
		if t.Partitions < 0 {
			v.add(tp+".partitions",
				fmt.Sprintf("The topic %q asks for %d partitions.", t.Name, t.Partitions),
				"A partition count is one or more. Leave it out for one, which is what a broker does with an unspecified count.")
		}
		for gi, g := range t.ConsumerGroups {
			if g == "" {
				v.add(fmt.Sprintf("%s.consumer_groups[%d]", tp, gi),
					fmt.Sprintf("The topic %q names a consumer group with no name.", t.Name),
					"Name the group your consumers join, so the app copy commits its offsets before they start.")
			}
		}
	}
}

// datastoreIsRunBySomething refuses a store nothing in this environment brings
// up.
//
// The engine provides the container for a golden store and for nothing else: a
// cache, a broker and a search index are ordinary services running stock
// images, which is how every compose file in the world already declares them,
// and the datastore entry says what happens to their contents. So a store
// declared empty, derived or topics_only with no service of its name and no
// provider is a manifest asking the environment to hold a store and nothing
// starting one.
//
// That is refused HERE rather than discovered later, because the later
// discovery is the failure this whole key exists to remove: the run comes up
// green, the report says the manifest declared a cache, and there is no cache.
func (v *validator) datastoreIsRunBySomething(p string, d schema.Datastore, m *schema.Manifest) {
	if d.Stance == schema.StanceGolden || d.Name == "" || d.Provider != "" {
		// A golden store's container is the engine's own.
		//
		// A store naming a PROVIDER is left alone for a different reason, and
		// it is a limit rather than a check. That provider is somebody else's
		// implementation, it may be a managed store with an address the
		// environment can already reach, and refusing it here would refuse a
		// correct manifest for a build this one knows nothing about. What
		// this build does with such a store is nothing: it opens a datastore
		// provider for a golden and for no other stance, because a provider
		// is what refreshes, masks, verifies and branches one. So the
		// fidelity report says out loud that it could not check it, rather
		// than this refusing it or either of them pretending.
		return
	}
	if hasService(m, d.Name) {
		return
	}
	v.add(p+".name",
		fmt.Sprintf("The datastore %q declares the stance %s and nothing in antifailure.yaml runs it.", d.Name, d.Stance),
		fmt.Sprintf("Declare a service called %s running the store's image, which is how an app copy starts a store it has no database copy of. Naming a provider is the other way out and this build does not start one for you: the fidelity report then says it could not check the store rather than counting it. Without either, the app copy comes up with the store declared and no store in it.", d.Name))
}

// hasService reports whether the manifest declares a service by that name.
func hasService(m *schema.Manifest, name string) bool {
	if m == nil {
		return false
	}
	for i := range m.Services {
		if m.Services[i].Name == name {
			return true
		}
	}
	return false
}

// primaryDatastore keeps the entry database: normalizes into in agreement with
// database: itself.
//
// Overwriting a declared primary would be the silent behaviour this whole
// change exists to remove: somebody writes neon under datastores and docker
// under database, and one of the two answers wins without a word.
func (v *validator) primaryDatastore(p string, d schema.Datastore, m *schema.Manifest) {
	if d.Engine != DefaultDatastoreEngine {
		v.add(p+".engine",
			fmt.Sprintf("The datastore named %s runs %s, and the database: block is Postgres.", schema.PrimaryDatastore, d.Engine),
			"primary is the entry database: normalizes into. Declare another datastore under its own name.")
	}
	if d.Stance != "" && d.Stance != schema.StanceGolden {
		v.add(p+".stance",
			fmt.Sprintf("The datastore named %s declares the stance %s, and the database: block is a golden.", schema.PrimaryDatastore, d.Stance),
			"The primary database is masked, verified and branched. That is what database: has always meant, and it is not something this entry can change.")
	}
	if m.Database != nil && d.SourceURLEnv != "" && m.Database.SourceURLEnv != "" &&
		d.SourceURLEnv != m.Database.SourceURLEnv {
		v.add(p+".source_url_env",
			fmt.Sprintf("The datastore named %s reads %s and database.source_url_env names %s.", schema.PrimaryDatastore, d.SourceURLEnv, m.Database.SourceURLEnv),
			"They are the same store, so they cannot have two different sources. Set one of them, or set both to the same variable.")
	}
	if m.Database != nil && d.Provider != "" && d.Provider != string(m.Database.Provider) {
		v.add(p+".provider",
			fmt.Sprintf("The datastore named %s says provider %s and database.provider says %s.", schema.PrimaryDatastore, d.Provider, m.Database.Provider),
			"They are the same store. Set one of them, or set both to the same value.")
	}
}

func knownStance(s schema.DatastoreStance) bool {
	for _, k := range schema.AllDatastoreStances() {
		if s == k {
			return true
		}
	}
	return false
}

// orUnnamed keeps a message readable for the store that has no name yet, which
// is reported separately and should not turn every other message about it into
// a pair of empty quotes.
func orUnnamed(name string) string {
	if name == "" {
		return "with no name"
	}
	return name
}

// databaseProvider is the manifest's database provider, where a missing
// database section or an empty provider is docker, which is how the rest of
// the system reads them.
func databaseProvider(m *schema.Manifest) schema.DBProvider {
	if m == nil || m.Database == nil || m.Database.Provider == "" {
		return schema.DBDocker
	}
	return m.Database.Provider
}

func (v *validator) egress(m *schema.Manifest) {
	e := m.Egress
	if e == nil {
		return
	}
	if e.Default == schema.ModeAllow {
		v.add("egress.default",
			"The default egress mode is allow, so the app copy can reach the whole internet.",
			"This is how a preview app copy emails a real customer. Set it to block and add rules for the hosts you need.")
	}
	// Emulate is the one mode a default cannot express, because the emulator
	// is named on the rule and a default names no rule. The schema still
	// lists it in both enums, which is deliberate: the two enums are required
	// to agree so that a sentence claiming to name every mode can be checked
	// against one list, and the check that a mode is usable where it was
	// written belongs here rather than in a document that cannot say why.
	if e.Default == schema.ModeEmulate {
		v.add("egress.default",
			"The default egress mode is emulate, and a default names no emulator.",
			"Emulate answers from a named emulator, and the name lives on a rule. "+
				"Set the default to block and write an emulate rule for each host an emulator answers for.")
	}

	// Sandbox is the other mode a default cannot express, and for a worse
	// reason than emulate's. The credential is named on a rule, a default
	// names none, and the sidecar substitutes nothing when it has nothing to
	// substitute: the request leaves exactly as the application wrote it,
	// credential included, for whatever host it named. So a sandbox default is
	// the allow default refused above, under a word that sounds safe, and it
	// was accepted.
	if e.Default == schema.ModeSandbox {
		v.add("egress.default",
			"The default egress mode is sandbox, and a default names no credential.",
			"With no credential to substitute, a sandbox request leaves as the application wrote it, so a sandbox default "+
				"reaches the whole internet exactly as allow would. Set the default to block and write a sandbox rule, "+
				"with its credential, for each provider that has a sandbox.")
	}

	seen := map[string]int{}
	for i := range e.Rules {
		r := &e.Rules[i]
		base := fmt.Sprintf("egress.rules[%d]", i)

		if !validHostPattern(r.Host) {
			hint := "Use a hostname, an IP address, or a wildcard such as *.example.com."
			if plain := asciiHostPattern(r.Host); plain != "" {
				hint = "Write it as " + plain + ", which is how a client sends this name."
			}
			v.add(base+".host",
				// Redacted for the reason the build allow list is.
				fmt.Sprintf("The host %q is not a valid hostname, address, or wildcard.", secret.RedactURL(r.Host)),
				hint)
		}
		if r.Host == "*" && r.Mode != schema.ModeBlock {
			v.add(base+".host",
				fmt.Sprintf("A rule matching every host is set to %s.", r.Mode),
				"Only block may match everything. Name the hosts you want to reach.")
		}
		// The same reach one label down. *.com, *.co.uk and hooks.*.com each
		// hold still only a suffix nobody owns, so the star is standing where
		// the owner's name goes and the rule reaches names registered by
		// anybody. That is the rule above arrived at by a different spelling,
		// and it walked straight past it. A leading wildcard over one owner's
		// domain is a different decision and is accepted, with its breadth
		// stated wherever it is explained: see reach.go.
		if r.Host != "*" && r.Mode != schema.ModeBlock && validHostPattern(r.Host) {
			if got, domain := reachOf(r.Host); got == reachAnybody {
				under := "under " + domain
				if domain == "" {
					under = "under every top level domain"
				}
				v.add(base+".host",
					fmt.Sprintf("The host %q puts a star where the owner's name goes, so this %s rule reaches names %s registered by anybody at all.",
						r.Host, r.Mode, under),
					"Only block may reach that far, for the reason only block may match everything. "+
						"Name the owner's domain, such as *.example.com, so the rule covers one owner's hosts.")
			}
		}
		// A wildcard allow under a platform's own domain, when the database is
		// not that platform's branch. Nothing confines such a rule to one
		// project: the application's key for production reaches the real
		// service. The sidecar's scope only confines a rule when the database
		// is a branch of that platform, so the refusal follows the same line.
		// Both allow and sandbox send the request to the real host; sandbox
		// only substitutes the Authorization header, leaving the Supabase
		// apikey header (the application's own key) untouched.
		if (r.Mode == schema.ModeAllow || r.Mode == schema.ModeSandbox) && validHostPattern(r.Host) {
			if platform, wildcard, under := policy.PlatformHostReach(r.Host); under && wildcard && string(databaseProvider(m)) != platform {
				what := fmt.Sprintf("The rule for %q allows every Supabase project", r.Host)
				if r.Mode == schema.ModeSandbox {
					what = fmt.Sprintf("The sandbox rule for %q lets requests out to every Supabase project", r.Host)
				}
				v.addCoded("egress_wildcard_platform_allow", base+".host",
					what+", and this app copy's database is not a Supabase branch, so nothing confines it to one project: the application's own Supabase key, production's included, would be sent to the real service.",
					"Emulate the storage routes instead (mode: emulate, emulator: supabase-storage, paths: [/storage/v1]) and leave the other Supabase hosts to the default block, or name the exact project host you mean to allow, such as abcdefghijklmnopqrst.supabase.co.")
			}
		}
		key := r.Host + "|" + strings.Join(r.Paths, ",") + "|" + strings.Join(r.Methods, ",")
		if prev, dup := seen[key]; dup {
			v.add(base,
				fmt.Sprintf("This rule matches exactly what rule %d matches.", prev),
				"The earlier rule wins, so this one never applies. Remove it or make it more specific.")
		}
		seen[key] = i

		if r.Mode == schema.ModeSandbox && r.Credential == "" {
			v.add(base+".credential",
				fmt.Sprintf("The sandbox rule for %q names no credential.", r.Host),
				"Name the environment variable holding the sandbox key, so that the live key tripwire has something to compare against.")
		}
		if r.Mode == schema.ModeMock && r.Fixtures != "" {
			if _, ok := confine(r.Fixtures); !ok {
				v.add(base+".fixtures",
					fmt.Sprintf("The fixtures path %q resolves outside the repository.", r.Fixtures), "")
			} else if !v.pathExists(r.Fixtures) {
				v.add(base+".fixtures",
					fmt.Sprintf("The fixtures path %q does not exist.", r.Fixtures), "")
			}
		}
		if r.Fixtures != "" && r.Mode != schema.ModeMock {
			v.add(base+".fixtures",
				fmt.Sprintf("Fixtures are only used in mock mode, and this rule is %s.", r.Mode), "")
		}
		if r.Credential != "" && r.Mode != schema.ModeSandbox {
			v.add(base+".credential",
				fmt.Sprintf("A credential is only used in sandbox mode, and this rule is %s.", r.Mode), "")
		}
		if r.Mode == schema.ModeEmulate && r.Emulator == "" {
			v.add(base+".emulator",
				fmt.Sprintf("The emulate rule for %q names no emulator.", r.Host),
				"Name the registered emulator that answers this host, such as emulator: localstack. "+
					"Emulate is routing to something a registration supplied, so a rule with nothing to route to "+
					"could only fall through to block, and a rule that silently does nothing is how somebody "+
					"comes to believe an app copy was tested against a service it never reached.")
		}
		if r.Emulator != "" && r.Mode != schema.ModeEmulate {
			v.add(base+".emulator",
				fmt.Sprintf("An emulator is only used in emulate mode, and this rule is %s.", r.Mode), "")
		}
		// Recording copies a real response, so the rule has to make a real call.
		// Anything else would keep a fixture or an invented answer as if the
		// service had said it.
		if r.Record && r.Mode != schema.ModeAllow && r.Mode != schema.ModeSandbox {
			v.add(base+".record",
				fmt.Sprintf("Recording keeps a copy of a real response, so the rule must make a real call, and this rule is %s.", r.Mode),
				"Use mode allow or sandbox for the rule that records, or remove record: true. "+
					"The other modes do not reach the real service, so there is no real response to keep.")
		}
		if r.RateLimit != "" {
			if _, _, err := ParseRate(r.RateLimit); err != nil {
				v.add(base+".rate_limit",
					fmt.Sprintf("The rate limit %q is not valid.", r.RateLimit),
					"Use a count and a unit, for example 10/s or 600/m.")
			}
			if r.Mode != schema.ModeAllow && r.Mode != schema.ModeSandbox {
				v.add(base+".rate_limit",
					fmt.Sprintf("A rate limit applies to allow and sandbox, and this rule is %s.", r.Mode), "")
			}
		}
		// A mode that names a port Antifailure cannot read inside.
		//
		// Everything outside HTTP reaches an environment as an opaque byte
		// stream: the sidecar decides it on the server name in the TLS
		// handshake and forwards it without seeing a request. Four of the six
		// modes need a request. Accepting one here and quietly behaving like
		// allow is the defect this file exists to prevent, and for sandbox it
		// is worse than a wrong label: forwarding without replacing the
		// credential sends the application's own key to the real provider.
		//
		// Refused at the manifest, where the author can read it, rather than
		// only at the connection, where it appears in a decision log after a
		// broker call has already failed.
		if proto, isStream := streamProtocolFor(r.Host); isStream {
			if reason := streamModeRefusal(r.Mode); reason != "" {
				v.add(base+".mode",
					fmt.Sprintf("The rule for %q is %s, and port %d carries %s, which Antifailure does not read inside.",
						r.Host, r.Mode, proto.Port, proto.Name),
					reason)
			}
		}
		if r.Mode == schema.ModeSynth {
			v.add(base+".mode",
				fmt.Sprintf("The rule for %q uses synth, so any task that touches it reports unverified rather than pass.", r.Host),
				"Synth is an escape hatch for exploration. Write a fixture before you rely on the result.")
		}
	}
}

func (v *validator) personas(m *schema.Manifest) {
	names := map[string]bool{}
	emails := map[string]int{}
	phones := map[string]int{}
	for i := range m.Personas {
		p := &m.Personas[i]
		base := fmt.Sprintf("personas[%d]", i)
		if names[p.Name] {
			v.add(base+".name", fmt.Sprintf("Two test users are both named %q.", p.Name), "")
		}
		names[p.Name] = true

		if prev, dup := emails[p.Email]; dup {
			v.add(base+".email",
				fmt.Sprintf("Test users %q and %q share the address %q.", m.Personas[prev].Name, p.Name, p.Email),
				"Each test user needs its own address, because the inbox routes messages by recipient.")
		}
		emails[p.Email] = i

		if !validEmail(p.Email) {
			v.add(base+".email", fmt.Sprintf("The address %q is not valid.", p.Email), "")
		}
		if p.Login == schema.LoginSMSCode {
			v.add(base+".login",
				fmt.Sprintf("Test user %q logs in with an SMS code.", p.Name),
				"The message provider must be set to capture mode for the runner to read it.")
		}
		if p.Phone != "" {
			if prev, dup := phones[p.Phone]; dup {
				// The inbox routes a text by recipient exactly as it routes
				// mail by recipient, so two personas on one number means each
				// can read the other's code.
				v.add(base+".phone",
					fmt.Sprintf("Test users %q and %q share the number %q.",
						m.Personas[prev].Name, p.Name, p.Phone),
					"Each test user needs its own number, because the inbox routes messages by recipient.")
			}
			phones[p.Phone] = i
		}
	}
}

// security checks the access-probe fixtures: a fixture must name a real object
// and a real owner, and a fixture that names a persona must name one the
// manifest declares. A fixture the runner cannot reach or cannot attribute is a
// probe that would silently do nothing, which is the dead check this suite
// exists to prevent, so it is refused at read time rather than skipped at run
// time.
func (v *validator) security(m *schema.Manifest) {
	if m.Security == nil || m.Security.Access == nil {
		return
	}
	personas := map[string]bool{}
	for _, p := range m.Personas {
		personas[p.Name] = true
	}
	// A fixture is identified by its route and id together: the same route with
	// two ids is two objects, and the same id at two routes is two objects, but
	// the same route and id twice is one object declared twice, which would only
	// re-ask the same question and inflate a finding's count.
	seen := map[string]int{}
	for i := range m.Security.Access.Objects {
		o := &m.Security.Access.Objects[i]
		base := fmt.Sprintf("security.access.objects[%d]", i)

		if strings.TrimSpace(o.Route) == "" {
			v.add(base+".route",
				"An access object names no route.",
				"Give the object's location template, for example /api/orders/{id}.")
		} else if !strings.HasPrefix(o.Route, "/") {
			v.add(base+".route",
				fmt.Sprintf("The route %q does not start with a slash.", o.Route),
				"Give a path from the application root, for example /api/orders/{id}.")
		}
		if strings.TrimSpace(o.ID) == "" {
			v.add(base+".id",
				"An access object names no id.",
				"Give the concrete id of one seeded object, so a refusal proves a boundary held rather than that the id was invented.")
		}
		if strings.TrimSpace(o.ObjectClass) == "" {
			v.add(base+".object_class",
				"An access object has no object_class.",
				"Give a category label such as \"another customer's order\". It is a label and never an id or a value.")
		}
		if strings.TrimSpace(o.Canary) == "" {
			v.add(base+".canary",
				"An access object plants no canary.",
				"Give the token the application's seed planted into the object, so a leak is proven by the canary coming back rather than guessed from a status code.")
		}
		if o.CanaryKind != "" && o.CanaryKind != schema.CanaryPII && o.CanaryKind != schema.CanarySecret {
			v.add(base+".canary_kind",
				fmt.Sprintf("The canary_kind %q is not one this suite understands.", o.CanaryKind),
				"Use pii for another party's data or secret for a planted credential.")
		}

		key := o.Route + " " + o.ID
		if prev, dup := seen[key]; dup {
			v.add(base,
				fmt.Sprintf("Access objects %d and %d both declare the object %q at %q.", prev, i, o.ID, o.Route),
				"Declare each object once; the same route and id twice only re-asks the same question.")
		}
		seen[key] = i

		owner := o.Owner
		named := owner.Persona != "" || owner.Tenant != "" || owner.User != "" || owner.Role != ""
		if !named {
			v.add(base+".owner",
				"An access object names no owner.",
				"Name a declared test user, or give an explicit tenant, user or role, so a cross-owner reach can be told from a self read.")
		}
		if owner.Persona != "" && !personas[owner.Persona] {
			v.add(base+".owner.persona",
				fmt.Sprintf("The owner %q is not a declared test user.", owner.Persona),
				"Check the spelling against the test user names, or give an explicit owner instead.")
		}
	}
}

// auth checks that the configured adapter has what it needs.
//
// Every rule here prevents a failure that would otherwise happen much later,
// after a golden refresh, when the branch is up and the agent cannot sign in.
// The cost of finding out at `af doctor` time rather than then is the whole
// reason this function exists.
func (v *validator) auth(m *schema.Manifest) {
	a := m.Auth
	if a == nil {
		return
	}

	hosted := map[schema.AuthAdapter]bool{
		schema.AuthSupabaseAPI: true, schema.AuthClerk: true,
		schema.AuthAuth0: true, schema.AuthWorkOS: true,
	}

	switch a.Adapter {
	case schema.AuthSeed:
		if !m.HasPostgres() {
			v.add("auth.adapter", "The seed adapter needs a database, but database.provider is none.", "")
		}
		if strings.TrimSpace(a.Seed) == "" {
			v.add("auth.seed",
				"The seed adapter is selected and no command is configured.",
				"Set auth.seed to the command that creates a test user.")
		}
	case schema.AuthDirect:
		if a.Table == nil {
			// Not an error: detection can describe the table from the live
			// schema. Worth saying, because detection guesses and this does
			// not.
			v.add("auth.table",
				"The direct adapter is selected and no table is described.",
				"Add auth.table with the users table's name and columns, or leave "+
					"auth.adapter unset so detection reads them from the database.")
		} else if strings.TrimSpace(a.Table.Name) == "" {
			v.add("auth.table.name", "The users table has no name.", "")
		}
	case schema.AuthSupabaseAPI:
		if strings.TrimSpace(a.URL) == "" {
			v.add("auth.url",
				"The Supabase auth API adapter is selected and no project URL is set.",
				"Set auth.url to the project's API root, for example https://abc.supabase.co.")
		}
	case schema.AuthAuth0:
		if strings.TrimSpace(a.Domain) == "" {
			v.add("auth.domain",
				"The Auth0 adapter is selected and no tenant domain is set.",
				"Set auth.domain to the tenant, for example dev-abc123.us.auth0.com.")
		}
	}

	if hosted[a.Adapter] {
		if strings.TrimSpace(a.TokenEnv) == "" {
			v.add("auth.token_env",
				fmt.Sprintf("The %s adapter needs an admin token and none is named.", a.Adapter),
				"Set auth.token_env to the variable holding it. The variable name, never the token.")
		}
		if !a.Sandbox {
			// The same refusal AF-DB-020 makes at run time, made early. A
			// hosted adapter with no sandbox has nowhere to put a persona
			// except the production tenant.
			v.add("auth.sandbox",
				fmt.Sprintf("The %s adapter is selected and auth.sandbox is not set.", a.Adapter),
				"Point it at a sandbox, development or staging tenant and set "+
					"auth.sandbox: true. Without one the only tenant left is production.")
		}
	}

	if a.TokenEnv != "" && looksLikeACredential(a.TokenEnv) {
		v.add("auth.token_env",
			"auth.token_env holds something shaped like a credential rather than a variable name.",
			"Put the variable's NAME here and the credential in that variable.")
	}

	for key, names := range map[string][]string{"sessions": a.Sessions, "keep_sessions": a.KeepSessions} {
		for i, name := range names {
			if strings.Count(name, ".") > 1 || strings.TrimSpace(name) == "" {
				v.add(fmt.Sprintf("auth.%s[%d]", key, i),
					fmt.Sprintf("%q is not a table name.", name),
					"Write it as table or schema.table.")
			}
		}
	}
	full := func(name string) string {
		if strings.Contains(name, ".") {
			return name
		}
		return "public." + name
	}
	for i, name := range a.KeepSessions {
		if slices.ContainsFunc(a.Sessions, func(s string) bool { return full(s) == full(name) }) {
			v.add(fmt.Sprintf("auth.keep_sessions[%d]", i),
				fmt.Sprintf("%q is in auth.sessions as well.", name),
				"One empties the table and the other keeps it. Remove it from one of them.")
		}
	}

	if a.Password != nil && a.Password.MinLength > 128 {
		v.add("auth.password.min_length",
			"A minimum password length above 128 is longer than most applications accept.", "")
	}
}

// looksLikeACredential reports whether a value is a secret rather than the
// name of the variable holding one.
//
// A generated token is long, mixed case and often prefixed. A variable name is
// short, upper case and underscored. The test is deliberately loose, because
// the cost of a false positive is one confused message and the cost of a false
// negative is a credential committed to a repository.
func looksLikeACredential(value string) bool {
	if len(value) < 20 {
		return false
	}
	for _, prefix := range []string{"sk_", "sk-", "pk_", "eyJ", "ey", "whsec_", "Bearer "} {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	upper := strings.ToUpper(value)
	return value != upper && !strings.Contains(value, " ")
}

func (v *validator) workflows(m *schema.Manifest) {
	personas := map[string]bool{}
	for _, p := range m.Personas {
		personas[p.Name] = true
	}
	names := map[string]bool{}
	// The surface the first workflow named, and which workflow that was, so a
	// disagreement can name both sides rather than only the second one.
	var first schema.Surface
	var firstName string
	for i := range m.Workflows {
		w := &m.Workflows[i]
		base := fmt.Sprintf("workflows[%d]", i)
		v.alternativeControls(base, w.Name, w.Control, w.AlternativeControls, w.Expect)
		if w.Control != "" && (strings.TrimSpace(w.Control) == "" || w.Surface == schema.SurfaceWeb && len(w.AlternativeControls) == 0) {
			v.add(base+".control", fmt.Sprintf("Task %q cannot select this control.", w.Name), "Use a visible button. Web tasks also require alternative_controls and expect.")
		}
		if names[w.Name] {
			v.add(base+".name", fmt.Sprintf("Two tasks are both named %q.", w.Name), "")
		}
		names[w.Name] = true

		// The surface this workflow drives, refused here rather than only in
		// the runner. Two gates at two layers, and neither is redundant: this
		// one gives a person an answer at validation time and names what this
		// build can actually drive, and the runner's assertAvailable is the
		// backstop that makes a green run impossible for a surface nothing
		// drove. A run has to get past both.
		switch {
		case w.Surface == schema.SurfaceTerminal:
			// Named rather than lumped in with an unknown value, because
			// somebody writing this has understood the product correctly and
			// only written it in the wrong list.
			v.add(base+".surface",
				fmt.Sprintf("Task %q sets surface to terminal.", w.Name),
				"Write a terminal task in terminal_workflows instead. It needs a program to run where this one needs a test user to sign in as, so the two do not share an entry.")
		case !schema.IsSurface(w.Surface):
			v.add(base+".surface",
				fmt.Sprintf("Task %q drives %q, which is not a surface.", w.Name, w.Surface),
				"The surfaces are: "+strings.Join(schema.SurfaceNames(schema.Surfaces), ", ")+".")
		case !schema.CanDrive(w.Surface):
			// The surface is real and this build has no driver for it. That is
			// a different fact from a typo and it gets a different sentence,
			// because the manifest is allowed to name a surface the product
			// knows before a build can drive it.
			v.add(base+".surface",
				fmt.Sprintf("Task %q drives %q, and this build has no driver for it.", w.Name, w.Surface),
				"This build drives: "+strings.Join(schema.SurfaceNames(schema.DriveableSurfaces), ", ")+".")
		}

		// The runner dispatches ONE driver per run and hands it the whole
		// workflow list, so a manifest whose workflows drive different
		// surfaces has no single answer to give it. Refused here rather than
		// left to the runner, because the runner would silently drive them all
		// as whichever surface won, and a workflow driven on the wrong surface
		// fails for a reason nothing in the report could name.
		if first != "" && w.Surface != "" && w.Surface != first {
			v.add(base+".surface",
				fmt.Sprintf("Task %q drives %q and %q drives %q.", w.Name, w.Surface, firstName, first),
				"One run drives one surface, because the runner starts one driver for the whole list. Put them in separate antifailure.yaml files, or run them as separate checks.")
		}
		if first == "" && w.Surface != "" {
			first, firstName = w.Surface, w.Name
		}

		if w.Persona == "" {
			v.add(base+".persona",
				fmt.Sprintf("Task %q names no test user and antifailure.yaml declares none.", w.Name),
				"Add a test user under `personas` so that the agent has an account to log in as.")
		} else if !personas[w.Persona] {
			v.add(base+".persona",
				fmt.Sprintf("Task %q runs as %q, which is not a declared test user.", w.Name, w.Persona),
				"Check the spelling against the test user names.")
		}
		// The several-sessions form. Every name has to be a persona for the
		// same reason the single one does, and the same name twice is a
		// second sign-in that either fails or, worse, replaces the first
		// session with an identical one and proves nothing about holding two.
		if n := len(w.Personas); n > 0 && w.Persona != w.Personas[n-1] {
			// Normalisation fills an empty persona in from the list, so the
			// two disagreeing here means the author wrote both. The list is
			// the order of signing in and its last entry is who the workflow
			// acts as; a separate persona naming somebody else is a workflow
			// with two different answers to "as whom".
			v.add(base+".persona",
				fmt.Sprintf("Task %q sets persona to %q and personas ending in %q.",
					w.Name, w.Persona, w.Personas[n-1]),
				"Name the sessions in personas only. The last one is the test user the task acts as.")
		}
		seen := map[string]bool{}
		for j, name := range w.Personas {
			field := fmt.Sprintf("%s.personas[%d]", base, j)
			if !personas[name] {
				v.add(field,
					fmt.Sprintf("Task %q signs in as %q, which is not a declared test user.", w.Name, name),
					"Check the spelling against the test user names.")
			}
			if seen[name] {
				v.add(field,
					fmt.Sprintf("Task %q signs in as %q twice.", w.Name, name),
					"Name each test user once; the sessions accumulate in one browser.")
			}
			seen[name] = true
		}
		// The personality pin is HOW the agent behaves, independent of the
		// persona it signs in as. It must name a built in, because an unknown
		// one would silently fall back to neutral and the author would never
		// learn the pin did nothing.
		if w.Personality != "" && !schema.IsBuiltInPersonality(w.Personality) {
			v.add(base+".personality",
				fmt.Sprintf("Task %q pins the personality %q, which is not a built in personality.", w.Name, w.Personality),
				"Use one of: "+strings.Join(schema.BuiltInPersonalityIDs, ", ")+".")
		}
		if w.Budget != nil {
			if _, err := ParseDuration(w.Budget.Duration); err != nil {
				v.add(base+".budget.duration",
					fmt.Sprintf("The budget duration %q is not a duration.", w.Budget.Duration), "")
			}
		}
		// The agent plans from this text, so a description that names no goal
		// produces a workflow that wanders. Ten characters is the schema's
		// floor; three words is the smallest phrase that can carry a verb, an
		// object, and an outcome.
		if len(strings.TrimSpace(w.Description)) < 10 || len(strings.Fields(w.Description)) < 4 {
			v.add(base+".description",
				fmt.Sprintf("The description of %q is too short to plan from.", w.Name),
				"Say what a person would do and what proves it worked. The agent plans from this text.")
		}
	}
}

// terminalWorkflows checks the cross field rules a terminal workflow has and
// the schema cannot express.
//
// The bounds pass already refuses a missing command, an empty expectation list
// and a screen outside its range, straight from the published schema. What is
// here is everything that needs to look at more than one field at once, or at
// the other list.
func (v *validator) terminalWorkflows(m *schema.Manifest) {
	// Names are one namespace across both lists. A name is what --only selects
	// and what the report prints against a verdict, so two workflows answering
	// to one name is a run whose report cannot be read and a --only that runs
	// something the author did not mean.
	names := map[string]bool{}
	for _, w := range m.Workflows {
		names[w.Name] = true
	}
	seen := map[string]bool{}
	for i := range m.TerminalWorkflows {
		w := &m.TerminalWorkflows[i]
		base := fmt.Sprintf("terminal_workflows[%d]", i)
		approved := map[string]bool{w.Control: true}
		v.alternativeControls(base, w.Name, w.Control, w.AlternativeControls, w.Expect)
		if w.NestedControls != nil {
			invalid := len(w.NestedControls) != 1 ||
				w.Control == "" || len(w.Expect) == 0 || len(w.Input) > 0 || len(w.FollowControls) > 0
			for after, controls := range w.NestedControls {
				invalid = invalid || (w.Control != after && !slices.Contains(w.AlternativeControls, after)) ||
					len(controls) < 2 || len(controls)+len(w.AlternativeControls) > 8
				seen := map[string]bool{}
				for _, label := range controls {
					invalid = invalid || strings.TrimSpace(label) == "" || seen[label]
					seen[label] = true
				}
			}
			if invalid {
				v.add(base+".nested_controls", "A second menu needs exactly one approved opening label and distinct choices under it.", "Write it as {Delivery: [Standard, Express]}. Set control and expect. Omit input and follow_controls, and approve two to eight paths in total.")
			}
		}
		if len(w.AlternativeControls) > 0 && len(w.FollowControls) > 0 {
			v.add(base+".alternative_controls", "Opening choices cannot include later menu steps.", "Omit follow_controls.")
		}
		for _, label := range w.FollowControls {
			if w.Control == "" || strings.TrimSpace(label) == "" || approved[label] {
				v.add(base+".follow_controls", fmt.Sprintf("Task %q needs distinct menu labels after its opening control.", w.Name), "Set control and list each additional label once.")
				break
			}
			approved[label] = true
		}
		if w.Control != "" && (strings.TrimSpace(w.Control) == "" || len(w.Input) > 0) {
			v.add(base+".control", fmt.Sprintf("Task %q cannot select this control.", w.Name), "Give a visible menu label and omit input when choosing a menu entry.")
		}
		if names[w.Name] || seen[w.Name] {
			v.add(base+".name",
				fmt.Sprintf("Two tasks are both named %q.", w.Name),
				"Names are shared between workflows (your tasks) and terminal_workflows, because a name is what --only selects and what the report prints.")
		}
		seen[w.Name] = true

		// The same floor the browser workflows have, for the same reason: the
		// description is what a reader of the report is told this workflow was
		// for, and three words cannot carry a verb, an object and an outcome.
		if len(strings.TrimSpace(w.Description)) < 10 || len(strings.Fields(w.Description)) < 4 {
			v.add(base+".description",
				fmt.Sprintf("The description of %q is too short to read in a report.", w.Name),
				"Say what a person would do at the terminal and what proves it worked.")
		}

		// There is deliberately no hand written check on budget.duration here.
		// The schema's own pattern is ^[0-9]+(s|m)$, which is STRICTLY NARROWER
		// than ParseDuration accepts, so a second check reading the parser
		// could never fire on a value the bounds pass had already let through:
		// it would be a rule that looks like enforcement and enforces nothing,
		// which is the exact shape this package keeps finding in itself. The
		// pattern is enforced by the bounds pass and measured by
		// TestEverySchemaConstraintIsEnforced, and a mutation table proved the
		// hand written version dead before it was deleted.

		// THE CHECK THAT CANNOT SAY NO, refused before it can be written. A
		// pseudo terminal echoes what is typed into it, so on a screen the
		// driver's own keystrokes are drawn before the program has done
		// anything. An expectation naming exactly what the workflow types is
		// therefore satisfied by the workflow itself: it passes against a
		// program that printed nothing at all, and it passes against a program
		// that is completely broken. That is worse than having no expectation,
		// because it looks like one.
		if w.Screen != nil {
			typed := map[string]bool{}
			for _, in := range w.Input {
				typed[strings.ToLower(strings.TrimSpace(in))] = true
			}
			for j, e := range w.Expect {
				want := strings.ToLower(strings.TrimSpace(strings.Trim(strings.TrimSpace(e), `"`)))
				if want != "" && typed[want] {
					v.add(fmt.Sprintf("%s.expect[%d]", base, j),
						fmt.Sprintf("Task %q expects %q and also types it.", w.Name, e),
						"A terminal echoes what is typed into it, so that expectation is met by this task rather than by the program. Expect something the program draws.")
				}
			}
		}

		v.terminalNever(w, base)
	}
}

// terminalNever refuses the entries in `never` that decide the verdict before
// the program has run. Each one is a workflow whose outcome is a fact about
// the manifest rather than about the program, which is the shape the echo
// rule above refuses for an expectation.
//
// The matching here is the runner's own, `firstShown` in
// runner/src/workflow.ts: case and runs of whitespace forgiven, surrounding
// double quotes optional. A looser rule here would refuse manifests the runner
// would have judged fine, and a stricter one would let through the very
// workflows these refusals exist for.
func (v *validator) terminalNever(w *schema.TerminalWorkflow, base string) {
	for j, n := range w.Never {
		path := fmt.Sprintf("%s.never[%d]", base, j)
		needle := neverText(n)
		// The schema's minLength counts characters and a run of spaces has
		// some. The runner finds nothing for such an entry, so it is a
		// declaration that can never fire, which reads as a guard and is not.
		if needle == "" {
			v.add(path,
				fmt.Sprintf("Task %q declares a blank entry in never.", w.Name),
				"Name the text the program must never show, such as the error it prints when it goes wrong.")
			continue
		}
		// A quoted expectation is required on screen character for character,
		// so one that contains a forbidden string shows it whenever it is met:
		// the workflow fails if the program works and fails if it does not.
		// Unquoted expectations are matched by their sense, which can be met
		// without the forbidden words, so they are not a contradiction.
		for _, e := range w.Expect {
			if want, quoted := quotedText(e); quoted && strings.Contains(want, needle) {
				v.add(path,
					fmt.Sprintf("Task %q expects %q and says it must never show %q.", w.Name, e, n),
					"The expectation contains what must never show, so the task fails exactly when the program does what it expects. Remove one of them.")
				break
			}
		}
		// On a screen the driver's own keystrokes are echoed, so a forbidden
		// string the workflow types is shown by the workflow itself, and a
		// program that did nothing wrong fails. A key name in angle brackets
		// is set aside, since `<enter>` is a key and not the word enter, and
		// only a name the runner knows: anything else in angle brackets, like
		// `<html>`, is typed as written and so echoed as written.
		if w.Screen == nil {
			continue
		}
		for _, in := range w.Input {
			if strings.Contains(typedText(in), needle) {
				v.add(path,
					fmt.Sprintf("Task %q types %q and says it must never show %q.", w.Name, in, n),
					"A terminal echoes what is typed into it, so the task would show that text itself and fail a program that did nothing wrong. Name something only the program prints.")
				break
			}
		}
	}
}

// quotedText is an expectation's required text when it is the quoted form,
// normalised the way the runner compares it.
func quotedText(expect string) (string, bool) {
	t := strings.TrimSpace(expect)
	if len(t) < 3 || !strings.HasPrefix(t, `"`) || !strings.HasSuffix(t, `"`) {
		return "", false
	}
	return foldSpace(t[1 : len(t)-1]), true
}

// neverText is an entry of `never` as the runner compares it: quotes
// optional, case and runs of whitespace forgiven.
func neverText(n string) string {
	if q, ok := quotedText(n); ok {
		return q
	}
	return foldSpace(n)
}

// bracketed matches a token in angle brackets, which is how a key is named in
// a terminal workflow's input when it names one.
var bracketed = regexp.MustCompile(`<([^<>]+)>`)

// terminalKeys are the names runner/src/drivers/keys.ts sends as keys, besides
// ctrl-a through ctrl-z. Anything else in angle brackets is typed literally.
// TestTerminalKeysMatchTheRunner holds this list to that file, because a name
// only one side knew would either refuse a workflow over a key it never echoes
// or let one through that echoes its own forbidden text.
var terminalKeys = map[string]bool{
	"enter": true, "return": true, "tab": true, "backtab": true,
	"esc": true, "escape": true, "space": true, "backspace": true,
	"delete": true, "insert": true, "pageup": true, "pagedown": true,
	"f1": true, "f2": true, "f3": true, "f4": true, "f5": true, "f6": true,
	"f7": true, "f8": true, "f9": true, "f10": true, "f11": true, "f12": true,
	"up": true, "down": true, "right": true, "left": true, "home": true, "end": true,
}

var ctrlKey = regexp.MustCompile(`^ctrl-[a-z]$`)

// typedText is what a typed entry puts on an echoing screen, as text: every
// key name the runner knows becomes a break between words, and every other
// bracketed token stays, because the runner types it as it is written.
func typedText(in string) string {
	return foldSpace(bracketed.ReplaceAllStringFunc(in, func(tok string) string {
		name := strings.ToLower(strings.TrimSpace(tok[1 : len(tok)-1]))
		if terminalKeys[name] || ctrlKey.MatchString(name) {
			return " "
		}
		return tok
	}))
}

func foldSpace(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// desktop ties the surface a workflow names to the application it is driven
// in, which the schema cannot do because the two facts are in different parts
// of the document.
//
// THE DEFECT THIS EXISTS FOR, and it is the last hop of the one this whole
// seam was built to close. A workflow could say `surface: desktop`, the schema
// accepted it, the validator passed it, the engine selected the desktop driver
// and the runner refused the job for want of an application to open, AFTER an
// environment had been built and paid for. The surface was nameable and the
// run was dead. The bounds pass refuses a missing kind, an unknown kind and a
// missing path straight from the published schema; what is here is the pair of
// facts neither half can see alone.
// checkCommandForbidden is every character that would make a command an
// unintended line of shell. A command names an executable and the arguments go
// in args, so a metacharacter here is a pipeline somebody pasted into the wrong
// field: refused, because running it as a program named "npm" followed by a
// literal "|" would fail in a way that reads as the tool being broken.
const checkCommandForbidden = "|&;<>$`(){}*?!\\\"'~"

// maxCheckTimeout bounds a check's timeout. The ceiling is the one an eventual
// invariant has, for the same reason: a check that holds a run for longer than
// a person waits for a verdict is a check that gets turned off rather than
// fixed.
const maxCheckTimeout = 2 * time.Hour

// checks validates what the schema cannot say about a check: that its name is
// unique across every kind of workflow, that its command is one executable and
// not a command line, that it runs inside the repository, that a service it
// names can run it, and that its timeout and inputs mean what they say.
//
// Names are one namespace with the workflows because --only selects across
// every list, and a report prints a verdict against a name. Two entries that
// share one would be a run that cannot be read and an --only that runs a thing
// the author did not mean.
func (v *validator) checks(m *schema.Manifest) {
	taken := map[string]bool{}
	for _, w := range m.Workflows {
		taken[w.Name] = true
	}
	for _, w := range m.TerminalWorkflows {
		taken[w.Name] = true
	}
	seen := map[string]bool{}
	secrets := stringSet(SecretEnvNames(m))
	for i := range m.Checks {
		c := &m.Checks[i]
		base := fmt.Sprintf("checks[%d]", i)
		seenEnv := map[string]bool{}

		switch {
		case seen[c.Name]:
			v.add(base+".name",
				fmt.Sprintf("Two checks are both named %q.", c.Name),
				"Give each check its own name. The name is what --only selects and what the report prints.")
		case taken[c.Name]:
			v.add(base+".name",
				fmt.Sprintf("The check %q has the same name as a task.", c.Name),
				"Names are shared between checks, workflows (your tasks) and terminal_workflows, because a name is what --only selects and what the report prints. Rename one of them.")
		}
		seen[c.Name] = true

		if strings.ContainsAny(c.Command, checkCommandForbidden) || strings.IndexFunc(c.Command, unicode.IsSpace) >= 0 {
			v.add(base+".command",
				fmt.Sprintf("The command of check %q is a command line, not a program.", c.Name),
				"Put the arguments in args, one per entry. A shell is never involved, so pipes, redirects and && are not available; wrap them in a script and name the script as the command.")
		}

		v.checkEnv(base, c, secrets, seenEnv)

		if c.Cwd != "" {
			if _, ok := confine(c.Cwd); !ok || hasParentSegment(c.Cwd) {
				v.add(base+".cwd",
					fmt.Sprintf("The working directory %q of check %q is outside the repository.", c.Cwd, c.Name),
					"Give a path relative to the directory holding antifailure.yaml, without a .. segment. A check runs inside the repository it is declared in.")
			}
		}

		if c.Service != "" {
			if svc, ok := checkServiceNamed(m, c.Service); !ok {
				v.add(base+".service",
					fmt.Sprintf("Check %q runs in service %q, which antifailure.yaml does not declare.", c.Name, c.Service),
					"Declared services: "+strings.Join(declaredServiceNames(m), ", ")+".")
			} else if svc.Kind == schema.ServiceCron {
				v.add(base+".service",
					fmt.Sprintf("Check %q runs in service %q, which is a cron and has no container to run anything in.", c.Name, c.Service),
					"Name a web or worker service, or leave service out and the check runs on the host.")
			}
		}

		if c.Image != "" {
			switch {
			case c.Service != "":
				v.add(base+".image",
					fmt.Sprintf("Check %q names both an image and a service.", c.Name),
					"A check runs in one place. Keep image to run it in a container of its own, or service to run it in the service's.")
			case len(c.Env) > 0:
				v.add(base+".image",
					fmt.Sprintf("Check %q names an image and asks for environment variables.", c.Name),
					"A check with an image is given no variable of the machine it runs on. Remove env, or set the value in the project's own test configuration.")
			case len(m.Services) == 0:
				v.add(base+".image",
					fmt.Sprintf("Check %q names an image, and antifailure.yaml has no service.", c.Name),
					"A check with an image runs beside the app copy. Remove image, and the check runs on the machine itself.")
			}
		}

		if c.Timeout != "" {
			d, err := ParseDuration(c.Timeout)
			switch {
			case err != nil:
				v.add(base+".timeout",
					fmt.Sprintf("The timeout %q of check %q is not a duration.", c.Timeout, c.Name),
					"Write it the way the rest of antifailure.yaml does, for example 90s, 15m or 1h.")
			case d <= 0 || d > maxCheckTimeout:
				v.add(base+".timeout",
					fmt.Sprintf("The timeout %q of check %q must be above zero and at most two hours.", c.Timeout, c.Name),
					"A check that needs longer than two hours is a job, not a check. Split it, or leave timeout out for the default of ten minutes.")
			}
		}

		for j, g := range c.Inputs {
			field := fmt.Sprintf("%s.inputs[%d]", base, j)
			if strings.HasPrefix(g, "/") || filepath.IsAbs(g) || hasParentSegment(g) {
				v.add(field,
					fmt.Sprintf("The input %q of check %q is not inside the repository.", g, c.Name),
					"Write each input as a glob relative to the directory holding antifailure.yaml, without a leading slash and without a .. segment.")
				continue
			}
			if _, err := path.Match(g, ""); err != nil {
				v.add(field,
					fmt.Sprintf("The input %q of check %q is not a valid glob.", g, c.Name),
					"Use the shell's filename pattern syntax: * matches within one directory, and ? and [...] match one character.")
			}
		}
	}
}

// checkServiceNamed finds the service a check runs in, by name.
func checkServiceNamed(m *schema.Manifest, name string) (schema.Service, bool) {
	for _, s := range m.Services {
		if s.Name == name {
			return s, true
		}
	}
	return schema.Service{}, false
}

// declaredServiceNames lists the services a manifest declares, in order, for a
// message that has to say what would have been right.
func declaredServiceNames(m *schema.Manifest) []string {
	if len(m.Services) == 0 {
		return []string{"none"}
	}
	out := make([]string, 0, len(m.Services))
	for _, s := range m.Services {
		out = append(out, s.Name)
	}
	return out
}

func (v *validator) desktop(m *schema.Manifest) {
	drives := false
	for i := range m.Workflows {
		if m.Workflows[i].Surface == schema.SurfaceDesktop {
			drives = true
			break
		}
	}

	// The two halves of the pairing, and they are different mistakes told
	// apart on purpose. A workflow with no application cannot run at all. An
	// application with no workflow is a block that will never be read, which
	// is the quieter of the two and the one that looks like a working setting:
	// somebody writes it, the run opens a browser instead, and nothing says
	// the application they named was never launched.
	if drives && m.Desktop == nil {
		v.add("desktop",
			"A task drives the desktop and no desktop application is declared.",
			"Add a `desktop` block naming the application: its kind, electron or macos, and the path to it. There is no default the way there is a default address for a browser run.")
	}
	if m.Desktop == nil {
		return
	}
	if !drives {
		v.add("desktop",
			"A desktop application is declared and no task drives it.",
			"Give a task `surface: desktop`, or remove the `desktop` block: an app nothing opens is a setting somebody will believe they have made.")
	}

	// `process` belongs to a native application and nothing reads it for an
	// Electron one, which is launched directly by its binary and never looked
	// up by name. A field in the manifest that nothing reads is the same kind
	// of dead promise as a surface nothing drives, one field wide.
	if m.Desktop.Kind == schema.DesktopElectron && m.Desktop.Process != "" {
		v.add("desktop.process",
			"An Electron application carries a process name.",
			"Remove it. `process` is how a native application is found after its bundle is opened, and an Electron application is launched directly, so nothing reads this.")
	}
}

// mobile is desktop's pairing, for the phone surfaces.
//
// THE DEFECT THIS EXISTS FOR is the one desktop above closed, and it had
// happened again one surface over. A workflow could say `surface: ios`, the
// schema accepted it, the validator passed it, the engine selected the iOS
// driver, and the runner refused the job for want of an application's
// identifier, after an environment had been built and paid for. There was not
// even a field in which to write one.
func (v *validator) mobile(m *schema.Manifest) {
	drives := false
	for i := range m.Workflows {
		if s := m.Workflows[i].Surface; s == schema.SurfaceIOS || s == schema.SurfaceAndroid {
			drives = true
			break
		}
	}
	if drives && m.Mobile == nil {
		v.add("mobile",
			"A task drives a phone and no mobile application is declared.",
			"Add a `mobile` block with the application's `id`: its bundle identifier on iOS. There is no default, because which application on the device is under test cannot be guessed.")
	}
	if m.Mobile != nil && !drives {
		v.add("mobile",
			"A mobile application is declared and no task drives it.",
			"Give a task `surface: ios`, or remove the `mobile` block: an app nothing opens is a setting somebody will believe they have made.")
	}
}

// diversity checks the personality population selection. The ranges and enums
// are enforced by the bounds pass from the schema; this is the cross field part
// the schema cannot express: an id must name a built in personality, and a
// personality is not listed twice.
func (v *validator) diversity(m *schema.Manifest) {
	d := m.Diversity
	if d == nil {
		return
	}
	seen := map[string]bool{}
	for i := range d.Personalities {
		p := d.Personalities[i]
		if p.ID == "" {
			// The schema's required rule speaks about a missing id; leave that
			// to the bounds pass rather than say it twice.
			continue
		}
		base := fmt.Sprintf("diversity.personalities[%d]", i)
		if !schema.IsBuiltInPersonality(p.ID) {
			v.add(base+".id",
				fmt.Sprintf("The personality %q is not a built in personality.", p.ID),
				"Use one of: "+strings.Join(schema.BuiltInPersonalityIDs, ", ")+".")
			continue
		}
		if seen[p.ID] {
			v.add(base+".id",
				fmt.Sprintf("The personality %q is listed twice.", p.ID),
				"List each personality once; set its weight to change how often it is drawn.")
		}
		seen[p.ID] = true
	}
}

func (v *validator) invariants(m *schema.Manifest) {
	if !m.HasPostgres() && len(m.Invariants) > 0 {
		v.add("invariants", "SQL invariants need a database, but database.provider is none.", "")
		return
	}
	names := map[string]bool{}
	for i := range m.Invariants {
		inv := &m.Invariants[i]
		base := fmt.Sprintf("invariants[%d]", i)
		if names[inv.Name] {
			v.add(base+".name", fmt.Sprintf("Two data rules are both named %q.", inv.Name), "")
		}
		names[inv.Name] = true

		if err := validateReadOnlySQL(inv.SQL); err != nil {
			v.add(base+".sql",
				fmt.Sprintf("The data rule %q is not read only: %s", inv.Name, err),
				"Write it as a single SELECT that returns the violating rows. It runs inside a read only transaction, so a write would be refused at run time as well.")
		}
		v.invariantKind(base, inv)
		if alwaysReturnsARow(inv.SQL) && inv.MustHappen {
			v.add(base+".sql",
				fmt.Sprintf("The invariant %q counts the rows instead of returning them, so it returns a row whether or not the thing happened.", inv.Name),
				"With must_happen the statement selects what the run should have made. Select those rows themselves: SELECT id FROM ... WHERE ... rather than SELECT count(*) FROM ... WHERE ....")
		} else if alwaysReturnsARow(inv.SQL) {
			v.add(base+".sql",
				fmt.Sprintf("The data rule %q counts the violations instead of returning them, so it can never hold.", inv.Name),
				"A data rule holds when its statement returns no rows, and a bare count returns one row saying zero. Select the offending rows themselves: SELECT id FROM ... WHERE ... rather than SELECT count(*) FROM ... WHERE ....")
		}
		v.invariantPolling(base, inv)
	}
}

// invariantKind refuses always where it contradicts what the rest says.
func (v *validator) invariantKind(base string, inv *schema.Invariant) {
	if !inv.Always {
		return
	}
	if inv.Timeout != "" {
		v.add(base+".always",
			fmt.Sprintf("The invariant %q says always and also has a timeout.", inv.Name),
			"A timeout says how long the rule may be false, and always says it may never be. Remove one of them.")
	}
	if inv.MustHappen {
		v.add(base+".always",
			fmt.Sprintf("The invariant %q says always and also must_happen.", inv.Name),
			"With must_happen the statement selects what the run should have made, and with always it selects what may never be there. Write two invariants.")
	}
}

// Bounds for an eventual invariant. The floor keeps a wait from polling faster
// than a read can finish, which would only load the database. The ceiling keeps
// a correctness check from holding a run for longer than a person will wait
// for a verdict, and the statement timeout already caps each individual read.
const (
	minInvariantWait    = 100 * time.Millisecond
	maxInvariantTimeout = 30 * time.Minute
)

// invariantPolling checks the wait and timeout that make an invariant eventual.
//
// Each rule is refused at load time because the alternative is a run that waits
// far longer than asked or a wait that never fires. A wait with no timeout is
// refused rather than ignored: the author meant the invariant to be eventual,
// and silently checking it once would hide that the check is not what they
// think it is.
func (v *validator) invariantPolling(base string, inv *schema.Invariant) {
	if inv.Timeout == "" {
		if inv.Wait != "" {
			v.add(base+".wait",
				fmt.Sprintf("The data rule %q sets a wait but no timeout.", inv.Name),
				"wait only means something with timeout: it is the pause between checks of a data rule that is allowed to take a while. Add a timeout, or remove the wait.")
		}
		return
	}

	timeout, err := ParseDuration(inv.Timeout)
	switch {
	case err != nil:
		v.add(base+".timeout",
			fmt.Sprintf("The timeout of data rule %q is not a duration: %s.", inv.Name, inv.Timeout),
			"Write it as a number with ms, s, m, h, or d, such as 30s or 5m.")
	case timeout <= 0 || timeout > maxInvariantTimeout:
		v.add(base+".timeout",
			fmt.Sprintf("The timeout of data rule %q is %s, which is outside the range this allows.", inv.Name, inv.Timeout),
			"Use a timeout longer than zero and no longer than 30m. A data rule that needs more time than that is a task's job to wait for, not a check on the data.")
	}

	if inv.Wait == "" {
		return
	}
	wait, err := ParseDuration(inv.Wait)
	switch {
	case err != nil:
		v.add(base+".wait",
			fmt.Sprintf("The wait of data rule %q is not a duration: %s.", inv.Name, inv.Wait),
			"Write it as a number with ms, s, m, h, or d, such as 500ms or 2s.")
	case wait < minInvariantWait:
		v.add(base+".wait",
			fmt.Sprintf("The wait of data rule %q is %s, which polls faster than a read can finish.", inv.Name, inv.Wait),
			"Use a wait of at least 100ms. Polling faster than that asks the database the same question again before it has had time to change its answer.")
	case timeout > 0 && wait >= timeout:
		v.add(base+".wait",
			fmt.Sprintf("The wait of data rule %q is %s, which is not shorter than its timeout of %s.", inv.Name, inv.Wait, inv.Timeout),
			"The wait is the pause between checks, so it has to be shorter than the timeout or the data rule is checked once at the boundary and never polled.")
	}
}

// oracle checks that a comparison somebody asked for can actually be made.
//
// Each rule here prevents a failure that would otherwise arrive after two
// environments have been built, which is minutes of Docker and two database
// branches spent to learn that a path was missing a slash.
func (v *validator) oracle(m *schema.Manifest) {
	o := m.Oracle
	if o == nil {
		return
	}

	if _, ok := oracle.ParseSeverity(o.FailOn); !ok {
		v.add("oracle.fail_on",
			fmt.Sprintf("%q is not a severity.", o.FailOn),
			"Use none, minor, major, or critical.")
	}

	if o.Baseline == schema.BaselineRef && o.BaseRef == "" {
		v.add("oracle.base_ref",
			"The baseline is an explicit ref and no ref is given.",
			"Name the branch, tag, or commit to compare against, or use baseline: merge_base.")
	}

	if len(o.Probes) == 0 && deref(o.Enabled) {
		v.add("oracle.probes",
			"oracle is on and lists no requests to send.",
			"Add at least one probe. Both versions have to receive the same requests in the same "+
				"order, so the plan is written down rather than discovered.")
	}

	names := map[string]int{}
	for i := range o.Probes {
		p := &o.Probes[i]
		base := fmt.Sprintf("oracle.probes[%d]", i)

		if prev, dup := names[p.Name]; dup {
			v.add(base+".name",
				fmt.Sprintf("Two probes are both named %q.", p.Name),
				fmt.Sprintf("The first is oracle.probes[%d]. The name is how a difference is "+
					"reported, so two of them make a report nobody can act on.", prev))
		}
		names[p.Name] = i

		if !strings.HasPrefix(p.Path, "/") {
			v.add(base+".path",
				fmt.Sprintf("The path %q does not start with a slash.", p.Path),
				"A probe path is a path and a query, such as /orders?limit=10.")
		}
		if p.Body != "" && p.Method == http.MethodGet {
			v.add(base+".body",
				fmt.Sprintf("Probe %q is a GET and declares a body.", p.Name),
				"Most servers ignore a body on a GET, so this would be sent and have no effect. "+
					"Set a method, or move the values into the query.")
		}
		if p.Body != "" && jsonContentType(p.Headers) && !json.Valid([]byte(p.Body)) {
			v.add(base+".body",
				fmt.Sprintf("Probe %q declares a JSON content type and a body that is not JSON.", p.Name),
				"Both versions would refuse it identically, so the comparison would prove nothing.")
		}
		for name, value := range p.Headers {
			if looksLikeACredential(value) {
				v.add(base+".headers",
					fmt.Sprintf("The header %q on probe %q carries what looks like a credential.", name, p.Name),
					"A probe is committed to the repository. Credentials come from the secrets "+
						"subsystem; a probe that needs a session should sign in through one.")
			}
		}
	}

	if o.Ignore != nil {
		for i, f := range o.Ignore.Fields {
			if !oracle.ValidPattern(f) {
				v.add(fmt.Sprintf("oracle.ignore.fields[%d]", i),
					fmt.Sprintf("%q is not a field path.", f),
					"Write $.field, $.list[0].field, $.list[*].field, $..field, or $.object.*.")
			}
		}
	}

	if o.Database != nil {
		if !m.HasPostgres() && deref(o.Database.Enabled) {
			v.add("oracle.database.enabled", "The oracle cannot compare databases when database.provider is none.", "")
		}
		for i, t := range append(append([]string(nil), o.Database.Tables...), o.Database.Exclude...) {
			if strings.Count(t, ".") > 1 {
				key := "oracle.database.tables"
				if i >= len(o.Database.Tables) {
					key = "oracle.database.exclude"
				}
				v.add(key,
					fmt.Sprintf("%q is not a table pattern.", t),
					"Write a table name, or schema.table, with an asterisk for either half.")
			}
		}
	}
}

// jsonContentType reports whether a probe declares a JSON body.
func jsonContentType(headers map[string]string) bool {
	for k, v := range headers {
		if strings.EqualFold(k, "content-type") {
			lower := strings.ToLower(v)
			return strings.Contains(lower, "json")
		}
	}
	return false
}

// ui checks the one part of the block a shape cannot: a duration that parses
// and is worth starting a browser for.
func (v *validator) ui(m *schema.Manifest) {
	if m.UI == nil || m.UI.Duration == "" {
		return
	}
	if d, err := ParseDuration(m.UI.Duration); err != nil || d <= 0 {
		v.add("ui.duration", fmt.Sprintf("The interface duration %q is not a duration.", m.UI.Duration),
			"Write it as 90s or 5m, or set ui.enabled to false to skip the inspection.")
	}
}

func (v *validator) explore(m *schema.Manifest) {
	e := m.Explore
	if e == nil {
		return
	}
	if e.Enabled && len(e.Goals) == 0 {
		v.add("explore.goals",
			"Exploration is enabled and lists no goals.",
			"Add a goal saying what somebody is trying to do, or set explore.enabled to false.")
	}
	personas := map[string]bool{}
	for _, p := range m.Personas {
		personas[p.Name] = true
	}
	workflows := map[string]bool{}
	for _, w := range m.Workflows {
		workflows[w.Name] = true
	}
	names := map[string]bool{}
	seeds := map[string]string{}
	for i := range e.Goals {
		g := &e.Goals[i]
		base := fmt.Sprintf("explore.goals[%d]", i)
		if names[g.Name] {
			v.add(base+".name", fmt.Sprintf("Two goals are both named %q.", g.Name), "")
		}
		names[g.Name] = true
		// A goal and a workflow with one name would produce two results a
		// person cannot tell apart in a report, and 'af explore --only' and
		// 'af test --only' would each match something different.
		if workflows[g.Name] {
			v.add(base+".name",
				fmt.Sprintf("The goal %q has the same name as a task.", g.Name),
				"Rename one. A report showing both would give two results the same label.")
		}

		if g.Persona == "" {
			v.add(base+".persona",
				fmt.Sprintf("Goal %q names no test user and antifailure.yaml declares none.", g.Name),
				"Add a test user under `personas` so that the agent has an account to explore as, or set login: none on one.")
		} else if !personas[g.Persona] {
			v.add(base+".persona",
				fmt.Sprintf("Goal %q explores as %q, which is not a declared test user.", g.Name, g.Persona),
				"Check the spelling against the test user names.")
		}

		// The agent has no script and no expectations, so this sentence is the
		// only thing telling it where to go and the only thing deciding
		// whether it arrived. A goal of two words matches half the page and
		// reports itself reached on the front page.
		if len(strings.Fields(g.Goal)) < 4 {
			v.add(base+".goal",
				fmt.Sprintf("The goal of %q is too short to explore towards.", g.Name),
				"Say what somebody is trying to achieve, in a sentence. The agent has no other "+
					"instruction, and these words are what decide whether it got there.")
		}

		// Two goals on one seed take correlated paths through the same
		// application and the second explores very little that the first did
		// not, which reads as two explorations and is closer to one.
		if other, clash := seeds[g.Seed]; clash {
			v.add(base+".seed",
				fmt.Sprintf("Goals %q and %q share the seed %q.", other, g.Name, g.Seed),
				"Give them different seeds. Two explorations on one seed walk the same tie breaks "+
					"and cover less than their step counts suggest.")
		}
		seeds[g.Seed] = g.Name

		if g.Budget != nil {
			if _, err := ParseDuration(g.Budget.Duration); err != nil {
				v.add(base+".budget.duration",
					fmt.Sprintf("The budget duration %q is not a duration.", g.Budget.Duration), "")
			}
		}
	}
}

func (v *validator) load(m *schema.Manifest) {
	l := m.Load
	if l == nil {
		return
	}
	// Checked whether or not the block is enabled, because af load sql runs it
	// either way, exactly as af load run runs the mix on a manifest whose
	// load.enabled is false. A block checked only when enabled is a block whose
	// errors arrive twenty minutes into somebody's first real run.
	v.loadSQL(l)
	if !l.Enabled {
		return
	}
	d, err := ParseDuration(l.Duration)
	if err != nil {
		v.add("load.duration", fmt.Sprintf("The load duration %q is not a duration.", l.Duration), "")
		return
	}
	if d > 15*60*1e9 {
		v.add("load.duration",
			fmt.Sprintf("The load duration %s is above the fifteen minute cap.", l.Duration),
			"Load runs are a comparison, not a soak test. Lower it or raise the scale instead.")
	}
	overlap := map[string]bool{}
	for _, r := range l.SafeRoutes {
		overlap[r] = true
	}
	for _, r := range l.UnsafeRoutes {
		if overlap[r] {
			v.add("load.unsafe_routes",
				fmt.Sprintf("The route %q is listed as both safe and unsafe.", r),
				"Unsafe wins, and the ambiguity will confuse whoever reads this next. Remove one.")
		}
	}

	// The source is checked here as well as at run time, because 'af doctor'
	// is where somebody finds out their manifest is wrong and a load run is
	// twenty minutes into a pull request check.
	switch l.Source {
	case "", schema.LoadNone, schema.LoadOTel, schema.LoadAccessLog:
	default:
		v.add("load.source",
			fmt.Sprintf("There is no load source called %q.", l.Source),
			"The sources that read traffic are otel, an OpenTelemetry trace export, and access_log, a combined format log. Both take source_config.path.")
	}
	if (l.Source == schema.LoadOTel || l.Source == schema.LoadAccessLog) && l.SourceConfig["path"] == "" {
		v.add("load.source_config",
			fmt.Sprintf("The load source is %s and no path is configured.", l.Source),
			"Set source_config.path to the file the traffic is read from.")
	}
	if t := l.Traffic; t != nil {
		if strings.TrimSpace(t.Profile) == "" {
			v.add("load.traffic.profile",
				"The traffic block names no profile.",
				"Give the path to the committed profile, relative to the repository root, "+
					"for example .antifailure/traffic.json. Record one with af traffic record.")
		} else if c, ok := confine(t.Profile); !ok || c == "" {
			v.add("load.traffic.profile",
				fmt.Sprintf("The traffic profile %q is not a file inside the repository.", t.Profile),
				"Use a path relative to the repository root, not the root itself and not a path outside it.")
		}
		if _, err := ParseDuration(t.MaxAge); err != nil {
			v.add("load.traffic.max_age",
				fmt.Sprintf("The maximum age %q is not a duration.", t.MaxAge),
				"Use a number of hours or days, for example 336h or 14d.")
		}
	}
	v.loadThresholds(l)

	for i := range l.Scenarios {
		sc := l.Scenarios[i]
		base := fmt.Sprintf("load.scenarios[%d]", i)
		if strings.TrimSpace(sc.Path) == "" {
			v.add(base+".path", "The scenario has no path.",
				"Point it at a scenario document in the repository.")
			continue
		}
		if !v.pathExists(sc.Path) {
			v.add(base+".path", fmt.Sprintf("There is no file at %s.", sc.Path), "")
		}
		if sc.StartAfter != "" {
			if _, err := ParseDuration(sc.StartAfter); err != nil {
				v.add(base+".start_after",
					fmt.Sprintf("%q is not a duration.", sc.StartAfter), "")
			}
		}
		if sc.Sessions < 0 || sc.Iterations < 0 {
			v.add(base, "A scenario cannot run a negative number of times.", "")
		}
	}
}

// loadThresholds refuses a threshold that cannot fire.
//
// The same judgement that removed Datadog and New Relic from the load sources:
// a key somebody can set that cannot work reads as a broken product rather
// than an unfinished one, and it is worse than not offering the key at all,
// because the run goes green having checked nothing and nobody looks at a
// green check. The scenario runner already exits non-zero when a journey
// proved nothing, for the same reason.
//
// Only a threshold somebody wrote is refused. normalizeLoad sets p95_increase
// on every manifest, so refusing its own default would make access_log
// unusable rather than honest. A run under the default reports the inertness
// instead, from the numbers it actually measured.
func (v *validator) loadThresholds(l *schema.Load) {
	t := l.Thresholds
	if t == nil {
		return
	}

	// p95_increase divides a measured p95 by a per route baseline, and the
	// shape carries one only under a trace export. A combined format log line
	// has no duration in it, and the default shape has no production behind
	// it, so under either every route used to arrive with HasBaseline false
	// and Breaches skipped all of them.
	//
	// A declared traffic profile is the second place a baseline can come from,
	// and it is why this refusal is now conditional rather than absolute. The
	// profile carries production's own p95 per route, recorded from a trace
	// export once and committed, so a run reading an access log or no source
	// at all can still be compared against production. Refusing the threshold
	// there would refuse a comparison that now works.
	hasProfile := l.Traffic != nil && strings.TrimSpace(l.Traffic.Profile) != ""
	if t.P95Increase > 0 && !hasProfile && declaredAt(v.doc, "load.thresholds.p95_increase") {
		switch l.Source {
		case schema.LoadAccessLog:
			v.add("load.thresholds.p95_increase",
				"The load source is access_log and p95_increase is set.",
				"A combined format log line carries no duration, so every route read from one "+
					"arrives with no baseline and this threshold can never fire. Read the traffic "+
					"with source: otel, or declare load.traffic.profile so the baseline comes from "+
					"a recorded profile, or remove the threshold and judge the run on error_rate.")
		case "", schema.LoadNone:
			v.add("load.thresholds.p95_increase",
				"The load source is none and p95_increase is set.",
				"With no source the shape is a default that exercises the root, and there is no "+
					"production behind it to be a baseline, so this threshold can never fire. Set "+
					"source: otel, or declare load.traffic.profile so the baseline comes from a "+
					"recorded profile, or remove the threshold and judge the run on error_rate.")
		}
	}

	// query_count_increase is worse than inert under one source: nothing has
	// ever read it. It reached the schema, the Go type and the normalizer, and
	// no load run counts statements, so it has never affected any verdict. The
	// check it describes exists under a different name.
	if t.QueryCountIncrease > 0 && declaredAt(v.doc, "load.thresholds.query_count_increase") {
		v.add("load.thresholds.query_count_increase",
			"Nothing measures query_count_increase.",
			"A load run counts requests, not statements. The check that compares statement "+
				"counts against the base branch is insights.query_regression, and how much "+
				"growth fails it is insights.regression_factor. Set it there and remove this.")
	}
}

// loadSQL refuses a SQL workload that could not do what it says.
//
// Every refusal here is the same shape and it is the shape this repository
// keeps arriving at: a knob that is accepted, defaulted, rendered in the
// reference, and read by nothing under the settings its author chose. The
// manifest's own history has two of them, load.thresholds.query_count_increase
// and the p95_increase that can never fire under an access log, and both were
// found after they shipped.
func (v *validator) loadSQL(l *schema.Load) {
	q := l.SQL
	if q == nil {
		return
	}

	switch q.Source {
	case "", schema.SQLDeclared, schema.SQLStatementStatistics:
	default:
		v.add("load.sql.source",
			fmt.Sprintf("There is no SQL workload source called %q.", q.Source),
			"The sources are declared, which reads the document named by load.sql.script, and "+
				"statement_statistics, which reads pg_stat_statements on the branch.")
		return
	}

	derived := q.Source == schema.SQLStatementStatistics
	if !derived && strings.TrimSpace(q.Script) == "" {
		v.add("load.sql.script",
			"The SQL workload source is declared and no script is named.",
			"Set load.sql.script to the workload document, or set load.sql.source to "+
				"statement_statistics so the statements come from what the branch actually ran.")
	}
	if derived && strings.TrimSpace(q.Script) != "" {
		v.add("load.sql.script",
			"The SQL workload source is statement_statistics and a script is named.",
			"The server supplies the statements under that source, so the document would never "+
				"be read. Remove the script, or set load.sql.source to declared.")
	}

	if q.Duration != "" {
		d, err := ParseDuration(q.Duration)
		switch {
		case err != nil:
			v.add("load.sql.duration",
				fmt.Sprintf("The SQL workload duration %q is not a duration.", q.Duration), "")
		case d > 15*time.Minute:
			v.add("load.sql.duration",
				fmt.Sprintf("The SQL workload duration %s is above the fifteen minute cap.", q.Duration),
				"A workload is a comparison, not a soak test. Lower it, or raise load.sql.clients instead.")
		}
	}
	if q.ThinkTime != "" {
		if _, err := ParseDuration(q.ThinkTime); err != nil {
			v.add("load.sql.think_time",
				fmt.Sprintf("The SQL workload think time %q is not a duration.", q.ThinkTime), "")
		}
	}

	// The three knobs that belong to one source and are read by nothing under
	// the other. Refused only when the author wrote them, because the
	// normalizer sets two of them on every manifest and refusing its own
	// default would make the declared source unusable rather than honest.
	if !derived {
		if q.Writes && declaredAt(v.doc, "load.sql.writes") {
			v.add("load.sql.writes",
				"The SQL workload source is declared and writes is set.",
				"writes decides whether a mix DERIVED from pg_stat_statements may replay a "+
					"statement whose values were normalised away. A declared workload runs the "+
					"statements its author wrote, writes included, so this is read by nothing here.")
		}
		if q.MaxStatements > 0 && declaredAt(v.doc, "load.sql.max_statements") {
			v.add("load.sql.max_statements",
				"The SQL workload source is declared and max_statements is set.",
				"max_statements caps how many statements are taken FROM pg_stat_statements. A "+
					"declared workload holds exactly the transactions its document declares, so "+
					"this is read by nothing here.")
		}
		if q.Thresholds != nil && q.Thresholds.MeanIncrease > 0 &&
			declaredAt(v.doc, "load.sql.thresholds.mean_increase") {
			v.add("load.sql.thresholds.mean_increase",
				"The SQL workload source is declared and mean_increase is set.",
				"The threshold divides a measured mean by the mean pg_stat_statements recorded "+
					"for that statement, and a statement somebody wrote has never run, so it "+
					"arrives with no baseline and the threshold can never fire. Set "+
					"load.sql.source to statement_statistics, or judge the run on error_rate.")
		}
	}
}

// changeSurfaces are the surfaces a project may assign by hand.
//
// It excludes the ones the engine derives from the manifest itself, a service
// and the masking rules file, because those come from a declaration that is
// already in this file and a second way to say them would be a second answer
// to disagree with. It also excludes "unknown", which is not a classification
// but the absence of one.
var changeSurfaces = map[string]bool{
	"schema": true, "code": true, "asset": true, "build": true,
	"dependency": true, "config": true, "infrastructure": true,
	"pipeline": true, "test": true, "docs": true,
}

// change checks the diff classification rules.
//
// The rule worth understanding here is the refusal of a catch all pattern. An
// unrecognised path selects every check, which is the fail safe the whole
// analysis rests on; a rule matching every path would classify everything and
// that fail safe would never fire again. Somebody would write it to quiet the
// report, and the report would go quiet for the right reason and the wrong
// one at once.
// infrastructure checks the section that says where the infrastructure as
// code lives.
//
// It is the only section that describes production rather than the copy, and
// that is what shapes every refusal below. A path here is not a build input:
// nothing is compiled from it and no container is started by it, so a wrong
// one produces no error anywhere downstream. It produces a comparison against
// a directory that is not there, which reads as "your copy reproduces nothing"
// rather than as "you pointed at the wrong place". So the mistakes are caught
// here, where the line number is, rather than left to a report that cannot
// tell the two apart.
//
// The bounds the schema declares are enforced by boundsPass and are not
// repeated here. What this adds is the four things a JSON Schema cannot say:
// that a path is inside this repository, that it is there and is a directory,
// that the directory actually holds something the named source can read, and
// that two stacks do not name the same place.
func (v *validator) infrastructure(m *schema.Manifest) {
	in := m.Infrastructure
	if in == nil {
		return
	}

	// Guarded on the key being WRITTEN. The schema makes stacks required and
	// boundsPass enforces that at the section, so an omitted key already has a
	// sentence; speaking again about the same omission would report one
	// mistake twice, which is what boundsPass' spoken set exists to prevent
	// one level down. What is left here is the key that is present and says
	// nothing.
	if len(in.Stacks) == 0 {
		if declaredAt(v.doc, "infrastructure.stacks") {
			v.add("infrastructure.stacks",
				"The infrastructure section names no stack, so it says where nothing is.",
				"Name the directory that is deployed on its own, such as infra/terraform.")
		}
		return
	}

	seen := map[string]int{}
	for i, st := range in.Stacks {
		base := fmt.Sprintf("infrastructure.stacks[%d]", i)
		v.infraSource(base, st)
		v.infraStackPath(base, st, seen, i)
		v.infraVarFiles(base, st)
	}
}

// infraSource checks that a stack names a tool this engine has a reader for.
func (v *validator) infraSource(base string, st schema.InfraStack) {
	switch {
	case strings.TrimSpace(string(st.Source)) == "":
		if declaredAt(v.doc, base+".source") {
			v.add(base+".source",
				"This stack does not say what declares it.",
				"Write source: terraform, which is the only one this engine reads.")
		}
	case !knownInfraSource(st.Source):
		v.add(base+".source",
			fmt.Sprintf("%q is not an infrastructure source this engine can read.", string(st.Source)),
			"terraform is the only value, and it covers OpenTofu, which writes the same language.")
	}
}

// infraStackPath checks one stack's directory, and records it so that a second
// stack naming the same place is refused.
func (v *validator) infraStackPath(base string, st schema.InfraStack, seen map[string]int, i int) {
	at := base + ".path"
	p := strings.TrimSpace(st.Path)
	switch {
	case p == "":
		if declaredAt(v.doc, at) {
			v.add(at, "This stack's path is empty.",
				"Give it the directory that is deployed on its own, relative to the repository root.")
		}
		return
	case strings.HasPrefix(p, "/"):
		v.add(at, fmt.Sprintf("The stack path %q is an absolute path.", st.Path),
			"Paths here are relative to the repository root, because the machine that reads them is not this one.")
		return
	case hasParentSegment(p):
		v.add(at, fmt.Sprintf("The stack path %q leaves the repository.", st.Path),
			"Paths here are relative to the repository root and stay inside it.")
		return
	case !v.pathExists(p):
		v.add(at, fmt.Sprintf("The stack path %q is not in this repository.", st.Path),
			"Check the spelling. Nothing downstream will report this: a path that is not there is read as production having nothing in it.")
		return
	case v.dirIsAFile(p):
		v.add(at, fmt.Sprintf("The stack path %q is a file, and a stack is a directory.", st.Path),
			"Name the directory that holds the files, not one of the files in it.")
		return
	}

	// The directory is there and holds nothing this source can read. Separate
	// from "not in this repository" because a mistyped path deep in a tree
	// usually lands on a directory that DOES exist, the parent or a sibling,
	// and an existence check says yes to it. "There is a directory here" and
	// "there is a stack here" are different facts.
	if what, empty := v.infraStackIsEmpty(p, st.Source); empty {
		v.add(at,
			fmt.Sprintf("The stack path %q holds no %s.", st.Path, what),
			"The directory is there and there is nothing in it for this source to read, which is what a mistyped path one level out looks like.")
		return
	}

	if prev, dup := seen[p]; dup {
		v.add(at,
			fmt.Sprintf("The stack path %q is already named at infrastructure.stacks[%d].", st.Path, prev),
			"Reading the same place twice measures it twice and says nothing more. Remove one, or point this entry at the other stack.")
		return
	}
	seen[p] = i
}

// infraVarFiles checks the variable files one stack names.
func (v *validator) infraVarFiles(base string, st schema.InfraStack) {
	seen := map[string]int{}
	for j, f := range st.VarFiles {
		at := fmt.Sprintf("%s.var_files[%d]", base, j)
		p := strings.TrimSpace(f)
		switch {
		case p == "":
			v.add(at, fmt.Sprintf("The variable file at position %d is empty.", j),
				"Remove the entry, or give it a path relative to the repository root.")
			continue
		case strings.HasPrefix(p, "/"):
			v.add(at, fmt.Sprintf("The variable file %q is an absolute path.", f),
				"Paths here are relative to the repository root, because the machine that reads them is not this one.")
			continue
		case hasParentSegment(p):
			v.add(at, fmt.Sprintf("The variable file %q leaves the repository.", f),
				"Paths here are relative to the repository root and stay inside it.")
			continue
		case !v.pathExists(p):
			v.add(at, fmt.Sprintf("The variable file %q is not in this repository.", f),
				"Check the spelling. A variable file that is not there is the difference between reading production's own numbers and reading the module's defaults.")
			continue
		}
		if prev, dup := seen[p]; dup {
			// At the LIST rather than at the entry, because the schema
			// declares uniqueItems there and boundsPass enforces it at that
			// same path, so a message here suppresses the generic one and the
			// reader sees one sentence about one mistake.
			v.add(base+".var_files",
				fmt.Sprintf("The variable file %q is named twice, at positions %d and %d.", f, prev, j),
				"Remove one. Passing the same file twice changes nothing.")
			continue
		}
		seen[p] = j
	}
}

// knownInfraSource reports whether the engine has a reader for a source.
//
// Written from the constant rather than from the schema's enum, because the
// enum is what a manifest is checked against and this is what the engine can
// actually do, and the two agreeing is the thing worth being able to break.
func knownInfraSource(s schema.InfraSource) bool {
	return s == schema.InfraTerraform
}

// infraStackIsEmpty reports whether a directory holds nothing the named source
// can read, and what it was looking for.
//
// One level deep and no deeper, deliberately. A root module's own files are in
// its own directory; a .tf file three levels down belongs to a module it
// calls, and accepting a directory because something nested under it has
// Terraform in it would accept the repository root for every repository that
// has any.
//
// With no root, which the schema example tests use, nothing is empty, for the
// same reason pathExists treats everything as present: there is no tree to
// ask. An unreadable directory is not empty either. It is a permission
// problem rather than a manifest problem, and refusing somebody's manifest
// over it would send them to fix the wrong file.
func (v *validator) infraStackIsEmpty(p string, source schema.InfraSource) (string, bool) {
	suffixes, what := infraSourceFiles(source)
	if v.root == "" || len(suffixes) == 0 {
		return "", false
	}
	entries, err := os.ReadDir(filepath.Join(v.root, filepath.FromSlash(p)))
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		for _, suffix := range suffixes {
			if strings.HasSuffix(e.Name(), suffix) {
				return "", false
			}
		}
	}
	return what, true
}

// infraSourceFiles names the file suffixes a source reads, and the phrase used
// when a directory has none of them.
//
// A source with no entry here is never reported empty rather than always
// reported empty, so a source whose reader lands before this list is updated
// costs a check rather than refusing every manifest that names it. That is the
// direction this whole function errs in, deliberately: a check here that
// refuses a directory the reader would have read blocks correct work, while
// one that accepts a directory the reader finds nothing in costs a reader one
// honest empty answer.
//
// WHY TERRAFORM ACCEPTS A BARE .json AND NOT ONLY .tf. The reader's primary
// input is the output of `terraform show -json`, which is the fully resolved
// form and the one that leaves nothing unreadable, so a stack directory may
// legitimately hold a plan and no configuration at all: a CI job that writes
// one beside the configuration, or a directory somebody keeps a captured plan
// in on purpose. A .tf only rule would refuse exactly the input that produces
// the best answer.
//
// Telling a plan from a state file somebody renamed, or from an unrelated
// .json, needs the top level keys, and that is the reader's job rather than
// this one's: it refuses a state file by content and records what it did. So
// this asks the cheap question it can answer honestly, "is there anything here
// this source could read", and leaves "what is it" to the thing that opens it.
// .tf.json is a generated configuration and is covered by the same suffix.
func infraSourceFiles(source schema.InfraSource) ([]string, string) {
	if source == schema.InfraTerraform {
		return []string{".tf", ".json"}, "Terraform file or plan"
	}
	return nil, ""
}

// hasParentSegment reports whether a slash separated path contains a segment
// that climbs out of the tree.
//
// Segment by segment rather than by substring, because a directory legitimately
// named "..data", which is what Kubernetes calls a projected volume's current
// revision, contains the two characters and climbs nowhere.
func hasParentSegment(p string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func (v *validator) change(m *schema.Manifest) {
	c := m.Change
	if c == nil {
		return
	}
	seen := map[string]int{}
	for i, r := range c.Rules {
		base := fmt.Sprintf("change.rules[%d]", i)
		switch {
		case strings.TrimSpace(r.Path) == "":
			v.add(base+".path", "A change rule has no path pattern.",
				"Give it a glob such as packages/*/src/**.")
		case isCatchAll(r.Path):
			v.add(base+".path",
				fmt.Sprintf("The change rule pattern %q matches every path.", r.Path),
				"An unrecognised path is what makes the analysis select every check. A rule that claims everything removes that, so name the directories you mean instead.")
		default:
			for _, seg := range strings.Split(r.Path, "/") {
				if seg == "**" {
					continue
				}
				if _, err := path.Match(seg, "x"); err != nil {
					v.add(base+".path",
						fmt.Sprintf("The change rule pattern %q is not a valid glob: %v.", r.Path, err),
						"A single star does not cross a slash and a double star does.")
					break
				}
			}
		}
		if prev, dup := seen[r.Path]; dup {
			v.add(base+".path",
				fmt.Sprintf("The change rule pattern %q is already declared at change.rules[%d].", r.Path, prev),
				"The longest match wins and ties are undecidable, so remove one.")
		} else if r.Path != "" {
			seen[r.Path] = i
		}
		if !changeSurfaces[r.Surface] {
			v.add(base+".surface",
				fmt.Sprintf("The surface %q is not one this engine knows.", r.Surface),
				"Use one of: asset, build, code, config, dependency, docs, infrastructure, pipeline, schema, test.")
		}
	}
}

// isCatchAll reports whether a pattern matches every path there is.
func isCatchAll(p string) bool {
	switch strings.TrimSpace(p) {
	case "*", "**", "**/*", "*/**", "**/**", "./**", "/**":
		return true
	}
	return false
}

// policy checks the release gate.
//
// A level nobody recognises is the failure worth catching here. Falling back
// to a default would mean a manifest that says "block" quietly warns instead,
// and the first time anybody noticed would be a merge that should not have
// happened.
// github checks the values in the github block.
//
// There was no github function here at all, so none of the three enumerations
// in that block was enforced by the engine: `fork_policy: bogus`,
// `mode: sideways` and `teardown_on: [closed, merged]` all loaded without a
// word. The JSON Schema has had the enums the whole time, and the reference
// page is generated from it, so the page told a reader the values and nothing
// held them to it. Two documentation pages in this repository shipped
// `teardown_on: [closed, merged]` for exactly that reason.
//
// fork_policy is the one that matters. normalize only fills an EMPTY policy,
// so a misspelling survives as itself, and everything downstream treats an
// unrecognised policy as label. That is the safe direction and it is silent:
// somebody who writes `nevr` gets label, believes they wrote never, and is
// running a stranger's code behind one label instead of refusing it outright.
// A typo in a security control has to be an error, not a shrug.
func (v *validator) github(m *schema.Manifest) {
	g := m.GitHub
	if g == nil {
		return
	}
	switch g.Mode {
	case "", schema.GitHubActions, schema.GitHubApp, schema.GitHubOff:
	default:
		v.add("github.mode",
			fmt.Sprintf("%q is not one of actions, app or off.", g.Mode),
			"actions runs everything inside the Actions file. app uses the GitHub App and a control plane. off disables the integration.")
	}
	switch g.ForkPolicy {
	case "", schema.ForkNever, schema.ForkLabel, schema.ForkAlways:
	default:
		v.add("github.fork_policy",
			fmt.Sprintf("%q is not one of never, label or always.", g.ForkPolicy),
			"label is the default and the safe one: a fork's pull request runs only once a maintainer has added the antifailure:allow label. An unrecognised value would be treated as label, which is why this is refused rather than assumed.")
	}
	for i, on := range g.TeardownOn {
		switch on {
		case "close", "merge", "ttl":
		default:
			v.add(fmt.Sprintf("github.teardown_on[%d]", i),
				fmt.Sprintf("%q is not one of close, merge or ttl.", on),
				"Cleanup is unconditional whatever this says, so the shortest fix is to remove the key.")
		}
	}
}

func (v *validator) policy(m *schema.Manifest) {
	p := m.Policy
	if p == nil {
		return
	}
	levels := map[string]schema.PolicyLevel{
		"migration_failed":      p.MigrationFailed,
		"migration_rewrite":     p.MigrationRewrite,
		"rolling_compatibility": p.RollingCompatibility,
		"migration_lint":        p.MigrationLint,
		"plan_regression":       p.PlanRegression,
		"query_regression":      p.QueryRegression,
		"load_regression":       p.LoadRegression,
		"egress_surprise":       p.EgressSurprise,
		"workflows_unverified":  p.WorkflowsUnverified,
		"check_failed":          p.CheckFailed,
		"unevaluated":           p.Unevaluated,
		"must_happen":           p.MustHappen,
		"invariant_healed":      p.InvariantHealed,
		"masking":               p.Masking,
		"cleanup":               p.Cleanup,
		"review":                p.Review,
	}
	keys := make([]string, 0, len(levels))
	for k := range levels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !knownPolicyLevel(levels[k]) {
			v.add("policy."+k,
				fmt.Sprintf("%q is not a policy level.", string(levels[k])),
				"The levels are ignore, warn and fail. Use fail to stop the merge, warn to report the finding and let it through, and ignore to drop it.")
		}
	}

	// The security overrides carry the same three levels, and an unrecognised
	// one is refused the same way. Sorted so the reported errors are stable
	// across runs. The key itself is not checked: the legal keys are the ones
	// the registered families declare, which the engine knows and this package
	// does not, so a manifest may name a security key ahead of the family that
	// reads it. It is the LEVEL that has to parse, exactly as it does for every
	// scalar key above.
	secKeys := make([]string, 0, len(p.Security))
	for k := range p.Security {
		secKeys = append(secKeys, k)
	}
	sort.Strings(secKeys)
	for _, k := range secKeys {
		if !knownPolicyLevel(p.Security[k]) {
			v.add("policy.security."+k,
				fmt.Sprintf("%q is not a policy level.", string(p.Security[k])),
				"The levels are ignore, warn and fail. Use fail to stop the merge, warn to report the finding and let it through, and ignore to drop it.")
		}
	}

	if c := p.Coverage; c != nil {
		// An empty level is allowed here because normalize fills it in with
		// warn. Anything else must be one of the three levels.
		if c.Level != "" && !knownPolicyLevel(c.Level) {
			v.add("policy.coverage.level",
				fmt.Sprintf("%q is not a policy level.", string(c.Level)),
				"The levels are ignore, warn and fail. Use fail to stop the merge when a run exercises less than min_ratio of the routes, warn to report it, and ignore to drop the finding while still showing the coverage section.")
		}
		if c.MinRatio < 0 || c.MinRatio > 1 {
			v.add("policy.coverage.min_ratio",
				fmt.Sprintf("The minimum ratio %g is outside 0 to 1.", c.MinRatio),
				"min_ratio is the share of routes a run must exercise, so it is a fraction: 0.6 is 60 percent. Leave it out to have no minimum.")
		}
	}

	if l := p.MigrationLock; l != nil && l.FailMS > 0 && l.WarnMS > l.FailMS {
		v.add("policy.migration_lock.fail_ms",
			fmt.Sprintf("The failing threshold %.0fms is below the warning threshold %.0fms.", l.FailMS, l.WarnMS),
			"A lock long enough to fail the check is always long enough to be worth reporting. Raise fail_ms above warn_ms, or lower warn_ms.")
	}
}

func knownPolicyLevel(l schema.PolicyLevel) bool {
	for _, known := range schema.AllPolicyLevels() {
		if l == known {
			return true
		}
	}
	return false
}

// insights checks the one part of the block the JSON Schema cannot: whether
// `against` names something git could resolve.
//
// Only the obviously wrong shapes are refused here, because whether a
// revision exists is a question about the checkout rather than about the
// manifest, and a manifest that stops validating when somebody does a shallow
// clone is a manifest that fails for the wrong reason. A revision that does
// not resolve at run time is reported as `blocked` by the check itself, which
// is where it belongs.
func (v *validator) insights(m *schema.Manifest) {
	i := m.Insights
	if i == nil || i.RollingCompatibility == nil {
		return
	}
	r := i.RollingCompatibility
	switch r.When {
	case "", "never", "risky", "always":
	default:
		v.add("insights.rolling_compatibility.when",
			fmt.Sprintf("%q is not one of never, risky or always.", r.When),
			"risky, the default, runs the check only when the migration contains something the previous release could notice.")
	}
	if strings.ContainsAny(r.Against, " \t\n") {
		v.add("insights.rolling_compatibility.against",
			fmt.Sprintf("The revision %q contains whitespace, so git cannot resolve it.", r.Against),
			"Use merge-base, previous-commit, or a single revision such as a tag name.")
	}
	if strings.HasPrefix(r.Against, "-") {
		v.add("insights.rolling_compatibility.against",
			fmt.Sprintf("The revision %q starts with a hyphen, which git would read as an option.", r.Against),
			"Use merge-base, previous-commit, or a single revision such as a tag name.")
	}
}

// fidelity checks what fidelity.require names.
//
// The dimension names are checked here and not only in the JSON Schema,
// because the engine does not run the schema over a manifest it parses: the
// schema is what an editor and the documentation gate read. A dimension
// misspelled here would decode as a string nothing matches, and the
// requirement would then be satisfied by nothing and enforced against nothing,
// which is the exact shape of a gate everybody believes is running.
func (v *validator) fidelity(m *schema.Manifest) {
	f := m.Fidelity
	if f == nil {
		return
	}
	if len(f.Require) > 0 && f.Enabled != nil && !*f.Enabled {
		// A requirement nothing evaluates is worse than no requirement: it
		// reads in review as a gate that is enforced.
		v.add("fidelity.require",
			"The inventory is disabled and dimensions are still required.",
			"Set fidelity.enabled to true, or remove fidelity.require. A requirement nothing measures is not a requirement.")
	}
	known := map[schema.FidelityDimension]bool{}
	for _, d := range schema.AllFidelityDimensions() {
		known[d] = true
	}
	seen := map[schema.FidelityDimension]bool{}
	for _, d := range f.Require {
		if !known[d] {
			v.add("fidelity.require",
				fmt.Sprintf("There is no fidelity dimension called %q.", d),
				"The dimensions are "+strings.Join(dimensionNames(), ", ")+".")
			continue
		}
		if seen[d] {
			v.add("fidelity.require",
				fmt.Sprintf("The dimension %q is required twice.", d),
				"Remove the duplicate. Requiring a dimension twice is the same as requiring it once.")
			continue
		}
		seen[d] = true
	}
}

// dimensionNames renders the closed vocabulary for a hint.
func dimensionNames() []string {
	all := schema.AllFidelityDimensions()
	out := make([]string, len(all))
	for i, d := range all {
		out[i] = string(d)
	}
	return out
}

func (v *validator) runtime(m *schema.Manifest) {
	r := m.Runtime
	if r == nil {
		return
	}
	for field, val := range map[string]string{
		"ttl": r.TTL, "max_ttl": r.MaxTTL, "idle_sleep": r.IdleSleep,
	} {
		if _, err := ParseDuration(val); err != nil {
			v.add("runtime."+field, fmt.Sprintf("%q is not a duration.", val), "")
		}
	}
	// A maximum below the default lifetime would mean every environment was
	// born already past the furthest point it could ever be extended to, so
	// af env extend could only ever refuse. Caught here rather than clamped,
	// because the manifest says two things that cannot both be true and the
	// author is the only one who knows which they meant.
	ttl, ttlErr := ParseDuration(r.TTL)
	maxTTL, maxErr := ParseDuration(r.MaxTTL)
	// A lifetime of zero or less is the immortal-environment hole. ParseDuration
	// accepts "0h", "0s" and "0", so a manifest can pass the duration check above
	// and still say an environment has no positive lifetime. The runtimes stamp
	// the reaper's expiry label only when the ttl is positive, so a non-positive
	// ttl produces an environment carrying no expiry: the reaper never sees it,
	// and it lives until somebody remembers it and its bill. There is no
	// "never expires" here on purpose. A machine-wide resource that outlives
	// every environment, such as the shared sidecar image, is not an environment
	// and gets its lifetime from having no environment at all, never from a ttl
	// of zero.
	if ttlErr == nil && ttl <= 0 {
		v.add("runtime.ttl",
			fmt.Sprintf("The lifetime %q is not positive.", r.TTL),
			"Set ttl to a positive duration such as 24h. An app copy with no positive "+
				"lifetime is never collected by 'af env reap' and lives until somebody removes "+
				"it by hand. Leave ttl unset to take the default of "+DefaultTTL+".")
	}
	if ttlErr == nil && maxErr == nil && maxTTL < ttl {
		v.add("runtime.max_ttl",
			fmt.Sprintf("The maximum lifetime %q is shorter than the lifetime %q.", r.MaxTTL, r.TTL),
			"Set max_ttl to at least ttl. It is the furthest af env extend may push an "+
				"app copy's expiry, so a value below ttl leaves nothing to extend.")
	}
	if len(r.Targets) == 0 && r.Provider == schema.RuntimeKubernetes && r.Domain == DefaultDomain {
		v.add("runtime.domain",
			"The runtime is Kubernetes and the domain is still localhost.",
			"Set a wildcard domain that resolves to the cluster's ingress, so preview URLs work from a browser.")
	}
	v.placement(r)
}

// placement checks the targets an environment may be placed on.
//
// Every rule here refuses something that would otherwise be decided at
// dispatch, in a cluster, by a scheduler whose only honest answer would be
// that nothing satisfies the requirement. The targets and the requirement are
// in the same file, so the contradiction is visible before anything runs and
// the author is looking at both lines while they fix it.
func (v *validator) placement(r *schema.Runtime) {
	// A requirement with nowhere to place is the one shape that can never come
	// true. Without targets the engine has exactly one runtime, that runtime
	// carries no tags, and so a non-empty requirement fails every time. Silently
	// ignoring it is how a residency rule ends up written down and not enforced,
	// which is the failure this whole block exists for.
	if len(r.Requires) > 0 && len(r.Targets) == 0 {
		v.add("runtime.requires",
			"There is a placement requirement and no targets to place on, so nothing can satisfy it.",
			"Declare the pools under runtime.targets with the tags they offer, or remove the requirement.")
	}

	seenName := map[string]string{}
	seenCluster := map[string]string{}
	for i, t := range r.Targets {
		base := fmt.Sprintf("runtime.targets[%d]", i)
		if t.Name == "" {
			v.add(base+".name",
				"A placement target has no name.",
				"Give it a name. It is what the placement decision reports and what the refusal names when no target will do.")
			continue
		}
		if !validTargetName(t.Name) {
			v.add(base+".name",
				fmt.Sprintf("The target name %q is not usable.", t.Name),
				"Use lower case letters, digits and hyphens, starting and ending with a letter or a digit.")
		}
		if first, ok := seenName[t.Name]; ok {
			v.add(base+".name",
				fmt.Sprintf("Two placement targets are called %q.", t.Name),
				fmt.Sprintf("Rename one of them. %s carries the same name, and a decision that names a target has to name one target.", first))
		} else {
			seenName[t.Name] = base
		}

		// Two targets on one cluster is the specific mistake a fleet written by
		// copy and paste makes: the contexts are inherited from the runtime
		// block and every target resolves to whatever cluster is current.
		// Placement between them decides nothing while looking like it decided
		// something, which is worse than one target and honest about it.
		if t.Provider == schema.RuntimeKubernetes {
			key := t.KubeconfigContext
			if first, ok := seenCluster[key]; ok {
				where := fmt.Sprintf("kubeconfig context %q", key)
				if key == "" {
					where = "whichever kubeconfig context is current"
				}
				v.add(base+".kubeconfig_context",
					fmt.Sprintf("Targets %q and %q both resolve to %s.", first, t.Name, where),
					"Name a different context on each target. Choosing between two targets on one cluster decides nothing.")
			} else {
				seenCluster[key] = t.Name
			}
			if t.Domain == DefaultDomain {
				v.add(base+".domain",
					fmt.Sprintf("Target %q is Kubernetes and its domain is still localhost.", t.Name),
					"Set a wildcard domain that resolves to that cluster's ingress, so preview URLs work from a browser.")
			}
		}
	}

	// The requirement checked against the targets that exist. This is the rule
	// the enterprise runtimes page promises: an unsatisfiable requirement is a
	// different thing from a full queue, because a full queue resolves itself
	// and this never will.
	if len(r.Requires) == 0 || len(r.Targets) == 0 {
		return
	}
	for _, key := range sortedKeys(r.Requires) {
		want := r.Requires[key]
		var offered []string
		satisfied := false
		for _, t := range r.Targets {
			if got, ok := t.TargetTags[key]; ok {
				if got == want {
					satisfied = true
					break
				}
				offered = append(offered, got)
			}
		}
		if satisfied {
			continue
		}
		detail := "no target declares that tag at all"
		if len(offered) > 0 {
			sort.Strings(offered)
			detail = "the targets offer " + strings.Join(dedupe(offered), ", ")
		}
		v.add("runtime.requires."+key,
			fmt.Sprintf("No placement target satisfies %s=%s, and %s.", key, want, detail),
			"Tag a target with it, or relax the requirement. An app copy antifailure.yaml asks for could never be placed.")
	}
}

// sortedKeys orders a requirement map, so that a manifest breaking two rules is
// told about the same one first every time rather than whichever the map
// reached first.
func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// dedupe removes repeats from a sorted list, so a fleet of eight targets in one
// region reports that region once.
func dedupe(in []string) []string {
	out := in[:0:0]
	for i, s := range in {
		if i == 0 || s != in[i-1] {
			out = append(out, s)
		}
	}
	return out
}

// validTargetName accepts the same shape a datastore name takes.
func validTargetName(s string) bool {
	if s == "" || len(s) > 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-' && i > 0 && i < len(s)-1:
		default:
			return false
		}
	}
	return true
}

// ParseRate parses a token bucket rate such as 10/s.
func ParseRate(s string) (count int, unit string, err error) {
	i := strings.IndexByte(s, '/')
	if i <= 0 || i == len(s)-1 {
		return 0, "", fmt.Errorf("expected a count and a unit, such as 10/s")
	}
	n, err := strconv.Atoi(s[:i])
	if err != nil || n <= 0 {
		return 0, "", fmt.Errorf("the count must be a positive number")
	}
	unit = s[i+1:]
	switch unit {
	case "s", "m", "h":
	default:
		return 0, "", fmt.Errorf("the unit must be s, m, or h")
	}
	return n, unit, nil
}

// asciiHostPattern is a host pattern with other letters in the form a client sends it in,
// or nothing when there is no such form.
func asciiHostPattern(h string) string {
	star, port := "", ""
	if rest, ok := strings.CutPrefix(h, "*."); ok {
		star, h = "*.", rest
	}
	if i := strings.LastIndexByte(h, ':'); i >= 0 {
		h, port = h[:i], h[i:]
	}
	plain, err := idna.Lookup.ToASCII(h)
	if err != nil || plain == h || !validHostPattern(star+plain+port) {
		return ""
	}
	return star + plain + port
}

// validHostPattern accepts a hostname, an IP address, or a leading wildcard.
func validHostPattern(h string) bool {
	if h == "" {
		return false
	}
	if h == "*" {
		return true
	}
	if strings.HasPrefix(h, "*.") {
		h = h[2:]
		if h == "" {
			return false
		}
	}
	// A star anywhere else stands for exactly one label, which is the only way
	// to name an AWS regional service without naming the whole cloud: every one
	// of them is <service>.<region>.amazonaws.com and every virtual hosted
	// bucket is <bucket>.s3.<region>.amazonaws.com, so the only leading
	// wildcard that reaches S3 also reaches SES and STS.
	//
	// Only a whole label is taken out. Everything else the star can appear in
	// is left where it is and refused by the character check at the end of this
	// function, which does not allow a star in a hostname label: that is what
	// rejects web-*.example.com rather than reading it as a prefix nobody
	// wrote, and it is what rejects *.*, whose stars all come out and leave the
	// empty name behind. Both were guarded twice here, once redundantly, and
	// the redundant guard could not be broken in a way any test could see.
	starLabel := false
	var kept []string
	for _, label := range strings.Split(h, ".") {
		if label == "*" {
			starLabel = true
			continue
		}
		kept = append(kept, label)
	}
	if starLabel {
		h = strings.Join(kept, ".")
	}
	// A port may be attached, and is matched separately by the policy engine.
	//
	// It has to BE a port. net.SplitHostPort splits at the last colon and never
	// looks at what follows it, so deploy:<password>@registry.example.com
	// validated as the host "deploy" with the port
	// "<password>@registry.example.com", and a credential sat in the manifest's
	// host list, printed by every command that lists hosts. Digits only, and not
	// strconv.Atoi alone, because Atoi accepts a sign.
	if host, port, err := net.SplitHostPort(h); err == nil {
		if port == "" || strings.Trim(port, "0123456789") != "" {
			return false
		}
		if n, convErr := strconv.Atoi(port); convErr != nil || n < 1 || n > 65535 {
			return false
		}
		h = host
	}
	if ip := net.ParseIP(h); ip != nil {
		return true
	}
	if len(h) > 253 || strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		if strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, r := range label {
			ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
				(r >= '0' && r <= '9') || r == '-' || r == '_'
			if !ok {
				return false
			}
		}
	}
	return true
}

func validEmail(s string) bool {
	at := strings.LastIndexByte(s, '@')
	if at <= 0 || at == len(s)-1 || len(s) > 254 {
		return false
	}
	local, domain := s[:at], s[at+1:]
	if strings.ContainsAny(local, " \t\r\n") {
		return false
	}
	return validHostPattern(domain) && !strings.HasPrefix(domain, "*")
}

// looksLikeSecretName reports whether a name suggests it holds a credential.
func looksLikeSecretName(k string) bool {
	l := strings.ToLower(k)
	for _, m := range []string{"secret", "password", "passwd", "token", "apikey",
		"api_key", "access_key", "private_key", "credential", "client_secret"} {
		if strings.Contains(l, m) {
			return true
		}
	}
	return false
}

// looksLikeCredentialValue reports whether a literal value carries a known
// credential prefix. It is deliberately narrow: a false positive here rejects
// a valid manifest, so only unambiguous provider prefixes count.
func looksLikeCredentialValue(v string) bool {
	if len(v) < 20 {
		return false
	}
	prefixes := []string{
		"sk" + "_live_", "sk" + "_test_", "rk" + "_live_", "pk" + "_live_",
		"wh" + "sec_", "gh" + "p_", "gh" + "o_", "gh" + "s_", "gh" + "u_", "gh" + "r_",
		"github" + "_pat_", "AK" + "IA", "AS" + "IA", "xo" + "xb-", "xo" + "xp-",
		"S" + "G.", "sk" + "-ant-", "sb" + "p_", "na" + "pi_", "np" + "m_",
		"ey" + "J", "-----BEGIN",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(v, p) {
			return true
		}
	}
	// The prefixes above read the first characters of the value, and that is
	// exactly what an encoding moves out of the way. This repository's own
	// manifest carried a 2048 bit RSA private key under `value:`, base64
	// encoded, and the comment beside it named the reason: the list above
	// refuses a literal beginning with BEGIN, and base64 does not begin with
	// BEGIN. The detector the credential gate uses decodes before it decides,
	// so asking it here is what makes the validator and the gate agree about
	// what a committed credential is.
	if len(livekey.Scan(v, "the value")) > 0 {
		return true
	}
	// A connection string carrying a password.
	if strings.Contains(v, "://") && strings.Contains(v, "@") {
		if i := strings.Index(v, "://"); i >= 0 {
			rest := v[i+3:]
			if at := strings.IndexByte(rest, '@'); at > 0 && strings.Contains(rest[:at], ":") {
				return true
			}
		}
	}
	return false
}

// addressWithPassword is an address that carries a user and a password, with the
// password as the group.
var addressWithPassword = regexp.MustCompile(`://[^\s/@:'"]*:([^\s/@'"]+)@`)

// assignedWord is NAME=value or --name=value, optionWord is --name value, with the
// name and the value as the groups. They are two patterns because a bare word takes
// no value: in "mysql --password=x" the name is password and not mysql.
var (
	assignedWord = regexp.MustCompile(`(?:^|[\s;&|?('"])-{0,2}([A-Za-z][A-Za-z0-9_-]*)\s*=\s*["']?([^\s"';&|]+)`)
	optionWord   = regexp.MustCompile(`(?:^|[\s;&|('"])--([A-Za-z][A-Za-z0-9_-]*)\s+["']?([^\s"';&|-][^\s"';&|]*)`)
)

// shortSecret is a password or a key that a well known program takes without a name
// that says so: mysql -psecret, curl -u user:secret, a header of curl, and the
// options of redis-cli, sqlcmd and supabase.
var shortSecret = []*regexp.Regexp{
	regexp.MustCompile(`\b(?:mysql|mariadb)(?:-?(?:dump|admin|import))?\s(?:[^|;&]*?\s)?-p["']?[^\s"'$]`),
	regexp.MustCompile(`\bcurl\s(?:[^|;&]*?\s)?(?:-u|--user)[\s=]*["']?[^\s"':]+:[^\s"'$]`),
	regexp.MustCompile(`(?i)\b(?:authorization:\s*(?:bearer|basic)|(?:api-key|token):)\s+[^\s"'$]`),
	regexp.MustCompile(`\b(?:redis-cli\s(?:[^|;&]*?\s)?-a|sqlcmd\s(?:[^|;&]*?\s)?-P|supabase\s(?:[^|;&]*?\s)?-p)\s*["']?[^\s"'$-]`),
}

// fetchedSecret asks a store for a secret by its name, which is no secret.
var fetchedSecret = regexp.MustCompile(`\$\((?:gcloud secrets|aws secretsmanager|aws ssm|vault|op)\s[^()]*\)`)

// holdsSecret reports whether a value given to this name in a command is a secret.
func holdsSecret(name, value string) bool {
	name = strings.ToLower(strings.ReplaceAll(name, "-", "_"))
	value = strings.TrimRight(value, ",)")
	if value == "" || strings.ContainsAny(value[:1], "$`-") || strings.HasSuffix(name, "_file") || strings.HasPrefix(name, "no_") {
		return false
	}
	switch strings.ToLower(value) {
	case "true", "false", "null":
		return false
	}
	if strings.HasSuffix(name, "credentials") && strings.ContainsAny(value, "/.") {
		return false // the path of a file
	}
	for _, end := range []string{"password", "_pass", "_pwd"} {
		if strings.HasSuffix(name, end) {
			return true
		}
	}
	if _, err := strconv.Atoi(value); err == nil {
		return false
	}
	return looksLikeSecretName(name) || strings.HasSuffix(name, "_master_key") || strings.HasSuffix(name, "_signature")
}

// CommandHoldsCredential reports whether a shell command carries a password or a key
// in its text. A variable, as in $PASSWORD, is no secret. It knows the common ways to
// write one, and not every way.
//
// It is for a command that somebody is about to save. The validator does not ask it:
// a project that already has postgres:postgres@localhost in its command has to load.
func CommandHoldsCredential(command string) bool {
	command = fetchedSecret.ReplaceAllString(command, "$$FETCHED")
	if len(livekey.Scan(command, "the command")) > 0 {
		return true
	}
	for _, m := range addressWithPassword.FindAllStringSubmatch(command, -1) {
		if !strings.HasPrefix(m[1], "$") {
			return true
		}
	}
	for _, pattern := range []*regexp.Regexp{assignedWord, optionWord} {
		for _, m := range pattern.FindAllStringSubmatch(command, -1) {
			if holdsSecret(m[1], m[2]) {
				return true
			}
		}
	}
	for _, pattern := range shortSecret {
		if pattern.MatchString(command) {
			return true
		}
	}
	for _, word := range strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune(" \t\n\"'=;&|()", r) }) {
		// An address was looked at above, where a variable for the password counts.
		if !strings.Contains(word, "://") && looksLikeCredentialValue(word) {
			return true
		}
	}
	return false
}

// validateReadOnlySQL rejects a statement that could write.
//
// This is belt and braces: invariants also run inside a read only transaction,
// so Postgres refuses a write regardless. Catching it at validation means the
// author finds out when they write the manifest rather than when the first
// workflow finishes.
func validateReadOnlySQL(sql string) error {
	trimmed := strings.TrimSpace(stripSQLComments(sql))
	if trimmed == "" {
		return fmt.Errorf("the statement is empty")
	}
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, "select") && !strings.HasPrefix(lower, "with") &&
		!strings.HasPrefix(lower, "table") && !strings.HasPrefix(lower, "values") {
		return fmt.Errorf("it must begin with SELECT, WITH, TABLE, or VALUES")
	}
	// A semicolon inside the statement means more than one statement, which is
	// how a read only check gets a write appended to it.
	body := strings.TrimSuffix(trimmed, ";")
	if strings.Contains(body, ";") {
		return fmt.Errorf("it contains more than one statement")
	}
	for _, kw := range []string{
		"insert ", "update ", "delete ", "drop ", "alter ", "truncate ",
		"create ", "grant ", "revoke ", "copy ", "call ", "do ",
		"vacuum", "reindex", "cluster ", "refresh materialized",
		"set ", "reset ", "lock ", "listen ", "notify ",
		"pg_read_file", "pg_ls_dir", "dblink", "pg_sleep",
		"pg_terminate_backend", "pg_cancel_backend", "pg_advisory_", "pg_try_advisory_",
	} {
		if containsKeyword(lower, kw) {
			return fmt.Errorf("it uses %s", strings.ToUpper(strings.TrimSpace(kw)))
		}
	}
	return nil
}

// alwaysReturnsARow reports whether the statement is a bare aggregate, which
// returns exactly one row whatever the data says and so describes an invariant
// that can never hold.
//
// This is the mistake everybody makes first, including this repository's own
// example, which said `SELECT count(*) AS violations FROM orders o LEFT JOIN
// ...` and would have been red on every run from the day invariants started
// running. Counting the violations feels like the natural way to ask, and the
// contract is that the rows ARE the answer.
//
// Deliberately narrow. It fires only when the select list opens with an
// aggregate call and the statement has no GROUP BY or HAVING to make the row
// count depend on the data. That leaves `SELECT id FROM t WHERE x > (SELECT
// avg(y) FROM t)` alone, which mentions an aggregate and is a perfectly good
// invariant, because refusing a correct manifest is worse than missing a
// wrong one.
func alwaysReturnsARow(sql string) bool {
	lower := strings.ToLower(strings.TrimSpace(stripSQLComments(sql)))
	if !strings.HasPrefix(lower, "select") {
		return false
	}
	// A grouped or filtered aggregate returns a row per group, and no groups
	// when nothing matches, which is exactly the shape that works.
	if containsKeyword(lower, "group by") || containsKeyword(lower, "having ") {
		return false
	}
	list := strings.TrimSpace(strings.TrimPrefix(lower, "select"))
	list = strings.TrimPrefix(list, "distinct ")
	for _, fn := range []string{"count(", "sum(", "avg(", "min(", "max(",
		"bool_and(", "bool_or(", "every("} {
		if strings.HasPrefix(strings.TrimSpace(list), fn) {
			return true
		}
	}
	return false
}

// containsKeyword looks for a keyword at a word boundary, so that a column
// named "created_at" does not trip the "create" rule.
func containsKeyword(haystack, kw string) bool {
	from := 0
	for {
		i := strings.Index(haystack[from:], kw)
		if i < 0 {
			return false
		}
		i += from
		if i == 0 || !isWordByte(haystack[i-1]) {
			return true
		}
		from = i + 1
	}
}

func isWordByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func stripSQLComments(s string) string {
	var b strings.Builder
	for _, lineText := range strings.Split(s, "\n") {
		if i := strings.Index(lineText, "--"); i >= 0 {
			lineText = lineText[:i]
		}
		b.WriteString(lineText)
		b.WriteString("\n")
	}
	out := b.String()
	for {
		start := strings.Index(out, "/*")
		if start < 0 {
			break
		}
		end := strings.Index(out[start:], "*/")
		if end < 0 {
			out = out[:start]
			break
		}
		out = out[:start] + " " + out[start+end+2:]
	}
	return out
}

// validateCron checks a five field expression, with an optional CRON_TZ prefix.
func validateCron(expr string) error {
	if rest, ok := strings.CutPrefix(expr, "CRON_TZ="); ok {
		i := strings.IndexByte(rest, ' ')
		if i < 0 {
			return fmt.Errorf("the time zone prefix is not followed by an expression")
		}
		expr = rest[i+1:]
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return fmt.Errorf("it has %d fields, and a cron expression has 5", len(fields))
	}
	bounds := [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	for i, f := range fields {
		if err := validateCronField(f, bounds[i][0], bounds[i][1]); err != nil {
			return fmt.Errorf("field %d (%q) is not valid: %w", i+1, f, err)
		}
	}
	return nil
}

func validateCronField(f string, lo, hi int) error {
	for _, part := range strings.Split(f, ",") {
		step := part
		if i := strings.IndexByte(part, '/'); i >= 0 {
			step = part[:i]
			n, err := strconv.Atoi(part[i+1:])
			if err != nil || n <= 0 {
				return fmt.Errorf("the step must be a positive number")
			}
		}
		if step == "*" {
			continue
		}
		if i := strings.IndexByte(step, '-'); i > 0 {
			from, err1 := strconv.Atoi(step[:i])
			to, err2 := strconv.Atoi(step[i+1:])
			if err1 != nil || err2 != nil {
				return fmt.Errorf("the range must be two numbers")
			}
			if from < lo || to > hi || from > to {
				return fmt.Errorf("the range must be within %d to %d", lo, hi)
			}
			continue
		}
		n, err := strconv.Atoi(step)
		if err != nil {
			return fmt.Errorf("expected a number, a range, or *")
		}
		if n < lo || n > hi {
			return fmt.Errorf("the value must be within %d to %d", lo, hi)
		}
	}
	return nil
}

// declaredAt reports whether a dotted path was actually written in the
// document.
//
// nodeAt cannot answer this: it deliberately falls back to the containing
// mapping when a key is absent, so that a problem about a missing key can
// still point at a line. That fallback makes it useless for asking whether
// somebody set a value, and the difference matters wherever normalization
// fills a field in. A default the engine chose is not a promise the author
// made, and refusing one as though it were would fail every manifest.
func declaredAt(doc *yaml.Node, dotted string) bool {
	if doc == nil || dotted == "" {
		return false
	}
	n := doc
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	for _, seg := range splitPath(dotted) {
		n = mapValue(n, seg.key)
		if n == nil {
			return false
		}
		if seg.index >= 0 {
			if n.Kind != yaml.SequenceNode || seg.index >= len(n.Content) {
				return false
			}
			n = n.Content[seg.index]
		}
	}
	return true
}

// nodeAt resolves a dotted path such as services[1].port to its YAML node, so
// that a semantic problem can name the line the user has to edit.
func nodeAt(doc *yaml.Node, dotted string) *yaml.Node {
	if doc == nil || dotted == "" {
		return nil
	}
	n := doc
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	for _, seg := range splitPath(dotted) {
		if n == nil {
			return nil
		}
		if seg.index >= 0 {
			n = mapValue(n, seg.key)
			if n == nil || n.Kind != yaml.SequenceNode || seg.index >= len(n.Content) {
				return n
			}
			n = n.Content[seg.index]
			continue
		}
		next := mapValue(n, seg.key)
		if next == nil {
			// The key is absent, which is often exactly the problem. Point at
			// the containing mapping rather than nothing.
			return n
		}
		n = next
	}
	return n
}

type pathSeg struct {
	key   string
	index int
}

func splitPath(dotted string) []pathSeg {
	var out []pathSeg
	for _, part := range strings.Split(dotted, ".") {
		if i := strings.IndexByte(part, '['); i >= 0 && strings.HasSuffix(part, "]") {
			idx, err := strconv.Atoi(part[i+1 : len(part)-1])
			if err != nil {
				idx = -1
			}
			out = append(out, pathSeg{key: part[:i], index: idx})
			continue
		}
		out = append(out, pathSeg{key: part, index: -1})
	}
	return out
}

func mapValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// ledgerTableName is what database.migrations.table may be: a bare or schema
// qualified identifier, because it is interpolated into a query and anything
// else would be a second way to run SQL from the manifest.
var ledgerTableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)

// validName is the shape a datastore name has to take, which is the shape
// schemas/manifest.v1.json already requires of a service name. A store is
// reached by name from inside the environment, so it has to be a hostname.
var validName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// validEngine allows an underscore where validName does not, because engine
// names are written rather than resolved and a few of them carry one.
var validEngine = regexp.MustCompile(`^[a-z0-9]([a-z0-9_-]{0,38}[a-z0-9])?$`)

// validEnvName is the name of an environment variable, which is what every
// field in this manifest that reaches a credential holds instead of the
// credential.
var validEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// streamProtocolFor reports the byte stream protocol a rule's host names, when
// the host spells out a port that carries one.
//
// Only an explicit port answers here. A rule that names a host and no port is
// about whatever port the application dials, which is not knowable until it
// dials one, and the sidecar refuses an unhonourable mode on the connection
// itself for exactly that case. This catches the half a manifest can state.
func streamProtocolFor(host string) (schema.StreamProtocol, bool) {
	_, portText, err := net.SplitHostPort(strings.TrimSpace(host))
	if err != nil {
		return schema.StreamProtocol{}, false
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return schema.StreamProtocol{}, false
	}
	for _, proto := range schema.ByteStreamProtocols {
		if proto.Port == port {
			return proto, true
		}
	}
	return schema.StreamProtocol{}, false
}

// streamModeRefusal says what a mode needs that a byte stream cannot give it,
// and is empty for the two modes that need nothing.
func streamModeRefusal(mode schema.Mode) string {
	switch mode {
	case schema.ModeCapture:
		return "Capture has to understand a message before it can record one. Use block or allow for this host, or reach it over HTTP where the request can be read."
	case schema.ModeMock:
		return "Mock has to understand a request before it can choose a fixture for it. Use block or allow for this host, or reach it over HTTP where the request can be read."
	case schema.ModeSynth:
		return "Synth has to describe a request to a model before it can invent a response. Use block or allow for this host, or reach it over HTTP where the request can be read."
	case schema.ModeSandbox:
		return "Sandbox has to find the credential in the request before it can replace it, and forwarding without replacing would send the application's own credential to the real provider. Use block or allow for this host."
	}
	return ""
}

// chaos refuses a fault that could not be run as written.
//
// The bounds the schema declares are enforced for free by boundsPass, so what
// is here is only what a bound cannot say: a parameter that belongs to one
// kind and was given to another, a service that this manifest does not
// declare, a duration that does not parse, and the two combinations that would
// produce a fault which cannot be aimed at anything.
//
// A fault whose parameters are wrong is refused here, where the author is
// looking at the file, rather than at the moment it is injected into a running
// environment. The engine refuses it there too, because a fault reaches that
// package from a flag as well as from a manifest, and the parameter that is
// wrong is the same parameter either way.
func (v *validator) chaos(m *schema.Manifest) {
	if m.Chaos == nil {
		return
	}
	services := map[string]bool{}
	for _, s := range m.Services {
		services[s.Name] = true
	}
	seen := map[string]int{}
	for i := range m.Chaos.Faults {
		f := &m.Chaos.Faults[i]
		base := fmt.Sprintf("chaos.faults[%d]", i)

		if n, ok := seen[f.Name]; ok {
			v.add(base+".name",
				fmt.Sprintf("Two faults are both called %q.", f.Name),
				fmt.Sprintf("Rename one. A report names a finding by its fault, and two faults with one name make a finding "+
					"that could have come from either; the first is at chaos.faults[%d].", n))
		} else if f.Name != "" {
			seen[f.Name] = i
		}

		switch f.Target {
		case schema.FaultTargetService:
			switch {
			case strings.TrimSpace(f.Service) == "":
				v.add(base+".service",
					"A fault targets a service and names none.",
					"Name one of the services antifailure.yaml declares, or set target to database.")
			case !services[f.Service]:
				v.add(base+".service",
					fmt.Sprintf("The fault targets the service %q, which antifailure.yaml does not declare.", f.Service),
					"Name a service from the services block. A fault can only reach a container this app copy created.")
			}
		default:
			if !m.HasPostgres() {
				v.add(base+".target", "A fault cannot target the database when database.provider is none.", "")
			}
			if strings.TrimSpace(f.Service) != "" {
				v.add(base+".service",
					fmt.Sprintf("The fault names the service %q and its target is %s.", f.Service, f.Target),
					"Set target to service, or remove the service name.")
			}
		}

		if f.Kind == schema.FaultProcessKill {
			if strings.TrimSpace(f.Process) == "" {
				v.add(base+".process",
					"A process_kill fault names no process.",
					"Give a substring of the command line to match, for example \"postgres: checkpointer\". "+
						"Killing an unnamed process would kill whichever one happened to be listed first.")
			}
		} else if strings.TrimSpace(f.Process) != "" {
			v.add(base+".process",
				fmt.Sprintf("The fault names a process and its kind is %s, which kills no process.", f.Kind),
				"Remove the process, or set kind to process_kill.")
		}

		if f.Kind != schema.FaultDiskFill {
			if f.HeadroomBytes != 0 {
				v.add(base+".headroom_bytes",
					fmt.Sprintf("The fault states headroom and its kind is %s, which fills nothing.", f.Kind),
					"Remove headroom_bytes, or set kind to disk_fill.")
			}
			if f.MaxFillBytes != 0 {
				v.add(base+".max_fill_bytes",
					fmt.Sprintf("The fault states a fill cap and its kind is %s, which fills nothing.", f.Kind),
					"Remove max_fill_bytes, or set kind to disk_fill.")
			}
		} else if f.HeadroomBytes != 0 && f.MaxFillBytes != 0 && f.HeadroomBytes >= f.MaxFillBytes {
			v.add(base+".max_fill_bytes",
				fmt.Sprintf("The fill cap of %d bytes is not more than the %d bytes of headroom.",
					f.MaxFillBytes, f.HeadroomBytes),
				"Raise max_fill_bytes above headroom_bytes. A cap at or below the headroom refuses every fill it is asked for.")
		}

		if f.Kind == schema.FaultNetworkDelay {
			v.networkDelay(base, f)
		} else {
			if strings.TrimSpace(f.Delay) != "" {
				v.add(base+".delay",
					fmt.Sprintf("The fault states a delay and its kind is %s, which delays nothing.", f.Kind),
					"Remove delay, or set kind to network_delay.")
			}
			if strings.TrimSpace(f.Jitter) != "" {
				v.add(base+".jitter",
					fmt.Sprintf("The fault states a jitter and its kind is %s, which delays nothing.", f.Kind),
					"Remove jitter, or set kind to network_delay.")
			}
		}

		v.faultDuration(base+".after", f.After)
		v.faultDuration(base+".hold", f.Hold)
	}

	if cr := m.Chaos.CrashRecovery; cr != nil {
		v.faultDuration("chaos.crash_recovery.recovery_timeout", cr.RecoveryTimeout)
	}

	if m.Chaos.Enabled && len(m.Chaos.Faults) == 0 {
		v.add("chaos.faults",
			"Chaos is enabled and no faults are declared.",
			"Declare a fault, or set enabled to false. A chaos block that injects nothing reports a recovery nobody caused.")
	}
}

// networkDelay refuses a network_delay that cannot be applied as written.
//
// The delay is required and bounded to between 1ms and 30s, the same bounds the
// fault package enforces when it is handed one from somewhere other than a
// manifest. The jitter is optional, and when it is given it may not be negative
// and may not be greater than the delay: a jitter larger than the delay asks
// for packets that arrive before they were sent, which is not a shape of network
// anybody has, and netem would accept it and produce a fault nobody can describe.
func (v *validator) networkDelay(base string, f *schema.Fault) {
	const minDelay, maxDelay = time.Millisecond, 30 * time.Second
	delay, delayOK := v.networkDuration(base+".delay", f.Delay)
	if strings.TrimSpace(f.Delay) == "" {
		v.add(base+".delay",
			"A network_delay fault names no delay.",
			"Give the latency to add, between 1ms and 30s, for example 300ms. A fault with no delay adds nothing and reports a recovery from it.")
	} else if delayOK && (delay < minDelay || delay > maxDelay) {
		v.add(base+".delay",
			fmt.Sprintf("The delay of %s is outside the range the engine can apply, which is between 1ms and 30s.", f.Delay),
			"Give a delay between 1ms and 30s. Below a millisecond netem cannot express it, and above thirty seconds the fault is a dead network, which network_partition says more plainly.")
	}
	if strings.TrimSpace(f.Jitter) == "" {
		return
	}
	jitter, jitterOK := v.networkDuration(base+".jitter", f.Jitter)
	if jitterOK && jitter < 0 {
		v.add(base+".jitter",
			fmt.Sprintf("The jitter %q is negative.", f.Jitter),
			"Give a jitter of zero or more, or remove it.")
	} else if jitterOK && delayOK && jitter > delay {
		v.add(base+".jitter",
			fmt.Sprintf("The jitter of %s is greater than the delay of %s, so packets would arrive before they were sent.", f.Jitter, f.Delay),
			"Give a jitter no greater than the delay, or raise the delay.")
	}
}

// networkDuration parses a duration for a network_delay field and refuses one
// that is not a duration. It exists beside faultDuration rather than in place of
// it, because faultDuration accepts a zero or negative value for after and hold
// and the delay fields have their own bounds.
func (v *validator) networkDuration(path, value string) (time.Duration, bool) {
	if strings.TrimSpace(value) == "" {
		return 0, false
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		v.add(path,
			fmt.Sprintf("%q is not a duration.", value),
			"Write it as a number and a unit, for example 300ms.")
		return 0, false
	}
	return d, true
}

// faultDuration refuses a duration the engine could not read.
//
// The schema's pattern already refuses most of these, and this catches the one
// it cannot: a value that matches the pattern and overflows, which would
// otherwise reach the engine as a negative wait.
func (v *validator) faultDuration(path, value string) {
	if strings.TrimSpace(value) == "" {
		return
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		v.add(path,
			fmt.Sprintf("%q is not a duration.", value),
			"Write it as a number and a unit, for example 5s or 500ms.")
		return
	}
	if d < 0 {
		v.add(path,
			fmt.Sprintf("%q is a negative duration.", value),
			"Give a duration of zero or more.")
	}
}

// checkEnv validates the env list of one check. Each entry is a variable name
// the check may read from the engine's environment, so a name the engine itself
// uses for a credential is refused here, where the author can see it, rather
// than being passed through at run time.
func (v *validator) checkEnv(base string, c *schema.Check, secrets map[string]bool, seen map[string]bool) {
	if len(c.Env) == 0 {
		return
	}
	if c.Service != "" {
		v.add(base+".env",
			fmt.Sprintf("Check %q names env, and it runs in service %q, which has its own environment variables.", c.Name, c.Service),
			"env applies to a host check only. A service check uses its container's environment variables, so set what it needs in that container.")
	}
	if len(c.Env) > maxCheckEnv {
		v.add(base+".env",
			fmt.Sprintf("Check %q names %d environment variables, more than the %d allowed.", c.Name, len(c.Env), maxCheckEnv),
			"Pass what the check needs through its own configuration instead of a long list of variables.")
	}
	for j, name := range c.Env {
		field := fmt.Sprintf("%s.env[%d]", base, j)
		switch {
		case !checkEnvName.MatchString(name) || len(name) > maxCheckEnvName:
			v.add(field,
				fmt.Sprintf("%q in check %q is not an environment variable name.", name, c.Name),
				"Write the name as the environment sets it: letters, digits and underscores, not starting with a digit.")
		case secrets[name] || check.DeclaredEnvRefused(name):
			v.add(field,
				fmt.Sprintf("%s is one of the engine's own credentials, and a check never receives those.", name),
				"Pass what the check needs through its own configuration instead.")
		case seen[name]:
			v.add(field,
				fmt.Sprintf("%s is named twice in the env of check %q.", name, c.Name),
				"List each variable once.")
		}
		seen[name] = true
	}
}

// maxCheckEnv and maxCheckEnvName bound the env list. They are the same numbers
// the published schema states, so a manifest the schema accepts is not refused
// here for its size, and the reverse.
const (
	maxCheckEnv     = 50
	maxCheckEnvName = 128
)

// checkEnvName is the shape of a variable name a check may name in env.
var checkEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// providerDefaultKeyNames is the variable each hosted database provider reads
// its API key from when database.api_key_env is left out. The engine reads
// these names in newDatabaseProvider (env.go); they are secrets whether or not
// the manifest spells them out, so SecretEnvNames must count them too.
//
// env.go and env/missingsecrets.go hold the same map for the other half of the
// job. The parity test in env/missingsecrets_names_test.go holds the two
// together.
var providerDefaultKeyNames = map[schema.DBProvider]string{
	schema.DBNeon:     "NEON_API_KEY",
	schema.DBXata:     xata.DefaultAPIKeyVariable,
	schema.DBSupabase: "SUPABASE_ACCESS_TOKEN",
	schema.DBDBLab:    "DBLAB_VERIFICATION_TOKEN",
	schema.DBPgURL:    pgurl.DefaultVariable,
}

// SecretEnvNames returns, de-duplicated and sorted, the environment variable
// names the manifest treats as secrets. A check may not receive any of them.
//
// The names come from five places:
//
//   - Every field whose key ends in _env, such as database.source_url_env and
//     auth.token_env. The walk is over the manifest's JSON form, so a field
//     added later is covered without a new case here.
//   - The default key variable of each hosted database provider, for a
//     provider whose api_key_env is left out. An explicit api_key_env replaces
//     the default and the default is then not a secret the engine reads.
//   - The credential of every egress rule.
//   - The variable a service is read from (from), wherever it is set.
//   - The name of a service env entry that has no literal value, or that is
//     a sandbox value. A literal value is in the repository and is not a
//     secret, unless it is handed to the sandbox.
//
// Egress and service names are the ones change.go (manifestSecrets) exports
// to a job. Every name that function returns must appear here too, or a check
// could receive a secret the job did not export, or the reverse.
func SecretEnvNames(m *schema.Manifest) []string {
	if m == nil {
		return nil
	}
	seen := map[string]bool{}
	add := func(name string) {
		if name != "" {
			seen[name] = true
		}
	}

	if raw, err := json.Marshal(m); err == nil {
		var doc any
		if err := json.Unmarshal(raw, &doc); err == nil {
			var walk func(any)
			walk = func(n any) {
				switch x := n.(type) {
				case map[string]any:
					for k, val := range x {
						if s, ok := val.(string); ok && strings.HasSuffix(k, "_env") {
							add(s)
						}
						walk(val)
					}
				case []any:
					for _, e := range x {
						walk(e)
					}
				}
			}
			walk(doc)
		}
	}

	if db := m.Database; db != nil && db.APIKeyEnv == "" {
		add(providerDefaultKeyNames[db.Provider])
	}
	if m.Egress != nil {
		for _, r := range m.Egress.Rules {
			add(r.Credential)
		}
	}
	for _, s := range m.Services {
		for _, v := range s.Env {
			if !v.HasValue() && !v.PublicURL || v.Sandbox {
				add(v.Name)
			}
			add(v.From)
		}
	}

	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func stringSet(names []string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out
}

func (v *validator) alternativeControls(base, name, control string, labels, expect []string) {
	if len(labels) == 0 {
		return
	}
	seen := map[string]bool{control: true}
	for _, label := range labels {
		if control == "" || len(expect) == 0 || strings.TrimSpace(label) == "" || seen[label] {
			v.add(base+".alternative_controls", fmt.Sprintf("Task %q needs distinct opening choices and an expectation.", name), "Set control and expect, and list additional labels once.")
			return
		}
		seen[label] = true
	}
}
