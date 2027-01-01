package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/golden"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// A golden is the masked, verified copy of production every environment
// branches from, and it is the one thing in this product whose absence stops
// everything else.
//
// So the two questions worth exposing are "is there one this project can
// branch, and is it stale" and "make me one". They are separate tools because
// the first is free and the second takes minutes and, for a refresh, is the
// only place in the whole product where unmasked data is read.

// readGoldens returns the versions the provider is holding and the provenance
// string that identifies this project's own.
//
// Both, because a golden pool is shared: on a local daemon it holds every
// project on the machine, and a listing that does not say whose is what made
// an unbranchable golden look like a usable one.
type readGoldens func(ctx context.Context) (versions []provider.GoldenVersion, mine string, err error)

// readPublishedGoldens lists what this project publishes to its store, with
// the store's name. An empty name means this project publishes nowhere, which
// is not a failure.
type readPublishedGoldens func(ctx context.Context) (objects []golden.Object, store string, err error)

// readGoldenPolicy reads the lifecycle settings out of the manifest.
type readGoldenPolicy func() (env.GoldenPolicy, error)

// destroyGolden removes one version. The provider refuses a version something
// is still branched from, which is the refusal that matters and the only place
// that knows.
type destroyGolden func(ctx context.Context, version string) error

// goldenOutcome is the result of a refresh, a pull or a verify, in one shape.
//
// One shape because the three answer the same question, which is whether this
// project now has a golden it may branch, and a caller polling one run should
// not have to know which of the three it submitted to read the answer.
type goldenOutcome struct {
	// Action is refresh, pull or verify.
	Action string
	// Version is the version this project may now branch, empty when the
	// operation produced none.
	Version string
	// From is the version identifier in the store, for a pull. A pulled
	// golden gets a NEW identifier on this machine, because an identifier
	// carries the time it was made and the copy here was made now.
	From string
	// Verified records whether the provider allows this version.
	Verified bool
	Report   verify.Report
	// Rows and Tables are what a refresh masked.
	Rows   int64
	Tables int
	// Bytes is what a pull transferred.
	Bytes int64
	// Published names the store a refresh copied to, empty when this project
	// publishes nowhere.
	Published string
	// PublishError is why the copy that was made is not in the store.
	PublishError string
	Duration     time.Duration
}

// prepareGolden runs one of the three long operations.
type prepareGolden func(ctx context.Context, action, version string) (goldenOutcome, error)

// goldenVersionSchema is the shared declaration of a version identifier.
//
// The pattern is the shape the engine mints, gv_ followed by a timestamp and a
// hash, so a path, a branch name or a wildcard is refused before it reaches a
// provider.
//
// Twenty is the ceiling on the timestamp and it is load bearing rather than
// generous. provider.NewGoldenVersionID writes the timestamp to the
// microsecond, which is exactly twenty digits, because at one second two
// refreshes inside the same second were handed one identifier. A wider
// timestamp would be minted by the engine and refused by this server, so
// pkg/provider has a test that fails if it ever leaves this range.
func goldenVersionSchema(purpose string) *Schema {
	return &Schema{
		Type: "string", MaxLength: 96, MinLength: 4, Pattern: `([A-Za-z0-9_-]{1,40}\.)?gv_[0-9]{8,20}_[0-9a-f]{4,32}`,
		Description: purpose + " Use a version from inspect_goldens, such as " +
			"gv_20260830044013125431_74234e98. Wildcards do not work.",
	}
}

// ---------------------------------------------------------------------------
// inspect_goldens
// ---------------------------------------------------------------------------

type goldensResult struct {
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
	// Branchable is the newest verified version this project may branch, empty
	// when there is none. It is the field a caller reads to answer "can af up
	// work at all", so it is stated rather than left to be derived.
	Branchable string             `json:"branchable_version,omitempty"`
	Versions   []goldenVersionDoc `json:"versions"`
	Total      int                `json:"total"`
	Shown      int                `json:"shown"`
	Truncated  bool               `json:"truncated"`
	// Published is what this project's store holds, which is what another
	// machine would pull rather than refresh.
	Published      []publishedGoldenDoc `json:"published,omitempty"`
	PublishedStore string               `json:"published_store,omitempty"`
	// PublishedUnavailable says the store could not be listed, which is
	// different from a store with nothing in it and is never reported as one.
	PublishedUnavailable string           `json:"published_unavailable,omitempty"`
	Policy               *goldenPolicyDoc `json:"policy,omitempty"`
	Note                 string           `json:"note,omitempty"`
}

