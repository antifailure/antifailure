package k8s

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// Two checkouts with one project name on one branch have one namespace name.
func TestTheNamespaceOfAnotherCheckoutIsNeitherUsedNorRemoved(t *testing.T) {
	const envID = "shop-main-abc123"
	plain := context.Background()
	folder := func(hash string) string { return map[string]string{"theirs": "/work/theirs"}[hash] }
	for _, c := range []struct {
		name, owner string
		ctx         context.Context //nolint:containedctx // a case is one kind of context
		want        aferrors.Code
	}{
		{"its own", "mine", plain, ""},
		{"another checkout's", "theirs", plain, aferrors.AFRUN057},
		{"another checkout's, taken over", "theirs", dockerutil.TakeOver(plain), aferrors.AFRUN057},
		{"another machine's", "elsewhere", plain, aferrors.AFRUN058},
		{"an older af's", "", plain, aferrors.AFRUN058},
		{"an older af's, taken over", "", dockerutil.TakeOver(plain), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			made := &Runtime{prefix: "af-env-", clock: clock.New()}
			if c.owner != "" {
				made.owner = &dockerutil.Owner{Hash: c.owner}
			}
			ns := made.namespaceObject(envID)
			ns.UID = "the-one-that-was-read"
			cli := k8sfake.NewSimpleClientset(ns)
			r := &Runtime{
				cli: cli, rest: &rest.Config{Host: "https://cluster.test"}, prefix: "af-env-",
				clock: clock.New(), readyWait: time.Second,
				owner: &dockerutil.Owner{Hash: "mine", Folder: folder},
			}
			if c.want != "" {
				require.ErrorIs(t, r.CheckOwner(c.ctx, envID), aferrors.Coded(c.want))
				require.ErrorIs(t, r.ensureNamespace(c.ctx, envID), aferrors.Coded(c.want))
			} else {
				require.NoError(t, r.CheckOwner(c.ctx, envID))
				require.NoError(t, r.ensureNamespace(c.ctx, envID))
			}
			td, err := r.Down(c.ctx, envID)
			require.NoError(t, err)
			var deleted []k8stesting.DeleteActionImpl
			for _, a := range cli.Actions() {
				if d, ok := a.(k8stesting.DeleteActionImpl); ok {
					deleted = append(deleted, d)
				}
			}
			if c.want != "" {
				require.Empty(t, deleted)
				require.Len(t, td.Pending, 1)
				require.Contains(t, td.Pending[0].Reason, string(c.want))
				return
			}
			require.Empty(t, td.Pending)
			require.Len(t, deleted, 1)
			require.Equal(t, ns.UID, *deleted[0].DeleteOptions.Preconditions.UID,
				"a namespace that took the name since is not removed")
		})
	}
	r := &Runtime{prefix: "af-env-", owner: &dockerutil.Owner{Hash: "mine"},
		cli: k8sfake.NewSimpleClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "other"}})}
	require.NoError(t, r.CheckOwner(plain, envID), "an environment that is not there is refused to nobody")
}
