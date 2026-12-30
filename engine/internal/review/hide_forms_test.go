package review

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// S stands for a secret, and it is a short one, a long one and one of small letters and
// digits only. Every form has to hide it and to hold the change.
var formsOfSecrets = []struct{ file, text string }{
	// A type without a colon.
	{"a.go", `const dbPassword string = "S"`},
	{"a.go", `var apiToken, x string = "S", ""`},
	{"a.go", `var dbPassword *string = f("S")`},
	{"a.cpp", `const char password[] = "S";`},
	{"A.java", `private String apiKey = "S";`},
	// A conversion.
	{"a.go", `secret := []byte("S")`},
	{"a.go", "var jwtSecret = []byte(`S`)"},
	{"a.go", `token = &Token("S")`},
	{"a.js", `password = !f("S")`},
	// The signs of make, and values without quotes.
	{"Makefile", `DB_PASSWORD ?= S`},
	{"Makefile", `API_TOKEN := S`},
	{"rules.mk", `export API_KEY ::= S`},
	{"Makefile", `DB_PASSWORD ?= $(shell decrypt S)`},
	{"Makefile", `API_TOKEN ?= "S"`},
	// A name for the compiler.
	{"a.h", `#define DB_PASSWORD "S"`},
	{"a.h", `# define API_TOKEN ("S")`},
	// What counts when the rest is missing.
	{"a.rb", `password ||= "S"`},
	{"a.js", `token ??= 'S'`},
	{"a.js", `const password = process.env.DB_PASSWORD || "S"`},
	{"a.ts", `const password: string = process.env.DB_PASSWORD ?? 'S'`},
	{"a.ts", "const password =\n  process.env.DB_PASSWORD ??\n  'S'"},
	{"a.ts", "const token = {\n  secret: a.b || c.d || `S`,\n}"},
	{"a.ts", `const secret = process.env['JWT_SECRET'] || 'S'`},
	{"a.py", `password = os.environ.get("DB_PASSWORD") or "S"`},
	{"a.py", `password = os.environ["DB_PASSWORD"] or "S"`},
	{"a.py", `password = os.environ.get("DB_PASSWORD", "S")`},
	{"a.js", `password = os.Getenv("DB_PASSWORD") || "S"`},
	{"a.rb", `password = ENV.fetch("DB_PASSWORD", "S")`},
	// A function that has the name, or is given it.
	{"A.java", `c.setToken("S");`},
	{"A.java", `c.setApiKey("S");`},
	{"a.py", `c.set_access_key("S")`},
	{"a.go", `os.Setenv("API_TOKEN", "S")`},
	{"a.go", `t.Setenv("API_KEY", "S")`},
	{"a.php", `define('API_TOKEN', 'S');`},
	{"a.js", `localStorage.setItem("token", "S")`},
	{"a.go", `r.Header.Add("X-Api-Key", "S")`},
	{"A.java", `r.addHeader("X-Api-Key", "S");`},
	{"a.cs", `Environment.SetEnvironmentVariable("API_TOKEN", "S");`},
	{"a.ts", `const f = { name: 'password', value: 'S' }`},
	{"a.go", `x := V{Name: "API_TOKEN", Value: "S"}`},
	{"a.json", "{\n  \"name\": \"API_TOKEN\",\n  \"value\": \"S\"\n}"},
	{"a.js", `r.setHeader("X-Api-Key", "S")`},
	{"a.go", `put(ctx, "DB_PASSWORD_2", "S")`},
	// A number that counts when the lookup finds nothing.
	{"a.py", `pin_password = os.getenv("DB_PASSWORD") or NUMBER`},
	{"a.js", `const password = process.env["DB_PASSWORD"] || NUMBER`},
	{"a.js", `const password = process.env.DB_PASSWORD ?? NUMBER`},
	{"a.js", `connect({ port: env.PORT || 5432, password: env.PASSWORD || NUMBER })`},
	{"a.js", `const password = get("a", { default: process.env.A || NUMBER })`},
	{"a.ts", `const password: number | string = process.env.A || NUMBER`},
	{"a.go", `var password int = config.A || NUMBER`},
	{"a.js", `c["password"] = process.env.A || NUMBER`},
	{"a.js", `const storagePassword = process.env.A || NUMBER`},
	// A header, and an address without a user or in the words of MySQL in Go.
	{"a.ts", "headers: { Authorization: `Bearer S` }"},
	{"a.ts", "h['Authorization'] = `token S`"},
	{"a.ts", `if (req.headers.authorization !== 'Bearer S') return`},
	{"a.ts", "if (req.headers.get('authorization') === `Bearer S`) return"},
	{"a.go", `if "Bearer S" != h {`},
	{"a.go", `r.Header.Set("Authorization", "Bearer S")`},
	{"a.py", `u = "redis://:S@h:6379"`},
	{"a.go", `dsn := "app:S@tcp(db:3306)/x"`},
	{"a.go", `dsn := "app:S@unix(/run/db.sock)/x"`},
	// A text in a text.
	{"a.json", `{"c": "{\"password\": \"S\"}"}`},
	{"a.go", `b := "{\"token\":\"S\"}"`},
	{"a.js", `b = "{\\\"api_key\\\":\\\"S\\\"}"`},
	// YAML, on the lines below.
	{"a.yml", "password: >-\n  S\nx: 1"},
	{"a.yml", "password: >\n  S\nx: 1"},
	{"a.yml", "- token: |-\n    a\n    S\n  x: 1"},
	{"a.yaml", "x:\n  \"api_key\": !!str |2+ # a\n    S\n  y: 1"},
	{"a.yml", "- name: DB_PASSWORD\n  value: S"},
	{"a.yml", "- name: \"API_TOKEN\" # a\n  value: \"S\" # b"},
	{"a.yml", "- name: API_TOKEN\n  value: >-\n    S"},
	// More than one name on a line.
	{"a.go", `user, password := "bob", "S"`},
	{"a.go", `user, password := "a, b", "S"`},
	{"a.go", `user, password := "S"`},
	{"a.go", `name, cfg := "bob", Config{Password: "S"}`},
	{"a.go", `a, b := f(), map[string]string{"token": "S"}`},
	{"a.go", `a, b := f(map[string]string{"token": "S"}), "bob"`},
	{"a.py", `host, token, x = f("a, b"), "S", 1`},
	{"a.js", `let user, password = 'bob', g('S')`},
	// The last text on the line goes on below.
	{"a.go", "user, password := \"bob\", `a\nS`\nrun()"},
	{"a.py", "user, password = 'bob', \"\"\"a\nS\"\"\"\nrun()"},
	{"a.php", "$a,password=`decrypt\nS"},
	// Again, on another line, without its name.
	{"a.go", "password := \"S\"\nlogin(\"admin\", \"S\")"},
	{"a.go", "x := \"S\"\npassword := \"S\""},
	{"a.py", "password = \"S\"\n# use S to log in\nu = \"https://x.test/?k=S&a\""},
	{"a.yml", "password: S\nrun: login S-S"},
	{"a.yml", "password: |\n  S\nrun: login S"},
	// Commands that are given more than a place.
	{"a.sh", `TOKEN=$(gh auth login --with-token S)`},
	{"a.sh", `TOKEN=$(curl x.test/S)`},
	{"a.sh", `TOKEN=$(cat a | decrypt S)`},
	{"a.tf", `password = "S"`},
	{"a.tf", `password = S`},
}

var placeOf = regexp.MustCompile(`\bS\b`)

