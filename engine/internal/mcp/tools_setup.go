package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
)

// SetUpOutcome is what writing the first antifailure.yaml did. It carries names
// and counts. It has no field for the value of a variable.
type SetUpOutcome struct {
	// Written are the files that were written, relative to the checkout.
	Written []string
	// Project is the name the new file gives this project.
	Project  string
	Services []string
	// Checks are the project's own test commands that were found, by name.
	Checks []string
	// Outside is how many outside hosts got a network rule.
	Outside int
	// Variables are the names of the variables the code reads that have no
	// value in the draft.
	Variables []string
	// Assumed is what was guessed, by the id of the question.
	Assumed map[string]string
	// LeftOut are the programs that were found and not added as services.
	LeftOut []SetUpLeftOut
	// Database says the draft declares a database.
	Database bool
	// Partial says the repository was too large to read in the time allowed.
	Partial bool
}

// SetUpLeftOut is one program that antifailure.yaml does not have. Name is its folder,
// or its name when it has none. Why is a sentence of this program.
type SetUpLeftOut struct{ Name, Why string }

// setUpProject writes antifailure.yaml from what the repository says. It never
// replaces one, and it never opens the production database.
type setUpProject func(ctx context.Context, answers map[string]string) (SetUpOutcome, error)

type assumedDoc struct {
	About string `json:"about"`
	Value string `json:"value"`
}

type setUpDoc struct {
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
	// ProjectID is the value project_id takes from now on.
	ProjectID string       `json:"project_id"`
	Written   []string     `json:"written"`
	Services  []string     `json:"services"`
	Checks    []string     `json:"checks"`
	Outside   int          `json:"outside_hosts_with_a_rule"`
	Variables []string     `json:"variables_without_a_value"`
	Assumed   []assumedDoc `json:"assumed"`
	// NotAdded is what the file does not have as a service, and why. Total is all of
	// them, and Names the first ones.
	NotAdded []notAddedDoc `json:"not_added_as_services"`
	Next     []string      `json:"next"`
}

type notAddedDoc struct {
	Why   string   `json:"why"`
	Total int      `json:"total"`
	Names []string `json:"names"`
}

const (
	maxSetUpAnswers = 20
	maxSetUpNames   = 60
)

// newSetUpTool builds set_up_project.
func newSetUpTool(p *Project, setUp setUpProject) *Tool {
	return &Tool{
		Name: "set_up_project", Title: "Set up this project",
		// It writes new files. It cannot replace antifailure.yaml.
		ReadOnly: false,
		Description: "Set up Antifailure in a repository that has no antifailure.yaml. It reads " +
			"the repository and writes the file: the services, the project's own tests, the " +
			"migration command and the network rules. It says what it guessed, so that you can " +
			"correct the file. It never replaces an existing antifailure.yaml, never runs code " +
			"from the repository, never connects to a database and never returns the value of a " +
			"variable. It takes a few seconds. Use it once, then edit the file, then call " +
			"check_change.",
		Input: &Schema{Type: "object", Properties: map[string]*Schema{
			"project_id": {
				Type: "string", MaxLength: 200, MinLength: 1,
				Description: "Optional. The name of this checkout's folder, if you want this call " +
					"refused when the server runs somewhere else.",
			},
			"answers": {
				Type: "array", MaxItems: maxSetUpAnswers,
				Items: &Schema{Type: "string", MinLength: 3, MaxLength: 300,
					Pattern:     `[A-Za-z0-9_./-]+=[^\x00-\x1f]*`,
					Description: "One answer as id=value."},
				Description: "Optional. Answers to questions this tool asked in an earlier call, " +
					"each as id=value. Leave it out the first time.",
			},
		}},
		Handler: func(ctx context.Context, _ *Call, args map[string]any) (any, *Fault) {
			if fault := p.settingUpHere(args); fault != nil {
				return nil, fault
			}
			if setUp == nil {
				return nil, faultf(FaultUnsupported,
					"NOT AVAILABLE. This build cannot set up a project through this server, and "+
						"nothing was written. Run 'af init' in a terminal.")
			}
			given, fault := setUpAnswers(args)
			if fault != nil {
				return nil, fault
			}
			out, err := setUp(ctx, given)
			if err != nil {
				return nil, setUpFault(err)
			}
			return describeSetUp(out), nil
		},
	}
}

// settingUpHere refuses to write anywhere but a checkout with no manifest.
func (p *Project) settingUpHere(args map[string]any) *Fault {
	folder := filepath.Base(p.Root)
	runsIn := "in another folder"
	if name := shownName(folder); name != "" {
		runsIn = fmt.Sprintf("in the folder %q", name)
	}
	if asserted, given := args["project_id"].(string); given && asserted != p.ID && (p.ID != "" || asserted != folder) {
		return fieldFault(FaultProjectMismatch, "project_id",
			"This server runs %s. Nothing was written. Leave project_id out, or "+
				"start a server in the repository you mean.", runsIn)
	}
	// The disk is read again. The file can have been written since the server
	// started.
	if path, err := manifest.Find(p.Root); err == nil {
		return faultf(FaultAlreadySetUp,
			"This project already has %s, and it was not changed. Edit that file to change the "+
				"setup, or call check_change.", manifestPlace(p.Root, path))
	}
	if !insideRepository(p.Root) {
		return faultf(FaultNotSetUp,
			"This server runs in a folder that is not a git repository, so nothing was written. "+
				"Start it in the checkout, or pass the checkout's path with -C before mcp.")
	}
	return nil
}

func manifestPlace(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil {
		return filepath.ToSlash(rel)
	}
	return manifest.FileName
}

