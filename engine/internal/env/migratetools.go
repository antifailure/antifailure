package env

import (
	"os"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/migratetools"
)

// checkMigrateTools refuses a migrate command the service's image cannot run.
//
// Before anything is created. The command runs inside the image, ahead of the
// service, so a missing program used to show up only after the images were
// built and a database branch existed, as "command not found" in a container
// log. Found here it costs nothing and names the program and the three ways out.
func (o *Orchestrator) checkMigrateTools() error {
	if o.opts.Manifest == nil {
		return nil
	}
	fsys := os.DirFS(o.opts.Root)
	for _, svc := range o.opts.Manifest.Services {
		if gaps := migratetools.Check(fsys, svc); len(gaps) > 0 {
			g := gaps[0]
			return aferrors.Coded(aferrors.AFBLD013,
				"service", g.Service, "binary", g.Binary, "image", g.Image, "command", g.Command)
		}
	}
	return nil
}
