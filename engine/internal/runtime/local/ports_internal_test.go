package local

import (
	"testing"

	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestOtherPort(t *testing.T) {
	const v4 = "00000000:1F90 "
	const v6 = "00000000000000000000000000000000:1F90 "
	s := provider.ServiceSpec{Name: "web", Port: 3000}
	for _, tc := range []struct {
		raw   string
		guess bool
		port  int
		note  string
	}{
		{v4 + "0B00007F:1234 " + v6, true, 8080, "8080"},
		{v4, false, 0, "8080"},
		{v6, true, 8080, "8080"},
		{v4 + "00000000:17B1", true, 0, "6065, 8080"},
		{v4 + "0100007F:0BB8", false, 0, "3000"},
		{v4 + "0100007F:0BB8", true, 8080, "3000"},
		{"0100007F:1F90", true, 0, "0.0.0.0"},
		{"00000000000000000000000001000000:1F90", false, 0, "localhost"},
		{"00000000:2328 0100007F:1F90", true, 0, "9000"},
	} {
		s.PortGuessed = tc.guess
		port, hint := otherPort(s, tc.raw)
		require.Equal(t, tc.port, port, tc.raw)
		require.Contains(t, hint, tc.note)
	}
}
