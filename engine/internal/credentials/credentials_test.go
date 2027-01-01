package credentials

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
)

// Every key here is put together while the test runs, out of a prefix and a
// tail, so that no file in this repository holds anything the scan would match.

const (
	letters = "abcdefghijklmnopqrstuvwxyz"
	mixed   = "ABCDEFGHIJKLMNOPQRSTUVWXYZ" + letters + "0123456789"
	upper   = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	hexes   = "0123456789abcdef"
)

// tail is n characters that look issued. It is the same for the same seed.
func tail(alphabet string, n, seed int) string {
	b := make([]byte, n)
	x := uint32(seed)*2654435761 + 12345
	for i := range b {
		x = x*1664525 + 1013904223
		b[i] = alphabet[int(x>>16)%len(alphabet)]
	}
	return string(b)
}

func pem(algorithm string, seed int) string {
	header := "-----BEGIN " + algorithm + "PRIVATE" + " KEY-----"
	return header + "\n" + tail(mixed, 64, seed) + "\n" + tail(mixed, 64, seed+1) + "\n-----END " + algorithm + "PRIVATE" + " KEY-----\n"
}

// fam is the family on a change that touches every file, with its notes dropped.
func fam(dir string) security.Family { return limited(dir, maxFile) }

func limited(dir string, limit int64) security.Family {
	f := New(dir, Options{
		Touched: func(context.Context) (Touched, error) { return func(string) bool { return true }, nil },
		Note:    func(string) {},
	}).(family)
	f.maxFile = limit
	return f
}

type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) repo {
	t.Helper()
	r := repo{t: t, dir: t.TempDir()}
	r.git("init", "-q")
	return r
}

func (r repo) git(args ...string) {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.dir, "-c", "protocol.file.allow=always",
		"-c", "user.name=test", "-c", "user.email=test@example.com"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(r.t, err, "git %v: %s", args, out)
}

// write puts a file in the tree without telling git.
func (r repo) write(path, body string) {
	r.t.Helper()
	full := filepath.Join(r.dir, path)
	require.NoError(r.t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(r.t, os.WriteFile(full, []byte(body), 0o600))
}

func (r repo) track(path, body string) {
	r.t.Helper()
	r.write(path, body)
	r.git("add", "-f", "--", path)
}

// probe runs the family the way the collector does, with its own defaults and
// whatever a manifest set over them.
func probe(t *testing.T, fam security.Family, set map[report.PolicyKey]report.Level) []report.Finding {
	t.Helper()
	levels := map[report.PolicyKey]report.Level{}
	for _, k := range fam.Keys() {
		levels[k.Key] = k.Default
	}
	for k, l := range set {
		levels[k] = l
	}
	got, err := fam.Probe(context.Background(), security.Input{Policy: report.Policy{Security: levels}})
	require.NoError(t, err)
	return got
}

var showAll = map[report.PolicyKey]report.Level{KeyPublic: report.LevelWarn}

func TestAKeyInATrackedFileFailsWithItsFileAndLine(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.track("src/pay.ts", "import x\n\nconst key = '"+"sk_"+"live_"+tail(mixed, 24, 1)+"'\n")

	got := probe(t, fam(r.dir), nil)
	require.Len(t, got, 1)
	require.Equal(t, string(KeyInRepository), got[0].Rule)
	require.Equal(t, report.LevelFail, got[0].Level)
	require.Equal(t, "src/pay.ts:3", got[0].Where)
	require.Contains(t, got[0].Detail, "Stripe secret key")
}

// One of every shape the detector knows. The value is looked for in every word
// of every finding, and only its length is printed when it is there.
func TestEveryKindOfKeyIsFoundAndNeverShown(t *testing.T) {
	t.Parallel()
	b64 := mixed + "+/"
	private := pem("RSA ", 40)
	for name, c := range map[string]struct {
		before, secret string
		want           report.PolicyKey
	}{
		"stripe secret":     {"sk_" + "live_", tail(mixed, 24, 2), KeyInRepository},
		"stripe restricted": {"rk_" + "live_", tail(mixed, 24, 3), KeyInRepository},
		"stripe public":     {"pk_" + "live_", tail(mixed, 24, 4), KeyPublic},
		"github personal":   {"gh" + "p_", tail(mixed, 36, 5), KeyInRepository},
		"github app":        {"gh" + "s_", tail(mixed, 36, 6), KeyInRepository},
		"github fine":       {"github" + "_pat_", tail(mixed, 22, 7) + "_" + tail(mixed, 59, 8), KeyInRepository},
		"aws":               {"AK" + "IA", tail(upper, 16, 9), KeyInRepository},
		"slack bot":         {"xo" + "xb-", "123456789012-1234567890123-" + tail(mixed, 24, 10), KeyInRepository},
		"slack user":        {"xo" + "xp-", "123456789012-1234567890123-" + tail(mixed, 24, 11), KeyInRepository},
		"anthropic":         {"sk-" + "ant-api", "03-" + tail(mixed+"_-", 93, 12), KeyInRepository},
		"openai":            {"sk-" + "proj-", tail(mixed+"_-", 100, 13), KeyInRepository},
		"supabase":          {"sb" + "p_", tail(hexes, 40, 14), KeyInRepository},
		"neon":              {"na" + "pi_", tail(letters+"0123456789", 64, 15), KeyInRepository},
		"npm":               {"np" + "m_", tail(mixed, 36, 16), KeyInRepository},
		"twilio":            {"A" + "C", tail(hexes, 32, 17), KeyPublic},
		"google":            {"AI" + "za", tail(mixed+"_-", 35, 18), KeyInRepository},
		"google oauth":      {"ya" + "29.", "a0" + tail(mixed+"_-", 100, 19), KeyInRepository},
		"azure storage":     {"AccountName=shop;Account" + "Key=", tail(b64, 86, 20) + "==", KeyInRepository},
		"azure shared":      {"SharedAccess" + "Key=", tail(b64, 43, 21) + "=", KeyInRepository},
		"entra app":         {"App" + "Secret=", tail(mixed, 3, 22) + "8Q~" + tail(mixed, 34, 23), KeyInRepository},
		"entra env":         {"AZURE_CLIENT_" + "SECRET=", tail(mixed, 3, 24) + "8Q~" + tail(mixed, 34, 25), KeyInRepository},
		"private key":       {"-----BEGIN RSA " + "PRIVATE KEY-----\n", tail(mixed, 64, 26), KeyInRepository},
		"encoded private":   {"key: ", base64.StdEncoding.EncodeToString([]byte(private)), KeyInRepository},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			r.track("app/settings.conf", "first line\n"+c.before+c.secret+"\n")
			got := probe(t, fam(r.dir), showAll)
			require.Len(t, got, 1, "exactly one finding")
			require.Equal(t, string(c.want), got[0].Rule)
			require.Equal(t, "app/settings.conf:2", got[0].Where)
			neverShown(t, got, c.secret)
		})
	}
}

