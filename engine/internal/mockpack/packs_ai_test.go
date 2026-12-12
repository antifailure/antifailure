package mockpack_test

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// These tests hold the openai and anthropic packs to the shapes the official
// SDKs decode. Each one answers the way the sidecar does, then checks the
// fields an SDK reads (presence and JSON kind), decodes the body into a struct
// that mirrors the SDK model, and for streams parses the events and checks
// their order and identifiers. The expected shapes are in each pack's sources
// array.

const (
	aiText       = "This is a synthetic response from the Antifailure mock pack. No model was called."
	aiDelta1     = "This is a synthetic response from the Antifailure mock pack."
	aiDelta2     = " No model was called."
	aiTranscript = "This is a synthetic transcript from the Antifailure mock pack."
	aiOpenAI     = "api.openai.com"
	aiAzure      = "myres.openai.azure.com"
	aiAnthropic  = "api.anthropic.com"
)

func aiEngine(t *testing.T) *mockpack.Engine {
	t.Helper()
	packs, err := mockpack.Builtin()
	require.NoError(t, err)
	return mockpack.New(packs)
}

// aiCall answers one request and returns the answer. A miss fails the test,
// because every route in these packs is expected to answer.
func aiCall(t *testing.T, e *mockpack.Engine, host, method, path, body string) mockpack.Response {
	t.Helper()
	resp, ok := e.AnswerRequest(mockpack.Request{Host: host, Method: method, Path: path, Body: []byte(body)})
	require.Truef(t, ok, "no route answered %s %s on %s", method, path, host)
	return resp
}

func requireHeader(t *testing.T, resp mockpack.Response, name, want string) {
	t.Helper()
	require.Equalf(t, want, resp.Headers[name], "%s header", name)
}

// requireShape asserts that obj has each key with the JSON kind the SDK reads.
// The kind "null" is a field the SDK models as nullable: it must still be sent.
func requireShape(t *testing.T, where string, obj map[string]any, want map[string]string) {
	t.Helper()
	for key, kind := range want {
		value, present := obj[key]
		require.Truef(t, present, "%s is missing %q", where, key)
		require.Truef(t, hasKind(value, kind), "%s: %q is %v, want %s", where, key, value, kind)
	}
}

func hasKind(v any, kind string) bool {
	switch kind {
	case "string":
		_, ok := v.(string)
		return ok
	case "number":
		_, ok := v.(float64)
		return ok
	case "bool":
		_, ok := v.(bool)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "null":
		return v == nil
	case "string|null":
		if v == nil {
			return true
		}
		_, ok := v.(string)
		return ok
	}
	return false
}

func objectOf(t *testing.T, where string, raw []byte) map[string]any {
	t.Helper()
	var obj map[string]any
	require.NoErrorf(t, json.Unmarshal(raw, &obj), "%s is not one JSON object: %s", where, raw)
	return obj
}

func subObject(t *testing.T, where string, obj map[string]any, key string) map[string]any {
	t.Helper()
	v, ok := obj[key].(map[string]any)
	require.Truef(t, ok, "%s.%s is not an object", where, key)
	return v
}

func subArray(t *testing.T, where string, obj map[string]any, key string) []any {
	t.Helper()
	v, ok := obj[key].([]any)
	require.Truef(t, ok, "%s.%s is not an array", where, key)
	return v
}

func firstObject(t *testing.T, where string, arr []any) map[string]any {
	t.Helper()
	require.NotEmptyf(t, arr, "%s is empty", where)
	v, ok := arr[0].(map[string]any)
	require.Truef(t, ok, "%s[0] is not an object", where)
	return v
}

// sseBlock is one event of a text/event-stream body. Event is empty for a
// stream that carries only data lines, as chat completions do.
type sseBlock struct {
	event string
	data  string
}

// parseSSE splits a server-sent events body on its blank lines and reads the
// event: and data: lines of each block. Any other kind of line fails the test.
func parseSSE(t *testing.T, body string) []sseBlock {
	t.Helper()
	require.True(t, strings.HasSuffix(body, "\n\n"), "every event ends with a blank line")
	var out []sseBlock
	for _, raw := range strings.Split(strings.TrimSuffix(body, "\n\n"), "\n\n") {
		var b sseBlock
		for _, line := range strings.Split(raw, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				b.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				b.data = strings.TrimPrefix(line, "data: ")
			default:
				t.Fatalf("line %q is neither an event: nor a data: line", line)
			}
		}
		if b.data != "[DONE]" {
			require.Truef(t, json.Valid([]byte(b.data)), "data is not valid JSON: %s", b.data)
		}
		out = append(out, b)
	}
	return out
}

