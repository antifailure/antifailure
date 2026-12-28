package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	envpkg "github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/golden"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// A golden is a masked, verified copy of production that branches are made
// from. Refreshing one is the only place unmasked data is ever touched, and it
// happens on the machine that already has the credential for it.
//
// The order is the guarantee: copy, mask, verify, and only then publish. A
// golden that fails verification is never published, so it cannot be branched,
// so no environment can hold it.

// GoldenJSON is one golden version.
type GoldenJSON struct {
	Version   string `json:"version"`
	Verified  bool   `json:"verified"`
	CreatedAt string `json:"created_at"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	RulesHash string `json:"rules_hash,omitempty"`
	// Provenance is the project the version was made for, and Mine says
	// whether that is this one. Both, because a caller scripting against this
	// wants the answer without having to know how the identity is built, and
	// an operator reading it wants to see that two rows differ.
	Provenance string `json:"provenance,omitempty"`
	Mine       bool   `json:"mine"`
	// FromOlderAF says that an earlier version of af made it for this project, so it
	// can hold names and is not used any more.
	FromOlderAF bool `json:"made_by_an_older_af,omitempty"`
	// CopiedUnchanged is how many columns masking left exactly as production
	// had them because no rule covered them, read from the attestation, and
	// Unruled names them. Absent when the attestation predates the count,
	// which CoverageRecorded says.
	CopiedUnchanged int      `json:"copied_unchanged"`
	Unruled         []string `json:"unruled,omitempty"`
	// Unread is how many columns the scan could not read, from the same
	// attestation. CoverageRecorded says whether the attestation carries
	// either count at all; a golden verified by the first scanner has
	// neither, and zero would be the wrong word for that.
	Unread           int  `json:"unread"`
	CoverageRecorded bool `json:"coverage_recorded"`
}

// RefreshJSON is the result of a refresh.
type RefreshJSON struct {
	Version  string `json:"version"`
	Verified bool   `json:"verified"`
	Tables   int    `json:"tables_masked"`
	Rows     int64  `json:"rows_masked"`
	Duration string `json:"duration"`
	// Verify is what the scan found. It is left out when no scan came to its end,
	// because an empty one reads as a clean copy.
	Verify      *VerifyJSON `json:"verification,omitempty"`
	Attestation interface{} `json:"attestation,omitempty"`

	PublishError string             `json:"publish_error,omitempty"`
	Phases       []phasetime.Timing `json:"phases,omitempty"`
	// Error is why the refresh failed. A copy that the scan refused has its reasons
	// in verification.
	Error *ErrorJSON `json:"error,omitempty"`
}

func newGoldenCommand(env *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "golden",
		Short: "Manage the copies of your production database",
		Long: strings.TrimSpace(`
A safe database copy is a copy of your production database with personal details
replaced. Each app copy gets its own database, branched from a safe database
copy.

'af golden refresh' copies production, replaces personal details, then scans a
sample for personal data. If the scan finds any, the copy is not published and no
app copy can use it.
`),
	}
	cmd.AddCommand(newGoldenRefreshCommand(env))
	cmd.AddCommand(newGoldenListCommand(env))
	cmd.AddCommand(newGoldenGCCommand(env))
	cmd.AddCommand(newGoldenVerifyCommand(env))
	cmd.AddCommand(newGoldenPullCommand(env))
	return cmd
}

func newGoldenRefreshCommand(env *Env) *cobra.Command {
	var asJSON bool
	var branch string
	cmd := &cobra.Command{
		Use:   "refresh",
		Short: "Copy production, replace personal details, scan it and publish the copy",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if asJSON {
				env.Out.Format = FormatJSON
			}
			o, err := orchestrator(env, branch, false)
			if err != nil {
				return err
			}
			env.Out.Section("Refreshing the database copy")
			res, refreshErr := o.RefreshGolden(cmd.Context())

			if env.Out.Format == FormatJSON && res != nil {
				if err := env.Out.JSON(refreshJSON(env, res, refreshErr)); err != nil {
					return err
				}
				if refreshErr != nil {
					return silent(refreshErr)
				}
				return nil
			}

			if refreshErr != nil {
				if res != nil && !res.Report.Clean() {
					env.Out.Println("")
					printVerifyRefusal(env, res.Report)
					env.Out.Println("")
					env.Out.Println(env.Out.Wrap(refusalAdvice(res.Report), 0))
					renderPhases(env, res.Phases)
					return silent(refreshErr)
				}
				if res != nil {
					renderPhases(env, res.Phases)
				}
				return refreshErr
			}

			env.Out.Println("")
			env.Out.Status(SymbolOK, res.Version,
				fmt.Sprintf("replaced personal details in %d rows across %d tables in %s",
					res.Rows, res.Tables, res.Duration.Round(time.Second)))
			env.Out.Printf("  Verified %d columns across %d tables, %d rows sampled.\n",
				res.Report.Columns, res.Report.Tables, res.Report.RowsSampled)
			printVerifyCoverage(env, res.Report)
			renderPhases(env, res.Phases)
			env.Out.Hint("Start an app copy from it with", "af up")
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print the refresh result as JSON")
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch to use (default: the current branch)")
	return cmd
}

// refreshJSON is the document of a refresh, also of one that failed.
func refreshJSON(e *Env, res *envpkg.GoldenResult, err error) RefreshJSON {
	doc := RefreshJSON{
		Version: res.Version, Verified: res.Verified,
		Tables: res.Tables, Rows: res.Rows,
		Duration: res.Duration.Round(time.Second).String(),
		Phases:   res.Phases,

		PublishError: reasonCleaner(e)(res.PublishError),
	}
	if !res.Report.FinishedAt.IsZero() || !res.Report.Clean() {
		scan := verifyJSON(res.Report)
		doc.Verify = &scan
	}
	if err != nil && res.Report.Clean() {
		doc.Error = errorIn(e, err)
	}
	return doc
}

func newGoldenListCommand(env *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the database copies that exist, and if each one passed the scan",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, err := orchestrator(env, branch, false)
			if err != nil {
				return err
			}
			goldens, err := o.Goldens(cmd.Context())
			if err != nil {
				return err
			}
			// What this project may branch, so the listing can say which rows
			// are available here. A golden pool is shared: on Docker it is
			// every project on the machine, and a listing that shows all of
			// them without saying whose they are is what made an unbranchable
			// golden look like a usable one.
			mine, err := o.GoldenIdentity()
			if err != nil {
				return err
			}
			if env.Out.Format == FormatJSON {
				docs := make([]GoldenJSON, 0, len(goldens))
				for _, g := range goldens {
					doc := GoldenJSON{
						Version: g.ID, Verified: g.Verified,
						CreatedAt: g.CreatedAt.UTC().Format(time.RFC3339),
						SizeBytes: g.SizeBytes, RulesHash: g.RulesHash,
						Provenance: g.Provenance, Mine: g.Provenance == mine,
						FromOlderAF: g.FromOlderAF,
					}
					if att, ok := verify.ParseAttestation(g.Attestation); ok && att.Report.CoverageRecorded() {
						doc.CoverageRecorded = true
						doc.CopiedUnchanged, doc.Unruled = len(att.Report.Unruled), att.Report.Unruled
						doc.Unread = len(att.Report.Unread)
					}
					docs = append(docs, doc)
				}
				return env.Out.JSON(docs)
			}
			if len(goldens) == 0 {
				env.Out.Empty("No safe database copy yet. Every app copy makes its database from one.",
					"Make one with", "af golden refresh")
				return nil
			}
			rows := make([][]string, 0, len(goldens))
			for _, g := range goldens {
				state := env.Out.S(StyleBad, "unverified")
				if g.Verified {
					state = env.Out.S(StyleGood, "verified")
				}
				// An empty rules hash is said rather than left blank. A blank
				// cell under a heading reads as zero or as none, and this is
				// neither: it is a golden made before the hash was recorded,
				// so what is not known is whether the rules have changed since.
				// That is the one thing somebody scans this column to find out.
				rules := g.RulesHash
				if rules == "" {
					rules = "not recorded"
				}
				// Whose golden this is, said on every row. The pool is
				// shared, so a listing that does not say this presents a
				// machine's worth of other projects' goldens as though `af up`
				// could use any of them, and for a long time it could.
				//
				// The tagged form hides something the two clause form showed,
				// so it is written here: mine is a variable, and if it were
				// ever empty these would be two cases with one value. Go
				// rejects duplicate CONSTANT cases and would compile this, and
				// the first case would win, which is the harmless order. It
				// cannot happen anyway, because an identity always carries at
				// least the manifest name and the major version.
				owner := env.Out.S(StyleWarn, "another project")
				switch {
				case g.Provenance == mine:
					owner = env.Out.S(StyleGood, "this project")
				case g.Provenance == "":
					owner = env.Out.S(StyleWarn, "not recorded")
				case g.FromOlderAF:
					owner = env.Out.S(StyleWarn, "this project, from an older af")
				}
				// How many columns hold exactly what production held, beside
				// the word verified. A verified golden with 145 of them is a
				// different thing from one with none, and the listing said
				// verified about both.
				unruled := "not recorded"
				if att, ok := verify.ParseAttestation(g.Attestation); ok && att.Report.CoverageRecorded() {
					unruled = fmt.Sprintf("%d", len(att.Report.Unruled))
				}
				rows = append(rows, []string{
					g.ID, state, unruled, g.CreatedAt.Local().Format("2006-01-02 15:04"),
					humanBytes(uint64(g.SizeBytes)), rules, owner,
				})
			}
			env.Out.Table([]Column{
				Col("VERSION"), Col("STATE"), Num("NO RULE"), Col("CREATED"), Num("SIZE"),
				Flex("RULES"), Flex("FOR"),
			}, rows)
			env.Out.Note(StyleDim, "NO RULE is the number of columns copied unchanged, with no "+
				"rule to replace them. It comes from the copy's own scan report.")

			// What this project publishes, and when it refreshes next. Both
			// are configuration that used to be invisible: a store nobody can
			// list is a store nobody trusts, and a cron expression with no
			// daemon behind it needs to say when it will actually fire.
			published, storeName, storeErr := o.PublishedGoldens(cmd.Context())
			switch {
			case storeErr != nil:
				env.Out.Printf("\n  %s could not be listed: %s\n",
					env.Out.S(StyleWarn, SymbolWarn), storeErr.Error())
			case storeName != "" && len(published) == 0:
				env.Out.Printf("\nNothing published to %s yet.\n", storeName)
			case storeName != "":
				env.Out.Printf("\nPublished to %s, newest first:\n", storeName)
				for _, v := range published {
					env.Out.Printf("  %s  %s  %s\n", v.Name,
						v.Modified.Local().Format("2006-01-02 15:04"),
						humanBytes(uint64(v.Size)))
				}
				env.Out.Hint("Bring one onto this machine with", "af golden pull")
			}

			policy, policyErr := o.GoldenPolicy()
			if policyErr == nil && !policy.Schedule.Zero() && len(goldens) > 0 {
				next := policy.Schedule.Next(goldens[0].CreatedAt)
				if !next.IsZero() {
					env.Out.Note(StyleDim, fmt.Sprintf("Next scheduled refresh: %s (%s)",
						next.In(policy.Schedule.Location()).Format("2006-01-02 15:04 MST"),
						policy.Schedule))
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch to use (default: the current branch)")
	return cmd
}

// GoldenGCJSON is one af golden gc, plan or removal.
//
// would_remove is filled by a bare run and removed by a run with --yes; the
// two are never both filled, and dry_run says which happened.
type GoldenGCJSON struct {
	Keep     int    `json:"keep"`
	KeepFrom string `json:"keep_from"`
	DryRun   bool   `json:"dry_run"`
	All      bool   `json:"all"`
	// WouldRemove names the versions a bare run would take.
	WouldRemove []string `json:"would_remove"`
	// InUse lists golden versions that are still the source of environments.
	InUse []GoldenUseJSON `json:"in_use"`
	// Removed counts versions that went; Kept counts the ones the sweep chose
	// to keep, whichever mode. Refused names versions the provider would not
	// release, with its reason.
	Removed       int      `json:"removed"`
	Kept          int      `json:"kept"`
	Refused       []string `json:"refused"`
	OtherProjects int      `json:"other_projects"`
	// RemovedVersions names what went. NotLookedAt names the datastores that did not
	// answer, so nothing is known about their copies.
	RemovedVersions []string `json:"removed_versions,omitempty"`
	NotLookedAt     []string `json:"not_looked_at,omitempty"`
	Proceed         string   `json:"proceed,omitempty"`
}

// GoldenUseJSON is one entry in the in_use array.
type GoldenUseJSON struct {
	Version      string   `json:"version"`
	Environments []string `json:"environments"`
}

// planGoldenGCResult holds the result of planning a golden GC.
type planGoldenGCResult struct {
	decisions    []golden.Decision
	skipped      int
	projectInUse []envpkg.GoldenUse
}

// planGoldenGC extracts the GC planning logic: filter by provenance, build
// versions, run the appropriate sweep, and filter inUse to this project's
// versions only.
func planGoldenGC(
	goldens []provider.GoldenVersion,
	mine string,
	all bool,
	keep int,
	inUse []envpkg.GoldenUse,
) planGoldenGCResult {
	// Only this project's, which is a correctness rule and not a
	// courtesy. The Docker provider keeps goldens as images on a
	// machine wide daemon, so this used to sweep every project on the
	// laptop: running `af golden gc` in one repository destroyed
	// another repository's goldens, and the retention count it
	// enforced was a count across all of them. The same shared pool
	// that let `af up` branch somebody else's golden let this delete
	// it. Left alone is counted so the outcome is not silent.
	decisions, skipped := golden.SweepProject(goldens, mine, keep, all)

	// Filter inUse to only this project's versions. The Docker provider
	// keeps every project's goldens and environments on one daemon, so
	// the provider's Inventory lists other projects' environments too.
	// An environment of ANOTHER project must never make `--all --yes`
	// refuse, and must never be removed by --with-environments.
	ourVersions := make(map[string]struct{}, len(decisions))
	for _, d := range decisions {
		ourVersions[d.Version.ID] = struct{}{}
	}
	projectInUse := make([]envpkg.GoldenUse, 0, len(inUse))
	for _, iu := range inUse {
		if _, ok := ourVersions[iu.Version]; ok {
			projectInUse = append(projectInUse, iu)
		}
	}

	return planGoldenGCResult{
		decisions:    decisions,
		skipped:      skipped,
		projectInUse: projectInUse,
	}
}

// goldenSweep is what af golden gc decided, before anything is destroyed.
type goldenSweep struct {
	decisions   []golden.Decision
	keep        int    // number to keep (0 when --all)
	source      string // where keep came from ("--all" or "database.golden.retain")
	unseen      *envpkg.UnseenStores
	skipped     int                // other projects' versions, left alone
	all         bool               // whether --all was passed
	inUse       []envpkg.GoldenUse // goldens still used by environments (this project only)
	withEnvs    bool               // whether --with-environments was passed
	destroyEnvs func(context.Context, []string) (int, error)
}

func newGoldenGCCommand(env *Env) *cobra.Command {
	var branch string
	var keep int
	var yes bool
	var all bool
	var withEnvironments bool
	cmd := &cobra.Command{
		Use:   "gc",
		Short: "Remove old database copies. Lists them unless you add --yes",
		Long: strings.TrimSpace(`
Lists which database copies would be removed and which would stay. Without
--yes it removes nothing. Every branch of this project on this machine shares
these copies, so read the list first.

It keeps the newest ones, as many as database.golden.retain says. --keep changes
that number for one run. It never removes the newest verified copy, or a copy
that an app copy or a saved replay test case is using. A copy that an earlier
version of af made goes as soon as there is a newer kind to use.

The copies of the databases under datastores are counted apart, and listed with
the name of the datastore in front.

--all removes every copy of this project, including the newest verified one, and
ignores the number to keep. If an app copy still uses one, --all --yes stops
and removes nothing. Add --with-environments to delete those app copies'
databases too. Their containers stay, so run 'af down' for them.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Usage error: --all and --keep are mutually exclusive
			if all && cmd.Flags().Changed("keep") {
				return &usageError{err: fmt.Errorf("af golden gc: --all removes every database copy, so --keep has nothing to count. Use only one of them")}
			}
			// Usage error: --with-environments only applies with --all
			if withEnvironments && !all {
				return &usageError{err: fmt.Errorf("af golden gc: --with-environments only applies with --all")}
			}

			o, err := orchestrator(env, branch, false)
			if err != nil {
				return err
			}
			policy, err := o.GoldenPolicy()
			if err != nil {
				return err
			}
			effective := keep
			source := "--keep"
			if !cmd.Flags().Changed("keep") {
				effective, source = policy.Retain, "database.golden.retain"
			}

			goldens, err := o.GoldensToSweep(cmd.Context())
			var unseen *envpkg.UnseenStores
			if err != nil && !errors.As(err, &unseen) {
				return err
			}
			mine, err := o.GoldenIdentity()
			if err != nil {
				return err
			}

			var inUse []envpkg.GoldenUse
			if all {
				inUseResult, err := o.GoldensInUse(cmd.Context())
				if err != nil {
					return err
				}
				inUse = inUseResult
			}

			goldens, left := golden.LeftByStoppedRuns(goldens, policy.OldSeed, env.Clock.Now(), all)
			plan := planGoldenGC(goldens, mine, all, effective, inUse)
			plan.decisions = append(plan.decisions, left...)

			return runGoldenGC(cmd.Context(), env, goldenSweep{
				decisions:   plan.decisions,
				keep:        effective,
				source:      source,
				unseen:      unseen,
				skipped:     plan.skipped,
				all:         all,
				inUse:       plan.projectInUse,
				withEnvs:    withEnvironments,
				destroyEnvs: o.DestroyEnvironmentDatabases,
			}, o.DestroyGolden, yes)
		},
	}
	cmd.Flags().IntVar(&keep, "keep", 0,
		"How many of the newest database copies to keep, overriding database.golden.retain")
	cmd.Flags().BoolVar(&all, "all", false,
		"Remove every database copy of this project, including the newest verified one. Without --yes it lists them and removes nothing")
	cmd.Flags().BoolVar(&withEnvironments, "with-environments", false,
		"With --all, also delete the database of every app copy that uses one. The containers stay, so run af down for them")
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch to use (default: the current branch)")
	cmd.Flags().BoolVar(&yes, "yes", false,
		"Remove what was listed. Without it nothing is removed")
	return cmd
}

