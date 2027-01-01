package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/sqlload"
)

// sqlComparison is a two-sided SQL workload comparison and the candidate's
// load.sql thresholds.
type sqlComparison struct {
	Result       *env.LoadCompareResult
	MeanIncrease float64
	ErrorRate    float64
}

func (f *orchestratorFactory) compareSQL(
	ctx context.Context, o *env.Orchestrator, req sqlWorkloadRequest,
) (*sqlComparison, error) {
	m := f.project.Manifest
	if m == nil || m.Load == nil || m.Load.Comparison == nil {
		return nil, errNoComparison
	}
	cfg := m.Load.Comparison
	if cfg.Enabled != nil && !*cfg.Enabled {
		return nil, errComparisonOff
	}
	meanIncrease, errorRate := o.SQLThresholds()
	res, err := o.LoadCompare(ctx, env.LoadCompareOptions{
		Baseline:     cfg.Baseline,
		BaseRef:      cfg.BaseRef,
		Duration:     req.Duration,
		Clients:      req.Clients,
		Transactions: req.Transactions,
		ThinkTime:    req.ThinkTime,
		Seed:         req.Seed,
		SQL:          true,
	})
	if err != nil {
		return nil, err
	}
	return &sqlComparison{
		Result:       res,
		MeanIncrease: meanIncrease,
		ErrorRate:    errorRate,
	}, nil
}

// sqlCompareFault explains why a SQL comparison did not happen when asked for.
func sqlCompareFault(err error) *Fault {
	switch {
	case errors.Is(err, errNoComparison):
		return faultf(FaultInvalidArgument, "antifailure.yaml has no load.comparison block, so nothing says "+
			"which version to compare with. Ask the person before you add one with enabled: true.")
	case errors.Is(err, errComparisonOff):
		return faultf(FaultInvalidArgument, "antifailure.yaml turns this comparison off with "+
			"load.comparison.enabled: false. Do not turn it on without asking the person.")
	case errors.Is(err, env.ErrLoadBaselineNothingVaried):
		return faultf(FaultInvalidArgument, "This branch is the same commit as its base branch, so there is nothing "+
			"to compare. A change counts only when it is committed.")
	}
	return &Fault{
		Code: FaultSafetyUnavailable,
		Detail: "The SQL comparison did not finish, so it says nothing about the speed of this " +
			"change. Run 'af load compare --sql' in a terminal to read why. The base branch's " +
			"app copy may still be there: inspect_environments lists it.",
		Retryable: true,
		wrapped:   err,
	}
}

type sqlComparisonDoc struct {
	Compare          bool               `json:"compare"`
	Rounds           int                `json:"rounds_per_side"`
	Clients          int                `json:"clients,omitempty"`
	SQLSource        string             `json:"sql_source,omitempty"`
	BaselineTornDown bool               `json:"baseline_environment_removed"`
	BaselineBranch   string             `json:"baseline_branch,omitempty"`
	BaselineSQL      *sqlCompareSideDoc `json:"baseline_sql,omitempty"`
	CandidateSQL     *sqlCompareSideDoc `json:"candidate_sql,omitempty"`
	Breaches         []sqlBreachDoc     `json:"breaches,omitempty"`
	Notes            []string           `json:"notes"`
}

type sqlCompareSideDoc struct {
	Transactions          int         `json:"transactions_committed"`
	Failed                int         `json:"transactions_failed"`
	Retries               int         `json:"retries"`
	Deadlocks             int         `json:"deadlocks"`
	SerializationFailures int         `json:"serialization_failures"`
	TPS                   float64     `json:"transactions_per_second"`
	ErrorRate             float64     `json:"error_rate"`
	ClientsStopped        int         `json:"clients_stopped"`
	Overall               *latencyDoc `json:"overall_latency,omitempty"`
}

func describeSQLSide(r *sqlload.Result) *sqlCompareSideDoc {
	if r == nil {
		return nil
	}
	return &sqlCompareSideDoc{
		Transactions:          r.Transactions,
		Failed:                r.TransactionsFailed,
		Retries:               r.Retries,
		Deadlocks:             r.Deadlocks,
		SerializationFailures: r.SerializationFailures,
		TPS:                   r.TPS,
		ErrorRate:             r.ErrorRate,
		ClientsStopped:        r.ClientsStopped,
		Overall:               latency(r.Overall),
	}
}

