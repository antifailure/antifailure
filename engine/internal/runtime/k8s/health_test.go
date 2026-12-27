package k8s_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/conformance"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/runtime/k8s"
	"github.com/antifailure/antifailure/engine/internal/servicehealth/healthtest"
)

func TestAServiceThatFailsIsToldFromOneThatWasStopped(t *testing.T) {
	kubeContext := requireCluster(t)
	loader, ok := k8s.LocalClusterLoaderFor(kubeContext)
	if !ok {
		t.Skipf("skipped: %s is not a k3d or kind cluster, so local images cannot be copied into it", kubeContext)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ref, err := proxyImage(ctx)
	require.NoError(t, err)
	require.NoError(t, pullLocally(ctx, conformance.DefaultShellImage))
	for _, image := range []string{ref, conformance.DefaultShellImage} {
		_, err = loader.Ensure(ctx, image)
		require.NoError(t, err)
	}
	r, err := k8s.New(k8s.Options{
		Context: kubeContext, ProxyImage: ref, Images: loader, ReadyTimeout: 3 * time.Minute, Clock: clock.New(),
	})
	require.NoError(t, err)
	envID := fmt.Sprintf("health-%x", time.Now().UnixNano())
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := r.Down(cleanup, envID); err != nil {
			t.Errorf("removing the environment: %v", err)
		}
		_ = r.Close()
	})
	healthtest.Run(t, r, envID, conformance.DefaultShellImage, 75*time.Second, true, nil)
}