// runGoldenGC prints the sweep's decisions, and destroys only with --yes.
//
// The decisions are made once, before this is called, so the versions --yes
// removes are the ones a bare run listed.
func runGoldenGC(
	ctx context.Context, env *Env, sweep goldenSweep,
	destroy func(context.Context, string) error, remove bool,
) error {
	// When --all, keep is 0 and keep_from is "--all"
	keep := sweep.keep
	keepFrom := sweep.source
	if sweep.all {
		keep = 0
		keepFrom = "--all"
	}

	doc := GoldenGCJSON{
		Keep:          keep,
		KeepFrom:      keepFrom,
		DryRun:        !remove,
		All:           sweep.all,
		WouldRemove:   []string{},
		InUse:         []GoldenUseJSON{},
		Refused:       []string{},
		OtherProjects: sweep.skipped,
	}
	if sweep.unseen != nil {
		doc.NotLookedAt = sweep.unseen.Names
	}
	for _, iu := range sweep.inUse {
		doc.InUse = append(doc.InUse, GoldenUseJSON{Version: iu.Version, Environments: iu.Environments})
	}

	// If --all with --yes and there are in-use goldens, and --with-environments
	// is not set, refuse before removing anything.
	if sweep.all && remove && len(sweep.inUse) > 0 && !sweep.withEnvs {
		// Print in-use block before returning error
		if env.Out.Format != FormatJSON {
			for _, iu := range sweep.inUse {
				env.Out.Printf("  in use: %s is used by app copies (%d): %s\n",
					iu.Version, len(iu.Environments), strings.Join(iu.Environments, ", "))
			}
		}
		// Return AF-DB-005 for the first in-use version
		first := sweep.inUse[0]
		err := aferrors.Coded(aferrors.AFDB005, "version", first.Version, "count", fmt.Sprint(len(first.Environments)))
		if env.Out.Format == FormatJSON {
			if jsonErr := env.Out.JSON(doc); jsonErr != nil {
				return jsonErr
			}
		}
		return err
	}

	// If --all with --yes and --with-environments, first destroy environment databases
	if sweep.all && remove && sweep.withEnvs && len(sweep.inUse) > 0 && sweep.destroyEnvs != nil {
		// Collect all environment IDs from in-use goldens
		var allEnvIDs []string
		for _, iu := range sweep.inUse {
			allEnvIDs = append(allEnvIDs, iu.Environments...)
		}
		// Remove duplicates
		seen := make(map[string]struct{})
		var uniqueEnvIDs []string
		for _, id := range allEnvIDs {
			if _, ok := seen[id]; !ok {
				seen[id] = struct{}{}
				uniqueEnvIDs = append(uniqueEnvIDs, id)
			}
		}
		removedEnvs, err := sweep.destroyEnvs(ctx, uniqueEnvIDs)
		if env.Out.Format != FormatJSON && removedEnvs > 0 {
			env.Out.Printf("Removed %d app copy database(s) first.\n", removedEnvs)
		}
		if err != nil {
			return err
		}
	}

	for _, d := range sweep.decisions {
		if !d.Remove {
			doc.Kept++
			continue
		}
		if !remove {
			doc.WouldRemove = append(doc.WouldRemove, d.Version.ID)
			continue
		}
		if err := destroy(ctx, d.Version.ID); err != nil {
			// Almost always AF-DB-005: something is still branched from
			// it. Reported with the version so somebody can run af down
			// on the environment holding it.
			doc.Refused = append(doc.Refused, d.Version.ID+": "+err.Error())
			continue
		}
		doc.Removed++
		doc.RemovedVersions = append(doc.RemovedVersions, d.Version.ID)
	}

	// Proceed hint: when --all and inUse is non-empty, always suggest --with-environments
	var proceed string
	if sweep.all {
		proceed = "af golden gc --all --yes"
		if len(sweep.inUse) > 0 {
			proceed += " --with-environments"
		}
	} else {
		proceed = "af golden gc --yes"
	}
	if !remove && len(doc.WouldRemove) > 0 {
		doc.Proceed = proceed
	}

	if env.Out.Format == FormatJSON {
		if err := env.Out.JSON(doc); err != nil {
			return err
		}
	} else if remove {
		if sweep.all {
			if doc.Removed > 0 && len(doc.Refused) == 0 && sweep.unseen == nil {
				env.Out.Printf("Removed %d database copies. This project has none now. The next af golden refresh makes one.\n", doc.Removed)
			} else if doc.Removed > 0 && len(doc.Refused) == 0 {
				env.Out.Printf("Removed %d database copies. Not looked at: %s.\n", doc.Removed, strings.Join(doc.NotLookedAt, ", "))
			} else if doc.Removed > 0 {
				env.Out.Printf("Removed %d database copies. %d could not be removed.\n", doc.Removed, len(doc.Refused))
			} else {
				env.Out.Printf("Removed 0 database copies, keeping 0 from --all.\n")
			}
		} else {
			env.Out.Printf("Removed %d, kept %d, keeping %d from %s.\n",
				doc.Removed, doc.Kept, sweep.keep, sweep.source)
		}
	} else {
		if sweep.all {
			env.Out.Printf("Would remove %d database copies (all of them). Nothing has been removed.\n", len(doc.WouldRemove))
		} else {
			env.Out.Printf("Would remove %d, keeping %d from %s. Nothing has been removed.\n",
				len(doc.WouldRemove), sweep.keep, sweep.source)
		}
	}
	if env.Out.Format != FormatJSON {
		if sweep.skipped > 0 {
			env.Out.Printf("  %d belong to other projects on this machine and were left alone.\n",
				sweep.skipped)
		}
		// Print in-use block if there are any
		if len(sweep.inUse) > 0 {
			for _, iu := range sweep.inUse {
				env.Out.Printf("  in use: %s is used by app copies (%d): %s\n",
					iu.Version, len(iu.Environments), strings.Join(iu.Environments, ", "))
			}
			// When --all and there are in-use goldens, add the sentence about removing databases first
			if sweep.all {
				env.Out.Println("This removes the databases of the app copies listed above first.")
			}
		}
		for _, d := range sweep.decisions {
			switch {
			case !d.Remove:
				env.Out.Printf("  %s %s: %s\n",
					env.Out.S(StyleGood, SymbolOK), d.Version.ID, d.Reason)
			case !remove:
				env.Out.Printf("  would remove %s: %s\n", d.Version.ID, d.Reason)
			case slices.Contains(doc.RemovedVersions, d.Version.ID):
				env.Out.Printf("  removed %s: %s\n", d.Version.ID, d.Reason)
			}
		}
		if sweep.unseen != nil {
			for _, r := range sweep.unseen.Reasons {
				env.Out.Printf("  %s not looked at: %s\n", env.Out.S(StyleWarn, SymbolWarn), r)
			}
		}
		for _, r := range doc.Refused {
			env.Out.Printf("  %s %s\n", env.Out.S(StyleWarn, SymbolWarn), r)
		}
		if doc.Proceed != "" {
			env.Out.Println("")
			env.Out.Hint("Remove exactly these with", proceed)
		}
	}
	if len(doc.Refused) > 0 {
		return aferrors.Coded(aferrors.AFRUN030, "count", fmt.Sprint(len(doc.Refused)))
	}
	if sweep.unseen != nil {
		unseen := aferrors.Wrap(sweep.unseen, aferrors.AFRUN030, "count", fmt.Sprint(len(doc.NotLookedAt)))
		unseen.Entry.Message = "The database copies of these datastores could not be looked at: " + strings.Join(doc.NotLookedAt, ", ") + "."
		unseen.Entry.NextStep = "Make sure that each one can be reached, then run 'af golden gc' again."
		return unseen
	}
	return nil
}