// neverShown fails without printing what it found.
func neverShown(t *testing.T, got []report.Finding, secret string) {
	t.Helper()
	all := fmt.Sprintf("%#v", got)
	for i := 0; i+8 <= len(secret); i++ {
		if strings.Contains(all, secret[i:i+8]) {
			t.Fatalf("a finding holds 8 characters of the key, from position %d", i)
		}
	}
}

func TestAKeyInAFileNameIsNotShown(t *testing.T) {
	t.Parallel()
	secret := tail(mixed, 36, 60)
	key := "gh" + "p_" + secret
	r := newRepo(t)
	r.track("notes/"+key+".txt", key+"\n")
	r.track("gone/"+key+".txt", "x\n")
	require.NoError(t, os.Remove(filepath.Join(r.dir, "gone", key+".txt")))
	got := probe(t, fam(r.dir), nil)
	require.Len(t, got, 2)
	neverShown(t, got, secret)
}

// Text that is not a key. Each of these is found by the detector, or was close
// to it, and is something a project commits every day.
func TestTextThatIsNotAKeyIsQuiet(t *testing.T) {
	t.Parallel()
	checksum := strings.ToUpper(tail(hexes, 64, 30))
	for name, text := range map[string]string{
		"a node addon call":     "napi_" + "get_value_string_utf8(env, v);",
		"another one":           "napi_" + "create_external_arraybuffer(env);",
		"npm's own variables":   "npm_" + "package_devDependencies_typescript",
		"a constant after MSG.": "ERROR_MSG." + "THE_ACCOUNT_COULD_NOT_BE_FOUND_HERE",
		"the AWS manual's key":  "AK" + "IA" + "IOSFODNN7" + "EXAMPLE",
		"x typed for a key":     "sk_" + "live_" + strings.Repeat("x", 24),
		"zeros typed for a key": "AK" + "IA" + strings.Repeat("0", 16),
		"words typed for a key": "sk_" + "live_" + "your_secret_key_here",
		"a redacted key":        "gh" + "p_" + strings.Repeat("a", 12) + "_REDACTED_" + strings.Repeat("b", 12),
		"a variable's name":     "AZURE_CLIENT_" + "SECRET=" + "the-client-secret-from-the-portal",
		"an uppercase checksum": "A" + "C" + checksum[:62],
		"a checksum's middle":   checksum[:20] + "A" + "C" + checksum[:42],
		"a sandbox key":         "sk_" + "test_" + tail(mixed, 24, 35),
		"the emulator's key":    "Account" + "Key=" + emulatorKey + "==",
		"a word and x":          "sk_" + "live_" + strings.Repeat("x", 20) + "EXAMPLE",
		"a public key":          "-----BEGIN PUBLIC KEY-----\n" + tail(mixed, 64, 37),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			r.track("src/file.c", text+"\n")
			require.Empty(t, wheres(probe(t, fam(r.dir), showAll)))
		})
	}
}