// chatCompletion mirrors the ChatCompletion model. Pointers are the fields the
// SDK models as nullable.
type chatCompletion struct {
	ID                string `json:"id"`
	Object            string `json:"object"`
	Created           int64  `json:"created"`
	Model             string `json:"model"`
	SystemFingerprint string `json:"system_fingerprint"`
	Choices           []struct {
		Index   int `json:"index"`
		Message struct {
			Role    string  `json:"role"`
			Content *string `json:"content"`
			Refusal *string `json:"refusal"`
		} `json:"message"`
		FinishReason string  `json:"finish_reason"`
		Logprobs     *string `json:"logprobs"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

// anthropicMessage mirrors the Message model the Messages API returns.
type anthropicMessage struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Role       string `json:"role"`
	Model      string `json:"model"`
	StopReason string `json:"stop_reason"`
	Content    []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Usage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// embeddingList mirrors the list the embeddings route returns.
type embeddingList struct {
	Object string `json:"object"`
	Model  string `json:"model"`
	Data   []struct {
		Object    string          `json:"object"`
		Index     int             `json:"index"`
		Embedding json.RawMessage `json:"embedding"`
	} `json:"data"`
}

// packs as a whole

func TestAIPacks_LoadFromBuiltinWithTheirHostsAndProvenance(t *testing.T) {
	t.Parallel()
	packs, err := mockpack.Builtin()
	require.NoError(t, err)

	byName := map[string]mockpack.Pack{}
	for _, p := range packs {
		byName[p.Name] = p
	}
	require.Contains(t, byName, "openai")
	require.Contains(t, byName, "anthropic")
	require.Contains(t, byName, "stripe", "the shipped Stripe pack still loads beside them")
	require.Equal(t, []string{"api.openai.com", "*.openai.azure.com"}, byName["openai"].Hosts)
	require.Equal(t, []string{"api.anthropic.com"}, byName["anthropic"].Hosts)

	for _, name := range []string{"openai", "anthropic"} {
		p := byName[name]
		require.NotEmptyf(t, p.Description, "%s has a description", name)
		require.NotEmptyf(t, p.Sources, "%s names the sources its shapes were checked against", name)
		for _, s := range p.Sources {
			require.Containsf(t, s, "2026-12-11", "%s source %q carries the date it was checked", name, s)
		}
	}

	e := mockpack.New(packs)
	for _, host := range []string{"api.openai.com", "myres.openai.azure.com", "api.anthropic.com"} {
		require.Truef(t, e.Handles(host), "%s is answered", host)
	}
	require.False(t, e.Handles("example.test"))
	p, ok := e.PackFor("myres.openai.azure.com")
	require.True(t, ok)
	require.Equal(t, "openai", p.Name)
}

// keyLike are the shapes of a real provider key. No pack may carry one, because
// a pack is shipped in the engine image and read by everyone who runs it.
var keyLike = []*regexp.Regexp{
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`Bearer `),
}

func TestAIPacks_NoPackCarriesAKeyLikeString(t *testing.T) {
	t.Parallel()
	raw, err := mockpack.BuiltinJSON()
	require.NoError(t, err)
	for name, text := range raw {
		for _, re := range keyLike {
			require.Falsef(t, re.MatchString(text), "pack %s contains something shaped like a key (%s)", name, re)
		}
	}
}

// echoPattern finds every {request.x} placeholder in a pack.
var echoPattern = regexp.MustCompile(`\{request\.([^}]*)\}`)

// The model is the one request field a mock may echo, because an application
// reads it back. Prompts and messages are never echoed, so a response or a log
// line cannot carry what the application sent.
func TestAIPacks_EchoNothingFromTheRequestButTheModel(t *testing.T) {
	t.Parallel()
	raw, err := mockpack.BuiltinJSON()
	require.NoError(t, err)
	for _, name := range []string{"openai", "anthropic"} {
		text, ok := raw[name]
		require.Truef(t, ok, "pack %s is built in", name)
		for _, m := range echoPattern.FindAllStringSubmatch(text, -1) {
			require.Equalf(t, "model", m[1], "pack %s echoes request field %q into a response", name, m[1])
		}
	}
}

// OpenAI chat completions

func TestChat_NonStreamingAnswerHasEveryFieldTheSDKReads(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)
	resp := aiCall(t, e, aiOpenAI, "POST", "/v1/chat/completions",
		`{"model":"gpt-afmock","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, 200, resp.Status)
	requireHeader(t, resp, "Content-Type", "application/json")

	var got chatCompletion
	require.NoError(t, json.Unmarshal(resp.Body, &got))
	require.True(t, strings.HasPrefix(got.ID, "chatcmpl-"), "id is %q", got.ID)
	require.Equal(t, "chat.completion", got.Object)
	require.Equal(t, "gpt-afmock", got.Model)
	require.Greater(t, got.Created, int64(0))
	require.Len(t, got.Choices, 1)
	require.NotNil(t, got.Choices[0].Message.Content)
	require.Equal(t, aiText, *got.Choices[0].Message.Content)
	require.Equal(t, "assistant", got.Choices[0].Message.Role)
	require.Equal(t, "stop", got.Choices[0].FinishReason)
	require.Equal(t, 31, got.Usage.TotalTokens)

	obj := objectOf(t, "chat completion", resp.Body)
	requireShape(t, "chat completion", obj, map[string]string{
		"id": "string", "object": "string", "created": "number", "model": "string",
		"system_fingerprint": "string", "service_tier": "string", "choices": "array", "usage": "object",
	})
	choice := firstObject(t, "chat completion choices", subArray(t, "chat completion", obj, "choices"))
	requireShape(t, "chat completion choice", choice, map[string]string{
		"index": "number", "finish_reason": "string", "logprobs": "null", "message": "object",
	})
	message := subObject(t, "chat completion choice", choice, "message")
	requireShape(t, "chat completion message", message, map[string]string{
		"role": "string", "content": "string", "refusal": "null", "annotations": "array",
	})
	requireShape(t, "chat completion usage", subObject(t, "chat completion", obj, "usage"), map[string]string{
		"prompt_tokens": "number", "completion_tokens": "number", "total_tokens": "number",
		"prompt_tokens_details": "object", "completion_tokens_details": "object",
	})
}

func TestChat_ResponseFormatChangesOnlyTheContent(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)

	jsonMode := aiCall(t, e, aiOpenAI, "POST", "/v1/chat/completions",
		`{"model":"gpt-afmock","response_format":{"type":"json_object"},"messages":[]}`)
	var got chatCompletion
	require.NoError(t, json.Unmarshal(jsonMode.Body, &got))
	require.NotNil(t, got.Choices[0].Message.Content)
	var inner map[string]any
	require.NoError(t, json.Unmarshal([]byte(*got.Choices[0].Message.Content), &inner),
		"json_object content is JSON text inside the string")
	require.Equal(t, true, inner["synthetic"])
	require.Equal(t, "antifailure-mock", inner["source"])

	schema := aiCall(t, e, aiOpenAI, "POST", "/v1/chat/completions",
		`{"model":"gpt-afmock","response_format":{"type":"json_schema","json_schema":{}},"messages":[]}`)
	require.NoError(t, json.Unmarshal(schema.Body, &got))
	require.Equal(t, "{}", *got.Choices[0].Message.Content)
}

