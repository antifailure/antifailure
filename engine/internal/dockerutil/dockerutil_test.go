package dockerutil_test

import (
	"context"
	"errors"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
)

var epoch = time.Date(2026, 3, 4, 5, 6, 7, 0, time.FixedZone("plus2", 2*60*60))

func TestManaged_StampsEnoughToFindAndAgeAResource(t *testing.T) {
	t.Parallel()
	l := dockerutil.Managed(dockerutil.KindService, "env-abc", epoch)
	require.Equal(t, dockerutil.ManagedValue, l[dockerutil.LabelManaged])
	require.Equal(t, "service", l[dockerutil.LabelKind])
	require.Equal(t, "env-abc", l[dockerutil.LabelEnv])
	// UTC, so that two machines in different zones sort their orphans the same
	// way and an age comparison is not off by the offset.
	require.Equal(t, "2026-03-04T03:06:07Z", l[dockerutil.LabelCreated])
	_, err := time.Parse(time.RFC3339, l[dockerutil.LabelCreated])
	require.NoError(t, err)
}

func TestManaged_OmitsTheEnvironmentWhenThereIsNone(t *testing.T) {
	t.Parallel()
	// A golden belongs to the machine, not to an environment. An empty env
	// label would match an env filter for the empty string, which is how a
	// teardown ends up removing a golden every environment shares.
	l := dockerutil.Managed(dockerutil.KindGolden, "", epoch)
	_, present := l[dockerutil.LabelEnv]
	require.False(t, present)
}

func TestIsOurs_OnlyClaimsWhatCarriesTheLabel(t *testing.T) {
	t.Parallel()
	require.True(t, dockerutil.IsOurs(dockerutil.Managed(dockerutil.KindBranch, "e", epoch)))
	require.False(t, dockerutil.IsOurs(nil))
	require.False(t, dockerutil.IsOurs(map[string]string{}))
	// The shape of somebody's own container. Touching this is the failure the
	// label exists to prevent.
	require.False(t, dockerutil.IsOurs(map[string]string{
		"com.docker.compose.project": "their-app",
		"dev.antifailure.kind":       "branch",
	}), "the kind label alone is not a claim of ownership")
}

// labelTerms returns the label filter's value set as a sorted slice.
//
// client.Filters is a set keyed by value rather than the old ordered Args, so
// the assertions below need a deterministic slice to compare against. Sorting
// is the test's own concern: the daemon receives a JSON object either way.
func labelTerms(f client.Filters) []string {
	return slices.Sorted(maps.Keys(f["label"]))
}

func TestFilter_AlwaysRequiresTheManagedLabel(t *testing.T) {
	t.Parallel()
	f := dockerutil.Filter(dockerutil.LabelKind, dockerutil.KindService)
	got := labelTerms(f)
	// The bare key is an existence test, so a resource an older release
	// stamped with a different value is still found.
	require.Contains(t, got, "dev.antifailure.managed")
	require.NotContains(t, got, "dev.antifailure.managed=true")
	require.Contains(t, got, "dev.antifailure.kind=service")

	env := dockerutil.EnvFilter("env-1")
	require.Contains(t, labelTerms(env), "dev.antifailure.managed")
	require.Contains(t, labelTerms(env), "dev.antifailure.env=env-1")
}

func TestFilter_IgnoresATrailingKeyWithNoValue(t *testing.T) {
	t.Parallel()
	// A caller that passes an odd number of arguments has a bug, but the
	// filter it gets must still be a narrowing one. Dropping the managed
	// label instead would widen a delete to every container on the machine.
	f := dockerutil.Filter(dockerutil.LabelKind)
	require.Equal(t, []string{"dev.antifailure.managed"}, labelTerms(f))
}

func TestPortAllocator_NeverHandsOutTheSamePortTwice(t *testing.T) {
	t.Parallel()
	a := dockerutil.NewPortAllocator(0, noContainers)

	const n = 24
	var mu sync.Mutex
	seen := map[int]bool{}
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := a.Free(t.Context())
			require.NoError(t, err)
			mu.Lock()
			defer mu.Unlock()
			require.False(t, seen[p], "port %d was handed out twice", p)
			seen[p] = true
		}()
	}
	wg.Wait()
	require.Len(t, seen, n)
	for p := range seen {
		require.GreaterOrEqual(t, p, dockerutil.DefaultPortFrom)
	}
}

