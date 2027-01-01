// Package modelcalltest reads a prompt in a test.
//
// A Safe has no way to read its text, so that nothing sends it by another way. A test
// therefore reads what a provider would get.
package modelcalltest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/antifailure/antifailure/engine/internal/modelcall"
)

// Read sends a prompt to a server of its own and returns what arrived.
func Read(t testing.TB, prompt modelcall.Safe) (instruction, text string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			System   string
			Messages []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) != 1 {
			t.Errorf("the prompt did not arrive as one message: %v", err)
			return
		}
		instruction, text = body.System, body.Messages[0].Content
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"read"}]}`))
	}))
	defer srv.Close()
	if _, err := modelcall.Send(t.Context(), srv.Client(), modelcall.Provider{Name: "anthropic", BaseURL: srv.URL}, prompt); err != nil {
		t.Errorf("the prompt could not be read: %v", err)
	}
	return instruction, text
}
