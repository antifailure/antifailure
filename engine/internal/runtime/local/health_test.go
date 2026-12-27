package local_test

import (
	"testing"
	"time"

	"github.com/antifailure/antifailure/engine/conformance"
	"github.com/antifailure/antifailure/engine/internal/servicehealth/healthtest"
)

func TestAServiceThatFailsIsToldFromOneThatWasStopped(t *testing.T) {
	r := requireRuntime(t)
	healthtest.Run(t, r, envID(t, r, "health"), conformance.DefaultShellImage, 15*time.Second, false)
}