// Every excuse there is, each one beside a real key that has the look of it. An
// excuse needs proof about the key itself, so each of these is reported.
func TestARealKeyThatLooksExcusedIsStillFound(t *testing.T) {
	t.Parallel()
	gh := func(seed int) string { return "gh" + "p_" + tail(mixed, 36, seed) }
	google := func(seed int) string { return "AI" + "za" + tail(mixed, 35, seed) }
	azure := func(seed int) string { return "Account" + "Key=" + tail(mixed, 86, seed) + "==" }
	twilio := "A" + "C" + tail(hexes, 32, 40)
	const config = `authDomain: "shop.firebaseapp.com", messagingSenderId: "1"`
	for name, text := range map[string]string{
		// Placeholders and names.
		"an AWS key with no digit":        "AK" + "IA" + "QWERTYUIOPASDFGH",
		"a placeholder's word after it":   gh(41) + "-example",
		"a placeholder's word on its end": gh(42) + "EXAMPLE",
		"on an example host":              "https://x:" + gh(43) + "@example.com",
		"below a placeholder":             "gh" + "p_" + strings.Repeat("x", 36) + "\n" + gh(44),
		"below a function name":           "napi_" + "get_value_string_utf8(\nna" + "pi_" + tail(letters+"0123456789", 64, 45),
		"after a thousand capitals":       strings.Repeat("ACCOUNT ", 1000) + gh(46),
		"with a dot near its start":       "ya" + "29." + tail(mixed, 6, 47) + "." + tail(mixed, 90, 48),
		// Checksums.
		"an id with letters before it": "sid" + twilio,
		"an id in a longer run":        tail(hexes, 20, 87) + twilio,
		"an id after a URL escape":     "%3D" + twilio,
		"an id with letters after it":  twilio + "XYZ",
		// Google keys, which used to be excused by the characters beside them.
		"after an escaped newline": `{"k":"\n` + google(49) + `"}`,
		"with letters around it":   "key" + google(50) + "end",
		"in a run of base64":       tail(mixed, 200, 51) + google(52) + tail(mixed, 200, 53),
		// The emulator.
		"named like the emulator":       "AccountName=devstoreaccount1;" + azure(54),
		"the emulator named after it":   azure(97) + ";UseDevelopmentStorage=true",
		"a comment about the emulator":  "# UseDevelopmentStorage=true\n" + azure(55),
		"beside the emulator, escaped":  `"AccountName=devstoreaccount1;` + "Account" + "Key=" + emulatorKey + `==\n` + azure(56) + `"`,
		"the emulator's key and more":   "Account" + "Key=" + emulatorKey + "AB==",
		"the emulator's key, one wrong": "Account" + "Key=" + emulatorKey[:85] + "x==",
		// Firebase, where the object does not close, does not parse or is not flat.
		"no closing brace":             `{ apiKey: "` + google(57) + `", ` + config,
		"no opening brace":             `apiKey: "` + google(58) + `", ` + config + ` }`,
		"no braces":                    `apiKey: "` + google(59) + `", ` + config,
		"a brace in a string":          `{ maps: { apiKey: "` + google(60) + `", note: "{" }, ` + config + ` }`,
		"the fields in a comment":      `{ apiKey: "` + google(61) + `", /* ` + config + ` */ }`,
		"the fields in a string":       `{ apiKey: "` + google(62) + `", note: 'messagingSenderId: "1"' }`,
		"the field given twice":        `{ apiKey: "x", apiKey: "` + google(63) + `", ` + config + ` }`,
		"the field in a string":        `{ apiKey: "x", note: 'apiKey: "` + google(98) + `"', ` + config + ` }`,
		"a call among the values":      `{ apiKey: "` + google(64) + `", x: f({}), ` + config + ` }`,
		"more than the key in it":      `{ apiKey: "` + google(65) + `z", ` + config + ` }`,
		"android, cut short":           `{"client":[{"client_info":{"mobilesdk_app_id":"1"},"api_key":[{"current_key":"` + google(66) + `"}]}]`,
		"android, not all of it reads": `{"client":[{"client_info":{"mobilesdk_app_id":"1"},"api_key":[{"current_key":"` + google(99) + `"}]},5]}`,
		"android, no application":      `{"client":[{"api_key":[{"current_key":"` + google(67) + `"}]}],"mobilesdk_app_id":"1"}`,
		"android, another field":       `{"client":[{"client_info":{"mobilesdk_app_id":"1"},"api_key":[{"current_key":"x"}]}],"current_key":"` + google(68) + `"}`,
		"apple, cut short":             "<plist><dict><key>API_KEY</key><string>" + google(69) + "</string><key>GOOGLE_APP_ID</key><string>1</string>",
		"apple, given twice":           "<plist><dict><key>API_KEY</key><string>x</string><key>API_KEY</key><string>" + google(70) + "</string><key>GOOGLE_APP_ID</key><string>1</string></dict></plist>",
		"apple, another field":         "<plist><dict><key>MAPS</key><string>" + google(71) + "</string><key>GOOGLE_APP_ID</key><string>1</string></dict></plist>",
		"apple, only a comment":        "<plist><dict><key>API_KEY</key><string>" + google(72) + "</string><!-- <key>GOOGLE_APP_ID</key><string>1</string> --></dict></plist>",
		"environment, not published":   "FIREBASE_API_KEY=" + google(73),
		"environment, longer":          "NEXT_PUBLIC_FIREBASE_API_KEY=" + google(74) + "z",
		"apiKey and no Firebase":       `{ apiKey: "` + google(75) + `" }`,
		// Files that claim to be something else.
		"a pointer and a key":          lfs + gh(76),
		"in the pointer itself":        strings.Replace(lfs, "oid", "ext-0-AK"+"IA"+tail(upper, 16, 85)+" sha256:"+tail(hexes, 64, 86)+"\noid", 1),
		"a pointer with one more line": strings.Replace(lfs, "size", "token "+gh(77)+"\nsize", 1),
		"plain text marked UTF-16":     "\xff\xfe" + gh(78),
		"the other mark, plain text":   "\xfe\xff\n" + gh(79),
		"UTF-16 without a mark":        string(utf16Bytes(binary.LittleEndian, gh(80))),
		"the other order, no mark":     string(utf16Bytes(binary.BigEndian, gh(81))),
		"UTF-16 marked the wrong way":  "\xff\xfe" + string(utf16Bytes(binary.BigEndian, gh(82))),
		"UTF-16 off by one":            "\xff\xfex" + string(utf16Bytes(binary.LittleEndian, gh(83))),
		"UTF-16 and then plain text":   "\xff\xfe" + string(utf16Bytes(binary.LittleEndian, "hello")) + gh(84),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			r.track("src/file.c", text)
			// A Twilio id is public wherever it stands. For every other row,
			// calling the key public would be the excuse this test is about.
			want := KeyInRepository
			if strings.Contains(text, twilio) {
				want = KeyPublic
			}
			leaks := 0
			for _, f := range probe(t, fam(r.dir), map[report.PolicyKey]report.Level{KeyPublic: report.LevelFail}) {
				if f.Rule == string(want) {
					leaks += f.Count
				}
			}
			require.Equal(t, 1, leaks)
		})
	}
}

