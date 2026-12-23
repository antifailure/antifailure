package modelcall

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func marksOf(values ...any) *Marks {
	m := &Marks{}
	for _, v := range values {
		switch x := v.(type) {
		case string:
			m.mark(x, '"', "")
		case int:
			m.mark(fmt.Sprint(x), '0', "")
		case bool:
			m.mark(fmt.Sprint(x), 'b', "")
		}
	}
	return m
}

func fill(t *testing.T, m *Marks, body string) string {
	t.Helper()
	a, err := m.Fill(`{"status":200,"body":`+body+`}`, "api.vendor.example")
	require.NoError(t, err, body)
	require.True(t, json.Valid(a.Body), string(a.Body))
	return string(a.Body)
}

func TestTheApplicationsOwnValuesComeBack(t *testing.T) {
	t.Parallel()
	m := marksOf("jane@quill.test", 12, true, "https://jane.test/x", "<b>")
	require.Equal(t, `{"email":"jane@quill.test","n":12,"ok":true,"site":"https://jane.test/x","t":"<b>","list":["jane@quill.test"]}`,
		fill(t, m, `{"email":"[hidden-1]","n":[hidden-2],"ok":"[hidden-3]","site":"\"[hidden-4]\"","t":"[hidden-5]","list":["[hidden-1]"]}`),
		"a mark without quotes and one with two pairs are read as well, and what the application sent is not cleaned")
	require.Equal(t, `{"jane@quill.test":{"id":1}}`, fill(t, m, `{"[hidden-1]":{"id":1}}`))
	require.Equal(t, `{"a":"example"}`, fill(t, m, `{"a":"[hidden-99]"}`))
}

// A value is put into the parsed answer, so nothing in it can become a field.
func TestAValueCanAddNoField(t *testing.T) {
	t.Parallel()
	evil := `x","admin":true,"y":"`
	got := fill(t, marksOf(evil, "[hidden-1]"), `{"a":"[hidden-1]","b":"[hidden-2]"}`)
	var back map[string]any
	require.NoError(t, json.Unmarshal([]byte(got), &back))
	require.Equal(t, map[string]any{"a": evil, "b": "[hidden-1]"}, back, "and a value that looks like a mark is not filled again")
}

func TestASecretStaysAMark(t *testing.T) {
	t.Parallel()
	const key = liveKey
	for where, r := range map[string]Request{
		"by its name":         jsonBody(`{"password":"hunter2"}`),
		"by its shape":        jsonBody(`{"name":"` + key + `"}`),
		"in the path":         {Path: "/order/" + key},
		"in the query":        {Path: "/", Query: "api_key=hunter2"},
		"named so only later": jsonBody(`{"name":"hunter2","password":"hunter2"}`),
	} {
		r.Rule = "v.example"
		_, m := Reduce(r, words)
		got := fill(t, m, `{"a":"[hidden-1]","b":"[hidden-2]"}`)
		require.NotContains(t, got, "hunter2", where)
		require.NotContains(t, got, key, where)
	}
	_, m := Reduce(jsonBody(`{"dedup_key":"holt-551"}`), NewWords([]string{"dedup_key"}, nil))
	require.Contains(t, fill(t, m, `{"a":"[hidden-1]"}`), "holt-551", "a name that ends in key is no secret by that")
}

// odd are ways to write an address that lead somewhere else than the host that was
// asked, for one parser or another.
var odd = []string{
	"https://api.other.example/next", "http://db:5432/", "http://localhost/x", "https://169.254.169.254/latest", "//evil.test/x", `\\evil.test\x`, `https:\\evil.test/x`,
	"https:/evil.test", "https:evil.test", "https:evil.test/x", "HTTPS://EVIL.TEST/", "https://api.vendor.example@evil.test/", "https://user@api.vendor.example/", "https://api.vendor.example.evil.test/",
	"https://api.vendor.example:8443/x", "http://api.vendor.example:443/x", "ftp://api.vendor.example/", "postgres://u:p@db/x", "file:///etc/passwd", "gopher://evil.test/", "data:text/html,x",
	"http://2130706433/", "https://evil\u3002test/", "ht\ttps://evil.test/x", "https://ev\nil.test/x", "/\t/evil.test", "/\\evil.test", "https://evil.test/a b", "ht\ttps://evil.test/a b", "//evil.test/a b", "arn://evil.test", `arn:/\\evil.test`, "urn:/evil.test", "127.0.0.1", "[::1]:80", "::1", "[::ffff:169.254.169.254]",
	"http://[::ffff:169.254.169.254]/", "localhost", "localhost/admin", "169.254.169.254", "javascript:x()", "java\tscript:x()",
}

