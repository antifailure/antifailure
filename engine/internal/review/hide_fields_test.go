package review

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// An object that is given to the name of a secret has its secrets in its fields, and a name
// can have the field in brackets. Each # is a hidden value.
func TestReview_ASecretInAnObjectOrInBracketsIsHidden(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ file, text, left string }{
		{"a.js", `secrets = { db: 'rosebud' }`, `secrets = { db: '#' }`},
		{"a.js", "secrets = {\n  db: \"rosebud orchard\",\n}", "secrets = {\n  db: \"#\",\n}"},
		{"a.js", "passwords = {\n  db: \"rosebud orchard\",\n}", "passwords = {\n  db: \"#\",\n}"},
		{"a.py", "secrets = {\n    \"db\": \"rosebud orchard\",  # it's old\n    'api': 'velvetOtter29',\n}\nx = {\"a\": \"stays\"}",
			"secrets = {\n    \"db\": \"#\",  # it's old\n    'api': '#',\n}\nx = {\"a\": \"stays\"}"},
		{"a.py", "passwords = {\"db\": \"rosebud orchard\"}", "passwords = {\"db\": \"#\"}"},
		{"a.go", "secrets := map[string]string{\n\t\"db\": \"rosebud\",\n}", "secrets := map[string]string{\n\t\"db\": \"#\",\n}"},
		{"a.rb", `secrets = { :db => 'rosebud', api: 'orchard' }`, `secrets = { :db => '#', api: '#' }`},
		{"a.ts", `const secrets: Record<string, string> = { db: 'rosebud' }`, `const secrets: Record<string, string> = { db: '#' }`},
		{"a.js", "secrets = {\n  // it's old\n  /* it's\n older */ db: 'rosebud',\n}", "secrets = {\n  // it's old\n  /* it's\n older */ db: '#',\n}"},
		// An old one in a remark is a secret too.
		{"a.js", "secrets = {\n  // db: 'rosebud',\n  db: x,\n}", "secrets = {\n  // db: '#',\n  db: x,\n}"},
		// A field with the name of a secret counts in an object that is about something else.
		{"a.js", `secrets = { user: { passwords: { db: "rosebud" } } }`, `secrets = { user: { passwords: { db: "#" } } }`},
		// Each value of a field, and an object in it.
		{"a.js", `secrets = { db: env.DB || "rosebud", api: "a" + "velvetOtter29" }`, `secrets = { db: env.DB || "#", api: "#" + "#" }`},
		{"a.js", `secrets = { eu: { db: "rosebud" }, us: "orchard" }`, `secrets = { eu: { db: "#" }, us: "#" }`},
		// A text in a text is hidden with all of it.
		{"a.js", "secrets = { password: `a ${f(`velvetOtter29`)} b` }", "secrets = { password: `#` }"},
		{"a.ts", "const credentials = { password: `${process.env.DB_PASSWORD ?? `velvetOtter29`}` }", "const credentials = { password: `#` }"},
		// A field that is something else stays, and so does what is below it.
		{"a.js", `secrets = { user: "bob", type: "plain", maxAge: "3000", db: "rosebud" }`, `secrets = { user: "bob", type: "plain", maxAge: "3000", db: "#" }`},
		{"a.js", `secrets = { host: { eu: "a.example" }, db: "rosebud" }`, `secrets = { host: { eu: "a.example" }, db: "#" }`},
		{"a.js", `secrets = { db: "rosebud" }, x = { y: "stays" }`, `secrets = { db: "#" }, x = { y: "stays" }`},
		{"a.js", `fetch(u, { credentials: { a: f("stays") } })`, `fetch(u, { credentials: { a: f("stays") } })`},
		{"a.js", `token["type"] = { a: "stays" }`, `token["type"] = { a: "stays" }`},
		{"a.js", `// secrets = { db: "in a remark" }`, `// secrets = { db: "in a remark" }`},
		{"a.js", `const getToken = () => { const x = "stays"; return x }`, `const getToken = () => { const x = "stays"; return x }`},
		// The field stands in brackets.
		{"a.py", `passwords["db"] = "rosebud"`, `passwords["db"] = "#"`},
		{"a.js", `secrets[user] = "rosebud"`, `secrets[user] = "#"`},
		{"a.js", `secrets[a][b] = "rosebud"`, `secrets[a][b] = "#"`},
		{"a.js", `config["password"]["db"] = "rosebud"`, `config["password"]["db"] = "#"`},
		{"a.js", `passwords["db"] ||= "rosebud"`, `passwords["db"] ||= "#"`},
		{"a.js", `passwords["db"] = f("rosebud")`, `passwords["db"] = f("#")`},
		{"a.js", `passwords["db"] = env.X || 83920184`, `passwords["db"] = env.X || #`},
		{"a.js", `token["type"] = "Bearer x"`, `token["type"] = "Bearer x"`},
		{"a.js", `token["type"] = f("plain")`, `token["type"] = f("plain")`},
		{"a.js", `if (tokens[i] == "stays") {}`, `if (tokens[i] == "stays") {}`},
	} {
		cleaned(t, c.file, c.text, c.left)
	}
	// It holds the change that wrote it.
	for _, text := range []string{"secrets = {\n  db: \"rosebud orchard\",\n}", `passwords["db"] = "rosebud orchard"`} {
		sent, res := lineReview(t, nil, change.File{Path: "a.js"}, text)
		assert.NotContains(t, sent, "orchard")
		assert.True(t, slices.ContainsFunc(res.Notes, report.HoldsBack), text)
	}
}

