package local

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// An in-sidecar emulator has no container, so the runtime must not start one,
// must not wait on one, must not list one on the environment's network, and
// must hand the sidecar a route it cannot dial. Each of those is a place a
// regression would reach a host nothing answers at, so each has a test here,
// and none of them needs Docker.

func inSidecarSpec() provider.EmulatorSpec {
	return provider.EmulatorSpec{Name: "supabase-storage", InSidecar: true}
}

func TestEmulatorRoutes_AnInSidecarEmulatorGetsTheSentinelAndAContainerGetsItsAlias(t *testing.T) {
	t.Parallel()
	routes := emulatorRoutes([]provider.EmulatorSpec{
		inSidecarSpec(),
		{Name: "aws", Port: 4566, Image: "localstack@sha256:0"},
	})

	require.Equal(t, "inproc:supabase-storage", routes["supabase-storage"].Address,
		"the sidecar matches this exact sentinel to answer the emulator in process")
	require.Equal(t, EmulatorAlias("aws")+":4566", routes["aws"].Address,
		"a container emulator is still dialled by its alias and port")
}

func TestEmulatorAliases_AnInSidecarEmulatorIsNotNamedOnTheNetwork(t *testing.T) {
	t.Parallel()
	names := emulatorAliases([]string{"db"}, []provider.EmulatorSpec{
		inSidecarSpec(),
		{Name: "aws", Port: 4566, Image: "localstack@sha256:0"},
	})
	require.Equal(t, []string{"db", EmulatorAlias("aws")}, names,
		"the sidecar's resolver must not promise a host that nothing answers at")
}

func TestStartEmulator_AnInSidecarEmulatorStartsNoContainer(t *testing.T) {
	t.Parallel()
	r := &Runtime{}
	var journalled []string
	var said []string
	err := r.startEmulator(context.Background(), "env1", inSidecarSpec(), networks{},
		func(kind, name string) error {
			journalled = append(journalled, kind+":"+name)
			return nil
		},
		func(msg string) { said = append(said, msg) },
	)
	require.NoError(t, err)
	require.Empty(t, journalled, "nothing was created, so nothing was journalled for teardown")
	require.Len(t, said, 1)
	require.Contains(t, said[0], "runs in-sidecar")
}

// The runtime has no client here, so a dial would panic on a nil listener
// rather than return. Returning nil proves no dial was attempted.
func TestWaitEmulatorsReady_AnInSidecarEmulatorIsNotDialled(t *testing.T) {
	t.Parallel()
	r := &Runtime{}
	err := r.waitEmulatorsReady(context.Background(), "env1",
		[]provider.EmulatorSpec{inSidecarSpec()}, func(string) {})
	require.NoError(t, err)
}