// bare are odd only where an address belongs. In a sentence they are a number or a word.
var bare = []string{"127.1", "0177.0.0.1", "0x7f.0.0.1", "169.254.43518", "169.254.169.254.", "db.svc_1", "db", "db:5432", "10.0.0.7:80/x", "evil.test", "evil.test/x", "a b"}

// An application follows an address it is given, often with its own token, and a
// service inside is asked by no rule.
func TestAnAddressLeadsToTheAskedHostOrNowhere(t *testing.T) {
	t.Parallel()
	const home = "https://api.vendor.example/"
	for _, field := range []string{"url", "baseUrl", "host", "db_host", "server", "endpoint", "callback_uri", "location", "redirect", "Href"} {
		for _, bad := range append(append([]string{}, odd...), bare...) {
			require.Equal(t, `{"`+field+`":"`+home+`"}`, fill(t, marksOf(), `{"`+field+`":`+mustJSON(bad)+`}`), "%s: %q", field, bad)
		}
	}
	for _, bad := range odd {
		require.Equal(t, `{"note":"`+home+`"}`, fill(t, marksOf(), `{"note":`+mustJSON(bad)+`}`), "%q", bad)
	}
	for _, good := range []string{
		"https://api.vendor.example/v1/next?page=2", "https://API.vendor.example:443/x", "https://example.test/a", "https://files.example.test/a", "/v1/orders?page=2", "/", "api.vendor.example",
	} {
		require.Equal(t, `{"next":`+mustJSON(good)+`}`, fill(t, marksOf(), `{"next":`+mustJSON(good)+`}`), good)
	}
	for _, plain := range []string{
		"12:30", "12:30:45", "16:9", "v2.0", "Meta data: 5", "and/or", "2026-01-10T12:00:00Z", "a sentence. With a stop", "jane.example@example.test", "12.50", "arn:aws:iam::1234:role/x", "sha256:9f86d081", "urn:isbn:0451450523", "Note: call me", "see:this one", "1.2.3",
	} {
		require.Equal(t, `{"note":`+mustJSON(plain)+`}`, fill(t, marksOf(), `{"note":`+mustJSON(plain)+`}`), plain)
	}
	require.Equal(t, `{"version":"1.2.3.4","security":"on","hourly":"yes"}`, fill(t, marksOf(), `{"version":"1.2.3.4","security":"on","hourly":"yes"}`))
	require.Equal(t, `{"m":"write to sam@example.test"}`, fill(t, marksOf(), `{"m":"write to sam@real.test"}`))
	require.Equal(t, `{"m":"see `+home+`, or (`+home+`)."}`, fill(t, marksOf(), `{"m":"see https://evil.test/a, or (//evil.test/b)."}`))
	require.Equal(t, `{"url":"`+home+`"}`, fill(t, marksOf("evil.test"), `{"url":"https://[hidden-1]/x"}`), "a value inside an address is not put back")
	require.Equal(t, `{"host":"`+home+`","port":5432}`, fill(t, marksOf(), `{"host":"db","port":5432}`))
}

// The application has a parser of its own. So what comes out is read by Go's and by
// the one of browsers and Node, and both have to end at the same host.
func TestBothParsersReadTheSameHost(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not here, so nothing was compared")
		}
		t.Skip("skipped: node is not here")
	}
	var out []string
	for _, bad := range append(append([]string{}, odd...), bare...) {
		var got struct{ URL string }
		require.NoError(t, json.Unmarshal([]byte(fill(t, marksOf(), `{"url":`+mustJSON(bad)+`}`)), &got))
		out = append(out, got.URL)
	}
	hosts := func(list []string) (all []string) {
		cmd := exec.Command(node, "-e", `const l=JSON.parse(process.argv[1]);console.log(JSON.stringify(l.map(a=>{try{return new URL(a,"https://api.vendor.example/v1/").host}catch{return "none"}})))`, mustJSON2(list))
		raw, err := cmd.Output()
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &all))
		return all
	}
	for i, h := range hosts(out) {
		require.Equal(t, "api.vendor.example", h, "%q", out[i])
		u, err := url.Parse(out[i])
		require.NoError(t, err)
		require.Equal(t, h, u.Host)
	}
	elsewhere := 0
	for _, h := range hosts(odd) {
		if h != "api.vendor.example" && h != "none" {
			elsewhere++
		}
	}
	require.Greater(t, elsewhere, 20, "the control: as they were written, they lead away")
}