type goldenVersionDoc struct {
	emptyScan string

	Version   string  `json:"version"`
	Verified  bool    `json:"verified"`
	CreatedAt string  `json:"created_at,omitempty"`
	AgeHours  float64 `json:"age_hours,omitempty"`
	SizeBytes int64   `json:"size_bytes,omitempty"`
	// RulesRecorded says whether the masking rules that produced this version
	// were recorded. False means what is unknown is whether the rules have
	// changed since, which is the one thing somebody reads this column for.
	RulesRecorded bool `json:"masking_rules_recorded"`
	// Mine says whether this project may branch it. A version made for
	// another project is refused by the engine rather than branched.
	Mine bool `json:"branchable_by_this_project"`
	// FromOlderAF says that an earlier version of af made it for this project, so it
	// can hold names and is not used any more.
	FromOlderAF bool `json:"made_by_an_older_af,omitempty"`
	// CopiedUnchanged is how many columns masking left exactly as production
	// had them because no rule covered them, and UnruledColumns names them,
	// both read from the version's own attestation. A verified golden with
	// 145 of these is a different thing from one with none, and this listing
	// said verified about both.
	CopiedUnchanged int      `json:"columns_copied_unchanged_with_no_rule"`
	UnruledColumns  []string `json:"unruled_columns,omitempty"`
	// UnreadColumns is how many columns the scan could not read by type.
	UnreadColumns int `json:"columns_not_readable_by_the_scanner"`
	// Attested says whether those counts were read from an attestation at
	// all. False on a version made before the attestation carried them.
	Attested bool `json:"attestation_carries_counts"`
}

type publishedGoldenDoc struct {
	Name     string `json:"name"`
	SizeByte int64  `json:"size_bytes"`
	Modified string `json:"modified,omitempty"`
}

type goldenPolicyDoc struct {
	// Retain is how many of the newest to keep, from database.golden.retain.
	Retain int `json:"retain"`
	// MaxAgeHours is how old a golden may be before it is considered stale.
	MaxAgeHours float64 `json:"max_age_hours,omitempty"`
	// Schedule is when a refresh is due, in the manifest's own words.
	Schedule string `json:"refresh_schedule,omitempty"`
	// NextRefresh is when the schedule next fires after the newest version.
	NextRefresh string `json:"next_scheduled_refresh,omitempty"`
	// Stale reports that the newest version this project can branch is older
	// than max_age.
	Stale bool `json:"newest_is_stale"`
}

// maxGoldensReported bounds the listing, which grows with the machine.
const maxGoldensReported = 40

func newInspectGoldensTool(
	p *Project, read readGoldens, published readPublishedGoldens, policy readGoldenPolicy,
) *Tool {
	return &Tool{
		Name:     "inspect_goldens",
		Title:    "See which database copies you can use",
		ReadOnly: true,
		Description: "List the copies of your production database that this machine can see. " +
			"App copies can use an approved database copy even if it had nothing to scan. " +
			"The list shows which copies you can use, how old the newest is, and " +
			"what is in the project's shared store. Call it when an app copy will not " +
			"start, when a test is refused because there is no safe database copy, or " +
			"before you refresh one. A copy that failed the scan, or that belongs to " +
			"another project, is listed but cannot be used. It changes nothing.",
		Input: &Schema{
			Type:     "object",
			Required: []string{"project_id"},
			Properties: map[string]*Schema{
				"project_id": projectIDSchema(),
				"include_published": {
					Type: "boolean",
					Description: "Optional, default true. Also list the database copies in " +
						"the project's shared store, which needs a network call. Set it " +
						"to false to list only the ones on this machine.",
				},
			},
		},
		Handler: func(ctx context.Context, _ *Call, args map[string]any) (any, *Fault) {
			if fault := p.checkAssertion(args); fault != nil {
				return nil, fault
			}
			return inspectGoldens(ctx, read, published, policy, args)
		},
	}
}

func inspectGoldens(
	ctx context.Context, read readGoldens, published readPublishedGoldens,
	policy readGoldenPolicy, args map[string]any,
) (any, *Fault) {
	versions, mine, err := read(ctx)
	if err != nil {
		return nil, &Fault{
			Code: FaultSafetyUnavailable,
			Detail: "The database copies could not be listed, so this says nothing about " +
				"which one an app copy can start from. This server has to reach the " +
				"database provider for that.",
			Retryable: true, wrapped: err,
		}
	}

	out := goldensResult{Kind: "golden_inventory", Versions: []goldenVersionDoc{}}
	docs, branchable, newest := describeGoldens(versions, mine)
	out.Total = len(docs)
	if len(docs) > maxGoldensReported {
		out.Truncated = true
		out.Note = fmt.Sprintf(
			"%d database copies exist and the %d newest are shown, newest first. The ones "+
				"left out are older than the last one here.", len(docs), maxGoldensReported)
		docs = docs[:maxGoldensReported]
	}
	out.Versions, out.Shown, out.Branchable = docs, len(docs), branchable

	if p, err := policy(); err == nil {
		doc := describeGoldenPolicy(p, newest)
		out.Policy = &doc
	}

	includePublished := true
	if raw, ok := args["include_published"].(bool); ok {
		includePublished = raw
	}
	if includePublished {
		objects, store, err := published(ctx)
		switch {
		case err != nil:
			// Named as unavailable rather than left empty. An empty list and
			// an unreachable store look identical and mean opposite things,
			// and reporting the second as the first is how "nothing has been
			// published" gets said about a store nobody could read.
			out.PublishedUnavailable = withCause("This project's shared store could not be "+
				"listed, so nothing here says whether a database copy is published.", err)
		case store != "":
			out.PublishedStore = store
			out.Published = describePublished(objects)
		}
	}
	out.Summary = goldensSummary(out, len(versions))
	return out, nil
}

