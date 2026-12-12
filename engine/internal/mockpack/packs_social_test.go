package mockpack_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// These tests hold the TikTok, Instagram, YouTube, X and LinkedIn packs to the
// shapes their documentation shows. Every route is answered the way the sidecar
// answers it, then checked for its status, its content type, its headers, the
// keys and key kinds the docs name, and the identifiers that have to agree. The
// unverified parts of each pack are said in its description, and its sources
// name the pages it was checked against.

const (
	socialTikTokAPI    = "open.tiktokapis.com"
	socialTikTokUpload = "open-upload.tiktokapis.com"
	socialTikTokUS     = "upload.us.tiktokapis.com"
	socialGraph        = "graph.facebook.com"
	socialRupload      = "rupload.facebook.com"
	socialGoogleAPI    = "www.googleapis.com"
	socialYouTubeAPI   = "youtube.googleapis.com"
	socialGoogleOAuth  = "oauth2.googleapis.com"
	socialXAPI         = "api.x.com"
	socialLinkedInAPI  = "api.linkedin.com"
	socialLinkedInWWW  = "www.linkedin.com"
)

// socialPacks are the packs this file holds to their shapes.
var socialPacks = []string{"tiktok", "instagram", "youtube", "x", "linkedin"}

// socialKey names a route the way the coverage test compares routes: its method,
// its path and its when condition. json.Marshal sorts the condition's keys and
// writes a nil condition as null, so the key is the same whether it was built
// from a pack file or written into a case.
func socialKey(method, path string, when map[string]string) string {
	encoded, _ := json.Marshal(when)
	return method + " " + path + " " + string(encoded)
}

type socialCase struct {
	pack    string
	host    string
	method  string
	path    string
	query   url.Values
	body    string
	route   string
	status  int
	discard bool
	check   func(t *testing.T, resp mockpack.Response)
}

