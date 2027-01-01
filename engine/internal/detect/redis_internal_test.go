package detect

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOnlyTheStockRedisImage(t *testing.T) {
	for _, image := range []string{"redis", "redis:7-alpine", "docker.io/redis:7", "docker.io/library/redis"} {
		require.True(t, redisImage.MatchString(image), image)
	}
	for _, image := range []string{"dockerXio/library/redis", "example.com/redis", "bitnami/redis:7", "redis-stack", "redis@sha256:ab"} {
		require.False(t, redisImage.MatchString(image), image)
	}
}
