package mockpack_test

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// These tests hold the ElevenLabs, Replicate, fal and Azure speech packs to the
// shapes their documentation shows. Every route is answered the way the sidecar
// answers it, then checked for its status, its content type, its headers, the
// keys and key kinds the docs name, the bytes of every media file, and the
// identifiers that have to agree. The unverified parts of each pack are said in
// its description, and its sources name the pages it was checked against.

const (
	mediaElevenLabs     = "api.elevenlabs.io"
	mediaReplicateAPI   = "api.replicate.com"
	mediaReplicateFiles = "replicate.delivery"
	mediaFalQueue       = "queue.fal.run"
	mediaFalSync        = "fal.run"
	mediaFalFiles       = "v3.fal.media"
	mediaAzureTTS       = "eastus.tts.speech.microsoft.com"
	mediaAzureSTT       = "eastus.stt.speech.microsoft.com"
	mediaAzureAPI       = "eastus.api.cognitive.microsoft.com"
	mediaJSON           = "application/json"
	mediaMarker         = "afmock-marker-9c1e"
	mediaFalPrefix      = "https://queue.fal.run/fal-ai/flux/requests/"
)

// mediaPacks are the packs this file holds to their shapes.
var mediaPacks = []string{"elevenlabs", "replicate", "fal", "azure-speech"}

// mediaCase is one request and the answer it has to get.
type mediaCase struct {
	pack    string
	host    string
	method  string
	path    string
	query   url.Values
	header  map[string]string
	body    string
	route   string
	status  int
	ctype   string
	discard bool
	check   func(t *testing.T, resp mockpack.Response)
}

