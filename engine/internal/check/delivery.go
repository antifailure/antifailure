package check

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// Read the original open file after each fresh copy exits. Never follow
// a replacement path or accept delivery data from the adapter's stdout.
func (r *Runner) runWithSink(ctx context.Context, s Spec) (raw outcome, slots []uint16) {
	sink, err := os.CreateTemp("", "af-delivery-*")
	if err != nil {
		return outcome{blocked: "delivery sink unavailable"}, nil
	}
	defer func() {
		closeErr := sink.Close()
		removeErr := os.Remove(sink.Name())
		if closeErr != nil || removeErr != nil && !os.IsNotExist(removeErr) {
			slots = nil
		}
	}()
	s.deliverySink = sink.Name()
	raw = r.runOne(ctx, s)
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(sink, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, &slots) != nil {
		return raw, nil
	}
	return raw, slots
}

func deliveryEvidence(o observation, slots []uint16, expected int) (string, string) {
	if slots == nil {
		if o.Verdict == VerdictFail {
			return VerdictFail, "Required delivery sink unavailable"
		}
		return VerdictBlocked, "Required delivery sink unavailable"
	}
	summary := fmt.Sprintf("Project-written delivery sink count=%d fingerprint=%x", len(slots), sha256.Sum256([]byte(fmt.Sprint(slots))))
	seen := make(map[uint16]bool)
	for _, slot := range slots {
		if slot == 0 || int(slot) > expected || seen[slot] {
			return VerdictFail, summary + ", repeated or unexpected delivery"
		}
		seen[slot] = true
	}
	if len(slots) != expected {
		return VerdictFail, summary + ", wrong delivery count"
	}
	return o.Verdict, summary
}