func TestPortAllocator_ReleaseReturnsAPortToThePool(t *testing.T) {
	t.Parallel()
	a := dockerutil.NewPortAllocator(45000, noContainers)
	first, err := a.Free(t.Context())
	require.NoError(t, err)
	second, err := a.Free(t.Context())
	require.NoError(t, err)
	require.NotEqual(t, first, second)

	a.Release(first)
	again, err := a.Free(t.Context())
	require.NoError(t, err)
	require.Equal(t, first, again, "a released port is the next one offered")
}

func TestPortAllocator_RefusesARangeAboveThePortSpace(t *testing.T) {
	t.Parallel()
	// The message has to name the range, because the only useful next step is
	// to move it.
	a := dockerutil.NewPortAllocator(70000, noContainers)
	_, err := a.Free(t.Context())
	require.Error(t, err)
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Contains(t, coded.Message(), "70000")
}

func TestPortAllocator_SearchesOnlyRealPortsNearTheTop(t *testing.T) {
	t.Parallel()
	// Started near the top, the search must stop at 65535 rather than spend
	// itself on numbers that cannot be a port and then report exhaustion of a
	// range that was never searchable.
	a := dockerutil.NewPortAllocator(65530, noContainers)
	for i := 0; i < 6; i++ {
		p, err := a.Free(t.Context())
		if err != nil {
			// Something else on the machine holds one of the six. That is
			// allowed; what is not allowed is a port outside the space.
			break
		}
		require.LessOrEqual(t, p, 65535)
		require.GreaterOrEqual(t, p, 65530)
	}
	_, err := a.Free(t.Context())
	require.Error(t, err, "there are only six ports left above 65529")
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Contains(t, coded.Message(), "65530-65535")
}

func TestShortID_MatchesWhatDockerPsShows(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 64)
	require.Equal(t, strings.Repeat("a", 12), dockerutil.ShortID(long))
	require.Equal(t, "abc", dockerutil.ShortID("abc"), "a short id is left alone")
	require.Equal(t, "", dockerutil.ShortID(""))
}

func TestFirstName_StripsDockersSlash(t *testing.T) {
	t.Parallel()
	require.Equal(t, "af-db-env1", dockerutil.FirstName([]string{"/af-db-env1", "/other"}))
	require.Equal(t, "", dockerutil.FirstName(nil))
}

func TestHost_FallsBackToTheUnixSocket(t *testing.T) {
	t.Parallel()
	// Not parallel-safe to set the variable, so only the default is asserted
	// here; the override is a one line read of the environment.
	h := dockerutil.Host()
	require.NotEmpty(t, h)
	require.True(t, strings.Contains(h, "://"), "an endpoint is a URL, and errors print it")
}

func TestPortRangeFrom_DefaultsWhenTheVariableIsUnset(t *testing.T) {
	t.Parallel()
	from, err := dockerutil.PortRangeFrom(func(string) string { return "" })
	require.NoError(t, err)
	require.Equal(t, dockerutil.DefaultPortFrom, from)
}

func TestPortRangeFrom_MovesTheRangeTheVariableNames(t *testing.T) {
	t.Parallel()
	from, err := dockerutil.PortRangeFrom(func(k string) string {
		require.Equal(t, "AF_PORT_RANGE_START", k)
		return " 51000 "
	})
	require.NoError(t, err)
	require.Equal(t, 51000, from)
}

func TestPortRangeFrom_RefusesAValueThatCannotBeAPort(t *testing.T) {
	t.Parallel()
	// Silently ignoring a value the user set would leave them looking at the
	// range they were trying to move away from with nothing to explain it, so
	// every one of these is an error that names the variable.
	for _, raw := range []string{"no", "80", "70000", "-1", "43000ports", "65535"} {
		_, err := dockerutil.PortRangeFrom(func(string) string { return raw })
		require.Error(t, err, "%q is not a usable range start", raw)
		var coded *aferrors.Error
		require.True(t, aferrors.As(err, &coded))
		require.Contains(t, coded.Message(), "AF_PORT_RANGE_START")
		require.Contains(t, coded.Message(), raw)
	}
}

