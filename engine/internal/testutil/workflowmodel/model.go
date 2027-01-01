// Package workflowmodel serves scripted provider responses for live runner tests.
package workflowmodel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Use supplies the fixtures' actions and screen readings
// through the runner's provider interface, without a live account.
func Use(t *testing.T) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		answer := answerFor(request.Messages[0].Content)
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"content":     []map[string]string{{"type": "text", "text": answer}},
			"stop_reason": "end_turn",
		}); err != nil {
			t.Errorf("writing the fixture model response: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("ANTHROPIC_API_KEY", "AF_FAKE_SHOP_MODEL")
	t.Setenv("ANTHROPIC_BASE_URL", server.URL)
}

func answerFor(prompt string) string {
	if strings.Contains(prompt, "The task:") {
		switch {
		case strings.Contains(prompt, "The task: Continue to"):
			return `{"action":"click","target":"Continue","why":"Follow the link"}`
		case strings.Contains(prompt, "The task: Sign in to Ledger") && strings.Contains(prompt, "- Email address ("):
			return ledgerAction(prompt)
		case strings.Contains(prompt, "The task: Add an order"):
			return `{"action":"click","target":"Add order","why":"Submit the order"}`
		case strings.Contains(prompt, "The task: Show the receipt") && !strings.Contains(prompt, "Paid in coins"):
			return `{"action":"click","target":"Show the receipt","why":"Read the payment"}`
		default:
			return `{"action":"done","why":"Read the current page"}`
		}
	}
	screen, claim, first := strings.Cut(prompt, "The sentences:")
	if !first {
		screen, claim, _ = strings.Cut(prompt, "The claim:")
	}
	for _, quote := range []string{"Paid in cash at the counter", "Order added", "Dashboard", "Orders", "thank you", "Welcome back", "The account is created and the session is signed in."} {
		if strings.Contains(screen, quote) && strings.Contains(strings.ToLower(claim), strings.ToLower(quote)) {
			if !first {
				return "VERDICT: true"
			}
			return `{"answers":[{"n":1,"answer":"met","quotes":["` + quote + `"]}]}`
		}
	}
	if strings.Contains(claim, "Your order has shipped") && strings.Contains(screen, "Welcome back") {
		if !first {
			return "VERDICT: false"
		}
		return `{"answers":[{"n":1,"answer":"not met","quotes":["Welcome back"]}]}`
	}
	if strings.HasPrefix(prompt, "You check a claim") {
		return "VERDICT: open"
	}
	return `{"answers":[{"n":1,"answer":"cannot tell","quotes":[]}]}`
}

func ledgerAction(prompt string) string {
	for _, line := range strings.Split(prompt, "\n") {
		if strings.HasSuffix(line, " already filled") {
			continue
		}
		switch {
		case strings.HasPrefix(line, "- Email address ("):
			return `{"action":"fill","target":"Email address","value":"ada@example.test","why":"Enter the email"}`
		case strings.HasPrefix(line, "- Password ("):
			return `{"action":"fill","target":"Password","value":"AF_FAKE_LEDGER_PASSWORD","why":"Enter the password"}`
		case strings.HasPrefix(line, "- I accept the terms ("):
			return `{"action":"fill","target":"I accept the terms","value":"true","why":"Accept terms"}`
		}
	}
	return `{"action":"click","target":"Sign in","why":"Submit the form"}`
}
