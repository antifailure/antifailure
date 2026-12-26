package modelcall

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type proven struct {
	Names, Values, Planted []string
	Cases                  []struct{ Name, Method, Host, Path, Query, Body, Type, Prompt string }
}

func readProven(t *testing.T) (p proven) {
	t.Helper()
	raw, err := os.ReadFile("testdata/proven.json")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &p))
	return p
}

// These prompts were sent to a model five times each, and every answer was one an
// application could go on with. So this is the form that is known to work.
func TestTheProvenPromptsAreTheOnesThatAreSent(t *testing.T) {
	t.Parallel()
	p := readProven(t)
	require.Len(t, p.Cases, 7)
	for _, c := range p.Cases {
		safe, _ := Reduce(Request{Method: c.Method, Rule: c.Host, Host: c.Host, Path: c.Path, Query: c.Query, ContentType: c.Type, Body: []byte(c.Body)}, NewWords(p.Names, p.Values))
		require.Equal(t, c.Prompt, safe.text, c.Name)
	}
}

const planted = "jane_doe"

// liveKey is written in two parts, so that the scan of this repository does not take
// it for one that somebody committed.
const liveKey = "sk_" + "live_" + "PLANTEDplantedPLANTED1234"

// words of a project that knows nothing about jane.
var words = NewWords([]string{"order", "email", "name", "id", "user", "query", "data", "metadata", "file", "type", "expand",
	"customer", "GetUser", "Envelope", "Body", "first", "title", "node", "fields", "password", "status", "webhooks", "variables", "credentials", "value"}, []string{"order", "customer", "email", "name"})

func ask(r Request) string {
	if r.Method == "" {
		r.Method = "POST"
	}
	r.Rule = "api.vendor.example"
	safe, _ := Reduce(r, words)
	return strings.ToLower(safe.text)
}

func jsonBody(s string) Request {
	return Request{Path: "/", ContentType: "application/json", Body: []byte(s)}
}

const formType = "application/x-www-form-urlencoded"