func newGoldenPullCommand(env *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "pull [version]",
		Short: "Download a published safe database copy to this machine",
		Long: strings.TrimSpace(`
Lets one machine read production and share the safe database copy with the
others. A machine that pulls never needs access to production. Set the shared
store with database.golden.storage and storage_url in antifailure.yaml.

Without a version it takes the newest complete one. After the download it scans
the data for personal data again on this machine. If the scan fails, the copy
cannot be used.
`),
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o, err := orchestrator(env, branch, false)
			if err != nil {
				return err
			}
			want := ""
			if len(args) == 1 {
				want = args[0]
			}
			env.Out.Section("Downloading a published database copy")
			res, pullErr := o.PullGolden(cmd.Context(), want)

			if env.Out.Format == FormatJSON {
				doc := map[string]any{}
				if res != nil {
					doc = map[string]any{
						"version": res.Version, "from": res.From,
						"verified": res.Verified, "bytes": res.Bytes,
					}
				}
				if pullErr != nil {
					doc["error"] = errorIn(env, pullErr)
				}
				if err := env.Out.JSON(doc); err != nil {
					return err
				}
				if pullErr != nil {
					return silent(pullErr)
				}
				return nil
			}
			if pullErr != nil {
				return pullErr
			}
			env.Out.Println("")
			env.Out.Status(env.Out.S(StyleGood, SymbolOK), res.Version,
				fmt.Sprintf("downloaded %s from the shared store and scanned it on this machine", res.From))
			env.Out.Printf("  Verified %d columns across %d tables, %d rows sampled.\n",
				res.Report.Columns, res.Report.Tables, res.Report.RowsSampled)
			printVerifyCoverage(env, res.Report)
			env.Out.Println("  Start an app copy from it with: af up")
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch to use (default: the current branch)")
	return cmd
}

func newGoldenVerifyCommand(env *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "verify <version>",
		Short: "Scan a database copy for personal data again",
		Long: strings.TrimSpace(`
Makes a temporary database from the database copy, scans it for personal
data, then deletes the temporary database. Run it after you change the rules
that replace personal details. Exits 7 when the scan finds personal data.
`),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o, err := orchestrator(env, branch, false)
			if err != nil {
				return err
			}
			env.Out.Section("Verifying " + args[0])
			report, err := o.VerifyGolden(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if env.Out.Format == FormatJSON {
				if err := env.Out.JSON(verifyJSON(report)); err != nil {
					return err
				}
				if !report.Clean() {
					return silent(verifyFailure(report))
				}
				return nil
			}
			if report.Clean() {
				env.Out.Status(env.Out.S(StyleGood, SymbolOK), "clean",
					fmt.Sprintf("%d columns across %d tables, %d rows sampled",
						report.Columns, report.Tables, report.RowsSampled))
				printVerifyCoverage(env, report)
				return nil
			}
			printVerifyRefusal(env, report)
			return verifyFailure(report)
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch to use (default: the current branch)")
	return cmd
}
