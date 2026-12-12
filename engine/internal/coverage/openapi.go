package coverage

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// OpenAPI finds the operations an OpenAPI or Swagger document declares.
//
// The document is looked for as openapi or swagger, in YAML or JSON, at the
// project root and in docs/, api/ and public/. Every operation under paths is a
// route: one per path and HTTP method, with its method upper-cased. A path
// parameter written {id} is kept as [id], so the same matcher serves a file
// tree and a specification.
//
// A document that cannot be read or parsed is a note and contributes nothing.
// The file is still reported as found, because the framework is present, and
// the note names it so the reader knows which operations are missing.
type OpenAPI struct{}

// Name is the detector's name in inventories and notes.
func (OpenAPI) Name() string { return "openapi" }

// openAPIDirs are the directories, relative to the root, a document may sit in.
var openAPIDirs = []string{"", "docs", "api", "public"}

// openAPINames are the file names a document may have.
var openAPINames = []string{"openapi.yaml", "openapi.yml", "openapi.json", "swagger.yaml", "swagger.yml", "swagger.json"}

// openAPIMethods are the operation keys an OpenAPI path item may carry. Other
// keys, such as parameters, summary and $ref, are not operations.
var openAPIMethods = map[string]bool{
	"get": true, "put": true, "post": true, "delete": true,
	"options": true, "head": true, "patch": true, "trace": true,
}

// reTemplateParam matches an OpenAPI path parameter such as {id}.
var reTemplateParam = regexp.MustCompile(`\{([^{}/]+)\}`)

// operation is one method on one path, before it becomes a Route.
type operation struct {
	path   string
	method string
}

// Detect reads every OpenAPI document it finds, in a stable order.
func (OpenAPI) Detect(root string) ([]Route, []string, bool, error) {
	var files []string
	for _, d := range openAPIDirs {
		for _, n := range openAPINames {
			p := filepath.Join(root, d, n)
			if fileExists(p) {
				files = append(files, p)
			}
		}
	}
	var routes []Route
	var notes []string
	for _, f := range files {
		src := relSlash(root, f)
		ops, err := readOpenAPI(root, f)
		if err != nil {
			if errors.Is(err, errUnparsed) {
				notes = append(notes, src+" could not be parsed as an OpenAPI document; its operations are not in the inventory")
			} else {
				notes = append(notes, readFailed(root, f)+"; its operations are not in the inventory")
			}
			continue
		}
		if len(ops) == 0 {
			notes = append(notes, fmt.Sprintf("%s declares no operations under paths", src))
		}
		if len(ops) > maxOperations {
			ops = ops[:maxOperations]
			notes = append(notes, fmt.Sprintf("%s declares more than %d operations; the rest are not in the inventory", src, maxOperations))
		}
		for _, op := range ops {
			routes = append(routes, Route{
				Kind:      KindAPI,
				Method:    op.method,
				Pattern:   op.path,
				Source:    src,
				Framework: OpenAPI{}.Name(),
			})
		}
	}
	return routes, notes, len(files) > 0, nil
}

// errUnparsed marks a document that was read but is not a document this reader
// can take. Its text is never put in a note.
var errUnparsed = errors.New("unparsed")

// readOpenAPI parses one document. A .json file is read as JSON and anything
// else as YAML, which is a superset of JSON for the shapes OpenAPI uses. The
// file is read through readProjectFile, so a symlink out of the project or a
// document over the cap is refused before any of it is parsed. A parse failure
// is returned as errUnparsed, which drops the parser's own message.
func readOpenAPI(root, path string) ([]operation, error) {
	data, err := readProjectFile(root, path, maxDocumentBytes)
	if err != nil {
		return nil, err
	}
	var ops []operation
	if strings.EqualFold(filepath.Ext(path), ".json") {
		ops, err = parseOpenAPIJSON(data)
	} else {
		ops, err = parseOpenAPIYAML(data)
	}
	if err != nil {
		return nil, errUnparsed
	}
	return ops, nil
}

// parseOpenAPIYAML reads the operations of a YAML document. A path whose item
// is not a mapping is an error rather than being dropped silently, because that
// is a document the reader ought to know about. A path written with no value is
// empty, and is skipped.
func parseOpenAPIYAML(data []byte) ([]operation, error) {
	var doc struct {
		Paths map[string]yaml.Node `yaml:"paths"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(doc.Paths))
	for p := range doc.Paths {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var ops []operation
	for _, p := range paths {
		item := doc.Paths[p]
		if item.Kind == yaml.ScalarNode && item.Tag == "!!null" {
			continue
		}
		if item.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("path %s is not an object of operations", p)
		}
		for i := 0; i+1 < len(item.Content); i += 2 {
			m := strings.ToLower(item.Content[i].Value)
			if openAPIMethods[m] {
				ops = append(ops, operation{path: openAPIPattern(p), method: strings.ToUpper(m)})
			}
		}
	}
	return ops, nil
}

// parseOpenAPIJSON reads the operations of a JSON document, with the same rules
// as the YAML reader.
func parseOpenAPIJSON(data []byte) ([]operation, error) {
	var doc struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(doc.Paths))
	for p := range doc.Paths {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var ops []operation
	for _, p := range paths {
		var item map[string]json.RawMessage
		if err := json.Unmarshal(doc.Paths[p], &item); err != nil {
			return nil, fmt.Errorf("path %s is not an object of operations: %w", p, err)
		}
		for key := range item {
			m := strings.ToLower(key)
			if openAPIMethods[m] {
				ops = append(ops, operation{path: openAPIPattern(p), method: strings.ToUpper(m)})
			}
		}
	}
	return ops, nil
}

// openAPIPattern converts an OpenAPI path into the Pattern form: {id} becomes
// [id], and the result is canonical.
func openAPIPattern(p string) string {
	return canonicalPath(reTemplateParam.ReplaceAllStringFunc(p, func(m string) string {
		return "[" + templateName(m[1:len(m)-1]) + "]"
	}))
}

// reUnsafeName matches a run of the characters that give a dynamic segment
// meaning as a route: brackets, a dot and a slash. A catch-all is written with
// dots inside brackets, so a parameter name that carries them could be read as
// one. Each run becomes a single underscore.
var reUnsafeName = regexp.MustCompile(`[\[\]./]+`)

// templateName is an OpenAPI parameter name made safe to sit between brackets.
// {...rest} becomes _rest, so it is one dynamic segment and never a catch-all.
func templateName(name string) string {
	return reUnsafeName.ReplaceAllString(name, "_")
}