func TestChat_StreamingChunksShareOneIDAndEndWithDone(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, body string
		withUsage  bool
	}{
		{"stream", `{"model":"gpt-afmock","stream":true}`, false},
		{"stream with usage", `{"model":"gpt-afmock","stream":true,"stream_options":{"include_usage":true}}`, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := aiEngine(t)
			resp := aiCall(t, e, aiOpenAI, "POST", "/v1/chat/completions", c.body)
			require.Equal(t, 200, resp.Status)
			requireHeader(t, resp, "Content-Type", "text/event-stream")
			requireHeader(t, resp, "Cache-Control", "no-cache")

			blocks := parseSSE(t, string(resp.Body))
			require.NotEmpty(t, blocks)
			require.Equal(t, "[DONE]", blocks[len(blocks)-1].data, "a chat stream ends with [DONE]")

			var id, text string
			finishes := 0
			for i, b := range blocks[:len(blocks)-1] {
				where := fmt.Sprintf("chunk %d", i)
				require.Empty(t, b.event, "chat chunks carry no event line")
				obj := objectOf(t, where, []byte(b.data))
				requireShape(t, where, obj, map[string]string{
					"id": "string", "object": "string", "created": "number", "model": "string", "choices": "array",
				})
				require.Equal(t, "chat.completion.chunk", obj["object"])
				cid := obj["id"].(string)
				if id == "" {
					id = cid
				}
				require.Equal(t, id, cid, "every chunk carries the same id")

				choices := subArray(t, where, obj, "choices")
				if len(choices) == 0 {
					// The usage chunk the caller asked for: no choices, only usage.
					require.True(t, c.withUsage && i == len(blocks)-2, "only the final usage chunk has no choices")
					requireShape(t, where, subObject(t, where, obj, "usage"), map[string]string{
						"prompt_tokens": "number", "completion_tokens": "number", "total_tokens": "number",
					})
					continue
				}
				choice := firstObject(t, where, choices)
				delta := subObject(t, where, choice, "delta")
				if s, ok := delta["content"].(string); ok {
					text += s
				}
				if fr, ok := choice["finish_reason"].(string); ok {
					finishes++
					require.Equal(t, "stop", fr)
				}
				if c.withUsage {
					requireShape(t, where, obj, map[string]string{"usage": "null"})
				} else {
					_, has := obj["usage"]
					require.False(t, has, "usage is only sent when asked for")
				}
			}

			require.Equal(t, aiText, text, "the deltas add up to the non-streamed answer")
			require.Equal(t, 1, finishes, "exactly one chunk says why the answer stopped")
			if c.withUsage {
				usageChunks := 0
				for _, b := range blocks[:len(blocks)-1] {
					if strings.Contains(b.data, `"usage":{`) {
						usageChunks++
					}
				}
				require.Equal(t, 1, usageChunks, "exactly one chunk carries the usage object")
			}
		})
	}
}

