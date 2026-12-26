package env

import (
	"context"
	"strings"
	"time"
)

// Sameness is an answer that can be missing. Same and Different are proof.
// Unknown is not, and a caller that would leave something out on Same does not on
// Unknown.
type Sameness int

const (
	Unknown Sameness = iota
	Same
	Different
)

// RunningCopy is what a copy that is already up was made from. af up knows this
// when it returns. A command that finds the copy up has to ask.
type RunningCopy struct {
	// Golden is the masked copy its database was branched from. Empty when the
	// provider does not record it or that masked copy is gone, and Why says which.
	Golden string
	Why    string
	// Database says whether that masked copy was made the way antifailure.yaml and
	// the masking rules say now: the same source, rules, subset and version.
	Database Sameness
	// EmptySource says the database holds no copy of production.
	EmptySource bool
	// Containers are the ids of what runs its services, and nil when the runtime
	// has no container of its own for each.
	Containers []string
	// Oldest is when the first of them was made. Zero when one does not say.
	Oldest time.Time
}

// RunningCopy reads it. It takes no lock, as Status takes none.
func (o *Orchestrator) RunningCopy(ctx context.Context) (RunningCopy, error) {
	var c RunningCopy
	if o.opts.Manifest.Database != nil {
		s, err := o.openReading(ctx)
		if err != nil {
			return c, err
		}
		defer s.close()
		if c.Golden, c.Why, err = o.environmentGolden(ctx, s); err != nil {
			return c, err
		}
		prov, err := o.provenanceOf()
		if err != nil {
			return c, err
		}
		c.EmptySource = prov.empty()
		goldens, err := s.dbProv.ListGoldens(ctx)
		if err != nil {
			return c, err
		}
		for _, g := range goldens {
			if c.Golden == "" || g.ID != c.Golden || g.Provenance == "" {
				continue
			}
			c.Database = Different
			if g.Provenance == prov.digest() {
				c.Database = Same
			}
		}
	}
	rt, err := o.newRuntime(ctx)
	if err != nil {
		return c, err
	}
	defer func() { _ = rt.Close() }()
	resources, err := rt.Inventory(ctx)
	if err != nil {
		return c, err
	}
	unknown := false
	for _, r := range resources {
		if r.EnvID == o.envID && r.Labels["service"] != "" && strings.HasPrefix(r.Kind, "container/service") {
			c.Containers = append(c.Containers, r.ID)
			unknown = unknown || r.CreatedAt.IsZero()
			if c.Oldest.IsZero() || r.CreatedAt.Before(c.Oldest) {
				c.Oldest = r.CreatedAt
			}
		}
	}
	if unknown {
		c.Oldest = time.Time{}
	}
	return c, nil
}