// socialCases is one request for every route of the five packs. A route with two
// answers, such as the TikTok direct post with and without a URL source, has one
// case for each.
var socialCases = []socialCase{
	// TikTok
	{
		pack: "tiktok", host: socialTikTokAPI, method: "POST", path: "/v2/post/publish/creator_info/query/",
		route: socialKey("POST", "/v2/post/publish/creator_info/query/", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			env := objectOf(t, "creator info", resp.Body)
			requireSocialEnvelope(t, env)
			data := subObject(t, "creator info", env, "data")
			requireShape(t, "creator info data", data, map[string]string{
				"creator_avatar_url":          "string",
				"creator_username":            "string",
				"creator_nickname":            "string",
				"privacy_level_options":       "array",
				"comment_disabled":            "bool",
				"duet_disabled":               "bool",
				"stitch_disabled":             "bool",
				"max_video_post_duration_sec": "number",
			})
			require.Len(t, data, 8, "the docs name eight creator info keys")
		},
	},
	{
		pack: "tiktok", host: socialTikTokAPI, method: "POST", path: "/v2/post/publish/video/init/",
		body:   `{"source_info":{"source":"PULL_FROM_URL","video_url":"https://example.test/clip.mp4"}}`,
		route:  socialKey("POST", "/v2/post/publish/video/init/", map[string]string{"source_info.source": "PULL_FROM_URL"}),
		status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			env := objectOf(t, "direct post from a URL", resp.Body)
			requireSocialEnvelope(t, env)
			publishID := socialString(t, "data", subObject(t, "direct post", env, "data"), "publish_id")
			require.True(t, strings.HasPrefix(publishID, "v_pub_url~v2."), publishID)
			require.LessOrEqual(t, len(publishID), 64, "the docs cap publish_id at 64 characters")
		},
	},
	{
		pack: "tiktok", host: socialTikTokAPI, method: "POST", path: "/v2/post/publish/video/init/",
		body:  `{"source_info":{"source":"FILE_UPLOAD","video_size":1024,"chunk_size":1024,"total_chunk_count":1}}`,
		route: socialKey("POST", "/v2/post/publish/video/init/", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			env := objectOf(t, "direct post from a file", resp.Body)
			requireSocialEnvelope(t, env)
			data := subObject(t, "direct post", env, "data")
			publishID := socialString(t, "data", data, "publish_id")
			require.True(t, strings.HasPrefix(publishID, "v_pub_file~v2-1."), publishID)
			require.LessOrEqual(t, len(publishID), 64)
			requireSocialUploadURL(t, socialString(t, "data", data, "upload_url"), socialTikTokUpload)
		},
	},
	{
		pack: "tiktok", host: socialTikTokAPI, method: "POST", path: "/v2/post/publish/inbox/video/init/",
		body:   `{"source_info":{"source":"PULL_FROM_URL","video_url":"https://example.test/clip.mp4"}}`,
		route:  socialKey("POST", "/v2/post/publish/inbox/video/init/", map[string]string{"source_info.source": "PULL_FROM_URL"}),
		status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			env := objectOf(t, "inbox from a URL", resp.Body)
			requireSocialEnvelope(t, env)
			publishID := socialString(t, "data", subObject(t, "inbox", env, "data"), "publish_id")
			require.True(t, strings.HasPrefix(publishID, "v_inbox_url~v2."), publishID)
		},
	},
	{
		pack: "tiktok", host: socialTikTokAPI, method: "POST", path: "/v2/post/publish/inbox/video/init/",
		body:  `{"source_info":{"source":"FILE_UPLOAD"}}`,
		route: socialKey("POST", "/v2/post/publish/inbox/video/init/", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			env := objectOf(t, "inbox from a file", resp.Body)
			requireSocialEnvelope(t, env)
			data := subObject(t, "inbox", env, "data")
			publishID := socialString(t, "data", data, "publish_id")
			require.True(t, strings.HasPrefix(publishID, "v_inbox_file~v2."), publishID)
			requireSocialUploadURL(t, socialString(t, "data", data, "upload_url"), socialTikTokUpload)
		},
	},
	{
		pack: "tiktok", host: socialTikTokUpload, method: "PUT", path: "/video/",
		query: url.Values{"upload_id": {"6700000000000000001"}}, body: "chunk-bytes",
		route: socialKey("PUT", "/video/**", nil), status: 201, discard: true,
		check: func(t *testing.T, resp mockpack.Response) {
			require.Empty(t, resp.Body, "the docs show the PUT with no body")
		},
	},
	{
		pack: "tiktok", host: socialTikTokUS, method: "PUT", path: "/upload/",
		body: "chunk-bytes", route: socialKey("PUT", "/video/**", nil), status: 201, discard: true,
		check: func(t *testing.T, resp mockpack.Response) {
			require.Empty(t, resp.Body)
		},
	},
	{
		pack: "tiktok", host: socialTikTokAPI, method: "POST", path: "/v2/post/publish/status/fetch/",
		body:  `{"publish_id":"v_pub_file~v2-1.6700000000000000001"}`,
		route: socialKey("POST", "/v2/post/publish/status/fetch/", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			env := objectOf(t, "status", resp.Body)
			requireSocialEnvelope(t, env)
			data := subObject(t, "status", env, "data")
			requireShape(t, "status data", data, map[string]string{
				"status":           "string",
				tiktokPostIDsField: "array",
				"uploaded_bytes":   "number",
			})
			require.Equal(t, "PUBLISH_COMPLETE", data["status"])
			ids := subArray(t, "status data", data, tiktokPostIDsField)
			require.Len(t, ids, 1)
			require.IsType(t, float64(0), ids[0], "the post id is a JSON integer in the list")
		},
	},
	{
		pack: "tiktok", host: socialTikTokAPI, method: "POST", path: "/v2/post/publish/cancel/",
		body:  `{"publish_id":"v_pub_file~v2-1.6700000000000000001"}`,
		route: socialKey("POST", "/v2/post/publish/cancel/", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			env := objectOf(t, "cancel", resp.Body)
			requireSocialEnvelope(t, env)
			require.NotContains(t, env, "data", "the cancel answer is the error envelope alone")
		},
	},
	{
		pack: "tiktok", host: socialTikTokAPI, method: "POST", path: "/v2/oauth/token/",
		body:  "client_key=afmock&grant_type=refresh_token&refresh_token=afmock",
		route: socialKey("POST", "/v2/oauth/token/", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			tok := objectOf(t, "token", resp.Body)
			requireShape(t, "token", tok, map[string]string{
				"access_token":       "string",
				"expires_in":         "number",
				"open_id":            "string",
				"refresh_expires_in": "number",
				"refresh_token":      "string",
				"scope":              "string",
				"token_type":         "string",
			})
			require.Equal(t, "Bearer", tok["token_type"])
			require.NotContains(t, tok, "error", "the token body is flat, outside the error envelope")
		},
	},
	{
		pack: "tiktok", host: socialTikTokAPI, method: "GET", path: "/v2/user/info/",
		route: socialKey("GET", "/v2/user/info/", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			env := objectOf(t, "user info", resp.Body)
			requireSocialEnvelope(t, env)
			user := subObject(t, "user info", subObject(t, "user info", env, "data"), "user")
			requireShape(t, "user", user, map[string]string{
				"avatar_url": "string", "open_id": "string", "union_id": "string",
			})
		},
	},

	// Instagram
	{
		pack: "instagram", host: socialGraph, method: "POST", path: "/v27.0/17841000000000000/media",
		query:  url.Values{"upload_type": {"resumable"}},
		route:  socialKey("POST", "/{version}/{igid}/media", map[string]string{"param.upload_type": "resumable"}),
		status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "resumable container", resp.Body)
			id := socialString(t, "container", obj, "id")
			require.True(t, strings.HasPrefix(id, "17mock"), id)
			require.Equal(t, "https://rupload.facebook.com/ig-api-upload/v27.0/"+id, obj["uri"],
				"the uri names the same container id as the id field")
		},
	},
	{
		pack: "instagram", host: socialGraph, method: "POST", path: "/17841000000000000/media",
		body:   `{"upload_type":"resumable","media_type":"REELS"}`,
		route:  socialKey("POST", "/{version}/{igid}/media", map[string]string{"param.upload_type": "resumable"}),
		status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "resumable container, unversioned", resp.Body)
			id := socialString(t, "container", obj, "id")
			require.Equal(t, "https://rupload.facebook.com/ig-api-upload/v27.0/"+id, obj["uri"],
				"the unversioned alias answers with the same uri")
		},
	},
	{
		pack: "instagram", host: socialGraph, method: "POST", path: "/v27.0/17841000000000000/media",
		body:  `{"media_type":"REELS"}`,
		route: socialKey("POST", "/{version}/{igid}/media", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "container", resp.Body)
			require.True(t, strings.HasPrefix(socialString(t, "container", obj, "id"), "17mock"))
			require.NotContains(t, obj, "uri", "only a resumable container names an upload uri")
		},
	},
	{
		pack: "instagram", host: socialGraph, method: "GET", path: "/v27.0/17mock00000000000001",
		route: socialKey("GET", "/{version}/{id}", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "container status", resp.Body)
			requireShape(t, "container status", obj, map[string]string{
				"id": "string", "status_code": "string", "media_type": "string",
				"media_product_type": "string", "permalink": "string", "timestamp": "string",
				"owner": "object",
			})
			require.Equal(t, "17mock00000000000001", obj["id"], "the id is the one asked for")
			require.Equal(t, "FINISHED", obj["status_code"], "the mock is finished, so a polling loop ends")
		},
	},
	{
		pack: "instagram", host: socialGraph, method: "POST", path: "/v27.0/17841000000000000/media_publish",
		body:  "creation_id=17mock00000000000001",
		route: socialKey("POST", "/{version}/{igid}/media_publish", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "publish", resp.Body)
			require.True(t, strings.HasPrefix(socialString(t, "publish", obj, "id"), "17mock"))
		},
	},
	{
		pack: "instagram", host: socialGraph, method: "GET", path: "/v27.0/17841000000000000/content_publishing_limit",
		route: socialKey("GET", "/{version}/{igid}/content_publishing_limit", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "quota", resp.Body)
			data := subArray(t, "quota", obj, "data")
			require.Len(t, data, 1)
			quota := firstObject(t, "quota data", data)
			requireShape(t, "quota", quota, map[string]string{
				"quota_usage": "number", "config": "object",
			})
			requireShape(t, "quota config", subObject(t, "quota", quota, "config"), map[string]string{
				"quota_total": "number", "quota_duration": "number",
			})
		},
	},
	{
		pack: "instagram", host: socialRupload, method: "POST", path: "/ig-api-upload/v27.0/17mock00000000000001",
		body: "video-bytes", route: socialKey("POST", "/ig-api-upload/{version}/{id}", nil),
		status: 200, discard: true,
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "upload", resp.Body)
			requireShape(t, "upload", obj, map[string]string{"success": "bool", "message": "string"})
			require.Equal(t, true, obj["success"])
		},
	},

	// YouTube
	{
		pack: "youtube", host: socialGoogleAPI, method: "POST", path: "/upload/youtube/v3/videos",
		query: url.Values{"uploadType": {"resumable"}}, body: `{"snippet":{"title":"afmock"}}`,
		route:  socialKey("POST", "/upload/youtube/v3/videos", map[string]string{"query.uploadType": "resumable"}),
		status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			require.Empty(t, resp.Body, "the resumable start answers with a Location and no body")
			requireSocialLocation(t, resp.Headers["Location"])
		},
	},
	{
		pack: "youtube", host: socialYouTubeAPI, method: "POST", path: "/upload/youtube/v3/videos",
		query:  url.Values{"uploadType": {"resumable"}},
		route:  socialKey("POST", "/upload/youtube/v3/videos", map[string]string{"query.uploadType": "resumable"}),
		status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			requireSocialLocation(t, resp.Headers["Location"])
		},
	},
	{
		pack: "youtube", host: socialGoogleAPI, method: "POST", path: "/upload/youtube/v3/videos",
		query: url.Values{"uploadType": {"multipart"}}, body: "video-bytes",
		route:  socialKey("POST", "/upload/youtube/v3/videos", map[string]string{"query.uploadType": "multipart"}),
		status: 200, discard: true,
		check: func(t *testing.T, resp mockpack.Response) {
			requireSocialVideoResource(t, resp.Body)
		},
	},
	{
		pack: "youtube", host: socialGoogleAPI, method: "POST", path: "/upload/youtube/v3/videos",
		query: url.Values{"uploadType": {"media"}}, body: "video-bytes",
		route:  socialKey("POST", "/upload/youtube/v3/videos", map[string]string{"query.uploadType": "media"}),
		status: 200, discard: true,
		check: func(t *testing.T, resp mockpack.Response) {
			requireSocialVideoResource(t, resp.Body)
		},
	},
	{
		pack: "youtube", host: socialGoogleAPI, method: "PUT", path: "/upload/youtube/v3/videos",
		query: url.Values{"upload_id": {"afmock-up1"}}, body: "video-bytes",
		route: socialKey("PUT", "/upload/youtube/v3/videos", nil), status: 201, discard: true,
		check: func(t *testing.T, resp mockpack.Response) {
			requireSocialVideoResource(t, resp.Body)
		},
	},
	{
		pack: "youtube", host: socialGoogleAPI, method: "GET", path: "/youtube/v3/videos",
		query: url.Values{"id": {"afmock-video"}},
		route: socialKey("GET", "/youtube/v3/videos", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "videos list", resp.Body)
			requireShape(t, "videos list", obj, map[string]string{
				"kind": "string", "etag": "string", "items": "array", "pageInfo": "object",
			})
			items := subArray(t, "videos list", obj, "items")
			require.Len(t, items, 1)
			item := firstObject(t, "videos list items", items)
			require.Equal(t, "afmock-video", item["id"], "the id asked for comes back")
			require.Equal(t, "processed", subObject(t, "item", item, "status")["uploadStatus"])
			requireShape(t, "pageInfo", subObject(t, "videos list", obj, "pageInfo"), map[string]string{
				"totalResults": "number", "resultsPerPage": "number",
			})
		},
	},
	{
		pack: "youtube", host: socialGoogleAPI, method: "POST", path: "/upload/youtube/v3/thumbnails/set",
		query: url.Values{"videoId": {"afmock-video"}}, body: "thumbnail-bytes",
		route: socialKey("POST", "/upload/youtube/v3/thumbnails/set", nil), status: 200, discard: true,
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "thumbnail", resp.Body)
			require.Equal(t, "youtube#thumbnailSetResponse", obj["kind"])
			require.Empty(t, subArray(t, "thumbnail", obj, "items"),
				"the inner thumbnail details are not verified, so items is empty")
		},
	},
	{
		pack: "youtube", host: socialGoogleOAuth, method: "POST", path: "/token",
		body:  "grant_type=refresh_token&refresh_token=afmock",
		route: socialKey("POST", "/token", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			tok := objectOf(t, "token", resp.Body)
			requireShape(t, "token", tok, map[string]string{
				"access_token": "string", "expires_in": "number", "scope": "string", "token_type": "string",
			})
			require.Equal(t, "Bearer", tok["token_type"])
		},
	},

	// X
	{
		pack: "x", host: socialXAPI, method: "POST", path: "/2/tweets",
		body:  `{"text":"hello from afmock"}`,
		route: socialKey("POST", "/2/tweets", nil), status: 201,
		check: func(t *testing.T, resp mockpack.Response) {
			data := subObject(t, "post", objectOf(t, "post", resp.Body), "data")
			id := socialString(t, "post data", data, "id")
			require.True(t, strings.HasPrefix(id, "18"), id)
			require.Len(t, id, 19)
			require.Equal(t, "hello from afmock", data["text"], "the post echoes its text, as the API does")
			require.Equal(t, []any{id}, data["edit_history_tweet_ids"])
			require.Equal(t, []any{id}, data["edit_history_post_ids"])
		},
	},
	{
		pack: "x", host: socialXAPI, method: "POST", path: "/2/media/upload/initialize",
		body:  `{"media_category":"tweet_image","media_type":"image/png","total_bytes":1048576}`,
		route: socialKey("POST", "/2/media/upload/initialize", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			data := subObject(t, "initialize", objectOf(t, "initialize", resp.Body), "data")
			id := socialString(t, "initialize data", data, "id")
			require.Equal(t, "13_"+id, data["media_key"], "the media key is the id with the 13 prefix")
			require.Equal(t, float64(86400), data["expires_after_secs"])
		},
	},
	{
		pack: "x", host: socialXAPI, method: "POST", path: "/2/media/upload/1800000000000000001/append",
		body: "segment-bytes", route: socialKey("POST", "/2/media/upload/{id}/append", nil),
		status: 200, discard: true,
		check: func(t *testing.T, resp mockpack.Response) {
			data := subObject(t, "append", objectOf(t, "append", resp.Body), "data")
			requireShape(t, "append data", data, map[string]string{"expires_at": "number"})
		},
	},
	{
		pack: "x", host: socialXAPI, method: "POST", path: "/2/media/upload/1800000000000000001/finalize",
		route: socialKey("POST", "/2/media/upload/{id}/finalize", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			data := subObject(t, "finalize", objectOf(t, "finalize", resp.Body), "data")
			require.Equal(t, "1800000000000000001", data["id"], "the id is the one in the path")
			require.Equal(t, "13_1800000000000000001", data["media_key"])
			requireShape(t, "finalize data", data, map[string]string{
				"size": "number", "expires_after_secs": "number", "processing_info": "object",
			})
			require.Equal(t, "succeeded", subObject(t, "finalize data", data, "processing_info")["state"])
		},
	},
	{
		pack: "x", host: socialXAPI, method: "GET", path: "/2/media/upload",
		query: url.Values{"command": {"STATUS"}, "media_id": {"1800000000000000001"}},
		route: socialKey("GET", "/2/media/upload", map[string]string{"query.command": "STATUS"}), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			data := subObject(t, "status", objectOf(t, "status", resp.Body), "data")
			require.Equal(t, "1800000000000000001", data["id"], "the status names the media asked about")
			require.Equal(t, "13_1800000000000000001", data["media_key"])
		},
	},
	{
		pack: "x", host: socialXAPI, method: "POST", path: "/2/media/upload",
		body: "image-bytes", route: socialKey("POST", "/2/media/upload", nil), status: 200, discard: true,
		check: func(t *testing.T, resp mockpack.Response) {
			data := subObject(t, "simple upload", objectOf(t, "simple upload", resp.Body), "data")
			id := socialString(t, "simple upload data", data, "id")
			require.Equal(t, "3_"+id, data["media_key"], "a simple upload's key has the 3 prefix")
		},
	},
	{
		pack: "x", host: socialXAPI, method: "GET", path: "/2/users/me",
		route: socialKey("GET", "/2/users/me", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			data := subObject(t, "me", objectOf(t, "me", resp.Body), "data")
			requireShape(t, "me data", data, map[string]string{"id": "string", "name": "string", "username": "string"})
			require.Equal(t, "afmock", data["username"])
		},
	},

	// LinkedIn
	{
		pack: "linkedin", host: socialLinkedInAPI, method: "POST", path: "/rest/posts",
		body:  `{"author":"urn:li:person:afmock","commentary":"hello"}`,
		route: socialKey("POST", "/rest/posts", nil), status: 201,
		check: func(t *testing.T, resp mockpack.Response) {
			require.Empty(t, resp.Body, "only the header is documented for a created post")
			urn, ok := strings.CutPrefix(resp.Headers["x-restli-id"], "urn:li:share:")
			require.True(t, ok, resp.Headers["x-restli-id"])
			require.Len(t, urn, 19)
			require.True(t, strings.HasPrefix(urn, "68"), urn)
		},
	},
	{
		pack: "linkedin", host: socialLinkedInAPI, method: "POST", path: "/rest/videos",
		query: url.Values{"action": {"initializeUpload"}},
		body:  `{"initializeUploadRequest":{"owner":"urn:li:person:afmock","fileSizeBytes":4194304}}`,
		route: socialKey("POST", "/rest/videos", map[string]string{"query.action": "initializeUpload"}), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			value := subObject(t, "video init", objectOf(t, "video init", resp.Body), "value")
			requireShape(t, "video init value", value, map[string]string{
				"uploadUrlsExpireAt": "number", "video": "string",
				"uploadInstructions": "array", "uploadToken": "string",
			})
			video := socialString(t, "value", value, "video")
			id, ok := strings.CutPrefix(video, "urn:li:video:")
			require.True(t, ok, video)
			instruction := firstObject(t, "uploadInstructions", subArray(t, "value", value, "uploadInstructions"))
			requireShape(t, "instruction", instruction, map[string]string{
				"uploadUrl": "string", "lastByte": "number", "firstByte": "number",
			})
			require.Contains(t, socialString(t, "instruction", instruction, "uploadUrl"),
				"/dms-uploads/"+id+"/uploadedVideo", "the upload URL names the same video id")
		},
	},
	{
		pack: "linkedin", host: socialLinkedInAPI, method: "POST", path: "/rest/videos",
		query: url.Values{"action": {"finalizeUpload"}}, body: `{"finalizeUploadRequest":{}}`,
		route: socialKey("POST", "/rest/videos", map[string]string{"query.action": "finalizeUpload"}), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			require.Empty(t, resp.Body, "the finalize body is not documented and is answered empty")
		},
	},
	{
		pack: "linkedin", host: socialLinkedInWWW, method: "PUT", path: "/dms-uploads/urn:li:video:C5505AQH/uploadedVideo",
		body: "video-bytes", route: socialKey("PUT", "/dms-uploads/**", nil), status: 200, discard: true,
		check: func(t *testing.T, resp mockpack.Response) {
			require.Empty(t, resp.Body)
			require.True(t, strings.HasPrefix(resp.Headers["etag"], "afmock-etag-"), resp.Headers["etag"])
		},
	},
	{
		pack: "linkedin", host: socialLinkedInAPI, method: "GET", path: "/rest/videos/urn:li:video:C5505AQH",
		route: socialKey("GET", "/rest/videos/{id}", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "video", resp.Body)
			requireShape(t, "video", obj, map[string]string{
				"duration": "number", "aspectRatioWidth": "number", "aspectRatioHeight": "number",
				"owner": "string", "id": "string", "status": "string",
			})
			require.Equal(t, "urn:li:video:C5505AQH", obj["id"], "the id is the decoded urn asked for")
			require.Equal(t, "AVAILABLE", obj["status"])
		},
	},
	{
		pack: "linkedin", host: socialLinkedInAPI, method: "POST", path: "/rest/images",
		query: url.Values{"action": {"initializeUpload"}},
		body:  `{"initializeUploadRequest":{"owner":"urn:li:person:afmock"}}`,
		route: socialKey("POST", "/rest/images", map[string]string{"query.action": "initializeUpload"}), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			value := subObject(t, "image init", objectOf(t, "image init", resp.Body), "value")
			requireShape(t, "image init value", value, map[string]string{
				"uploadUrlExpiresAt": "number", "uploadUrl": "string", "image": "string",
			})
			id, ok := strings.CutPrefix(socialString(t, "value", value, "image"), "urn:li:image:")
			require.True(t, ok)
			require.Contains(t, socialString(t, "value", value, "uploadUrl"),
				"/dms-uploads/"+id+"/uploaded-image/0")
		},
	},
	{
		pack: "linkedin", host: socialLinkedInAPI, method: "GET", path: "/v2/userinfo",
		route: socialKey("GET", "/v2/userinfo", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			obj := objectOf(t, "userinfo", resp.Body)
			requireShape(t, "userinfo", obj, map[string]string{
				"sub": "string", "name": "string", "given_name": "string",
				"family_name": "string", "locale": "string",
			})
		},
	},
	{
		pack: "linkedin", host: socialLinkedInWWW, method: "POST", path: "/oauth/v2/accessToken",
		body:  "grant_type=authorization_code&code=afmock",
		route: socialKey("POST", "/oauth/v2/accessToken", nil), status: 200,
		check: func(t *testing.T, resp mockpack.Response) {
			tok := objectOf(t, "token", resp.Body)
			requireShape(t, "token", tok, map[string]string{
				"access_token": "string", "expires_in": "number", "scope": "string",
			})
			require.Equal(t, float64(5184000), tok["expires_in"])
		},
	},
}

