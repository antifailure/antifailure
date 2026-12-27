package env

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const (
	loudPassword = "made-up-pw-4711x"
	loudAddress  = "clickhouse://reader:" + loudPassword + "@events.internal.test:9000/app"
)

// loudStore says the address it called in every error, as drivers do.
type loudStore struct{ provider.Datastore }

func loudError() error {
	return fmt.Errorf("dial %s (password %s): %w", loudAddress, loudPassword, aferrors.Coded(aferrors.AFDB005, "version", "gv_1", "count", "1"))
}
func (loudStore) Name() string                                { return "loud" }
func (loudStore) DestroyGolden(context.Context, string) error { return loudError() }
func (loudStore) ListGoldens(context.Context) ([]provider.GoldenVersion, error) {
	return nil, loudError()
}
func (loudStore) Close() error { return nil }

type loudProvider struct{}

func (loudProvider) Name() string   { return "loud" }
func (loudProvider) Engine() string { return "clickhouse" }
func (loudProvider) Open(context.Context, extension.DatastoreConfig) (extension.Datastore, error) {
	return loudStore{}, nil
}

type loudDB struct{ *fakeDB }

func (loudDB) DestroyGolden(context.Context, string) error { return loudError() }

type loudDBProvider struct{}

func (loudDBProvider) Name() string { return "acmedb" }
func (loudDBProvider) Open(context.Context, extension.DatabaseConfig) (provider.Database, error) {
	return loudDB{newFakeDB("acmedb")}, nil
}

// af golden gc prints why a copy stays, and an agent is told it too.
func TestDestroyGolden_ShowsNoAddressOfAStoreThatFails(t *testing.T) {
	build := func() *Orchestrator {
		reg := extension.NewRegistry()
		reg.AddDatabaseProvider(loudDBProvider{})
		reg.AddRuntimeProvider(&fakeRTProvider{name: "acmert", rt: &fakeRT{name: "acmert"}})
		reg.AddDatastoreProvider(loudProvider{})
		o := registeredOrchestrator(t, reg)
		o.opts.Manifest.Datastores = append(o.opts.Manifest.Datastores, schema.Datastore{
			Name: "events", Engine: "clickhouse", Provider: "loud", Stance: "golden", SourceURLEnv: "EVENTS_URL"})
		o.opts.Getenv = func(k string) string { return map[string]string{"EVENTS_URL": loudAddress}[k] }
		o.opts.Secrets = nil
		return o
	}
	quiet := func(text string) {
		require.NotContains(t, text, loudPassword)
		require.NotContains(t, text, "events.internal.test")
		require.Contains(t, text, "AF-DB-005", "what is wrong is still said")
	}
	for _, version := range []string{"events.gv_1", "gv_1"} {
		err := build().DestroyGolden(t.Context(), version)
		require.Error(t, err)
		quiet(err.Error())
		require.Equal(t, aferrors.AFDB005, codeOf(err))
	}
	_, err := build().GoldensToSweep(t.Context())
	var unseen *UnseenStores
	require.ErrorAs(t, err, &unseen)
	quiet(unseen.Error())
}