func TestIsPortTaken_MatchesBothWaysTheDaemonSaysIt(t *testing.T) {
	t.Parallel()
	// Both messages come from the daemon: the first when another container
	// holds the port, the second when a process on the host does. Both were
	// observed against a real daemon, and both mean the same retry.
	require.True(t, dockerutil.IsPortTaken(errors.New(
		"Error response from daemon: driver failed programming external "+
			"connectivity on endpoint x: Bind for 127.0.0.1:46000 failed: "+
			"port is already allocated")))
	require.True(t, dockerutil.IsPortTaken(errors.New(
		"Error response from daemon: ports are not available: exposing port "+
			"TCP 127.0.0.1:50133 -> 127.0.0.1:0: listen tcp4 127.0.0.1:50133: "+
			"bind: address already in use")))

	// Narrow on purpose. A retry of any of these would spend four attempts
	// arriving at the same answer more slowly.
	require.False(t, dockerutil.IsPortTaken(nil))
	require.False(t, dockerutil.IsPortTaken(errors.New(
		"Error response from daemon: permission denied while trying to "+
			"connect to the Docker daemon socket")))
	require.False(t, dockerutil.IsPortTaken(errors.New(
		"Cannot connect to the Docker daemon at unix:///var/run/docker.sock")))
	require.False(t, dockerutil.IsPortTaken(errors.New(
		"Error response from daemon: no such image")))
}

func noContainers(context.Context, client.ContainerListOptions) (client.ContainerListResult, error) {
	return client.ContainerListResult{}, nil
}

func TestPortAllocator_SkipsThePortsOfOurContainers(t *testing.T) {
	t.Parallel()
	next := func(a *dockerutil.PortAllocator) int {
		t.Helper()
		port, err := a.Free(t.Context())
		require.NoError(t, err)
		return port
	}
	// Pick ports the listen probe alone would hand out.
	probe := dockerutil.NewPortAllocator(22000, noContainers)
	stopped, created, running, foreign := next(probe), next(probe), next(probe), next(probe)
	labels := func(port int) map[string]string {
		l := dockerutil.Managed(dockerutil.KindBranch, "other-env", epoch)
		l[dockerutil.LabelHostPort] = strconv.Itoa(port)
		return l
	}
	items := []container.Summary{
		{State: "exited", Labels: labels(stopped)},
		{State: "exited", Labels: map[string]string{dockerutil.LabelManaged: "true", dockerutil.LabelHostPort: "bad port"}},
		{State: "created", Labels: labels(created)},
		{State: "running", Labels: labels(running)},
		{State: "exited", Labels: map[string]string{dockerutil.LabelHostPort: strconv.Itoa(foreign)}},
	}
	calls := 0
	a := dockerutil.NewPortAllocator(stopped, func(_ context.Context, opts client.ContainerListOptions) (client.ContainerListResult, error) {
		calls++
		require.True(t, opts.All)
		require.Equal(t, dockerutil.Filter(), opts.Filters)
		return client.ContainerListResult{Items: items}, nil
	})
	// Nobody listens on the running one's port here, as when it stops right after
	// the list. It is a stop for a moment, and it needs its port again.
	require.Equal(t, foreign, next(a), "a container that is not ours says nothing")
	require.Equal(t, 1, calls, "one list covers the whole search")
	own, err := a.Prefer(t.Context(), running)
	require.NoError(t, err)
	require.Equal(t, running, own, "a caller that replaces its own running container keeps the port")
	other, err := a.Prefer(t.Context(), created)
	require.NoError(t, err)
	require.Greater(t, other, foreign, "and nobody is given the port of a stopped one")
	items = nil
	require.Equal(t, stopped, next(a), "the port is free once the container is removed")
	require.Equal(t, 4, calls)
}

func TestPortAllocator_AFailedListFallsBackToTheListenProbe(t *testing.T) {
	t.Parallel()
	d := fakes.NewDaemon(t)
	cli, err := client.New(client.WithHost(d.URL), client.WithAPIVersion("1.44"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	d.CutAfter(0)

	busy, err := dockerutil.NewPortAllocator(22500, noContainers).Free(t.Context())
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(busy))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	calls := 0
	a := dockerutil.NewPortAllocator(busy, func(ctx context.Context, opts client.ContainerListOptions) (client.ContainerListResult, error) {
		calls++
		list, err := cli.ContainerList(ctx, opts)
		require.Error(t, err)
		return list, err
	})
	p, err := a.Free(t.Context())
	require.NoError(t, err)
	require.Greater(t, p, busy)
	require.Equal(t, 1, calls)
}