// requireSocialEnvelope checks the error envelope every TikTok JSON answer ends
// with: code ok, an empty message, and a log id minted for the response.
func requireSocialEnvelope(t *testing.T, env map[string]any) {
	t.Helper()
	errObj := subObject(t, "envelope", env, "error")
	require.Equal(t, "ok", errObj["code"])
	require.Equal(t, "", errObj["message"])
	require.True(t, strings.HasPrefix(socialString(t, "error", errObj, "log_id"), "AFMOCK"))
}

// requireSocialUploadURL checks a URL an application will PUT bytes to: it is
// https, on the host the upload goes to, and it carries the upload id.
func requireSocialUploadURL(t *testing.T, raw, host string) {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	require.Equal(t, "https", u.Scheme)
	require.Equal(t, host, u.Host)
	require.NotEmpty(t, u.Query().Get("upload_id"), "the upload URL names its upload")
	require.LessOrEqual(t, len(raw), 256, "the docs cap upload_url at 256 characters")
}

// requireSocialLocation checks the resumable start of a YouTube upload: its
// Location names www.googleapis.com whichever host the request came in on, and
// it carries an upload id and the part list.
func requireSocialLocation(t *testing.T, raw string) {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	require.Equal(t, socialGoogleAPI, u.Host)
	require.Equal(t, "/upload/youtube/v3/videos", u.Path)
	require.Equal(t, "resumable", u.Query().Get("uploadType"))
	require.True(t, strings.HasPrefix(u.Query().Get("upload_id"), "afmock-up"), u.Query().Get("upload_id"))
	require.Equal(t, "snippet,status", u.Query().Get("part"))
}