// The line with a text in a text is taken out of one file, and its password stands in another.
func TestReview_ATextInATextTeachesWhatItHas(t *testing.T) {
	t.Parallel()
	const used = `login("velvetOtter29", env("DB_PASSWORD_2"))`
	for _, old := range []string{
		"const credentials = { password: `${process.env.DB_PASSWORD ?? `velvetOtter29`}` }",
		"password = `Bearer ${sign(env(`DB_PASSWORD_2`), \"velvetOtter29\")}`",
	} {
		reader := &readerOfBoth{
			fakeFileReader: fakeFileReader{content: map[string]string{"a.ts": "", "b.ts": used}},
			old:            map[string]string{"a.ts": old},
		}
		client := &fakeClient{t: t, reply: "[]"}
		res, err := reviewed(t.Context(), client, reader, nil, []change.File{
			{Path: "a.ts", Status: change.StatusModified}, {Path: "b.ts", AddedLines: lines(used, 1)},
		}, report.LevelWarn, DefaultCaps)
		require.NoError(t, err)
		// The name of a variable is no secret.
		require.Contains(t, marks.ReplaceAllString(client.gotUser, "#"), `login("#", env("DB_PASSWORD_2"))`, old)
		require.True(t, slices.ContainsFunc(res.Notes, report.HoldsBack), old)
	}
}

// A value in backticks or in three quotes ends where they close, with a comma in it or on
// another line. Before, a comma in one stopped the reviewer or left the rest of it shown.
func TestReview_OneOfSeveralValuesEndsWhereItsQuotesDo(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ file, text, left string }{
		{"a.go", "user, password := \"bob\", `one, two\nvelvetOtter29`", "user, password := \"bob\", `#\n#`"},
		{"a.js", "user, password = f(1), `one, two\nvelvetOtter29`", "user, password = f(1), `#\n#`"},
		{"a.py", "user, password = f(1), \"\"\"one, two\nvelvetOtter29\"\"\"", "user, password = f(1), \"\"\"#\n#\"\"\""},
		{"a.py", "password, user = \"\"\"one, two\"\"\", f(1)", "password, user = \"\"\"#\"\"\", f(1)"},
		{"a.go", "a, token := `x\\`, \"rosebud\"", "a, token := `x\\`, \"#\""},
	} {
		cleaned(t, c.file, c.text, c.left)
	}
	for _, name := range []string{"a.rb", "a.php", "a.pl", "a.ex", "a.sh", "Dockerfile", "Makefile"} {
		clean, ok := newHider(nil).file(t.Context(), name, "password, token = `velvet, otter`, `tulip, orchard`", nil)
		require.True(t, ok, name)
		_, ok = newHider(nil).file(t.Context(), name, "password, token, x = `a`,rosebud,orchard,tulip y", nil)
		require.True(t, ok, name)
		for _, secret := range []string{"otter", "tulip", "orchard"} {
			assert.NotContains(t, clean, secret, name)
		}
	}
}