func describeGoldens(
	versions []provider.GoldenVersion, mine string,
) (docs []goldenVersionDoc, branchable string, newest time.Time) {
	sorted := append([]provider.GoldenVersion(nil), versions...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].CreatedAt.Equal(sorted[j].CreatedAt) {
			return sorted[i].CreatedAt.After(sorted[j].CreatedAt)
		}
		return sorted[i].ID > sorted[j].ID
	})

	docs = make([]goldenVersionDoc, 0, len(sorted))
	for _, v := range sorted {
		id, _ := safeIdentifier(v.ID)
		// Mine is an exact comparison against the provenance this project
		// computes, not a prefix. Two unrelated projects that declare no
		// masking rules hash their rules to the same value, so provenance is
		// the only field that can answer this, and an empty one means the
		// version predates the field and the engine refuses to branch it
		// rather than guessing.
		isMine := v.Provenance != "" && v.Provenance == mine
		doc := goldenVersionDoc{
			Version: id, Verified: v.Verified, SizeBytes: v.SizeBytes,
			RulesRecorded: v.RulesHash != "", Mine: isMine, FromOlderAF: v.FromOlderAF,
		}
		if !v.CreatedAt.IsZero() {
			doc.CreatedAt = v.CreatedAt.UTC().Format(time.RFC3339)
			doc.AgeHours = time.Since(v.CreatedAt).Hours()
		}
		if att, ok := verify.ParseAttestation(v.Attestation); ok {
			doc.emptyScan = att.Report.NothingToScan()
			if att.Report.CoverageRecorded() {
				doc.Attested = true
				doc.CopiedUnchanged = len(att.Report.Unruled)
				doc.UnreadColumns = len(att.Report.Unread)
				doc.UnruledColumns = boundIdentifiers(att.Report.Unruled, maxUnclassifiedColumns)
			}
		}
		if branchable == "" && isMine && v.Verified {
			branchable = id
			newest = v.CreatedAt
		}
		docs = append(docs, doc)
	}
	return docs, branchable, newest
}

func describePublished(objects []golden.Object) []publishedGoldenDoc {
	sort.SliceStable(objects, func(i, j int) bool {
		return objects[i].Modified.After(objects[j].Modified)
	})
	out := make([]publishedGoldenDoc, 0, len(objects))
	for i, o := range objects {
		if i >= maxGoldensReported {
			break
		}
		doc := publishedGoldenDoc{SizeByte: o.Size}
		doc.Name, _ = safeIdentifier(o.Name)
		if !o.Modified.IsZero() {
			doc.Modified = o.Modified.UTC().Format(time.RFC3339)
		}
		out = append(out, doc)
	}
	return out
}

func describeGoldenPolicy(p env.GoldenPolicy, newest time.Time) goldenPolicyDoc {
	doc := goldenPolicyDoc{Retain: p.Retain}
	if p.MaxAge > 0 {
		doc.MaxAgeHours = p.MaxAge.Hours()
		if !newest.IsZero() && time.Since(newest) > p.MaxAge {
			doc.Stale = true
		}
	}
	if !p.Schedule.Zero() {
		doc.Schedule = safeText(p.Schedule.String(), 100)
		if !newest.IsZero() {
			if next := p.Schedule.Next(newest); !next.IsZero() {
				doc.NextRefresh = next.UTC().Format(time.RFC3339)
			}
		}
	}
	return doc
}

