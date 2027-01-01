package cli

import (
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

// Every command's worked example, in one table.
//
// The reason they are here rather than beside each command: before this, three
// commands out of sixty five had an example and sixty two had a list of flags.
// A flag list tells a reader what the switches are called. It does not tell
// them what the command is for, and it never tells them the shape of a real
// invocation, which is the thing somebody actually wants at the moment they
// run af something --help. The three that had one had it because whoever wrote
// those three thought of it, which is exactly the drift a shared table
// prevents: sixty five examples in one place can be read for consistency in a
// minute, and sixty five examples spread over twenty six files cannot.
//
// TestEveryCommandHasAWorkedExample holds both directions, the way the error
// catalogue does: a command with no entry fails, and an entry naming a command
// that does not exist fails too, so the table can neither rot nor drift.
//
// A line beginning with # is a comment and is not run. The first line that is
// not a comment is what a usage error offers as the thing to try, so put the
// plainest invocation first.
var commandExamples = map[string]string{
	"af incident":         "af incident list\naf incident inspect billing-failure",
	"af incident import":  "af incident import capture.json",
	"af incident list":    "af incident list",
	"af incident inspect": "af incident inspect billing-failure",
	"af incident save":    "af incident save billing-failure --scenario billing --pointer /recommendation --original '\"charge\"' --expected '\"review\"' --table subscriptions",
	"af replay":           "af replay billing --candidate HEAD",
	"af replay inspect":   "af replay inspect rpl_example",
	"af replay recover":   "af replay recover rpl_example",
	"af replay retire":    "af replay retire billing --reason 'The billing workflow was removed'",
	"af eval":             "af eval run suite.json",
	"af eval run":         "af eval run suite.json --candidate HEAD",
	"af change": "" +
		"# Compare with the base branch.\n" +
		"af change\n" +
		"# Compare with a ref you choose, or read a diff you already have.\n" +
		"af change --base origin/main\n" +
		"af change --diff pr.patch",
	"af ci": "" +
		"# What CI runs: up, migrate, test, load, gate, report, down.\n" +
		"af ci\n" +
		"# --report is Markdown for a person, --report-json is the same run\n" +
		"# for a program.\n" +
		"af ci --report report.md --report-json report.json --keep",
	"af mcp": "" +
		"# Your MCP client starts this. In a terminal it waits and prints nothing.\n" +
		"af mcp\n" +
		"# If your client cannot set a working directory, use -C with the full path.\n" +
		"af mcp -C /path/to/your-project",
	"af doctor": "af doctor\naf doctor -o json",
	"af update": "af update\n# See the newest version without changing any file.\naf update --check -o json",
	"af start": "" +
		"# See where you are and what to run next.\n" +
		"af start\n" +
		"af start -o json",
	"af down": "af down\naf down --branch feature/checkout",
	"af env":  "af env list",
	"af env list": "" +
		"af env list\n" +
		"af env list -o json",
	"af env prune": "" +
		"# List app copies older than a day. Removes nothing.\n" +
		"af env prune\n" +
		"# Remove what was listed.\n" +
		"af env prune --yes\n" +
		"# List, then remove, every app copy on this machine.\n" +
		"af env prune --older-than 0s\n" +
		"af env prune --older-than 0s --yes",
	"af env reap": "" +
		"# List app copies past their lifetime, then remove them.\n" +
		"af env reap\n" +
		"af env reap --yes",
	"af env extend": "" +
		"# Keep it for two more hours from now.\n" +
		"af env extend af-orders-feature-checkout-05ca6c --for 2h\n" +
		"af env extend af-orders-feature-checkout-05ca6c --for 2h --reason 'debugging the failing checkout'",
	"af env pull": "af env pull af-orders-feature-checkout-05ca6c",
	"af explain":  "af explain\naf explain AF-SEC-001\naf explain -o json",
	"af explore": "" +
		"# Explore every goal in antifailure.yaml.\n" +
		"af explore\n" +
		"# One goal, as the owner, from the billing page, on a phone, in eight steps.\n" +
		"af explore --only upgrade-a-plan --persona owner --start /settings/billing --viewport phone --budget 8\n" +
		"# Print a task (workflows in antifailure.yaml) that repeats the exploration.\n" +
		"af explore --emit-workflow",
	"af fidelity": "" +
		"af fidelity\n" +
		"af fidelity -o json",
	"af github": "af github init",
	"af github init": "" +
		"# Write .github/workflows/antifailure.yml and list the optional secrets.\n" +
		"af github init\n" +
		"# Replace an Actions file you edited with the template.\n" +
		"af github init --force",
	"af golden": "af golden list",
	"af golden gc": "" +
		"# List which copies would go and which would stay. Removes nothing.\n" +
		"af golden gc\n" +
		"af golden gc --yes\n" +
		"af golden gc --keep 3 --yes\n" +
		"# List, then remove, every copy, including the newest verified one.\n" +
		"af golden gc --all\n" +
		"af golden gc --all --yes\n" +
		"af golden gc --all --yes --with-environments",
	"af golden list": "af golden list",
	"af golden pull": "" +
		"af golden pull\n" +
		"af golden pull gv_20260830044013_74234e98",
	"af golden refresh": "af golden refresh",
	"af setup":          "af setup\naf setup --yes --answers answers.yaml",
	"af mask decide":    "af mask decide public.maker_accounts.id preserve --why 'an operator account id, names no customer'",
	"af golden verify":  "af golden verify gv_20260830044013_74234e98",
	"af inbox":          "af inbox list",
	"af inbox get":      "af inbox get 1",
	"af inbox list": "" +
		"af inbox list\n" +
		"af inbox list --to ada@example.com --limit 5",
	"af inbox wait": "" +
		"# Wait until the message arrives or the time runs out.\n" +
		"af inbox wait --to ada@example.com\n" +
		"af inbox wait --subject 'Verify your email' --timeout 60s",
	"af personas":         "af personas session owner",
	"af personas session": "af personas session owner -o json",
	"af init": "" +
		"af init\n" +
		"af init --non-interactive --answer database.present=yes",
	"af insights": "" +
		"# Test your migrations on a temporary database made from your safe copy.\n" +
		"af insights\n" +
		"# Save a report on the base branch, then compare with it on yours.\n" +
		"af insights --save baseline.json\n" +
		"af insights --baseline baseline.json",
	"af insights live": "" +
		"# Open the pages of today's release while your migrations run.\n" +
		"af insights live\n" +
		"af insights live --route /orders --route /products",
	"af invariants": "af invariants",
	"af chaos": "" +
		"# Cause the failures in antifailure.yaml and check the recovery.\n" +
		"af chaos\n" +
		"\n" +
		"# Use another branch's app copy.\n" +
		"af chaos --branch fix-the-outbox\n" +
		"\n" +
		"# Print the full result as JSON.\n" +
		"af chaos -o json",
	"af license":         "af license status",
	"af license install": "af license install AF-LICENSE-KEY",
	"af license remove":  "af license remove",
	"af license status":  "af license status",
	"af load":            "af load smoke",
	"af load run": "" +
		"# Send the mix of routes from your traffic data.\n" +
		"af load run\n" +
		"af load run --duration 60s --scale 2",
	"af load scenario": "" +
		"af load scenario\n" +
		"af load scenario --only checkout --concurrency 20",
	"af load smoke": "af load smoke",
	"af load sql": "" +
		"# Run transactions straight against the database.\n" +
		"af load sql\n" +
		"af load sql --concurrency 16 --duration 2m --think-time 20ms\n" +
		"af load sql --only 'read one order' --transactions 500",
	"af login": "" +
		"af login\n" +
		"af login --control-plane https://app.antifailure.dev --no-browser",
	"af logout": "af logout",
	"af logs": "" +
		"af logs\n" +
		"af logs web --tail 100",
	"af mask": "af mask plan",
	"af mask init": "" +
		"# Write masking.yaml from your database schema.\n" +
		"af mask init\n" +
		"af mask init --force",
	"af mask apply": "" +
		"# Mask an unmasked branch. This cannot be undone.\n" +
		"af mask apply",
	"af mask crossstore": "" +
		"# Reads table definitions and no rows.\n" +
		"af mask crossstore\n" +
		"af mask crossstore --branch main",
	"af mask plan": "af mask plan",
	"af mask preview": "" +
		"af mask preview\n" +
		"af mask preview --table users --rows 5",
	"af mask verify": "af mask verify",
	"af model":       "af model show",
	"af model show":  "af model show\naf model show -o json",
	"af model test": "" +
		"# Make one cheap call to check the key.\n" +
		"af model test\n" +
		"af model test --timeout 10s",
	"af model set": "" +
		"# Read the key from a variable or a file, never from the command line.\n" +
		"af model set anthropic --from-env ANTHROPIC_API_KEY\n" +
		"af model set anthropic --stdin < key.txt",
	"af model rm": "af model rm anthropic",
	"af net":      "af net policy",
	"af net explain": "" +
		"af net explain GET https://api.stripe.com/v1/charges\n" +
		"af net explain POST https://api.resend.com/emails",
	"af net log": "" +
		"af net log\n" +
		"af net log --blocked --limit 20",
	"af net policy": "af net policy",
	"af net record": "" +
		"af net record --host api.example.com\n" +
		"af net record --host api.example.com --dry-run",
	"af oracle": "" +
		"# Compare your change with the version it replaces.\n" +
		"af oracle\n" +
		"af oracle --baseline origin/main --fail-on minor",
	"af provider":        "af provider list",
	"af provider budget": "af provider budget anthropic 50",
	"af provider list":   "af provider list",
	"af provider rm":     "af provider rm anthropic",
	"af provider set": "" +
		"# Asks for the key without showing it.\n" +
		"af provider set anthropic\n" +
		"af provider set anthropic --stdin\n" +
		"af provider set anthropic --from-env ANTHROPIC_API_KEY",
	"af runner":       "af runner check",
	"af runner check": "af runner check",
	"af runner install": "" +
		"af runner install\n" +
		"af runner install --skip-browser",
	"af secret":      "af secret list",
	"af secret list": "af secret list",
	"af secret rm":   "af secret rm STRIPE_SECRET_KEY",
	"af secret set": "" +
		"# Asks for the value without showing it.\n" +
		"af secret set STRIPE_SECRET_KEY\n" +
		"af secret set STRIPE_SECRET_KEY --stdin",
	"af status":  "af status\naf status -o json",
	"af support": "af support bundle",
	"af support bundle": "" +
		"# Known secrets are removed. It lists every file it included.\n" +
		"af support bundle\n" +
		"af support bundle --archive af-support.zip",
	"af test": "" +
		"af test\n" +
		"af test --only checkout --headed",
	"af watch": "" +
		"af watch\n" +
		"af watch --only checkout",
	"af token":      "af token list",
	"af token list": "af token list",
	"af token create": "" +
		"# Copy the token now. It is shown only once.\n" +
		"af token create ci\n" +
		"af token create ci --control-plane https://app.antifailure.dev",
	"af token rm": "af token rm afe_1a2b3c4d",
	"af traffic":  "af traffic show",
	"af traffic record": "" +
		"# Read a trace export or an access log you already have.\n" +
		"af traffic record\n" +
		"af traffic record --from telemetry/traces.json --out .antifailure/traffic.json",
	"af traffic show": "af traffic show",
	"af up": "" +
		"af up\n" +
		"af up --rebuild --hud",
	"af version": "af version\naf version --short",
	"af volume":  "af volume show",
	"af volume record": "" +
		"# Connects to the database that database.source_url_env names. Reads no rows.\n" +
		"af volume record\n" +
		"af volume record --out .antifailure/volume.json",
	"af volume show": "af volume show",
	"af coverage": "" +
		"# Show the coverage saved by the last run.\n" +
		"af coverage\n" +
		"af coverage --refresh",
	"af cron":      "af cron list",
	"af cron list": "af cron list",
	"af cron run": "" +
		"af cron run tick\n" +
		"af cron run tick --expect-status 200 --expect-body ok",
	"af webhook": "af webhook list",
	"af webhook list": "" +
		"af webhook list\n" +
		"af webhook list stripe",
	"af webhook trigger": "" +
		"af webhook trigger stripe checkout.session.completed\n" +
		"af webhook trigger stripe invoice.paid --set id=in_123 --set amount_paid=4900",
	"af whoami": "af whoami\naf whoami --offline",
}

// attachExamples puts each command's example on the command.
//
// Applied by walking the tree rather than by naming commands, so a command
// added tomorrow is covered by the test that every command has one, not
// silently skipped by a list somebody forgot to extend.
func attachExamples(root *cobra.Command) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if ex, ok := commandExamples[c.CommandPath()]; ok {
			c.Example = indentExample(ex)
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
}

// indentExample puts the example under the Examples heading at the same two
// columns everything else in this tree is indented by.
func indentExample(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i, l := range lines {
		lines[i] = "  " + l
	}
	return strings.Join(lines, "\n")
}

// ExampleCommandPaths is the set of commands the table covers.
//
// Exported for the test that holds the table and the command tree to each
// other. Nothing else has any business reading it.
func ExampleCommandPaths() []string {
	out := make([]string, 0, len(commandExamples))
	for k := range commandExamples {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
