package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// This test binary also plays af and commandtree. It is started through a link
// whose name says which part. A script would do as well, but Linux refuses to
// run a file that a parallel test still has open.
const playing = "playing-"

func TestMain(m *testing.M) {
	if as, isFake := strings.CutPrefix(filepath.Base(os.Args[0]), playing); isFake {
		os.Exit(fake(as, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// program returns an executable that plays one part.
func program(t *testing.T, as string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), playing+as)
	if err := os.Symlink(self, p); err != nil {
		t.Fatal(err)
	}
	return p
}

func fake(as string, args []string) int {
	switch as {
	case "tree":
		fmt.Println(`[{"name":"up","hidden":false},{"name":"old","hidden":true},{"name":"down","hidden":false},{"name":"help","hidden":false}]`)
		return 0
	case "tree-short":
		fmt.Println(`[{"name":"up","hidden":false},{"name":"old","hidden":true}]`)
		return 0
	}
	if len(args) > 0 && args[0] == "__complete" {
		fmt.Print("completion\tx\ndown\tRemove it\nhelp\tx\nup\tCreate it\n:4\n")
		return 0
	}
	body, _ := os.ReadFile("antifailure.yaml")
	if len(body) == 0 && as != "bare" {
		fmt.Fprintln(os.Stderr, "AF-MAN-001 No antifailure.yaml was found")
		return 3
	}
	if as == "refuses" || (as == "refuses-services" && strings.Contains(string(body), "services")) {
		fmt.Fprintln(os.Stderr, "AF-MAN-002 region: is needed")
		return 3
	}
	if as == "dies" {
		return 7
	}
	in := bufio.NewReader(os.Stdin)
	client := ""
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			if as == "fails-late" {
				return 1
			}
			return 0
		}
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Cursor     string `json:"cursor"`
				ClientInfo struct {
					Name string `json:"name"`
				} `json:"clientInfo"`
			} `json:"params"`
		}
		_ = json.Unmarshal(line, &req)
		if req.Method == "initialize" {
			client = req.Params.ClientInfo.Name
		}
		if req.ID == 0 {
			fmt.Println(`{"jsonrpc":"2.0","method":"notifications/message"}`)
			continue
		}
		tools, next := `{"name":"b"},{"name":"a"}`, ""
		switch {
		case as == "garbage":
			fmt.Println("hello")
			continue
		case as == "empty":
			tools = ""
		case as == "endless":
			next = "again"
		case as == "pages" && req.Params.Cursor == "":
			next = "two"
		case as == "pages":
			tools = `{"name":"c"}`
		case as == "one-client" && client == "codex-mcp-client", as == "bare" && len(body) == 0:
			tools += `,{"name":"c"}`
		}
		fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{"tools":[%s],"nextCursor":%q}}`+"\n", req.ID, tools, next)
	}
}

func TestTheToolListIsReadFromTheServer(t *testing.T) {
	t.Parallel()
	for as, want := range map[string][]string{
		"plain": {"a", "b"},
		// A second page, a longer list for one client, and a longer list
		// where there is no manifest are each a way to serve more.
		"pages":      {"a", "b", "c"},
		"one-client": {"a", "b", "c"},
		"bare":       {"a", "b", "c"},
	} {
		got, err := defaultTools(program(t, as), t.TempDir(), nil)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, %v and want %v", as, got, err, want)
		}
	}
	for as, want := range map[string]string{
		"dies":       "did not list its tools",
		"garbage":    "not JSON",
		"empty":      "no tools",
		"endless":    "without end",
		"fails-late": "answered and then failed",
	} {
		got, err := defaultTools(program(t, as), t.TempDir(), nil)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, %v and want an error with %q", as, got, err, want)
		}
	}
}

func TestAManifestThatStopsWorkingIsANewRequiredSetting(t *testing.T) {
	t.Parallel()
	for _, as := range []string{"refuses", "refuses-services"} {
		_, err := defaultTools(program(t, as), t.TempDir(), nil)
		var demanded *newDemand
		if !errors.As(err, &demanded) || !strings.Contains(err.Error(), "region: is needed") {
			t.Errorf("%s: got %v", as, err)
		}
	}
}

func TestCommandsAreCountedWithTheHiddenOnes(t *testing.T) {
	t.Parallel()
	got, err := commandsOf(program(t, "tree"), program(t, "plain"))
	if want := []string{"down", "old", "up"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, %v and want %v", got, err, want)
	}
	// af offers down and the tree does not have it.
	_, err = commandsOf(program(t, "tree-short"), program(t, "plain"))
	if err == nil || !strings.Contains(err.Error(), "disagree") {
		t.Fatalf("a command outside the tree went unseen: %v", err)
	}
}

func TestTheSchemaIsCounted(t *testing.T) {
	t.Parallel()
	blocks, required, err := readSchema([]byte(`{
		"required": ["name"],
		"properties": {"name": {}, "required": {"type": "boolean"}, "web": {"anyOf": [{"required": ["port"]}]}},
		"$defs": {"rule": {"required": ["host", "mode"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"name", "required", "web"}; !reflect.DeepEqual(blocks, want) {
		t.Errorf("blocks %v, want %v", blocks, want)
	}
	want := []string{"$defs.rule.host", "$defs.rule.mode", "name", "properties.web.anyOf[0].port"}
	if !reflect.DeepEqual(required, want) {
		t.Errorf("required %v, want %v", required, want)
	}
	for _, body := range []string{`{`, `{}`, `{"properties": {"a": {}}}`, `{"required": ["a"]}`} {
		if _, _, err := readSchema([]byte(body)); err == nil {
			t.Errorf("%s was counted", body)
		}
	}
}

func rows(commands int, approved, date, reason string) string {
	out := fmt.Sprintf("# words\n\ntop-level-commands\t%d\t%s\t%s\t%s\n", commands, date, approved, reason)
	for _, k := range kinds[1:] {
		out += k.key + "\t1\t2026-12-22\tVir\tThe first count, taken from main.\n"
	}
	return out
}

const (
	firstReason = "The first count, taken from main."
	newReason   = "Vir said yes to af frob in the chat."
)

func mustParse(t *testing.T, body string) map[string]limit {
	t.Helper()
	l, err := parseLimits(body)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestALimitFileThatSaysTooLittleIsRefused(t *testing.T) {
	t.Parallel()
	good := rows(2, "Vir", "2026-12-22", firstReason)
	mustParse(t, good)
	for name, body := range map[string]string{
		"approved by \"claude\"": rows(2, "claude", "2026-12-22", firstReason),
		"has the date":           rows(2, "Vir", "today", firstReason),
		"too short":              rows(2, "Vir", "2026-12-22", "because"),
		"not a count":            strings.Replace(good, "\t2\t", "\tmany\t", 1),
		"needs 5":                strings.Replace(good, "\tVir", "", 1),
		"does not count":         strings.Replace(good, "manifest-blocks", "blocks", 1),
		"second time":            good + strings.Split(good, "\n")[2] + "\n",
		"has no limit for":       strings.Replace(good, "manifest-blocks", "# manifest-blocks", 1),
	} {
		if _, err := parseLimits(body); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestARaisedLimitIsAnnouncedAndNeedsItsOwnApproval(t *testing.T) {
	t.Parallel()
	before := mustParse(t, rows(2, "Vir", "2026-12-22", firstReason))
	for _, tc := range []struct {
		name             string
		now              string
		raised, refusals int
	}{
		{"the same", rows(2, "Vir", "2026-12-22", firstReason), 0, 0},
		{"lower", rows(1, "Vir", "2026-12-22", firstReason), 0, 0},
		{"higher with a new approval", rows(3, "Vir", "2026-12-23", newReason), 1, 0},
		{"higher on the old reason", rows(3, "Vir", "2026-12-23", firstReason), 1, 1},
		{"higher on an older date", rows(3, "Vir", "2026-12-21", newReason), 1, 1},
	} {
		raised, refused := raises(before, mustParse(t, tc.now))
		if len(raised) != tc.raised || len(refused) != tc.refusals {
			t.Errorf("%s: raised %v, refused %v", tc.name, raised, refused)
		}
	}
	if raised, refused := raises(nil, before); len(raised)+len(refused) != 0 {
		t.Errorf("the first limits are not a raise: %v %v", raised, refused)
	}
}

// Each kind is one over and one under, alone, so that no kind is counted and
// then never compared.
func TestEachKindIsHeldToItsOwnLimit(t *testing.T) {
	t.Parallel()
	limits := mustParse(t, rows(1, "Vir", "2026-12-22", firstReason))
	counts := func() map[string][]string {
		out := map[string][]string{}
		for _, k := range kinds {
			out[k.key] = []string{"up"}
		}
		return out
	}
	if got := compare(limits, counts(), baseTree{}); len(got) != 0 {
		t.Fatalf("the clean tree failed: %v", got)
	}
	for _, k := range kinds {
		over := counts()
		over[k.key] = []string{"frob", "up"}
		got := compare(limits, over, baseTree{})
		if len(got) != 1 {
			t.Fatalf("%s: one more gave %v", k.key, got)
		}
		for _, want := range []string{"there are 2 " + k.name + " and the limit is 1", "frob", "ask Vir", "Do not raise it yourself"} {
			if !strings.Contains(got[0], want) {
				t.Errorf("%s: %q does not say %q", k.key, got[0], want)
			}
		}
		if (k.key == "top-level-commands" || k.key == "default-agent-tools") && !strings.Contains(got[0], "inside `af test`") {
			t.Errorf("%s: %q does not say where it belongs", k.key, got[0])
		}

		under := counts()
		under[k.key] = nil
		if got := compare(limits, under, baseTree{}); len(got) != 1 || !strings.Contains(got[0], "Lower the limit to 0") {
			t.Errorf("%s: one fewer gave %v", k.key, got)
		}
	}
}

func TestAFailureNamesWhatIsNew(t *testing.T) {
	t.Parallel()
	base := baseTree{
		names: map[string]map[string]bool{"manifest-blocks": setOf([]string{"load"})},
		pages: map[string]string{"top-level-commands": "## af up\n\nRuns frob."},
	}
	if got := base.missing("manifest-blocks", []string{"frob", "load"}); !reflect.DeepEqual(got, []string{"frob"}) {
		t.Errorf("blocks: %v", got)
	}
	if got := base.missing("top-level-commands", []string{"frob", "up"}); !reflect.DeepEqual(got, []string{"frob"}) {
		t.Errorf("commands: %v", got)
	}
	if got := base.missing("default-agent-tools", []string{"frob"}); got != nil {
		t.Errorf("with no page to compare, nothing can be called new: %v", got)
	}
}

// repository makes a real one, so that the raise is read from real history.
func repository(t *testing.T) (root string, commit func(limits string)) {
	t.Helper()
	root = t.TempDir()
	do := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com",
			"-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	do("init", "-q", "-b", "main")
	if err := os.MkdirAll(filepath.Join(root, "tools", "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root, func(limits string) {
		if err := os.WriteFile(filepath.Join(root, limitsPath), []byte(limits), 0o600); err != nil {
			t.Fatal(err)
		}
		do("add", "-A")
		do("commit", "-q", "--allow-empty", "-m", "x")
	}
}

func TestTheBaseIsReadFromHistory(t *testing.T) {
	t.Parallel()
	root, commit := repository(t)
	commit(rows(2, "Vir", "2026-12-22", firstReason))
	if _, err := readBase(root, "main"); err == nil {
		t.Error("with one commit there is nothing to compare with, and that was not said")
	}
	commit(rows(3, "Vir", "2026-12-23", newReason))

	// On main itself the commit before is the base.
	base, err := readBase(root, "main")
	if err != nil || base.limits["top-level-commands"].max != 2 {
		t.Errorf("on main: %+v, %v", base.limits, err)
	}
	// On a branch it is where the branch left main.
	if _, err := git(root, "checkout", "-q", "-b", "work"); err != nil {
		t.Fatal(err)
	}
	commit(rows(4, "Vir", "2026-12-24", newReason+" Again."))
	commit(rows(4, "Vir", "2026-12-24", newReason+" Again."))
	base, err = readBase(root, "main")
	if err != nil || base.limits["top-level-commands"].max != 3 {
		t.Errorf("on a branch: %+v, %v", base.limits, err)
	}
	if _, err := readBase(root, "origin/main"); err == nil || !strings.Contains(err.Error(), "whether a limit was raised") {
		t.Errorf("a branch that is not there: %v", err)
	}
}

func TestATreeThatCannotBeReadIsNotAPass(t *testing.T) {
	t.Parallel()
	root, commit := repository(t)
	commit(rows(2, "Vir", "2026-12-22", firstReason))
	commit(rows(2, "Vir", "2026-12-22", firstReason))
	var said strings.Builder
	// There is no schema and no program in this tree.
	if code := run(root, "main", false, false, io.Discard, &said); code != 2 {
		t.Errorf("exit %d", code)
	}
	if !strings.Contains(said.String(), "could not count, so nothing was checked") {
		t.Errorf("it said %q", said.String())
	}
}

func TestAClientGivenEveryToolIsCountedOnItsOwn(t *testing.T) {
	t.Parallel()
	got, err := defaultTools(program(t, "one-client"), t.TempDir(), setOf([]string{"codex-mcp-client"}))
	if want := []string{"a", "b"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, %v and want %v", got, err, want)
	}

	read := func(source string) ([]string, error) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "catalog.go"), []byte("package mcp\n\n"+source), 0o600); err != nil {
			t.Fatal(err)
		}
		return givenEverything(dir)
	}
	for source, want := range map[string][]string{
		`var listChangedIgnoredBy = map[string]bool{"z": true, "codex": true}`: {"codex", "z"},
		`var other = map[string]bool{"codex": true}`:                           nil,
	} {
		if got, err := read(source); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, %v", source, got, err)
		}
	}
	for _, source := range []string{
		`var listChangedIgnoredBy = load()`,
		`var listChangedIgnoredBy = map[string]bool{name: true}`,
		`var listChangedIgnoredBy = {`,
	} {
		if got, err := read(source); err == nil {
			t.Errorf("%s was read as %v", source, got)
		}
	}
	if _, err := givenEverything(t.TempDir()); err == nil {
		t.Error("an empty folder was read")
	}
}
