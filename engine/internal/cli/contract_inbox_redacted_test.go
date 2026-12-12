package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// The runner reads the inbox through this command and must ask for the values
// with --reveal. This pins what the DEFAULT output looks like, so the runner's
// test can prove it refuses that output instead of typing "[redacted]" into a
// sign in form. The golden is read by runner/test/contract_redacted.test.ts.
func TestContractInboxListRedactedByDefault(t *testing.T) {
	msgs := []local.Message{{
		Event: "message", AtRaw: "2026-06-01T12:00:00Z", Seq: 2, Provider: "capture", Kind: "email",
		From: "noreply@example.test", To: []string{"owner@example.test"}, Subject: "Your sign in code",
		Text: "Your verification code is GOLDEN-CODE-123456.", Links: []string{}, Code: "GOLDEN-CODE-123456",
	}}
	actual, err := json.MarshalIndent(listDocs(msgs, false), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "inbox_list_redacted.golden.json")
	if os.Getenv("AF_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, actual, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	golden, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var a, g any
	if err := json.Unmarshal(actual, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(golden, &g); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, g) {
		t.Fatalf("redacted inbox list changed.\nactual: %s\ngolden: %s", actual, golden)
	}
}
