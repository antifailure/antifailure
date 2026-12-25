package mcp

import (
	"errors"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// errNoForkGate is a server that was started without Config.RefuseFork.
var errNoForkGate = errors.New("this server cannot tell if the code comes from a fork that may not run here")

// refineForkFault says that the fork gate refused, in place of the usual causes that
// each tool lists for its own failures. It is applied where refineLockFault is.
//
// Any other fault is returned as it is.
func refineForkFault(f *Fault) *Fault {
	if f == nil {
		return nil
	}
	const nothing = "This call was refused before it started anything, so it says nothing about the change. "
	switch {
	case isCoded(f.wrapped, aferrors.AFGH003):
		// In the detail, because a stored run keeps the detail and not the error.
		return &Fault{Code: FaultSafetyUnavailable, Detail: nothing + explainCause(f.wrapped), wrapped: f.wrapped}
	case errors.Is(f.wrapped, errNoForkGate):
		return &Fault{Code: FaultSafetyUnavailable, withoutCause: true, wrapped: f.wrapped,
			Detail: nothing + "This server cannot tell if the code comes from a fork that may not run here."}
	}
	return f
}
