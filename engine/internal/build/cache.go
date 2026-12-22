package build

import (
	"fmt"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// The settings that let a build reuse image layers from earlier runs. They
// are read through the builder's Getenv. When none is set the build is the
// same as it was before they existed.
const (
	envBuildxBuilder  = "AF_BUILDX_BUILDER"
	envBuildCacheFrom = "AF_BUILD_CACHE_FROM"
	envBuildCacheTo   = "AF_BUILD_CACHE_TO"
)

// EnvCacheTo names the variable that says where a build writes its cache, for
// a caller that has to leave it out: two builds that export to one directory
// at the same time keep neither.
const EnvCacheTo = envBuildCacheTo

// cacheNotUsedNotice is what the operator reads when a build runs without the
// cache it was asked for. A cache is an optimisation, so losing it is never a
// reason to fail the build, but the operator still needs to know it happened.
const cacheNotUsedNotice = "the build cache could not be used, building without it"

// cacheConfig is the Buildx cache a build reads from and writes to, and the
// named builder that can do that. The zero value means no cache.
//
// Only a docker-container builder can export a cache. The default docker
// driver cannot, so a cache always names its builder. The builder is passed
// as a flag, never through BUILDX_BUILDER, which dockerBuildEnv strips.
type cacheConfig struct {
	builder string
	from    []string
	to      []string
}

// cacheConfigFromEnv reads the cache settings. A malformed setting is refused
// here, when the builder is made, so the mistake shows before any build starts
// rather than as a Buildx error on the first service.
func cacheConfigFromEnv(getenv func(string) string) (cacheConfig, error) {
	from, err := parseCacheSpecs(envBuildCacheFrom, getenv(envBuildCacheFrom))
	if err != nil {
		return cacheConfig{}, err
	}
	to, err := parseCacheSpecs(envBuildCacheTo, getenv(envBuildCacheTo))
	if err != nil {
		return cacheConfig{}, err
	}
	cfg := cacheConfig{builder: strings.TrimSpace(getenv(envBuildxBuilder)), from: from, to: to}
	if cfg.builder == "" && usesCache(cfg) {
		// Export needs the docker-container driver. The default driver would
		// accept the flag and then fail every build, so say so up front.
		variable := envBuildCacheFrom
		if len(from) == 0 {
			variable = envBuildCacheTo
		}
		return cacheConfig{}, aferrors.Coded(aferrors.AFBLD014,
			"variable", variable,
			"detail", "a cache needs a named docker-container builder, so set "+envBuildxBuilder+" as well")
	}
	return cfg, nil
}

// parseCacheSpecs splits one semicolon separated list of Buildx cache specs.
// Every entry needs a type=, the one key every cache backend has, so a typo
// fails here rather than on the first build. The error names the entry's
// position and never its value, because a registry reference can carry a
// credential.
func parseCacheSpecs(variable, raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ";")
	specs := make([]string, 0, len(parts))
	for i, part := range parts {
		spec := strings.TrimSpace(part)
		position := fmt.Sprintf("entry %d of %d", i+1, len(parts))
		if spec == "" {
			return nil, aferrors.Coded(aferrors.AFBLD014,
				"variable", variable,
				"detail", position+" is empty; separate entries with one semicolon")
		}
		if !hasCacheType(spec) {
			return nil, aferrors.Coded(aferrors.AFBLD014,
				"variable", variable,
				"detail", position+" has no type= key")
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

// hasCacheType reports whether a spec has a non-empty type= among its
// comma separated keys. The key must be exactly "type", so "mytype=" does not
// count.
func hasCacheType(spec string) bool {
	for _, field := range strings.Split(spec, ",") {
		key, value, found := strings.Cut(strings.TrimSpace(field), "=")
		if found && key == "type" && strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

// usesCache reports whether any cache entry was configured.
func usesCache(cfg cacheConfig) bool {
	return len(cfg.from) > 0 || len(cfg.to) > 0
}

// usesBuildxDirectly reports whether a build goes through the Buildx CLI
// before the daemon API. Only that CLI can read or write a cache, and a named
// builder is only ever used through it, so a configured builder is enough.
func usesBuildxDirectly(cfg cacheConfig) bool {
	return cfg.builder != ""
}

// cacheFailure reports whether a failed Buildx run failed on the cache rather
// than on the Dockerfile. A cache problem prints a line without a "#" prefix
// that names the cache and an error. A failed build step prints "#N ERROR",
// and that is always a Dockerfile problem, so it is never retried here. Step
// output is ignored for the same reason: a RUN line can mention a cache.
func cacheFailure(lines []string) bool {
	for _, line := range lines {
		lower := strings.ToLower(strings.TrimSpace(line))
		if strings.HasPrefix(lower, "#") || !strings.Contains(lower, "cache") {
			continue
		}
		if strings.Contains(lower, "failed to") || strings.Contains(lower, "error") || strings.Contains(lower, "unable") {
			return true
		}
	}
	return false
}