// mediaCases is one request for every route of the four packs, and a few more
// for the routes that answer by a header or a query value other than the one a
// case was written with.
var mediaCases = []mediaCase{
	// ElevenLabs text to speech, plain, and with the stream endpoint.
	{
		pack: "elevenlabs", host: mediaElevenLabs, method: "POST", path: "/v1/text-to-speech/voice-1",
		query: url.Values{"output_format": {"wav_24000"}}, ctype: "audio/wav",
		route: socialKey("POST", "/v1/text-to-speech/{id}", map[string]string{"query.output_format": "prefix:wav"}),
		check: func(t *testing.T, resp mockpack.Response) { requireWAV(t, resp.Body) },
	},
	{
		pack: "elevenlabs", host: mediaElevenLabs, method: "POST", path: "/v1/text-to-speech/voice-1",
		query: url.Values{"output_format": {"pcm_24000"}}, ctype: "audio/pcm",
		route: socialKey("POST", "/v1/text-to-speech/{id}", map[string]string{"query.output_format": "prefix:pcm"}),
		check: func(t *testing.T, resp mockpack.Response) { requirePCM(t, resp.Body) },
	},
	{
		pack: "elevenlabs", host: mediaElevenLabs, method: "POST", path: "/v1/text-to-speech/voice-1",
		query: url.Values{"output_format": {"opus_48000_96"}}, ctype: "audio/ogg",
		route: socialKey("POST", "/v1/text-to-speech/{id}", map[string]string{"query.output_format": "prefix:opus"}),
		check: func(t *testing.T, resp mockpack.Response) { requireOGG(t, resp.Body) },
	},
	{
		pack: "elevenlabs", host: mediaElevenLabs, method: "POST", path: "/v1/text-to-speech/voice-1",
		query: url.Values{"output_format": {"mp3_44100_128"}}, ctype: "audio/mpeg",
		route: socialKey("POST", "/v1/text-to-speech/{id}", nil),
		check: func(t *testing.T, resp mockpack.Response) { requireMP3(t, resp.Body) },
	},
	{
		pack: "elevenlabs", host: mediaElevenLabs, method: "POST", path: "/v1/text-to-speech/voice-1/stream",
		query: url.Values{"output_format": {"wav_24000"}}, ctype: "audio/wav",
		route: socialKey("POST", "/v1/text-to-speech/{id}/stream", map[string]string{"query.output_format": "prefix:wav"}),
		check: func(t *testing.T, resp mockpack.Response) { requireWAV(t, resp.Body) },
	},
	{
		pack: "elevenlabs", host: mediaElevenLabs, method: "POST", path: "/v1/text-to-speech/voice-1/stream",
		query: url.Values{"output_format": {"pcm_24000"}}, ctype: "audio/pcm",
		route: socialKey("POST", "/v1/text-to-speech/{id}/stream", map[string]string{"query.output_format": "prefix:pcm"}),
		check: func(t *testing.T, resp mockpack.Response) { requirePCM(t, resp.Body) },
	},
	{
		pack: "elevenlabs", host: mediaElevenLabs, method: "POST", path: "/v1/text-to-speech/voice-1/stream",
		query: url.Values{"output_format": {"opus_48000_96"}}, ctype: "audio/ogg",
		route: socialKey("POST", "/v1/text-to-speech/{id}/stream", map[string]string{"query.output_format": "prefix:opus"}),
		check: func(t *testing.T, resp mockpack.Response) { requireOGG(t, resp.Body) },
	},
	{
		pack: "elevenlabs", host: mediaElevenLabs, method: "POST", path: "/v1/text-to-speech/voice-1/stream",
		ctype: "audio/mpeg", route: socialKey("POST", "/v1/text-to-speech/{id}/stream", nil),
		check: func(t *testing.T, resp mockpack.Response) { requireMP3(t, resp.Body) },
	},
	{
		pack: "elevenlabs", host: "api.us.elevenlabs.io", method: "POST", path: "/v1/text-to-speech/voice-1/with-timestamps",
		route: socialKey("POST", "/v1/text-to-speech/{id}/with-timestamps", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "with timestamps", resp.Body)
			requireShape(t, "with timestamps", obj, map[string]string{"audio_base64": "string", "alignment": "object", "normalized_alignment": "object"})
			audio, err := base64.StdEncoding.DecodeString(socialString(t, "with timestamps", obj, "audio_base64"))
			require.NoError(t, err)
			requireMP3(t, audio)
			for _, key := range []string{"alignment", "normalized_alignment"} {
				requireShape(t, key, subObject(t, "with timestamps", obj, key), map[string]string{
					"characters":                    "array",
					"character_start_times_seconds": "array",
					"character_end_times_seconds":   "array",
				})
			}
		},
	},
	{
		pack: "elevenlabs", host: mediaElevenLabs, method: "POST", path: "/v1/speech-to-text", discard: true,
		body:  "audio-bytes",
		route: socialKey("POST", "/v1/speech-to-text", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "speech to text", resp.Body)
			requireShape(t, "speech to text", obj, map[string]string{
				"language_code": "string", "language_probability": "number", "text": "string", "words": "array",
			})
			for _, w := range subArray(t, "speech to text", obj, "words") {
				requireShape(t, "word", w.(map[string]any), map[string]string{
					"text": "string", "type": "string", "logprob": "number",
				})
			}
		},
	},
	{
		pack: "elevenlabs", host: mediaElevenLabs, method: "GET", path: "/v2/voices",
		route: socialKey("GET", "/v2/voices", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "voices", resp.Body)
			requireShape(t, "voices", obj, map[string]string{
				"voices": "array", "has_more": "bool", "total_count": "number", "next_page_token": "null",
			})
			voice := firstObject(t, "voices", subArray(t, "voices", obj, "voices"))
			requireShape(t, "voice", voice, map[string]string{
				"voice_id": "string", "name": "string", "category": "string", "labels": "object",
				"settings": "object", "preview_url": "null",
			})
		},
	},
	{
		pack: "elevenlabs", host: mediaElevenLabs, method: "GET", path: "/v1/models",
		route: socialKey("GET", "/v1/models", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			var models []any
			require.NoError(t, json.Unmarshal(resp.Body, &models), "the model list is a bare array")
			model := firstObject(t, "models", models)
			requireShape(t, "model", model, map[string]string{
				"model_id": "string", "name": "string", "can_do_text_to_speech": "bool",
				"maximum_text_length_per_request": "number", "languages": "array", "model_rates": "object",
				"concurrency_group": "string",
			})
		},
	},
	{
		pack: "elevenlabs", host: mediaElevenLabs, method: "GET", path: "/v1/user/subscription",
		route: socialKey("GET", "/v1/user/subscription", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			requireShape(t, "subscription", objectOf(t, "subscription", resp.Body), map[string]string{
				"tier": "string", "character_count": "number", "character_limit": "number",
				"voice_limit": "number", "status": "string", "next_character_count_reset_unix": "number",
				"currency": "string", "billing_period": "string", "has_open_invoices": "bool",
			})
		},
	},

	// Replicate predictions, reads, cancels and the model read.
	{
		pack: "replicate", host: mediaReplicateAPI, method: "POST", path: "/v1/predictions",
		header: map[string]string{"Prefer": "wait"}, body: `{"version":"afmock-version","input":{"prompt":"x"}}`,
		route: socialKey("POST", "/v1/predictions", map[string]string{"header.Prefer": "prefix:wait"}),
		check: func(t *testing.T, resp mockpack.Response) {
			pred := objectOf(t, "prediction", resp.Body)
			requirePrediction(t, pred)
			require.Equal(t, "succeeded", pred["status"], "a request that waits gets the finished prediction")
			require.Equal(t, "https://replicate.delivery/antifailure-mock/output.mp4", pred["output"])
			require.NotNil(t, pred["completed_at"])
			require.Contains(t, pred, "metrics")
		},
	},
	{
		pack: "replicate", host: mediaReplicateAPI, method: "POST", path: "/v1/predictions",
		body:  `{"version":"afmock-version","input":{"prompt":"x"}}`,
		route: socialKey("POST", "/v1/predictions", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			pred := objectOf(t, "prediction", resp.Body)
			requirePrediction(t, pred)
			require.Equal(t, "starting", pred["status"], "without a wait the prediction is still starting")
			require.Nil(t, pred["output"])
			require.Nil(t, pred["completed_at"])
			require.Nil(t, pred["started_at"])
			require.NotContains(t, pred, "metrics")
		},
	},
	{
		pack: "replicate", host: mediaReplicateAPI, method: "POST", path: "/v1/models/afmock/model/predictions",
		header: map[string]string{"Prefer": "wait=5"}, body: `{"input":{"prompt":"x"}}`,
		route: socialKey("POST", "/v1/models/{owner}/{name}/predictions", map[string]string{"header.Prefer": "prefix:wait"}),
		check: func(t *testing.T, resp mockpack.Response) {
			pred := objectOf(t, "model prediction", resp.Body)
			requirePrediction(t, pred)
			require.Equal(t, "afmock/model", pred["model"], "the model path names the model it ran")
			require.Equal(t, "succeeded", pred["status"])
		},
	},
	{
		pack: "replicate", host: mediaReplicateAPI, method: "POST", path: "/v1/models/afmock/model/predictions",
		body:  `{"input":{"prompt":"x"}}`,
		route: socialKey("POST", "/v1/models/{owner}/{name}/predictions", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			pred := objectOf(t, "model prediction", resp.Body)
			requirePrediction(t, pred)
			require.Equal(t, "starting", pred["status"])
		},
	},
	{
		pack: "replicate", host: mediaReplicateAPI, method: "GET", path: "/v1/predictions/afmockpred-1",
		route: socialKey("GET", "/v1/predictions/{id}", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			pred := objectOf(t, "read", resp.Body)
			requirePrediction(t, pred)
			require.Equal(t, "afmockpred-1", pred["id"], "a read names the prediction it was asked about")
			require.Equal(t, "succeeded", pred["status"])
		},
	},
	{
		pack: "replicate", host: mediaReplicateAPI, method: "POST", path: "/v1/predictions/afmockpred-1/cancel",
		route: socialKey("POST", "/v1/predictions/{id}/cancel", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			pred := objectOf(t, "cancel", resp.Body)
			requirePrediction(t, pred)
			require.Equal(t, "afmockpred-1", pred["id"])
			require.Equal(t, "canceled", pred["status"])
		},
	},
	{
		pack: "replicate", host: mediaReplicateAPI, method: "GET", path: "/v1/models/afmock/model",
		route: socialKey("GET", "/v1/models/{owner}/{name}", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "model", resp.Body)
			requireShape(t, "model", obj, map[string]string{
				"url": "string", "owner": "string", "name": "string", "visibility": "string",
				"run_count": "number", "latest_version": "object", "is_official": "bool",
			})
			require.Equal(t, "afmock", obj["owner"])
			require.Equal(t, "model", obj["name"])
			requireShape(t, "latest version", subObject(t, "model", obj, "latest_version"), map[string]string{
				"id": "string", "created_at": "string", "cog_version": "string", "openapi_schema": "object",
			})
		},
	},
	{
		pack: "replicate", host: mediaReplicateFiles, method: "GET", path: "/antifailure-mock/output.mp4", ctype: "video/mp4",
		route: socialKey("GET", "/antifailure-mock/output.mp4", nil),
		check: func(t *testing.T, resp mockpack.Response) { requireMP4VideoTrack(t, resp.Body) },
	},
	{
		pack: "replicate", host: mediaReplicateFiles, method: "GET", path: "/antifailure-mock/output.png", ctype: "image/png",
		route: socialKey("GET", "/antifailure-mock/output.png", nil),
		check: func(t *testing.T, resp mockpack.Response) { requirePNG(t, resp.Body) },
	},
	{
		pack: "replicate", host: mediaReplicateFiles, method: "GET", path: "/antifailure-mock/output.wav", ctype: "audio/wav",
		route: socialKey("GET", "/antifailure-mock/output.wav", nil),
		check: func(t *testing.T, resp mockpack.Response) { requireWAV(t, resp.Body) },
	},
	{
		pack: "replicate", host: mediaReplicateFiles, method: "GET", path: "/antifailure-mock/output.mp3", ctype: "audio/mpeg",
		route: socialKey("GET", "/antifailure-mock/output.mp3", nil),
		check: func(t *testing.T, resp mockpack.Response) { requireMP3(t, resp.Body) },
	},

	// fal queue submit, status, result and cancel, the synchronous run, and the files.
	{
		pack: "fal", host: mediaFalSync, method: "POST", path: "/fal-ai/flux", body: `{"prompt":"x"}`,
		route: socialKey("POST", "/{owner}/{app}", map[string]string{"host": "fal.run"}),
		check: func(t *testing.T, resp mockpack.Response) { requireFalOutput(t, resp.Body) },
	},
	{
		pack: "fal", host: mediaFalSync, method: "POST", path: "/fal-ai/flux/dev", body: `{"prompt":"x"}`,
		route: socialKey("POST", "/{owner}/{app}/{path}", map[string]string{"host": "fal.run"}),
		check: func(t *testing.T, resp mockpack.Response) { requireFalOutput(t, resp.Body) },
	},
	{
		pack: "fal", host: mediaFalQueue, method: "POST", path: "/fal-ai/flux", body: `{"prompt":"x"}`,
		route: socialKey("POST", "/{owner}/{app}", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			requireFalSubmit(t, objectOf(t, "submit", resp.Body))
		},
	},
	{
		pack: "fal", host: mediaFalQueue, method: "POST", path: "/fal-ai/flux/dev", body: `{"prompt":"x"}`,
		route: socialKey("POST", "/{owner}/{app}/{path}", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			requireFalSubmit(t, objectOf(t, "submit", resp.Body))
		},
	},
	{
		pack: "fal", host: mediaFalQueue, method: "GET", path: "/fal-ai/flux/requests/afmockreq/status",
		route: socialKey("GET", "/{owner}/{app}/requests/{id}/status", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "status", resp.Body)
			requireShape(t, "status", obj, map[string]string{
				"status": "string", "request_id": "string", "response_url": "string", "logs": "array", "metrics": "object",
			})
			require.Equal(t, "COMPLETED", obj["status"], "the mock finishes on its first status read")
			require.Equal(t, "afmockreq", obj["request_id"])
		},
	},
	{
		pack: "fal", host: mediaFalQueue, method: "GET", path: "/fal-ai/flux/requests/afmockreq",
		route: socialKey("GET", "/{owner}/{app}/requests/{id}", nil),
		check: func(t *testing.T, resp mockpack.Response) { requireFalOutput(t, resp.Body) },
	},
	{
		pack: "fal", host: mediaFalQueue, method: "PUT", path: "/fal-ai/flux/requests/afmockreq/cancel", status: 400,
		route: socialKey("PUT", "/{owner}/{app}/requests/{id}/cancel", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "cancel", resp.Body)
			require.Equal(t, "ALREADY_COMPLETED", obj["status"], "a finished request is not cancelled")
		},
	},
	{
		pack: "fal", host: mediaFalFiles, method: "GET", path: "/files/antifailure-mock/output.png", ctype: "image/png",
		route: socialKey("GET", "/files/antifailure-mock/output.png", nil),
		check: func(t *testing.T, resp mockpack.Response) { requirePNG(t, resp.Body) },
	},
	{
		pack: "fal", host: "fal.media", method: "GET", path: "/files/antifailure-mock/output.mp4", ctype: "video/mp4",
		route: socialKey("GET", "/files/antifailure-mock/output.mp4", nil),
		check: func(t *testing.T, resp mockpack.Response) { requireMP4VideoTrack(t, resp.Body) },
	},
	{
		pack: "fal", host: mediaFalFiles, method: "GET", path: "/files/antifailure-mock/output.wav", ctype: "audio/wav",
		route: socialKey("GET", "/files/antifailure-mock/output.wav", nil),
		check: func(t *testing.T, resp mockpack.Response) { requireWAV(t, resp.Body) },
	},
	{
		pack: "fal", host: mediaFalFiles, method: "GET", path: "/files/antifailure-mock/output.mp3", ctype: "audio/mpeg",
		route: socialKey("GET", "/files/antifailure-mock/output.mp3", nil),
		check: func(t *testing.T, resp mockpack.Response) { requireMP3(t, resp.Body) },
	},

	// Azure speech: synthesis picks its audio by the format header, the voice list,
	// the token, short audio recognition and fast transcription.
	{
		pack: "azure-speech", host: mediaAzureTTS, method: "POST", path: "/cognitiveservices/v1",
		header: map[string]string{"X-Microsoft-OutputFormat": "riff-24khz-16bit-mono-pcm"}, body: "<speak/>", ctype: "audio/wav",
		route: socialKey("POST", "/cognitiveservices/v1", map[string]string{"header.X-Microsoft-OutputFormat": "prefix:riff-"}),
		check: func(t *testing.T, resp mockpack.Response) { requireWAV(t, resp.Body) },
	},
	{
		pack: "azure-speech", host: mediaAzureTTS, method: "POST", path: "/cognitiveservices/v1",
		header: map[string]string{"X-Microsoft-OutputFormat": "audio-24khz-48kbitrate-mono-mp3"}, body: "<speak/>", ctype: "audio/mpeg",
		route: socialKey("POST", "/cognitiveservices/v1", map[string]string{"header.X-Microsoft-OutputFormat": "prefix:audio-"}),
		check: func(t *testing.T, resp mockpack.Response) { requireMP3(t, resp.Body) },
	},
	{
		pack: "azure-speech", host: mediaAzureTTS, method: "POST", path: "/tts/cognitiveservices/v1",
		header: map[string]string{"X-Microsoft-OutputFormat": "audio-24khz-48kbitrate-mono-mp3"}, body: "<speak/>", ctype: "audio/mpeg",
		route: socialKey("POST", "/cognitiveservices/v1", map[string]string{"header.X-Microsoft-OutputFormat": "prefix:audio-"}),
		check: func(t *testing.T, resp mockpack.Response) { requireMP3(t, resp.Body) },
	},
	{
		pack: "azure-speech", host: mediaAzureTTS, method: "POST", path: "/cognitiveservices/v1",
		header: map[string]string{"X-Microsoft-OutputFormat": "ogg-24khz-16bit-mono-opus"}, body: "<speak/>", ctype: "audio/ogg",
		route: socialKey("POST", "/cognitiveservices/v1", map[string]string{"header.X-Microsoft-OutputFormat": "prefix:ogg-"}),
		check: func(t *testing.T, resp mockpack.Response) { requireOGG(t, resp.Body) },
	},
	{
		pack: "azure-speech", host: mediaAzureTTS, method: "POST", path: "/cognitiveservices/v1",
		header: map[string]string{"X-Microsoft-OutputFormat": "raw-16khz-16bit-mono-pcm"}, body: "<speak/>", ctype: "audio/wav",
		route: socialKey("POST", "/cognitiveservices/v1", nil),
		check: func(t *testing.T, resp mockpack.Response) { requireWAV(t, resp.Body) },
	},
	{
		pack: "azure-speech", host: mediaAzureTTS, method: "GET", path: "/cognitiveservices/voices/list",
		route: socialKey("GET", "/cognitiveservices/voices/list", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			var voices []any
			require.NoError(t, json.Unmarshal(resp.Body, &voices), "the voice list is a bare array")
			require.Len(t, voices, 2, "the docs example names two voices")
			for _, v := range voices {
				requireAzureVoice(t, v.(map[string]any))
			}
		},
	},
	{
		pack: "azure-speech", host: mediaAzureAPI, method: "POST", path: "/sts/v1.0/issueToken", ctype: "text/plain",
		route: socialKey("POST", "/sts/v1.0/issueToken", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			require.Equal(t, "afmock.token.0000000000", string(resp.Body), "the token is a raw string, not JSON")
		},
	},
	{
		pack: "azure-speech", host: mediaAzureSTT, method: "POST", path: "/speech/recognition/conversation/cognitiveservices/v1",
		query: url.Values{"format": {"detailed"}}, discard: true, body: "audio-bytes",
		route: socialKey("POST", "/speech/recognition/conversation/cognitiveservices/v1", map[string]string{"query.format": "detailed"}),
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "detailed recognition", resp.Body)
			requireShape(t, "detailed recognition", obj, map[string]string{
				"RecognitionStatus": "string", "Offset": "string", "Duration": "string", "NBest": "array",
			})
			best := firstObject(t, "NBest", subArray(t, "detailed recognition", obj, "NBest"))
			requireShape(t, "NBest", best, map[string]string{
				"Confidence": "number", "Display": "string", "ITN": "string", "Lexical": "string", "MaskedITN": "string",
			})
		},
	},
	{
		pack: "azure-speech", host: mediaAzureSTT, method: "POST", path: "/speech/recognition/conversation/cognitiveservices/v1",
		discard: true, body: "audio-bytes",
		route: socialKey("POST", "/speech/recognition/conversation/cognitiveservices/v1", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			requireShape(t, "simple recognition", objectOf(t, "simple recognition", resp.Body), map[string]string{
				"RecognitionStatus": "string", "DisplayText": "string", "Offset": "string", "Duration": "string",
			})
		},
	},
	{
		pack: "azure-speech", host: mediaAzureAPI, method: "POST", path: "/speechtotext/transcriptions:transcribe",
		discard: true, body: "audio-bytes",
		route: socialKey("POST", "/speechtotext/transcriptions:transcribe", nil),
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "fast transcription", resp.Body)
			requireShape(t, "fast transcription", obj, map[string]string{
				"durationMilliseconds": "number", "combinedPhrases": "array", "phrases": "array",
			})
			phrase := firstObject(t, "phrases", subArray(t, "fast transcription", obj, "phrases"))
			requireShape(t, "phrase", phrase, map[string]string{
				"offsetMilliseconds": "number", "durationMilliseconds": "number", "text": "string",
				"words": "array", "locale": "string", "confidence": "number",
			})
		},
	},
}