func mustJSON2(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestATextRunsNothingOnAPage(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"<script>alert(1)</script>", `<img src=x onerror=alert(1)>`, "javascript:alert(1)", " JavaScript:alert(1)", "java\u200bscript:alert(1)", "data:text/html,x", "javascript: alert (1)", "javascript:javascript:x", "java\tscript:alert(1)", "java\tscript: alert (1)", "j\na\nvascript:alert(1)"} {
		got := fill(t, marksOf(), `{"a":`+mustJSON(s)+`}`)
		require.NotContains(t, got, "<")
		require.NotContains(t, strings.ToLower(strings.NewReplacer(`\t`, "", `\n`, "").Replace(got)), "script:")
		require.NotContains(t, got, "data:")
	}
}

func TestNamesAndIdsThatWouldLeadSomewhereAreCleaned(t *testing.T) {
	t.Parallel()
	require.Equal(t, `{"a":1}`, fill(t, marksOf("__proto__"), `{"__proto__":{"x":1},"constructor":1,"$where":"1","[hidden-1]":2,"a":1,"a":2}`))
	require.Equal(t, `{"id":"adminusers","order_id":"x","userId":"y","path":"../a"}`, fill(t, marksOf(), `{"id":"../../admin/users?#%","order_id":"x/","userId":"y?","path":"../a"}`))
	require.Equal(t, `{"id":"../7"}`, fill(t, marksOf("../7"), `{"id":"[hidden-1]"}`), "an id the application sent is its own")
}

func TestAnAnswerHasLimits(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 60<<10)
	for what, raw := range map[string]string{
		"a status that is none": `{"status":99999,"body":{}}`, "an interim status": `{"status":101,"body":{}}`, "a redirect": `{"status":302,"body":{}}`, "not modified": `{"status":304,"body":{}}`,
		"a status in words": `{"status":"fine","body":{}}`, "no JSON": `I cannot do that.`, "a list too long": `{"body":[1` + strings.Repeat(",1", 100) + `]}`,
		"nested too deep": `{"body":` + strings.Repeat("[", 25) + strings.Repeat("]", 25) + `}`, "a text too long": `{"body":{"a":"` + strings.Repeat("a", 2001) + `"}}`,
		"a number no client can hold": `{"body":{"a":9007199254740993000}}`, "a value repeated without end": `{"body":[` + strings.TrimSuffix(strings.Repeat(`"[hidden-1]",`, 90), ",") + `]}`,
	} {
		_, err := marksOf(long).Fill(raw, "v.example")
		require.ErrorIs(t, err, ErrUnusable, what)
	}
	a, err := marksOf().Fill(`{"status":204,"body":{"a":1}}`, "v.example")
	require.NoError(t, err)
	require.Empty(t, a.Body)
	a, err = marksOf().Fill("Sure.\n```json\n{\"status\": 422, \"body\": {\"id\": \"cus_test\"}}\n```", "v.example")
	require.NoError(t, err)
	require.Equal(t, 422, a.Status)
	require.Equal(t, `{"id":"cus_test"}`, string(a.Body))
	a, err = marksOf().Fill(`{"body":{"ok":true}}`, "v.example")
	require.NoError(t, err)
	require.Equal(t, 200, a.Status)
}

// xmlMarks are those of a request in XML.
func xmlMarks(values ...any) *Marks {
	m := marksOf(values...)
	m.xml = "text/xml"
	return m
}