func insideRepository(dir string) bool {
	for {
		// A worktree has a file here, so any kind of entry counts.
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func setUpAnswers(args map[string]any) (map[string]string, *Fault) {
	list, fault := stringList(args, "answers")
	if fault != nil {
		return nil, fault
	}
	out := map[string]string{}
	for _, a := range list {
		id, value, _ := strings.Cut(a, "=")
		out[id] = value
	}
	return out, nil
}

// SetUpQuestion is the error for a question that has no safe default. Its fields
// come from the repository.
type SetUpQuestion struct {
	ID      string
	Options []string
}

func (q *SetUpQuestion) Error() string { return "set up needs an answer to " + q.ID }

var (
	questionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_./-]{1,120}$`)
	optionPattern     = regexp.MustCompile(`^[A-Za-z0-9_.:/-]{1,100}$`)
)

// asks is the question in fixed words. The prompt that af init prints quotes the
// repository, so it is not repeated.
func (q *SetUpQuestion) asks() string {
	last := q.ID[strings.LastIndex(q.ID, ".")+1:]
	switch {
	case strings.HasPrefix(q.ID, "migration.") && last == "service":
		return "Which service runs the migrations?"
	case last == "command":
		return "Which command starts this service?"
	case last == "port":
		return "Which port does this service listen on?"
	case last == "context":
		return "Which folder is this service built from?"
	case last == "target":
		return "Which web service does this schedule call?"
	case strings.HasPrefix(q.ID, "database."):
		return "Is Postgres the database of this application?"
	}
	return "Run 'af init' in a terminal to read the question."
}

// setUpFault keeps a question apart from a failure, because the caller can
// answer the first one.
func setUpFault(err error) *Fault {
	var q *SetUpQuestion
	if errors.As(err, &q) {
		id := matching(questionIDPattern, q.ID)
		if id == "" {
			return &Fault{Code: FaultNeedsAnswer, wrapped: err, withoutCause: true,
				Detail: "Nothing was written, because one question has no safe default. Ask the person to run 'af init' in a terminal."}
		}
		detail := "Nothing was written, because one question has no safe default. " + q.asks()
		var options []string
		for _, o := range q.Options {
			if o = matching(optionPattern, o); o != "" && len(options) < 20 {
				options = append(options, o)
			}
		}
		if len(options) > 0 {
			detail += " One of: " + strings.Join(options, ", ") + "."
		}
		return &Fault{Code: FaultNeedsAnswer, Field: "answers", Retryable: true, wrapped: err, withoutCause: true,
			Detail: detail + ` Call set_up_project again with answers set to ["` + id +
				`=<your answer>"]. Ask the person if you do not know.`}
	}
	if isCoded(err, aferrors.AFMAN007) {
		return faultf(FaultAlreadySetUp, "This project already has antifailure.yaml, and it was not changed.")
	}
	return &Fault{Code: FaultSafetyUnavailable, wrapped: err, withoutCause: true,
		Detail: "The project could not be set up. " + causeWithoutValues(err).sentences()}
}

func describeSetUp(o SetUpOutcome) setUpDoc {
	doc := setUpDoc{
		Kind: "project_set_up", ProjectID: shownName(o.Project), Outside: o.Outside,
		Written: safeNames(o.Written), Services: safeNames(o.Services),
		Checks: safeNames(o.Checks), Variables: safeNames(o.Variables), Assumed: []assumedDoc{},
	}
	ids := make([]string, 0, len(o.Assumed))
	for id := range o.Assumed {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		about := matching(questionIDPattern, id)
		if about == "" {
			about = withheldName
		}
		// A guess can quote a command from the repository. The file has it.
		value := matching(optionPattern, o.Assumed[id])
		if value == "" {
			value = "a guess: read it in antifailure.yaml"
		}
		doc.Assumed = append(doc.Assumed, assumedDoc{About: about, Value: value})
	}
	doc.Summary = "antifailure.yaml was written. Read it and correct what is wrong before the first check."
	if o.Partial {
		doc.Summary += " The repository was too large to read in the time allowed, so parts of it are missing."
	}
	doc.Next = []string{"Open antifailure.yaml and check every item in assumed."}
	doc.NotAdded = notAdded(o.LeftOut)
	if n := len(o.LeftOut); n > 0 {
		doc.Summary += fmt.Sprintf(" %d %s found and not added as a service, so nothing tests %s.",
			n, plural(n, "program was", "programs were"), plural(n, "it", "them"))
		doc.Next = append(doc.Next, "Read not_added_as_services. If one of them is part of the application, "+
			"add it under services in antifailure.yaml.")
	}
	if o.Database {
		doc.Next = append(doc.Next, "Ask the person where the production data comes from. Until "+
			"database.source_url_env names a variable that holds it, checks run on a database with no production data.")
	}
	doc.Next = append(doc.Next,
		"Never write a password or a key into antifailure.yaml. It is committed.",
		"Call check_change.")
	return doc
}

// notAdded groups what was left out by the reason, in the order it was found.
func notAdded(left []SetUpLeftOut) []notAddedDoc {
	const shown = 10
	out := []notAddedDoc{}
	at := map[string]int{}
	for _, l := range left {
		i, seen := at[l.Why]
		if !seen {
			i = len(out)
			at[l.Why] = i
			out = append(out, notAddedDoc{Why: l.Why, Names: []string{}})
		}
		out[i].Total++
		if len(out[i].Names) < shown {
			out[i].Names = append(out[i].Names, safeNames([]string{l.Name})...)
		}
	}
	return out
}

// safeNames repeats the names and paths that look like one.
func safeNames(in []string) []string {
	out := []string{}
	for i, s := range in {
		if i == maxSetUpNames {
			break
		}
		name := matching(optionPattern, s)
		if name == "" {
			name = withheldName
		}
		out = append(out, name)
	}
	return out
}
