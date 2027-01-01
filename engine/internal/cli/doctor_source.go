package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// checkDatabaseSource reports whether the database the manifest copies from can
// be found.
//
// Doctor passed every line on a machine where the variable named by
// database.source_url_env had no value, and af up then built for a minute and
// stopped on exactly that. It is a warning and not a failure, because a masked
// copy made earlier is enough for af up, and only Docker or the provider knows
// whether there is one. It never prints the value.
func checkDatabaseSource(ctx context.Context, env *Env, _ Prober) CheckResult {
	path, err := manifest.Find(env.WorkDir)
	if err != nil {
		return CheckResult{Name: databaseSourceCheck, Status: CheckSkip,
			Detail:      "found no antifailure.yaml, so no database is named",
			Remediation: "No action needed here. The antifailure.yaml check above says what to do."}
	}
	m, err := manifest.Load(path)
	if err != nil {
		return CheckResult{Name: databaseSourceCheck, Status: CheckSkip,
			Detail:      "not checked because antifailure.yaml did not load",
			Remediation: "No action needed here. The antifailure.yaml check above says what to do."}
	}
	return describeDatabaseSource(m, func(name string) (string, bool, error) {
		value, res, found, err := modelChain(env).Lookup(ctx, name)
		return res.Source, found && strings.TrimSpace(value.Reveal()) != "", err
	})
}

const databaseSourceCheck = "Database to copy"

// describeDatabaseSource is the half that needs no machine. lookup returns the
// place a variable was found in, and whether it holds anything.
func describeDatabaseSource(m *schema.Manifest, lookup func(string) (string, bool, error)) CheckResult {
	r := CheckResult{Name: databaseSourceCheck, Remediation: "No action needed."}
	if m.Database == nil || m.Database.SourceURLEnv == "" {
		r.Status = CheckSkip
		r.Detail = "antifailure.yaml does not copy a database"
		return r
	}
	name := m.Database.SourceURLEnv
	from, found, err := lookup(name)
	switch {
	case err != nil:
		r.Status = CheckWarn
		r.Detail = fmt.Sprintf("%s could not be looked up: %s", name, err)
		r.Remediation = "Fix the source named above, then run 'af doctor' again."
	case !found:
		r.Status = CheckWarn
		r.Detail = name + " has no value, so af up only works if a database copy was already made on this machine"
		r.Remediation = fmt.Sprintf("Run 'af secret set %s' and give it a read only connection string for the "+
			"database to copy. To work without one, remove database.source_url_env from antifailure.yaml "+
			"and set database.seed.", name)
	default:
		r.Status = CheckPass
		r.Detail = fmt.Sprintf("%s is set, from %s", name, from)
	}
	return r
}
