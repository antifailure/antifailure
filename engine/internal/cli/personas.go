package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// PersonaSessionBundle is the session bundle returned by PersonaSession.
// It mirrors personas.SessionBundle but lives here to avoid a circular import
// in tests.
type PersonaSessionBundle struct {
	Storage string               `json:"storage"`
	Items   []PersonaSessionItem `json:"items"`
}

type PersonaSessionItem struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

func newPersonasCommand(env *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "personas",
		Short: "Persona session operations",
		Long: strings.TrimSpace(`
Commands for working with persona sessions.`),
	}
	cmd.AddCommand(newPersonasSessionCommand(env))
	return cmd
}

func newPersonasSessionCommand(env *Env) *cobra.Command {
	var timeout time.Duration
	var branch string
	cmd := &cobra.Command{
		Use:   "session <name>",
		Short: "Make a signed in session for a persona",
		Long: strings.TrimSpace(`
Creates a signed in session for a persona whose login is session.

The session is printed in the form the application's auth library keeps it so a
browser can install it. The output is a credential and is printed only to
stdout, never logged. The runner calls this command.`),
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

			// Always output JSON regardless of -o format because the only
			// consumer is the runner.
			// Convert to local type to avoid importing personas in cli package.
			items := make([]PersonaSessionItem, len(bundle.Items))
			for i, item := range bundle.Items {
				items[i] = PersonaSessionItem{
					Kind:  item.Kind,
					Name:  item.Name,
					Value: item.Value,
				}
			}
			outBundle := PersonaSessionBundle{
				Storage: bundle.Storage,
				Items:   items,
			}

			if env.Out.Format == FormatJSON {
				return env.Out.JSON(outBundle)
			}

			// Human format: one line without any values.
			env.Out.Printf("A session for %s was made (%s, %d items).\n", name, bundle.Storage, len(bundle.Items))
			env.Out.Printf("Use -o json to read it.\n")
			return nil
		},
	}
	cmd.Flags().DurationVar(&timeout, "timeout", 90*time.Second, "How long to wait for the session")
	cmd.Flags().StringVar(&branch, "branch", "", "Branch to read, defaulting to the checked out one")
	return cmd
}

// ResolvePersona finds a persona by name in the manifest.
func ResolvePersona(ps []schema.Persona, name string) (schema.Persona, error) {
	if name == "" {
		return schema.Persona{}, fmt.Errorf("persona name is required")
	}
	for _, p := range ps {
		if p.Name == name {
			return p, nil
		}
	}
	return schema.Persona{}, fmt.Errorf("no persona named %s is declared", name)
}

// InboxWaitTarget resolves the target email for inbox wait from --to or --persona.
func InboxWaitTarget(ps []schema.Persona, to, persona string) (string, error) {
	if to != "" && persona != "" {
		return "", fmt.Errorf("use --to or --persona, not both")
	}
	if to != "" {
		return to, nil
	}
	if persona != "" {
		p, err := ResolvePersona(ps, persona)
		if err != nil {
			return "", err
		}
		return p.Email, nil
	}
	return "", nil
}

// RenderSessionHuman formats the human readable output for a session bundle.
// It never includes any item values.
func RenderSessionHuman(name string, b PersonaSessionBundle) string {
	return fmt.Sprintf("A session for %s was made (%s, %d items).\nUse -o json to read it.\n", name, b.Storage, len(b.Items))
}
