package cli

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// Canary values stand in for a real code, link, and body. None of them may
// appear in text or JSON output unless --reveal was given.
const (
	canaryCode  = "CANARY-CODE-777"
	canaryToken = "CANARY-TOKEN-999"
	canaryLink  = "https://app.example.test/magic?token=" + canaryToken
	canaryBody  = "CANARY-BODY-555"
	canaryHTML  = "CANARY-HTML-333"
)

var canaries = []string{canaryCode, canaryToken, canaryBody, canaryHTML}

func canaryMessage() local.Message {
	return local.Message{
		Event:    "message",
		AtRaw:    "2026-06-01T12:00:00Z",
		Seq:      7,
		Provider: "capture",
		Kind:     "email",
		From:     "noreply@example.test",
		To:       []string{"owner@example.test"},
		Subject:  "Your sign in code",
		Text:     "Your code is " + canaryCode + ". " + canaryBody,
		HTML:     "<p>" + canaryHTML + " " + canaryCode + "</p>",
		Links:    []string{canaryLink},
		Code:     canaryCode,
	}
}

func TestRedactedMessageJSON(t *testing.T) {
	bare := local.Message{
		Event:    "message",
		AtRaw:    "2026-06-01T12:00:00Z",
		Seq:      8,
		Provider: "capture",
		Kind:     "email",
		To:       []string{"owner@example.test"},
		Subject:  "Hello",
	}
	cases := []struct {
		name     string
		msg      local.Message
		present  []string
		absent   []string
		redacted []string
	}{
		{
			name:     "every single use value set",
			msg:      canaryMessage(),
			present:  []string{"at", "seq", "provider", "kind", "from", "to", "subject", "links", "link", "code", "text", "html"},
			redacted: []string{"code", "link", "text", "html"},
		},
		{
			name:    "no single use values, empty fields stay absent",
			msg:     bare,
			present: []string{"at", "seq", "provider", "kind", "to", "subject"},
			absent:  []string{"from", "code", "link", "links", "text", "html"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(redactedMessageJSON(messageJSON(tc.msg)))
			require.NoError(t, err)
			for _, c := range canaries {
				require.NotContains(t, string(raw), c)
			}

			var got map[string]any
			require.NoError(t, json.Unmarshal(raw, &got))
			for _, k := range tc.present {
				require.Contains(t, got, k)
			}
			for _, k := range tc.absent {
				require.NotContains(t, got, k)
			}
			for _, k := range tc.redacted {
				require.Equal(t, redactedValue, got[k], "field %s", k)
			}
			if len(tc.msg.Links) > 0 {
				links, ok := got["links"].([]any)
				require.True(t, ok)
				require.Len(t, links, len(tc.msg.Links))
				for _, l := range links {
					require.Equal(t, redactedValue, l)
				}
			}

			require.Equal(t, float64(tc.msg.Seq), got["seq"])
			require.Equal(t, tc.msg.Provider, got["provider"])
			require.Equal(t, tc.msg.Subject, got["subject"])
			require.Equal(t, []any{"owner@example.test"}, got["to"])
		})
	}
}

func TestSummarizeHiddenNeverShowsValues(t *testing.T) {
	cases := []struct {
		name string
		msg  local.Message
		want string
	}{
		{"code only", local.Message{Code: canaryCode}, "code (hidden)"},
		{"one link", local.Message{Links: []string{canaryLink}}, "1 link (hidden)"},
		{
			"code and two links",
			local.Message{Code: canaryCode, Links: []string{canaryLink, canaryLink + "&x=1"}},
			"code (hidden), 2 links (hidden)",
		},
		{"nothing to hide", local.Message{Subject: "Hello"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := summarizeHidden(tc.msg)
			require.Equal(t, tc.want, got)
			for _, v := range []string{canaryCode, canaryToken} {
				for n := 3; n <= len(v); n++ {
					require.NotContains(t, got, v[:n], "prefix of length %d", n)
				}
			}
			if tc.want != "" {
				require.Contains(t, got, "hidden")
			}
		})
	}

	full := canaryMessage()
	require.NotContains(t, containsColumn(full, false), canaryCode)
	require.Equal(t, summarize(full), containsColumn(full, true))
}

func TestRevealedJSONIsTodaysShape(t *testing.T) {
	m := canaryMessage()
	require.Equal(t, messageJSON(m), messageDoc(m, true))
	require.Equal(t, listJSON([]local.Message{m}), listDocs([]local.Message{m}, true))

	revealed, err := json.Marshal(messageDoc(m, true))
	require.NoError(t, err)
	plain, err := json.Marshal(messageJSON(m))
	require.NoError(t, err)
	require.Equal(t, string(plain), string(revealed))
	require.Contains(t, string(revealed), canaryCode)
	require.Contains(t, string(revealed), canaryLink)

	hidden, err := json.Marshal(listDocs([]local.Message{m}, false))
	require.NoError(t, err)
	require.NotContains(t, string(hidden), canaryCode)
	require.Contains(t, string(hidden), redactedValue)
}

func TestWriteGetHidesValuesUnlessRevealed(t *testing.T) {
	m := canaryMessage()

	var buf bytes.Buffer
	writeGet(NewOutput(&buf, &buf), m, false)
	out := buf.String()
	for _, c := range canaries {
		require.NotContains(t, out, c)
	}
	require.Contains(t, out, "From")
	require.Contains(t, out, "owner@example.test")
	require.Contains(t, out, "Code     hidden")
	require.Contains(t, out, "Links    1 hidden")
	require.Contains(t, out, "Body hidden. Rerun with --reveal to print it.")

	buf.Reset()
	writeGet(NewOutput(&buf, &buf), m, true)
	out = buf.String()
	require.Contains(t, out, canaryCode)
	require.Contains(t, out, canaryLink)
	require.Contains(t, out, canaryBody)
	require.NotContains(t, out, "hidden")
}

func TestWriteWaitHidesValuesUnlessRevealed(t *testing.T) {
	m := canaryMessage()
	now, err := time.Parse(time.RFC3339, "2026-06-01T12:00:04Z")
	require.NoError(t, err)

	var buf bytes.Buffer
	writeWait(NewOutput(&buf, &buf), m, false, now)
	out := buf.String()
	for _, c := range canaries {
		require.NotContains(t, out, c)
	}
	require.Contains(t, out, "to owner@example.test")
	require.Contains(t, out, "Issued  4s ago")
	require.Contains(t, out, "Link  hidden (use --reveal to print it)")
	require.Contains(t, out, "Code  hidden (use --reveal to print it)")

	buf.Reset()
	writeWait(NewOutput(&buf, &buf), m, true, now)
	out = buf.String()
	require.Contains(t, out, canaryCode)
	require.Contains(t, out, canaryLink)
	require.NotContains(t, out, "hidden")
	require.NotContains(t, out, "Issued")
}

func TestIssuedAgo(t *testing.T) {
	now, err := time.Parse(time.RFC3339, "2026-06-01T12:00:04Z")
	require.NoError(t, err)
	cases := []struct {
		name string
		at   string
		want string
	}{
		{"four seconds", "2026-06-01T12:00:00Z", "4s ago"},
		{"in the future is zero", "2026-06-01T12:00:09Z", "0s ago"},
		{"unparseable is omitted", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, issuedAgo(local.Message{AtRaw: tc.at}, now))
		})
	}
}