// mediaCall answers one case the way the sidecar does: from a fresh engine over
// the built in packs, with the request's query, headers and body.
func mediaCall(t *testing.T, c mediaCase) mockpack.Response {
	t.Helper()
	header := http.Header{}
	for name, value := range c.header {
		header.Set(name, value)
	}
	resp, ok := aiEngine(t).AnswerRequest(mockpack.Request{
		Host: c.host, Method: c.method, Path: c.path, Query: c.query, Header: header, Body: []byte(c.body),
	})
	require.Truef(t, ok, "no route answered %s %s on %s", c.method, c.path, c.host)
	return resp
}

// mediaWant returns the status and content type a case expects, with the
// defaults the sidecar applies: 200, and JSON when the route names no type.
func mediaWant(c mediaCase) (int, string) {
	status, ctype := c.status, c.ctype
	if status == 0 {
		status = http.StatusOK
	}
	if ctype == "" {
		ctype = mediaJSON
	}
	return status, ctype
}

// requireMediaHeaders checks the response headers of an answer. A JSON answer
// names no header of its own, and a file names only its type.
func requireMediaHeaders(t *testing.T, resp mockpack.Response, ctype string) {
	t.Helper()
	if ctype == mediaJSON {
		require.Empty(t, resp.Headers, "a JSON answer names no header of its own")
		return
	}
	require.Equal(t, map[string]string{"Content-Type": ctype}, resp.Headers)
}

