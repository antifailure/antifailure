package mcp

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
)

// defaultTools are the tools every client sees when it connects. The others are
// specialists: they are served under their own names from the start, and
// find_tools adds them to tools/list when an agent asks for them.
//
// Keep this list short. A new capability belongs inside check_change.
var defaultTools = []string{
	"set_up_project",
	"check_change",
	"get_rehearsal_run",
	"cancel_rehearsal_run",
	"explain_error",
	"search_documentation",
	"read_documentation_page",
	"find_tools",
}

// worksWithoutProject are the tools that answer before antifailure.yaml exists.
// They read this machine, this build's own pages or the error list.
var worksWithoutProject = map[string]bool{
	"set_up_project":          true,
	"explain_error":           true,
	"search_documentation":    true,
	"list_documentation":      true,
	"read_documentation_page": true,
	"check_prerequisites":     true,
	"find_tools":              true,
}

// listChangedIgnoredBy are the clients that do not read tools/list again after
// notifications/tools/list_changed, by the name each sends in the handshake.
//
// A tool that such a client never lists cannot be called from it. Routing the
// call through a general tool would hide the specialist's own name and its
// destructiveHint from the approval prompt, so these clients get every tool in
// the first list. Codex loads tool definitions on demand itself, so the full
// list does not fill its context.
//
// Decided by the project's owner: Codex on 2026-12-22, Cursor on 2026-12-27.
// Codex 0.169.0 reads the list again only with its mcp_tool_list_changed
// feature, which is off by default. "Cursor" is Cursor's command line tool, and
// 2026.12.23 does not read it again. The Cursor app is not here: it calls itself
// "cursor-vscode", and 3.33.23 reads the list again.
var listChangedIgnoredBy = map[string]bool{
	"codex-mcp-client": true,
	"Cursor":           true,
}

// maxToolsOpened bounds what one question opens, so that a vague question does
// not put the whole list back.
const maxToolsOpened = 5

// toolWords are words a person would use for a tool that its own name, title
// and description do not contain.
var toolWords = map[string]string{
	"rehearse_migration_safety":       "schema alter table index postgres downtime rewrite blocking locks",
	"run_load_test":                   "performance slow latency throughput stress traffic scale rps",
	"run_sql_workload":                "query performance slow concurrent deadlock contention database load",
	"inject_declared_faults":          "chaos outage crash kill failure resilience recover restart",
	"run_browser_workflows":           "e2e end-to-end click ui test screen playwright login form page task",
	"explore_for_friction":            "ux usability confusing user persona try",
	"start_environment":               "run launch boot bring up preview copy app start",
	"teardown_environment":            "stop delete destroy remove down clean up copy",
	"describe_environment":            "status running url address healthy",
	"read_service_logs":               "log output stdout stderr crash trace debug",
	"inspect_egress_firewall":         "network outside calls blocked host allow third party api outbound",
	"inspect_data_masking":            "pii personal private data anonymize leak masked",
	"apply_data_masking":              "pii personal private data anonymize",
	"prepare_golden":                  "masked safe database copy production data refresh snapshot",
	"inspect_goldens":                 "masked safe database copy production data snapshot versions",
	"remove_old_goldens":              "delete prune disk space masked database copy",
	"remove_expired_environments":     "delete prune disk space clean old",
	"read_captured_messages":          "email mail sms inbox verification code magic link sent",
	"send_webhook_event":              "stripe github callback simulate post",
	"fire_scheduled_route":            "cron job schedule trigger",
	"list_scheduled_routes":           "cron jobs schedules",
	"read_security_findings":          "vulnerability auth injection access secrets",
	"check_prerequisites":             "doctor docker machine ready installed requirements node",
	"check_data_invariants":           "consistency sql data rule rows wrong corrupt",
	"compare_with_previous_release":   "regression behavior changed difference old version",
	"plan_checks_for_change":          "diff which checks affected impact",
	"review_change":                   "code review bugs diff",
	"explain_effective_configuration": "config settings manifest antifailure.yaml value",
	"assess_environment_fidelity":     "realistic same as production difference",
	"verify_model_key":                "api key llm anthropic openai works",
	"describe_model_key":              "api key llm anthropic openai which",
	"describe_control_plane_account":  "login signed in organization budget spending",
	"upgrade":                         "update new version install latest af",
	"extend_environment_lifetime":     "keep longer expire ttl",
}

