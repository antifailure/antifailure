package dockerutil

import (
	"context"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// LabelOwner is the hash of the checkout that made a resource.
//
// An environment id is made from the project name and the branch, so two
// checkouts can have the same one: a second clone, or a stranger's repository
// that uses the same project name. The id says which environment a resource is
// part of. Only this label says whose environment that is.
const LabelOwner = "dev.antifailure.owner"

// Owner is the checkout that af works for.
//
// A nil Owner checks nothing and marks nothing. That is for a caller that works
// on the whole machine, such as af env prune, and never for one that works on
// one environment.
type Owner struct {
	// Hash is what LabelOwner holds on this checkout's resources.
	Hash string
	// Folder returns the checkout that a hash stands for, and "" when this
	// machine does not know it or it is not there any more.
	Folder func(hash string) string
	// Here reports whether a folder is this checkout, by another path.
	Here func(folder string) bool
}

type reach int

const (
	reachUnclaimed reach = iota + 1
	reachAll
)

type reachKey struct{}

// TakeOver lets a removal take what no checkout on this machine can be found
// for. It does not reach a resource whose checkout is still there.
func TakeOver(ctx context.Context) context.Context {
	return context.WithValue(ctx, reachKey{}, reachUnclaimed)
}

// AnyOwner lets a removal take every checkout's resources. It is for the sweeps
// that work on the whole machine and choose by age.
func AnyOwner(ctx context.Context) context.Context {
	return context.WithValue(ctx, reachKey{}, reachAll)
}

// Mark writes the owner on the labels of a resource that is about to be made.
func (o *Owner) Mark(labels map[string]string) map[string]string {
	if o != nil && o.Hash != "" {
		labels[LabelOwner] = o.Hash
	}
	return labels
}

// Check refuses a resource that this checkout did not make. what names it.
//
// AF-RUN-057 is a resource whose checkout is on this machine, and AF-RUN-058 is
// one whose checkout cannot be found. Only the second can be taken over.
func (o *Owner) Check(ctx context.Context, labels map[string]string, what string) error {
	how, _ := ctx.Value(reachKey{}).(reach)
	if o == nil || how == reachAll {
		return nil
	}
	hash, why := labels[LabelOwner], "it was made by an older af, which did not record that"
	if hash != "" {
		if hash == o.Hash {
			return nil
		}
		why = "that checkout was moved or deleted, or it is on another machine"
		if o.Folder != nil {
			if folder := o.Folder(hash); folder != "" {
				if o.Here != nil && o.Here(folder) {
					return nil
				}
				return aferrors.Coded(aferrors.AFRUN057, "what", what, "folder", folder)
			}
		}
	}
	if how == reachUnclaimed {
		return nil
	}
	return aferrors.Coded(aferrors.AFRUN058, "what", what, "why", why)
}