// Every route of the four packs has a case here, and every case names a route the
// packs really have. A route added without a case, or a case left behind by a
// route that was removed, fails here rather than passing silently.
func TestMediaPacks_EveryRouteIsAnsweredByACase(t *testing.T) {
	t.Parallel()
	packs, err := mockpack.Builtin()
	require.NoError(t, err)

	routes := map[string]bool{}
	for _, p := range packs {
		if !contains(mediaPacks, p.Name) {
			continue
		}
		for _, r := range p.Routes {
			routes[p.Name+" "+socialKey(r.Method, r.Path, r.When)] = true
		}
	}
	require.NotEmpty(t, routes, "the media packs are built in")

	covered := map[string]bool{}
	for _, c := range mediaCases {
		covered[c.pack+" "+c.route] = true
	}
	var missing []string
	for key := range routes {
		if !covered[key] {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	require.Emptyf(t, missing, "routes with no case")

	var stale []string
	for key := range covered {
		if !routes[key] {
			stale = append(stale, key)
		}
	}
	sort.Strings(stale)
	require.Emptyf(t, stale, "cases naming no route the packs have")
}

// Every case is a fresh engine, so a case that depends on an earlier one would be
// answered wrongly on its own. Each case checks the status, the content type, the
// headers, the discard flag and the body, and then its own shape.
func TestMediaPacks_EveryRouteAnswersItsDocumentedShape(t *testing.T) {
	t.Parallel()
	for _, c := range mediaCases {
		t.Run(c.pack+" "+c.method+" "+c.path, func(t *testing.T) {
			t.Parallel()
			resp := mediaCall(t, c)
			status, ctype := mediaWant(c)
			require.Equal(t, status, resp.Status, "status")
			require.Equal(t, c.discard, resp.Discard, "discard: an upload is drained, a read is not")
			requireMediaHeaders(t, resp, ctype)
			if ctype == mediaJSON {
				require.Truef(t, jsonValid(resp.Body), "body is not JSON: %s", resp.Body)
			}
			if c.check != nil {
				c.check(t, resp)
			}
		})
	}
}

// The packs name the route that answers each request, so a request that could
// match more than one route is held to the one it should reach. A GET or PUT on a
// request id is a read or a cancel, never the submit that a POST on the same
// path makes, and a POST on a sub path is a submit.
func TestMediaPacks_FalRoutesResolveToTheirOwnShape(t *testing.T) {
	t.Parallel()
	cases := []struct {
		host, method, path, want string
	}{
		{mediaFalQueue, "GET", "/fal-ai/flux/requests/afmockreq/status", "GET /{owner}/{app}/requests/{id}/status"},
		{mediaFalQueue, "GET", "/fal-ai/flux/requests/afmockreq", "GET /{owner}/{app}/requests/{id}"},
		{mediaFalQueue, "PUT", "/fal-ai/flux/requests/afmockreq/cancel", "PUT /{owner}/{app}/requests/{id}/cancel"},
		{mediaFalQueue, "POST", "/fal-ai/flux/dev", "POST /{owner}/{app}/{path}"},
		{mediaFalQueue, "POST", "/fal-ai/flux", "POST /{owner}/{app}"},
	}
	for _, c := range cases {
		resp := mediaCall(t, mediaCase{host: c.host, method: c.method, path: c.path})
		require.Equal(t, c.want, resp.Route, "%s %s on %s", c.method, c.path, c.host)
	}
}

// A Replicate prediction names the same id in its id field and in each of its
// three urls, and a read or a cancel of that id names it back.
func TestMediaPacks_ReplicateIDsAgreeAcrossAFlow(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)
	created, ok := e.AnswerRequest(mockpack.Request{
		Host: mediaReplicateAPI, Method: "POST", Path: "/v1/predictions",
		Header: http.Header{"Prefer": {"wait"}}, Body: []byte(`{"input":{"prompt":"x"}}`),
	})
	require.True(t, ok)
	pred := objectOf(t, "create", created.Body)
	requirePrediction(t, pred)
	id := socialString(t, "create", pred, "id")

	read, ok := e.AnswerRequest(mockpack.Request{Host: mediaReplicateAPI, Method: "GET", Path: "/v1/predictions/" + id})
	require.True(t, ok)
	require.Equal(t, id, objectOf(t, "read", read.Body)["id"], "the read names the prediction that was created")

	cancelled, ok := e.AnswerRequest(mockpack.Request{Host: mediaReplicateAPI, Method: "POST", Path: "/v1/predictions/" + id + "/cancel"})
	require.True(t, ok)
	require.Equal(t, id, objectOf(t, "cancel", cancelled.Body)["id"], "the cancel names the prediction it cancels")
}

// A fal submit names one request id in request_id and in each of its three urls,
// and the status and result reads of that id name it back.
func TestMediaPacks_FalRequestIDsAgreeAcrossAFlow(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)
	submit, ok := e.AnswerRequest(mockpack.Request{
		Host: mediaFalQueue, Method: "POST", Path: "/fal-ai/flux", Body: []byte(`{"prompt":"x"}`),
	})
	require.True(t, ok)
	id := socialString(t, "submit", objectOf(t, "submit", submit.Body), "request_id")
	requireFalSubmit(t, objectOf(t, "submit", submit.Body))

	status, ok := e.AnswerRequest(mockpack.Request{
		Host: mediaFalQueue, Method: "GET", Path: "/fal-ai/flux/requests/" + id + "/status",
	})
	require.True(t, ok)
	require.Equal(t, id, objectOf(t, "status", status.Body)["request_id"], "the status names the request it was asked about")

	result, ok := e.AnswerRequest(mockpack.Request{Host: mediaFalQueue, Method: "GET", Path: "/fal-ai/flux/requests/" + id})
	require.True(t, ok)
	requireFalOutput(t, result.Body)
}

