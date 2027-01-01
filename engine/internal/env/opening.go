package env

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Fail before the lifecycle records readiness. A failure on a different
// service's URL cannot stand in for the page the manifest actually opens.
func (o *Orchestrator) checkOpeningPage(ctx context.Context, up *Result, rt provider.Runtime,
	wait func(context.Context, string, time.Duration, func(string)) (int, string, []local.PageAttempt),
) error {
	name := o.opts.Manifest.OpenedService()
	if name == "" {
		return nil
	}
	var timeout string
	for _, svc := range o.opts.Manifest.Services {
		if svc.Name == name {
			timeout = svc.HealthTimeout
			break
		}
	}
	duration, _ := manifest.ParseDuration(timeout)
	if duration <= 0 {
		duration = local.DefaultReadyTimeout
	}
	var address string
	var peers []string
	for _, s := range up.Services {
		if s.Name == name {
			address = s.URL
			peers = s.GatewayPeers
			duration -= s.HealthWait
			break
		}
	}
	status, title, attempts := wait(ctx, address, duration, o.progress)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var hosts []string
	if (status == 0 || status >= 500) && len(peers) > 0 && len(attempts) > 0 {
		hosts = o.refusals(ctx, rt, func(d local.Decision) bool {
			if d.Peer == "" || !slices.Contains(peers, d.Peer) || d.Status != 403 {
				return false
			}
			return slices.ContainsFunc(attempts, func(a local.PageAttempt) bool {
				return !d.At.Before(a.Start) && !d.At.After(a.End)
			})
		})
	}
	return o.openingResult(up, name, timeout, status, title, hosts)
}

func (o *Orchestrator) openingResult(up *Result, name, timeout string, status int, title string, hosts []string) error {
	if status > 0 && status < 500 {
		return nil
	}
	detail := "The opening page for " + name + " did not answer."
	if status != 0 {
		title = strings.Join(strings.Fields(redact.Log(o.hide(redact.PlainText(title)))), " ")
		if text := []rune(title); len(text) > 160 {
			title = string(text[:157]) + "..."
		}
		detail = fmt.Sprintf("The opening page for %s returned HTTP %d", name, status)
		if title != "" {
			detail += " (" + title + ")"
		}
		detail += "."
	}
	if len(hosts) > 0 {
		shown := strings.Join(hosts[:min(len(hosts), 5)], ", ")
		if len(hosts) > 5 {
			shown += fmt.Sprintf(" and %d more", len(hosts)-5)
		}
		detail += " The gateway refused access to " + shown + " during the page request."
	}
	for i := range up.Services {
		if s := &up.Services[i]; s.Name == name {
			s.Ready = false
			s.State = "not ready"
			s.URL = ""
		}
	}
	failure := aferrors.Coded(aferrors.AFRUN004, "service", name, "health", "/", "timeout", timeout, "opening", detail)
	failure.Entry.Message = "{opening}"
	failure.Entry.NextStep = "Check the app and its dependencies with af logs."
	if len(hosts) > 0 {
		failure.Entry.NextStep = "Run 'af net log' to see why."
	}
	return failure
}

// Read the gateway we just started under the same checkout lock. A rule
// describes what would be blocked, not what the app actually tried.
func (o *Orchestrator) startRefusals(ctx context.Context, rt provider.Runtime, started time.Time) []string {
	return o.refusals(ctx, rt, func(d local.Decision) bool { return !d.At.Before(started) })
}

func (o *Orchestrator) refusals(ctx context.Context, rt provider.Runtime, matches func(local.Decision) bool) []string {
	reader, ok := rt.(interface {
		OwnDecisions(context.Context, string, int) ([]local.Decision, error)
	})
	if !ok {
		return nil
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ds, err := reader.OwnDecisions(probe, o.envID, -1)
	if err != nil || ds == nil {
		return nil
	}
	hosts := []string{}
	seen := map[string]bool{}
	for _, d := range ds {
		if !matches(d) || d.Mode != "block" || d.Allowed || d.Browser || d.Via == "internal" || !refusedHost.MatchString(d.Host) {
			continue
		}
		host := o.hide(d.Host)
		if !seen[host] {
			hosts = append(hosts, host)
			seen[host] = true
		}
	}
	slices.Sort(hosts)
	return hosts
}

// A secret source can supply a local address after the manifest was
// loaded. Keep only service names. Never report the resolved URL.
func requireResolvedServices(services []provider.ServiceSpec) error {
	byName := map[string]*provider.ServiceSpec{}
	var todo []string
	for i := range services {
		s := &services[i]
		byName[s.Name] = s
		if !s.Optional {
			todo = append(todo, s.Name)
		}
	}
	seen := map[string]bool{}
	for len(todo) > 0 {
		name := todo[0]
		todo = todo[1:]
		s := byName[name]
		if s == nil || seen[name] {
			continue
		}
		seen[name] = true
		s.Optional = false
		todo = append(todo, s.DependsOn...)
		for _, v := range s.Env {
			if host := schema.AddressHost(v.Reveal()); host != "" {
				todo = append(todo, host)
			}
		}
	}
	for _, s := range services {
		if !s.Optional && s.SkipReason != "" {
			return aferrors.Coded(aferrors.AFRUN040, "detail", "Required service "+s.Name+" could not start. "+s.SkipReason)
		}
	}
	return nil
}
