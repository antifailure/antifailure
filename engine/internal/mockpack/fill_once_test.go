package mockpack_test

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// An answer is put together once, however many placeholders are in it. Part of its
// text is what the request sent, so a request chooses how many there are. Putting the
// whole together again for each one copied 62 GB for one request of a megabyte.
//
// What is held is the bytes built for a request and for one that is twice as long, and
// twice again. That is four times the bytes when each is copied once, and sixteen when
// the whole is copied for each placeholder. Doubling once would tell two from four, and
// the race detector alone moves the count by half. A slow machine builds as many as a
// fast one, so nothing here looks at a clock. Not parallel, because the count is the
// whole program's.
func TestALongerRequestIsNotCopiedMoreOften(t *testing.T) {
	for _, c := range []struct {
		name, method, path, route, sent string
	}{
		{"a query placeholder", "POST", "/a", `{"method":"POST","path":"/a","body":{"text":"{request.text}"}}`, "x{query.}"},
		{"a request placeholder", "POST", "/a", `{"method":"POST","path":"/a","body":{"text":"{request.text}"}}`, "x{request.x}"},
		{"an identifier", "POST", "/a", `{"method":"POST","path":"/a","body":{"text":"{request.text}"}}`, "x{id:a_}"},
		{"a plain text answer", "POST", "/a", `{"method":"POST","path":"/a","text":"{request.text}"}`, "x{query.}"},
		{"a header", "POST", "/a", `{"method":"POST","path":"/a","body":{},"headers":{"X-Text":"{request.text}"}}`, "x{query.}"},
		{"a change to an object", "PATCH", "/a/x", `{"method":"PATCH","path":"/a/{id}","merge":"things","body":{"text":"{request.text}"}}`, `"{request.x}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, err := mockpack.Parse([]byte(`{"name":"p","hosts":["p.test"],"routes":[
{"method":"POST","path":"/things","store":"things","body":{"id":"x"}},` + c.route + `]}`))
			require.NoError(t, err)
			built := func(size int) float64 {
				body, err := json.Marshal(map[string]string{"text": strings.Repeat(c.sent, size/len(c.sent))})
				require.NoError(t, err)
				e := mockpack.New([]mockpack.Pack{p})
				_, ok := e.Answer("p.test", "POST", "/things", nil)
				require.True(t, ok)
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				resp, ok := e.Answer("p.test", c.method, c.path, body)
				runtime.ReadMemStats(&after)
				require.True(t, ok)
				require.Equal(t, 200, resp.Status)
				return float64(after.TotalAlloc - before.TotalAlloc)
			}
			// The least of a few, because the runtime builds things of its own now and then.
			least := func(size int) float64 {
				n := built(size)
				for range 2 {
					n = min(n, built(size))
				}
				return n
			}
			one, two := least(64<<10), least(256<<10)
			t.Logf("%.2f times", two/one)
			// Between the 7 that one pass was ever seen to take, with the race detector
			// on, and the 15 of the copies.
			require.Less(t, two/one, 10.5, "%.0f KB were built for 64 KB sent, and %.0f KB for 256 KB", one/1024, two/1024)
			require.Less(t, one, float64(64*64<<10), "bytes built for a request of 64 KB")
		})
	}
}

// Reading the text again for each placeholder builds nothing, so the test above cannot
// see it. Here the bytes that every search goes through are counted, for each way the
// filling is used, on texts made to be read again: many openings with one end far away,
// or none, or with one brace that makes each of them no placeholder.
func TestALongerRequestIsNotReadMoreOften(t *testing.T) {
	const plain, update = `{"method":"POST","path":"/a","body":{"text":"{request.text}","last":"{request.last}"}}`,
		`{"method":"PATCH","path":"/a/{id}","merge":"things","body":{"text":"{request.text}","last":"{request.last}"}}`
	for _, open := range []string{`"{request.`, "{request.", "{query.", "{id:", `"{json:`, "{num:"} {
		for _, tail := range []string{"", "}", "}x", `}"`, `x}x}"`} {
			for method, route := range map[string]string{"POST": plain, "PATCH": update} {
				p, err := mockpack.Parse([]byte(`{"name":"p","hosts":["p.test"],"routes":[
{"method":"POST","path":"/things","store":"things","body":{"id":"x"}},` + route + `]}`))
				require.NoError(t, err)
				read := func(size int) float64 {
					body, err := json.Marshal(map[string]string{"text": strings.Repeat(open, size/len(open)) + tail})
					require.NoError(t, err)
					e := mockpack.New([]mockpack.Pack{p})
					_, _ = e.Answer("p.test", "POST", "/things", nil)
					n, stop := mockpack.CountReadForTest()
					defer stop()
					_, ok := e.Answer("p.test", method, map[string]string{"POST": "/a", "PATCH": "/a/x"}[method], body)
					require.True(t, ok)
					return float64(*n)
				}
				one, four := read(16<<10), read(64<<10)
				require.Greater(t, one, float64(16<<10), "the text was not looked at, so nothing was counted")
				require.Less(t, four/one, 4.5, "%s of %q and then %q: %.0f bytes read for 16 KB sent, and %.0f for 64 KB", method, open, tail, one, four)
				require.Less(t, one, float64(20*16<<10), "%s of %q and then %q", method, open, tail)
			}
		}
	}
}

// What is written in place of each placeholder, and what is left as it stands.
func TestEveryPlaceholderIsFilledWhereItStands(t *testing.T) {
	t.Parallel()
	p, err := mockpack.Parse([]byte(`{"name":"p","hosts":["p.test"],"routes":[
{"method":"POST","path":"/a","body":{"a":"{request.a}-{request.none}-{query.none}","n":"{json:request.n}","none":"{json:request.none}","one":"{id:x_}","same":"{id:x_}","other":"{id:y_}","num":"{num:12}","word":"{num:ab}"}},
{"method":"POST","path":"/things","store":"things","body":{"id":"x","name":"old","mail":"old@p.test"}},
{"method":"PATCH","path":"/things/{id}","merge":"things","body":{"name":"{request.name}","mail":"{request.mail}","both":"{request.name} {request.mail}"}}]}`))
	require.NoError(t, err)
	e := mockpack.New([]mockpack.Pack{p})
	resp, _ := e.Answer("p.test", "POST", "/a", []byte(`{"a":"{request.}{id:x_}","n":7}`))
	require.JSONEq(t, `{"a":"x_mock00000000000001--","n":7,"none":null,"one":"x_mock00000000000001","same":"x_mock00000000000001","other":"y_mock00000000000002",
"num":"1200000000000000003","word":"{num:ab}"}`, string(resp.Body))
	_, _ = e.Answer("p.test", "POST", "/things", nil)
	resp, _ = e.Answer("p.test", "PATCH", "/things/x", []byte(`{"name":"new"}`))
	require.JSONEq(t, `{"id":"x","name":"new","mail":"old@p.test","both":"new "}`, string(resp.Body))
}