func goldensSummary(out goldensResult, total int) string {
	if total == 0 {
		return "There is no database copy. If the app needs Postgres, make a database copy " +
			"with prepare_golden, or use it to download " +
			"one that this project already published."
	}
	mine, verified := 0, 0
	var emptyScan string
	for _, v := range out.Versions {
		if v.Version == out.Branchable {
			emptyScan = v.emptyScan
		}
		if v.Mine {
			mine++
			if v.Verified {
				verified++
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d %s here, %d made for this project and %d of those available to use. ",
		total, plural(total, "database copy is", "database copies are"), mine, verified)
	switch out.Branchable {
	case "":
		b.WriteString("NONE of them can be used by this project. A " +
			"copy must belong to this project and be approved for use. Make a database copy with prepare_golden. ")
	default:
		fmt.Fprintf(&b, "The newest copy this project can use is %s. ", out.Branchable)
		if emptyScan != "" {
			b.WriteString(emptyScan + " ")
		}
	}
	if out.Policy != nil && out.Policy.Stale {
		fmt.Fprintf(&b, "It is older than the %.0f hours that this project allows, so an app "+
			"copy made from it can be behind production. ",
			out.Policy.MaxAgeHours)
	}
	if out.PublishedUnavailable != "" {
		b.WriteString("The shared store could not be read, so this says nothing about what " +
			"other machines could download.")
	}
	return strings.TrimSpace(b.String())
}

// ---------------------------------------------------------------------------
// prepare_golden
// ---------------------------------------------------------------------------

func newPrepareGoldenTool(p *Project, eng *Engine, run prepareGolden) *Tool {
	return &Tool{
		Name:  "prepare_golden",
		Title: "Make or check a safe database copy",
		// Not read only: it creates a version, and a refresh reads production.
		// Not destructive: nothing existing is removed by any of the three.
		ReadOnly: false,
		Description: "Get a safe database copy (golden): a copy of your production database " +
			"with personal details replaced, which passed a scan for personal data. App " +
			"copies are made from it. pull downloads one this project already published " +
			"and scans it here. Use pull on most machines. refresh READS PRODUCTION, " +
			"replaces personal details, scans the copy for personal data, and publishes " +
			"it only if the scan passes. It needs the production credential, so run it " +
			"only on the machine that has it. verify scans an existing database copy " +
			"again. Use verify after you change the masking rules, which say how each " +
			"column is replaced. The scan can never be skipped, and a copy that fails it " +
			"is never published. It takes minutes, so it returns a run_id at once. Poll " +
			"it with get_rehearsal_run. INCONCLUSIVE means it did not finish, so it says " +
			"nothing about the copy.",
		Input: &Schema{
			Type:     "object",
			Required: []string{"project_id", "action"},
			Properties: map[string]*Schema{
				"project_id":      projectIDSchema(),
				"idempotency_key": idempotencyKeySchema(),
				"action": {
					Type: "string",
					Enum: []string{"pull", "refresh", "verify"},
					Description: "What to do. pull: download a published copy and scan it " +
						"here. Prefer this. refresh: read production, replace personal " +
						"details, scan the result and publish it if it passes. This is " +
						"slow and needs the production credential. verify: scan an " +
						"existing copy again. It needs version.",
				},
				"version": goldenVersionSchema(
					"Required for verify. Optional for pull, which takes the newest published " +
						"version without it. Ignored by refresh."),
			},
		},
		Handler: func(_ context.Context, call *Call, args map[string]any) (any, *Fault) {
			if fault := p.checkAssertion(args); fault != nil {
				return nil, fault
			}
			action, _ := args["action"].(string)
			version, _ := args["version"].(string)
			if action == "verify" && version == "" {
				// Refused at submission rather than minutes later inside the
				// run, and refused here rather than in the schema because a
				// field required by only one value of another cannot be
				// expressed in the published document.
				return nil, fieldFault(FaultInvalidArgument, "version",
					"This field is required when action is verify, because verify scans one "+
						"existing copy again. inspect_goldens lists the versions that "+
						"exist.")
			}
			if action == "refresh" && version != "" {
				return nil, fieldFault(FaultInvalidArgument, "version",
					"A refresh makes a new version, so it takes no existing one. Use verify "+
						"to scan a version that already exists.")
			}

			return eng.Submit(call, "prepare_golden", args,
				func(ctx context.Context, runID string) (string, *ResultBody, *Fault) {
					return runPrepareGolden(ctx, eng, run, runID, action, version)
				})
		},
	}
}

func runPrepareGolden(
	ctx context.Context, eng *Engine, run prepareGolden, runID, action, version string,
) (string, *ResultBody, *Fault) {
	if eng.Cancelled(ctx, runID) {
		return "", nil, faultf(FaultRunNotCancellable, "This run was cancelled before it started.")
	}
	eng.Phase(ctx, runID, goldenPhase(action))

	outcome, err := run(ctx, action, version)
	if err != nil {
		// A refresh that produced an unverified copy is a REFUSAL and not a
		// crash, and it is the outcome this whole subsystem exists to
		// produce: the copy was not published, so nothing can branch it. It
		// is reported as a finished run with a FAIL verdict rather than as a
		// failed run, because it is evidence about the masking rules.
		if outcome.Version != "" || len(outcome.Report.Findings) > 0 {
			body := goldenBody(outcome)
			return report.VerdictFail, body, nil
		}
		return "", nil, &Fault{
			Code: FaultSafetyUnavailable,
			Detail: "This could not be done, so it says nothing about whether a safe database " +
				"copy is available. refresh needs the production credential and a " +
				"database provider. pull needs a shared store in antifailure.yaml. verify " +
				"needs a version that exists.",
			Retryable: true, wrapped: err,
		}
	}

	eng.Phase(ctx, runID, "reading the result of the scan")
	body := goldenBody(outcome)
	if outcome.Verified {
		return report.VerdictPass, body, nil
	}
	return report.VerdictFail, body, nil
}

func goldenPhase(action string) string {
	switch action {
	case "refresh":
		return "copying production, replacing personal details, and scanning the copy"
	case "pull":
		return "downloading the published copy and scanning what arrived"
	default:
		return "making a temporary database from the copy and scanning it"
	}
}

// goldenDoc is the golden specific evidence in a result.
type goldenDoc struct {
	Action   string `json:"action"`
	Version  string `json:"version,omitempty"`
	From     string `json:"pulled_from_version,omitempty"`
	Verified bool   `json:"verified"`
	// An approved copy is branchable even when there was nothing to scan.
	Branchable   bool    `json:"branchable"`
	RowsMasked   int64   `json:"rows_masked,omitempty"`
	TablesMasked int     `json:"tables_masked,omitempty"`
	BytesPulled  int64   `json:"bytes_pulled,omitempty"`
	PublishedTo  string  `json:"published_to,omitempty"`
	PublishError string  `json:"publish_error,omitempty"`
	DurationSec  float64 `json:"duration_seconds,omitempty"`
	ScanTables   int     `json:"verification_tables"`
	ScanColumns  int     `json:"verification_columns"`
	ScanRows     int64   `json:"verification_rows_sampled"`
	ScanSample   int     `json:"verification_sample_size"`
	// SkippedColumns is what the scan could not read. A column nobody could
	// read is not a column that passed, and the engine's own Clean() counts
	// it, so it is reported rather than folded into the finding count.
	SkippedColumns int `json:"verification_columns_skipped"`
	// UnreadColumns is what the scan could not read by type, and
	// UnruledColumns is what masking copied unchanged with no rule. Both are
	// what "verified" did not cover, and both travel in the attestation.
	UnreadColumns  int      `json:"verification_columns_not_readable"`
	UnruledColumns int      `json:"columns_copied_unchanged_with_no_rule"`
	Unruled        []string `json:"unruled_columns,omitempty"`
	// ReplacedKeys says for each column with JSON that the app may not be able to read it.
	ReplacedKeys []string `json:"columns_with_replaced_json_keys,omitempty"`
	// Findings are columns that still hold something that looks like real
	// data. The value found is NEVER reproduced: it is by definition the
	// production data this whole subsystem exists to keep out of a copy.
	Findings   []goldenFindingDoc `json:"findings"`
	ValuesNote string             `json:"values_note"`
}

type goldenFindingDoc struct {
	Table    string `json:"table"`
	Column   string `json:"column"`
	Detector string `json:"detector"`
	Rows     int64  `json:"rows"`
	// Keep is for the person to decide on, and not for the agent.
	Keep string `json:"first_rule_if_the_person_wants_to_keep_it,omitempty"`
}

// boundIdentifiers passes at most limit names through safeIdentifier.
func boundIdentifiers(names []string, limit int) []string {
	out := make([]string, 0, len(names))
	for i, name := range names {
		if i >= limit {
			break
		}
		safe, _ := safeIdentifier(name)
		out = append(out, safe)
	}
	return out
}

func goldenBody(outcome goldenOutcome) *ResultBody {
	doc := goldenDoc{
		Action: outcome.Action, Verified: outcome.Verified, Branchable: outcome.Verified,
		RowsMasked: outcome.Rows, TablesMasked: outcome.Tables, BytesPulled: outcome.Bytes,
		ScanTables: outcome.Report.Tables, ScanColumns: outcome.Report.Columns,
		ScanRows: outcome.Report.RowsSampled, ScanSample: outcome.Report.SampleSize,
		SkippedColumns: len(outcome.Report.Skipped),
		UnreadColumns:  len(outcome.Report.Unread),
		UnruledColumns: len(outcome.Report.Unruled),
		Unruled:        boundIdentifiers(outcome.Report.Unruled, maxUnclassifiedColumns),
		Findings:       []goldenFindingDoc{},
		ValuesNote: "This result never shows the values that the scan found, because they can " +
			"be real personal data from production. Run af golden verify on that machine " +
			"to read about them.",
	}
	doc.Version, _ = safeIdentifier(outcome.Version)
	if outcome.Version == "" {
		doc.Version = ""
	}
	doc.From, _ = safeIdentifier(outcome.From)
	if outcome.From == "" {
		doc.From = ""
	}
	if outcome.Published != "" {
		doc.PublishedTo = safeText(outcome.Published, 200)
	}
	doc.PublishError = safeText(outcome.PublishError, 600)
	if outcome.Duration > 0 {
		doc.DurationSec = outcome.Duration.Seconds()
	}
	for i, r := range outcome.Report.ReplacedKeys {
		if i >= maxFindings {
			break
		}
		// Schema, table and column, each of which can be as long as a name may be.
		parts := strings.Split(r.Column, ".")
		if slices.Contains(boundIdentifiers(parts, len(parts)), withheldName) {
			// The line holds the same name.
			r.Column, r.Keep = withheldName, "keep_keys: true"
		}
		doc.ReplacedKeys = append(doc.ReplacedKeys, safeProse(r.String(), 900))
	}
	for i, f := range outcome.Report.Findings {
		if i >= maxFindings {
			break
		}
		table, _ := safeIdentifier(f.Schema + "." + f.Table)
		column, named := safeIdentifier(f.Column)
		if table == withheldName || !named {
			f.Keep = ""
		}
		detector, _ := safeIdentifier(f.Detector)
		doc.Findings = append(doc.Findings, goldenFindingDoc{
			Table: table, Column: column, Detector: detector, Rows: int64(f.Rows), Keep: f.Keep,
		})
	}

	zero := 0.0
	body := &ResultBody{
		Detail: doc,
		Metrics: []Metric{
			{
				Name: "unmasked_columns_found", Value: float64(len(outcome.Report.Findings)),
				Unit: "columns", Threshold: &zero, Breached: len(outcome.Report.Findings) > 0,
			},
			{
				Name: "columns_not_readable", Value: float64(len(outcome.Report.Skipped)),
				Unit: "columns", Threshold: &zero, Breached: len(outcome.Report.Skipped) > 0,
			},
			{Name: "columns_scanned", Value: float64(outcome.Report.Columns), Unit: "columns"},
			{Name: "rows_sampled", Value: float64(outcome.Report.RowsSampled), Unit: "rows"},
		},
		Evidence: []Evidence{{
			URI: "af://golden", Kind: "command",
			Note: "Run af golden list on that machine for the full list, and af golden verify " +
				"for what the scan found, which this result leaves out.",
		}},
	}
	body.Metrics = boundMetrics(body.Metrics)
	body.Summary = goldenSummary(outcome, doc)
	return body
}

func goldenSummary(outcome goldenOutcome, doc goldenDoc) string {
	var b strings.Builder
	switch outcome.Action {
	case "refresh":
		fmt.Fprintf(&b, "Replaced personal details in %d rows across %d "+
			"tables. ",
			outcome.Rows, outcome.Tables)
	case "pull":
		fmt.Fprintf(&b, "Downloaded %s to this machine as %s. ",
			orNotRecorded(doc.From), orNotRecorded(doc.Version))
	default:
		fmt.Fprintf(&b, "Scanned %s again in a temporary database. ",
			orNotRecorded(doc.Version))
	}
	empty := outcome.Report.NothingToScan()
	if outcome.Verified && empty != "" {
		b.WriteString(empty + " App copies can still use this database copy. ")
	} else {
		fmt.Fprintf(&b, "The scan for personal data read %d columns across %d tables, from a "+
			"sample of %d rows. ",
			outcome.Report.Columns, outcome.Report.Tables, outcome.Report.RowsSampled)
	}

	switch {
	case len(outcome.Report.Findings) > 0:
		fmt.Fprintf(&b, "It found %d %s that still hold something that looks like real "+
			"personal data. So this copy is NOT safe, it was NOT published and no app "+
			"copy can use it. Add a masking rule for each column named below and run this "+
			"again. ",
			len(outcome.Report.Findings),
			plural(len(outcome.Report.Findings), "column", "columns"))
	case len(outcome.Report.Skipped) > 0:
		fmt.Fprintf(&b, "It could not read %d %s. A column that nobody could read did not "+
			"pass, so no app copy can use this copy. ",
			len(outcome.Report.Skipped),
			plural(len(outcome.Report.Skipped), "column", "columns"))
	case outcome.Verified:
		if empty == "" {
			fmt.Fprintf(&b, "The scan found nothing that looks like real personal data, so %s "+
				"passed and app copies of this project can be made from it. ", orNotRecorded(doc.Version))
		}
		fmt.Fprintf(&b, "%d %s copied unchanged because no masking rule covers them, and the "+
			"scan could not read the type of %d %s. ",
			len(outcome.Report.Unruled), plural(len(outcome.Report.Unruled), "column", "columns"),
			len(outcome.Report.Unread), plural(len(outcome.Report.Unread), "column", "columns"))
		if n := len(outcome.Report.ReplacedKeys); n > 0 {
			fmt.Fprintf(&b, "%d %s JSON whose keys were replaced, so the app may not be able to "+
				"read them. columns_with_replaced_json_keys says what to do. ", n, plural(n, "column holds", "columns hold"))
		}
	default:
		b.WriteString("It did not pass, so this copy is not published and no app copy can use " +
			"it. ")
	}
	if outcome.Published != "" {
		b.WriteString("It was published to the store in published_to, so other machines can " +
			"download it and do not have to read production.")
	} else if doc.PublishError != "" {
		b.WriteString("It was NOT published to the store, so other machines cannot download it. " +
			"publish_error says why.")
	}
	return strings.TrimSpace(b.String())
}

// ---------------------------------------------------------------------------
// remove_old_goldens
// ---------------------------------------------------------------------------

type goldenSweepResult struct {
	Kind     string `json:"kind"`
	Planned  bool   `json:"planned_only"`
	Summary  string `json:"summary"`
	Keep     int    `json:"keep"`
	KeepFrom string `json:"keep_from"`
	// OtherProjects is how many versions on this machine belong to another
	// project and were not considered at all.
	OtherProjects int                 `json:"other_projects_left_alone"`
	Decisions     []goldenDecisionDoc `json:"versions"`
	Removed       int                 `json:"removed"`
	Refused       int                 `json:"refused"`
	ConfirmWith   []string            `json:"confirm_with,omitempty"`
	Note          string              `json:"note,omitempty"`
	// NotLookedAt names the datastores that did not answer.
	NotLookedAt []string `json:"not_looked_at,omitempty"`
}

type goldenDecisionDoc struct {
	Version string `json:"version"`
	// Outcome is would-remove, keep, removed or refused.
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

func newRemoveOldGoldensTool(
	p *Project, read readGoldens, policy readGoldenPolicy, destroy destroyGolden,
) *Tool {
	return &Tool{
		Name:  "remove_old_goldens",
		Title: "Delete old database copies",
		// Not read only and genuinely destructive: a removed golden is gone,
		// and a refresh to make another one reads production.
		ReadOnly:    false,
		Destructive: true,
		Description: "PERMANENTLY DELETES old copies of your production database (goldens) " +
			"and keeps the newest. Making another one means reading production again. " +
			"Call it first with no confirmation. It then only lists what it would delete " +
			"and what it would keep, and changes nothing. To delete, call it again with " +
			"confirm_versions naming every version it marked would-remove. If the list " +
			"has changed since, the call is refused. It never deletes the newest copy " +
			"approved for use, or one that an app copy is using. It " +
			"never touches another project's copies. There is no wildcard.",
		Input: &Schema{
			Type:     "object",
			Required: []string{"project_id"},
			Properties: map[string]*Schema{
				"project_id": projectIDSchema(),
				"keep": {
					Type: "integer", HasMin: true, Minimum: 1, HasMax: true, Maximum: 100,
					Description: "Optional. How many of the newest database copies to keep, " +
						"for this call only. Leave it out to use database.golden.retain " +
						"from antifailure.yaml.",
				},
				"confirm_versions": {
					Type: "array", MaxItems: 100,
					Description: "The versions to delete, one by one, exactly as the first call returned " +
						"them in confirm_with. Without this, nothing is deleted. There is no " +
						"force option and no wildcard.",
					Items: goldenVersionSchema("One version to delete."),
				},
			},
		},
		Handler: func(ctx context.Context, _ *Call, args map[string]any) (any, *Fault) {
			if fault := p.checkAssertion(args); fault != nil {
				return nil, fault
			}
			return removeOldGoldens(ctx, read, policy, destroy, args)
		},
	}
}

func removeOldGoldens(
	ctx context.Context, read readGoldens, policy readGoldenPolicy,
	destroy destroyGolden, args map[string]any,
) (any, *Fault) {
	confirm, fault := stringList(args, "confirm_versions")
	if fault != nil {
		return nil, fault
	}

	settings, err := policy()
	if err != nil {
		return nil, &Fault{
			Code: FaultSafetyUnavailable,
			Detail: "database.golden.retain, the number of copies to keep, could not be " +
				"read, so nothing was planned.",
			wrapped: err,
		}
	}
	keep, keepFrom := settings.Retain, "database.golden.retain"
	if raw, ok := args["keep"]; ok {
		n, err := toInt(raw)
		if err != nil {
			return nil, fieldFault(FaultInvalidArgument, "keep",
				"This field must be a whole number.")
		}
		keep, keepFrom = n, "the keep argument on this call"
	}

	versions, mine, err := read(ctx)
	var unseen *env.UnseenStores
	if err != nil && !errors.As(err, &unseen) {
		return nil, &Fault{
			Code: FaultSafetyUnavailable,
			Detail: "The database copies could not be listed, so nothing was planned and " +
				"nothing was deleted.",
			Retryable: true, wrapped: err,
		}
	}

	// Only this project's, which is a correctness rule rather than a
	// courtesy. A golden pool is shared, so sweeping every version on the
	// machine would destroy another repository's copies and enforce a
	// retention count across all of them.
	versions, left := golden.LeftByStoppedRuns(versions, settings.OldSeed, time.Now(), false)
	decisions, skipped := golden.SweepProject(versions, mine, keep, false)
	decisions = append(decisions, left...)

	out := goldenSweepResult{
		Kind: "golden_sweep", Keep: keep, KeepFrom: keepFrom,
		OtherProjects: skipped, Decisions: []goldenDecisionDoc{},
	}
	if unseen != nil {
		out.NotLookedAt = unseen.Names
		out.Note = "The copies of these datastores could not be looked at: " + strings.Join(checkedNames(unseen.Names), ", ") + ". "
	}
	var planned []string
	for _, d := range decisions {
		id, ok := safeGoldenID(d.Version.ID)
		doc := goldenDecisionDoc{Version: id, Outcome: "keep", Reason: safeProse(d.Reason, 200)}
		if d.Remove {
			doc.Outcome = "would-remove"
			if ok {
				planned = append(planned, id)
			}
		}
		out.Decisions = append(out.Decisions, doc)
	}
	sort.Strings(planned)

	if len(confirm) == 0 {
		out.Planned = true
		out.ConfirmWith = planned
		switch len(planned) {
		case 0:
			out.Summary = fmt.Sprintf(
				"Nothing would be removed. This project has %d %s and keeps %d, as %s says. "+
					"The newest copy approved for use is never "+
					"removed, whatever that number says.",
				len(decisions), plural(len(decisions), "database copy", "database copies"), keep, keepFrom)
		default:
			out.Summary = fmt.Sprintf(
				"%d of this project's %d database copies would be PERMANENTLY DELETED, "+
					"keeping %d, as %s says. Nothing has been deleted. To replace one, "+
					"production has to be read again. Call again with confirm_versions "+
					"set to exactly the list in confirm_with to carry this out.",
				len(planned), len(decisions), keep, keepFrom)
		}
		if skipped > 0 {
			out.Note += fmt.Sprintf(
				"%d database copies on this machine were made for another project and were "+
					"left alone. This project may not remove them.", skipped)
		}
		return out, nil
	}

	if diff := describeSetDifference(planned, confirm, "version"); diff != "" {
		return nil, fieldFault(FaultInvalidArgument, "confirm_versions",
			"This does not match what would be deleted right now, so nothing was deleted. "+
				"%s Call again with no confirm_versions to see the current plan.", diff)
	}

	byID := make(map[string]int, len(out.Decisions))
	for i, d := range out.Decisions {
		byID[d.Version] = i
	}
	for _, id := range planned {
		i := byID[id]
		if err := destroy(ctx, id); err != nil {
			// Almost always something still branched from it, which is the
			// provider's refusal and the only place that knows. Reported
			// against the version so somebody can tear that environment down.
			out.Decisions[i].Outcome = "refused"
			out.Decisions[i].Detail = safeText(err.Error(), 300)
			out.Refused++
			continue
		}
		out.Decisions[i].Outcome = "removed"
		out.Removed++
	}
	out.Summary = fmt.Sprintf(
		"%d database copies deleted for good and %d refused. A copy is almost always refused "+
			"because an app copy still uses it. Remove that app copy and call this again.",
		out.Removed, out.Refused)
	return out, nil
}

// ---------------------------------------------------------------------------
// the adapters
// ---------------------------------------------------------------------------

// goldens lists the versions the provider holds, with this project's identity.
func (f *orchestratorFactory) goldens(
	ctx context.Context,
) ([]provider.GoldenVersion, string, error) {
	o, err := f.build()
	if err != nil {
		return nil, "", err
	}
	versions, err := o.Goldens(ctx)
	if err != nil {
		return nil, "", err
	}
	mine, err := o.GoldenIdentity()
	if err != nil {
		return nil, "", err
	}
	return versions, mine, nil
}

// safeGoldenID is safeIdentifier for a version that can have a datastore's name in
// front, which together are longer than one name.
func safeGoldenID(id string) (string, bool) {
	store, version, ok := strings.Cut(id, ".")
	if !ok {
		return safeIdentifier(id)
	}
	_, one := safeIdentifier(store)
	_, two := safeIdentifier(version)
	if !one || !two {
		return withheldName, false
	}
	return id, true
}

// goldensToSweep is goldens, with those of the project's datastores.
func (f *orchestratorFactory) goldensToSweep(
	ctx context.Context,
) ([]provider.GoldenVersion, string, error) {
	o, err := f.build()
	if err != nil {
		return nil, "", err
	}
	versions, err := o.GoldensToSweep(ctx)
	var unseen *env.UnseenStores
	if err != nil && !errors.As(err, &unseen) {
		return nil, "", err
	}
	mine, identityErr := o.GoldenIdentity()
	if identityErr != nil {
		return nil, "", identityErr
	}
	return versions, mine, err
}

// publishedGoldens lists what this project's store holds.
func (f *orchestratorFactory) publishedGoldens(
	ctx context.Context,
) ([]golden.Object, string, error) {
	o, err := f.build()
	if err != nil {
		return nil, "", err
	}
	return o.PublishedGoldens(ctx)
}

// goldenPolicy reads the lifecycle settings out of the manifest.
func (f *orchestratorFactory) goldenPolicy() (env.GoldenPolicy, error) {
	o, err := f.build()
	if err != nil {
		return env.GoldenPolicy{}, err
	}
	return o.GoldenPolicy()
}

// destroyGolden removes one version, or reports the provider's refusal.
func (f *orchestratorFactory) destroyGolden(ctx context.Context, version string) error {
	o, err := f.build()
	if err != nil {
		return err
	}
	return o.DestroyGolden(ctx, version)
}

// prepare runs a refresh, a pull or a verify and reports them in one shape.
func (f *orchestratorFactory) prepare(
	ctx context.Context, action, version string,
) (goldenOutcome, error) {
	o, err := f.build()
	if err != nil {
		return goldenOutcome{}, err
	}
	out := goldenOutcome{Action: action}

	switch action {
	case "refresh":
		res, err := o.RefreshGolden(ctx)
		if res != nil {
			out.Version, out.Verified = res.Version, res.Verified
			out.Report, out.Rows, out.Tables = res.Report, res.Rows, res.Tables
			out.Published, out.PublishError, out.Duration = res.Published, res.PublishError, res.Duration
		}
		return out, err

	case "pull":
		res, err := o.PullGolden(ctx, version)
		if res != nil {
			out.Version, out.From = res.Version, res.From
			out.Verified, out.Report, out.Bytes = res.Verified, res.Report, res.Bytes
		}
		return out, err

	default:
		report, err := o.VerifyGolden(ctx, version)
		out.Version, out.Report = version, report
		// Clean() is the engine's own rule and it counts a column nobody could
		// read as a failure, which is why the verdict is taken from it rather
		// than from the finding count.
		out.Verified = err == nil && report.Clean()
		return out, err
	}
}
