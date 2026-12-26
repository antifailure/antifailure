package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// A delivery that failed with exit 0 reads as one that arrived.
func TestRefusedDelivery_OnlyA2xxIsADelivery(t *testing.T) {
	for status, want := range map[int]string{
		200: "", 204: "",
		308: "the application answered 308, a redirect to /hook/. Stripe counts a redirect as a failed " +
			"delivery, and other senders differ. Set webhook_path to /hook/",
		404: "the application answered 404",
		500: "the application answered 500",
	} {
		d := local.Delivery{Service: "web", Status: status}
		if status == 308 {
			d.RedirectsTo = "/hook/"
		}
		err := refusedDelivery(d, "/hook")
		if want == "" {
			require.NoError(t, err)
			continue
		}
		var coded *aferrors.Error
		require.True(t, aferrors.As(err, &coded))
		require.Equal(t, aferrors.AFNET012, coded.Code())
		require.ErrorContains(t, err, want)
		require.NotZero(t, aferrors.ExitCodeOf(err))
	}
}
