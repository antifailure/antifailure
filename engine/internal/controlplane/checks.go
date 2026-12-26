package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/antifailure/antifailure/engine/internal/report"
)

// maxComparison bounds the answer, which holds at most the checks that were
// sent and the ones that are gone.
const maxComparison = 4 << 20

// CompareChecks asks which problems of a run the base branch already has.
//
// Nil without an error is a control plane that does not know the question yet:
// a self hosted one is upgraded when its owner upgrades it, and an engine that
// is ahead of it has nothing to say about it.
func (c *Client) CompareChecks(ctx context.Context, run map[string]any) (*report.Comparison, error) {
	if scrubbed, ok := scrubValue(c.redactor, run).(map[string]any); ok && c.redactor != nil {
		run = scrubbed
	}
	body, err := json.Marshal(run)
	if err != nil {
		return nil, fmt.Errorf("controlplane: %w", err)
	}
	res, err := c.do(ctx, http.MethodPost, "/v1/checks/compare", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, nil
	default:
		return nil, c.statusError(res)
	}
	var out report.Comparison
	if err := json.NewDecoder(io.LimitReader(res.Body, maxComparison)).Decode(&out); err != nil {
		return nil, fmt.Errorf("controlplane: the comparison was not the expected shape: %w", err)
	}
	return &out, nil
}