func utf16Bytes(order binary.AppendByteOrder, text string) []byte {
	var out []byte
	for _, u := range utf16.Encode([]rune(text)) {
		out = order.AppendUint16(out, u)
	}
	return out
}

const lfs = "version https://git-lfs.github.com/spec/v1\n" +
	"oid sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\nsize 12345\n"

// The field of a Firebase configuration is public. Every row that is not public
// has a real key as close to one as a file can put it.
func TestOnlyTheFirebaseFieldItselfIsPublic(t *testing.T) {
	t.Parallel()
	key := func(seed int) string { return "AI" + "za" + tail(mixed, 35, seed) }
	web := func(k string) string {
		return `{ apiKey: "` + k + `", authDomain: "shop.firebaseapp.com", messagingSenderId: "1" }`
	}
	for name, c := range map[string]struct {
		text          string
		public, leaks int
	}{
		"web":                     {web(key(50)), 1, 0},
		"web in JSON":             {`{"apiKey":"` + key(51) + `","messagingSenderId":"1"}`, 1, 0},
		"android":                 {`{"client":[{"client_info":{"mobilesdk_app_id":"1"},"api_key":[{"current_key":"` + key(52) + `"}]}]}`, 1, 0},
		"with comments":           {"{\n  // {\n  apiKey: `" + key(68) + "`, /* } */\n  projectId: env.P,\n  messagingSenderId: '1', // last\n}", 1, 0},
		"apple":                   {"<?xml version=\"1.0\"?>\n<!DOCTYPE plist>\n<plist><dict>\n<key>API_KEY</key>\n\t<string>" + key(53) + "</string><key>ADS</key><false/><key>GOOGLE_APP_ID</key><string>1</string></dict></plist>", 1, 0},
		"environment":             {"NEXT_PUBLIC_FIREBASE_API_KEY=" + key(54), 1, 0},
		"beside it, next line":    {"const f = " + web(key(55)) + "\nconst maps = '" + key(56) + "'", 1, 1},
		"beside it, own object":   {"{ firebase: " + web(key(57)) + `, maps: { apiKey: "` + key(58) + `" } }`, 1, 1},
		"in the same object":      {`{ mapsKey: "` + key(59) + `", ` + web(key(60))[1:], 1, 1},
		"in the object around it": {`{ apiKey: "` + key(61) + `", firebase: ` + web(key(62)) + ` }`, 1, 1},
		"android, other field":    {`{"mobilesdk_app_id":"1","current_key":"` + key(63) + `"}`, 0, 1},
		"apple, other field":      {"<key>GOOGLE_APP_ID</key><key>MAPS</key><string>" + key(64) + "</string>", 0, 1},
		"environment, private":    {"FIREBASE_API_KEY=" + key(65), 0, 1},
		"apiKey and no Firebase":  {`{ apiKey: "` + key(66) + `" }`, 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			hits, _ := findKeys(context.Background(), c.text, "web/config")
			got := map[report.PolicyKey]int{}
			for _, h := range hits {
				got[h.key]++
			}
			require.Equal(t, c.public, got[KeyPublic], "public")
			require.Equal(t, c.leaks, got[KeyInRepository], "leaked")
		})
	}

	r := newRepo(t)
	r.track("web/firebase.ts", web(key(67)))
	require.Empty(t, probe(t, fam(r.dir), nil), "a public identifier is not reported unless the project asks")
}

func TestAPrivateKeyInATestFileWarns(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.track("server/testdata/tls.key", pem("", 51))
	r.track("server/tls.key", pem("", 51))
	// Whose it is can be read off this one, so it is not a made up key.
	r.track("server/testdata/account.json", `{"client_email":"a@b.iam.gserviceaccount.com","private_key":"`+
		strings.ReplaceAll(pem("", 53), "\n", `\n`)+`"}`)

	got := probe(t, fam(r.dir), nil)
	require.Equal(t, []string{"server/testdata/account.json:1", "server/testdata/tls.key:1", "server/tls.key:1"}, wheres(got))
	require.Equal(t, string(KeyInRepository), got[0].Rule)
	require.Equal(t, string(KeyTestPrivateKey), got[1].Rule)
	require.Equal(t, report.LevelWarn, got[1].Level)
	require.Equal(t, string(KeyInRepository), got[2].Rule)
	require.Equal(t, report.LevelFail, got[2].Level)
}