// OpenAI responses

func TestResponses_NonStreamingAnswerHasEveryFieldTheSDKReads(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)
	resp := aiCall(t, e, aiOpenAI, "POST", "/v1/responses", `{"model":"gpt-afmock","input":"hi"}`)
	require.Equal(t, 200, resp.Status)
	requireHeader(t, resp, "Content-Type", "application/json")

	obj := objectOf(t, "response", resp.Body)
	requireShape(t, "response", obj, map[string]string{
		"id": "string", "object": "string", "created_at": "number", "status": "string",
		"completed_at": "number", "error": "null", "incomplete_details": "null", "instructions": "null",
		"model": "string", "output": "array", "parallel_tool_calls": "bool", "tools": "array",
		"tool_choice": "string", "top_p": "number", "temperature": "number", "store": "bool",
		"truncation": "string", "usage": "object", "metadata": "object",
	})
	require.Equal(t, "response", obj["object"])
	require.Equal(t, "completed", obj["status"])
	require.Equal(t, "gpt-afmock", obj["model"])
	require.True(t, strings.HasPrefix(obj["id"].(string), "resp_"))

	item := firstObject(t, "response output", subArray(t, "response", obj, "output"))
	requireShape(t, "response output item", item, map[string]string{
		"type": "string", "id": "string", "status": "string", "role": "string", "content": "array",
	})
	require.True(t, strings.HasPrefix(item["id"].(string), "msg_"))
	part := firstObject(t, "response output content", subArray(t, "output item", item, "content"))
	require.Equal(t, "output_text", part["type"])
	require.Equal(t, aiText, part["text"])
}

func TestResponses_StreamingEventsAreInOrderWithOneResponseID(t *testing.T) {
	t.Parallel()
	want := []string{
		"response.created", "response.in_progress", "response.output_item.added",
		"response.content_part.added", "response.output_text.delta", "response.output_text.delta",
		"response.output_text.done", "response.content_part.done", "response.output_item.done",
		"response.completed",
	}
	e := aiEngine(t)
	resp := aiCall(t, e, aiOpenAI, "POST", "/v1/responses", `{"model":"gpt-afmock","stream":true,"input":"hi"}`)
	requireHeader(t, resp, "Content-Type", "text/event-stream")

	blocks := parseSSE(t, string(resp.Body))
	require.Len(t, blocks, len(want))

	var respID, msgID, text string
	for i, b := range blocks {
		where := fmt.Sprintf("event %d", i)
		require.Equal(t, want[i], b.event, "event order")
		require.NotEqual(t, "[DONE]", b.data, "a Responses stream has no [DONE] line")
		obj := objectOf(t, where, []byte(b.data))
		require.Equal(t, b.event, obj["type"], "the data type equals the event name")
		require.Equal(t, float64(i+1), obj["sequence_number"], "sequence numbers count up from one")

		if r, ok := obj["response"].(map[string]any); ok {
			rid, _ := r["id"].(string)
			require.True(t, strings.HasPrefix(rid, "resp_"), "response id is %q", rid)
			if respID == "" {
				respID = rid
			}
			require.Equal(t, respID, rid, "every response event carries the same response id")
		}
		if item, ok := obj["item"].(map[string]any); ok {
			mid, _ := item["id"].(string)
			require.True(t, strings.HasPrefix(mid, "msg_"), "item id is %q", mid)
			if msgID == "" {
				msgID = mid
			}
			require.Equal(t, msgID, mid)
		}
		if itemID, ok := obj["item_id"].(string); ok {
			require.Equal(t, msgID, itemID, "content events name the message item")
		}
		if d, ok := obj["delta"].(string); ok {
			text += d
		}
	}
	require.Equal(t, aiText, text)

	final := objectOf(t, "response.completed", []byte(blocks[len(blocks)-1].data))
	completed := subObject(t, "response.completed", final, "response")
	require.Equal(t, "completed", completed["status"])
	requireShape(t, "completed response", completed, map[string]string{"usage": "object", "completed_at": "number"})
}

