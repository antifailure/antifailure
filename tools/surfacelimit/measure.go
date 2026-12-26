package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	schemaPath = "schemas/manifest.v1.json"
	// embeddedSchemaPath is the copy the program is built with.
	embeddedSchemaPath = "engine/internal/manifest/manifest.v1.json"
	// answerWithin is how long the program may take to list its tools.
	answerWithin = time.Minute
)

// measure counts everything, and names what it counted.
func measure(root string) (map[string][]string, error) {
	blocks, required, err := schemaOf(root)
	if err != nil {
		return nil, err
	}

	everything, err := givenEverything(filepath.Join(root, mcpDir))
	if err != nil {
		return nil, err
	}

	tmp, err := os.MkdirTemp("", "surfacelimit-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	build := exec.Command("go", "build", "-o", tmp+string(filepath.Separator),
		"./engine/cmd/af", "./engine/cmd/commandtree")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("af did not build: %w\n%s", err, out)
	}
	commands, err := commandsOf(filepath.Join(tmp, "commandtree"), filepath.Join(tmp, "af"))
	if err != nil {
		return nil, err
	}
	tools, err := defaultTools(filepath.Join(tmp, "af"), tmp, setOf(everything))
	if err != nil {
		return nil, err
	}
	return map[string][]string{
		"top-level-commands":       commands,
		"default-agent-tools":      tools,
		"clients-given-every-tool": everything,
		"required-settings":        required,
		"manifest-blocks":          blocks,
	}, nil
}

func schemaOf(root string) (blocks, required []string, err error) {
	body, err := os.ReadFile(filepath.Join(root, schemaPath))
	if err != nil {
		return nil, nil, err
	}
	built, err := os.ReadFile(filepath.Join(root, embeddedSchemaPath))
	if err != nil {
		return nil, nil, err
	}
	if !bytes.Equal(body, built) {
		return nil, nil, fmt.Errorf("%s and the copy af is built with, %s, differ. Run `just generate`",
			schemaPath, embeddedSchemaPath)
	}
	return readSchema(body)
}

// readSchema names the top level blocks and every required setting. A setting
// that is required only inside an optional block counts too, because whoever
// uses the block has to write it.
func readSchema(body []byte) (blocks, required []string, err error) {
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, nil, fmt.Errorf("reading %s: %w", schemaPath, err)
	}
	properties, _ := doc["properties"].(map[string]any)
	for name := range properties {
		blocks = append(blocks, name)
	}
	var walk func(node any, at string)
	walk = func(node any, at string) {
		switch n := node.(type) {
		case map[string]any:
			for key, value := range n {
				// A setting may itself be called "required". Its value is an
				// object, so only a list is the keyword.
				if names, isList := value.([]any); isList && key == "required" {
					for _, name := range names {
						required = append(required, strings.TrimPrefix(fmt.Sprintf("%s.%v", at, name), "."))
					}
					continue
				}
				walk(value, strings.TrimPrefix(at+"."+key, "."))
			}
		case []any:
			for i, value := range n {
				walk(value, fmt.Sprintf("%s[%d]", at, i))
			}
		}
	}
	walk(doc, "")
	if len(blocks) == 0 || len(required) == 0 {
		return nil, nil, fmt.Errorf("%s has %d top level blocks and %d required settings, so its shape has changed",
			schemaPath, len(blocks), len(required))
	}
	sort.Strings(blocks)
	sort.Strings(required)
	return blocks, required, nil
}