// A key that was in the code of a test before the pull request warns. The same key in
// a file the pull request touches, in source, in settings, or one that names its
// account, stops it as before.
func TestAKeyInATestTheChangeDoesNotTouchWarns(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	secret := tail(mixed, 36, 95)
	key := "x = 'gh" + "p_" + secret + "'\n"
	r.track("src/__tests__/old.spec.ts", key)
	r.track("src/__tests__/changed.spec.ts", key)
	r.track("src/old.ts", key)
	r.track("deploy/test/values.yaml", key)
	r.track("deploy/oidc/settings.yml", pem("", 61))
	r.track("deploy/changed.pem", pem("", 62))
	r.track("server/testdata/account.test.js", `x = {"client_email":"a@b.iam.gserviceaccount.com","private_key":"`+
		strings.ReplaceAll(pem("", 53), "\n", `\n`)+`"}`)
	require.Equal(t, change.SurfaceTest, change.SurfaceOf("deploy/test/values.yaml", nil), "otherwise it shows nothing")
	asked, broken := 0, error(nil)
	since := func(context.Context) (Touched, error) {
		asked++
		return func(path string) bool { return path == "src/__tests__/changed.spec.ts" || path == "deploy/changed.pem" }, broken
	}
	rules := func(since func(context.Context) (Touched, error), set map[report.PolicyKey]report.Level) map[string]string {
		got := probe(t, New(r.dir, Options{Note: func(string) {}, SinceTarget: since}), set)
		neverShown(t, got, secret)
		out := map[string]string{}
		for _, g := range got {
			out[g.Where] = strings.TrimPrefix(g.Rule, "security.secret_exposure.") + " " + string(g.Level)
		}
		return out
	}
	want := map[string]string{
		"src/__tests__/old.spec.ts:1":       "in_untouched_test warn",
		"src/__tests__/changed.spec.ts:1":   "in_repository fail",
		"src/old.ts:1":                      "in_repository fail",
		"deploy/test/values.yaml:1":         "in_repository fail",
		"server/testdata/account.test.js:1": "in_repository fail",
		// Nothing in a private key says whether it is used.
		"deploy/oidc/settings.yml:1": "private_key_untouched warn",
		"deploy/changed.pem:1":       "in_repository fail",
	}
	require.Equal(t, want, rules(since, nil))
	require.Equal(t, 1, asked, "the change is read once")
	require.Empty(t, rules(since, map[report.PolicyKey]report.Level{KeyInRepository: report.LevelIgnore}), "this project asked to hear nothing of keys")

	want["src/__tests__/old.spec.ts:1"] = "in_repository fail"
	want["deploy/oidc/settings.yml:1"] = "in_repository fail"
	require.Equal(t, want, rules(nil, nil))
	broken = errors.New("no pull request")
	require.Equal(t, want, rules(since, nil), "nobody can say that the change did not put it there")
}

func TestTheMarkerCoversOneKey(t *testing.T) {
	t.Parallel()
	key := func(seed int) string { return "'gh" + "p_" + tail(mixed, 36, seed) + "'" }
	encoded := func(seed int) string { return base64.StdEncoding.EncodeToString([]byte(pem("EC ", seed))) }
	other := "'sk_" + "live_" + tail(mixed, 24, 90) + "'"
	const m = " // " + marker + "\n"
	for name, c := range map[string]struct {
		text    string
		excused int
		left    []int
	}{
		"on its line":                     {"x = " + key(54) + m, 1, nil},
		"before it on its line":           {"/* " + marker + " */ x = " + key(54) + "\n", 1, nil},
		"on the line above":               {m + "x = " + key(55) + "\n", 1, nil},
		"above a PEM block":               {"# " + marker + "\n" + pem("EC ", 57), 1, nil},
		"above an encoded one":            {"# " + marker + "\nk: " + encoded(58) + "\n", 1, nil},
		"real key on the next line":       {"x = " + key(54) + m + "y = " + key(55) + "\n", 1, []int{2}},
		"another kind on the next line":   {"x = " + key(54) + m + "y = " + other + "\n", 1, []int{2}},
		"real key two lines down":         {m + "x = " + key(55) + "\ny = " + key(56) + "\n", 1, []int{3}},
		"real key first on the same line": {"x = [" + key(54) + ", " + other + "]" + m, 1, []int{1}},
		"two on the next line":            {m + "x = [" + key(54) + ", " + other + "]\n", 1, []int{2}},
		"two encoded on one line":         {"# " + marker + "\nk: [" + encoded(58) + ", " + encoded(60) + "]\n", 1, []int{2}},
		"a mark for each":                 {m + "x = " + key(54) + m + "y = " + other + "\n", 2, nil},
		"no key near it":                  {m + "\n\nx = " + key(54) + "\n", 0, []int{4}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			hits, _ := findKeys(context.Background(), c.text, "a.ts")
			var excused int
			var left []int
			for _, h := range hits {
				if h.excused {
					excused++
				} else {
					left = append(left, h.line)
				}
			}
			require.Equal(t, c.excused, excused, "excused")
			require.Equal(t, c.left, left, "lines still reported")
		})
	}
}

func TestAMarkAboveTwoKeysExcusesTheFirst(t *testing.T) {
	t.Parallel()
	hits, _ := findKeys(context.Background(), "// "+marker+"\n['sk_"+"live_"+tail(mixed, 24, 86)+"', 'gh"+"p_"+tail(mixed, 36, 87)+"']", "a.ts")
	require.Len(t, hits, 2)
	require.Equal(t, "Stripe secret key", hits[0].provider)
	require.True(t, hits[0].excused)
	require.False(t, hits[1].excused)
}

func TestAMarkedPublicIdentifierIsNotCounted(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.track("a.ts", "'pk_"+"live_"+tail(mixed, 24, 88)+"' // "+marker)
	require.Empty(t, probe(t, fam(r.dir), nil))
	require.Len(t, probe(t, fam(r.dir), showAll), 1)
}

// A marked key in a file the change touches is a warning, whatever line the
// change is on. In any other file it is a note.
func TestAMarkInATouchedFileIsAWarning(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	secret := tail(mixed, 36, 91)
	r.track("a.ts", "x = 'gh"+"p_"+secret+"' // "+marker+"\n")
	r.track("b.ts", "// "+marker+"\ny = 'gh"+"p_"+secret+"'\nz = 'gh"+"p_"+tail(mixed, 36, 92)+"'\n")
	for touched, want := range map[string][]string{
		"":     {"b.ts:3"},
		"b.ts": {"b.ts:3", "b.ts:2"},
		"c.ts": {"b.ts:3"},
	} {
		var notes []string
		got := probe(t, New(r.dir, Options{
			Note:    func(n string) { notes = append(notes, n) },
			Touched: func(context.Context) (Touched, error) { return func(path string) bool { return path == touched }, nil },
		}), nil)
		require.Equal(t, want, wheres(got), touched)
		if len(got) == 2 {
			require.Equal(t, string(KeyExcused), got[1].Rule)
			require.Equal(t, report.LevelWarn, got[1].Level)
			require.Equal(t, 1, got[1].Count)
		}
		require.Equal(t, []string{"Keys marked as made up for a test: 2, at a.ts:1, b.ts:2."}, notes)
		neverShown(t, got, secret)
	}
}