// The Replicate request input is never echoed. The input carries a marker that
// no answer may contain, on both create routes, with and without a wait.
func TestMediaPacks_ReplicateNeverEchoesTheRequestInput(t *testing.T) {
	t.Parallel()
	body := `{"input":{"prompt":"` + mediaMarker + `"}}`
	for _, c := range []mediaCase{
		{host: mediaReplicateAPI, method: "POST", path: "/v1/predictions", header: map[string]string{"Prefer": "wait"}, body: body},
		{host: mediaReplicateAPI, method: "POST", path: "/v1/predictions", body: body},
		{host: mediaReplicateAPI, method: "POST", path: "/v1/models/afmock/model/predictions", body: body},
		{host: mediaReplicateAPI, method: "POST", path: "/v1/models/afmock/model/predictions",
			header: map[string]string{"Prefer": "wait"}, body: body},
	} {
		resp := mediaCall(t, c)
		require.NotContains(t, string(resp.Body), mediaMarker, "%s %s echoed the request input", c.method, c.path)
		require.Equal(t, map[string]any{}, objectOf(t, "prediction", resp.Body)["input"],
			"the prediction names an empty input, not the one the request sent")
	}
}

// The ElevenLabs upload routes are discarded, so the audio an application sends is
// counted and kept nowhere. The cases above check the discard flag per route.
func TestMediaPacks_EveryUploadRouteIsDiscarded(t *testing.T) {
	t.Parallel()
	uploads := map[string]bool{
		"elevenlabs /v1/speech-to-text":                                      true,
		"azure-speech /speech/recognition/conversation/cognitiveservices/v1": true,
		"azure-speech /speechtotext/transcriptions:transcribe":               true,
	}
	for _, c := range mediaCases {
		if uploads[c.pack+" "+c.path] {
			require.Truef(t, c.discard, "%s %s is an upload and must be discarded", c.pack, c.path)
		}
	}
}