type foundTool struct {
	Name  string `json:"name"`
	Title string `json:"title,omitempty"`
	// Does is the first sentence of the description. The whole one arrives with
	// tools/list.
	Does string `json:"does"`
	// Changes and Destructive repeat the hints the client gets with the tool.
	ReadOnly    bool `json:"read_only"`
	Destructive bool `json:"destructive"`
	// Listed says the tool was in tools/list before this call.
	Listed bool `json:"already_listed,omitempty"`
}

type findToolsResult struct {
	Kind    string      `json:"kind"`
	Summary string      `json:"summary"`
	Opened  []foundTool `json:"opened"`
	// Others is every specialist that is not open, by name, when the question
	// opened nothing.
	Others    []foundTool `json:"others,omitempty"`
	NextStep  string      `json:"next_step"`
	NotListed string      `json:"if_a_tool_is_missing"`
}

// newFindToolsTool builds find_tools.
//
// It opens tools and never runs one. The person's approval prompt depends on
// that: a call must reach the client under the specialist's own name.
func newFindToolsTool(p *Project, s *Server) *Tool {
	return &Tool{
		Name: "find_tools", Title: "Find and open specialist tools", ReadOnly: true,
		Description: "Find a specialist tool by asking a plain question, and add it to your " +
			"tool list. There are tools to test one migration, send load, use the app in " +
			"a browser, start and remove the app copy, read its logs, captured email and " +
			"outside calls, make the safe database copy, cause failures on purpose, and " +
			"more. Use check_change first: it already runs every check a change needs. " +
			"This tool only opens tools. Call an opened tool by its own name. Without a " +
			"question it lists every specialist.",
		Input: &Schema{Type: "object", Properties: map[string]*Schema{
			"project_id": projectIDSchema(),
			"question": {
				Type: "string", MaxLength: 300, MinLength: 2,
				Description: "What you want to do, in plain words, or the exact name of a tool. " +
					"For example: read the email the application sent.",
			},
		}},
		Handler: func(_ context.Context, _ *Call, args map[string]any) (any, *Fault) {
			if fault := p.checkAssertion(args); fault != nil {
				return nil, fault
			}
			question, _ := args["question"].(string)
			return s.findTools(question), nil
		},
	}
}

// findTools opens the specialists that match a question.
func (s *Server) findTools(question string) findToolsResult {
	out := findToolsResult{
		Kind: "tools_found", Opened: []foundTool{},
		NotListed: "If your tool list does not show an opened tool, your client did not read the " +
			"list again. Ask the person to start this server with 'af mcp --tools all'.",
	}
	stale := s.listUnread
	changed := false
	for _, name := range s.matchTools(question) {
		out.Opened = append(out.Opened, s.describeTool(name))
		changed = s.openTool(name) || changed
	}
	if changed {
		s.toolsChanged()
	}
	switch {
	case len(out.Opened) == 0:
		for _, name := range s.order {
			if !s.listed(name) {
				out.Others = append(out.Others, s.describeTool(name))
			}
		}
		out.Summary = "No question was asked, so nothing was opened. Every specialist tool is named here."
		if question != "" {
			out.Summary = "No tool matches that question, so nothing was opened. Every specialist tool is named here."
		}
		out.NextStep = "Call find_tools with the exact name of the tool you want."
	case stale && !changed:
		out.Summary = fmt.Sprintf("%s already open, and your client has not read the tool list since.",
			plural(len(out.Opened), "This tool is", "These tools are"))
		out.NextStep = "Ask the person to start this server with 'af mcp --tools all', which lists every tool from the start."
	default:
		out.Summary = fmt.Sprintf("%d %s in your tool list now.", len(out.Opened),
			plural(len(out.Opened), "tool is", "tools are"))
		out.NextStep = "Call the tool you need by its own name."
	}
	return out
}