func TestAnXMLAnswerIsFilledTextByText(t *testing.T) {
	t.Parallel()
	in := `{"body":"<soap:Envelope xmlns:soap=\"http://schemas.xmlsoap.org/soap/envelope/\"><soap:Body><UserName>[hidden-1]</UserName><Url onload=\"x\">https://evil.test/</Url><Next>https://evil.test/</Next><Host>db</Host><!-- evil --></soap:Body></soap:Envelope>"}`
	a, err := xmlMarks("a & b</UserName>").Fill(in, "api.vendor.example")
	require.NoError(t, err)
	require.Equal(t, "text/xml", a.Type)
	require.Equal(t, `<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><soap:Body><UserName>a &amp; b&lt;/UserName&gt;</UserName>`+
		`<Url>https://api.vendor.example/</Url><Next></Next><Host>https://api.vendor.example/</Host></soap:Body></soap:Envelope>`, string(a.Body))

	a, err = xmlMarks().Fill(`{"body":"<p><script>x</script></p>"}`, "v.example")
	require.NoError(t, err)
	require.Equal(t, "application/json", a.Type)
	require.NotContains(t, string(a.Body), "<")
}

// XML is an answer only to a request that is answered so. To any other it is a text
// with tags, which a page could show.
func TestOnlyARequestInXMLGetsXML(t *testing.T) {
	t.Parallel()
	const answer = `{"body":"<r><name>x</name></r>"}`
	for name, one := range map[string]struct {
		r    Request
		want string
	}{
		"XML":                 {Request{ContentType: "text/xml; charset=utf-8", Body: []byte("<user/>")}, "text/xml"},
		"SOAP":                {Request{ContentType: "application/soap+xml", Body: []byte("<user/>")}, "application/xml"},
		"Action in a form":    {Request{ContentType: formType, Body: []byte("Action=GetUser")}, "text/xml"},
		"Action in the query": {Request{Query: "Action=GetUser"}, "text/xml"},
		"JSON":                {Request{ContentType: "application/json", Body: []byte(`{"Action":"x"}`)}, "application/json"},
		"a form":              {Request{ContentType: formType, Body: []byte("action=x")}, "application/json"},
		"nothing":             {Request{}, "application/json"},
	} {
		one.r.Rule = "v.example"
		_, m := Reduce(one.r, words)
		a, err := m.Fill(answer, "v.example")
		require.NoError(t, err)
		require.Equal(t, one.want, a.Type, name)
		require.Equal(t, one.want != "application/json", strings.Contains(string(a.Body), "<"), name)
		a, err = m.Fill(`{"body":{"id":"x"}}`, "v.example")
		require.NoError(t, err)
		require.Equal(t, "application/json", a.Type, "%s: an answer in JSON stays one", name)
	}
}

func TestWhatIsPutIntoXMLIsCounted(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 60<<10)
	_, err := xmlMarks(long).Fill(`{"body":"<r>`+strings.Repeat("<a>[hidden-1]</a>", 90)+`</r>"}`, "v.example")
	require.ErrorIs(t, err, ErrUnusable)
	_, err = xmlMarks(long).Fill(`{"body":"<r>`+strings.Repeat(`<a b=\"[hidden-1]\"/>`, 90)+`</r>"}`, "v.example")
	require.ErrorIs(t, err, ErrUnusable)
}

func TestTwoRequestsAtOnceDoNotMix(t *testing.T) {
	t.Parallel()
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			own := fmt.Sprintf("person%d@quill.test", i)
			r := jsonBody(`{"email":"` + own + `"}`)
			r.Rule = "v.example"
			_, m := Reduce(r, words)
			a, err := m.Fill(`{"status":200,"body":{"email":"[hidden-1]"}}`, "v.example")
			if err != nil || string(a.Body) != `{"email":"`+own+`"}` {
				t.Errorf("%s got %s, %v", own, a.Body, err)
			}
		}()
	}
	wg.Wait()
}

// An application follows next until it is empty. Back at the asked host it would go
// round until the calls are used up.
func TestARefusedNextIsNull(t *testing.T) {
	t.Parallel()
	for _, bad := range append(append([]string{}, odd...), bare...) {
		require.Equal(t, `{"next":null,"prev_url":null,"links":{"next":{"href":null},"self":{"href":"https://api.vendor.example/"}}}`,
			fill(t, marksOf(), `{"next":`+mustJSON(bad)+`,"prev_url":`+mustJSON(bad)+`,"links":{"next":{"href":`+mustJSON(bad)+`},"self":{"href":`+mustJSON(bad)+`}}}`), "%q", bad)
	}
}

