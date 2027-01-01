package uiinspect_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
)

// Wrong answers are typed, and the version before the change may be started, only for a
// change that is known to touch the server. In doubt it does not.
func TestWhichChangesTouchTheServer(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"api/people.go": "package api\n", "app/models.py": "x = 1\n", "app/x_test.go": "package app\n",
		"README.md": "# x\n", "web/style.css": "a{}\n", "web/list.vue": "<template/>\n", "db/migrations/0002_x.sql": "alter table x add y int;\n",
		"src/server.js":            "import express from 'express';\nimport { check } from './check.js';\n",
		"src/check.js":             "import { deep } from './deep.js';\nexport const check = deep;\n",
		"src/deep.js":              "export const deep = 1;\n",
		"src/old.cjs":              "const http = require('node:http');\n",
		"src/browser.ts":           "export const x = 1;\n",
		"src/main.ts":              "import { x } from './browser';\n",
		"src/words.ts":             "// we use express delivery\nexport const y = 'pg';\n",
		"app/api/people/route.ts":  "import { valid } from '@/lib/valid';\nexport async function POST() {}\n",
		"lib/valid.ts":             "export const valid = 1;\n",
		"app/actions.ts":           "'use server';\nexport async function save() {}\n",
		"app/part.tsx":             "'use client';\nimport { act } from './acting';\nimport { onlyPage } from '../lib/page';\n",
		"app/acting.ts":            "export const act = 1;\n",
		"lib/page.ts":              "export const onlyPage = 1;\n",
		"app/page.tsx":             "import Part from './part';\nexport default function P() { return null }\n",
		"app/client-pg.tsx":        "// a note\n\"use client\";\nimport { x } from 'pg';\n",
		"app/shown.tsx":            "export const Shown = 1;\n",
		"app/api/image/route.ts":   "import { Shown } from '../../shown';\nexport async function GET() {}\n",
		"routes/people/+server.ts": "export const POST = 1;\n",
		"lib/mail.server.ts":       "export const mail = 1;\n",
	} {
		full := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o600))
	}
	routes := []coverage.Route{
		{Kind: coverage.KindAPI, Method: "POST", Pattern: "/api/people", Source: "app/api/people/route.ts"},
		{Kind: coverage.KindAPI, Method: "GET", Pattern: "/api/image", Source: "app/api/image/route.ts"},
		{Kind: coverage.KindPage, Method: "GET", Pattern: "/", Source: "app/page.tsx"},
	}
	for file, want := range map[string]bool{
		"api/people.go": true, "app/models.py": true, "db/migrations/0002_x.sql": true,
		"app/x_test.go": false, "README.md": false, "web/style.css": false, "web/list.vue": false,
		"src/server.js": true, "src/check.js": true, "src/deep.js": true, "src/old.cjs": true,
		"src/browser.ts": false, "src/words.ts": false,
		"app/api/people/route.ts": true, "lib/valid.ts": true, "app/actions.ts": true,
		"app/part.tsx": false, "app/acting.ts": false, "lib/page.ts": false, "app/page.tsx": false, "app/client-pg.tsx": false,
		"app/shown.tsx": false, "routes/people/+server.ts": true, "lib/mail.server.ts": true, "src/gone.ts": false,
	} {
		require.Equal(t, want, uiinspect.TouchesServer(root, nil, []string{file}, routes), file)
	}
	require.False(t, uiinspect.TouchesServer(root, nil, nil, routes))
	require.True(t, uiinspect.TouchesServer(root, nil, []string{"README.md", "api/people.go"}, routes))
}
