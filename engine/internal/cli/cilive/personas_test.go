package cilive_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const personaManifest = `version: 1
name: persona-live-test
services:
  - name: web
    kind: web
    path: .
    port: 3000
    health_path: /login
    command: exec python3 /app/app.py
    build: {strategy: dockerfile, dockerfile: Dockerfile}
database:
  seed: 'docker run --rm -i --network host postgres:17-alpine psql -q -v ON_ERROR_STOP=1 "$DATABASE_URL" < shop.sql'
auth: {adapter: seed, seed: python3 af-persona.py}
personas:
  - {name: owner, email: owner@example.test, role: owner, login: password, sign_in_path: /login}
workflows:
  - name: sign-in
    description: Sign in and see the dashboard.
    persona: owner
    start_path: /dashboard
    expect: [The dashboard is shown]
`

// personaScript makes the account.
const personaScript = `import os, subprocess
team, wide = "blue", "no"
sql = "INSERT INTO users VALUES ('%s', '%s', NULLIF('%s', ''), '%s') ON CONFLICT (email) DO UPDATE SET password = excluded.password, team = excluded.team, wide = excluded.wide;" % (
    os.environ["AF_PERSONA_EMAIL"], os.environ["AF_PERSONA_PASSWORD"], team, wide)
subprocess.run(["docker", "run", "--rm", "-i", "--network", "host", "postgres:17-alpine", "psql", "-q", "-v", "ON_ERROR_STOP=1", os.environ["DATABASE_URL"]], input=sql.encode(), check=True)
`

// personaApp has a page with a line that nobody can read, for as long as it exists.
const personaApp = `import http.server, os, subprocess, urllib.parse

def ask(sql, **given):
    args = [x for k, v in given.items() for x in ("-v", k + "=" + v)]
    return subprocess.run(["psql", "-qAt", os.environ["DATABASE_URL"], *args], input=sql, capture_output=True, text=True).stdout.strip()

TOP = '<!doctype html><html lang="en"><head><title>Shop</title><meta name="viewport" content="width=device-width, initial-scale=1"><link rel="icon" href="data:,"></head><body style="font:18px sans-serif;margin:24px">'
FORM = TOP + '<h1>Sign in</h1><form method="post" action="/login"><p><label>Email <input name="email" type="email"></label></p><p><label>Password <input name="password" type="password"></label></p><button>Sign in</button></form></body></html>'

def page(wide):
    return TOP + '<h1>Dashboard</h1><p style="color:#dcdcdc">The invoices of this month are ready to read</p><p id="team">The team is loading</p>' + ('<div style="width:3000px;height:20px;background:#fde68a">All shops</div>' if wide else '') + '''<script>
fetch("/api/team").then(async (r) => { document.getElementById("team").textContent = r.ok ? "Your team is " + await r.text() : "Your team could not be loaded" })
</script></body></html>'''

class App(http.server.BaseHTTPRequestHandler):
    def who(self):
        return urllib.parse.unquote((self.headers.get("Cookie") or "").partition("who=")[2].partition(";")[0])
    def answer(self, code, body, **headers):
        body = body.encode()
        self.send_response(code)
        for k, v in {"Content-Type": "text/html; charset=utf-8", "Content-Length": str(len(body)), **headers}.items():
            self.send_header(k.replace("_", "-"), v)
        self.end_headers()
        self.wfile.write(body)
    def do_POST(self):
        form = dict(urllib.parse.parse_qsl(self.rfile.read(int(self.headers.get("Content-Length") or 0)).decode()))
        email = form.get("email", "")
        if ask("SELECT 1 FROM users WHERE email = :'e' AND password = :'p'", e=email, p=form.get("password", "")) == "1":
            return self.answer(303, "", Location="/dashboard", Set_Cookie="who=" + urllib.parse.quote(email) + "; Path=/")
        self.answer(401, FORM.replace("<form", "<p>Invalid password</p><form"))
    def do_GET(self):
        who, path = self.who(), self.path.partition("?")[0]
        if path == "/login":
            return self.answer(200, FORM)
        if not who:
            return self.answer(303, "", Location="/login")
        if path == "/dashboard":
            return self.answer(200, page(ask("SELECT wide FROM users WHERE email = :'e'", e=who) == "yes"))
        if path == "/api/team":
            team = ask("SELECT team FROM users WHERE email = :'e'", e=who)
            return self.answer(200, team) if team else self.answer(500, "no team")
        self.answer(303, "", Location="/dashboard")

http.server.ThreadingHTTPServer(("", 3000), App).serve_forever()
`

// A project that signs in through a script of its own, as the whole of af ci sees it. Old
// defects are let off only when the script makes the account that it made before.
func TestCI_ADefectIsOldOnlyForTheSameTestUser(t *testing.T) {
	const shop = "CREATE TABLE users (email text PRIMARY KEY, password text, team text, wide text);\nINSERT INTO users VALUES ('first@shop.example', 'x', 'red', 'no');\n"
	for name, c := range map[string]struct {
		edits files
		// levels is what has to be found, and says what one of them says.
		levels map[string]string
		says   string
		// answer is the first line, and open says that nobody knows whose they are.
		answer string
		open   bool
	}{
		"a new defect beside it": {files{"app.py": strings.Replace(personaApp, "if wide else", "if True else", 1)},
			map[string]string{"ui.page_overflow": "fail", "ui.low_contrast": "warn"}, "It is new", "not_ready", false},
		"a user who meets another defect": {files{"af-persona.py": strings.Replace(personaScript, `"no"`, `"yes"`, 1)},
			map[string]string{"ui.page_overflow": "fail", "ui.low_contrast": "fail"}, "the test users are not the same: the persona command as it is now fills public.users differently than before the change", "could_not_tell", true},
		"another seed": {files{"shop.sql": shop + "INSERT INTO users VALUES ('second@shop.example');\n"},
			map[string]string{"ui.low_contrast": "fail"}, "the test data is not the same: the seed as it is now fills public.users differently than before the change", "could_not_tell", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := files{"antifailure.yaml": personaManifest, "af-persona.py": personaScript, "app.py": personaApp,
				"shop.sql":   shop,
				"Dockerfile": "FROM postgres:17-alpine\nRUN apk add --no-cache python3\nCOPY app.py /app/app.py\nENTRYPOINT []\n"}
			got := onChange(t, f, c.edits)
			levels := map[string]string{}
			var all []string
			for _, f := range got.Findings {
				all = append(all, f.Level+" "+f.Rule+": "+f.Detail)
				if _, ok := c.levels[f.Rule]; ok {
					levels[f.Rule] = f.Level
					require.Equal(t, c.open, f.NotChecked, f.Rule)
				}
			}
			for _, u := range got.Unfinished {
				all = append(all, u.Check+": "+u.Reason)
			}
			found := strings.Join(all, "\n")
			require.Equal(t, c.levels, levels, "%s\n%s", found, got.out)
			require.Equal(t, 1, strings.Count(found, c.says), found)
			require.NotNil(t, got.Conclusion)
			require.Equal(t, c.answer, got.Conclusion.Answer)
		})
	}
}
