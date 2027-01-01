package manifest

import (
	"fmt"
	"testing"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func BenchmarkNormalizeServiceHosts(b *testing.B) {
	hosts := make([]string, 256)
	for i := range hosts {
		hosts[i] = fmt.Sprintf("host-%03d.example.com", (i*137)%len(hosts))
	}
	svc := schema.Service{Build: &schema.Build{AllowHosts: make([]string, len(hosts))}}
	for b.Loop() {
		copy(svc.Build.AllowHosts, hosts)
		normalizeService(&svc)
	}
}