// An Azure alias answers exactly like the path it names, so an application that
// calls the older spelling gets the same audio and the same voices.
func TestMediaPacks_AzureAliasesAnswerLikeThePrimaryPath(t *testing.T) {
	t.Parallel()
	primary := mediaCall(t, mediaCase{host: mediaAzureTTS, method: "GET", path: "/cognitiveservices/voices/list"})
	alias := mediaCall(t, mediaCase{host: mediaAzureTTS, method: "GET", path: "/tts/cognitiveservices/voices/list"})
	require.Equal(t, primary.Body, alias.Body)
	require.Equal(t, primary.Route, alias.Route)

	withFormat := func(path string) mockpack.Response {
		return mediaCall(t, mediaCase{
			host: mediaAzureTTS, method: "POST", path: path,
			header: map[string]string{"X-Microsoft-OutputFormat": "audio-24khz-48kbitrate-mono-mp3"},
		})
	}
	require.Equal(t, withFormat("/cognitiveservices/v1").Body, withFormat("/tts/cognitiveservices/v1").Body)
}

// Each media pack names the pages it was checked against, the date, and what it
// does not answer.
func TestMediaPacks_CarryTheirSourcesDescriptionAndDate(t *testing.T) {
	t.Parallel()
	packs, err := mockpack.Builtin()
	require.NoError(t, err)
	seen := map[string]bool{}
	for _, p := range packs {
		if !contains(mediaPacks, p.Name) {
			continue
		}
		seen[p.Name] = true
		require.NotEmptyf(t, p.Description, "%s says what it answers", p.Name)
		require.Containsf(t, p.Description, "Not answered", "%s says what it does not answer", p.Name)
		require.NotEmptyf(t, p.Sources, "%s names its sources", p.Name)
		for _, s := range p.Sources {
			require.Containsf(t, s, "2026-12-11", "%s source %q carries the date it was checked", p.Name, s)
		}
	}
	require.Len(t, seen, len(mediaPacks), "every media pack is built in")
}

