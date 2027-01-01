package docker

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
)

func TestAttachToNetworkReportsWhichDockerCallFailed(t *testing.T) {
	for _, operation := range []string{"inspect", "connect"} {
		t.Run(operation, func(t *testing.T) {
			fail := func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"message": "daemon refused " + operation})
			}
			inspect := fail
			if operation == "connect" {
				inspect = func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{
						"Id": "test-db", "Config": map[string]any{"Labels": map[string]string{LabelManaged: "true"}},
					})
				}
			}
			fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
				"GET /containers/test-db/json":    inspect,
				"POST /networks/test-net/connect": fail,
			}, fakes.BehaviorAnswer)
			p, err := New(Options{})
			require.NoError(t, err)
			t.Cleanup(func() { _ = p.Close() })
			_, err = p.AttachToNetwork(t.Context(), "test-db", "test-net", "db")
			var coded *aferrors.Error
			require.ErrorAs(t, err, &coded)
			require.Equal(t, aferrors.AFDB052, coded.Code())
			require.Contains(t, coded.Message(), "the app copy's database")
			require.Contains(t, coded.Message(), operation+" the container")
			require.Contains(t, coded.Message(), "daemon refused "+operation)
			require.NotContains(t, coded.Message(), "{")
		})
	}
}