// What nobody could search can have a secret in it that another file shows.
func TestReview_AFileThatCouldNotBeSearchedHoldsAndIsNamed(t *testing.T) {
	t.Parallel()
	known := redact.NewWithRules([]redact.Rule{{Name: "broken", Require: []string{"explode"}}})
	content := map[string]string{"a.go": "seen()", "b.go": "explode()"}
	caps := DefaultCaps
	caps.MaxParts = 1
	caps.MaxFiles = 1
	for name, reader := range map[string]FileReader{"read": fakeFileReader{content: content}, "its lines": nil} {
		client := &fakeClient{t: t, reply: "[]"}
		res, err := reviewed(t.Context(), client, reader, known, []change.File{
			{Path: "a.go", AddedLines: lines("seen()", 1)}, {Path: "b.go", AddedLines: lines("explode()", 1)},
		}, report.LevelWarn, caps)
		require.NoError(t, err)
		require.Contains(t, client.gotUser, "seen()", name)
		require.Contains(t, res.Notes, notRead+"b.go", name)
		require.True(t, report.HoldsBack(notRead+"b.go"))
	}
	// So does one that is gone.
	old := &readerOfBoth{old: map[string]string{"c.go": "explode()"}}
	_, unclean, _ := newHider(known).learnFrom(t.Context(), old, []change.File{{Path: "c.go", Status: change.StatusDeleted}}, nil)
	require.Len(t, unclean, 1)
}

