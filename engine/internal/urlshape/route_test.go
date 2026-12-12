package urlshape

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestReduceRoute pins the structural route reduction. The template braces must
// survive, because a route like /orders/{id} is the shape the authz family reads,
// and a value written into any segment must not.
func TestReduceRoute(t *testing.T) {
	const minted = "Zx9Qw3Lp7Rt2Mv8Nb5Kc4"
	cases := map[string]string{
		"/orders/{id}":                  "/orders/{id}",
		"/orders/{id}/items/{itemId}":   "/orders/{id}/items/{itemId}",
		"/orders/:id":                   "/orders/:id",
		"/orders/[id]":                  "/orders/[id]",
		"/orders/:token":                "/orders/:token",
		"/orders/{id}/" + minted:        "/orders/{id}/" + TokenSegment,
		"/v/" + minted + "?token=x#a=b": "/v/" + TokenSegment,
		"https://x.test/orders/{id}":    "/orders/{id}",
		"https://x.test":                "",
		"":                              "",
		"/orders/a%20b":                 "/orders/a%20b",
		"/orders/with space":            "/orders/" + TokenSegment,
		"/orders/{bad value}":           "/orders/" + TokenSegment,
		"see https://x.test/v/" + minted + "?token=" + minted + " now": "/v/" + TokenSegment,
	}
	for in, want := range cases {
		require.Equal(t, want, ReduceRoute(in), "input %q", in)
	}
}
