package docker_test

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	dockerdb "github.com/antifailure/antifailure/engine/internal/db/docker"
	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestStoppedBranchKeepsItsPortAcrossProviders(t *testing.T) {
	requireImage(t, writerImage)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	a := newExtensionProvider(t, dockerdb.Options{Version: 17, PortFrom: freePort(t), Image: writerImage})
	gv := a.refresh(ctx, provider.GoldenSpec{Version: 17, RulesHash: "test-port"})
	first := a.branch(ctx, gv.ID, "test-port-a-"+gv.ID)
	original := a.connString(ctx, first)
	addr, err := url.Parse(original.Reveal())
	require.NoError(t, err)
	port, err := strconv.Atoi(addr.Port())
	require.NoError(t, err)
	require.NoError(t, pgcopy.Exec(ctx, original, "CREATE TABLE only_on_a (id int)"))

	cli, err := dockerutil.Client()
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	img, err := cli.ImageInspect(ctx, gv.ProviderRef)
	require.NoError(t, err)
	require.NotNil(t, img.Config)
	require.Empty(t, img.Config.Labels[dockerutil.LabelHostPort])
	_, err = cli.ContainerStop(ctx, first.ProviderRef, client.ContainerStopOptions{})
	require.NoError(t, err)
	// Until Docker releases the socket, the old allocator would pass too.
	require.Eventually(t, func() bool {
		ln, err := net.Listen("tcp", addr.Host)
		return err == nil && ln.Close() == nil
	}, 15*time.Second, 100*time.Millisecond)

	b := newExtensionProvider(t, dockerdb.Options{Version: 17, PortFrom: port, Image: writerImage})
	second := b.branch(ctx, gv.ID, "test-port-b-"+gv.ID)
	other, err := url.Parse(b.connString(ctx, second).Reveal())
	require.NoError(t, err)
	require.NotEqual(t, addr.Port(), other.Port())

	// Keep B running while A serves a query at its original address.
	require.NoError(t, dockerutil.StartAgain(ctx, cli, first.ProviderRef, dockerutil.Networks{}))
	c := clock.New()
	require.NoError(t, pgcopy.WaitReady(ctx, original, time.Minute, c.Now, c.Sleep))
	require.NoError(t, pgcopy.Exec(ctx, original, "INSERT INTO only_on_a VALUES (1)"))
	require.Equal(t, 1, scan[int](t, a.open(ctx, first), "SELECT id FROM only_on_a"))
}
