package mcp

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Project is the one repository this server serves.
//
// One, fixed at startup, chosen by whoever launched the process. That is the
// whole tenancy model and it is deliberate: the engine has no notion of a
// project as a thing to be selected among. What the control plane calls a
// tenant it calls an organization and a repository, and what the engine calls
// a project is a Neon database project, which is a different thing entirely.
// Inventing a third meaning here would be a parallel tenancy model with no
// backing.
//
// So project_id in a tool call is an assertion, never a selector. A caller
// that names this project is answered; a caller that names another is refused.
// It can narrow or refuse and it can never widen, which is the strongest form
// of "it never grants access" available.
type Project struct {
	// Root is the absolute, symlink resolved checkout root.
	Root string
	// ID is the stable name a caller may assert. It comes from the manifest,
	// which is checked into the repository, so it is the same for everyone
	// working on it rather than an artifact of one person's directory layout.
	ID string
	// ManifestPath is where the manifest was found.
	ManifestPath string
	// Manifest is the loaded, validated manifest.
	Manifest *schema.Manifest
	// settings are the bytes of antifailure.yaml that Manifest was read from. The
	// server reads the file once, when it starts.
	settings []byte
	// Gate is the project's own thresholds, resolved from the manifest's
	// policy block.
	//
	// This is the trusted policy the deterministic evaluator uses, and it is
	// read here so that no tool ever has to be handed one. A threshold cannot
	// arrive from a call because there is no argument that carries one and no
	// field on this struct that a call can reach.
	Gate report.Policy
}

// BindProject finds the manifest above workDir and resolves the project.
//
// It fails rather than degrading. A server that started without a manifest
// would accept calls and refuse every one of them at the point where the
// experiment was supposed to begin, which wastes a caller's time to report
// something that was knowable at startup.
func BindProject(workDir string) (*Project, error) {
	path, err := manifest.Find(workDir)
	if err != nil {
		return nil, err
	}
	m, settings, err := manifest.LoadWithSource(path)
	if err != nil {
		return nil, err
	}
	root := filepath.Dir(path)
	// Resolved once, here, so that every later containment check compares
	// resolved paths against a resolved root. Comparing a resolved target
	// against an unresolved root is how a checkout reached through a symlink
	// makes every legitimate path look like an escape.
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}

	id := strings.TrimSpace(m.Name)
	if id == "" {
		// A manifest with no name still has to be identifiable, and the
		// directory is the only other thing both ends can see.
		id = filepath.Base(root)
	}
	return &Project{
		Root: root, ID: id, ManifestPath: path,
		Manifest: m, Gate: report.Configure(m.Policy), settings: settings,
	}, nil
}

// settingsChanged says that antifailure.yaml is no longer what this server read when
// it started. Every tool still uses the old settings then, so a run can look in a
// folder that the project has left. They are not read again here, because a change
// to that file must not be able to widen what a running server may do.
func (p *Project) settingsChanged() bool {
	if p.ManifestPath == "" {
		return false
	}
	now, err := os.ReadFile(p.ManifestPath)
	return err != nil || !bytes.Equal(now, p.settings)
}

// checkAssertion refuses a call that does not name this project.
//
// Required rather than optional, and the difference is a real failure mode.
// Agents commonly have several of these servers configured at once, one per
// repository. With the field optional, a call routed to the wrong server
// succeeds quietly against the wrong checkout, and the agent gets a confident
// verdict about code it was not asking about. Required plus must-match turns
// that silent success into a loud refusal, which is the fail closed version.
//
// It still selects nothing and grants nothing. There is exactly one project
// and this function can only agree or refuse; there is no value that would
// reach a different repository.
func (p *Project) checkAssertion(args map[string]any) *Fault {
	raw, present := args["project_id"]
	if !present {
		return fieldFault(FaultInvalidArgument, "project_id",
			"This field is required. This server serves the project %q; pass that "+
				"value so a call meant for another repository is refused here rather "+
				"than answered against this one.", p.ID)
	}
	asserted, ok := raw.(string)
	if !ok {
		return fieldFault(FaultInvalidArgument, "project_id", "This field must be a string.")
	}
	if asserted != p.ID {
		return fieldFault(FaultProjectMismatch, "project_id",
			"This server serves the project %q. It cannot run an experiment against "+
				"another project; start a server in that repository instead.", p.ID)
	}
	return nil
}

// projectIDSchema is the shared declaration, so that every tool describes the
// field identically and none of them can accidentally describe it as a way to
// choose something.
func projectIDSchema() *Schema {
	return &Schema{
		Type: "string", MaxLength: 200, MinLength: 1,
		Description: "Required. The project this server serves. Its name is in the server " +
			"instructions and at the end of every tool description. A call that names " +
			"another project is refused. This matters because you may have one server " +
			"per repository. It does not select a project or grant access.",
	}
}