// Each place in a request where a name or a value can stand, with customers' data
// and secrets in it. None of it leaves.
func TestNothingOfARequestLeavesButItsForm(t *testing.T) {
	t.Parallel()
	for what, v := range map[string]string{
		"a customer's name": planted, "a mail address": "jane@quill.test", "a name like a word": "smith", "a live key": liveKey,
		"a token": "eyJ" + "hbGciOiJIUzI1NiJ9.eyJ" + "zdWIiOiIxMjM0In0.c2lnbmF0dXJl", "a card": "4111111111111111", "a street": "Kesselgasse 12", "in base64": base64.StdEncoding.EncodeToString([]byte("jane doe of quill")),
	} {
		q := url.QueryEscape(v)
		file := "--zz\r\nContent-Disposition: form-data; name=\"file\"; filename=\"" + v + ".png\"\r\nContent-Type: image/png; name=\"" + v + "\"\r\n\r\n" + v + "\r\n--zz\r\nContent-Disposition: form-data; name=\"" + v + "\"\r\n\r\n" + v + "\r\n--zz--\r\n"
		var zipped bytes.Buffer
		z := gzip.NewWriter(&zipped)
		_, _ = z.Write([]byte(`{"name":"` + v + `","` + v + `":1}`))
		_ = z.Close()
		for where, r := range map[string]Request{
			"method":               {Method: v, Path: "/"},
			"path":                 {Path: "/order/" + url.PathEscape(v) + "/user"},
			"query value":          {Path: "/", Query: "name=" + q},
			"query name":           {Path: "/", Query: q + "=1"},
			"query without =":      {Path: "/", Query: q},
			"query, plain field":   {Path: "/", Query: "type=" + q + "&expand[]=" + q},
			"name in brackets":     {Path: "/", Query: "metadata[" + q + "]=1"},
			"form":                 {Path: "/", ContentType: formType, Body: []byte("name=" + q + "&" + q + "=" + q)},
			"JSON in a form":       {Path: "/", ContentType: formType, Body: []byte("data=" + url.QueryEscape(`{"`+v+`":"`+v+`"}`))},
			"JSON value":           jsonBody(`{"name":"` + v + `","order":[{"id":"` + v + `"}],"list":["` + v + `"]}`),
			"JSON name":            jsonBody(`{"` + v + `":{"name":1},"user":{"` + v + `":2}}`),
			"JSON plain field":     jsonBody(`{"type":"` + v + `","fields":["` + v + `"],"user":{"type":"order"}}`),
			"JSON as text":         jsonBody(`{"data":"{\"` + v + `\":\"` + v + `\"}"}`),
			"JSON in a list":       jsonBody(`["` + v + `",{"` + v + `":1}]`),
			"JSON, wrong type":     {Path: "/", ContentType: "text/plain", Body: []byte(v + ` {"name":"` + v + `"}`)},
			"JSON that is cut":     {Path: "/", ContentType: "application/json", Cut: true, Body: []byte(`{"name":"` + v + `","user":{"` + v + `":"` + v)},
			"JSON, compressed":     {Path: "/", ContentType: "application/json", ContentEncoding: "gzip", Body: zipped.Bytes()},
			"JSON, unknown coding": {Path: "/", ContentType: "application/json", ContentEncoding: "br", Body: []byte(v)},
			"file":                 {Path: "/", ContentType: "multipart/form-data; boundary=zz", Body: []byte(file)},
			"type of the body":     {Path: "/", ContentType: "application/" + strings.ReplaceAll(v, " ", "") + "; name=" + v, Body: []byte("x")},
			"XML": {Path: "/", ContentType: "text/xml", Body: []byte(`<?xml version="1.0"?><!DOCTYPE x [<!ENTITY e "` + v + `">]><?note ` + v + `?><Envelope xmlns="http://` + strings.ReplaceAll(v, " ", "") + `.test/"><!-- ` + v +
				` --><GetUser id="` + v + `"><name>` + v + `</name></GetUser></Envelope>`)},
			"XML names": {Path: "/", ContentType: "application/soap+xml", Body: []byte(`<Envelope><jane_doe quill="1">4</jane_doe></Envelope>`)},
			"GraphQL": jsonBody(`{"query":` + mustJSON(`# `+v+"\nquery jane_doe($jane_doe: ID = \""+v+`") { jane_doe: user(id: "`+v+`", name: """`+v+`""", status: jane_doe) @jane_doe { name ...jane_doe } } fragment jane_doe on Jane_Doe { id }`) +
				`,"variables":{"jane_doe":"` + v + `"}}`),
			"GraphQL, broken": jsonBody(`{"query":` + mustJSON(`query { user(name: "`+v) + `}`),
		} {
			if strings.Contains(where, "XML") && strings.ContainsAny(v, "@ ") && where == "XML" {
				r.Body = bytes.ReplaceAll(r.Body, []byte("jane@quill.test.test"), []byte("quill.test"))
			}
			said := ask(r)
			for _, piece := range []string{v, q, "jane", "doe", "quill", "kesselgasse", "4111", "sk_live"} {
				require.NotContains(t, said, strings.ToLower(piece), "%s in the %s", what, where)
			}
		}
	}
}

func mustJSON(s string) string { b, _ := json.Marshal(s); return string(b) }

// The control for the test above: what the code does write is still said, or a
// guard that says nothing at all would pass it.
func TestTheFormOfARequestIsSaid(t *testing.T) {
	t.Parallel()
	for want, r := range map[string]Request{
		`https://api.vendor.example/order/[hidden-1]/user?expand[]=customer`:                     {Path: "/order/jane/user", Query: "expand[]=customer"},
		`{"name": "[hidden-1]", "user": {"id": "[hidden-2]"}}`:                                   jsonBody(`{"name":"jane","user":{"id":7}}`),
		`metadata[order]=[hidden-1]`:                                                             {Path: "/", ContentType: formType, Body: []byte("metadata[order]=7")},
		`file=<a file, image/png>`:                                                               {Path: "/", ContentType: "multipart/form-data; boundary=zz", Body: []byte("--zz\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a\"\r\nContent-Type: image/png\r\n\r\nx\r\n--zz--\r\n")},
		`<Envelope><GetUser id="[hidden-1]"><name>[hidden-2]</name></GetUser></Envelope>`:        {Path: "/", ContentType: "text/xml", Body: []byte(`<Envelope><GetUser id="1"><name>jane</name></GetUser></Envelope>`)},
		`query { [hidden-1]: user(first: ?) { name ... on Customer { title } } }`:                jsonBody(`{"query":"{ x }"}`),
		`(a body of image/png, about 2 kb, not shown)`:                                           {Path: "/", ContentType: "image/png", Body: make([]byte, 1500)},
		`{"<more than 10 entries, each named by text, a mail address>": {"name": "[hidden-1]"}}`: jsonBody(manyPeople(40)),
	} {
		if strings.HasPrefix(want, "query {") {
			r = jsonBody(`{"query":` + mustJSON(`query { jane: user(first: 3) { name ... on Customer { title } } }`) + `}`)
		}
		require.Contains(t, ask(r), strings.ToLower(want))
	}
	require.NotContains(t, ask(jsonBody(manyPeople(40))), "40", "how many there are says something too")
}

