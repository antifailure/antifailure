package local

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// A compose file can name a ready made image, and a computer that has never run
// it does not have it. Up has to download it, before it creates anything.
func TestUpDownloadsAnImageThatIsNotHereYet(t *testing.T) {
	for name, tc := range map[string]struct {
		answer string
		here   bool
		pulls  int
		goesOn bool
	}{
		"missing":       {answer: `{"status":"Downloaded"}`, pulls: 1, goesOn: true},
		"already here":  {here: true, goesOn: true},
		"cannot be had": {answer: `{"errorDetail":{"message":"manifest unknown"},"error":"manifest unknown"}`, pulls: 1},
	} {
		t.Run(name, func(t *testing.T) {
			here, pulls, network := tc.here, 0, false
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(req.URL.Path, "/images/create"):
					pulls++
					here = !strings.Contains(tc.answer, "error")
					_, _ = w.Write([]byte(tc.answer))
				case strings.Contains(req.URL.Path, "/images/"):
					if !here {
						w.WriteHeader(http.StatusNotFound)
					}
					_, _ = w.Write([]byte(`{"Id":"sha256:1","message":"No such image"}`))
				case strings.Contains(req.URL.Path, "/networks"):
					// Far enough: the image was dealt with, and the rest of Up is
					// tested elsewhere.
					network = true
					w.WriteHeader(http.StatusTeapot)
					_, _ = w.Write([]byte(`{"message":"the test ends here"}`))
				default:
					_, _ = w.Write([]byte(`{}`))
				}
			}))
			defer daemon.Close()
			cli, err := client.New(client.WithHost(daemon.URL), client.WithAPIVersion("1.44"))
			require.NoError(t, err)
			defer func() { _ = cli.Close() }()

			var said []string
			_, err = (&Runtime{cli: cli, clock: clock.New()}).Up(context.Background(), provider.EnvSpec{
				EnvID:    "test",
				Services: []provider.ServiceSpec{{Name: "mail", Image: "acme/mail:1"}},
				Progress: func(s string) { said = append(said, s) },
			})
			require.Error(t, err)
			require.Equal(t, tc.pulls, pulls)
			require.Equal(t, tc.goesOn, network, "whether anything was created")
			if tc.pulls > 0 {
				require.Contains(t, strings.Join(said, "\n"), "pulling the image for mail")
			}
			if !tc.goesOn {
				require.ErrorContains(t, err, "pulling acme/mail:1 for mail: manifest unknown")
			}
		})
	}
}