// embeddings

// expectedEmbedding is the deterministic vector the pack ships, computed the way
// the pack file was generated.
func expectedEmbedding(i int) float64 {
	v := float64(((i*7919)%2001)-1000) / 100000.0
	return math.Round(v*1e6) / 1e6
}

func TestEmbeddings_DefaultAndFloatAnswersAre1536Numbers(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)
	for _, body := range []string{
		`{"model":"text-embedding-afmock","input":"hi"}`,
		`{"model":"text-embedding-afmock","input":"hi","encoding_format":"float"}`,
	} {
		resp := aiCall(t, e, aiOpenAI, "POST", "/v1/embeddings", body)
		require.Equal(t, 200, resp.Status)
		requireHeader(t, resp, "Content-Type", "application/json")

		obj := objectOf(t, "embeddings", resp.Body)
		requireShape(t, "embeddings", obj, map[string]string{"object": "string", "data": "array", "model": "string", "usage": "object"})
		var list embeddingList
		require.NoError(t, json.Unmarshal(resp.Body, &list))
		require.Len(t, list.Data, 1)
		var vector []float64
		require.NoError(t, json.Unmarshal(list.Data[0].Embedding, &vector), "float answer carries numbers")
		require.Len(t, vector, 1536)
		for i, v := range vector {
			require.InDeltaf(t, expectedEmbedding(i), v, 1e-9, "value %d", i)
		}
	}
}

func TestEmbeddings_Base64AnswerDecodesToTheSameVector(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)
	floats := aiCall(t, e, aiOpenAI, "POST", "/v1/embeddings", `{"model":"text-embedding-afmock","input":"hi"}`)
	var fl embeddingList
	require.NoError(t, json.Unmarshal(floats.Body, &fl))
	var vector []float64
	require.NoError(t, json.Unmarshal(fl.Data[0].Embedding, &vector))

	b64 := aiCall(t, e, aiOpenAI, "POST", "/v1/embeddings",
		`{"model":"text-embedding-afmock","input":"hi","encoding_format":"base64"}`)
	var bl embeddingList
	require.NoError(t, json.Unmarshal(b64.Body, &bl))
	var encoded string
	require.NoError(t, json.Unmarshal(bl.Data[0].Embedding, &encoded), "base64 answer carries one string")

	raw, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	require.Len(t, raw, 1536*4, "1536 little endian float32 values")
	for i := range vector {
		got := math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
		require.InDeltaf(t, vector[i], float64(got), 1e-6, "value %d", i)
	}
}

// speech