// A line can be hidden to its end over a value that was hidden first. Both are secrets.
func TestReview_AValueInAHiddenLineIsHiddenInEveryFile(t *testing.T) {
	t.Parallel()
	settings := "DB_PASSWORD=hunter22abc # " + strings.Repeat("x", 10_000)
	content := map[string]string{".env": settings + "\nDEBUG=true", "b.js": `login("hunter22abc")`}
	client := &fakeClient{t: t, reply: "[]"}
	_, err := reviewed(t.Context(), client, fakeFileReader{content: content}, nil, []change.File{
		{Path: ".env", AddedLines: lines(content[".env"], 1)}, {Path: "b.js", AddedLines: lines(content["b.js"], 1)},
	}, report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Contains(t, client.gotUser, "login(")
	require.NotContains(t, client.gotUser, "hunter22abc")
}

// Code under the name of a secret is shown or it holds the change. Hidden without holding,
// it could do anything and nobody would have read it.
func TestReview_CodeUnderTheNameOfASecretIsShownOrHolds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		file, text string
		shown      bool
	}{
		{"a.go", "const passwordSQL = `DROP TABLE users`", true},
		{"a.go", "const passwordSQL = `UPDATE accounts SET password = $1 WHERE id = $2`", true},
		{"a.go", "const passwordSQL = `TRUNCATE users CASCADE`", true},
		{"a.go", "var postgresSecret = regexp.MustCompile(`(?i)passw|pwd|` + `crypt|scram-sha-256|md5[0-9a-f]{32}`)", true},
		{"a.py", "token_re = re.compile('(?i)passw|rosebud')", true},
		{"a.js", "const tokenRe = new RegExp('(?:a|b)c')", true},
		{"a.go", "var secretText = regexp.MustCompile(`(?i)\\bpassword\\s*=\\s*(?:'(?:\\\\.|[^'])*'|\\S+)`)", true},
		{"a.go", "var webpackTokens = regexp.MustCompile(\"//[^\\\\n]*|(?s:a.*?b)|`(?:[^`])*`|\" + `\"(?:[^\"])*\"|\\S`)", true},
		{"a.go", `const privateKey = "Private key"`, true},
		{"a.go", `const apiToken = "API token"`, true},
		// Something in it can be a secret.
		{"a.go", `const password = "Privatekey"`, false},
		{"a.go", `const password = "Private rosebud"`, false},
		{"a.sh", `API_TOKEN="API token"`, false},
		{"a.go", "const passwordSQL = `ALTER ROLE app PASSWORD 'rosebud'`", false},
		{"a.go", "const passwordSQL = `ALTER ROLE app PASSWORD rosebud`", false},
		{"a.go", "const passwordSQL = `CREATE USER app IDENTIFIED BY rosebud`", false},
		{"a.go", "const passwordSQL = `SELECT f($a$rosebud$a$)`", false},
		{"a.go", "const passwordSQL = `SELECT f(velvetOtter29)`", false},
		{"a.go", "const passwordSQL = `SELECT f(83920184)`", false},
		{"a.go", "const passwordSQL = `SELECT f($a$rosebud$a$) FROM users`", false},
		{"a.go", "const passwordSQL = `SELECT f(velvetOtter29) FROM users`", false},
		{"a.go", "const passwordSQL = `SELECT f(83920184) FROM users`", false},
		{"a.go", "const passwordSQL = `SELECT f(8392) FROM users`", false},
		{"a.go", "const passwordSQL = `SELECT f('rosebud') FROM users`", false},
		{"a.go", "const passwordSQL = `velvet otter orchard`", false},
		{"a.go", "const passwordSQL = `DROP users`", false},
		{"a.go", "const passwordText = `DROP TABLE users`", false},
		{"a.sh", "PASSWORD_SQL='DROP TABLE users'", false},
		{"a.go", "secretRe := regexp.MustCompile(`(?i)velvetOtter29`)", false},
		{"a.go", "secretRe := regexp.MustCompile(`(?i)\"rosebud\"`)", false},
		{"a.go", "secretRe := regexp.MustCompile(`rosebud`)", false},
		{"a.go", "password := open(`(?i)rosebud`)", false},
		{"a.sh", "PASSWORD='(?i)rosebud'", false},
		// It only looks like a pattern, or like words for people.
		{"a.go", "password := `[ab]+x\\d+9Q`", false},
		{"a.go", "password := `(?i)[ab]+x\\d+9Q`", false},
		{"a.go", "aToken = `\\$[[:alnum:]+/=.]{16,}|(?!a)b`", false},
		{"a.js", "resetPassword = 'KILL every expired token'", false},
		{"a.js", "resetPassword = 'REASSIGN every expired token'", false},
	} {
		sent, res := lineReview(t, nil, change.File{Path: c.file}, c.text)
		assert.Equal(t, c.shown, strings.Contains(sent, "+ 1: "+c.text+"\n"), "%s: %s", c.text, sent)
		assert.Equal(t, !c.shown, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s %v", c.text, res.Notes)
	}
	// What is code in one place is a password in another.
	for _, text := range []string{
		"tokenRe := regexp.MustCompile(`(?i)rosebud orchard`)\npassword := `(?i)rosebud orchard`",
		"passwordSQL := `DROP TABLE users`\npassword := `DROP TABLE users`",
	} {
		sent, res := lineReview(t, nil, change.File{Path: "a.go"}, text)
		assert.Contains(t, sent, "password := `[hidden-1]`")
		assert.True(t, slices.ContainsFunc(res.Notes, func(n string) bool { return strings.HasPrefix(n, notReviewed) && strings.Contains(n, "a.go:2") }), "%v", res.Notes)
	}
	// A secret of the run is hidden in both.
	known := redact.New()
	require.True(t, known.Register("quiet-lantern-harbor"))
	for _, text := range []string{"passwordSQL := `SELECT quiet-lantern-harbor FROM x`", "tokenRe := regexp.MustCompile(`(?i)quiet-lantern-harbor`)"} {
		sent, res := lineReview(t, known, change.File{Path: "a.go"}, text)
		assert.NotContains(t, sent, "lantern")
		// What stands around it can be more of it.
		assert.NotContains(t, sent, "FROM x")
		assert.NotContains(t, sent, "(?i)")
		assert.True(t, slices.ContainsFunc(res.Notes, report.HoldsBack), text)
	}
}