func TestReview_EachFormOfASecretIsHiddenAndHolds(t *testing.T) {
	t.Parallel()
	for _, secret := range []string{"velvetOtter29", "tulip29x", "q8Zr2LmXw9Tn4Vb7Kc1Hs6YdPf3Gj5Ea", "3f9a1c7be24d8065a1f7c39e5b20d84673ce19af"} {
		for _, c := range formsOfSecrets {
			text, secret := placeOf.ReplaceAllLiteralString(c.text, secret), secret
			if strings.Contains(text, "NUMBER") {
				secret = "8392"
				text = strings.ReplaceAll(text, "NUMBER", secret)
			}
			sent, res := lineReview(t, nil, change.File{Path: c.file}, text)
			assert.NotContains(t, sent, secret, "%s: %s", c.file, text)
			assert.True(t, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s: %s: %v", c.file, text, res.Notes)
		}
	}
}

// Ordinary code about secrets holds nothing back. left is what the model is shown, and
// without it that is the line as it stands.
func TestReview_OrdinaryCodeAboutSecretsHoldsNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ file, text, left string }{
		// The name under which a secret is looked up.
		{"a.go", `password := os.Getenv("DB_PASSWORD")`, `password := os.Getenv("#")`},
		{"a.go", `if secret := os.Getenv("ACME_SECRET"); secret == "" {`, `if secret := os.Getenv("#"); secret == "" {`},
		{"a.go", `password, ok := os.LookupEnv("DB_PASSWORD_2")`, `password, ok := os.LookupEnv("#")`},
		{"a.py", `password = os.environ["DB_PASSWORD"]`, ""},
		{"a.js", `const password = process.env['DB_PASSWORD']`, ""},
		{"a.js", `const token = f(process.env["ACME_PROD"])`, `const token = f(process.env["#"])`},
		{"a.js", `const password = Deno.env.get("DB_PASSWORD")`, `const password = Deno.env.get("#")`},
		{"A.java", `String password = System.getenv("DB_PASSWORD");`, `String password = System.getenv("#");`},
		{"a.py", `password = env("DB_PASSWORD", None)`, `password = env("#", None)`},
		{"a.js", `const token = req.get('X-CSRF-Token')`, `const token = req.get('#')`},
		{"a.js", `const token = req.header("Cookie")`, `const token = req.header("#")`},
		{"a.ts", `const token = readCookie(c.req.header('cookie'), SESSION)`, `const token = readCookie(c.req.header('#'), SESSION)`},
		{"a.ts", `const token = ctx.header("X-Auth-Token")`, `const token = ctx.header("#")`},
		{"a.go", `token := r.Header.Get("X-Auth-Token")`, `token := r.Header.Get("#")`},
		{"a.go", `token := strings.TrimPrefix(h, "Bearer ")`, ""},
		{"a.py", `password = os.environ.get("DB_PASSWORD")`, `password = os.environ.get("#")`},
		{"a.py", `token = request.headers.get("Authorization")`, `token = request.headers.get("#")`},
		{"a.py", `    "password": os.getenv("EMAIL_HOST_PASSWORD", ""),`, `    "password": os.getenv("#", ""),`},
		{"a.js", `const token = req.headers['x-auth-token'];`, ""},
		{"a.py", `api_key = config("OPENAI_API_KEY")`, `api_key = config("#")`},
		{"a.py", `password = getpass.getpass("Password: ")`, ""},
		{"a.ts", `const apiKey = process.env.API_KEY`, ""},
		{"A.java", `String token = request.getHeader("X-Token");`, `String token = request.getHeader("#");`},
		{"a.rb", `password = ENV.fetch("DB_PASSWORD")`, `password = ENV.fetch("#")`},
		// A place that the program fills.
		{"a.ts", "headers: { Authorization: `Bearer ${token}` }", ""},
		{"a.ts", "headers: { Authorization: `Bearer ${a ? b : c}` }", ""},
		{"a.go", `r.Header.Set("Authorization", "Bearer "+t)`, ""},
		{"a.py", `h = {"Authorization": f"Bearer {t}"}`, ""},
		{"a.go", `dsn := fmt.Sprintf("%s:%s@tcp(%s)/x", a, b, c)`, ""},
		{"a.ts", "u = `redis://:${p}@h:6379`", ""},
		{"a.go", "password := os.Getenv(\"DB_PASSWORD_2\")\nx := f(DB_PASSWORD_2)", "password := os.Getenv(\"#\")\nx := f(DB_PASSWORD_2)"},
		{"a.go", `x := tokens["abc1"]`, ""},
		// A message for people.
		{"a.ts", `errors.password = 'Password is required'`, ""},
		{"a.ts", `password: z.string().min(8, 'Use 8 characters or more')`, ""},
		{"a.ts", `password: "Your password doesn't match, try again."`, ""},
		{"a.js", `errors.password = 'Required';`, ""},
		{"a.js", `fetch(u, { credentials: 'include' })`, `fetch(u, { credentials: '#' })`},
		{"a.js", `x.withCredentials = 'include' == t.credentials`, `x.withCredentials = '#' == t.credentials`},
		{"a.go", `v.Set("token", "xxxxx")`, `v.Set("token", "#")`},
		{"a.ts", `password: "password is required"`, ""},
		{"a.tsx", `<Input label="Password" type="password" id="login" />`, ""},
		{"a.js", "errors.password = 'Password must have 8 characters'\nx = 'Password must have 8 characters'", ""},
		{"a.js", `if (h === 'Bearer') {`, ""},
		{"a.js", `const tokenTtl = Number(process.env.TOKEN_TTL) || 3600`, ""},
		{"a.js", `const token = f(process.env.PORT || 300)`, ""},
		{"a.js", `f({ password: p, timeout: process.env.T || 30000 })`, ""},
		{"a.js", `f({ password: p, "timeout": process.env.T || 30000 })`, ""},
		{"a.ts", `const tokenTtl: number = f(process.env.T) || 3600`, ""},
		{"a.js", `const tokenTtl = f(a, process.env.T || 3600)`, ""},
		{"a.js", `const tokenTtl = a ? b : process.env.T || 3600`, ""},
		{"a.js", `const tokenTtl = a != b && process.env.T || 3600`, ""},
		// The number belongs to another name.
		{"a.js", `connect({ password: env.PASSWORD, port: env.PORT || 5432 })`, ""},
		{"a.js", `create({ apiKey: process.env.API_KEY, port: process.env.PORT || 3000 })`, ""},
		{"a.js", `const maxTokens = Number(process.env.MAX_TOKENS) || 4096`, ""},
		{"a.js", `const tokenLimit = Number(process.env.TOKEN_LIMIT) || 4096`, ""},
		{"a.js", `const tokenBucketSize = Number(process.env.BUCKET) || 1000`, ""},
		{"a.js", `const passwordHashRounds = Number(process.env.ROUNDS) || 1000`, ""},
		{"a.js", `const tokenInterval = Number(process.env.EVERY) || 1000`, ""},
		{"a.js", `const tokenAge = Number(process.env.AGE) || 1000`, ""},
		{"a.js", `f("token", t)`, ""},
		// What stands somewhere else in Terraform.
		{"a.tf", `  password = var.db_password`, ""},
		{"a.tf", `  secret_id = azurerm_key_vault_secret.x.id`, ""},
		{"a.tf", `  password = random_password.db[0].result`, ""},
		{"a.tf", `  password = module.db["a"].password`, ""},
		// A command that is given nothing but the place.
		{"a.sh", `TOKEN=$(gh auth token)`, ""},
		{"a.sh", `TOKEN="$(cat /run/secrets/db)"`, ""},
		{"a.sh", `PASSWORD=$(vault kv get -field=password secret/db)`, ""},
		{"a.sh", `SECRET=$(openssl rand -hex 32)`, ""},
		{"a.sh", `PASSWORD=$(aws secretsmanager get-secret-value --secret-id prod/db --query SecretString --output text)`, ""},
		{"a.sh", `PASSWORD="$(op read "op://prod/db/password")"`, ""},
		{"a.sh", `TOKEN=$(new_token)`, ""},
		{"a.yml", "- name: DB_PASSWORD\n  valueFrom: x", ""},
		{"a.yml", "- name: DB_PASSWORD\n  value: $(X)", ""},
		{"a.yml", "- name: DB_PASSWORD\n  value: \"{{ x }}\"", ""},
		{"a.go", `user, token := "bob", f(x)`, `user, token := "bob", f(x)`},
		{"a.go", `token, err := f(x)`, ""},
		{"a.js", `const x = { "token": a || "" }`, ""},
		{"Makefile", "DB_PASSWORD ?= $(X)\nAPI_TOKEN := ${Y}", ""},
	} {
		if c.left == "" {
			c.left = c.text
		}
		sent, res := lineReview(t, nil, change.File{Path: c.file}, c.text)
		assert.False(t, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s: %s: %v", c.file, c.text, res.Notes)
		_, shown, _ := strings.Cut(sent, "FILE: "+c.file)
		for i, line := range strings.Split(c.left, "\n") {
			assert.Contains(t, marks.ReplaceAllString(shown, "#"), ": "+line+"\n", "%s, line %d", c.text, i+1)
		}
	}
}

// What nearly is such code holds: the text can be the secret.
// shapedKey has the shape of a key and is none.
const shapedKey = "ghp_" + "velvetOtterRosebudOrchardPlumTulip"

