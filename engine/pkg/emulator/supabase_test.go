package emulator_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/emulator"
	"github.com/antifailure/antifailure/engine/pkg/extension"
)

// Supabase Storage is answered inside the sidecar, so its registration is the
// one that carries no image. These pin that it is registered where an egress
// rule would look for it, that the registry accepts it, and that the
// registration cannot be used to smuggle a container past the digest check.

func mustSupabase(t *testing.T) *emulator.Emulator {
	t.Helper()
	e, ok := emulator.Named(emulator.SupabaseStorageName)
	require.True(t, ok, "an egress rule naming supabase-storage must find an emulator")
	return e
}

func TestSupabase_IsBuiltInUnderTheNameAnEgressRuleWouldUse(t *testing.T) {
	t.Parallel()
	e := mustSupabase(t)
	require.Equal(t, "supabase-storage", e.Name())
	require.Contains(t, emulator.Names(), "supabase-storage")

	c := e.Container()
	require.True(t, c.InSidecar, "the registration must say it runs in the sidecar")
	require.Empty(t, c.Image, "an in-sidecar emulator names no container image")
	require.Zero(t, c.Port, "an in-sidecar emulator has no port to dial")
	require.Empty(t, c.Env)
	require.Empty(t, c.Command)
	require.Empty(t, c.Companions)
}

func TestSupabase_PassesTheRegistryValidationOutsideEmulatorsAreHeldTo(t *testing.T) {
	t.Parallel()
	r := extension.NewRegistry()
	r.AddEmulator(mustSupabase(t))
	require.NoError(t, r.Validate(nil))
}

func TestSupabase_IsFirstPartyAndNotTheVendorsOwn(t *testing.T) {
	t.Parallel()
	e := mustSupabase(t)
	require.Equal(t, extension.MaintainerFirstParty, e.Maintainer,
		"the storage emulator is built in this repository, so its maintainer is declared as such")
	require.False(t, e.Official,
		"Supabase does not ship this emulator, so it must not be presented as the vendor's")
}

// The surface is the Storage host and nothing else on Supabase. The patterns
// are checked with the same matcher the sidecar uses: a leading star stands
// for one or more labels, so one pattern covers the project host and the
// storage host, and the bare apex and the other Supabase domains are refused.
func TestSupabase_TheHostPatternCoversStorageAndNothingElse(t *testing.T) {
	t.Parallel()
	e := mustSupabase(t)
	require.Equal(t, []string{"*.supabase.co"}, e.Hosts())

	for _, host := range []string{"abcdefghijklmnopqrst.supabase.co", "abc.storage.supabase.co"} {
		_, ok := e.ServiceFor(host)
		require.True(t, ok, "%s is Supabase Storage and must reach the emulator", host)
	}
	for _, host := range []string{"supabase.co", "api.supabase.in", "example.com"} {
		_, ok := e.ServiceFor(host)
		require.False(t, ok, "%s is not in the emulated surface and must not be answered", host)
	}
}

// Every service must say what it proves and say what it does not do. A
// service listed with nothing proving it is a claim, and a gap a reader meets
// in a failing call is worse than one they read first.
func TestSupabase_EveryServiceNamesItsProofAndItsLimits(t *testing.T) {
	t.Parallel()
	e := mustSupabase(t)
	require.NotEmpty(t, e.Services)
	for _, s := range e.Services {
		require.NotEmpty(t, s.Proves, "%s names no call that proves it", s.Name)
		require.Contains(t, s.Note, "64 MiB", "%s must state the object limit", s.Name)
		require.Contains(t, s.Note, "256 MiB", "%s must state the total limit", s.Name)
		require.Contains(t, s.Note, "Uploads, moves and deletes are accepted from any caller, because row level security policies are not emulated",
			"%s must say in plain words that writes are open and why", s.Name)
	}
	var outside []string
	for _, s := range e.Outside {
		outside = append(outside, s.Name)
	}
	joined := strings.Join(outside, "|")
	require.Contains(t, joined, "Resumable (TUS)")
	require.Contains(t, joined, "S3 protocol")
	require.Contains(t, joined, "Postgres")
}

// The registry must refuse an in-sidecar registration that carries anything a
// container would need. Each case is a field that would let the registration
// name a container, a port or a command, and each must fail validation.
func TestSupabase_AnInSidecarRegistrationThatNamesAContainerIsRefused(t *testing.T) {
	t.Parallel()
	const digested = "example.test/storage@sha256:" +
		"0000000000000000000000000000000000000000000000000000000000000000"
	base := func() *emulator.Emulator {
		return &emulator.Emulator{
			EmulatorName: "smuggled-storage",
			Vendor:       "Example",
			Project:      "Example Storage",
			Maintainer:   extension.MaintainerFirstParty,
			InSidecar:    true,
			Services: []emulator.Service{
				{Name: "Example", Hosts: []string{"*.example.test"}, Proves: "upload"},
			},
		}
	}

	cases := map[string]func(e *emulator.Emulator){
		"an image":       func(e *emulator.Emulator) { e.Image = digested },
		"a port":         func(e *emulator.Emulator) { e.Port = 9000 },
		"an environment": func(e *emulator.Emulator) { e.Env = map[string]string{"SECRET": "x"} },
		"a command":      func(e *emulator.Emulator) { e.Command = []string{"/bin/sh"} },
		"a vendor maintainer": func(e *emulator.Emulator) {
			e.Maintainer = extension.MaintainerVendor
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := base()
			mutate(e)
			r := extension.NewRegistry()
			r.AddEmulator(e)
			require.Error(t, r.Validate(nil),
				"an in-sidecar emulator with %s must be refused", name)
		})
	}

	// The control: the same registration with nothing extra is accepted, so
	// the refusals above are about the extra field and not the shape.
	r := extension.NewRegistry()
	r.AddEmulator(base())
	require.NoError(t, r.Validate(nil))
}

// A container registration that names no digest is still refused. The in
// sidecar exception must not have loosened the rule for containers.
func TestSupabase_AContainerRegistrationStillNeedsItsDigest(t *testing.T) {
	t.Parallel()
	e := &emulator.Emulator{
		EmulatorName: "tagged-storage",
		Vendor:       "Example",
		Project:      "Example",
		Maintainer:   extension.MaintainerVendor,
		Image:        "example.test/storage:latest",
		Port:         9000,
		Services: []emulator.Service{
			{Name: "Example", Hosts: []string{"*.example.test"}, Proves: "upload"},
		},
	}
	r := extension.NewRegistry()
	r.AddEmulator(e)
	require.Error(t, r.Validate(nil))
}