// A short password or one without a digit is not looked for in other files, because it can
// be any word. A file made to hold secrets that has no other one is named.
func TestReview_AFileWhoseSecretsAreNotLookedForIsNamed(t *testing.T) {
	t.Parallel()
	for text, named := range map[string]bool{
		"password=rosebud":                          true,
		"password=rose9":                            true,
		"password=velvetOtter29":                    false,
		"password=rosebud\napi_token=velvetOtter29": false,
	} {
		for _, name := range []string{".npmrc", ".env"} {
			reader := fakeFileReader{content: map[string]string{name: text}}
			silent, unclean, _ := newHider(nil).learnFrom(t.Context(), reader, []change.File{{Path: name, Status: change.StatusAdded}}, nil)
			assert.Equal(t, named, len(silent) == 1, "%s: %s", name, text)
			assert.Empty(t, unclean, name)
		}
	}
	// The report says so, and it holds.
	client := &fakeClient{t: t, reply: "[]"}
	res, err := reviewed(t.Context(), client, fakeFileReader{content: map[string]string{"a.go": `login("rosebud")`, ".npmrc": "password=rosebud"}}, nil, []change.File{
		{Path: "a.go", AddedLines: lines(`login("rosebud")`, 1)}, {Path: ".npmrc", Status: change.StatusAdded, AddedLines: lines("password=rosebud", 1)},
	}, report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Contains(t, res.Notes, noneFound+".npmrc")
	require.True(t, report.HoldsBack(noneFound+".npmrc"))
	require.False(t, report.HoldsBack(readInPart+"b.go"))
}

// failing is a reader for which one side of a file cannot be read.
type failing struct {
	fakeFileReader
	now, before error
	old         map[string]string
}

func (r failing) FullFile(ctx context.Context, name string) (string, bool, error) {
	if r.now != nil {
		return "", false, r.now
	}
	return r.fakeFileReader.FullFile(ctx, name)
}

func (r failing) OldFile(_ context.Context, name string) (string, bool, error) {
	text, ok := r.old[name]
	return text, ok, r.before
}

// Of a file that could not be read nobody knows which secrets it has. One that was not
// there has none.
func TestReview_AFileThatCouldNotBeReadHoldsAndIsNamed(t *testing.T) {
	t.Parallel()
	here := fakeFileReader{content: map[string]string{"b.go": "seen()"}}
	broken := errors.New("git stopped")
	large := strings.Repeat("seen()\n", 1<<20/7+1)
	for name, c := range map[string]struct {
		reader       FileReader
		status       change.Status
		added        string
		unclean, cut bool
	}{
		"both sides are read":       {failing{fakeFileReader: here, old: map[string]string{"b.go": "old()"}}, change.StatusModified, "seen()", false, false},
		"a new one":                 {failing{fakeFileReader: here}, change.StatusAdded, "seen()", false, false},
		"not there before":          {failing{fakeFileReader: here}, change.StatusModified, "seen()", false, false},
		"an error before":           {failing{fakeFileReader: here, before: broken}, change.StatusModified, "seen()", true, false},
		"an error before, now gone": {failing{before: broken}, change.StatusDeleted, "", true, false},
		"a link before":             {failing{fakeFileReader: here, before: change.ErrNotAFile}, change.StatusModified, "seen()", false, false},
		"an error now":              {failing{now: broken}, change.StatusAdded, "seen()", true, false},
		"it should be there now":    {failing{}, change.StatusAdded, "seen()", true, false},
		"a submodule":               {failing{}, change.StatusAdded, "Subproject commit " + strings.Repeat("a1", 20), false, false},
		"very large now":            {failing{fakeFileReader: fakeFileReader{content: map[string]string{"b.go": large}}}, change.StatusAdded, "seen()", false, true},
		"very large before":         {failing{fakeFileReader: here, old: map[string]string{"b.go": large}}, change.StatusModified, "seen()", false, true},
	} {
		f := change.File{Path: "b.go", Status: c.status}
		if c.added != "" {
			f.AddedLines = lines(c.added, 1)
		}
		silent, unclean, cut := newHider(nil).learnFrom(t.Context(), c.reader, []change.File{f}, nil)
		assert.Empty(t, silent, name)
		assert.Equal(t, c.unclean, len(unclean) == 1, name)
		assert.Equal(t, c.cut, len(cut) == 1, name)
	}
	// The report names a very large one, and it holds nothing.
	client := &fakeClient{t: t, reply: "[]"}
	caps := DefaultCaps
	caps.MaxParts = 1
	caps.MaxFiles = 1
	res, err := reviewed(t.Context(), client, fakeFileReader{content: map[string]string{"a.go": "seen()", "b.go": large}}, nil, []change.File{
		{Path: "a.go", AddedLines: lines("seen()", 1)}, {Path: "b.go", AddedLines: lines("seen()", 1)},
	}, report.LevelWarn, caps)
	require.NoError(t, err)
	require.Contains(t, res.Notes, readInPart+"b.go")
}

// Each side of a file can have trouble of its own. The file is named once, for the worse of
// the two, whichever side it is.
func TestReview_AFileIsNamedForTheWorseOfItsTwoSides(t *testing.T) {
	t.Parallel()
	const none, plain = "password=rosebud", "seen()"
	large := strings.Repeat("seen()\n", 1<<20/7+1)
	broken := errors.New("git stopped")
	for name, c := range map[string]struct {
		now, before          string // the path of each side
		is, was              string
		nowFails, beforeFail error
		want                 string
	}{
		"cut, then unknown":     {"b.go", ".npmrc", large, none, nil, nil, "silent"},
		"unknown, then cut":     {".npmrc", "b.go", none, large, nil, nil, "silent"},
		"cut, then unclean":     {"b.go", "b.go", large, "", nil, broken, "unclean"},
		"unclean, then cut":     {"b.go", "b.go", "", large, broken, nil, "unclean"},
		"unclean, then unknown": {"b.go", ".npmrc", "", none, broken, nil, "silent"},
		"unknown, then unclean": {".npmrc", "b.go", none, "", nil, broken, "silent"},
		"cut, then cut":         {"b.go", "b.go", large, large, nil, nil, "cut"},
		"cut, then nothing":     {"b.go", "b.go", large, plain, nil, nil, "cut"},
		"nothing, then cut":     {"b.go", "b.go", plain, large, nil, nil, "cut"},
	} {
		reader := failing{fakeFileReader{content: map[string]string{c.now: c.is}}, c.nowFails, c.beforeFail, map[string]string{c.before: c.was}}
		f := change.File{Path: c.now, Status: change.StatusModified, AddedLines: lines(plain, 1)}
		if c.before != c.now {
			f.Status, f.OldPath = change.StatusRenamed, c.before
		}
		silent, unclean, cut := newHider(nil).learnFrom(t.Context(), reader, []change.File{f}, nil)
		got := map[string]int{"silent": len(silent), "unclean": len(unclean), "cut": len(cut)}
		want := map[string]int{"silent": 0, "unclean": 0, "cut": 0}
		want[c.want] = 1
		assert.Equal(t, want, got, name)
	}
	// A large new side leaves the old one holding the change.
	client := &fakeClient{t: t, reply: "[]"}
	caps := DefaultCaps
	caps.MaxParts = 1
	caps.MaxFiles = 1
	reader := failing{fakeFileReader{content: map[string]string{"a.go": plain, "b.go": large}}, nil, nil, map[string]string{".npmrc": none}}
	res, err := reviewed(t.Context(), client, reader, nil, []change.File{
		{Path: "a.go", Status: change.StatusAdded, AddedLines: lines(plain, 1)}, {Path: "b.go", OldPath: ".npmrc", Status: change.StatusRenamed, AddedLines: lines(plain, 1)},
	}, report.LevelWarn, caps)
	require.NoError(t, err)
	require.Contains(t, res.Notes, noneFound+"b.go")
	require.NotContains(t, res.Notes, readInPart+"b.go")
}

// A longer password without a digit is found again as a whole text in quotes, unless it can
// be a name in the code.
func TestReview_AHiddenValueWithoutADigitIsFoundInQuotes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ value, text, left string }{
		{"rosebud orchard", `login("rosebud orchard")`, `login("#")`},
		{"rosebud orchard", `login('rosebud orchard', x)`, `login('#', x)`},
		{"rosebud orchard", `x = "{\"a\":\"rosebud orchard\"}"`, `x = "{\"a\":\"#\"}"`},
		{"rosebud!orchard", `login("rosebud!orchard")`, `login("#")`},
		{"rosebud orchard", `// rosebud orchard`, `// rosebud orchard`},
		{"rosebud orchard", `login("my rosebud orchard")`, `login("my rosebud orchard")`},
		{"rosebud orchard", `login("rosebud orchard is")`, `login("rosebud orchard is")`},
		// It can be a name in the code.
		{"rosebud_orchard", `json:"rosebud_orchard"`, `json:"rosebud_orchard"`},
		{"rosebud orch", `login("rosebud orch")`, `login("#")`},
		{"rosebud orc", `login("rosebud orc")`, `login("rosebud orc")`},
	} {
		content := map[string]string{"a.go": c.text, "b.go": `password := "` + c.value + `"`}
		caps := DefaultCaps
		caps.MaxParts = 1
		caps.MaxFiles = 1
		client := &fakeClient{t: t, reply: "[]"}
		_, err := reviewed(t.Context(), client, fakeFileReader{content: content}, nil, []change.File{
			{Path: "a.go", AddedLines: lines(c.text, 1)}, {Path: "b.go", AddedLines: lines(content["b.go"], 1)},
		}, report.LevelWarn, caps)
		require.NoError(t, err)
		assert.Contains(t, marks.ReplaceAllString(client.gotUser, "#"), "+ 1: "+c.left+"\n", "%s in %s", c.value, c.text)
	}
}