func TestEveryMarkIsAWarningWhenTheChangeCannotBeRead(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.track("a [x](y) @b.ts", "'gh"+"p_"+tail(mixed, 36, 89)+"' // "+marker)
	var notes []string
	got := probe(t, New(r.dir, Options{
		Note:    func(n string) { notes = append(notes, n) },
		Touched: func(context.Context) (Touched, error) { return nil, errors.New("no base") },
	}), nil)
	require.Len(t, got, 1)
	require.Equal(t, string(KeyExcused), got[0].Rule)
	require.Equal(t, []string{
		"Keys marked as made up for a test: 1, at a file with an unusual name:1.",
		"The change could not be read, so every key marked as made up for a test has to be looked at: no base",
	}, notes)
}

func TestAFileOfManyKeysNamesTheFirstLines(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.track("a.txt", strings.Repeat("gh"+"p_"+tail(mixed, 36, 90)+"\n", 500))
	got := probe(t, fam(r.dir), nil)
	require.Equal(t, 500, got[0].Count)
	require.Contains(t, got[0].Detail, "lines 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, and 490 more:")
}

func TestAFileIsReadAsAFirebaseConfigurationOnce(t *testing.T) {
	t.Parallel()
	key := "AI" + "za" + tail(mixed, 35, 80)
	text := `{ apiKey: "` + key + `", messagingSenderId: "1" }`
	at := strings.Index(text, key)
	require.True(t, (&firebaseFile{text: text}).isPublic(at, key))
	require.False(t, (&firebaseFile{text: text, keys: map[string]bool{}}).isPublic(at, key), "the first answer is kept")
}

// The same configuration just under the size a real one never reaches, and over.
func TestALargeFileIsNotAFirebaseConfiguration(t *testing.T) {
	t.Parallel()
	config := `{ apiKey: "AI` + "za" + tail(mixed, 35, 79) + `", messagingSenderId: "1" }`
	for size, want := range map[int]report.PolicyKey{maxConfig: KeyPublic, maxConfig + 1: KeyInRepository} {
		hits, _ := findKeys(context.Background(), config+strings.Repeat(" ", size-len(config)), "a.js")
		require.Len(t, hits, 1)
		require.Equal(t, want, hits[0].key)
	}
}

// A path is chosen by whoever opened the pull request, and the report is a
// comment posted under somebody else's name.
func TestAPathIsNotMarkupInTheReport(t *testing.T) {
	t.Parallel()
	evil := "a`**b** <img src=x> @octocat [c](https:x) ~d~\n# e"
	if runtime.GOOS == "windows" {
		// Windows has no file with the others in its name.
		evil = "a` @octocat [c](x) ~d~ # e"
	}
	key := "gh" + "p_" + tail(mixed, 36, 93)
	r := newRepo(t)
	r.track(evil+"1", key)
	r.track(evil+"2", key+" "+marker)
	r.track(evil+"3", "x")
	require.NoError(t, os.Remove(filepath.Join(r.dir, evil+"3")))
	got := probe(t, fam(r.dir), nil)
	require.Len(t, got, 3)
	for _, f := range got {
		md := report.Run{Findings: []report.Finding{f}}.Markdown()
		// Inside a code span the text is inert, and a path cannot end the span.
		outside := regexp.MustCompile("`[^`\n]*`").ReplaceAllString(md, "")
		for _, markup := range []string{"**b**", "<img", "@octocat", "[c](", "~d~", "\n# e"} {
			require.NotContains(t, outside, markup, f.Rule)
		}
	}
}

func TestAWindowsUnicodeFileIsRead(t *testing.T) {
	t.Parallel()
	text := "premi\u00e8re\nligne \U0001F511\nTOKEN=gh" + "p_" + tail(mixed, 36, 94) + "\n"
	r := newRepo(t)
	for name, order := range map[string]binary.AppendByteOrder{"little.ps1": binary.LittleEndian, "big.ps1": binary.BigEndian} {
		r.track(name, string(utf16Bytes(order, "\ufeff"+text)))
	}
	require.Equal(t, []string{"big.ps1:3", "little.ps1:3"}, wheres(probe(t, fam(r.dir), nil)))
}

func TestAKeyTwoReadingsFindIsOneKey(t *testing.T) {
	t.Parallel()
	hits, problem, _ := scanBody(context.Background(), []byte("\xff\xfe"+
		string(utf16Bytes(binary.LittleEndian, "a\u4e0a\ngh"+"p_"+tail(mixed, 36, 88)))), "a")
	require.Empty(t, problem)
	require.Len(t, hits, 1)
	require.Equal(t, 2, hits[0].line)
}

