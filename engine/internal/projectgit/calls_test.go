package projectgit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// notInAProject are the files outside this package that may name git, with how
// often and why.
var notInAProject = map[string]struct {
	times int
	why   string
}{
	"engine/internal/cli/doctor.go":                  {1, "it looks whether git is installed and does not run it"},
	"engine/internal/advisories/javascript.go":       {1, "how the address of a package begins in a lockfile"},
	"engine/internal/advisories/python.go":           {5, "a key of a lockfile"},
	"engine/internal/advisories/record.go":           {1, "a kind of version range in an advisory"},
	"engine/internal/supply/python.go":               {3, "a key of a lockfile"},
	"engine/internal/build/scripttools.go":           {1, "the name of a program that a script in an image may need; nothing runs it here"},
	"engine/internal/hostshell/hostshell_windows.go": {1, "git --exec-path prints where git is and opens no repository"},

	"engine/internal/modelcall/modelcalltest/moved.go": {1, "a helper of tests, which makes its repositories in temporary folders and hands git the place of each"},
}

var (
	namesGit = regexp.MustCompile(`(?i)^(.*[/\\])?git(\.exe)?$`)
	saysGit  = regexp.MustCompile(`(?i)(^|[\s;&|(/\\])git(\.exe)?(\s|$)`)
	tsGit    = regexp.MustCompile("(?:spawn|exec|execFile|run|execa)(?:Sync|Async)?\\(\\s*['\"`]git\\b|\\$(?:\\([^()]*\\))?\\(?\\s*['\"`]git\\b|simple-git|isomorphic-git")
)

// gitNamed counts the places of a Go file that name the program git: a string
// that is its name, a command line in a call that starts a process, and a
// library that is a git of its own.
func gitNamed(t *testing.T, name string, src any) int {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
	require.NoError(t, err)
	n := 0
	text := func(e ast.Node) string {
		if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			s, _ := strconv.Unquote(lit.Value)
			return s
		}
		return ""
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch at := node.(type) {
		case *ast.ImportSpec:
			if strings.Contains(at.Path.Value, "go-git") || strings.Contains(at.Path.Value, "git2go") {
				n++
			}
			return false
		case *ast.BasicLit:
			if namesGit.MatchString(text(at)) {
				n++
			}
		case *ast.CallExpr:
			if fun, ok := at.Fun.(*ast.SelectorExpr); ok && strings.HasPrefix(fun.Sel.Name, "Command") {
				for _, arg := range at.Args {
					if s := text(arg); saysGit.MatchString(s) && !namesGit.MatchString(s) {
						n++
					}
				}
			}
		}
		return true
	})
	return n
}

// A call that goes past this package lets a folder of the project decide what
// git runs. This finds the ones that name git where they are made, and not a
// command line that is put together somewhere else.
func TestEveryGitCallGoesThroughThisPackage(t *testing.T) {
	root, err := filepath.Abs("../../..")
	require.NoError(t, err)
	read := map[string]int{}
	for _, tree := range []string{"engine", "ee", "runner/src"} {
		require.NoError(t, filepath.WalkDir(filepath.Join(root, tree), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if d.Name() == "node_modules" || d.Name() == "testdata" || d.Name() == "dist" || rel == "engine/internal/projectgit" {
					return filepath.SkipDir
				}
				return nil
			}
			found, ext := 0, filepath.Ext(path)
			switch {
			case ext == ".go" && !strings.HasSuffix(path, "_test.go"):
				found = gitNamed(t, path, nil)
			case (ext == ".ts" || ext == ".tsx" || ext == ".mjs") && !strings.Contains(rel, "/test/"):
				body, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				found = len(tsGit.FindAll(body, -1))
			default:
				return nil
			}
			read[tree+ext]++
			require.Equal(t, notInAProject[rel].times, found,
				"%s names git. Ask it through projectgit.Output, or say in notInAProject why it cannot reach a project", rel)
			return nil
		}))
	}
	require.Greater(t, read["engine.go"], 400, "the scan reads the engine")
	require.Greater(t, read["ee.go"], 10, "and ee")
	require.Greater(t, read["ee.ts"], 10)
	require.Greater(t, read["runner/src.ts"], 10)
	for file := range notInAProject {
		require.FileExists(t, filepath.Join(root, file))
	}
}

func TestTheScanSeesACallInEveryForm(t *testing.T) {
	for _, body := range []string{
		`exec.Command("git", "status")`,
		`exec.CommandContext(ctx, "git", args...)`,
		`exec.Command("/usr/bin/git")`,
		`exec.Command("git.exe")`,
		`exec.Command("sh", "-c", "cd x && git status")`,
		"exec.Command(\"sh\", \"-c\", `git -C x status`)",
		`run(dir, "git", "status")`,
		`const program = "git"`,
	} {
		require.Equal(t, 1, gitNamed(t, "x.go", "package x\nfunc f() {\n"+body+"\n}"), body)
	}
	require.Equal(t, 1, gitNamed(t, "x.go", "package x\nimport _ \"github.com/go-git/go-git/v5\""))
	require.Zero(t, gitNamed(t, "x.go", "package x\nfunc f() { exec.Command(\"sh\", \"-c\", \"echo digit .gitignore\"); say(\"git is not installed\") }"))
	require.True(t, tsGit.MatchString("spawnSync('git', ['status'])"))
	require.True(t, tsGit.MatchString("execSync(`git status`)"))
	for _, body := range []string{`execFileAsync("git", args)`, `execa("git", ["status"])`, `$("git status")`,
		"$`git status`", "$({cwd: dir})`git status`"} {
		require.True(t, tsGit.MatchString(body), body)
	}
	require.False(t, tsGit.MatchString(`$("digit"); say("git is not installed")`))
}