// commandsOf reads the command tree, hidden commands included, and checks it
// against what the real program offers. A command attached anywhere else than
// in the tree would otherwise never be counted.
func commandsOf(tree, af string) ([]string, error) {
	out, err := exec.Command(tree).Output()
	if err != nil {
		return nil, fmt.Errorf("the command tree could not be printed: %w", err)
	}
	var listed []struct {
		Name   string `json:"name"`
		Hidden bool   `json:"hidden"`
	}
	if err := json.Unmarshal(out, &listed); err != nil {
		return nil, fmt.Errorf("the command tree could not be read: %w", err)
	}
	var all, visible []string
	for _, c := range listed {
		if addedByCobra(c.Name) {
			continue
		}
		all = append(all, c.Name)
		if !c.Hidden {
			visible = append(visible, c.Name)
		}
	}

	out, err = exec.Command(af, "__complete", "").Output()
	if err != nil {
		return nil, fmt.Errorf("af could not list its commands: %w", err)
	}
	var offered []string
	for _, line := range strings.Split(string(out), "\n") {
		name, _, _ := strings.Cut(line, "\t")
		if name = strings.TrimSpace(name); name != "" && !strings.HasPrefix(name, ":") && !addedByCobra(name) {
			offered = append(offered, name)
		}
	}
	sort.Strings(all)
	sort.Strings(visible)
	sort.Strings(offered)
	if len(offered) == 0 || strings.Join(visible, " ") != strings.Join(offered, " ") {
		return nil, fmt.Errorf("the command tree and the built af disagree.\n  tree: %s\n  af:   %s",
			strings.Join(visible, " "), strings.Join(offered, " "))
	}
	return all, nil
}

// addedByCobra names the two commands the library adds to every program. They
// are not ours to count, whether they are in the tree already or not.
func addedByCobra(name string) bool { return name == "help" || name == "completion" }

// newDemand says that a manifest which used to be enough is now refused.
type newDemand struct{ said string }

func (e *newDemand) Error() string {
	return "a setting became required.\n" +
		"  The smallest manifest that used to work is refused now:\n" + e.said + "\n" +
		"  Give the setting a default that works, so that nobody has to write it.\n" +
		"  If it cannot be done that way, ask " + approver + ". Do not change the manifest in this check yourself."
}

// project is one folder af mcp is started in.
type project struct{ name, manifest string }

// projects are the smallest manifests that work, one for each kind of project,
// and a folder with none.
var projects = []project{
	{"a project with a service", "version: 1\nname: small\nservices:\n  - name: web\n    port: 3000\n"},
	{"a project with only checks", "version: 1\nname: small\nchecks:\n  - name: unit\n    command: \"true\"\n"},
	{"a folder with no manifest", ""},
}

// clients are asked separately, because a server can answer each differently.
// The last two are a client nobody has heard of and one that gives no name.
var clients = []string{"claude-code", "codex-mcp-client", "Cursor", "cursor-vscode", "surfacelimit", ""}

const (
	mcpDir = "engine/internal/mcp"
	// everythingMap names the clients that get every tool in the first list.
	everythingMap = "listChangedIgnoredBy"
)

// givenEverything reads that map from the source. With no such map nobody is
// left out of the count, so renaming it makes the count go up.
func givenEverything(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) == 0 {
		return nil, fmt.Errorf("no Go files in %s", dir)
	}
	var names []string
	var broken error
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			spec, isSpec := n.(*ast.ValueSpec)
			if !isSpec || len(spec.Names) != 1 || spec.Names[0].Name != everythingMap {
				return true
			}
			var entries []ast.Expr
			if len(spec.Values) == 1 {
				if literal, isLiteral := spec.Values[0].(*ast.CompositeLit); isLiteral {
					entries = literal.Elts
				}
			}
			if len(entries) == 0 {
				broken = fmt.Errorf("%s in %s is not a map written out with its names", everythingMap, file)
			}
			for _, e := range entries {
				name := ""
				if entry, isEntry := e.(*ast.KeyValueExpr); isEntry {
					if key, isText := entry.Key.(*ast.BasicLit); isText {
						name, _ = strconv.Unquote(key.Value)
					}
				}
				if name == "" {
					broken = fmt.Errorf("%s in %s has an entry that is not a name in quotes", everythingMap, file)
				}
				names = append(names, name)
			}
			return true
		})
	}
	sort.Strings(names)
	return names, broken
}

