package extension_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/extension"
)

// inSidecarEmulator is an emulator whose container description is set by the
// test, so each case changes one field and nothing else.
type inSidecarEmulator struct {
	container extension.EmulatorContainer
}

func (f *inSidecarEmulator) Name() string    { return "supabase-storage" }
func (f *inSidecarEmulator) Hosts() []string { return []string{"*.supabase.co"} }
func (f *inSidecarEmulator) Container() extension.EmulatorContainer {
	return f.container
}

// The sidecar answers an in-sidecar emulator itself, so the registry asks for
// no digest and no port. It still refuses any field that would let the
// registration name a container, which is the reason the flag cannot be used
// to smuggle one in.
func TestAnInSidecarEmulatorNeedsNoContainerButRefusesEveryContainerField(t *testing.T) {
	t.Parallel()
	base := extension.EmulatorContainer{
		InSidecar:  true,
		Maintainer: extension.MaintainerFirstParty,
	}

	r := extension.NewRegistry()
	r.AddEmulator(&inSidecarEmulator{container: base})
	require.NoError(t, r.Validate(nil), "a bare in-sidecar registration is the valid shape")

	refused := map[string]struct {
		mutate func(*extension.EmulatorContainer)
		want   string
	}{
		"an image": {
			func(c *extension.EmulatorContainer) {
				c.Image = "example.test/storage@sha256:" + "0000000000000000000000000000000000000000000000000000000000000000"
			},
			"InSidecar",
		},
		"a port": {
			func(c *extension.EmulatorContainer) { c.Port = 9000 },
			"InSidecar",
		},
		"an environment": {
			func(c *extension.EmulatorContainer) { c.Env = map[string]string{"K": "V"} },
			"InSidecar",
		},
		"a command": {
			func(c *extension.EmulatorContainer) { c.Command = []string{"serve"} },
			"InSidecar",
		},
		"a companion": {
			func(c *extension.EmulatorContainer) {
				c.Companions = []extension.EmulatorContainer{{Image: "x@sha256:" + "0000000000000000000000000000000000000000000000000000000000000000"}}
			},
			"InSidecar",
		},
		"a maintainer that is not first party": {
			func(c *extension.EmulatorContainer) { c.Maintainer = extension.MaintainerCommunity },
			"first_party",
		},
	}
	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := base
			tc.mutate(&c)
			r := extension.NewRegistry()
			r.AddEmulator(&inSidecarEmulator{container: c})
			err := r.Validate(nil)
			require.Error(t, err, "an in-sidecar emulator with %s must be refused", name)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

// Leaving InSidecar off changes nothing for a container: the digest is still
// required, and so is the port that the container answers on.
func TestAContainerEmulatorStillNeedsItsDigestWhenInSidecarIsOff(t *testing.T) {
	t.Parallel()
	r := extension.NewRegistry()
	r.AddEmulator(&inSidecarEmulator{container: extension.EmulatorContainer{
		Image:      "example.test/storage:latest",
		Port:       9000,
		Maintainer: extension.MaintainerFirstParty,
	}})
	err := r.Validate(nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "digest")
}
