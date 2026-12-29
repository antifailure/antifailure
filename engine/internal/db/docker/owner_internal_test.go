package docker

import (
	"context"
	"testing"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestTheDatabaseOfAnotherCheckoutIsNeitherUsedNorRemoved(t *testing.T) {
	const env = "shop-main-abc123"
	ctx := context.Background()
	held := func(kind, name, label, owner string) fakes.Held {
		return fakes.Held{Kind: kind, Name: name, Labels: map[string]string{
			LabelManaged: "true", LabelKind: label, LabelEnv: env, dockerutil.LabelOwner: owner,
		}}
	}
	all := func(owner string) []fakes.Held {
		return []fakes.Held{
			held("containers", branchName(env), dockerutil.KindBranch, owner),
			held("containers", storageAnchorName(env), dockerutil.KindStorage, owner),
			held("volumes", storageVolumeName(env), dockerutil.KindVolume, owner),
		}
	}
	open := func(t *testing.T, held ...fakes.Held) (*Provider, *fakes.Daemon) {
		d := fakes.NewDaemon(t, held...)
		cli, err := client.New(client.WithHost(d.URL), client.WithAPIVersion("1.44"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = cli.Close() })
		return &Provider{cli: cli, clock: clock.New(), owner: &dockerutil.Owner{Hash: "mine"}}, d
	}
	theirs := all("theirs")
	stopped := theirs[0]
	stopped.Stopped = true

	for name, h := range map[string]fakes.Held{"running": theirs[0], "stopped": stopped} {
		t.Run("a branch, "+name, func(t *testing.T) {
			p, d := open(t, h)
			_, err := p.Branch(ctx, "gv_1", env)
			require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN058))
			require.Empty(t, d.Changes())
		})
	}
	// One at a time, because the first refusal ends the removal.
	for _, h := range theirs {
		t.Run("removal of "+h.Name, func(t *testing.T) {
			p, d := open(t, h)
			require.Error(t, p.Destroy(ctx, provider.Branch{EnvID: env}))
			require.Empty(t, d.Changes())
		})
	}
	for _, h := range theirs[:2] {
		p, _ := open(t, h)
		require.Error(t, p.CheckOwner(ctx, env), h.Name)
		require.NoError(t, p.CheckOwner(ctx, "shop-other-abc123"))
	}
	p, d := open(t, all("mine")...)
	require.NoError(t, p.CheckOwner(ctx, env))
	require.NoError(t, p.Destroy(ctx, provider.Branch{EnvID: env}))
	require.Empty(t, d.Names())
}

func TestADatabaseIsMarkedByItsCheckout(t *testing.T) {
	ctx := context.Background()
	d := fakes.NewDaemon(t)
	cli, err := client.New(client.WithHost(d.URL), client.WithAPIVersion("1.44"))
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	p := &Provider{cli: cli, clock: clock.New(), ports: dockerutil.NewPortAllocator(42000, cli.ContainerList), owner: &dockerutil.Owner{Hash: "mine"}}
	_, err = p.Branch(ctx, "gv_1", "shop-main-abc123")
	require.Error(t, err)
	_, err = p.ensureStorage(ctx, "shop-main-abc123", "image")
	require.Error(t, err)
	require.Error(t, p.startStorageAnchor(ctx, "shop-main-abc123", "image", "volume"))
	require.Len(t, d.Asked(), 3)
	for _, labels := range d.Asked() {
		require.Equal(t, "mine", labels[dockerutil.LabelOwner], labels[LabelKind])
	}
}

func TestDatabaseLabelsItsHostPortBeforeStart(t *testing.T) {
	d := fakes.NewDaemon(t, fakes.Held{Kind: "containers", Name: "test-other", Stopped: true,
		Labels: map[string]string{LabelManaged: "true", dockerutil.LabelHostPort: "42000"}})
	t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
	t.Setenv("DOCKER_API_VERSION", "1.44")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	p, err := New(Options{PortFrom: 42000})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	_, err = p.Branch(t.Context(), "gv_1", "test-port")
	require.ErrorContains(t, err, "this daemon creates nothing")
	require.Len(t, d.Asked(), 1)
	require.Len(t, d.HostPorts(), 1)
	port := d.HostPorts()[0]
	require.NotEmpty(t, port)
	require.NotEqual(t, "42000", port)
	require.True(t, dockerutil.IsOurs(d.Asked()[0]))
	require.Equal(t, port, d.Asked()[0][dockerutil.LabelHostPort])
}
