package migratetools_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/migratetools"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func tree(files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for name, body := range files {
		m[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return m
}

const nodeApp = `{"name":"app","dependencies":{"next":"15.0.0"}}`

func binaries(gaps []migratetools.Gap) []string {
	var out []string
	for _, g := range gaps {
		out = append(out, g.Binary)
	}
	return out
}

func TestCheck(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files map[string]string
		svc   schema.Service
		want  []string
	}{
		{
			name:  "the supabase CLI on a generated Node image is a gap",
			files: map[string]string{"package.json": nodeApp},
			svc:   schema.Service{Name: "web", Migrate: "supabase db push"},
			want:  []string{"supabase"},
		},
		{
			name: "the same CLI listed as a devDependency is available",
			files: map[string]string{
				"package.json": `{"devDependencies":{"supabase":"2.0.0"}}`,
			},
			svc: schema.Service{Name: "web", Migrate: "supabase db push"},
		},
		{
			name: "the supabase package does not bring psql with it",
			files: map[string]string{
				"package.json": `{"devDependencies":{"supabase":"2.0.0"}}`,
			},
			svc:  schema.Service{Name: "web", Migrate: "psql -f x.sql"},
			want: []string{"psql"},
		},
		{
			name: "the service's own package.json decides, not the root's",
			files: map[string]string{
				"package.json":          `{"devDependencies":{"supabase":"2.0.0"}}`,
				"apps/web/package.json": nodeApp,
			},
			svc:  schema.Service{Name: "web", Path: "apps/web", Migrate: "supabase db push"},
			want: []string{"supabase"},
		},
		{
			name: "a dependency in the service directory counts",
			files: map[string]string{
				"apps/web/package.json": `{"dependencies":{"supabase":"2.0.0"}}`,
			},
			svc: schema.Service{Name: "web", Path: "apps/web", Migrate: "supabase db push"},
		},
		{
			name: "psql with a Dockerfile that installs postgresql-client is available",
			files: map[string]string{
				"Dockerfile": "FROM node:22\nRUN apt-get install -y postgresql-client\n",
			},
			svc: schema.Service{Name: "web", Migrate: "psql $DATABASE_URL -f x.sql"},
		},
		{
			name: "psql with a Dockerfile that does not is a gap",
			files: map[string]string{
				"Dockerfile": "FROM node:22\nRUN npm ci\n",
			},
			svc:  schema.Service{Name: "web", Migrate: "psql $DATABASE_URL -f x.sql"},
			want: []string{"psql"},
		},
		{
			name: "a postgres base image carries psql",
			files: map[string]string{
				"Dockerfile": "FROM postgres:17\n",
			},
			svc: schema.Service{Name: "web", Migrate: "psql -f x.sql"},
		},
		{
			name: "a root Dockerfile does not serve a service in a subdirectory",
			files: map[string]string{
				"Dockerfile":  "FROM node:22\nRUN apt-get install -y postgresql-client\n",
				"api/main.py": "",
				"api/Pipfile": "",
			},
			svc:  schema.Service{Name: "api", Path: "api", Migrate: "psql -f x.sql"},
			want: []string{"psql"},
		},
		{
			name: "the service's own Dockerfile does",
			files: map[string]string{
				"api/Dockerfile": "FROM python:3.12\nRUN apt-get install -y postgresql-client\n",
			},
			svc: schema.Service{Name: "api", Path: "api", Migrate: "psql -f x.sql"},
		},
		{
			name:  "a prebuilt image cannot be inspected",
			files: map[string]string{},
			svc: schema.Service{Name: "web", Migrate: "psql -f x.sql",
				Build: &schema.Build{Strategy: schema.BuildImage, Image: "ghcr.io/x/y:1"}},
		},
		{
			name:  "an unreadable Dockerfile is not a gap",
			files: map[string]string{},
			svc: schema.Service{Name: "web", Migrate: "psql -f x.sql",
				Build: &schema.Build{Dockerfile: "missing/Dockerfile"}},
		},
		{
			name:  "npx prisma needs nothing from the image",
			files: map[string]string{"package.json": nodeApp},
			svc:   schema.Service{Name: "web", Migrate: "npx prisma migrate deploy"},
		},
		{
			name:  "one gap per binary across a compound command",
			files: map[string]string{"package.json": nodeApp},
			svc:   schema.Service{Name: "web", Migrate: "cd db && psql -f x.sql && psql -f y.sql | cat"},
			want:  []string{"psql"},
		},
		{
			name:  "two different missing binaries, in order",
			files: map[string]string{"package.json": nodeApp},
			svc:   schema.Service{Name: "web", Migrate: "pg_isready; psql -f x.sql"},
			want:  []string{"pg_isready", "psql"},
		},
		{
			name:  "a variable prefix and exec do not hide the program",
			files: map[string]string{"package.json": nodeApp},
			svc:   schema.Service{Name: "web", Migrate: "PGSSLMODE=require exec psql -f x.sql"},
			want:  []string{"psql"},
		},
		{
			name:  "a script path is the project's own",
			files: map[string]string{"package.json": nodeApp},
			svc:   schema.Service{Name: "web", Migrate: "./scripts/psql-wrapper.sh"},
		},
		{
			name:  "a Python image is described as one",
			files: map[string]string{"requirements.txt": "flask\n"},
			svc:   schema.Service{Name: "api", Migrate: "psql -f x.sql"},
			want:  []string{"psql"},
		},
		{
			name:  "no migrate command, no gap",
			files: map[string]string{"package.json": nodeApp},
			svc:   schema.Service{Name: "web"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, c.want, binaries(migratetools.Check(tree(c.files), c.svc)))
		})
	}
}

func TestCheck_DescribesTheImage(t *testing.T) {
	t.Parallel()
	node := migratetools.Check(tree(map[string]string{"package.json": nodeApp}),
		schema.Service{Name: "web", Migrate: "psql -f x.sql"})
	require.Len(t, node, 1)
	require.Equal(t, "web", node[0].Service)
	require.Equal(t, "psql -f x.sql", node[0].Command)
	require.Equal(t, "the Node image af generates from package.json", node[0].Image)

	py := migratetools.Check(tree(map[string]string{"requirements.txt": "x"}),
		schema.Service{Name: "api", Migrate: "psql -f x.sql"})
	require.Equal(t, "the Python image af generates", py[0].Image)

	bare := migratetools.Check(tree(map[string]string{"main.go": ""}),
		schema.Service{Name: "api", Migrate: "psql -f x.sql"})
	require.Equal(t, "the image af generates", bare[0].Image)

	docker := migratetools.Check(tree(map[string]string{"Dockerfile": "FROM node\n"}),
		schema.Service{Name: "web", Migrate: "psql -f x.sql"})
	require.Equal(t, "the image built from Dockerfile", docker[0].Image)
}
