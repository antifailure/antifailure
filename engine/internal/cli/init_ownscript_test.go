package cli_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The first af up of such a project ended with "relation does not exist": init
// guessed a psql line for the SQL files, dropped it because a Node image has no
// psql, and said that nothing was lost.
func TestInit_TheProjectsOwnMigrateScriptMakesTheTables(t *testing.T) {
	t.Parallel()
	const none = ""
	project := func(scripts string, more map[string]string) map[string]string {
		files := map[string]string{
			"package.json": `{"name":"shelf","dependencies":{"express":"4.21.2","pg":"8.13.1","node-pg-migrate":"7.0.0","tsx":"4.0.0"},` +
				`"scripts":{"start":"node server.js",` + scripts + `}}`,
			"server.js":               "require('express')().listen(3000)\n",
			"migrate.js":              "// applies migrations/*.sql\n",
			"src/migrate.ts":          "// applies migrations/*.sql\n",
			"migrations/001_init.sql": "create table books (id serial primary key);\n",
		}
		for name, body := range more {
			files[name] = body
		}
		return files
	}
	for name, c := range map[string]struct {
		scripts, want string
		more          map[string]string
	}{
		"one file of the project":     {scripts: `"migrate":"node migrate.js"`, want: "npm run migrate"},
		"without its ending":          {scripts: `"migrate":"node ./migrate"`, want: "npm run migrate"},
		"through tsx":                 {scripts: `"db:migrate":"tsx src/migrate.ts"`, want: "npm run db:migrate"},
		"a tool that applies":         {scripts: `"migrate":"node-pg-migrate up"`, want: "npm run migrate"},
		"a tool through npx":          {scripts: `"migrate":"npx node-pg-migrate up"`, want: "npm run migrate"},
		"with pnpm":                   {`"migrate":"node migrate.js"`, "pnpm run migrate", map[string]string{"pnpm-lock.yaml": "lockfileVersion: '9.0'\n"}},
		"with yarn":                   {`"migrate":"node migrate.js"`, "yarn run migrate", map[string]string{"yarn.lock": "# yarn lockfile v1\n"}},
		"with bun":                    {`"migrate":"node migrate.js"`, "bun run migrate", map[string]string{"bun.lock": "{}\n"}},
		"the second name is good":     {scripts: `"migrate":"psql -f a.sql","db:migrate":"node migrate.js"`, want: "npm run db:migrate"},
		"a file that is not there":    {scripts: `"migrate":"node dist/migrate.js"`, want: none},
		"a file outside":              {scripts: `"migrate":"node ../migrate.js"`, want: none},
		"a tool that is not there":    {scripts: `"migrate":"knex migrate:latest"`, want: none},
		"a tool without its command":  {scripts: `"migrate":"node-pg-migrate"`, want: none},
		"a tool that takes one back":  {scripts: `"migrate":"node-pg-migrate down"`, want: none},
		"an option that empties":      {scripts: `"migrate":"node migrate.js --reset"`, want: none},
		"a word after the file":       {scripts: `"migrate":"node migrate.js production"`, want: none},
		"a file of variables":         {scripts: `"migrate":"node --env-file=.env migrate.js"`, want: none},
		"one for production":          {scripts: `"migrate":"dotenv -e .env.production -- node migrate.js"`, want: none},
		"another program that loads":  {scripts: `"migrate":"env-cmd -f .env.production node migrate.js"`, want: none},
		"a variable in front":         {scripts: `"migrate":"PGHOST=db.example.com node migrate.js"`, want: none},
		"a second command":            {scripts: `"migrate":"node migrate.js && node migrate.js"`, want: none},
		"another script":              {scripts: `"migrate":"npm run db:apply","db:apply":"node migrate.js"`, want: none},
		"something before it":         {scripts: `"premigrate":"node migrate.js","migrate":"node migrate.js"`, want: none},
		"something after it":          {scripts: `"postmigrate":"node migrate.js","migrate":"node migrate.js"`, want: none},
		"the app itself":              {scripts: `"migrate":"node server.js"`, want: none},
		"the app without its ending":  {scripts: `"migrate":"node ./server"`, want: none},
		"what dev runs":               {scripts: `"migrate":"tsx src/migrate.ts","dev":"tsx watch src/migrate.ts"`, want: none},
		"a file that start runs too":  {scripts: `"migrate":"node migrate.js","start:prod":"node migrate.js && node server.js"`, want: none},
		"a shell file":                {`"migrate":"./migrate.sh"`, none, map[string]string{"migrate.sh": "psql\n"}},
		"a database somewhere else":   {scripts: `"migrate":"wrangler d1 migrations apply shelf --remote"`, want: none},
		"a tool no Node image has":    {scripts: `"migrate":"migrate -path migrations up"`, want: none},
		"an image of its own":         {`"migrate":"node migrate.js"`, none, map[string]string{"Dockerfile": "FROM node:22\nCOPY server.js .\nEXPOSE 3000\nCMD [\"node\",\"server.js\"]\n"}},
		"a production database named": {`"migrate":"node migrate.js"`, none, map[string]string{".env.example": "DATABASE_URL=\nPRODUCTION_DATABASE_URL=\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			body, _ := initManifest(t, project(c.scripts, c.more))
			got := none
			if m := regexp.MustCompile(`(?m)^\s+migrate: (.*)$`).FindStringSubmatch(body); m != nil {
				got = m[1]
			}
			require.Equal(t, c.want, got)
			flat := strings.ReplaceAll(body, "\n# ", " ")
			if c.want != none {
				require.Contains(t, flat, "Keep it only if it skips the migrations that ran before. `af up` runs it again on an app copy that is still up")
			} else {
				require.Contains(t, flat, "No migrate command was written")
			}
		})
	}
}