func TestReview_WhatOnlyLooksLikeOrdinaryCodeHolds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ file, text, hidden string }{
		{"a.rb", `password = ENV.fetch("DB_PASSWORD") { x }`, "DB_PASSWORD"},
		{"a.rb", `password = ENV.fetch("DB_PASSWORD") do`, "DB_PASSWORD"},
		{"a.py", `password = os.getenv("DB_PASSWORD") or \`, "DB_PASSWORD"},
		{"a.js", `password = os.getenv("DB_PASSWORD") + "rosebud"`, "DB_PASSWORD"},
		{"a.go", `password := decrypt("DB_PASSWORD")`, "DB_PASSWORD"},
		{"a.go", `password := os.Getenv("velvetOtter29")`, "velvetOtter29"},
		// A key in the place of a name.
		{"a.go", `validTokens["` + shapedKey + `"] = true`, shapedKey},
		{"a.go", `check(tokens["acme-velvet29"])`, "velvet29"},
		{"a.js", `const token = headers["` + shapedKey + `"]`, shapedKey},
		{"a.js", `token = f(tokens['rosebudOrchard'])`, "rosebudOrchard"},
		{"a.go", `password := os.Getenv("VELVET29")`, "VELVET29"},
		{"a.py", `password = env("ACMEPRODKEY")`, "ACMEPRODKEY"},
		{"a.js", `token = f(process.env["ACME_PROD"] = 1)`, "ACME_PROD"},
		{"a.py", `password = env("ACME_ROSEBUDORCHARDPLUMTULIP")`, "ROSEBUDORCHARD"},
		{"a.py", `password = env("ACME_ROSE7BUD")`, "ACME_ROSE7BUD"},
		{"a.py", `password = env("ACME_29873465")`, "ACME_29873465"},
		{"a.py", `password = config("rosebud")`, "rosebud"},
		{"a.go", `password := os.Getenv("` + "AKIA" + `VELVETOTTERROSEB")`, "VELVETOTTER"},
		{"a.js", `const token = req.get("rosebud")`, "rosebud"},
		{"a.js", `const token = req.get("ACME_PROD_KEY")`, "ACME_PROD_KEY"},
		// A function that is given the secret itself, or can be.
		{"a.js", `const JWT_SECRET = sha256("JWT_SECRET")`, `"JWT_SECRET"`},
		{"a.py", `password = vault.config("ACME_PROD_KEY")`, "ACME_PROD_KEY"},
		{"a.py", `DB_PASSWORD = envsecret("DB_PASSWORD")`, `"DB_PASSWORD"`},
		{"a.go", `secret := viper.GetString("app.secret")`, "app.secret"},
		{"a.go", `token := r.FormValue("gotify_token")`, "gotify_token"},
		{"a.js", `const token = cookies(context)['umami.auth'];`, "umami.auth"},
		{"a.go", `c.setClientSecret("ACME_PROD_KEY")`, "ACME_PROD_KEY"},
		{"a.go", `verifySecret("ROOT_ADMIN_KEY")`, "ROOT_ADMIN_KEY"},
		{"a.py", `"password": envsecret("EMAIL_HOST_PASSWORD"),`, "EMAIL_HOST_PASSWORD"},
		{"a.js", `const token = a['rosebud'] || 'orchard'`, "orchard"},
		{"a.js", `const token = pick(['rosebud'])`, "rosebud"},
		{"a.js", `const credentials = 'rosebud'`, "rosebud"},
		{"a.js", `const password = 'include'`, "include"},
		{"a.py", `password = envsecret("ROSEBUD9")`, "ROSEBUD9"},
		{"a.py", `DB_PASSWORD = f("DB_PASSWORD", "rosebud")`, "rosebud"},
		{"a.sh", `echo; password = os.Getenv("DB_PASSWORD")`, ""},
		{"a.ts", `password = 'rosebud'`, "rosebud"},
		{"a.ts", `password = 'rosebud orchard 7tulip'`, "rosebud"},
		{"a.ts", `password = 'rosebud orchard plum tulip'`, "rosebud"},
		{"a.ts", `password = 'Rosebud'`, "Rosebud"},
		// Words that say nothing about what is wrong or what to do.
		{"a.ts", `password = 'Rosebud Orchard 42'`, "Rosebud"},
		{"a.ts", `password = 'my secret orchard 77'`, "orchard"},
		{"a.ts", "password = 'Rosebud Orchard 42'\nlogin('bob', 'Rosebud Orchard 42')", "Rosebud"},
		{"a.ts", `password = 'Rosebud island orchard'`, "Rosebud"},
		{"a.ts", `password = 'the orchard is 77'`, "orchard"},
		{"a.ts", `password = 'Rosebud orchard.'`, "Rosebud"},
		{"a.ts", `password = 'Use the orchard'`, "orchard"},
		{"a.ts", `password = 'you should see the orchard'`, "orchard"},
		{"a.ts", `password = "bees don't like the orchard"`, "orchard"},
		// Words that only name the secret.
		{"a.js", `resetPassword = 'Update your password'`, "Update"},
		{"a.js", `revokeToken = 'delete this token?'`, "delete"},
		// A statement in SQL.
		{"a.go", `deleteTokens := "DELETE FROM tokens"`, "DELETE"},
		{"a.go", `passwordQuery := "Drop Table password"`, "Drop"},
		{"a.go", `tokenGrant := "GRANT token TO bob"`, "GRANT"},
		{"a.go", `resetPasswords := "UPDATE password SET token"`, "UPDATE"},
		{"a.go", `deleteTokens := "DELETE  FROM tokens"`, "DELETE"},
		{"a.go", `addTokens := "INSERT  INTO tokens"`, "INSERT"},
		{"a.go", `passwordQuery := "Drop   Table password"`, "Drop"},
		{"a.go", `passwordQuery := "Alter  Role password"`, "Alter"},
		{"a.go", `resetPasswords := "UPDATE  password SET token"`, "UPDATE"},
		{"a.go", `resetPasswords := "UPDATE password  SET token"`, "UPDATE"},
		{"a.go", `tokenGrant := "GRANT  token TO bob"`, "GRANT"},
		{"a.go", `tokenGrant := "GRANT read,  token TO bob"`, "GRANT"},
		{"a.go", `tokenGrant := "GRANT token  TO bob"`, "GRANT"},
		{"a.go", `tokenGrant := "GRANT token TO  bob"`, "GRANT"},
		// The number belongs to the password, and the time stands beside it.
		{"a.js", `f({ timeout: 30, password: env.X || 83920184 })`, "83920184"},
		{"a.js", `password = f({ timeout: 30 }) || env.X || 83920184`, "83920184"},
		{"a.py", `password = f(timeout=30, env.X or 83920184)`, "83920184"},
		{"a.js", `tokenStorage = env.X || 83920184`, "83920184"},
		{"a.js", `password = ok ? timeout : env.X || 83920184`, "83920184"},
		{"a.js", `password = timeout == env.X || 83920184`, "83920184"},
		{"a.js", `password = timeout => env.X || 83920184`, "83920184"},
		{"a.js", `password = timeout != env.X || 83920184`, "83920184"},
		{"a.ts", `password = 'Rosebud 82736'`, "82736"},
		{"a.ts", `password = 'Rosebud token 82736'`, "82736"},
		{"a.go", `a, token := "rosebud", "S"`, `"S"`},
		{"a.ts", `password = 'rosebud orchard 1234'`, "rosebud"},
		{"a.yml", `password: rosebud orchard plum`, "rosebud"},
		{"a.tf", `password = velvet.otter`, "velvet"},
		{"a.txt", `password = var.db_password`, "db_password"},
		{"a.sh", `TOKEN=$(gh auth token; rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(az x --password rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(az x --value rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(vault unwrap rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(vault operator unseal rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(vault token renew rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(vault read -field=token a/b name=rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(gh api x -f rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(gh auth token rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(cat rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(cat a/b; rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(aws secretsmanager get-secret-value --secret-id a/b --token rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(gcloud secrets add rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(vault login rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(curl rosebud)`, "rosebud"},
		{"a.sh", `TOKEN=$(cat 'rosebud')`, "rosebud"},
	} {
		sent, res := lineReview(t, nil, change.File{Path: c.file}, c.text)
		if c.hidden != "" {
			assert.NotContains(t, strings.TrimPrefix(sent, contextLegend), c.hidden, "%s: %s", c.file, c.text)
		}
		assert.True(t, slices.ContainsFunc(res.Notes, report.HoldsBack), "%s: %s: %v", c.file, c.text, res.Notes)
	}
}

// A number that counts when a lookup finds nothing belongs to the name it is given to. When
// that name says nothing, the name around it says whose it is.
func TestReview_ANumberBelongsToTheNameAroundIt(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		file, text string
		hidden     []string
	}{
		// Directly on the name, with every sign that gives something.
		{"a.js", `password ||= env.X || 83920184`, []string{"83920184"}},
		{"a.js", `password ??= env.X || 83920184`, []string{"83920184"}},
		{"a.js", `password &&= env.X || 83920184`, []string{"83920184"}},
		{"a.js", `password += env.X || 83920184`, []string{"83920184"}},
		{"Makefile", `password ?= env.X || 83920184`, []string{"83920184"}},
		{"Makefile", `password ::= env.X || 83920184`, []string{"83920184"}},
		{"a.js", `passwords[0] = env.X || 83920184`, []string{"83920184"}},
		// On a name such as value, which says that it is meant for what stands around it.
		{"a.js", `password = a, value += env.X || 83920184`, []string{"83920184"}},
		{"a.js", `password = a, value ||= env.X || 83920184`, []string{"83920184"}},
		{"a.js", `password = a, value ??= env.X || 83920184`, []string{"83920184"}},
		{"a.js", `password = a, value &&= env.X || 83920184`, []string{"83920184"}},
		{"a.go", `password = a, value := env.X || 83920184`, []string{"83920184"}},
		{"a.js", `password = a, value[0] = env.X || 83920184`, []string{"83920184"}},
		// Under another name in an object, a call or a chain.
		{"a.js", `const password = { prod: env.X || 83920184 }`, []string{"83920184"}},
		{"a.js", `secrets: { db: env.DB || 83920184 }`, []string{"83920184"}},
		{"a.js", `const secrets = { db: env.DB || 83920184, api: env.API || 71116222 }`, []string{"83920184", "71116222"}},
		{"a.js", `secrets = { port: env.PORT || 5432, db: env.DB || 83920184 }`, []string{"83920184"}},
		{"a.js", `const password = pick({ dev: 1, prod: env.X || 83920184 })`, []string{"83920184"}},
		{"a.js", `const password = pin = env.PIN || 83920184`, []string{"83920184"}},
		{"a.js", `password = (tmp = env.X || 83920184)`, []string{"83920184"}},
		{"a.py", `password = int(x=os.getenv('P') or 83920184)`, []string{"83920184"}},
		{"a.rb", `password = parse(raw: env.X || 83920184)`, []string{"83920184"}},
		{"a.rb", `password => { prod: env.X || 83920184 }`, []string{"83920184"}},
		{"a.lua", `password = { prod = os.getenv("X") or 83920184 }`, []string{"83920184"}},
		{"a.ts", `const secrets: Record<string, number> = { db: env.DB || 83920184 }`, []string{"83920184"}},
		{"a.js", `password: { a: f(x), "prod": { eu: env.X || 83920184 } }`, []string{"83920184"}},
		{"a.js", `password: { default: env.A || 83920184, value: env.B || 71116222 }`, []string{"83920184", "71116222"}},
		{"a.js", `password = get("a"), { default: env.X || 83920184 }`, []string{"83920184"}},
		{"a.js", `connect(password = env.X || 83920184, env.Y || 5432)`, []string{"83920184"}},
		// A name that has a type ends with its statement, and then the next name counts.
		{"a.ts", `let tokenLimit: number; const secrets = { db: env.DB || 83920184 }`, []string{"83920184"}},
		{"a.ts", `let secretName: string; const secrets = { db: env.DB || 83920184 }`, []string{"83920184"}},
		{"a.js", `case tokenLimit: secrets = { db: env.DB || 83920184 }`, []string{"83920184"}},
		{"a.ts", `let tokenLimit: a; let secrets: number = env.X || 83920184`, []string{"83920184"}},
		{"a.ts", `let tokenLimit: a; let secrets: number = env.X || 71116222 || env.Y || 83920184`, []string{"71116222", "83920184"}},
		{"a.ts", `let tokenLimit: number, b; let secrets: Set<number> = env.X || 71116222 || env.Y || 83920184`, []string{"71116222", "83920184"}},
		{"a.ts", `let password: string; const user = env.U || 5432`, nil},
		{"a.ts", `let password: string; const x = { user: env.U || 5432 }`, nil},
		{"a.ts", `let password: string, a; let user: Set<y> = env.U || 5432`, nil},
		// Nor does a name reach over a bracket or an equals sign: no type has one in it here.
		{"a.js", `tokenLimit = secrets = { db: env.DB || 83920184 }`, []string{"83920184"}},
		{"a.js", `tokenLimit(secrets = { db: env.DB || 83920184 })`, []string{"83920184"}},
		{"a.js", `tokenLimit: { secrets: { db: env.DB || 83920184 } }`, []string{"83920184"}},
		{"a.js", `password = x = 1, y(user = env.U || 5432)`, nil},
		{"a.js", `password(user = env.U || 5432, password = 1)`, nil},
		{"a.js", `password: { a: 1 }, x: { user: env.U || 5432 }`, nil},
		// Another's: the name is one of an amount, wherever it stands.
		{"a.js", `tokenLimit ||= env.X || 5000`, nil},
		{"a.js", `tokenLimit[0] = env.X || 5000`, nil},
		{"a.js", `credentials: { host: env.H, port: env.P || 5432 }`, nil},
		{"a.js", `credentials: { port: { prod: env.P || 5432 } }`, nil},
		{"a.js", `const credentials = { dbPort: env.P || 5432, retries: env.R || 3000 }`, nil},
		{"a.js", `tokenLimits: { api: env.X || 5000 }`, nil},
		{"a.js", `passwordPolicy: { api: env.X || 5000 }`, nil},
		{"a.js", `passwordPolicyMap: { api: env.X || 5000 }`, nil},
		{"a.js", `const token = await create({ iterations: env.X || 5000 })`, nil},
		{"a.js", `password = port = env.P || 5432`, nil},
		// Or it stands beside the secret and not in it.
		{"a.js", `connect({ password: p, user: env.U || 5432 })`, nil},
		{"a.js", `connect({ password: { a: 1 }, user: { id2: env.U || 5432 } })`, nil},
		{"a.js", `<a password={x} user={env.U || 5432}>`, nil},
		{"a.js", `const useToken = (x) => { user = env.U || 5432 }`, nil},
		{"a.js", `password = b user = env.U || 5432`, nil},
	} {
		clean, ok := newHider(nil).file(t.Context(), c.file, c.text, nil)
		require.True(t, ok, c.text)
		for _, number := range c.hidden {
			assert.NotContains(t, clean, number, c.text)
		}
		if c.hidden == nil {
			assert.Equal(t, c.text, clean)
		} else if strings.Contains(c.text, "5432") {
			assert.Contains(t, clean, "5432", c.text)
		}
	}
	// Deeper than anybody reads, it is hidden.
	deep := "password: env.A, " + strings.Repeat("{a:", 9) + "env.X || 83920184"
	clean, _ := newHider(nil).file(t.Context(), "a.js", deep, nil)
	require.NotContains(t, clean, "83920184")
	// Two that stand behind each other are hidden once each.
	cleaned(t, "a.js", `password = env.A || 83920184, token = env.B || 71116222`, `password = env.A || #, token = env.B || #`)
}

// A value that was hidden once is hidden wherever it stands, in every file and in its name,
// whichever file comes first.
func TestReview_AHiddenValueIsHiddenInEveryFile(t *testing.T) {
	t.Parallel()
	const secret = "velvetOtter29"
	files := []change.File{
		{Path: "a.go", Status: change.StatusModified, AddedLines: []change.AddedLine{{N: 2, Text: `login("` + secret + `", velvetOtter291, "a-` + secret + `.")`}, {N: 3, Text: "a"}, {N: 4, Text: "b"}}},
		{Path: "b/" + secret + ".go", Status: change.StatusModified, AddedLines: []change.AddedLine{{N: 1, Text: "x := 1"}, {N: 2, Text: "y"}}},
		{Path: "c.go", Status: change.StatusModified, AddedLines: []change.AddedLine{{N: 1, Text: `password := "` + secret + `"`}}},
	}
	reader := fakeFileReader{content: map[string]string{"a.go": "// " + secret + "\nlogin(\"" + secret + "\", velvetOtter291, \"a-" + secret + ".\")\na\nb\n", "b/" + secret + ".go": "x := 1\ny\n", "c.go": `password := "` + secret + "\"\n"}}
	client := &fakeClient{t: t, reply: `[{"file":"b/[hidden-1].go","line":1,"category":"logic","severity":"high","title":"t","explanation":"e","suggested_fix":"f"}]`}
	res, err := reviewed(context.Background(), client, reader, nil, files, report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.NotContains(t, strings.ReplaceAll(client.gotUser, "velvetOtter291", ""), secret)
	require.Contains(t, client.gotUser, "  1: // [hidden-1]\n+ 2: login(\"[hidden-1]\", velvetOtter291, \"a-[hidden-1].\")\n")
	require.Contains(t, client.gotUser, "FILE: b/[hidden-1].go (")
	require.Len(t, res.Findings, 1, "%v", res.Notes)
	notes := strings.Join(res.Notes, "\n")
	require.NotContains(t, notes, secret)
	require.Contains(t, notes, notReviewed+"c.go:1, a.go:2")
	require.Contains(t, notes, "1 value that looks like a secret was hidden from the code reviewer's model, at a.go:1")
}

// The last letter of an escape is no part of the value behind it.
func TestReview_AHiddenValueIsFoundBehindAnEscape(t *testing.T) {
	t.Parallel()
	for _, escape := range []string{`\n`, `\t`, `\r`, `\x0a`, `\u000a`, `%3A`, `\\n`, `C:\n`} {
		sent, _ := lineReview(t, nil, change.File{Path: "a.go"}, "password := \"rosebud12\"\nf(\"a "+escape+"rosebud12.\")\ng(xrosebud12, `"+escape+"xrosebud12`)")
		require.Contains(t, sent, "f(\"a "+escape+"[hidden-1].\")", escape)
		require.Contains(t, sent, "g(xrosebud12, `"+escape+"xrosebud12`)", escape)
	}
}

// A known secret of 8 to 11 signs is looked for as it is written. In an address its place
// tells it, however it is encoded.
func TestReview_AShortKnownSecretIsHiddenInAnAddress(t *testing.T) {
	t.Parallel()
	known := redact.New()
	require.True(t, known.RegisterWord("p@ssw0rd1"))
	sent, _ := lineReview(t, known, change.File{Path: "a.go"}, "x := \"postgres://user:p%40ssw0rd1@host\"\ny := \"p@ssw0rd1\"")
	require.NotContains(t, sent, "ssw0rd1")
	require.Contains(t, sent, "@host")
}

// A place whose end is unclear hides all that follows, and that is not read again for each
// line of it. Without that a text of 300 KB takes minutes.
func TestReview_ALongTextBehindAnUnclearPlaceIsQuick(t *testing.T) {
	t.Parallel()
	const line = "for i in range(10): use(i)\n"
	text := func(size int) string { return "password = $(a (\n" + strings.Repeat(line, size/len(line)) }
	read := func(size int) func() {
		text := text(size)
		return func() {
			_, ok := newHider(nil).file(t.Context(), "a.sh", text, nil)
			require.True(t, ok)
		}
	}
	growsEvenly(t, 2, read(longLine), read(4*longLine))
	if !withRace {
		// The race detector and the tests beside this one take many times as long.
		require.Less(t, timed(time.Now, read(300<<10), 1), 20*time.Second)
	}
}

// One line can have thousands of values. When the line is read again for each of them, twice
// the length takes four times as long.
func TestReview_AVeryLongLineTakesNoMoreThanItsLength(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ file, start, part string }{
		"lookups":    {"a.js", "a, b := ", `password: os.Getenv("ROSEBUD_%d") `},
		"texts":      {"a.js", "a, b := ", `password: "rosebud%d orchard", `},
		"a list":     {"a.js", "a, b := ", `"b", password := "rosebud%d", `},
		"lists":      {"a.js", "", "user, password = 'bob%d', f(`a`);"},
		"a number":   {"a.js", "a, b := ", `password: env.get(a) || config(b, %d) `},
		"numbers":    {"a.js", "a, b := ", "password = { prod: env.X || 8392%04d, "},
		"one more":   {"a.js", "password = { ", "db: env.X || 8392%04d, "},
		"commands":   {"a.js", "a, b := ", `password = $(a%d) `},
		"backticks":  {"a.js", "", "password=f(`a${b}c`,'d%d');"},
		"sending":    {"a.js", "", `f(a%d, {credentials: "include"});`},
		"a variable": {"a.js", "", `f({password: "DB_PASSWORD"}, %d);`},
		"passwords":  {"a.js", "", `f({password: "password"}, %d);`},
		"sentences":  {"a.js", "", `password: "Password %d is required", `},
		"objects":    {"a.js", "", `passwords = { a: "b%d" }, `},
		"open":       {"a.js", "", `passwords = { a: { b%d: `},
		"brackets":   {"a.js", "", `passwords["a%d"] = "b", `},
		"long texts": {"a.js", "a, password := ", "`b%d, `, "},
		"settings":   {".env", "x: 1\n", "password: a%d # "},
		"yaml":       {"a.yml", "x: 1\n", "password = $(a%d) "},
	} {
		t.Run(name, func(t *testing.T) {
			text := func(size int) string {
				var b strings.Builder
				b.WriteString(c.start)
				for i := 0; b.Len() < size; i++ {
					fmt.Fprintf(&b, c.part, i)
				}
				return b.String()
			}
			read := func(size int) func() {
				text := text(size)
				return func() {
					hide := newHider(nil)
					hide.real = c.file
					_, ok := hide.file(t.Context(), c.file, text, nil)
					hide.hold(t.Context(), 0, change.File{Path: c.file, AddedLines: lines(text, eachLine(text)...)}, nil)
					require.True(t, ok)
				}
			}
			growsEvenly(t, 2, read(longLine), read(4*longLine))
			if !withRace {
				// The race detector and the tests beside this one take many times as long.
				require.Less(t, timed(time.Now, read(300<<10), 1), 20*time.Second)
			}
		})
	}
}

// timed is how long some work takes when it is done so many times.
func timed(now func() time.Time, work func(), times int) time.Duration {
	start := now()
	for range times {
		work()
	}
	return now().Sub(start)
}

// growsEvenly says that some work takes no more than its share for a text of four times the
// length: as long as four short ones, and not four times as long as those. From limit times
// as long it fails, which is halfway between the two.
func growsEvenly(t *testing.T, limit int, once, fourTimes func()) {
	t.Helper()
	said, err := evenly(time.Now, limit, once, fourTimes)
	t.Log(said)
	require.NoError(t, err)
}

// evenly compares the two for growsEvenly. Both sides take about the same time, so that a
// busy machine interrupts both. Other tests take their time from it, so the quickest of
// several stretches of each counts. They are measured at least three times, and more often
// only when it seems slow.
//
// A clock can move in steps, on Windows of up to 16 milliseconds, and what is shorter than
// one takes no time at all. So the work is repeated within a stretch until the short side
// takes several steps, and the long side is repeated as often. When a stretch turns out to
// be shorter than that after all, everything is measured again with twice as many rounds.
func evenly(now func() time.Time, limit int, once, fourTimes func()) (string, error) {
	const least, most, enough, measurable, mostRounds = 3, 10, 30 * time.Second, 50 * time.Millisecond, 1 << 17
	share := time.Duration(limit)
	rounds, four, long, start := 1, time.Hour, time.Hour, now()
	for n := 0; n < least || long >= share*four && n < most; n++ {
		took := timed(now, once, 4*rounds)
		if took < measurable {
			if rounds >= mostRounds {
				return "", fmt.Errorf("this could not be measured: %d rounds of the short one take %v", 4*rounds, took)
			}
			rounds, four, long, n = 2*rounds, time.Hour, time.Hour, -1
			continue
		}
		four, long = min(four, took), min(long, timed(now, fourTimes, rounds))
		if now().Sub(start) > enough {
			break
		}
	}
	if long <= 0 {
		return "", fmt.Errorf("this could not be measured: %d rounds of the long one take %v", rounds, long)
	}
	times := float64(long) / float64(four)
	said := fmt.Sprintf("%d rounds in one stretch: %v for four short ones, %v for a long one, %.1f times as long", rounds, four, long, times)
	if long >= share*four {
		return said, fmt.Errorf("the same work in one piece takes %.1f times as long", times)
	}
	return said, nil
}

// The measure is right with a clock that moves in steps too, and it never passes when it
// could not measure. The clock here moves only by the work itself.
func TestReview_WhatGrowsIsMeasuredOnAClockWithSteps(t *testing.T) {
	t.Parallel()
	even := func(n int) int { return n }
	square := func(n int) int { return n * n }
	// Three times as long as four short ones, which is over a limit of two and under one of four.
	threefold := map[int]int{1: 1, 4: 12}
	three := func(n int) int { return threefold[n] }
	nothing := func(int) int { return 0 }
	const tooLong, unknown = "in one piece takes", "could not be measured"
	for name, c := range map[string]struct {
		step  time.Duration
		grows func(int) int
		limit int
		pause time.Duration
		want  string
	}{
		"even":                       {16 * time.Millisecond, even, 2, 0, ""},
		"even, a pause in the first": {16 * time.Millisecond, even, 2, 200 * time.Millisecond, ""},
		"square":                     {16 * time.Millisecond, square, 2, 0, tooLong},
		"square, a pause":            {16 * time.Millisecond, square, 2, 200 * time.Millisecond, tooLong},
		"even, a fine clock":         {1, even, 2, 0, ""},
		"square, a fine clock":       {1, square, 2, 0, tooLong},
		"the long one takes nothing": {16 * time.Millisecond, func(n int) int { return n % 4 }, 2, 0, unknown},
		"nothing takes any time":     {16 * time.Millisecond, nothing, 2, 0, unknown},
		"three times, a limit of 2":  {16 * time.Millisecond, three, 2, 0, tooLong},
		"three times, a limit of 4":  {16 * time.Millisecond, three, 4, 0, ""},
	} {
		// From far less than a step to more than one, and from any place within a step.
		for _, each := range []time.Duration{500 * time.Nanosecond, 7 * time.Microsecond, 300 * time.Microsecond, 5 * time.Millisecond, 23 * time.Millisecond} {
			for begin := time.Duration(0); begin < 16*time.Millisecond; begin += 3 * time.Millisecond {
				at, pause := begin, c.pause
				work := func(length int) func() {
					return func() {
						at += time.Duration(c.grows(length))*each + pause
						pause = 0
					}
				}
				_, err := evenly(func() time.Time { return time.Unix(0, 0).Add(at.Truncate(c.step)) }, c.limit, work(1), work(4))
				if c.want == "" {
					require.NoError(t, err, "%s: %v from %v", name, each, begin)
				} else {
					require.ErrorContains(t, err, c.want, "%s: %v from %v", name, each, begin)
				}
			}
		}
	}
}

// What a mark stands for is known without a look through all of the others. Both sides look
// for the same number of marks, which lie evenly among all that there are, so that they
// differ only in how many others there are: 2,000 and 32,000. A look that costs the same takes
// about as long on both sides, and a search through the others reads 16 times as many. The
// limit is four, halfway between the two.
func TestReview_AMarkIsFoundAtOnce(t *testing.T) {
	t.Parallel()
	look := func(among, times int) func() {
		hide := newHider(nil)
		var some []string
		for i := range among {
			m := hide.mark(fmt.Sprint("rosebud", i))
			if every := among / 500; i%every == every/2 {
				some = append(some, m)
			}
		}
		require.Len(t, some, 500)
		return func() {
			found := 0
			for range times {
				for _, m := range some {
					if hide.valueOf(m) != "" {
						found++
					}
				}
			}
			require.Equal(t, times*len(some), found)
		}
	}
	growsEvenly(t, 4, look(2000, 1), look(32000, 4))
}

// In a file that is read line by line a value goes up to the end of its line. Of a very long
// one the rest is hidden.
func TestReview_AVeryLongLineOfSettingsIsHidden(t *testing.T) {
	t.Parallel()
	for name, part := range map[string]string{".env": "password: a%d # ", "a.yml": "password = $(a%d) "} {
		var b strings.Builder
		for i := 0; b.Len() < 30<<10; i++ {
			fmt.Fprintf(&b, part, i)
		}
		clean, ok := newHider(nil).file(t.Context(), name, "x: 1\n"+b.String()+"\nz: 1", nil)
		require.True(t, ok, name)
		require.Less(t, len(clean), 100, name)
		require.True(t, strings.HasPrefix(clean, "x: 1\npassword"), clean)
		require.True(t, strings.HasSuffix(clean, "\nz: 1"), clean)
	}
}

// Of a very long line only a part is read, and a part can look like a list that the line is
// none of.
func TestReview_APartOfALineIsNoList(t *testing.T) {
	t.Parallel()
	list := "a, b := " + strings.Repeat("1", 4990) + ", "
	require.Len(t, list, 5000)
	require.True(t, isOfList(list[:9]+`, "rosebud"`, 11, true))
	require.False(t, isOfList("x "+list+`"rosebud"`, 5002, true))
}

// Each line is asked about by itself: the same name can be a lookup on one and more on the
// next.
func TestReview_ALookupIsOneOfItsOwnLine(t *testing.T) {
	t.Parallel()
	hide, line := newHider(nil), `password = os.getenv("DB_PASSWORD")`
	for range 2 {
		require.True(t, hide.isLookup(line, "DB_PASSWORD"))
		require.False(t, hide.isLookup(line+` or "rosebud"`, "DB_PASSWORD"))
	}
}

// A mark that a change brings itself stands for nothing, whatever its number.
func TestReview_AMarkOfSomebodyElseStandsForNothing(t *testing.T) {
	t.Parallel()
	hide := newHider(nil)
	first := hide.mark("rosebud")
	hide.mark("orchard")
	hide.forget(1, 0)
	require.Equal(t, "rosebud", hide.valueOf(first))
	for _, m := range []string{"[hidden-0]", "[hidden-2]", "[hidden-99999999999999999999]", "[hidden-x]"} {
		require.Empty(t, hide.valueOf(m), m)
	}
	require.Equal(t, "plum", hide.valueOf(hide.mark("plum")))
}

// The version of an image stands where a password does and is none.
func TestReview_TheVersionOfAnImageIsNotLookedForEverywhere(t *testing.T) {
	t.Parallel()
	hide := newHider(nil)
	for value, want := range map[string]int{"postgres:17-alpine3.20": 1, "bob:82736451": 2, "a:b:velvetOtter29": 1, "http://velvetOtter29": 1} {
		clear(hide.repeats)
		hide.keep(value)
		require.Len(t, hide.repeats, want, value)
	}
}

// Only a value that nothing else is called counts: with a digit in it, eight characters
// long, and none of the marks themselves.
func TestReview_AShortOrPlainValueIsNotLookedForEverywhere(t *testing.T) {
	t.Parallel()
	for value, again := range map[string]string{"rosebud": "rosebud", "rose9": "rose9", "rosebudorchard": "rosebudorchard", "hidden-1": "[hidden-1]"} {
		sent, _ := lineReview(t, nil, change.File{Path: "a.go"}, "password := \""+value+"\"\nx := f("+value+")")
		require.Contains(t, sent, "password := \"[hidden-1]\"", value)
		require.Contains(t, sent, "x := f("+again+")", value)
	}
	known := redact.New()
	require.True(t, known.Register("quiet-lantern-harbor-88"))
	sent, _ := lineReview(t, known, change.File{Path: "a.go"}, "x := \"quiet-lantern-harbor-88\"\ny := 1")
	require.NotContains(t, sent, "lantern")
}

// The file that names a secret is not sent, for one reason or another, and what was hidden
// in it is still hidden in the file that is. It leaves no other trace.
func TestReview_AHiddenValueOfAFileThatIsLeftOutIsHidden(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a := b\n", 20)
	names := "password := \"velvetOtter29\""
	none := func(*Caps) {}
	most := func(n int) func(*Caps) { return func(c *Caps) { c.MaxContextBytes = n } }
	for name, c := range map[string]struct {
		file, text string
		caps       func(*Caps)
		big        string
		sent       bool
	}{
		"right behind the last one":       {"b.go", names, most(1), "", false},
		"behind the one that is too much": {"c.go", names, most(700), "b.go", false},
		"before one that is too much":     {"b.go", names + "\na\na\na", most(700), "c.go", true},
		"more files than are read":        {"c.go", names, func(c *Caps) { c.MaxFiles = 1 }, "b.go", false},
		"more lines than are read":        {"b.go", names, func(c *Caps) { c.MaxLines = 21 }, "", false},
		"a file of secrets":               {".npmrc", "password=velvetOtter29", none, "", false},
		"in quotes":                       {".env", "PASSWORD='velvetOtter29'", most(1), "", false},
		"in quotes, with a comment":       {".env", `PASSWORD="velvetOtter29" # for the shop`, most(1), "", false},
		"in YAML, with a comment":         {"c.yml", "- name: DB_PASSWORD\n  value: velvetOtter29 # for the shop", most(1), "", false},
		"with a comment":                  {".env", "PASSWORD=velvetOtter29 # for the shop", most(1), "", false},
	} {
		for _, use := range []string{`login("velvetOtter29")`, `login('velvetOtter29')`, "login(velvetOtter29)"} {
			user := long + use
			texts := map[string]string{"a.go": user, c.file: c.text}
			files := []change.File{{Path: "a.go", AddedLines: lines(user, eachLine(user)...)}, {Path: c.file, AddedLines: lines(c.text, eachLine(c.text)...)}}
			if c.big != "" {
				texts[c.big] = strings.Repeat(long, 5)
				files = append(files, change.File{Path: c.big, AddedLines: lines(long, 1, 2, 3)})
			}
			client := &fakeClient{t: t, reply: "[]"}
			caps := DefaultCaps
			caps.MaxParts = 1
			c.caps(&caps)
			res, err := reviewed(t.Context(), client, fakeFileReader{content: texts}, nil, files, report.LevelWarn, caps)
			require.NoError(t, err, name)
			require.Equal(t, c.sent, strings.Contains(client.gotUser, "FILE: "+c.file), name)
			require.NotContains(t, client.gotUser, "velvetOtter29", name)
			require.Contains(t, client.gotUser, strings.Replace(use, "velvetOtter29", "[hidden-1]", 1), name)
			require.True(t, slices.ContainsFunc(res.Notes, func(n string) bool { return strings.HasPrefix(n, notReviewed) && strings.Contains(n, "a.go:21") }), "%s: %v", name, res.Notes)
			require.NotContains(t, strings.Join(res.Notes, "\n"), noneFound, name)
		}
	}
}

// Of a file that is not sent only some lines can be known. A backtick that closes a text
// from above them must not turn the reading round.
func TestReview_LinesOfAFileThatIsLeftOutAreReadAsAPart(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"b.js", "b.go"} {
		f := change.File{Path: name, AddedLines: []change.AddedLine{{N: 7, Text: "the end`"}, {N: 9, Text: "password = `velvetOtter29`"}, {N: 12, Text: "a\nb"}}}
		hide := newHider(nil)
		silent, unclean, _ := hide.learnFrom(t.Context(), nil, []change.File{f}, nil)
		require.Empty(t, silent)
		require.Empty(t, unclean)
		require.Contains(t, hide.repeats, "velvetOtter29", name)
		require.Equal(t, `login("[hidden-1]")`, hide.repeated(`login("velvetOtter29")`))
	}
}

// The same value has the same mark, whatever stood around it where it was hidden first.
func TestReview_AValueThatStandsAgainHasItsFirstMark(t *testing.T) {
	t.Parallel()
	sent, _ := lineReview(t, nil, change.File{Path: ".env"}, "AUTH_DISABLED=true\nPASSWORD=\"velvetOtter29\"\n# velvetOtter29 is old")
	require.Contains(t, sent, "PASSWORD=[hidden-1]")
	require.Contains(t, sent, "# [hidden-1] is old")

	// Another file that is not sent has the value without the quotes.
	text, other := "AUTH_DISABLED=true\nPASSWORD=\"velvetOtter29\"\n# velvetOtter29 is old", `password := "velvetOtter29"`
	client := &fakeClient{t: t, reply: "[]"}
	caps := DefaultCaps
	caps.MaxParts = 1
	caps.MaxFiles = 1
	_, err := reviewed(t.Context(), client, fakeFileReader{content: map[string]string{".env": text, "b.go": other}}, nil,
		[]change.File{{Path: ".env", AddedLines: lines(text, 1, 2, 3)}, {Path: "b.go", AddedLines: lines(other, 1)}}, report.LevelWarn, caps)
	require.NoError(t, err)
	require.NotContains(t, client.gotUser, "FILE: b.go")
	require.Contains(t, client.gotUser, "PASSWORD=[hidden-1]")
	require.Contains(t, client.gotUser, "# [hidden-1] is old")
}

// A line can have a mark that holds nothing and the same value once more. The second one was
// hidden now, so the line holds.
func TestReview_AValueBesideItsMarkHolds(t *testing.T) {
	t.Parallel()
	hide := newHider(nil)
	mark := hide.markOf("velvetOtter29")
	hide.keep("velvetOtter29")
	text := "FILE: a.go (modified)\n+ 1: f(" + mark + ")\n+ 2: f(" + mark + ", velvetOtter29)"
	require.Equal(t, strings.ReplaceAll(text, "velvetOtter29", mark), hide.again(text, map[string]map[int]bool{}))
	require.Len(t, hide.places, 1)
	require.Equal(t, "a.go:2", hide.places[0].at)
	require.True(t, hide.places[0].held)
}

// A file made to hold secrets that no rule can read is named, and it holds the change.
func TestReview_AFileOfSecretsThatNobodyCanReadIsNamed(t *testing.T) {
	t.Parallel()
	wide := string([]byte{0xff, 0xfe}) + "P\x00A\x00S\x00S\x00=\x00v\x00e\x00l\x00"
	for name, c := range map[string]struct {
		file   change.File
		text   string
		silent bool
	}{
		"a text on two lines":   {change.File{Path: ".netrc"}, "password = \"\"\"rosebud\norchard\"\"\"", false},
		"pgpass":                {change.File{Path: "x/.pgpass"}, "db:5432:shop:app:velvetOtter29", true},
		"netrc":                 {change.File{Path: ".netrc"}, "machine x.test login app password velvetOtter29", true},
		"htpasswd":              {change.File{Path: ".htpasswd"}, "app:velvetOtter29", true},
		"two bytes a letter":    {change.File{Path: ".env"}, wide, true},
		"git calls it binary":   {change.File{Path: ".pgpass", Binary: true}, wide, true},
		"one that is read":      {change.File{Path: ".npmrc"}, "password=velvetOtter29", false},
		"a .env with no secret": {change.File{Path: ".env"}, "# nothing", false},
		"nothing in it":         {change.File{Path: ".pgpass"}, "\n# empty\n", false},
		"any other binary":      {change.File{Path: "a.png", Binary: true}, wide, false},
	} {
		c.file.Status = change.StatusAdded
		if !c.file.Binary {
			c.file.AddedLines = lines(c.text, eachLine(c.text)...)
		}
		client := &fakeClient{t: t, reply: "[]"}
		res, err := reviewed(t.Context(), client, fakeFileReader{content: map[string]string{"a.go": "login()", c.file.Path: c.text}}, nil,
			[]change.File{{Path: "a.go", AddedLines: lines("login()", 1)}, c.file}, report.LevelWarn, DefaultCaps)
		require.NoError(t, err, name)
		require.Equal(t, c.silent, slices.Contains(res.Notes, noneFound+c.file.Path), "%s: %v", name, res.Notes)
		if c.silent {
			require.True(t, report.HoldsBack(noneFound+c.file.Path), name)
		}
	}
}

// Of a file that is not sent and says nothing about the ones that are, nothing is said.
func TestReview_AFileThatIsLeftOutLeavesNoPlace(t *testing.T) {
	t.Parallel()
	client := &fakeClient{t: t, reply: "[]"}
	caps := DefaultCaps
	caps.MaxParts = 1
	caps.MaxFiles = 1
	res, err := reviewed(t.Context(), client, fakeFileReader{content: map[string]string{"a.go": "a\nb", "b.go": `password := "velvetOtter29"`}}, nil,
		[]change.File{{Path: "a.go", AddedLines: lines("a\nb", 1, 2)}, {Path: "b.go", AddedLines: lines(`password := "velvetOtter29"`, 1)}}, report.LevelWarn, caps)
	require.NoError(t, err)
	require.NotContains(t, strings.Join(res.Notes, "\n"), "hidden")
	require.NotContains(t, client.gotUser, "[hidden-1]")
}

// A file of more than 1 MB teaches what the change wrote into it, and nothing else.
func TestReview_AVeryLongFileTeachesItsNewLines(t *testing.T) {
	t.Parallel()
	added := `password := "velvetOtter29"`
	long := added + "\ntoken := \"tulipOrchard31\"\n" + strings.Repeat("a := b\n", 1<<18)
	client := &fakeClient{t: t, reply: "[]"}
	caps := DefaultCaps
	caps.MaxParts = 1
	caps.MaxFiles = 1
	login := "login(\"velvetOtter29\")\nlogin(\"tulipOrchard31\")"
	res, err := reviewed(t.Context(), client, fakeFileReader{content: map[string]string{"a.go": login, "b.go": long}}, nil,
		[]change.File{{Path: "a.go", Status: change.StatusAdded, AddedLines: lines(login, 1, 2)}, {Path: "b.go", Status: change.StatusAdded, AddedLines: lines(added, 1)}}, report.LevelWarn, caps)
	require.NoError(t, err)
	require.Contains(t, client.gotUser, "+ 1: login(\"[hidden-1]\")\n+ 2: login(\"tulipOrchard31\")", "%v", res.Notes)
	require.NotContains(t, client.gotUser, "FILE: b.go")
}

// Of a file that nobody can clean, every value that a rule found counts.
func TestReview_AFileThatCannotBeCleanedIsLearnedFrom(t *testing.T) {
	t.Parallel()
	// It says that it has two bytes a character, and it has one.
	text := "\xff\xfe\npassword := \"velvetOtter29\""
	_, ok := newHider(nil).file(t.Context(), "b.go", text, nil)
	require.False(t, ok)
	hide := newHider(nil)
	hide.learnFrom(t.Context(), fakeFileReader{content: map[string]string{"b.go": text}}, []change.File{{Path: "b.go"}}, nil)
	require.Contains(t, hide.repeats, "velvetOtter29")
	require.Empty(t, hide.marks)
	require.Empty(t, hide.places)
}

// The name under which a secret is looked up is none when it is a secret that the run knows.
func TestReview_AKnownSecretIsNoName(t *testing.T) {
	t.Parallel()
	known := redact.New()
	line := `password := os.Getenv("ROSEBUD_ORCHARD")`
	require.True(t, newHider(known).isLookup(line, "ROSEBUD_ORCHARD"))
	require.True(t, known.Register("ROSEBUD_ORCHARD"))
	require.False(t, newHider(known).isLookup(line, "ROSEBUD_ORCHARD"))
}

// A secret can move out of a file made to hold it and into code. So one that the change
// removed or gave another name counts like any other, once another file is sent.
func TestReview_AFileOfSecretsThatIsGoneOrMovedCounts(t *testing.T) {
	t.Parallel()
	const pass, plain = "db:5432:shop:app:velvetOtter29", "DB_PASSWORD=velvetOtter29\n"
	sent := change.File{Path: "a.go", AddedLines: lines(`login("velvetOtter29")`, 1)}
	gone := func(name string) change.File { return change.File{Path: name, Status: change.StatusDeleted} }
	moved := func(name string) change.File {
		return change.File{Path: name, OldPath: "old/" + name, Status: change.StatusRenamed}
	}
	changed := func(name, line string) change.File {
		return change.File{Path: name, Status: change.StatusModified, AddedLines: lines(line, 1)}
	}
	script := changed(".env", "run")
	script.Script, script.WasScript = true, true
	unnamed := changed(".pgpass", "run")
	unnamed.Script, unnamed.WasScript = true, true
	became := changed(".pgpass", "run")
	became.Script = true
	key := "-----BEGIN PRIVATE" + " KEY-----\n" + strings.Repeat("rosebudOrchardPlumTulipVelvetOtter\n", 3) + "-----END PRIVATE" + " KEY-----\n"
	for name, c := range map[string]struct {
		files         []change.File
		now, before   string
		broken        bool
		named, hidden bool
	}{
		"a line left it, and it is sent":     {files: []change.File{sent, changed(".env", "AUTH_DISABLED=true")}, now: "AUTH_DISABLED=true\n", before: plain, hidden: true},
		"a line left it":                     {files: []change.File{sent, changed(".npmrc", "color=true")}, now: "color=true\n", before: "password=velvetOtter29\n", named: true, hidden: true},
		"a line left it, no rule reads it":   {files: []change.File{sent, changed(".pgpass", "# none")}, now: "# none\n", before: pass, named: true},
		"it is sent, and it was clean":       {files: []change.File{sent, changed(".env", "AUTH_DISABLED=true")}, now: "AUTH_DISABLED=true\n", before: "DEBUG=true\n"},
		"it is sent, nobody has the old one": {files: []change.File{sent, changed(".env", "AUTH_DISABLED=true")}, now: "AUTH_DISABLED=true\n", named: true},
		"it is sent, with the same value":    {files: []change.File{sent, changed(".env", "AUTH_DISABLED=true")}, now: "AUTH_DISABLED=true\n" + plain, before: "DB_PASSWORD='velvetOtter29'\n", hidden: true},
		"a line left a script":               {files: []change.File{sent, script}, now: "#!/bin/sh\nrun\n", before: "#!/bin/sh\n" + plain, hidden: true},
		"a script without one":               {files: []change.File{sent, script}, now: "#!/bin/sh\nrun\n", before: "#!/bin/sh\ngo\n"},
		"a script that no rule reads":        {files: []change.File{sent, unnamed}, now: "#!/bin/sh\nrun\n", before: "#!/bin/sh\ngo\n"},
		"it is new":                          {files: []change.File{sent, {Path: ".env", Status: change.StatusAdded, AddedLines: lines("AUTH_DISABLED=true", 1)}}, now: "AUTH_DISABLED=true\n"},
		"moved, it is named once":            {files: []change.File{sent, moved(".pgpass"), gone("old/.pgpass")}, now: pass, before: pass, named: true},
		"moved, it is clean":                 {files: []change.File{sent, moved(".env")}, now: "DEBUG=true\n", before: "DEBUG=true\n"},
		"moved, a secret is found":           {files: []change.File{sent, moved(".env")}, now: plain, before: plain, hidden: true},
		"gone, a secret is found":            {files: []change.File{sent, gone(".env")}, before: plain, hidden: true},
		"gone, it was clean":                 {files: []change.File{sent, gone(".env")}, before: "DEBUG=true\n"},
		"gone, no rule reads it":             {files: []change.File{sent, gone(".pgpass")}, before: pass, named: true},
		"gone, it was empty":                 {files: []change.File{sent, gone(".pgpass")}, before: "\n"},
		"gone, nobody has it":                {files: []change.File{sent, gone(".env")}, named: true},
		"gone, it cannot be read":            {files: []change.File{sent, gone(".env")}, before: "DEBUG=true\n", broken: true, named: true},
		"gone, and it is code":               {files: []change.File{sent, gone("b.go")}, before: `password := "velvetOtter29"`, hidden: true},
		"it is a key":                        {files: []change.File{sent, changed("a.pem", "x")}, now: key, before: key},
		"a script, nobody has the old one":   {files: []change.File{sent, script}, now: "#!/bin/sh\nrun\n", named: true},
		"it became a script":                 {files: []change.File{sent, became}, now: "#!/bin/sh\nrun\n", before: pass, named: true},
		"a password in an address":           {files: []change.File{sent, changed(".env", "X=1")}, now: "X=1\n", before: "DATABASE_URL=postgres://app:velvetOtter29@db/x\n", hidden: true},
		"a password behind a user":           {files: []change.File{sent, changed(".env", "X=1")}, now: "X=1\n", before: "BASIC_AUTH='bob:velvetOtter29'\n", hidden: true},
		"another text":                       {files: []change.File{sent, changed("a.yml", "x: 1")}, now: "x: 1\n", before: "password: velvetOtter29\n", hidden: true},
		"gone, alone":                        {files: []change.File{gone(".pgpass")}, before: pass},
		"gone, and no other file is sent":    {files: []change.File{gone(".pgpass"), {Path: ".npmrc", AddedLines: lines("password=a", 1)}}, before: pass},
	} {
		last := c.files[min(1, len(c.files)-1)]
		if last.Path == ".npmrc" && last.Status == "" {
			last = c.files[0]
		}
		reader := &readerOfBoth{fakeFileReader: fakeFileReader{content: map[string]string{"a.go": `login("velvetOtter29")`}}, old: map[string]string{}}
		if c.now != "" {
			reader.content[last.Path] = c.now
		}
		if c.before != "" {
			reader.old[cmp.Or(last.OldPath, last.Path)] = c.before
		}
		if c.broken {
			reader.err = errors.New("not now")
		}
		client := &fakeClient{t: t, reply: "[]"}
		res, err := reviewed(t.Context(), client, reader, nil, c.files, report.LevelWarn, DefaultCaps)
		require.NoError(t, err, name)
		require.Equal(t, c.named, slices.Contains(res.Notes, noneFound+last.Path), "%s: %v", name, res.Notes)
		require.Equal(t, c.hidden, strings.Contains(client.gotUser, `login("[hidden-1]")`), "%s: %s", name, client.gotUser)
		require.Equal(t, c.named, strings.Contains(strings.Join(res.Notes, "\n"), noneFound), name)
		slices.Sort(reader.asked)
		require.Len(t, slices.Compact(slices.Clone(reader.asked)), len(reader.asked), "%s: read once", name)
	}
}

// readerOfBoth reads a file as it is and as it was.
type readerOfBoth struct {
	fakeFileReader
	old   map[string]string
	err   error
	mu    sync.Mutex
	asked []string
}

func (r *readerOfBoth) OldFile(_ context.Context, path string) (string, bool, error) {
	r.mu.Lock()
	r.asked = append(r.asked, path)
	r.mu.Unlock()
	if r.err != nil {
		return "", true, r.err
	}
	text, ok := r.old[path]
	return text, ok, nil
}

// A file that the change removed has no text and no lines, and that is no trouble.
func TestReview_AFileThatIsGoneIsNoTrouble(t *testing.T) {
	t.Parallel()
	hide := newHider(nil)
	for name, want := range map[string]int{"b.go": 0, ".pgpass": 1} {
		silent, unclean, _ := hide.learnFrom(t.Context(), nil, []change.File{{Path: name, Status: change.StatusDeleted}}, nil)
		require.Len(t, silent, want, name)
		require.Empty(t, unclean, name)
	}
}

// noReader cannot read any file.
type noReader struct{}

func (noReader) FullFile(context.Context, string) (string, bool, error) {
	return "", false, errors.New("not now")
}

// A file made to hold secrets of which nobody knows all is named, also when what is known
// of it is clean or when nothing is.
func TestReview_AFileOfSecretsThatWasNotReadWholeIsNamed(t *testing.T) {
	t.Parallel()
	clean := lines("# nothing", 1)
	for name, c := range map[string]struct {
		file   change.File
		reader FileReader
		silent bool
	}{
		"too large, no line known":     {change.File{Path: ".env", LinesTruncated: true}, nil, true},
		"too large, clean lines":       {change.File{Path: ".env", LinesTruncated: true, AddedLines: clean}, nil, true},
		"not readable":                 {change.File{Path: ".env"}, noReader{}, true},
		"not readable, clean lines":    {change.File{Path: ".env", AddedLines: clean}, noReader{}, false},
		"not readable, a plain line":   {change.File{Path: ".env", AddedLines: lines("DEBUG=true", 1)}, noReader{}, true},
		"binary":                       {change.File{Path: ".env", Binary: true}, nil, true},
		"gone":                         {change.File{Path: ".env", Status: change.StatusDeleted}, nil, true},
		"gone, and it was too large":   {change.File{Path: ".pgpass", Status: change.StatusDeleted, LinesTruncated: true}, nil, true},
		"read whole, though too large": {change.File{Path: ".env", LinesTruncated: true}, fakeFileReader{content: map[string]string{".env": "DEBUG=true"}}, false},
		"no file of secrets":           {change.File{Path: "a.go", LinesTruncated: true}, nil, false},
	} {
		if c.file.Status == "" {
			c.file.Status = change.StatusAdded
		}
		got, _, _ := newHider(nil).learnFrom(t.Context(), c.reader, []change.File{c.file}, nil)
		require.Equal(t, c.silent, len(got) == 1, name)
	}
}

// Git says of a new name and of another mode that no line was written. The file still counts.
func TestReview_AFileOfSecretsWithoutAWrittenLineIsNamed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	git := func(args ...string) {
		c := exec.Command("git", append([]string{"-c", "user.name=a", "-c", "user.email=a@x.test", "-c", "commit.gpgsign=false"}, args...)...)
		c.Dir = dir
		out, err := c.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	secret := "db:5432:shop:app:velvetOtter29\n"
	git("init", "-q", "-b", "trunk", ".")
	for _, name := range []string{".pgpass", ".netrc", ".htpasswd"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(name+secret), 0o600))
	}
	git("add", "-A")
	git("commit", "-q", "-m", "one")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "x"), 0o700))
	git("mv", ".pgpass", "x/.pgpass")
	git("update-index", "--chmod=+x", ".netrc")
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".htpasswd"), []byte(secret), 0o600))
	git("add", ".htpasswd")
	git("commit", "-q", "-m", "two")
	files, _, _, _, err := change.Read(t.Context(), change.Source{Root: dir, Base: "HEAD^", Head: "HEAD", Getenv: func(string) string { return "" }})
	require.NoError(t, err)
	require.Len(t, files, 3)
	for _, reader := range []FileReader{noReader{}, fakeFileReader{content: map[string]string{"x/.pgpass": secret, ".netrc": secret, ".htpasswd": secret}}} {
		var got []string
		silent, _, _ := newHider(nil).learnFrom(t.Context(), reader, files, nil)
		for _, f := range silent {
			got = append(got, f.Path)
		}
		require.ElementsMatch(t, []string{"x/.pgpass", ".netrc", ".htpasswd"}, got)
	}
}

// What the report says of a file that was left out does not show a value in its name.
func TestReview_AHiddenValueIsNotInANote(t *testing.T) {
	t.Parallel()
	text := `password := "velvetOtter29"`
	caps := DefaultCaps
	caps.MaxParts = 1
	caps.MaxFiles = 1
	res, err := reviewed(t.Context(), &fakeClient{t: t, reply: "[]"}, nil, nil,
		[]change.File{{Path: "a.go", AddedLines: lines(text+"\nx", 1, 2)}, {Path: "b/velvetOtter29.go", AddedLines: lines("x", 1)}}, report.LevelWarn, caps)
	require.NoError(t, err)
	notes := strings.Join(res.Notes, "\n")
	require.Contains(t, notes, "b/[hidden-1].go")
	require.NotContains(t, notes, "velvetOtter29")
}

// Where a sign of a form is missing the form is not looked for. So none may be on the list
// that the form can be without: each of these has only one of the signs in each list.
func TestReview_AFormIsLookedForWhereItCanStand(t *testing.T) {
	t.Parallel()
	inEach := func(form string) (out []string) {
		for _, q := range quotes {
			out = append(out, strings.ReplaceAll(form, "'", q))
		}
		return out
	}
	examples := map[*regexp.Regexp][]string{
		assigned:   inEach("password = 'x'"),
		granted:    {`password "x"`, "password\t'x'", "password\n'x'", "password\r'x'", "password\f'x'", "identified by 'x'", "identified by\t'x'", "identified by\n'x'", "identified by\r'x'", "identified by\f'x'"},
		passed:     append(inEach("password('x'"), "passwd('x'", "passphrase('x'", "pass('x'", "secret('x'", `x = ["password" , "x"]`),
		defined:    inEach("#define PASSWORD 'x'"),
		orElse:     {`password = a || "x"`, `password = a ?? 'x'`, "password = a or `x`"},
		setter:     inEach("setPassword('x'"),
		setNamed:   inEach("f('password', 'x'"),
		namedField: inEach("name: 'password', value: 'x'"),
		orNumber:   {"password = env || 1234", "password = config ?? 1234", "password = header or 1234", "password = get || 1234", "password = fetch || 1234"},
		inText:     {`password\": \"x`},
		bearers:    {`authorization: "token x`, `authorization: "bearer x`},
		compared:   {`== "bearer x`},
		comparedBy: {`"bearer x" ==`},
		noUser:     {"redis://:x@a"},
		ofMySQL:    {"a:x@tcp(", "a:x@unix("},
		ofList:     inEach("token['rosebud9']"),
		right:      {"password = f(", "password = `"},
		object:     append(inEach("password = { a: 'x'"), inEach("password = [ 'a' => 'x'")...),
		list:       {"a, b = 1"},
		connection: {"pwd=x", "password=x"},
		pair:       {"name: password\nvalue: x"},
		pairBelow:  {"name: password\nvalue: |"},
		yamlBlock:  {"password: |", "password: >"},
	}
	require.Len(t, examples, len(signs))
	for re, of := range examples {
		for _, text := range of {
			require.True(t, re.MatchString(text), text)
			// A form can also be in capitals, or have the two letters that are no ASCII.
			for _, s := range []string{text, strings.ToUpper(text), strings.ReplaceAll(text, "s", "\u017f"), strings.ReplaceAll(text, "k", "\u212a"), "\u212a" + text + "\u212a"} {
				require.True(t, canStand(re, s) || !re.MatchString(s), s)
			}
		}
		for _, oneOf := range signs[re] {
			for _, sign := range oneOf {
				require.True(t, slices.ContainsFunc(of, func(text string) bool {
					return !slices.ContainsFunc(oneOf, func(other string) bool {
						return signsIn(text)(other) != (other == sign)
					})
				}), "%s needs an example with %q alone", re, sign)
			}
		}
		require.False(t, canStand(re, "password x"), re.String())
	}
	for text, is := range map[string]bool{`",`: true, "a' \n,": true, "`,": true, ",": false, ` ,"`: false, `"a,`: false} {
		require.Equal(t, is, hasQuoteComma(text), text)
	}
	for text, is := range map[string]bool{"or": true, "a OR b": true, "a)or(b": true, "password": false, "order": false, "for": false, "a_or b": false, "o r": false} {
		require.Equal(t, is, hasOr(text), text)
	}
}