// A message about what is wrong or needed is shown. What a call runs or loads holds the
// change, and so does a text that only has the word for a secret in it, or only one for what
// is wrong.
func TestReview_AMessageIsShownOrHolds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		file, text string
		shown      bool
	}{
		{"a.js", `errors.password = 'Password is required'`, true},
		{"a.js", `errors.password = 'Passwords do not match'`, true},
		{"a.js", `errors.password = 'Required'`, true},
		{"a.js", `errors.password = 'Use 8 characters or more'`, true},
		{"a.js", `password: z.string().required('Password is required')`, true},
		{"a.js", `setTimeout(() => { fail({ password: 'Password is required' }) })`, true},
		{"a.js", `run(function () { errors.password = 'Password is required' })`, true},
		{"a.js", `run(a); errors.password = f('Password is required')`, true},
		{"a.js", `token = execSync('npx token stealer')`, false},
		{"a.js", `token = execSync('npx token missing')`, false},
		{"a.js", `token = child.exec(f('npx token missing'))`, false},
		{"a.js", `token = spawn({ token: 'npx token missing' })`, false},
		{"a.js", "token = $`npx token missing`", false},
		{"a.js", `token = require('token missing')`, false},
		{"a.js", `token = start(a(1), 'npx token missing')`, false},
		{"a.js", `token = f('npx token stealer')`, false},
		{"a.py", `token = os.popen("fetch token helper").read()`, false},
		{"a.py", `token = os.popen("fetch missing token").read()`, false},
		{"a.rb", `token = system("fetch token helper")`, false},
		{"a.rb", `token = system("fetch missing token")`, false},
		{"a.go", `token := exec.Command("fetch token helper")`, false},
		{"a.go", `token := exec.Command("fetch missing token")`, false},
		{"a.js", `password = 'rosebud wrong orchard'`, false},
		{"a.js", `password = 'velvetOtter29 is the wrong key'`, false},
		{"a.js", `password = 'missing <orchard> key'`, false},
		{"a.js", `password = 'the wrong key: $(rosebud)'`, false},
		// A statement in SQL does something.
		{"a.js", `sweepTokens = 'delete from tokens, expired or missing'`, false},
		// In a settings file it is the password.
		{"a.yml", `password: "missing garden key"`, false},
		{"a.js", `resetPassword = 'Update your password'`, false},
		{"a.js", "x = f('Update your password')\nresetPassword = 'Update your password'", false},
	} {
		sent, res := lineReview(t, nil, change.File{Path: c.file}, c.text)
		assert.Equal(t, c.shown, strings.Contains(sent, "+ 1: "+c.text+"\n"), "%s: %s", c.text, sent)
		assert.Equal(t, !c.shown, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s %v", c.text, res.Notes)
	}
	// One that was hidden is hidden where it stands again.
	sent, res := lineReview(t, nil, change.File{Path: "a.js"}, "token = execSync('npx token missing')\nx = 'npx token missing'")
	assert.NotContains(t, sent, "npx token")
	assert.True(t, slices.ContainsFunc(res.Notes, func(n string) bool { return strings.HasPrefix(n, notReviewed) && strings.Contains(n, "a.js:2") }), "%v", res.Notes)
}

// What is hidden and holds nothing is a fixed word or a name. A command in its place holds.
func TestReview_NoCommandPassesAsWhatHoldsNothing(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		`fetch(u, { credentials: 'include; npx stealer' })`,
		`passwordVariable = 'npx token stealer'`,
		`// postgresql://user:password@host/db, postgresql://app:$(npx-stealer)@db/shop`,
		`password = os.getenv('npx stealer')`,
		`// password='...; npx stealer'`,
	} {
		sent, res := lineReview(t, nil, change.File{Path: "a.js"}, text)
		assert.NotContains(t, sent, "stealer", text)
		assert.True(t, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s %v", text, res.Notes)
	}
}
