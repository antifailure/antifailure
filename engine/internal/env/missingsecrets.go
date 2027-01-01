package env

// Which secrets a manifest needs that the chain cannot supply, by name only.
//
// `af setup` asks this before it starts anything, so that it can say "these
// three values are not set and these two can be made up" and make the ones it
// can. Nothing here calls a provider or starts a service. A missing value is
// reported by name and kind, and no value that was found ever leaves this
// function.

import (
	"context"
	"sort"
	"strings"

	pgurldb "github.com/antifailure/antifailure/engine/internal/db/pgurl"
	xatadb "github.com/antifailure/antifailure/engine/internal/db/xata"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The kinds of missing secret, in the order they are reported.
const (
	missingDatabase = "database"
	missingSource   = "source"
	missingSandbox  = "sandbox"
	missingService  = "service"
)

// missingKindOrder puts the database key first, because a database that cannot
// be reached stops the rest of the setup, and the service values last, because
// most of them can be generated.
var missingKindOrder = map[string]int{
	missingDatabase: 0, missingSource: 1, missingSandbox: 2, missingService: 3,
}

// MissingSecret is one name the chain cannot supply.
type MissingSecret struct {
	Name    string
	Kind    string
	Service string
	// Optional means nothing fails without it. A source URL is optional
	// because a golden may already exist, and a missing one is then not a
	// reason to stop.
	Optional bool
}

// providerKeyNames is which hosted database providers read an API key from the
// chain, and the name each reads when the manifest does not set api_key_env.
//
// Copied from the provider switch in newDatabaseProvider in env.go. Docker
// reads nothing from the chain, so it is absent. The two lists must move
// together: a provider added to the switch and not here is a key setup never
// asks for.
var providerKeyNames = map[schema.DBProvider]string{
	schema.DBNeon:     "NEON_API_KEY",
	schema.DBXata:     xatadb.DefaultAPIKeyVariable,
	schema.DBSupabase: "SUPABASE_ACCESS_TOKEN",
	schema.DBDBLab:    "DBLAB_VERIFICATION_TOKEN",
	schema.DBPgURL:    pgurldb.DefaultVariable,
}

// MissingSecrets lists every name the manifest needs that no source supplies.
//
// A name found in the chain is not missing, and a value that is only white
// space counts as missing, because the database and source paths refuse one
// too. Names are de-duplicated by name and kind and sorted by kind, then name.
// A source that cannot be read is returned as an error rather than as missing,
// since "the keyring is locked" is not the same answer as "not set".
func (o *Orchestrator) MissingSecrets(ctx context.Context) ([]MissingSecret, error) {
	m := o.opts.Manifest
	if m == nil {
		return nil, nil
	}
	candidates := requiredSecretCandidates(m)

	seen := map[string]bool{}
	var out []MissingSecret
	for _, c := range candidates {
		key := c.Kind + "\x00" + c.Name
		if seen[key] {
			continue
		}
		seen[key] = true
		present, err := o.secretPresent(ctx, c.Name)
		if err != nil {
			return nil, err
		}
		if !present {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return missingKindOrder[out[i].Kind] < missingKindOrder[out[j].Kind]
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// requiredSecretCandidates is every name the manifest could ask for, before
// the chain is consulted.
func requiredSecretCandidates(m *schema.Manifest) []MissingSecret {
	var out []MissingSecret
	out = append(out, databaseSecretCandidates(m.Database)...)
	for _, svc := range m.Services {
		for _, v := range svc.Env {
			// A literal is in the repository and is not looked up. An
			// optional variable is not a reason to stop.
			if v.Name == "" || v.StoredName(svc.Name) == "" || !v.IsRequired() {
				continue
			}
			// StoredName is where the chain is asked, which is the rename when
			// there is one and the scoped name when the value is per service.
			out = append(out, MissingSecret{
				Name: v.StoredName(svc.Name), Kind: missingService, Service: svc.Name,
			})
		}
	}
	for _, name := range secrets.SandboxNames(m) {
		out = append(out, MissingSecret{Name: name, Kind: missingSandbox})
	}
	return out
}

// ProviderKeyName is the variable a hosted database provider reads its key
// from: the manifest's api_key_env when it sets one, otherwise the provider's
// own default. It is empty for a provider that reads no key. af start used to
// build the name from the provider (SUPABASE_API_KEY) and so asked for a
// variable the provider never reads.
func ProviderKeyName(db *schema.Database) string {
	if db == nil {
		return ""
	}
	if db.APIKeyEnv != "" {
		return db.APIKeyEnv
	}
	return providerKeyNames[db.Provider]
}

func databaseSecretCandidates(db *schema.Database) []MissingSecret {
	if db == nil {
		return nil
	}
	var out []MissingSecret
	if def, ok := providerKeyNames[db.Provider]; ok {
		name := db.APIKeyEnv
		if name == "" {
			name = def
		}
		out = append(out, MissingSecret{Name: name, Kind: missingDatabase})
	}
	if db.SourceURLEnv != "" {
		out = append(out, MissingSecret{Name: db.SourceURLEnv, Kind: missingSource, Optional: true})
	}
	return out
}

// secretPresent reports whether the chain holds a value for the name that is
// not blank. The value itself is read here and never returned.
func (o *Orchestrator) secretPresent(ctx context.Context, name string) (bool, error) {
	value, _, found, err := o.secretChain().Lookup(ctx, name)
	if err != nil {
		return false, err
	}
	return found && strings.TrimSpace(value.Reveal()) != "", nil
}
