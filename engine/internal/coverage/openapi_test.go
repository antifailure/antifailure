package coverage

import (
	"os"
	"path/filepath"
	"testing"
)

// TestOpenAPIFixture reads a YAML document with a parameter key that is not an
// operation, a path with a template parameter, and a broken JSON document in a
// second directory. The broken file must produce a note naming it and must not
// remove the good document's operations.
func TestOpenAPIFixture(t *testing.T) {
	inv := Enumerate(filepath.Join("testdata", "openapi"), nil, OpenAPI{})

	checkLines(t, lines(inv.Routes), []string{
		"api GET /users openapi.yaml",
		"api POST /users openapi.yaml",
		"api DELETE /users/[id] openapi.yaml",
		"api GET /users/[id] openapi.yaml",
	})
	checkNotes(t, inv.Notes, []string{"public/swagger.json could not be parsed as an OpenAPI document"})
	checkDetected(t, inv.Detected, []string{"openapi"})
}

// TestOpenAPIParseCases covers the shapes a document can take that the fixture
// does not: a path that is not an object, a path written with no value, a
// document with no paths, and a JSON document with the same operations.
func TestOpenAPIParseCases(t *testing.T) {
	tests := []struct {
		name     string
		file     string
		body     string
		want     []string
		notes    []string
		detected []string
	}{
		{
			name:     "path that is a string is a parse error, not a silent drop",
			file:     "openapi.yaml",
			body:     "paths:\n  /ok:\n    get: {}\n  /bad: not-an-object\n",
			notes:    []string{"openapi.yaml could not be parsed as an OpenAPI document; its operations are not in the inventory"},
			detected: []string{"openapi"},
		},
		{
			name:     "path written with no value is empty and skipped",
			file:     "openapi.yaml",
			body:     "paths:\n  /empty:\n  /ok:\n    trace: {}\n",
			want:     []string{"api TRACE /ok openapi.yaml"},
			detected: []string{"openapi"},
		},
		{
			name:     "document with no paths says so",
			file:     "swagger.yml",
			body:     "swagger: '2.0'\ninfo: {}\n",
			notes:    []string{"swagger.yml declares no operations under paths"},
			detected: []string{"openapi"},
		},
		{
			name:     "json document is read with the same rules",
			file:     "openapi.json",
			body:     `{"paths": {"/a/{x}": {"put": {}, "parameters": [], "summary": "s"}}}`,
			want:     []string{"api PUT /a/[x] openapi.json"},
			detected: []string{"openapi"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, tc.file), []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			inv := Enumerate(root, nil, OpenAPI{})
			checkLines(t, lines(inv.Routes), tc.want)
			checkNotes(t, inv.Notes, tc.notes)
			checkDetected(t, inv.Detected, tc.detected)
		})
	}
}

// TestOpenAPIAbsentWhenNoDocument pins that a project with no document is not
// reported as having the framework.
func TestOpenAPIAbsentWhenNoDocument(t *testing.T) {
	inv := Enumerate(t.TempDir(), nil, OpenAPI{})
	checkDetected(t, inv.Detected, nil)
	if len(inv.Routes) != 0 {
		t.Errorf("no document, no routes: got %q", lines(inv.Routes))
	}
}