func audioMagic(format string) func([]byte) bool {
	return map[string]func([]byte) bool{
		"mp3": func(b []byte) bool {
			return bytes.HasPrefix(b, []byte("ID3")) || (len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFB)
		},
		"opus": func(b []byte) bool { return bytes.HasPrefix(b, []byte("OggS")) },
		"aac":  func(b []byte) bool { return len(b) >= 2 && b[0] == 0xFF && b[1] == 0xF1 },
		"flac": func(b []byte) bool { return bytes.HasPrefix(b, []byte("fLaC")) },
		"wav": func(b []byte) bool {
			return len(b) >= 12 && bytes.HasPrefix(b, []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WAVE"))
		},
		"pcm": func(b []byte) bool { return len(b) == 4800 && len(b)%2 == 0 },
	}[format]
}

func TestSpeech_EachFormatHasItsMagicAndContentType(t *testing.T) {
	t.Parallel()
	cases := []struct{ format, contentType, body string }{
		{"mp3", "audio/mpeg", `{"model":"tts-afmock","input":"hi","voice":"alloy"}`},
		{"mp3", "audio/mpeg", `{"model":"tts-afmock","input":"hi","voice":"alloy","response_format":"mp3"}`},
		{"opus", "audio/opus", `{"model":"tts-afmock","input":"hi","voice":"alloy","response_format":"opus"}`},
		{"aac", "audio/aac", `{"model":"tts-afmock","input":"hi","voice":"alloy","response_format":"aac"}`},
		{"flac", "audio/flac", `{"model":"tts-afmock","input":"hi","voice":"alloy","response_format":"flac"}`},
		{"wav", "audio/wav", `{"model":"tts-afmock","input":"hi","voice":"alloy","response_format":"wav"}`},
		{"pcm", "audio/pcm", `{"model":"tts-afmock","input":"hi","voice":"alloy","response_format":"pcm"}`},
	}
	e := aiEngine(t)
	for _, c := range cases {
		resp := aiCall(t, e, aiOpenAI, "POST", "/v1/audio/speech", c.body)
		require.Equalf(t, 200, resp.Status, "%s status", c.format)
		requireHeader(t, resp, "Content-Type", c.contentType)
		require.Truef(t, audioMagic(c.format)(resp.Body), "%s bytes do not start with its magic (%x)", c.format, resp.Body[:min(12, len(resp.Body))])
	}
}

// transcription

func TestTranscription_MultipartFieldsChooseTheFormat(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, format, prefix string
		contentType          string
		json                 bool
	}{
		{"absent", "", "", "application/json", true},
		{"json", "json", "", "application/json", true},
		{"verbose_json", "verbose_json", "", "application/json", true},
		{"text", "text", aiTranscript, "text/plain", false},
		{"srt", "srt", "1\n00:00:00,000 --> 00:00:01,000\n", "text/plain", false},
		{"vtt", "vtt", "WEBVTT\n\n00:00:00.000 --> 00:00:01.000\n", "text/plain", false},
	}
	e := aiEngine(t)
	for _, c := range cases {
		parts := []formPart{
			{name: "file", filename: "clip.wav", value: "AUDIO-MARKER-NOT-ECHOED"},
			{name: "model", value: "whisper-afmock"},
		}
		if c.format != "" {
			parts = append(parts, formPart{name: "response_format", value: c.format})
		}
		body := multipartForm("afTranscribe9d2", parts...)
		resp := aiCall(t, e, aiOpenAI, "POST", "/v1/audio/transcriptions", body)
		require.Equalf(t, 200, resp.Status, "%s status", c.name)
		requireHeader(t, resp, "Content-Type", c.contentType)
		require.NotContainsf(t, string(resp.Body), "AUDIO-MARKER", "%s: the upload is never echoed", c.name)

		if c.json {
			obj := objectOf(t, c.name, resp.Body)
			require.Equalf(t, aiTranscript, obj["text"], "%s text", c.name)
			if c.format == "verbose_json" {
				require.Equal(t, "transcribe", obj["task"])
				require.NotEmpty(t, subArray(t, c.name, obj, "words"))
				require.NotEmpty(t, subArray(t, c.name, obj, "segments"))
			} else {
				requireShape(t, c.name, obj, map[string]string{"text": "string", "usage": "object"})
			}
			continue
		}
		require.Truef(t, strings.HasPrefix(string(resp.Body), c.prefix), "%s body is %q", c.name, resp.Body)
	}
}

// images

func TestImages_DefaultIsADecodablePNGAndURLIsTheNamedPlaceholder(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)

	resp := aiCall(t, e, aiOpenAI, "POST", "/v1/images/generations", `{"model":"gpt-image-afmock","prompt":"a cat"}`)
	require.Equal(t, 200, resp.Status)
	obj := objectOf(t, "images", resp.Body)
	requireShape(t, "images", obj, map[string]string{"created": "number", "data": "array", "usage": "object"})
	item := firstObject(t, "images data", subArray(t, "images", obj, "data"))
	b64, ok := item["b64_json"].(string)
	require.True(t, ok)
	raw, err := base64.StdEncoding.DecodeString(b64)
	require.NoError(t, err)
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	require.NoError(t, err, "the image decodes as a PNG")
	require.Equal(t, 1, cfg.Width)
	require.Equal(t, 1, cfg.Height)

	urlResp := aiCall(t, e, aiOpenAI, "POST", "/v1/images/generations",
		`{"model":"gpt-image-afmock","prompt":"a cat","response_format":"url"}`)
	urlObj := objectOf(t, "images url", urlResp.Body)
	urlItem := firstObject(t, "images url data", subArray(t, "images url", urlObj, "data"))
	require.Equal(t, "https://mock.antifailure.invalid/images/mock.png", urlItem["url"])
}

// models