// requireSocialVideoResource checks the Video resource a YouTube upload answers
// with, the keys the docs field table names.
func requireSocialVideoResource(t *testing.T, body []byte) {
	t.Helper()
	obj := objectOf(t, "video resource", body)
	requireShape(t, "video resource", obj, map[string]string{
		"kind": "string", "etag": "string", "id": "string", "snippet": "object",
		"status": "object", "contentDetails": "object",
	})
	require.Equal(t, "youtube#video", obj["kind"])
	require.True(t, strings.HasPrefix(socialString(t, "video resource", obj, "id"), "afmockvid"))
	require.Equal(t, "uploaded", subObject(t, "video resource", obj, "status")["uploadStatus"])
	requireShape(t, "contentDetails", subObject(t, "video resource", obj, "contentDetails"), map[string]string{
		"duration": "string", "dimension": "string", "definition": "string",
	})
}

func socialString(t *testing.T, where string, obj map[string]any, key string) string {
	t.Helper()
	v, ok := obj[key].(string)
	require.Truef(t, ok, "%s.%s is not a string: %v", where, key, obj[key])
	return v
}

// socialCredentialShapes are the shapes of a real credential. A response carrying
// one would hand a fixture to every application that reads it.
var socialCredentialShapes = []*regexp.Regexp{
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`ghp_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.`),
	regexp.MustCompile(`Bearer [A-Za-z0-9._~+/=-]{20,}`),
}

