package detect_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCreateBeforeMigrate(t *testing.T) {
	for _, tc := range []struct{ file, body, cmd string }{
		{"bin/docker-entrypoint", "create_db() {\n  exec /app/manage.py database create_tables\n}\n", "/app/manage.py database create_tables"},
		{"Makefile", "create-db:\n\tpython manage.py database create_tables\n", "python manage.py database create_tables"},
		{"README.md", "docker compose run --rm web python manage.py create_db\n", "python manage.py create_db"},
		{"compose.yaml", "services:\n  web:\n    build: .\n    command: ['sh','-c','python manage.py create-tables && python manage.py db upgrade && serve']", "python manage.py create-tables"},
		{"README.md", "Do not run python manage.py create_db here.", ""},
		{"README.md", "python manage.py create_db --password canary", ""},
		{"README.md", "python manage.py create_db\npython manage.py database create_tables", ""},
		{"README.md", "npx prisma db push", ""},
	} {
		files := map[string]string{"Dockerfile": "FROM python\nCOPY . /app\nEXPOSE 8000\nCMD serve", "manage.py": "# manager", "migrations/alembic.ini": "[alembic]", "migrations/env.py": `current_app.extensions["migrate"]`, tc.file: tc.body}
		res := run(t, "web", files)
		s := res.Draft.Services[0]
		require.Equal(t, "python manage.py db upgrade", s.Migrate)
		require.Equal(t, tc.cmd, s.CreateIfEmpty, tc.body)
		if tc.file == "compose.yaml" {
			require.Equal(t, []string{"sh", "-c", "serve"}, s.Args)
		}
	}
}

func TestOtherCreateTools(t *testing.T) {
	for _, tc := range []struct{ file, body, cmd string }{
		{"Gemfile", "gem 'rails'", "bin/rails db:schema:load"},
		{"Gemfile", "gem 'rails'", "bundle exec rake db:setup"},
		{"prisma/schema.prisma", "datasource db {}", "npx prisma db push"},
	} {
		files := map[string]string{"Dockerfile": "FROM alpine\nCOPY . .\nEXPOSE 8000\nCMD serve", tc.file: tc.body, "README.md": tc.cmd}
		require.Equal(t, tc.cmd, run(t, "portal", files).Draft.Services[0].CreateIfEmpty)
	}
}

func TestComposeCreateIsNotTheServer(t *testing.T) {
	for _, cmd := range []string{"create_db", "python manage.py database create_tables"} {
		files := map[string]string{
			"compose.yaml": "services:\n  portal:\n    build: .\n    command: " + cmd + "\n",
			"Dockerfile":   "FROM python\nCOPY . /app\nEXPOSE 8000\nCMD serve",
			"manage.py":    "# manager", "migrations/alembic.ini": "[alembic]",
			"migrations/env.py":     `current_app.extensions["migrate"]`,
			"bin/docker-entrypoint": "create_db() {\n exec python manage.py database create_tables\n}\n",
		}
		s := run(t, "portal", files).Draft.Services[0]
		require.Equal(t, "python manage.py database create_tables", s.CreateIfEmpty)
		require.Empty(t, s.Args)
		require.Empty(t, s.Command)
	}
}
