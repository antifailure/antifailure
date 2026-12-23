package env

import (
	"github.com/antifailure/antifailure/engine/internal/insights"
)

// What the rolling deploy check may say about migrations it did not apply.
//
// THE FAILURE. A Rails, Django, Alembic or Knex migration is code, so there is
// no list of SQL files for it. applyPending read that empty list as "nothing is
// pending" and went on. The previous release then ran on the OLD schema, passed,
// and the check said that it survives a schema it never met.
//
// An empty list means one of two things, and only the tool's kind says which.
// For a tool whose files are SQL it is a project without migrations. For the
// others it is a set nobody here can read.

// notApplied says why this check cannot apply a project's migrations, and is
// empty when it can. ToolNone is left to applierFor, which has its own sentence.
func notApplied(set insights.MigrationSet) string {
	if set.SQLAvailable() || set.Tool == insights.ToolNone {
		return ""
	}
	return "the new " + toolName(set.Tool) + " migrations were not applied to the copy the " +
		"previous release runs on, so nobody has seen it use the new tables and columns"
}

// unseenReason is for a rehearsal that ran the project's own tool on a database
// that would not say what the tool changed.
func unseenReason(tool insights.Tool) string {
	return "the " + toolName(tool) + " migrations ran on a copy, and this database does not let " +
		"Antifailure see what they changed, so nobody knows whether the previous release can " +
		"work with it"
}

// toolName is the tool as its own project writes it.
func toolName(t insights.Tool) string {
	switch t {
	case insights.ToolRails:
		return "Rails"
	case insights.ToolDjango:
		return "Django"
	case insights.ToolAlembic:
		return "Alembic"
	case insights.ToolKnex:
		return "Knex"
	case insights.ToolPrisma:
		return "Prisma"
	case insights.ToolDrizzle:
		return "Drizzle"
	case insights.ToolSupabase:
		return "Supabase"
	case insights.ToolFlyway:
		return "Flyway"
	}
	return string(t)
}

// rollingGap is the line a blocked check puts beside everything else a run
// could not measure. The report reads that list and does not call a pull request
// ready to merge while one of its lines is a check that was meant to run.
//
// It is empty when the migrations themselves did not run or did not apply,
// because the report has a line for that already.
func rollingGap(full insights.Full) string {
	r := full.Rolling
	if r == nil || r.Verdict != insights.RollingBlocked ||
		full.Rehearsal == nil || full.Rehearsal.Failed {
		return ""
	}
	return "nobody could check whether the previous release works on the migrated database: " + r.Reason
}
