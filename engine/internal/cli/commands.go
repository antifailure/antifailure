package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/datastore/mysql"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The command tree is declared in full from the first release, including
// commands whose engines have not landed. A command that exists and says "not
// yet available in this version" is honest; a command that is missing makes a
// user think they have the wrong version, and a command that silently does
// nothing is the failure this product exists to prevent.

func newExplainCommand(env *Env) *cobra.Command {
	return &cobra.Command{
		Use:   "explain",
		Short: "Show the effective configuration, with every default filled in",
		Long: strings.TrimSpace(`
The most common configuration bug is a default nobody knew about. This prints
the resolved value of every setting, so "why is it blocking that host" has a
one line answer.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := manifest.Find(env.WorkDir)
			if err != nil {
				return err
			}
			m, err := manifest.Load(path)
			if err != nil {
				return err
			}
			if env.Out.Format == FormatJSON {
				return env.Out.JSON(m)
			}
			env.Out.Raw(manifest.Explain(m, env.Out.Width))
			explainSecrets(cmd.Context(), env, m, filepath.Dir(path))
			explainDatastoreTLS(cmd.Context(), env, m, filepath.Dir(path))
			return nil
		},
	}
}

// VersionInfo is the JSON form of af version.
type VersionInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildDate string `json:"build_date"`
	Edition   string `json:"edition"`
	Go        string `json:"go"`
	Platform  string `json:"platform"`
}

// versionInfo is what the running binary says it is.
//
// Asked of the running binary rather than read out of a package variable. The
// variable was never stamped by any build, so the enterprise binary printed
// "community edition" here while its own af license status printed
// "enterprise", and the same command that tells an auditor what they are
// running was the one that lied.
//
// cobra offers a built in --version that prints a template from a package
// variable, and taking it would put that same defect in a second place, on the
// spelling a person reaches for first. So --version is an ordinary flag on the
// root command and both spellings land here.
func versionInfo(ctx context.Context) VersionInfo {
	declared, _ := declaredEdition(ctx)
	return VersionInfo{
		Version: Version, Commit: Commit, BuildDate: BuildDate,
		Edition:  declared.Name,
		Go:       runtime.Version(),
		Platform: runtime.GOOS + "/" + runtime.GOARCH,
	}
}

// writeVersion renders that answer.
//
// One implementation, two spellings. af version is what the documentation
// says and af --version is what somebody types the minute the installer
// finishes, and a second renderer would be a second place for the edition, the
// commit or the JSON shape to drift.
func writeVersion(ctx context.Context, env *Env, short bool) error {
	info := versionInfo(ctx)
	if env.Out.Format == FormatJSON {
		return env.Out.JSON(info)
	}
	if short {
		env.Out.Raw(info.Version + "\n")
		return nil
	}
	env.Out.Raw(fmt.Sprintf("antifailure %s (%s edition)\n", info.Version, info.Edition))
	env.Out.Raw(fmt.Sprintf("  commit    %s\n", info.Commit))
	env.Out.Raw(fmt.Sprintf("  built     %s\n", info.BuildDate))
	env.Out.Raw(fmt.Sprintf("  go        %s\n", info.Go))
	env.Out.Raw(fmt.Sprintf("  platform  %s\n", info.Platform))
	return nil
}

func newVersionCommand(env *Env) *cobra.Command {
	var short bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print the version, commit, and edition",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return writeVersion(cmd.Context(), env, short)
		},
	}
	cmd.Flags().BoolVar(&short, "short", false, "Print only the version number")
	return cmd
}

// ensure the errors import stays used as commands land.
var _ = aferrors.ExitSuccess

// explainSecrets says where each declared variable would come from.
//
// The section exists because of one question: somebody sees AF-SEC-001 and
// needs to know where to put the value. Listing the variables a service wants,
// which this already did through the manifest, does not answer that. Saying
// which source would answer for each one, and which would not, does.
//
// Names, sources, and a fingerprint. Never a value. This is printed on a
// terminal somebody may be sharing and goes into support bundles, and a
// fingerprint is enough to answer the other common question, which is whether
// two machines have the same value without either person reading theirs out.
// explainDatastoreTLS says how each MySQL datastore's source will be
// connected to.
//
// The source carries production's credential and its unmasked rows, and
// whether that crosses a network encrypted and verified is decided by a
// parameter inside a secret nobody prints. So the mode is printed here, from
// the same chain af up resolves the variable through, with what a weaker mode
// exposes. The address itself is never printed.
func explainDatastoreTLS(ctx context.Context, e *Env, m *schema.Manifest, root string) {
	var stores []schema.Datastore
	for _, ds := range m.Datastores {
		if ds.Engine == "mysql" && ds.SourceURLEnv != "" {
			stores = append(stores, ds)
		}
	}
	if len(stores) == 0 {
		return
	}
	chain := secrets.LocalChain(root, e.Getenv, extension.Default, e.Keyring())
	e.Out.Section("Datastore sources")
	block := e.Out.Block()
	for _, ds := range stores {
		label := ds.Name + " (" + ds.SourceURLEnv + ")"
		value, _, found, err := chain.Lookup(ctx, ds.SourceURLEnv)
		switch {
		case err != nil:
			block.Add(label, "could not be read: "+err.Error())
		case !found || value.IsZero():
			block.Add(label, "not set here, so the mode cannot be shown; a refresh refuses an unset source")
		default:
			if _, _, sentence, ok := mysql.TLSMode(value); ok {
				block.Add(label, sentence)
			} else {
				block.Add(label, "not a mysql:// address, so a refresh refuses it")
			}
		}
	}
	block.Flush()
}

func explainSecrets(ctx context.Context, e *Env, m *schema.Manifest, root string) {
	declared := secrets.DeclaredFor(m)
	sandbox := secrets.SandboxNames(m)
	if len(declared) == 0 && len(sandbox) == 0 {
		return
	}

	// The same chain af up resolves against, including anything an enterprise
	// build registered. Explain has to build the identical chain or it answers
	// a question about a different lookup than the one that will actually
	// happen, which is worse than not answering. Built by one constructor for
	// exactly that reason.
	chain := secrets.LocalChain(root, e.Getenv, extension.Default, e.Keyring())
	// The values af up makes for the environment, in front, exactly as the
	// orchestrator places them. Explain has no environment yet, so they are
	// made for a placeholder identifier; what it reports is the source and
	// never the value, and the source is the same one af up will name. One
	// constructor for both, because a list assembled twice is a list that
	// drifts and the drift is invisible until somebody is debugging a variable
	// explain said would resolve.
	if m.Egress != nil {
		chain = chain.Prepended(env.EnvironmentSources(m.Egress.Rules, "explain", e.Getenv)...)
	}
	chain = chain.Prepended(env.CronSources(m, root, "explain")...)

	resolved, err := secrets.Resolve(ctx, chain, secrets.Request{
		Services: declared, Sandbox: sandbox, EnvID: "explain",
	})
	if err != nil {
		// A live credential in a sandbox slot stops af up, and explain is
		// exactly where somebody would look to find out why, so it is reported
		// here rather than swallowed.
		e.Out.Section("Secrets")
		e.Out.Note(StyleWarn, err.Error())
		return
	}

	e.Out.Section("Secrets")

	isSandbox := map[string]bool{}
	for _, name := range sandbox {
		isSandbox[name] = true
	}

	// A key value block rather than a fixed twenty eight column pad, so the
	// column is as wide as the longest variable name here and no wider, and so
	// a source that does not fit wraps under itself rather than off the right
	// of the terminal.
	block := e.Out.Block()
	for _, r := range resolved.Resolutions {
		source := r.Source
		if isSandbox[strings.Fields(r.Name)[0]] {
			// Worth saying every time. The value going to the sidecar and a
			// marker going to the service is the single most surprising thing
			// about how this works, and somebody who does not know it will
			// spend an hour wondering why their application sees a placeholder.
			source += "  (to the proxy; the service gets a marker)"
		}
		// The service is named when the value is one service's own, because
		// two rows with the same variable and different sources otherwise
		// read as a contradiction rather than as the answer.
		label := r.Name
		if r.Service != "" {
			label += " for " + r.Service
		}
		block.Add(label, source)
	}
	for _, mi := range resolved.Optional {
		block.Add(mi.Name, "not set, and not required")
	}
	for _, mi := range resolved.Missing {
		block.Add(mi.Name, "not found")
	}
	block.Flush()

	if len(resolved.Missing) > 0 {
		e.Out.Note(StyleDim, "Looked in: "+strings.Join(chain.Considered(ctx), ", "))
	}
}
