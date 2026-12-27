package mcp

import (
	"context"
)

// runIDSchema is shared, so that both tools describe the identifier the same
// way and neither can describe it as something it is not.
//
// The pattern is what this server mints and nothing else. It is a cheap
// rejection of a caller that passes a path, an environment name or a SQL
// fragment where a run id belongs, before any of it reaches the store.
func runIDSchema() *Schema {
	return &Schema{
		Type: "string", MaxLength: 64, MinLength: 8, Pattern: `run_[0-9a-f]{32}`,
		Description: "The run_id you got when you started the run. A run from another project " +
			"or client is reported as not found.",
	}
}

func optionalRunIDSchema() *Schema {
	s := runIDSchema()
	s.Description = "Optional. The run_id you got when you started the run. Leave it out for the last finished " +
		"check of this branch. A run from another project or client is reported as not found."
	return s
}

// idempotencyKeySchema is shared by every submitting tool.
func idempotencyKeySchema() *Schema {
	return &Schema{
		Type: "string", MaxLength: 200, MinLength: 1,
		Description: "Optional. A key of your choice that makes a retry safe. The same key " +
			"with the same arguments returns the run that already started. The same " +
			"key with different arguments is refused, so use a new key for a new run.",
	}
}

// newGetRunTool builds get_rehearsal_run.
func newGetRunTool(p *Project, store *Store, last readLastCheck) *Tool {
	return &Tool{
		Name:     "get_rehearsal_run",
		Title:    "Get the status and result of a run",
		ReadOnly: true,
		Description: "Get the status of a run you started and, when it has finished, its " +
			"result. Call it with the run_id another tool returned, and repeat until " +
			"the run has finished. Without a run_id it gives the last finished check of this " +
			"branch, also one that a person ran with af test. The result is PASS, FAIL or INCONCLUSIVE. " +
			"INCONCLUSIVE means the test did not finish, so it says nothing about " +
			"your change. Never treat it as a PASS. Evidence comes in pages. Pass " +
			"next_cursor from one response as evidence_cursor to get the next. It " +
			"changes nothing.",
		Input: &Schema{
			Type:     "object",
			Required: []string{"project_id"},
			Properties: map[string]*Schema{
				"run_id":     optionalRunIDSchema(),
				"project_id": projectIDSchema(),
				"evidence_cursor": {
					Type: "string", MaxLength: 256,
					Description: "Optional. The next_cursor from the last response, to get the next page " +
						"of evidence.",
				},
			},
		},
		Handler: func(ctx context.Context, call *Call, args map[string]any) (any, *Fault) {
			if fault := p.checkAssertion(args); fault != nil {
				return nil, fault
			}
			id, _ := args["run_id"].(string)
			cursor, _ := args["evidence_cursor"].(string)
			if id == "" {
				return lastCheckResult(ctx, last)
			}

			run, fault := store.Get(ctx, call.Caller, p.ID, id)
			if fault != nil {
				return nil, fault
			}
			return view(run, cursor)
		},
	}
}

// maxCancelReasonLogBytes bounds the cancel reason as it is written to the
// server log. The schema already refuses a longer argument than 500 bytes;
// this is tighter because a log line is read at a terminal, and the clip is
// marked so that nobody takes half a reason for the whole of it.
const maxCancelReasonLogBytes = 200

// newCancelRunTool builds cancel_rehearsal_run.
func newCancelRunTool(p *Project, store *Store) *Tool {
	return &Tool{
		Name:  "cancel_rehearsal_run",
		Title: "Stop a run",
		// Not read only: it changes what the server is doing. It is not
		// destructive either, because stopping an experiment removes the
		// environment it made and touches nothing the caller owns.
		ReadOnly: false,
		Description: "Ask a running test to stop. It stops at the next safe point and deletes " +
			"the environment it created, so it may not stop at once. A cancelled run " +
			"is INCONCLUSIVE, because a test that did not finish says nothing about " +
			"your change. A run that has already finished cannot be cancelled and " +
			"keeps its result.",
		Input: &Schema{
			Type:     "object",
			Required: []string{"project_id", "run_id"},
			Properties: map[string]*Schema{
				"run_id":     runIDSchema(),
				"project_id": projectIDSchema(),
				"reason": {
					Type: "string", MaxLength: 500,
					Description: "Optional. Why the run is being cancelled. It is written once to " +
						"this server's own log, on standard error, and is never returned by any tool.",
				},
			},
		},
		Handler: func(ctx context.Context, call *Call, args map[string]any) (any, *Fault) {
			if fault := p.checkAssertion(args); fault != nil {
				return nil, fault
			}
			id, _ := args["run_id"].(string)
			reason, _ := args["reason"].(string)

			run, fault := store.RequestCancel(ctx, call.Caller, p.ID, id)
			if fault != nil {
				return nil, fault
			}
			// The reason is for the person reading the server log, which is
			// what the argument promises, and it goes nowhere else: no result
			// carries it, so one caller's words never reach another's context.
			// It is the caller's own prose, so it is made one line, scrubbed and
			// bounded before it is written, in that order: the scrubber reads
			// exactly the text that is written, and the bound never cuts a
			// credential before the scrubber has seen it whole.
			flat := neutralize(reason, len(reason))
			if text := clip(resultRedactor.String(flat), maxCancelReasonLogBytes); text != "" {
				call.Logf("%s: stop requested: %s", run.ID, text)
			}
			return map[string]any{
				"kind":   "cancellation_requested",
				"run_id": run.ID,
				"status": run.Status,
				"phase":  run.Phase,
				"note": "The run was asked to stop. It tears down its environment before " +
					"settling, so poll get_rehearsal_run until the status is no longer " +
					"queued or running. It settles as cancelled, or as finished or failed " +
					"if it got there first. Until then it reads cancel_requested true, " +
					"which means this request was received.",
			}, nil
		},
	}
}