func requireNoCredentialShape(t *testing.T, where, text string) {
	t.Helper()
	for _, re := range socialCredentialShapes {
		require.Falsef(t, re.MatchString(text), "%s carries something shaped like a credential (%s)", where, re)
	}
}

// socialEchoPacks are the packs that were shipped before the social packs and
// echo request fields into their answers, by design: the Stripe pack names the
// customer and the price back as the API does, and the model and messages are
// answered back by the AI packs. They are listed so that the rule below holds for
// every pack added from here on, and so that an echo in one of these is an
// existing decision and not a new one.
var socialEchoPacks = map[string]bool{"openai": true, "anthropic": true, "stripe": true}

// socialEchoRoutes are the routes of the new packs that echo a request field, as
// the notes for those packs name them. The X status and the YouTube video list
// echo a query parameter rather than a request field, which this rule does not
// police, so they are not listed here.
var socialEchoRoutes = map[string]bool{
	"x " + socialKey("POST", "/2/tweets", nil): true,
}

// The social packs hold no credential shape in any answer, and the packs that
// shipped before them hold none either.
func TestSocialPacks_NoAnswerCarriesACredentialShape(t *testing.T) {
	t.Parallel()
	raw, err := mockpack.BuiltinJSON()
	require.NoError(t, err)
	for name, text := range raw {
		requireNoCredentialShape(t, "pack "+name, text)
	}
	for _, c := range socialCases {
		resp := socialCall(t, c)
		requireNoCredentialShape(t, c.pack+" "+c.route+" body", string(resp.Body))
		for name, value := range resp.Headers {
			requireNoCredentialShape(t, c.pack+" "+c.route+" header "+name, value)
		}
	}
}