// requirePrediction checks a Replicate prediction's keys and kinds, and that its
// three urls name the same id as the prediction does.
func requirePrediction(t *testing.T, pred map[string]any) {
	t.Helper()
	requireShape(t, "prediction", pred, map[string]string{
		"id": "string", "model": "string", "version": "string", "input": "object", "logs": "string",
		"output": "string|null", "error": "null", "status": "string", "created_at": "string",
		"source": "string", "data_removed": "bool", "urls": "object",
	})
	require.Empty(t, pred["input"], "the input is never the request's own")
	id := socialString(t, "prediction", pred, "id")
	urls := subObject(t, "prediction", pred, "urls")
	require.Equal(t, "https://replicate.com/p/"+id, urls["web"])
	require.Equal(t, "https://api.replicate.com/v1/predictions/"+id, urls["get"])
	require.Equal(t, "https://api.replicate.com/v1/predictions/"+id+"/cancel", urls["cancel"])
}

// requireFalSubmit checks a queue submit and that its three urls name its request id.
func requireFalSubmit(t *testing.T, obj map[string]any) {
	t.Helper()
	requireShape(t, "submit", obj, map[string]string{
		"request_id": "string", "response_url": "string", "status_url": "string",
		"cancel_url": "string", "queue_position": "number",
	})
	id := socialString(t, "submit", obj, "request_id")
	require.True(t, strings.HasPrefix(id, "afmockreq"), id)
	require.Equal(t, mediaFalPrefix+id, obj["response_url"])
	require.Equal(t, mediaFalPrefix+id+"/status", obj["status_url"])
	require.Equal(t, mediaFalPrefix+id+"/cancel", obj["cancel_url"])
}

