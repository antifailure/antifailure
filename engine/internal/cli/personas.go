package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func newPersonasCommand(env *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "personas",
		Short: "Make signed-in sessions for your test users",
		Long: strings.TrimSpace(`
Test users are listed under personas in antifailure.yaml. The agents sign in to
your app as them.`),
	}
	cmd.AddCommand(newPersonasSessionCommand(env))
	return cmd
}

func newPersonasSessionCommand(env *Env) *cobra.Command {
	var timeout time.Duration
	var branch string
	cmd := &cobra.Command{
		Use:   "session <name>",
		Short: "Make a signed-in session for one test user",
		Long: strings.TrimSpace(`
Creates a session for a test user whose login is session. The test runner uses
this command to sign a browser in.

Add -o json to print the session. It is a credential, so do not print it in a
shared log. The text output shows no values.`),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			o, err := orchestrator(env, branch, false)
			if err != nil {
				return err
			}
			bundle, err := o.PersonaSession(cmd.Context(), name, timeout)
			if err != nil {
				return err
			}
			return PrintSession(env, name, bundle)
		},
	}
	cmd.Flags().DurationVar(&timeout, "timeout", 90*time.Second, "How long to wait for the session")
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to use (default: the current branch)")
	return cmd
}

// PrintSession prints the session bundle. In JSON format it prints the full
// bundle; in human format it prints one line without any values.
func PrintSession(env *Env, name string, b personas.SessionBundle) error {
	if env.Out.Format == FormatJSON {
		return env.Out.JSON(b)
	}
	env.Out.Printf("A session for %s was made (%s, %d items).\n", name, b.Storage, len(b.Items))
	env.Out.Printf("Use -o json to read it.\n")
	return nil
}

// resolvePersona finds a persona by name in the manifest.
func resolvePersona(ps []schema.Persona, name string) (schema.Persona, error) {
	if name == "" {
		return schema.Persona{}, fmt.Errorf("a test user name is required")
	}
	for _, p := range ps {
		if p.Name == name {
			return p, nil
		}
	}
	return schema.Persona{}, fmt.Errorf("antifailure.yaml has no test user named %s", name)
}

// inboxWaitTarget resolves the target email for inbox wait from --to or --persona.
func inboxWaitTarget(ps []schema.Persona, to, persona string) (string, error) {
	if to != "" && persona != "" {
		return "", fmt.Errorf("use --to or --persona, not both")
	}
	if to != "" {
		return to, nil
	}
	if persona != "" {
		p, err := resolvePersona(ps, persona)
		if err != nil {
			return "", err
		}
		return p.Email, nil
	}
	return "", nil
}

// renderSessionHuman formats the human readable output for a session bundle.
// It never includes any item values.
func renderSessionHuman(name string, b personas.SessionBundle) string {
	return fmt.Sprintf("A session for %s was made (%s, %d items).\nUse -o json to read it.\n", name, b.Storage, len(b.Items))
}