func TestAFileThatBreaksItsEncodingIsNotFullyChecked(t *testing.T) {
	t.Parallel()
	wide := func(text string) string { return "\xff\xfe" + string(utf16Bytes(binary.LittleEndian, text)) }
	chinese := strings.Repeat("\u6587\u4ef6\u4e0a\u4e00\u7e41\u6162\u5e74", 200)
	for name, c := range map[string]struct {
		body  string
		clean bool
	}{
		"clean":                    {wide("hello \U0001F511 \uFF5E\n"), true},
		"Chinese":                  {wide(chinese), true},
		"empty":                    {wide(""), true},
		"half a character":         {wide("hello") + "a", false},
		"half of a pair":           {wide("hello") + "\x00\xd8", false},
		"a zero character":         {wide("he\x00llo"), false},
		"plain text after it":      {wide("hello") + strings.Repeat("plain text ", 10), false},
		"plain text and a mark":    {"\xff\xfe" + strings.Repeat("plain text ", 10), false},
		"zeros and no mark at all": {"\x00\x01\x02\x00", true},
	} {
		_, problem, finished := scanBody(context.Background(), []byte(c.body), "a")
		require.True(t, finished, name)
		require.Equal(t, c.clean, problem == "", name)
	}
	r := newRepo(t)
	key := "gh" + "p_" + tail(mixed, 36, 99)
	r.track("a.txt", wide("hello")+strings.Repeat("plain text ", 10)+key)
	got := probe(t, fam(r.dir), nil)
	require.Equal(t, []string{"a.txt:1", "a.txt"}, wheres(got))
	require.Contains(t, got[1].Detail, "a.txt (its text encoding is mixed or damaged)")
}

func TestADirectoryWhereAFileShouldBeIsNotChecked(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.track("a", "x")
	require.NoError(t, os.Remove(filepath.Join(r.dir, "a")))
	r.write("a/b", "x")
	got := probe(t, fam(r.dir), nil)
	require.Equal(t, []string{"a"}, wheres(got))
	require.Contains(t, got[0].Detail, "it is a directory in this checkout")
}

func TestAGitLFSPointerIsReadAndDoesNotCountAsUnchecked(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.track("model.bin", lfs)
	r.track("data.bin", strings.Replace(lfs, "oid", "ext-0-foo sha256:"+tail(hexes, 64, 95)+"\noid", 1))
	r.track("notes.md", "The file starts with:\n\n"+lfs)
	r.track("almost.bin", lfs+"\n")
	var notes []string
	got := probe(t, New(r.dir, Options{Note: func(n string) { notes = append(notes, n) }}), nil)
	require.Empty(t, got)
	require.Equal(t, []string{"Git LFS pointers read: 2. The files they stand for are not in git, so this check does not apply to them."}, notes)
}

func TestEveryKeyInAFileIsCounted(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	key := func(seed int) string { return "gh" + "p_" + tail(mixed, 36, seed) }
	r.track("a.env", key(61)+"\n\n"+key(62)+" "+key(63)+"\n"+key(64))
	got := probe(t, fam(r.dir), nil)
	require.Len(t, got, 1)
	require.Equal(t, 3, got[0].Count)
	require.Contains(t, got[0].Detail, "lines 1, 3, 4:")
}

// The detector answers for a whole text, so a real key near a prefix that has
// too little after it must not be counted twice, whichever comes first.
func TestAPrefixNearARealKeyIsNotASecondKey(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	short := "gh" + "p_" + tail(mixed, 20, 70)
	r.track("a.txt", short+"\ngh"+"p_"+tail(mixed, 36, 71)+"\n"+short+"\n")
	got := probe(t, fam(r.dir), nil)
	require.Equal(t, []string{"a.txt:2"}, wheres(got))
	require.Equal(t, 1, got[0].Count)
}

// Each of these took minutes once: a prefix judged on all of the 20 MB that
// followed it, and the detector asked about every bare mention of a prefix.
// Each takes a fraction of a second now, so the limit is far from both.
func TestAFileFullOfPrefixesDoesNotStallTheRun(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"keys":      strings.Repeat(`{apiKey:"AI`+"za"+tail(mixed, 35, 77)+`",messagingSenderId:"1"} // `+marker+"\n", 200_000),
		"one line":  strings.Repeat(`{apiKey:"AI`+"za"+tail(mixed, 35, 78)+`"} `+marker+" ", 200_000),
		"checksums": strings.Repeat("A"+"C"+strings.ToUpper(tail(hexes, 254, 72)), 80_000),
		"mentions":  strings.Repeat("gh"+"p_abcde ", 2_000_000),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			text += "\ngh" + "p_" + tail(mixed, 36, 73) + "\nA" + "C" + tail(hexes, 32, 74)
			done := make(chan int, 1)
			go func() { done <- keysIn(text) }()
			select {
			case n := <-done:
				require.Equal(t, 2+strings.Count(text, "apiKey"), n)
			case <-time.After(scanSlowdown * 30 * time.Second):
				t.Fatal("still reading after its time limit")
			}
		})
	}
}

func TestOnlyWhatGitTracksIsRead(t *testing.T) {
	t.Parallel()
	key := "gh" + "p_" + tail(mixed, 36, 65)
	r := newRepo(t)
	r.track(".gitignore", ".env\nbuilt/\n")
	r.write(".env", key)
	r.write("cloud-credentials.json", key)
	r.track("built/kept.js", key) // ignored by name, and committed anyway
	r.track("app/main.go", "package main\n")

	// From a directory inside the repository, because a manifest can be in one.
	got := probe(t, fam(filepath.Join(r.dir, "app")), nil)
	require.Equal(t, []string{"built/kept.js:1"}, wheres(got))
}

func TestALinkIsReadAsItsTargetAndNotFollowed(t *testing.T) {
	t.Parallel()
	key := "gh" + "p_" + tail(mixed, 36, 66)
	outside := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.WriteFile(outside, []byte(key), 0o600))
	r := newRepo(t)
	require.NoError(t, os.Symlink(outside, filepath.Join(r.dir, "elsewhere")))
	require.NoError(t, os.Symlink("https://x:"+key+"@host", filepath.Join(r.dir, "link")))
	r.git("add", "-A")
	require.Equal(t, []string{"link:1"}, wheres(probe(t, fam(r.dir), nil)))
}

