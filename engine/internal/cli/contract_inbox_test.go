package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

func TestContractInboxList(t *testing.T) {
	msgs := []local.Message{
		{
			Event:    "message",
			AtRaw:    "2026-06-01T12:00:00Z",
			Seq:      2,
			Provider: "capture",
			Kind:     "email",
			From:     "noreply@example.test",
			To:       []string{"owner@example.test"},
			Subject:  "Your sign in code",
			Text:     "Your verification code is GOLDEN-CODE-123456.",
			HTML:     "<p>Your verification code is <strong>GOLDEN-CODE-123456</strong>.</p>",
			Links:    []string{},
			Code:     "GOLDEN-CODE-123456",
			Host:     "",
			Path:     "",
		},
		{
			Event:    "message",
			AtRaw:    "2026-06-01T11:59:00Z",
			Seq:      1,
			Provider: "capture",
			Kind:     "email",
			From:     "noreply@example.test",
			To:       []string{"owner@example.test"},
			Subject:  "Sign in to the app",
			Text:     "Use this link to sign in. https://app.example.test/magic?token=GOLDEN-TOKEN-ABCDEF",
			HTML:     "<p>Use this link to sign in. <a href=\"https://app.example.test/magic?token=GOLDEN-TOKEN-ABCDEF\">Sign in</a></p>",
			Links:    []string{"https://app.example.test/magic?token=GOLDEN-TOKEN-ABCDEF"},
			Code:     "",
			Host:     "",
			Path:     "",
		},
	}

	docs := listJSON(msgs)
	actual, err := json.MarshalIndent(docs, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	goldenPath := filepath.Join("testdata", "inbox_list.golden.json")
	if os.Getenv("AF_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(goldenPath, actual, 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		t.Logf("updated %s", goldenPath)
		return
	}

	golden, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}

	var actualParsed, goldenParsed any
	if err := json.Unmarshal(actual, &actualParsed); err != nil {
		t.Fatalf("unmarshal actual: %v", err)
	}
	if err := json.Unmarshal(golden, &goldenParsed); err != nil {
		t.Fatalf("unmarshal golden: %v", err)
	}

	if !jsonEqual(actualParsed, goldenParsed) {
		t.Errorf("inbox list output does not match golden file\nactual: %s\ngolden: %s", string(actual), string(golden))
	}
}

func TestContractInboxWait(t *testing.T) {
	msg := local.Message{
		Event:    "message",
		AtRaw:    "2026-06-01T12:00:00Z",
		Seq:      2,
		Provider: "capture",
		Kind:     "email",
		From:     "noreply@example.test",
		To:       []string{"owner@example.test"},
		Subject:  "Your sign in code",
		Text:     "Your verification code is GOLDEN-CODE-123456.",
		HTML:     "<p>Your verification code is <strong>GOLDEN-CODE-123456</strong>.</p>",
		Links:    []string{},
		Code:     "GOLDEN-CODE-123456",
		Host:     "",
		Path:     "",
	}

	doc := messageJSON(msg)
	actual, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	goldenPath := filepath.Join("testdata", "inbox_wait.golden.json")
	if os.Getenv("AF_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(goldenPath, actual, 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		t.Logf("updated %s", goldenPath)
		return
	}

	golden, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}

	var actualParsed, goldenParsed any
	if err := json.Unmarshal(actual, &actualParsed); err != nil {
		t.Fatalf("unmarshal actual: %v", err)
	}
	if err := json.Unmarshal(golden, &goldenParsed); err != nil {
		t.Fatalf("unmarshal golden: %v", err)
	}

	if !jsonEqual(actualParsed, goldenParsed) {
		t.Errorf("inbox wait output does not match golden file\nactual: %s\ngolden: %s", string(actual), string(golden))
	}
}

func TestContractPersonasSession(t *testing.T) {
	bundle := personas.SessionBundle{
		Storage: "cookie",
		Items: []personas.SessionItem{
			{Kind: "cookie", Name: "sb-abcdefghijklmnopqrst-auth-token", Value: "base64-GOLDEN"},
		},
	}

	actual, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	goldenPath := filepath.Join("testdata", "personas_session.golden.json")
	if os.Getenv("AF_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(goldenPath, actual, 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		t.Logf("updated %s", goldenPath)
		return
	}

	golden, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}

	var actualParsed, goldenParsed any
	if err := json.Unmarshal(actual, &actualParsed); err != nil {
		t.Fatalf("unmarshal actual: %v", err)
	}
	if err := json.Unmarshal(golden, &goldenParsed); err != nil {
		t.Fatalf("unmarshal golden: %v", err)
	}

	if !jsonEqual(actualParsed, goldenParsed) {
		t.Errorf("personas session output does not match golden file\nactual: %s\ngolden: %s", string(actual), string(golden))
	}
}

func jsonEqual(a, b any) bool {
	aBytes, _ := json.Marshal(a)
	bBytes, _ := json.Marshal(b)
	return string(aBytes) == string(bBytes)
}
