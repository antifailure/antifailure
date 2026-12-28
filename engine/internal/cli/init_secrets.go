package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/extension"
)

// makeSecrets writes a random value for each secret that only this application
// checks, where the environment looks for it. The draft names them as required,
// so without this the command after af init refused to start. A value that is
// already set anywhere closer wins, and one that was made before is kept.
func makeSecrets(env *Env, root string, decisions []detect.EnvDecision) ([]string, error) {
	have, err := secrets.GeneratedNames(root)
	if err != nil {
		return nil, err
	}
	chain := secrets.LocalChain(root, env.Getenv, extension.Default, env.Keyring())
	var made []string
	for _, d := range decisions {
		if !needsValue(d, have) || env.Getenv(d.Name) != "" {
			continue
		}
		_, _, found, lookupErr := chain.Lookup(context.Background(), d.Name)
		if lookupErr != nil {
			return made, lookupErr
		}
		if found {
			continue
		}
		value, err := secrets.RandomSecret()
		if err != nil {
			return made, err
		}
		if env.Redactor != nil {
			env.Redactor.Register(value)
		}
		if err := warnOfLeftLock(env, secrets.WriteGenerated(root, d.Name, value)); err != nil {
			return made, fmt.Errorf("making a value for %s: %w", d.Name, err)
		}
		made = append(made, d.Name)
	}
	return made, nil
}

// warnOfLeftLock tells a person that a lock stayed behind, and keeps every other error.
// The value was written, so the command did its work.
func warnOfLeftLock(env *Env, err error) error {
	var left *secrets.LockLeftError
	if !errors.As(err, &left) {
		return err
	}
	_, _ = fmt.Fprintf(env.Out.Err, "  %s %s\n", env.Out.S(StyleWarn, SymbolWarn), left)
	return nil
}

func needsValue(d detect.EnvDecision, have []string) bool {
	return d.Class == detect.EnvClassGenerated && !slices.Contains(have, d.Name)
}