func (s *Server) describeTool(name string) foundTool {
	t := s.tools[name]
	return foundTool{
		Name: t.Name, Title: t.Title, Does: firstSentence(t.Description),
		ReadOnly: t.ReadOnly, Destructive: t.Destructive, Listed: s.listed(name),
	}
}

func firstSentence(s string) string {
	if i := strings.Index(s, ". "); i >= 0 {
		return s[:i+1]
	}
	return s
}

// matchTools ranks the specialists against a question, best first.
func (s *Server) matchTools(question string) []string {
	isDefault := map[string]bool{}
	for _, name := range defaultTools {
		isDefault[name] = true
	}
	var specialists []string
	for _, name := range s.order {
		if !isDefault[name] {
			specialists = append(specialists, name)
		}
	}

	// A tool named outright is the whole answer. Two names open two tools.
	var named []string
	asked := " " + strings.Map(func(r rune) rune {
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return ' '
	}, strings.ToLower(question)) + " "
	for _, name := range specialists {
		if strings.Contains(asked, " "+name+" ") && (strings.Contains(name, "_") || strings.TrimSpace(asked) == name) {
			named = append(named, name)
		}
	}
	if len(named) > 0 {
		return named
	}

	// Rare words decide. Each word counts once for each tool, at the weight of the best
	// place it appears. The words people use rank above a title and below a name.
	weights := map[string]map[string]float64{}
	holders := map[string]int{}
	for _, name := range specialists {
		t := s.tools[name]
		w := map[string]float64{}
		for _, place := range []struct {
			text   string
			weight float64
		}{{t.Description, 1}, {toolWords[name], 3.5}, {t.Title, 3}, {strings.ReplaceAll(name, "_", " "), 4}} {
			for _, word := range questionWords(place.text) {
				w[word] = math.Max(w[word], place.weight)
			}
		}
		weights[name] = w
		for word := range w {
			holders[word]++
		}
	}
	score := map[string]float64{}
	var ranked []string
	for _, name := range specialists {
		for _, word := range questionWords(question) {
			if w := weights[name][word]; w > 0 {
				score[name] += w * math.Log(1+float64(len(specialists))/float64(holders[word]))
			}
		}
		if score[name] > 0 {
			ranked = append(ranked, name)
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool { return score[ranked[i]] > score[ranked[j]] })
	for i, name := range ranked {
		// A tool far behind the best match shares only a common word with the question.
		if i == maxToolsOpened || score[name] < score[ranked[0]]*0.4 {
			return ranked[:i]
		}
	}
	return ranked
}

// smallWords carry no meaning in a question about a tool.
var smallWords = map[string]bool{
	"a": true, "an": true, "and": true, "any": true, "are": true, "as": true, "at": true, "be": true,
	"by": true, "can": true, "did": true, "do": true, "does": true, "for": true, "from": true,
	"has": true, "have": true, "how": true, "i": true, "if": true, "in": true, "is": true, "it": true,
	"me": true, "my": true, "of": true, "on": true, "or": true, "so": true, "that": true, "the": true,
	"there": true, "this": true, "to": true, "tool": true, "tools": true, "want": true, "was": true,
	"what": true, "when": true, "which": true, "with": true, "you": true, "your": true, "all": true,
	"not": true, "one": true, "its": true, "will": true, "would": true, "should": true, "use": true,
}

// questionWords is the distinct words of a text, with common endings removed so
// that "migrations" finds "migration".
func questionWords(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if smallWords[word] || len(word) < 2 {
			continue
		}
		for _, end := range []string{"ing", "es", "s", "ed", "e"} {
			if cut := strings.TrimSuffix(word, end); cut != word && len(cut) >= 3 {
				word = cut
				break
			}
		}
		if !seen[word] {
			seen[word] = true
			out = append(out, word)
		}
	}
	return out
}