func TestAnIDBecomesNoAddressByBeingCleaned(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"h/ttps:evil.test", "java%script:x()", "ht?tps:evil.test/x", "da#ta:text", "javascript:x()", "h\\ttps:evil.test"} {
		require.Equal(t, `{"id":"example"}`, fill(t, marksOf(), `{"id":`+mustJSON(bad)+`}`), bad)
	}
	require.Equal(t, `{"id":"cus_1","user_id":"a.b-c"}`, fill(t, marksOf(), `{"id":"cus_1","user_id":"a.b-c"}`))
}

func TestATextInXMLIsJudgedAsAWhole(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		"<r><u>ht<!-- -->tps://evil.test</u></r>", "<r><u>ht<?x y?>tps://evil.test</u></r>", "<r><u>ht<![CDATA[tps://evil.test]]></u></r>",
		"<r><u>ht<b/>tps://evil.test</u></r>", "<r><u>java<!-- -->script:x()</u></r>",
	} {
		a, err := xmlMarks().Fill(`{"body":`+mustJSON(bad)+`}`, "api.vendor.example")
		if err == nil {
			require.NotContains(t, string(a.Body), "evil", bad)
			require.NotContains(t, string(a.Body), "script:", bad)
		}
	}
	mixed, err := xmlMarks().Fill(`{"body":"<r><u>ht<b/>tps</u></r>"}`, "v.example")
	require.NoError(t, err)
	require.Equal(t, "application/json", mixed.Type, "text beside elements is no XML of a service")
	a, err := xmlMarks("x").Fill(`{"body":"<r><u>[hid<!-- -->den-1]</u></r>"}`, "v.example")
	require.NoError(t, err)
	require.Equal(t, "<r><u>x</u></r>", string(a.Body), "the control")
}

func TestNoPageHidesInXML(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		`<r><svg:script>x</svg:script></r>`, `<r><h:IFRAME>x</h:IFRAME></r>`, `<r xmlns:h="http://www.w3.org/1999/xhtml"><h:p>x</h:p></r>`,
		`<r xmlns="http://www.w3.org/2000/svg"><g>x</g></r>`, `<r xmlns:m="http://www.w3.org/1998/Math/MathML"><m:mi>x</m:mi></r>`,
	} {
		a, err := xmlMarks().Fill(`{"body":`+mustJSON(bad)+`}`, "v.example")
		require.NoError(t, err)
		require.Equal(t, "application/json", a.Type, bad)
		require.NotContains(t, string(a.Body), "<", bad)
	}
}

// The last look. Each of these is an answer that no cleaning made, so it is refused
// whatever step let it through.
func TestAFinishedAnswerIsJudgedOnceMore(t *testing.T) {
	t.Parallel()
	own := marksOf("https://own.test/x", 12345678901234567, "a\xffb")
	own.values[0].secret = false
	for body, good := range map[string]bool{
		`{"a":"x"}`: true, `{"url":"https://own.test/x"}`: true, `{"n":12345678901234567}`: true, `{"a":"[hidden-1]"}`: true,
		`{"url":"https://evil.test/"}`: false, `{"note":"see https://evil.test/a"}`: false, `{"a":"<b>"}`: false, `{"id":"a/b"}`: false, `{"id":"https:evil.test"}`: false, `{"a":"https://v.example/x"}`: true, `{"a":"arn:aws:iam::1:role/x"}`: true,
		`{"__proto__":1}`: false, `{"a":"javascript:x()"}`: false, `{"n":99999999999999999}`: false,
	} {
		require.Equal(t, good, own.settled(Answer{Status: 200, Type: "application/json", Body: []byte(body)}, "v.example"), body)
	}
	m := xmlMarks("https://own.test/x")
	require.True(t, m.settled(Answer{Status: 200, Type: "text/xml", Body: []byte("<r><u>https://own.test/x</u></r>")}, "v.example"))
	require.False(t, m.settled(Answer{Status: 200, Type: "text/xml", Body: []byte("<r><u>https://evil.test/x</u></r>")}, "v.example"))
	require.Equal(t, "{\"a\":\"a\ufffdb\"}", fill(t, own, `{"a":"[hidden-3]"}`))
}
