package mcp

import (
	"strings"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
)

// previousReleaseDoc is the rolling deploy check with every free text left out.
//
// Its reason can quote a build log, a database message or the output of the
// application, and a workflow is named by whoever wrote antifailure.yaml. So a
// caller gets words from closed sets, and names only when they look like names.
type previousReleaseDoc struct {
	// Result is pass, fail, blocked, unverified or off.
	Result      string `json:"result"`
	VisitorOnly bool   `json:"visitor_only,omitempty"`
	// NotCheckedBecause is one of the insights.Gap words.
	NotCheckedBecause string `json:"not_checked_because,omitempty"`
	// Broken are the workflows that pass without the migrations and fail with them.
	Broken []string `json:"broken_workflows,omitempty"`
	// Changes are what the migrations remove or narrow.
	Changes []schemaChangeDoc `json:"schema_changes,omitempty"`
	// Omitted counts what did not fit in the two lists.
	Omitted int `json:"omitted,omitempty"`
}

type schemaChangeDoc struct {
	// Change is one of the insights.Change words, such as rename_column.
	Change string `json:"change"`
	Table  string `json:"table"`
	Column string `json:"column,omitempty"`
	// Reported says that the previous release printed a database error about it.
	Reported bool `json:"previous_release_reported_it"`
}

// maxPreviousRelease bounds each list. The first few say what to change.
const maxPreviousRelease = 20

func describePreviousRelease(r *insights.Rolling) *previousReleaseDoc {
	if r == nil {
		return nil
	}
	doc := &previousReleaseDoc{Result: identifierOf(string(r.Verdict)), VisitorOnly: r.VisitorOnly}
	if why := r.WhyUnknown(); why != "" {
		doc.NotCheckedBecause = identifierOf(string(why))
	}
	for _, w := range r.Workflows {
		if w.Verdict != insights.RollingFail {
			continue
		}
		if len(doc.Broken) == maxPreviousRelease {
			doc.Omitted++
			continue
		}
		name, _ := safeIdentifier(w.Name)
		doc.Broken = append(doc.Broken, name)
	}
	reported := map[insights.SchemaChange]bool{}
	for _, f := range r.Findings {
		reported[f.Change] = true
	}
	for _, c := range r.Changes {
		if len(doc.Changes) == maxPreviousRelease {
			doc.Omitted++
			continue
		}
		entry := schemaChangeDoc{Change: identifierOf(string(c.Kind)), Reported: reported[c]}
		entry.Table, _ = safeIdentifier(c.Table)
		if c.Column != "" {
			entry.Column, _ = safeIdentifier(c.Column)
		}
		doc.Changes = append(doc.Changes, entry)
	}
	return doc
}

// safeRollingNote keeps the engine's half of a note. The other half names
// workflows or files, or repeats a message.
func safeRollingNote(note string) string {
	for _, opening := range []string{
		gate.RollingNotNeeded, gate.RollingPartly, gate.RollingChecked, insights.RollingVisitors,
		insights.SharedVersion, insights.ShippedUnknown, insights.UndoMayRun, insights.UndoRan, insights.AboveLeftOut,
	} {
		if strings.HasPrefix(note, opening) {
			return strings.TrimSuffix(strings.TrimSuffix(opening, ": "), ".") + ". Read the rest with af insights."
		}
	}
	return note
}

// identifierOf is safeIdentifier for a word from a closed set, which arrives as
// a string like any other.
func identifierOf(s string) string {
	name, _ := safeIdentifier(s)
	return name
}