// requireFalOutput checks the image output the docs show for a fal model.
func requireFalOutput(t *testing.T, body []byte) {
	t.Helper()
	obj := objectOf(t, "output", body)
	requireShape(t, "output", obj, map[string]string{
		"images": "array", "prompt": "string", "seed": "number", "has_nsfw_concepts": "array",
	})
	image := firstObject(t, "images", subArray(t, "output", obj, "images"))
	requireShape(t, "image", image, map[string]string{
		"url": "string", "width": "number", "height": "number", "content_type": "string",
	})
	require.Equal(t, "image/png", image["content_type"])
}

// requireAzureVoice checks one entry of the Azure voice list, the element shape
// the docs show.
func requireAzureVoice(t *testing.T, v map[string]any) {
	t.Helper()
	requireShape(t, "voice", v, map[string]string{
		"Name": "string", "DisplayName": "string", "LocalName": "string", "ShortName": "string",
		"Gender": "string", "Locale": "string", "LocaleName": "string", "StyleList": "array",
		"SampleRateHertz": "string", "VoiceType": "string", "Status": "string", "WordsPerMinute": "string",
	})
}

func requireWAV(t *testing.T, body []byte) {
	t.Helper()
	require.True(t, len(body) >= 12 && string(body[:4]) == "RIFF" && string(body[8:12]) == "WAVE",
		"the audio is a RIFF WAVE file")
}

// requirePCM checks raw 16 bit samples: no container, so no RIFF header, and a
// whole number of samples.
func requirePCM(t *testing.T, body []byte) {
	t.Helper()
	require.NotEmpty(t, body)
	require.False(t, bytes.HasPrefix(body, []byte("RIFF")), "raw PCM has no container header")
	require.Zero(t, len(body)%2, "16 bit samples are two bytes each")
}

func requireOGG(t *testing.T, body []byte) {
	t.Helper()
	require.True(t, bytes.HasPrefix(body, []byte("OggS")), "the audio is an Ogg stream")
}

func requirePNG(t *testing.T, body []byte) {
	t.Helper()
	require.True(t, bytes.HasPrefix(body, []byte("\x89PNG\r\n\x1a\n")), "the image has the PNG signature")
}

// requireMP3 checks an mp3 stream: an ID3 tag, or a frame sync of eleven set bits.
func requireMP3(t *testing.T, body []byte) {
	t.Helper()
	framed := bytes.HasPrefix(body, []byte("ID3")) || (len(body) > 1 && body[0] == 0xFF && body[1]&0xE0 == 0xE0)
	require.True(t, framed, "the audio starts with an ID3 tag or an mp3 frame")
}

// requireMP4VideoTrack checks an mp4 file: an ftyp box at the start, and a movie
// that holds a track whose handler is video.
func requireMP4VideoTrack(t *testing.T, body []byte) {
	t.Helper()
	require.GreaterOrEqual(t, len(body), 8)
	require.Equal(t, "ftyp", string(body[4:8]), "the file starts with an ftyp box")
	var video bool
	for _, moov := range mp4Boxes(t, body) {
		if moov.kind != "moov" {
			continue
		}
		for _, trak := range mp4Boxes(t, moov.body) {
			if trak.kind != "trak" {
				continue
			}
			for _, mdia := range mp4Boxes(t, trak.body) {
				if mdia.kind != "mdia" {
					continue
				}
				for _, hdlr := range mp4Boxes(t, mdia.body) {
					// A handler box is a version, flags, a pre defined field and then
					// the handler type, so the type sits at byte 8 of its body.
					if hdlr.kind == "hdlr" && len(hdlr.body) >= 12 && string(hdlr.body[8:12]) == "vide" {
						video = true
					}
				}
			}
		}
	}
	require.True(t, video, "the movie holds a video track")
}

type mp4Box struct {
	kind string
	body []byte
}

// mp4Boxes splits a run of mp4 boxes into their types and bodies. A box is a
// size and a type, and a size of one is a 64 bit size that follows the type.
func mp4Boxes(t *testing.T, data []byte) []mp4Box {
	t.Helper()
	var out []mp4Box
	for len(data) >= 8 {
		size := uint64(binary.BigEndian.Uint32(data[:4]))
		header := uint64(8)
		if size == 1 {
			require.GreaterOrEqual(t, len(data), 16, "a 64 bit box size is cut short")
			size = binary.BigEndian.Uint64(data[8:16])
			header = 16
		}
		require.GreaterOrEqual(t, size, header, "a box is at least its own header")
		require.LessOrEqual(t, size, uint64(len(data)), "a box runs past the end of the file")
		out = append(out, mp4Box{kind: string(data[4:8]), body: data[header:size]})
		data = data[size:]
	}
	return out
}

// jsonValid reports whether a body is one JSON value.
func jsonValid(body []byte) bool {
	var v any
	return json.Unmarshal(body, &v) == nil
}