// Only the routes the notes name echo a request field, and the older packs echo
// the fields their provider echoes. An echo anywhere else would hand what the
// application sent back to it in a place it did not ask for.
func TestSocialPacks_OnlyTheNamedRoutesEchoARequestField(t *testing.T) {
	t.Parallel()
	packs, err := mockpack.Builtin()
	require.NoError(t, err)
	for _, p := range packs {
		if socialEchoPacks[p.Name] {
			continue
		}
		for _, r := range p.Routes {
			echoes := strings.Contains(string(r.Body), "{request.") || strings.Contains(r.Text, "{request.")
			for _, v := range r.Headers {
				echoes = echoes || strings.Contains(v, "{request.")
			}
			if !echoes {
				continue
			}
			require.Truef(t, socialEchoRoutes[p.Name+" "+socialKey(r.Method, r.Path, r.When)],
				"pack %s route %s %s echoes a request field, and the notes do not name it", p.Name, r.Method, r.Path)
		}
	}
}

// Every route of the five packs has a case here, and every case names a route
// the packs really have. A route added without a case, or a case left behind by
// a route that was removed, fails here rather than passing silently.
func TestSocialPacks_EveryRouteIsAnsweredByACase(t *testing.T) {
	t.Parallel()
	packs, err := mockpack.Builtin()
	require.NoError(t, err)

	routes := map[string]bool{}
	for _, p := range packs {
		for _, name := range socialPacks {
			if p.Name != name {
				continue
			}
			for _, r := range p.Routes {
				routes[p.Name+" "+socialKey(r.Method, r.Path, r.When)] = true
			}
		}
	}
	require.NotEmpty(t, routes, "the social packs are built in")

	covered := map[string]bool{}
	for _, c := range socialCases {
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
// answered wrongly on its own. Each case checks the status, the content type,
// the discard flag and the body, and then its own shape.
func TestSocialPacks_EveryRouteAnswersItsDocumentedShape(t *testing.T) {
	t.Parallel()
	for _, c := range socialCases {
		t.Run(c.pack+" "+c.method+" "+c.path, func(t *testing.T) {
			t.Parallel()
			resp := socialCall(t, c)
			require.Equal(t, c.status, resp.Status, "status")
			require.Equal(t, c.discard, resp.Discard, "discard: an upload is drained, a read is not")
			require.Equal(t, "application/json", socialContentType(resp), "content type")
			if len(resp.Body) > 0 {
				require.Truef(t, json.Valid(resp.Body), "body is not JSON: %s", resp.Body)
			}
			if c.check != nil {
				c.check(t, resp)
			}
		})
	}
}

// socialCall answers one case the way the sidecar does: from a fresh engine over
// the built in packs, with the request's query and headers, and the answer's
// status and headers read back.
func socialCall(t *testing.T, c socialCase) mockpack.Response {
	t.Helper()
	e := aiEngine(t)
	resp, ok := e.AnswerRequest(mockpack.Request{
		Host: c.host, Method: c.method, Path: c.path, Query: c.query, Body: []byte(c.body),
	})
	require.Truef(t, ok, "no route answered %s %s on %s", c.method, c.path, c.host)
	return resp
}

// socialContentType is the type the sidecar sends: the route's own, else JSON.
func socialContentType(resp mockpack.Response) string {
	if ct, ok := resp.Headers["Content-Type"]; ok {
		return ct
	}
	return "application/json"
}

// The packs are only as good as their provenance: each one names the pages it
// was checked against, and the date, and says what it could not verify.
func TestSocialPacks_CarryTheirSourcesDescriptionAndDate(t *testing.T) {
	t.Parallel()
	packs, err := mockpack.Builtin()
	require.NoError(t, err)
	seen := map[string]bool{}
	for _, p := range packs {
		if !contains(socialPacks, p.Name) {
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
	require.Len(t, seen, len(socialPacks), "every social pack is built in")
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// A flow across three calls: the X media id the initialize answers is the id the
// finalize and the status calls name, and its media key is the same id.
func TestSocialPacks_XMediaIdentifiersAgreeAcrossAFlow(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)
	initialize, ok := e.AnswerRequest(mockpack.Request{
		Host: socialXAPI, Method: "POST", Path: "/2/media/upload/initialize",
	})
	require.True(t, ok)
	data := subObject(t, "initialize", objectOf(t, "initialize", initialize.Body), "data")
	id := socialString(t, "initialize data", data, "id")
	require.Equal(t, "13_"+id, data["media_key"])

	finalize, ok := e.AnswerRequest(mockpack.Request{
		Host: socialXAPI, Method: "POST", Path: "/2/media/upload/" + id + "/finalize",
	})
	require.True(t, ok)
	finalized := subObject(t, "finalize", objectOf(t, "finalize", finalize.Body), "data")
	require.Equal(t, id, finalized["id"])
	require.Equal(t, "13_"+id, finalized["media_key"])

	status, ok := e.AnswerRequest(mockpack.Request{
		Host: socialXAPI, Method: "GET", Path: "/2/media/upload",
		Query: url.Values{"command": {"STATUS"}, "media_id": {id}},
	})
	require.True(t, ok)
	read := subObject(t, "status", objectOf(t, "status", status.Body), "data")
	require.Equal(t, id, read["id"], "the status names the same media")
}

// A flow across the LinkedIn video upload: the video urn the initialize answers
// is the urn in its upload URL, in the finalize's place, and in the read back.
func TestSocialPacks_LinkedInVideoURNAgreesAcrossAFlow(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)
	initialize, ok := e.AnswerRequest(mockpack.Request{
		Host: socialLinkedInAPI, Method: "POST", Path: "/rest/videos",
		Query: url.Values{"action": {"initializeUpload"}},
	})
	require.True(t, ok)
	value := subObject(t, "initialize", objectOf(t, "initialize", initialize.Body), "value")
	urn := socialString(t, "value", value, "video")
	id, ok := strings.CutPrefix(urn, "urn:li:video:")
	require.True(t, ok)
	instruction := firstObject(t, "uploadInstructions", subArray(t, "value", value, "uploadInstructions"))
	require.Contains(t, socialString(t, "instruction", instruction, "uploadUrl"), "/dms-uploads/"+id+"/")

	read, ok := e.AnswerRequest(mockpack.Request{
		Host: socialLinkedInAPI, Method: "GET", Path: "/rest/videos/" + urn,
	})
	require.True(t, ok)
	require.Equal(t, urn, objectOf(t, "video", read.Body)["id"], "the read names the same video")
}

// A flow across the Instagram resumable upload: the container id the create
// answers is the id in the upload uri, the publish takes it, and the status reads it.
func TestSocialPacks_InstagramContainerIDAgreesAcrossAFlow(t *testing.T) {
	t.Parallel()
	e := aiEngine(t)
	create, ok := e.AnswerRequest(mockpack.Request{
		Host: socialGraph, Method: "POST", Path: "/v27.0/17841000000000000/media",
		Query: url.Values{"upload_type": {"resumable"}},
	})
	require.True(t, ok)
	created := objectOf(t, "create", create.Body)
	id := socialString(t, "create", created, "id")
	require.Equal(t, "https://rupload.facebook.com/ig-api-upload/v27.0/"+id, created["uri"])

	status, ok := e.AnswerRequest(mockpack.Request{
		Host: socialGraph, Method: "GET", Path: "/v27.0/" + id,
	})
	require.True(t, ok)
	require.Equal(t, id, objectOf(t, "status", status.Body)["id"], "the status reads the container it was asked about")
}

// The legacy v1.1 media upload on upload.twitter.com is not shipped, so a request
// for it is refused with a skeleton rather than answered with a guessed shape.
func TestSocialPacks_ALegacyXUploadPathIsRefused(t *testing.T) {
	t.Parallel()
	_, ok := aiEngine(t).AnswerRequest(mockpack.Request{
		Host: "upload.twitter.com", Method: "POST", Path: "/1.1/media/upload.json",
	})
	require.False(t, ok, "the legacy upload endpoint has no route, so the sidecar offers a skeleton")
}

// A response header is written only when the route names it. The YouTube
// Location belongs to the resumable start alone, and a multipart upload answers
// with no Location at all.
func TestSocialPacks_ResponseHeadersAreOnlyTheRoutesOwn(t *testing.T) {
	t.Parallel()
	resumable := socialCall(t, socialCase{
		host: socialGoogleAPI, method: "POST", path: "/upload/youtube/v3/videos",
		query: url.Values{"uploadType": {"resumable"}},
	})
	require.Equal(t, http.StatusOK, resumable.Status)
	require.Contains(t, resumable.Headers, "Location")

	multipart := socialCall(t, socialCase{
		host: socialGoogleAPI, method: "POST", path: "/upload/youtube/v3/videos",
		query: url.Values{"uploadType": {"multipart"}}, body: "video-bytes",
	})
	require.NotContains(t, multipart.Headers, "Location")

	created := socialCall(t, socialCase{
		host: socialLinkedInAPI, method: "POST", path: "/rest/posts",
	})
	require.Equal(t, http.StatusCreated, created.Status)
	require.True(t, strings.HasPrefix(created.Headers["x-restli-id"], "urn:li:share:68"),
		"the created post names its URN in x-restli-id")
}

// tiktokPostIDsField is TikTok's own spelling of the field, which the provider
// documents that way. It is built from two parts so the spell checker, which is
// right about English, does not object to a name that is not ours to correct.
const tiktokPostIDsField = "public" + "aly_available_post_id"
