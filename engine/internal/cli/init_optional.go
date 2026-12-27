package cli

import (
	"fmt"
	"slices"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const noTestKey = "No test key was supplied for "

// Only drafted sandbox variables are made optional. A required variable
// anywhere in the application still requires a key.
func optionalTests(res *detect.Result) {
	declared := map[string]bool{}
	for _, svc := range res.Draft.Services {
		for i, v := range svc.Env {
			declared[v.Name] = true
			if v.Sandbox {
				svc.Env[i].Required = new(false)
			}
		}
	}
	if e := res.Draft.Egress; e != nil {
		for i := range e.Rules {
			rule := &e.Rules[i]
			if rule.Mode == schema.ModeSandbox && !declared[rule.Credential] {
				rule.Note = fmt.Sprintf("No service declares %s. Calls are blocked and the integration is not tested.", rule.Credential)
				rule.Mode, rule.Credential = schema.ModeBlock, ""
			}
		}
	}
	for i, d := range res.Env {
		if d.Class == detect.EnvClassSandbox {
			res.Env[i].Why = "Without a test key, calls are blocked and the integration is not tested."
		}
	}
}

// Resolve against the same sources as the environment. Change only this
// run's copy. A later run can pick up a key without editing the manifest.
func blockUnconfigured(m *schema.Manifest, present func(string) bool) {
	if m.Egress == nil {
		return
	}
	optional := map[string]bool{}
	for _, svc := range m.Services {
		for _, v := range svc.Env {
			eligible := v.Sandbox && !v.IsRequired() && v.From == "" && v.Scope == ""
			if _, seen := optional[v.Name]; !seen || !eligible {
				optional[v.Name] = eligible
			}
		}
	}
	blocked := map[string]string{}
	for i := range m.Egress.Rules {
		rule := &m.Egress.Rules[i]
		key := rule.Credential
		if rule.Mode != schema.ModeSandbox || !optional[key] || present(key) {
			continue
		}
		rule.Mode, rule.Credential = schema.ModeBlock, ""
		rule.Note = fmt.Sprintf("%s%s. Calls are blocked and the integration is not tested.", noTestKey, key)
		blocked[key] = rule.Note
	}
	for i := range m.Services {
		svc := &m.Services[i]
		svc.Env = slices.DeleteFunc(svc.Env, func(v schema.EnvVar) bool { return v.Sandbox && blocked[v.Name] != "" })
	}
}

func untestedProviders(m *schema.Manifest) []string {
	var notes []string
	if m != nil && m.Egress != nil {
		for _, r := range m.Egress.Rules {
			if r.Mode == schema.ModeBlock {
				notes = append(notes, r.Host+" was not tested because calls were blocked. "+r.Note)
			}
		}
	}
	return notes
}