func TestAFolderThatLeavesTheRepositoryIsNotFollowed(t *testing.T) {
	t.Parallel()
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "k.txt"), []byte("gh"+"p_"+tail(mixed, 36, 59)), 0o600))
	r := newRepo(t)
	r.track("sub/k.txt", "x")
	require.NoError(t, os.RemoveAll(filepath.Join(r.dir, "sub")))
	require.NoError(t, os.Symlink(outside, filepath.Join(r.dir, "sub")))
	got := probe(t, fam(r.dir), nil)
	require.Equal(t, []string{"sub/k.txt"}, wheres(got))
	require.Contains(t, got[0].Detail, "sub/k.txt (path escapes from parent)")
}

func TestACheckedOutSubmoduleIsRead(t *testing.T) {
	t.Parallel()
	lib := newRepo(t)
	lib.track("k.txt", "gh"+"p_"+tail(mixed, 36, 67))
	lib.git("commit", "-qm", "one")
	r := newRepo(t)
	r.git("submodule", "--quiet", "add", lib.dir, "lib")
	require.Equal(t, []string{"lib/k.txt:1"}, wheres(probe(t, fam(r.dir), nil)))

	r.git("submodule", "--quiet", "deinit", "-f", "lib")
	require.Empty(t, probe(t, fam(r.dir), nil), "an empty submodule holds none of this repository's files")
}

func TestATreeGitCannotListIsNotAPass(t *testing.T) {
	t.Parallel()
	for name, dir := range map[string]string{
		"no repository": t.TempDir(),
		"no directory":  filepath.Join(t.TempDir(), "absent"),
		"nothing added": newRepo(t).dir,
	} {
		got := probe(t, fam(dir), map[report.PolicyKey]report.Level{KeyNotChecked: report.LevelFail})
		require.Len(t, got, 1, name)
		require.Equal(t, string(KeyNotChecked), got[0].Rule, name)
		require.Equal(t, report.LevelFail, got[0].Level, "a project can make it stop a merge")
	}
}

func TestACancelledRunIsAnErrorAndNotAPass(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.track("a", "x")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := fam(r.dir).Probe(ctx, security.Input{Policy: report.Policy{
		Security: map[report.PolicyKey]report.Level{KeyNotChecked: report.LevelWarn}}})
	require.ErrorIs(t, err, context.Canceled)
	require.Len(t, got, 1)
	require.Contains(t, got[0].Detail, stopped)
}

// after is a context that is cancelled once it has been asked n times, which
// stops a scan at an exact place in a file.
type after struct{ n int }

func (*after) Deadline() (time.Time, bool) { return time.Time{}, false }
func (*after) Done() <-chan struct{}       { return nil }
func (*after) Value(any) any               { return nil }

func (a *after) Err() error {
	if a.n--; a.n < 0 {
		return context.Canceled
	}
	return nil
}

func TestAFileInterruptedHalfwayIsNotCheckedAndKeepsWhatItFound(t *testing.T) {
	t.Parallel()
	key := func(seed int) string { return "gh" + "p_" + tail(mixed, 36, seed) + "\n" }
	r := newRepo(t)
	r.track("a.txt", key(96)+key(97)+key(98))
	root, err := os.OpenRoot(r.dir)
	require.NoError(t, err)
	defer func() { _ = root.Close() }()
	var large sync.Mutex
	for asked, found := range map[int]int{0: 0, 1: 0, 2: 1, 4: 3} {
		hits, _, read, reason := scanFile(&after{asked}, root, "a.txt", maxFile, &large)
		require.Len(t, hits, found, "asked %d times", asked)
		require.False(t, read)
		require.Equal(t, stopped, reason)
	}
}

func TestTheManifestDecidesTheLevel(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.track("a", "gh"+"p_"+tail(mixed, 36, 69))
	require.Empty(t, probe(t, fam(r.dir), map[report.PolicyKey]report.Level{KeyInRepository: report.LevelIgnore}))
	got := probe(t, fam(r.dir), map[report.PolicyKey]report.Level{KeyInRepository: report.LevelWarn})
	require.Equal(t, report.LevelWarn, got[0].Level)
}

func TestTheFamilyFitsTheSpine(t *testing.T) {
	t.Parallel()
	f := fam(".")
	reg := security.NewRegistry()
	require.NotPanics(t, func() { reg.Register(f) })
	require.Equal(t, []change.Check{change.CheckSecretExposure}, f.Checks())
	require.Empty(t, f.Licensed())
	for _, k := range f.Keys() {
		require.Equal(t, Name, security.FamilyOf(string(k.Key)))
		require.Equal(t, security.ExitFor(k.Key), k.Exit)
		require.NotEmpty(t, k.Title)
	}
}

// Every run means every kind of change, including one nobody has added yet. The
// list is read out of the change package's source, so a new surface that this
// family does not name fails here.
func TestEveryKindOfChangeSelectsTheFamily(t *testing.T) {
	t.Parallel()
	file, err := parser.ParseFile(token.NewFileSet(), "../change/change.go", nil, 0)
	require.NoError(t, err)
	var all []change.Surface
	ast.Inspect(file, func(n ast.Node) bool {
		if v, ok := n.(*ast.ValueSpec); ok {
			if id, ok := v.Type.(*ast.Ident); ok && id.Name == "Surface" {
				value, err := strconv.Unquote(v.Values[0].(*ast.BasicLit).Value)
				require.NoError(t, err)
				all = append(all, change.Surface(value))
			}
		}
		return true
	})
	require.Greater(t, len(all), 10, "the surfaces were not found in the source")
	require.ElementsMatch(t, all, fam(".").Surfaces())
}

func keysIn(text string) int {
	hits, _ := findKeys(context.Background(), text, "sums.txt")
	return len(hits)
}

func wheres(got []report.Finding) []string {
	var out []string
	for _, f := range got {
		out = append(out, f.Where)
	}
	return out
}