func TestModels_ListAndRetrieveInEachProvidersShape(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)

	list := objectOf(t, "openai models", aiCall(t, e, aiOpenAI, "GET", "/v1/models", "").Body)
	require.Equal(t, "list", list["object"])
	require.Len(t, subArray(t, "openai models", list, "data"), 3)

	one := aiCall(t, e, aiOpenAI, "GET", "/v1/models/gpt-afmock", "")
	obj := objectOf(t, "openai model", one.Body)
	requireShape(t, "openai model", obj, map[string]string{
		"id": "string", "object": "string", "created": "number", "owned_by": "string", "shutdown_date": "null",
	})
	require.Equal(t, "gpt-afmock", obj["id"])

	aList := objectOf(t, "anthropic models", aiCall(t, e, aiAnthropic, "GET", "/v1/models", "").Body)
	requireShape(t, "anthropic models", aList, map[string]string{
		"data": "array", "first_id": "string", "has_more": "bool", "last_id": "string",
	})

	aOne := aiCall(t, e, aiAnthropic, "GET", "/v1/models/claude-afmock", "")
	aObj := objectOf(t, "anthropic model", aOne.Body)
	requireShape(t, "anthropic model", aObj, map[string]string{
		"id": "string", "type": "string", "display_name": "string", "created_at": "string",
	})
	require.Equal(t, "claude-afmock", aObj["id"])
}

// Azure

// Azure takes the same calls under a deployment path, so the same route
// answers both, and the answer has the same shape.
func TestAzureDeploymentPaths_AnswerWithTheOpenAIShapes(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)

	chat := aiCall(t, e, aiAzure, "POST", "/openai/deployments/gpt-afmock/chat/completions",
		`{"messages":[{"role":"user","content":"hi"}]}`)
	var got chatCompletion
	require.NoError(t, json.Unmarshal(chat.Body, &got))
	require.True(t, strings.HasPrefix(got.ID, "chatcmpl-"))
	require.Equal(t, aiText, *got.Choices[0].Message.Content)

	emb := aiCall(t, e, aiAzure, "POST", "/openai/deployments/emb-afmock/embeddings", `{"input":"hi"}`)
	var list embeddingList
	require.NoError(t, json.Unmarshal(emb.Body, &list))
	require.Len(t, list.Data, 1)

	speech := aiCall(t, e, aiAzure, "POST", "/openai/deployments/tts-afmock/audio/speech",
		`{"input":"hi","response_format":"wav"}`)
	require.Equal(t, 200, speech.Status)
	require.True(t, audioMagic("wav")(speech.Body))

	img := aiCall(t, e, aiAzure, "POST", "/openai/deployments/img-afmock/images/generations", `{"prompt":"a cat"}`)
	require.Equal(t, 200, img.Status)
}

// Anthropic