// defaultTools returns the longest list a client is given before it has opened
// anything. The clients in except are not asked.
func defaultTools(af, tmp string, except map[string]bool) ([]string, error) {
	var longest []string
	for i, p := range projects {
		dir := filepath.Join(tmp, fmt.Sprintf("project-%d", i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		if p.manifest != "" {
			if err := os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(p.manifest), 0o600); err != nil {
				return nil, err
			}
		}
		for _, client := range clients {
			if except[client] {
				continue
			}
			names, said, err := askForTools(af, dir, client)
			if err != nil {
				if p.manifest == "" && strings.Contains(said, "AF-MAN-001") {
					// With no manifest the server says so and stops, so there
					// is no list to count.
					break
				}
				if p.manifest != "" && strings.Contains(said, "AF-MAN-002") {
					return nil, &newDemand{said: said}
				}
				return nil, fmt.Errorf("af mcp did not list its tools for %s in %s: %w\n%s", client, p.name, err, said)
			}
			if len(names) > len(longest) {
				longest = names
			}
		}
	}
	return longest, nil
}

// askForTools starts af mcp and asks for its tools, as a client does.
func askForTools(af, dir, client string) (names []string, said string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), answerWithin)
	defer cancel()
	cmd := exec.CommandContext(ctx, af, "mcp")
	cmd.Dir = dir
	// No home folder and no keys of the person running this, so that every
	// machine counts the same.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
	var log bytes.Buffer
	cmd.Stderr = &log
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, "", err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, "", err
	}
	if err := cmd.Start(); err != nil {
		return nil, "", err
	}
	names, err = converse(in, bufio.NewReader(out), client)
	_ = in.Close()
	// Everything needed has been read. Wait also makes the log complete.
	waited := cmd.Wait()
	if ctx.Err() != nil {
		err = fmt.Errorf("no answer within %s", answerWithin)
	} else if err == nil && waited != nil {
		err = fmt.Errorf("it answered and then failed: %w", waited)
	}
	return names, log.String(), err
}

func converse(in io.Writer, out *bufio.Reader, client string) ([]string, error) {
	id := 0
	call := func(method string, params, result any) error {
		id++
		if err := json.NewEncoder(in).Encode(map[string]any{
			"jsonrpc": "2.0", "id": id, "method": method, "params": params,
		}); err != nil {
			return err
		}
		for {
			line, err := out.ReadBytes('\n')
			if err != nil {
				return fmt.Errorf("waiting for the answer to %s: %w", method, err)
			}
			var reply struct {
				ID     *int            `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			if err := json.Unmarshal(line, &reply); err != nil {
				return fmt.Errorf("the answer to %s is not JSON: %w", method, err)
			}
			if reply.ID == nil || *reply.ID != id {
				continue // a notification
			}
			if reply.Result == nil {
				return fmt.Errorf("%s was refused: %s", method, reply.Error)
			}
			return json.Unmarshal(reply.Result, result)
		}
	}

	if err := call("initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": client, "version": "1"},
	}, &struct{}{}); err != nil {
		return nil, err
	}
	if err := json.NewEncoder(in).Encode(map[string]any{
		"jsonrpc": "2.0", "method": "notifications/initialized",
	}); err != nil {
		return nil, err
	}

	var names []string
	params := map[string]any{}
	for {
		var page struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := call("tools/list", params, &page); err != nil {
			return nil, err
		}
		for _, t := range page.Tools {
			names = append(names, t.Name)
		}
		if page.NextCursor == "" {
			break
		}
		if len(page.Tools) == 0 || page.NextCursor == params["cursor"] {
			return nil, errors.New("tools/list pages without end")
		}
		params["cursor"] = page.NextCursor
	}
	if len(names) == 0 {
		return nil, errors.New("tools/list answered with no tools")
	}
	sort.Strings(names)
	return names, nil
}
