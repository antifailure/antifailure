package mcp

import (
	"errors"

	"github.com/antifailure/antifailure/engine/internal/projectgit"
)

// branchUnknown says why the branch is not known and what to do. No tool takes a
// branch from its caller, so it names no such way out. The folder and what git
// said are in the server's log and not in the answer.
func branchUnknown(e *projectgit.BranchError) string {
	return "Af cannot tell which branch this is: " + e.Why + ". " + e.Do + "."
}

// refineBranchFault is applied where refineForkFault is, for the same reason.
func refineBranchFault(f *Fault) *Fault {
	unknown := (*projectgit.BranchError)(nil)
	if f == nil || !errors.As(f.wrapped, &unknown) {
		return f
	}
	return &Fault{Code: FaultSafetyUnavailable, wrapped: f.wrapped, withoutCause: true,
		Detail: "This call was refused before it started or removed anything, so it says nothing about the change. " + branchUnknown(unknown)}
}
