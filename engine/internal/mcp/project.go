package mcp

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/codehost"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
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
	// Getenv reads this process' environment, which in a CI job names the pull
	// request and with it the environment. Nil means there is nothing to read.
	Getenv func(string) string
}

// Branch is the name this project's environment is keyed on: the pull request in a
// CI job, and the branch that is checked out anywhere else. The commands key it the
// same way, so this server and a terminal in one checkout mean one environment.
func (p *Project) Branch() (string, error) {
	branch, err := currentBranch(p.Root)
	if err != nil {
		return "", err
	}
	return codehost.ReadIn(p.Getenv, p.Root).EnvironmentBranch(branch), nil
}

// noProjectFault says why there is no project and what to do about it.
//
// It repeats nothing from antifailure.yaml. The server also puts this text into
// its instructions, which an agent trusts more than a result.
func noProjectFault(err error) *Fault {
	cause := causeWithoutValues(err)
	switch {
	case isCoded(err, aferrors.AFMAN001):
		return faultf(FaultNotSetUp, "This folder has no antifailure.yaml. Call set_up_project to "+
			"write one. If this is the wrong folder, start the server in the checkout, or pass the "+
			"checkout's path with -C before mcp.")
	case !manifestProblem(err) || cause == nil:
		return &Fault{Code: FaultSafetyUnavailable, Retryable: true, wrapped: err, withoutCause: true,
			Detail: "The project's .antifailure folder could not be opened, so nothing can run."}
	}
	return &Fault{Code: FaultNotSetUp, Retryable: true, wrapped: err, withoutCause: true,
		Detail: fmt.Sprintf("antifailure.yaml could not be used: %s. Run 'af explain' in a terminal to see "+
			"the line, fix it, then call the tool again.", cause.Code)}
}

// shownName is the project's name when it looks like one, and otherwise empty.
// The name comes from antifailure.yaml, so a pull request can choose it.
func shownName(id string) string {
	if name, ok := safeIdentifier(id); ok {
		return name
	}
	return ""
}

// BindProject finds the manifest above workDir and resolves the project.
//
// It fails when there is no usable manifest. The server then offers the tools
// that need none, and tries again on the next call that needs a project.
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

// checkAssertion refuses a call that names another project.
//
// Leaving the name out is accepted, because there is one project here and
// nothing to choose. A name is still worth passing when several of these
// servers are connected: a call sent to the wrong one is then refused.
//
// It selects nothing and grants nothing. There is no value that would reach a
// different repository.
func (p *Project) checkAssertion(args map[string]any) *Fault {
	raw, present := args["project_id"]
	if !present {
		return nil
	}
	asserted, ok := raw.(string)
	if !ok {
		return fieldFault(FaultInvalidArgument, "project_id", "This field must be a string.")
	}
	if p.ID == "" {
		// There is no project to compare with. Only the tools that need none get
		// this far, and set_up_project makes its own check.
		return nil
	}
	if asserted != p.ID {
		serves := "another project"
		if name := shownName(p.ID); name != "" {
			serves = fmt.Sprintf("the project %q", name)
		}
		return fieldFault(FaultProjectMismatch, "project_id",
			"This server serves %s. It cannot test another project. Start a server in that "+
				"repository instead.", serves)
	}
	return nil
}

// projectIDSchema is the shared declaration. It is repeated in every tool, so
// every word here is paid for in every tool.
func projectIDSchema() *Schema {
	return &Schema{
		Type: "string", MaxLength: 200, MinLength: 1,
		Description: "Optional. The project's name. Another project's name is refused.",
	}
}