func TestAnthropic_MessageHasEveryFieldTheSDKReads(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)
	resp := aiCall(t, e, aiAnthropic, "POST", "/v1/messages",
		`{"model":"claude-afmock","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, 200, resp.Status)
	requireHeader(t, resp, "Content-Type", "application/json")
	require.True(t, strings.HasPrefix(resp.Headers["request-id"], "req_"), "every answer names a request id")

	var got anthropicMessage
	require.NoError(t, json.Unmarshal(resp.Body, &got))
	require.True(t, strings.HasPrefix(got.ID, "msg_"))
	require.Equal(t, "message", got.Type)
	require.Equal(t, "assistant", got.Role)
	require.Equal(t, "claude-afmock", got.Model)
	require.Equal(t, "end_turn", got.StopReason)
	require.Len(t, got.Content, 1)
	require.Equal(t, "text", got.Content[0].Type)
	require.Equal(t, aiText, got.Content[0].Text)
	require.Equal(t, 15, got.Usage.OutputTokens)

	obj := objectOf(t, "message", resp.Body)
	requireShape(t, "message", obj, map[string]string{
		"id": "string", "type": "string", "role": "string", "model": "string", "content": "array",
		"stop_reason": "string", "stop_sequence": "null", "usage": "object",
	})
	requireShape(t, "message usage", subObject(t, "message", obj, "usage"), map[string]string{
		"input_tokens": "number", "output_tokens": "number",
		"cache_creation_input_tokens": "number", "cache_read_input_tokens": "number",
	})
}

func TestAnthropic_StreamEventsAreInOrderAndCarryOneMessageID(t *testing.T) {
	t.Parallel()
	want := []string{
		"message_start", "content_block_start", "ping", "content_block_delta", "content_block_delta",
		"content_block_stop", "message_delta", "message_stop",
	}
	e := aiEngine(t)
	resp := aiCall(t, e, aiAnthropic, "POST", "/v1/messages",
		`{"model":"claude-afmock","stream":true,"max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	requireHeader(t, resp, "Content-Type", "text/event-stream")

	blocks := parseSSE(t, string(resp.Body))
	require.Len(t, blocks, len(want))

	var msgID, text string
	for i, b := range blocks {
		where := fmt.Sprintf("event %d", i)
		require.Equal(t, want[i], b.event, "event order")
		obj := objectOf(t, where, []byte(b.data))
		require.Equal(t, b.event, obj["type"], "the data type equals the event name")

		if msg, ok := obj["message"].(map[string]any); ok {
			id, _ := msg["id"].(string)
			require.True(t, strings.HasPrefix(id, "msg_"), "message id is %q", id)
			msgID = id
			requireShape(t, where, msg, map[string]string{
				"id": "string", "type": "string", "role": "string", "model": "string", "content": "array",
				"stop_reason": "null", "stop_sequence": "null", "usage": "object",
			})
		}
		if delta, ok := obj["delta"].(map[string]any); ok {
			if s, ok := delta["text"].(string); ok {
				text += s
			}
			if sr, ok := delta["stop_reason"].(string); ok {
				require.Equal(t, "end_turn", sr)
			}
		}
	}
	require.NotEmpty(t, msgID, "message_start names the message")
	require.Equal(t, aiText, text, "the text deltas add up to the non-streamed answer")
}

func TestAnthropic_CountTokensAnswersWithAnInputCount(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)
	resp := aiCall(t, e, aiAnthropic, "POST", "/v1/messages/count_tokens",
		`{"model":"claude-afmock","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, 200, resp.Status)
	obj := objectOf(t, "count_tokens", resp.Body)
	requireShape(t, "count_tokens", obj, map[string]string{"input_tokens": "number"})
}

// hygiene for the new packs' answers

// TestAIPacks_AnswersNeverCarryTheApplicationsText answers every route with a
// prompt the test can recognise, and checks that the prompt does not come back
// in any answer, header or event.
func TestAIPacks_AnswersNeverCarryTheApplicationsText(t *testing.T) {
	t.Parallel()
	const secret = "PROMPT-MARKER-NEVER-ECHOED-5a1f"
	e := aiEngine(t)
	answers := []mockpack.Response{
		aiCall(t, e, aiOpenAI, "POST", "/v1/chat/completions",
			`{"model":"gpt-afmock","messages":[{"role":"user","content":"`+secret+`"}]}`),
		aiCall(t, e, aiOpenAI, "POST", "/v1/chat/completions",
			`{"model":"gpt-afmock","stream":true,"messages":[{"role":"user","content":"`+secret+`"}]}`),
		aiCall(t, e, aiOpenAI, "POST", "/v1/responses", `{"model":"gpt-afmock","input":"`+secret+`"}`),
		aiCall(t, e, aiOpenAI, "POST", "/v1/embeddings", `{"model":"emb-afmock","input":"`+secret+`"}`),
		aiCall(t, e, aiAnthropic, "POST", "/v1/messages",
			`{"model":"claude-afmock","messages":[{"role":"user","content":"`+secret+`"}]}`),
		aiCall(t, e, aiAnthropic, "POST", "/v1/messages",
			`{"model":"claude-afmock","stream":true,"messages":[{"role":"user","content":"`+secret+`"}]}`),
	}
	for i, a := range answers {
		require.NotContainsf(t, string(a.Body), secret, "answer %d carries the prompt", i)
		for name, value := range a.Headers {
			require.NotContainsf(t, value, secret, "answer %d header %s carries the prompt", i, name)
		}
	}
}

// conditions on the route the request selects

func TestRouteSelection_StreamFalseAndAbsentAreTheSameJSONAnswer(t *testing.T) {
	t.Parallel()
	// A fresh engine for each answer, because one engine mints identifiers in
	// order and the two answers would differ only in the counter.
	absent := aiCall(t, aiEngine(t), aiOpenAI, "POST", "/v1/chat/completions", `{"model":"gpt-afmock"}`)
	off := aiCall(t, aiEngine(t), aiOpenAI, "POST", "/v1/chat/completions", `{"model":"gpt-afmock","stream":false}`)
	requireHeader(t, absent, "Content-Type", "application/json")
	requireHeader(t, off, "Content-Type", "application/json")
	require.Equal(t, 200, off.Status)
	require.JSONEq(t, string(absent.Body), string(off.Body), "stream false answers like no stream field")
}
