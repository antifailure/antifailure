package local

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

const sharedEnv = "shop-main-abc123"

func heldBy(owner, kind, name, label string) fakes.Held {
	labels := dockerutil.Managed(label, sharedEnv, clock.New().Now())
	if owner != "" {
		labels[dockerutil.LabelOwner] = owner
	}
	return fakes.Held{Kind: kind, Name: name, Labels: labels}
}

func runtimeOf(t *testing.T, d *fakes.Daemon, owner string) *Runtime {
	t.Helper()
	cli, err := client.New(client.WithHost(d.URL), client.WithAPIVersion("1.44"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	return &Runtime{cli: cli, clock: clock.New(), ports: dockerutil.NewPortAllocator(41000, cli.ContainerList),
		owner: &dockerutil.Owner{Hash: owner, Folder: func(hash string) string {
			return map[string]string{"theirs": "/work/theirs"}[hash]
		}}}
}

// Two checkouts with one project name on one branch have one environment id.
func TestDown_LeavesTheSameEnvironmentOfAnotherCheckout(t *testing.T) {
	ctx := context.Background()
	held := func(owner string) []fakes.Held {
		return []fakes.Held{
			heldBy(owner, "containers", "web", dockerutil.KindService),
			heldBy(owner, "containers", "proxy", dockerutil.KindSidecar),
			heldBy(owner, "containers", "s3", dockerutil.KindEmulator),
			heldBy(owner, "networks", "inner", dockerutil.KindNetwork),
		}
	}
	for _, c := range []struct {
		name, owner string
		ctx         context.Context //nolint:containedctx // a case is one kind of context
		left        int
	}{
		{"its own", "mine", ctx, 0},
		{"another checkout's", "theirs", ctx, 4},
		{"an older af's", "", ctx, 4},
		{"an older af's, taken over", "", dockerutil.TakeOver(ctx), 0},
		{"another checkout's, taken over", "theirs", dockerutil.TakeOver(ctx), 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := fakes.NewDaemon(t, held(c.owner)...)
			r := runtimeOf(t, d, "mine")
			if c.left == 0 {
				require.NoError(t, r.CheckOwner(c.ctx, sharedEnv))
			} else {
				require.Error(t, r.CheckOwner(c.ctx, sharedEnv))
			}
			td, err := r.Down(c.ctx, sharedEnv)
			require.NoError(t, err)
			require.Len(t, td.Pending, c.left)
			require.Len(t, d.Names(), c.left)
			require.Equal(t, 4-c.left, td.Removed)
			if c.left > 0 {
				require.Empty(t, d.Changes(), "nothing is detached either")
			}
		})
	}
}

func TestCheckOwner_SeesAnEnvironmentWithOnlyOneResource(t *testing.T) {
	for kind, holds := range map[string]string{
		dockerutil.KindNetwork: "networks", dockerutil.KindService: "containers",
		dockerutil.KindSidecar: "containers", dockerutil.KindEmulator: "containers",
	} {
		t.Run(kind, func(t *testing.T) {
			d := fakes.NewDaemon(t, heldBy("theirs", holds, "it", kind))
			require.ErrorIs(t, runtimeOf(t, d, "mine").CheckOwner(context.Background(), sharedEnv),
				aferrors.Coded(aferrors.AFRUN057))
			require.NoError(t, runtimeOf(t, d, "mine").CheckOwner(context.Background(), "shop-other-abc123"))
		})
	}
}

// Every name that starting an environment may find in use. What holds it may be
// running, which would be used, or stopped, which would be replaced.
func TestUp_NeitherUsesNorReplacesWhatAnotherCheckoutMade(t *testing.T) {
	ctx := context.Background()
	quiet := func(string) {}
	noted := func(string, string) error { return nil }
	web := provider.ServiceSpec{Name: "web", Kind: "web", Port: 3000}
	spec := provider.EnvSpec{EnvID: sharedEnv, Services: []provider.ServiceSpec{web}}
	image := "example.com/s3@sha256:abc"
	inner := heldBy("mine", "networks", "inner", dockerutil.KindNetwork)
	nets := networks{inner: "inner", edge: "edge"}
	for _, c := range []struct {
		name, holds, kind string
		start             func(*Runtime) error
	}{
		{"the inner network", innerNetworkName(sharedEnv), "networks", func(r *Runtime) error {
			_, err := r.EnsureNetworks(ctx, sharedEnv, nil)
			return err
		}},
		{"a service", containerName(sharedEnv, "web", 0), "containers", func(r *Runtime) error {
			_, err := r.startInstance(ctx, spec, web, nets, "10.1.0.2", 0, 1, noted, quiet)
			return err
		}},
		{"a forwarder", ingressName(sharedEnv, "web"), "containers", func(r *Runtime) error {
			_, err := r.startIngress(ctx, spec, web, nets, noted)
			return err
		}},
		{"an emulator", emulatorName(sharedEnv, "s3"), "containers", func(r *Runtime) error {
			return r.startEmulator(ctx, sharedEnv, provider.EmulatorSpec{Name: "s3", Image: image}, nets, noted, quiet)
		}},
		{"an emulator's companion", companionName(sharedEnv, "sql"), "containers", func(r *Runtime) error {
			return r.startCompanions(ctx, sharedEnv, provider.EmulatorSpec{Name: "s3", Image: image,
				Companions: []provider.EmulatorCompanion{{Name: "sql", Image: image}}}, nets, noted, quiet)
		}},
		{"the sidecar", proxyName(sharedEnv), "containers", func(r *Runtime) error {
			_, err := r.startProxy(ctx, spec, []string{"web"}, nil, nets, noted, quiet)
			return err
		}},
		{"a command's container", containerName(sharedEnv, "migrate", 1), "containers", func(r *Runtime) error {
			return r.runOnceAs(ctx, spec, web, nets, "10.1.0.2", "true", "migrate", "the migration", nil, noted)
		}},
		{"the seed forwarder", seedForwarderName(sharedEnv), "containers", func(r *Runtime) error {
			_, _, err := r.seedTransport(ctx, sharedEnv, nets, noted)
			return err
		}},
	} {
		for state, stopped := range map[string]bool{"running": false, "stopped": true} {
			t.Run(c.name+", "+state, func(t *testing.T) {
				held := heldBy("theirs", c.kind, c.holds, dockerutil.KindService)
				held.Stopped = stopped
				d := fakes.NewDaemon(t, held, inner)
				require.ErrorIs(t, c.start(runtimeOf(t, d, "mine")), aferrors.Coded(aferrors.AFRUN057))
				require.Empty(t, d.Changes())
			})
		}
	}
}

func TestWhatAnEnvironmentHoldsNamesItsCheckout(t *testing.T) {
	r := &Runtime{clock: clock.New(), owner: &dockerutil.Owner{Hash: "mine"}}
	require.Equal(t, "mine", r.managed(dockerutil.KindService, sharedEnv)[dockerutil.LabelOwner])
	r.ttl = 3600e9
	require.Equal(t, "mine", r.managed(dockerutil.KindNetwork, sharedEnv)[dockerutil.LabelOwner])
	require.NotContains(t, r.managed(dockerutil.KindSidecar, ""), dockerutil.LabelOwner,
		"an image that every environment shares has no owner")
}

// Two starts at once. The one that comes second uses the network of the first,
// and only when it is its own.
func TestANetworkThatAppearsDuringTheStartIsChecked(t *testing.T) {
	for owner, want := range map[string]error{"mine": nil, "theirs": aferrors.Coded(aferrors.AFRUN057)} {
		name := innerNetworkName(sharedEnv)
		d := fakes.NewDaemon(t)
		d.LosesTheRaceTo(heldBy(owner, "networks", name, dockerutil.KindNetwork))
		r := runtimeOf(t, d, "mine")
		_, err := r.ensureOneNetwork(context.Background(), sharedEnv, name, true, func(string, string) error { return nil })
		if want == nil {
			require.NoError(t, err)
			continue
		}
		require.ErrorIs(t, err, want)
	}
}

func TestForwardersLabelTheirHostPortsBeforeStart(t *testing.T) {
	nets := networks{inner: "inner", edge: "edge"}
	web := provider.ServiceSpec{Name: "web", Kind: "web", Port: 3000}
	for _, name := range []string{"ingress", "reserved", "seed"} {
		t.Run(name, func(t *testing.T) {
			other := heldBy("theirs", "containers", "test-other", dockerutil.KindBranch)
			other.Stopped = true
			other.Labels[dockerutil.LabelHostPort] = "41000"
			d := fakes.NewDaemon(t, other, heldBy("mine", "networks", "inner", dockerutil.KindNetwork))
			r := runtimeOf(t, d, "mine")
			var err error
			if name == "seed" {
				_, _, err = r.startSeedForwarder(t.Context(), sharedEnv, nets, "test-seed")
			} else {
				spec := provider.EnvSpec{EnvID: sharedEnv}
				if name == "reserved" {
					spec.PublicPorts = map[string]int{"web": 41000}
				}
				_, err = r.startIngress(t.Context(), spec, web, nets, func(string, string) error { return nil })
			}
			require.ErrorContains(t, err, "this daemon creates nothing")
			require.Len(t, d.Asked(), 1)
			require.Len(t, d.HostPorts(), 1)
			port := d.HostPorts()[0]
			require.NotEmpty(t, port)
			require.NotEqual(t, "41000", port)
			require.True(t, dockerutil.IsOurs(d.Asked()[0]))
			require.Equal(t, port, d.Asked()[0][dockerutil.LabelHostPort])
		})
	}
}
