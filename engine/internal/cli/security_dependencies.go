package cli

import (
	"context"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/internal/supply"
)

// repoFile is how the supply chain check opens a dependency file whole. When
// nothing can be opened the reason is a note, and the check then says for each
// file that it could not read it.
func repoFile(ctx context.Context, o changeReader, e *Env, branch string, run *report.Run) security.RepoFile {
	read, err := o.RepoReader(ctx, env.ChangeOptions{Head: branch, Getenv: e.Getenv})
	if err != nil {
		run.Notes = append(run.Notes, "the supply chain check could not open the files of this change: "+err.Error())
		return nil
	}
	return read
}

// noteUnreadDependencies names the changed dependency files that the supply
// chain check has no rules for, so that its silence is not read as an answer.
func noteUnreadDependencies(files []change.File, run *report.Run) {
	var changed []string
	for _, f := range files {
		if f.Status != change.StatusDeleted {
			changed = append(changed, f.Path)
		}
	}
	if note := supply.NotRead(changed); note != "" {
		run.Notes = append(run.Notes, note)
	}
}
