package dockerutil_test

import (
	"context"
	"testing"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
)

func TestOwnerCheck(t *testing.T) {
	folders := map[string]string{"other": "/work/other", "linked": "/link/mine"}
	mine := &dockerutil.Owner{
		Hash:   "mine",
		Folder: func(hash string) string { return folders[hash] },
		Here:   func(folder string) bool { return folder == "/link/mine" },
	}
	plain := context.Background()
	for _, c := range []struct {
		name  string
		owner *dockerutil.Owner
		ctx   context.Context //nolint:containedctx // a case is one kind of context
		hash  string
		want  aferrors.Code
	}{
		{"this checkout's own", mine, plain, "mine", ""},
		{"this checkout by another path", mine, plain, "linked", ""},
		{"another checkout on this machine", mine, plain, "other", aferrors.AFRUN057},
		{"a checkout nobody knows", mine, plain, "gone", aferrors.AFRUN058},
		{"an older af", mine, plain, "", aferrors.AFRUN058},
		{"taken over from another checkout", mine, dockerutil.TakeOver(plain), "other", aferrors.AFRUN057},
		{"taken over from nobody", mine, dockerutil.TakeOver(plain), "gone", ""},
		{"taken over from an older af", mine, dockerutil.TakeOver(plain), "", ""},
		{"a sweep of the machine", mine, dockerutil.AnyOwner(plain), "other", ""},
		{"no registry", &dockerutil.Owner{Hash: "mine"}, plain, "other", aferrors.AFRUN058},
		{"no name for this checkout", &dockerutil.Owner{}, plain, "", aferrors.AFRUN058},
		{"a caller for the whole machine", nil, plain, "other", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			labels := map[string]string{}
			if c.hash != "" {
				labels[dockerutil.LabelOwner] = c.hash
			}
			err := c.owner.Check(c.ctx, labels, "network af-shop")
			if c.want == "" {
				require.NoError(t, err)
				return
			}
			var coded *aferrors.Error
			require.ErrorAs(t, err, &coded)
			require.Equal(t, c.want, coded.Code())
			require.Contains(t, coded.Message(), "network af-shop")
			require.NotContains(t, coded.Message()+coded.NextStep(), "{")
		})
	}
	require.Equal(t, "mine", mine.Mark(map[string]string{})[dockerutil.LabelOwner])
	require.Empty(t, (*dockerutil.Owner)(nil).Mark(map[string]string{}))
}

func TestRemoveOf_LeavesTheSameEnvironmentOfAnotherCheckout(t *testing.T) {
	labels := map[string]string{
		dockerutil.LabelManaged: "true", dockerutil.LabelEnv: "shop-main", dockerutil.LabelOwner: "theirs",
	}
	for kind, remove := range map[string]func(context.Context, *client.Client, string, string, *dockerutil.Owner) error{
		"containers": dockerutil.RemoveContainerOf,
		"networks":   dockerutil.RemoveNetworkOf,
		"volumes":    dockerutil.RemoveVolumeOf,
	} {
		t.Run(kind, func(t *testing.T) {
			d := fakes.NewDaemon(t, fakes.Held{Kind: kind, Name: "one", Labels: labels})
			cli, err := client.New(client.WithHost(d.URL), client.WithAPIVersion("1.44"))
			require.NoError(t, err)
			defer func() { _ = cli.Close() }()
			require.Error(t, remove(context.Background(), cli, "one", "shop-main", &dockerutil.Owner{Hash: "mine"}))
			require.Empty(t, d.Changes())
			require.NoError(t, remove(context.Background(), cli, "one", "shop-main", &dockerutil.Owner{Hash: "theirs"}))
			require.Empty(t, d.Names())
		})
	}
}