func describeSQLComparison(c *sqlComparison, hypothesis string) (string, *ResultBody) {
	res := c.Result
	doc := &sqlComparisonDoc{
		Compare:          true,
		Rounds:           res.Rounds,
		Clients:          res.Clients,
		BaselineTornDown: res.BaselineTornDown,
		BaselineSQL:      describeSQLSide(res.BaselineSQL),
		CandidateSQL:     describeSQLSide(res.CandidateSQL),
		Notes: []string{
			"Both sides start from the same safe database copy and run the same SQL workload in " +
				"interleaved rounds. They take turns on one machine, so other work on it can still " +
				"move a number.",
		},
	}
	if res.SQLSource != "" {
		doc.SQLSource = sqlSourceName(res.SQLSource)
	}
	if !res.BaselineTornDown && res.BaselineBranch != "" {
		if branch, ok := safeIdentifier(res.BaselineBranch); ok {
			doc.BaselineBranch = branch
		}
		doc.Notes = append(doc.Notes, "The base branch's app copy could not be deleted. "+
			"inspect_environments lists it.")
	}

	metrics := []Metric{
		{Name: "rounds_completed", Value: float64(res.Rounds), Unit: "rounds"},
		{Name: "baseline_torn_down", Value: boolMetric(res.BaselineTornDown), Unit: "bool"},
	}
	evidence := []Evidence{{
		URI:  "af://sqlload/compare",
		Kind: "command",
		Note: "Run af load compare --sql -o json for the per-round results and full statement breakdown.",
	}}
	if !res.BaselineTornDown && res.BaselineBranch != "" {
		if branch, ok := safeIdentifier(res.BaselineBranch); ok {
			evidence = append(evidence, Evidence{
				URI:  "af://environment/" + branch,
				Kind: "leaked_environment",
				Note: "The base environment may still be running. Remove it with: af down --branch " + branch,
			})
		}
	}

	var native string
	var findings []report.Finding
	var says strings.Builder

	if res.BaselineSQL == nil || res.CandidateSQL == nil ||
		res.BaselineSQL.Unverified() || res.CandidateSQL.Unverified() {
		native = report.VerdictUnverified
		says.WriteString("Nothing was measured on both sides, so this says nothing about how the database performs compared with the base branch.")
	} else {
		metrics = append(metrics,
			Metric{Name: "baseline_tps", Value: res.BaselineSQL.TPS, Unit: "transactions_per_second"},
			Metric{Name: "candidate_tps", Value: res.CandidateSQL.TPS, Unit: "transactions_per_second"},
			Metric{Name: "baseline_p95_ms", Value: res.BaselineSQL.Overall.P95Ms, Unit: "ms"},
			Metric{Name: "candidate_p95_ms", Value: res.CandidateSQL.Overall.P95Ms, Unit: "ms"},
			Metric{Name: "baseline_error_rate", Value: res.BaselineSQL.ErrorRate, Unit: "ratio"},
			Metric{Name: "candidate_error_rate", Value: res.CandidateSQL.ErrorRate, Unit: "ratio"},
		)
		breaches := res.CandidateSQL.Breaches(c.MeanIncrease, c.ErrorRate)
		for _, b := range breaches {
			doc.Breaches = append(doc.Breaches, sqlBreachDoc{
				What: crossedLimit(b.What), Detail: b.Detail, Threshold: b.Threshold, Observed: b.Observed,
			})
		}
		if len(breaches) > 0 {
			native = report.VerdictFail
			findings = sqlWorkloadFindings(
				sqlWorkloadOutcome{Result: res.CandidateSQL, MeanIncrease: c.MeanIncrease, ErrorRate: c.ErrorRate},
				breaches, false,
			)
			fmt.Fprintf(&says,
				"Base branch %.1f TPS (p95 %.0fms, %.1f%% failed) vs this branch %.1f TPS (p95 %.0fms, %.1f%% failed) across %d %s. %d %s in load.sql.thresholds %s crossed.",
				res.BaselineSQL.TPS, res.BaselineSQL.Overall.P95Ms, res.BaselineSQL.ErrorRate*100,
				res.CandidateSQL.TPS, res.CandidateSQL.Overall.P95Ms, res.CandidateSQL.ErrorRate*100,
				res.Rounds, plural(res.Rounds, "round", "rounds"),
				len(breaches), plural(len(breaches), "limit", "limits"),
				plural(len(breaches), "was", "were"),
			)
		} else {
			native = report.VerdictPass
			fmt.Fprintf(&says,
				"Base branch %.1f TPS (p95 %.0fms, %.1f%% failed) vs this branch %.1f TPS (p95 %.0fms, %.1f%% failed) across %d %s. No limit in load.sql.thresholds was crossed.",
				res.BaselineSQL.TPS, res.BaselineSQL.Overall.P95Ms, res.BaselineSQL.ErrorRate*100,
				res.CandidateSQL.TPS, res.CandidateSQL.Overall.P95Ms, res.CandidateSQL.ErrorRate*100,
				res.Rounds, plural(res.Rounds, "round", "rounds"),
			)
		}
	}

	if hypothesis != "" {
		fmt.Fprintf(&says, " What you said you expected, which nothing checked: %q.", neutralize(hypothesis, 500))
	}

	return native, &ResultBody{
		Summary:  strings.TrimSpace(says.String()),
		Findings: boundFindings(findings),
		Metrics:  metrics,
		Evidence: evidence,
		Detail:   doc,
	}
}

func boolMetric(v bool) float64 {
	if v {
		return 1
	}
	return 0
}
