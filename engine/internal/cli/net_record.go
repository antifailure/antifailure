package cli

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/recordpack"
)

// RecordJSON is the machine readable form of af net record.
type RecordJSON struct {
	Host       string   `json:"host"`
	Received   int      `json:"received"`
	Kept       int      `json:"kept"`
	Routes     int      `json:"routes"`
	Warnings   []string `json:"warnings,omitempty"`
	Recordings string   `json:"recordings"`
	Fixtures   string   `json:"fixtures"`
	Written    bool     `json:"written"`
	DryRun     bool     `json:"dry_run"`
	Rule       string   `json:"rule"`
}

func newNetRecordCommand(env *Env) *cobra.Command {
	var host, out, branch string
	var force, dryRun bool
	cmd := &cobra.Command{
		Use:   "record",
		Short: "Turn a real API's recorded responses into a mock",
		Long: strings.TrimSpace(`
Set record: true on a network rule, and the environment saves the responses that
API sends. This command turns them into a fixture pack, a file of saved
responses. The next run can then answer from the file and not call the API.

It writes fixtures/<host>.json, or the path you give with --out. It also merges
the responses into .antifailure/recordings/<host>.jsonl. An existing pack is
kept unless you add --force.

Only the method, path, status, media type and response body are kept.
Credentials and personal data are removed from the body before it is saved. Query
strings, request headers and request bodies are never recorded.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			name := strings.ToLower(strings.TrimSpace(host))
			if name == "" {
				return &usageError{err: fmt.Errorf("af net record: --host is required, as in af net record --host api.example.com")}
			}
			manifestPath, err := manifest.Find(env.WorkDir)
			if err != nil {
				return err
			}
			root := filepath.Dir(manifestPath)
			if out == "" {
				out = path.Join("fixtures", name+".json")
			}

			o, err := orchestrator(env, branch, false)
			if err != nil {
				return err
			}
			recs, err := o.Recordings(cmd.Context())
			if err != nil {
				return err
			}

			res, err := recordpack.Write(root, name, recs, recordpack.Options{
				Out: out, Force: force, DryRun: dryRun,
			})
			if errors.Is(err, recordpack.ErrNoRecordings) {
				return fmt.Errorf("no responses were recorded for %s. Check three things: the rule for the host "+
					"has record: true and mode allow or sandbox; the application made a request to that host "+
					"while the environment was running; and the environment is up, with af up", name)
			}
			if err != nil {
				return err
			}

			rule := fmt.Sprintf("- host: %s\n  mode: mock\n  fixtures: ./%s", name, res.Pack)
			doc := RecordJSON{
				Host: name, Received: res.Received, Kept: res.Kept, Routes: res.Routes,
				Warnings: res.Warnings, Recordings: res.Recordings, Fixtures: res.Pack,
				Written: res.Written, DryRun: dryRun, Rule: rule,
			}
			if env.Out.Format == FormatJSON {
				return env.Out.JSON(doc)
			}

			env.Out.Section("Recorded " + name)
			env.Out.Println(env.Out.Wrap(fmt.Sprintf(
				"%d %s recorded in this run. The recordings file keeps %d responses for this host.",
				res.Received, plural(res.Received, "response was", "responses were"), res.Kept), 0))
			env.Out.Println("")
			for _, w := range res.Warnings {
				env.Out.Println(env.Out.S(StyleWarn, env.Out.Wrap(w, 2)))
			}
			if len(res.Warnings) > 0 {
				env.Out.Println("")
			}
			switch {
			case dryRun:
				env.Out.Println(env.Out.Wrap(fmt.Sprintf(
					"Dry run. Nothing was written. The pack would be %s, with %d %s.",
					res.Pack, res.Routes, plural(res.Routes, "route", "routes")), 0))
			default:
				env.Out.Println(env.Out.Wrap(fmt.Sprintf(
					"Wrote %s, with %d %s.", res.Pack, res.Routes, plural(res.Routes, "route", "routes")), 0))
			}
			env.Out.Println("")
			env.Out.Println("Use this rule in antifailure.yaml:")
			for _, line := range strings.Split(rule, "\n") {
				env.Out.Println("  " + line)
			}
			env.Out.Println("")
			env.Out.Println(env.Out.Wrap(
				"Remove record: true from the rule that recorded, or switch it to mock as above, so the next "+
					"run answers from the pack and no longer reaches the real service.", 0))
			return nil
		},
	}
	cmd.Flags().StringVar(&host, "host", "", "Host whose recorded responses to use")
	cmd.Flags().StringVar(&out, "out", "", "Where to write the pack, relative to the repository root (default fixtures/<host>.json)")
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose environment to read (default: the current branch)")
	cmd.Flags().BoolVar(&force, "force", false, "Replace an existing pack")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Show what the pack would contain without writing anything")
	return cmd
}