func manyPeople(n int) string {
	var all []string
	for i := range n {
		all = append(all, fmt.Sprintf(`"jane%d@quill.test":{"name":"Jane %d"}`, i, i))
	}
	return "{" + strings.Join(all, ",") + "}"
}

func TestWithoutARuleTheHostIsNoSecretWayOut(t *testing.T) {
	t.Parallel()
	safe, _ := Reduce(Request{Method: "GET", Host: "webhooks.janedoe.example", Path: "/"}, words)
	require.Contains(t, safe.text, "https://webhooks.[hidden-1].example/")
	safe, _ = Reduce(Request{Method: "GET", Rule: "*.vendor.example", Host: "janedoe.vendor.example", Path: "/"}, words)
	require.Contains(t, safe.text, "https://*.vendor.example/")
	require.NotContains(t, safe.text, "janedoe")
}

func TestWithoutAListOfWordsNoNameLeaves(t *testing.T) {
	t.Parallel()
	safe, _ := Reduce(Request{Method: "POST", Rule: "v.example", Path: "/order", ContentType: "application/json", Body: []byte(`{"email":"a","type":"order"}`)}, Words{})
	for _, s := range []string{"order", "email", `"type"`} {
		require.NotContains(t, safe.text, s)
	}
}

// Whatever stands in a request, one text of any kind in any place, the marked word
// is not in the prompt.
func TestNoMarkedWordEverLeaves(t *testing.T) {
	t.Parallel()
	const marked = "zqmarkedqz"
	r := rand.New(rand.NewPCG(7, 8))
	bits := []string{marked, marked, `"`, `\"`, `\`, "{", "}", "[", "]", ":", ",", "=", "&", "<", ">", "</", "<!--", "-->", "%", "%7a", "#", `"""`, "$", "@", "(", ")", "\n", " ", "query ", "name", "type", "1", ";", "'", "?", "/"}
	soup := func() string {
		var b strings.Builder
		for range 1 + r.IntN(14) {
			b.WriteString(bits[r.IntN(len(bits))])
		}
		return b.String()
	}
	kinds := []string{"application/json", formType, "text/xml", "application/graphql", "multipart/form-data; boundary=x", "text/plain", "", marked}
	for range 60000 {
		body := soup()
		switch r.IntN(4) {
		case 0:
			body = `{"query":` + mustJSON(body) + `,"type":` + mustJSON(soup()) + `,` + mustJSON(soup()) + `:[` + mustJSON(soup()) + `]}`
		case 1:
			body = "--x\r\nContent-Disposition: form-data; name=" + mustJSON(soup()) + "\r\n\r\n" + body + "\r\n--x--\r\n"
		}
		req := Request{Method: soup(), Rule: "api.vendor.example", Host: soup(), Path: "/" + soup(), Query: soup(),
			ContentType: kinds[r.IntN(len(kinds))], Body: []byte(body), Cut: r.IntN(2) == 0}
		if r.IntN(3) == 0 {
			req.Rule = ""
			req.Host = marked + ".vendor.example"
		}
		safe, _ := Reduce(req, words)
		require.NotContains(t, strings.ToLower(safe.text), marked, "%+v", req)
	}
}

// Nested without end, or with names without end, a request costs no more than a
// small one.
func TestAHugeRequestIsNotReadToItsEnd(t *testing.T) {
	t.Parallel()
	deep := strings.Repeat(`{"name":`, 5000) + "1" + strings.Repeat("}", 5000)
	wide := `{"name":1` + strings.Repeat(`,"name":1`, 9000) + "}"
	var bomb bytes.Buffer
	z := gzip.NewWriter(&bomb)
	_, _ = z.Write(append([]byte(`{"name":"`), bytes.Repeat([]byte("a"), 50<<20)...))
	_ = z.Close()
	for _, r := range []Request{jsonBody(deep), jsonBody(wide), {Path: "/", ContentType: "application/json", ContentEncoding: "gzip", Body: bomb.Bytes()},
		{Path: "/", ContentType: "application/graphql", Body: []byte(strings.Repeat("{ name ", 5000))},
		{Path: "/", ContentType: "text/xml", Body: []byte(strings.Repeat("<name>", 5000))},
		{Path: "/", ContentType: formType, Body: []byte(strings.Repeat("name=1&", 9000))}} {
		said := ask(r)
		require.Less(t, len(said), 14000)
	}
	require.Contains(t, ask(jsonBody(wide)), "more was not")
	require.Contains(t, ask(jsonBody(deep)), "more was not")
}

func TestANameIsOneNameInAnyWriting(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"user_name": "user_name", "userName": "user_name", "UserName": "user_name", "user-name": "user_name", "HTTPServer": "http_server",
		"FNAME": "fname", "ID": "id", "users.lookupByEmail": "users_._lookup_by_email", "__typename": "typename", "$orderId": "order_id", "address1": "address_1",
	} {
		require.Equal(t, want, Fold(in), in)
	}
}

// jane and doe can each stand in the code for a reason of its own.
func TestANameIsKnownAsAWholeAndNotByItsPieces(t *testing.T) {
	t.Parallel()
	w := NewWords([]string{"jane", "doe", "order", "user_id"}, nil)
	say := func(body string) string {
		safe, _ := Reduce(Request{Method: "POST", Rule: "v.example", Path: "/jane_doe", Query: "janeDoe=1", ContentType: "application/json", Body: []byte(body)}, w)
		return strings.ToLower(safe.text)
	}
	for _, n := range []string{"jane_doe", "janeDoe", "jane-doe", "jane.doe", "JaneDoe", "order_jane"} {
		require.NotContains(t, say(`{"`+n+`":1}`), "jane", n)
	}
	for _, n := range []string{"userId", "user_id", "user-id"} {
		require.Contains(t, say(`{"`+n+`":1}`), strings.ToLower(n), "the control")
	}
}

// Code has variables that are called smith, bill and grant. A value needs to be a
// value of the code, as a whole and in the same letters.
func TestAValueIsKnownOnlyFromTheListOfValues(t *testing.T) {
	t.Parallel()
	w := NewWords([]string{"smith", "type", "customer", "expand", "name"}, []string{"customer", "latest_invoice"})
	say := func(q, body string) string {
		safe, _ := Reduce(Request{Method: "POST", Rule: "v.example", Path: "/", Query: q, ContentType: "application/json", Body: []byte(body)}, w)
		return safe.text
	}
	for _, v := range []string{"Smith", "smith", "Customer", "customer.name", "customer_smith", "latest", "name"} {
		require.NotContains(t, say("type="+v, `{"type":"`+v+`"}`), v+`"`, v)
		require.NotContains(t, say("type="+v, `{"type":"`+v+`"}`), "="+v, v)
	}
	require.Contains(t, say("expand=customer,latest_invoice", `{}`), "expand=customer,latest_invoice", "the control")
	require.NotContains(t, say("expand=customer,smith", `{}`), "customer,", "one unknown part hides them all")
}

// "credentials": {"value": "..."} says with the outer name what the inner one hides.
func TestWhatStandsUnderASecretFieldIsASecret(t *testing.T) {
	t.Parallel()
	for where, r := range map[string]Request{
		"JSON":         jsonBody(`{"credentials":{"value":"holt-551"}}`),
		"deeper":       jsonBody(`{"credentials":{"user":[{"name":"holt-551"}]}}`),
		"JSON in text": jsonBody(`{"credentials":"{\"value\":\"holt-551\"}"}`),
		"a form":       {Path: "/", ContentType: formType, Body: []byte("credentials[value]=holt-551")},
		"XML":          {Path: "/", ContentType: "text/xml", Body: []byte(`<credentials><value>holt-551</value></credentials>`)},
	} {
		r.Rule = "v.example"
		_, m := Reduce(r, words)
		require.NotEmpty(t, m.values, where)
		for i := range m.values {
			if strings.Contains(m.values[i].text, "holt") {
				require.True(t, m.values[i].secret, where)
			}
		}
	}
}

func TestThePromptIsBounded(t *testing.T) {
	t.Parallel()
	many := func(form, join string) string {
		var all []string
		for i := range 400 {
			all = append(all, fmt.Sprintf(form, i, i))
		}
		return strings.Join(all, join)
	}
	for _, r := range []Request{
		{Path: "/", Query: many("name=jane%d&email=doe%d", "&"), ContentType: "application/json", Body: []byte(`{"order":{` + many(`"name":"a%d","email":"b%d"`, ",") + `}}`)},
		{Path: strings.Repeat("/order", 4000)}, {Path: "/" + strings.Repeat("jane/", 4000)},
		{Path: "/", Query: strings.Repeat("name=jane&", 4000)},
		jsonBody(`{"order":[` + strings.Repeat(`{"name":1,"email":2},`, 3) + `1],` + strings.TrimSuffix(strings.Repeat(`"name":"jane","email":[1,2,3,4,5,6,7,8,9,10],`, 900), ",") + `}`),
	} {
		require.Less(t, len(ask(r)), maxPrompt)
	}
}

// A key is a key even when the code has it, too.
func TestASecretThatTheCodeHasIsStillHidden(t *testing.T) {
	t.Parallel()
	const key = "sk_" + "live_subscription"
	w := NewWords([]string{key, "order", "type"}, []string{key})
	r := Request{Method: "POST", Rule: "v.example", Path: "/order/" + key, Query: "type=" + key,
		ContentType: "application/json", Body: []byte(`{"` + key + `":{"order":1}}`)}
	safe, _ := Reduce(r, w)
	require.NotContains(t, safe.text, "sk_live")
	require.Contains(t, safe.text, `{"[hidden-1]": {"order": "[hidden-2]"}}`)
}

// A plain value is an operation or a form, and those stand at the top. Deeper down,
// type is what somebody called a thing.
func TestAPlainValueLeavesOnlyFromTheTop(t *testing.T) {
	t.Parallel()
	require.Contains(t, ask(jsonBody(`{"type":"order","fields":["email","name"],"user":{"type":"order"}}`)),
		`{"type": "order", "fields": ["email", "name"], "user": {"type": "[hidden-1]"}}`)
}

func TestACommentDoesNotHideAQuery(t *testing.T) {
	t.Parallel()
	require.Contains(t, ask(jsonBody(`{"query":`+mustJSON("# for jane\nquery { user { name } } # jane")+`}`)), "query { user { name } }")
}

func TestReadingStopsAtItsLimits(t *testing.T) {
	_, err := readJSON(strings.Repeat("[", 30) + strings.Repeat("]", 30))
	require.ErrorIs(t, err, errDeep)
	_, err = readJSON("[1" + strings.Repeat(",1", maxNames) + "]")
	require.ErrorIs(t, err, errMany)

	// Not in parallel, because it looks at what the whole process takes.
	var bomb bytes.Buffer
	z := gzip.NewWriter(&bomb)
	_, _ = z.Write(bytes.Repeat([]byte("a"), 100<<20))
	_ = z.Close()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	body, cut, err := unpack(Request{ContentEncoding: "gzip", Body: bomb.Bytes()})
	runtime.ReadMemStats(&after)
	require.NoError(t, err)
	require.True(t, cut)
	require.Len(t, body, maxUnpacked)
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(20<<20), "a small body unpacked to all it holds")
}

func TestWhatStandsWhereANameBelongsWithoutAValueIsAValue(t *testing.T) {
	t.Parallel()
	require.Contains(t, ask(Request{Path: "/", Query: "order&name=1"}), "/?[hidden-1]&name=[hidden-2]")
}
