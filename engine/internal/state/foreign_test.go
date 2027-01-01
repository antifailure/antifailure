package state

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com",
		"-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always"}, args...)...).CombinedOutput()
	require.NoError(t, err, string(out))
}

func write(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
}

func project(t *testing.T) (root, dir string) {
	t.Helper()
	root = t.TempDir()
	git(t, root, "init", "-q")
	return root, filepath.Join(root, DirName)
}

func refusal(t *testing.T, dir, says string) string {
	t.Helper()
	before, _ := os.ReadDir(dir)
	db, err := Open(context.Background(), dir)
	if err == nil {
		_ = db.Close()
		t.Fatalf("a store that came with the repository was opened, and should say %q", says)
	}
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	require.Equal(t, aferrors.AFRUN056, coded.Entry.Code)
	require.Contains(t, err.Error(), says)
	after, _ := os.ReadDir(dir)
	require.Equal(t, len(before), len(after), "a refusal changes nothing")
	return coded.Fields["next"]
}

func TestOpen_AStoreThatAfMadeIsOpenedAgain(t *testing.T) {
	root, dir := project(t)
	write(t, filepath.Join(root, "app.js"))
	// A file af does not believe may be in the repository.
	write(t, filepath.Join(dir, "traffic.json"))
	git(t, root, "add", "-Af")
	git(t, root, "commit", "-qm", "x")
	for range 2 {
		db, err := Open(context.Background(), dir)
		require.NoError(t, err)
		require.NoError(t, db.Close())
	}
}

func TestOpen_EachFileOfOursThatGitTracksIsRefused(t *testing.T) {
	for _, name := range []string{"state.db", "state.db-wal", "state.db-shm", "state.db-journal",
		"shop.lock", "minted-shop.json", "spool/1.ndjson", "logs/a", "replay/scenarios/a.json", "cron.key", "generated.env", "model-verified.json"} {
		t.Run(name, func(t *testing.T) {
			root, dir := project(t)
			write(t, filepath.Join(dir, filepath.FromSlash(name)))
			git(t, root, "add", "-Af") // in the index is enough
			next := refusal(t, dir, "it is part of the repository")
			first, _, _ := strings.Cut(name, "/")
			require.Contains(t, next, "git rm -r -f -- '.antifailure/"+first+"'")
			// The command it gives works, and the next open is a new store.
			git(t, root, "rm", "-r", "-f", "-q", "--", ".antifailure/"+first)
			db, err := Open(context.Background(), dir)
			require.NoError(t, err)
			require.NoError(t, db.Close())
		})
	}
}

// aDiskThatFolds makes this disk open one spelling for another, as a Mac's or a
// Windows disk does. On such a disk it changes nothing.
func aDiskThatFolds(t *testing.T) {
	t.Helper()
	fold := func(name string) string { return strings.ToLower(strings.ReplaceAll(name, "\ufb06", "st")) }
	real := lstat
	t.Cleanup(func() { lstat = real })
	lstat = func(path string) (os.FileInfo, error) {
		info, err := real(path)
		if err == nil {
			return info, nil
		}
		entries, _ := os.ReadDir(filepath.Dir(path))
		for _, e := range entries {
			if fold(e.Name()) == fold(filepath.Base(path)) {
				return real(filepath.Join(filepath.Dir(path), e.Name()))
			}
		}
		// The folder itself may be the one that is spelled another way.
		if up := filepath.Dir(path); fold(filepath.Base(up)) == DirName && filepath.Base(up) != DirName {
			return lstat(filepath.Join(filepath.Dir(up), DirName, filepath.Base(path)))
		}
		return nil, err
	}
}

func TestOpen_ANameThatTheDiskOpensForOursIsRefused(t *testing.T) {
	aDiskThatFolds(t)
	for _, name := range []string{"STATE.DB", "\ufb06ate.db", "Spool"} {
		_, dir := project(t)
		write(t, filepath.Join(dir, name))
		refusal(t, dir, "its name on disk is not the one af writes")
	}
	root, dir := project(t)
	write(t, filepath.Join(root, ".AntiFailure", "x"))
	refusal(t, dir, "its name on disk is not the one af writes")

	_, dir = project(t)
	write(t, filepath.Join(dir, "Minted-shop.json"))
	require.ErrorContains(t, CheckOwn(context.Background(), dir, "minted-shop.json"), "its name on disk")
}

// A checkout writes into a file that is already there and keeps its name, so the
// disk shows ours while git tracks another spelling.
func TestOpen_AnotherSpellingInGitIsRefusedWhenItIsTheSameFile(t *testing.T) {
	aDiskThatFolds(t)
	for _, spelled := range []string{".antifailure/STATE.DB", ".antifailure/\ufb06ate.db", ".AntiFailure/state.db",
		"app/.antifailure/STATE.DB", "app/.AntiFailure/state.db"} {
		root, dir := project(t)
		if strings.HasPrefix(spelled, "app/") {
			dir = filepath.Join(root, "app", DirName)
		}
		write(t, filepath.Join(dir, FileName))
		blob, err := exec.Command("git", "-C", root, "hash-object", "-w", filepath.Join(dir, FileName)).Output()
		require.NoError(t, err)
		git(t, root, "update-index", "--add", "--cacheinfo", "100644,"+strings.TrimSpace(string(blob))+","+spelled)
		require.Contains(t, refusal(t, dir, "it is part of the repository"), "'"+spelled+"'")
	}
}

func TestOpen_AProjectReachedThroughALinkIsInItsRepository(t *testing.T) {
	root, _ := project(t)
	write(t, filepath.Join(root, "app", DirName, FileName))
	git(t, root, "add", "-Af")
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(filepath.Join(root, "app"), link))
	refusal(t, filepath.Join(link, DirName), "it is part of the repository")
}

// Every name that the engine writes in the state directory is in one of the two
// lists. A new one has to be put in one of them on purpose.
func TestEveryNameWrittenInTheStateDirectoryIsKnown(t *testing.T) {
	type use struct{ name, at string }
	var uses []use
	constants := map[string]string{}
	var files []*ast.File
	fset := token.NewFileSet()
	trees, seen := []string{".."}, []string{"README.md"}
	// The community edition is built without ee/. Where the folder is, it counts.
	require.FileExists(t, "../../../engine/go.mod", "this test looks from the wrong folder")
	if _, err := os.Stat("../../../ee"); !os.IsNotExist(err) {
		trees, seen = append(trees, "../../../ee/engine"), append(seen, "ecs-containment-evidence.json")
	}
	for _, tree := range trees {
		require.NoError(t, filepath.WalkDir(tree, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			files = append(files, file)
			return err
		}))
	}
	text := func(e ast.Expr) string {
		if lit, ok := e.(*ast.BasicLit); ok {
			s, _ := strconv.Unquote(lit.Value)
			return s
		}
		if sel, ok := e.(*ast.SelectorExpr); ok {
			e = sel.Sel
		}
		if id, ok := e.(*ast.Ident); ok {
			return constants[id.Name]
		}
		return ""
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			if spec, ok := n.(*ast.ValueSpec); ok {
				for i, v := range spec.Values {
					if s := text(v); s != "" {
						constants[spec.Names[i].Name] = s
					}
				}
			}
			return true
		})
	}
	name := func(e ast.Expr) string {
		if sum, ok := e.(*ast.BinaryExpr); ok {
			end := text(sum.Y)
			for left, more := sum.X.(*ast.BinaryExpr); more; left, more = sum.X.(*ast.BinaryExpr) {
				sum = left
			}
			if start := text(sum.X); start != "" {
				return start + "*"
			}
			return "*" + end
		}
		return text(e)
	}
	// isStateDir is DirName itself, or a variable that is called stateDir.
	isStateDir := func(e ast.Expr) bool {
		last := ""
		switch e := e.(type) {
		case *ast.Ident:
			last = e.Name
		case *ast.SelectorExpr:
			last = e.Sel.Name
		}
		return text(e) == DirName || strings.EqualFold(last, "stateDir")
	}
	// inHome is a join on the user's home, where the folder has the same name.
	inHome := func(call *ast.CallExpr) bool {
		first, ok := call.Args[0].(*ast.Ident)
		return ok && first.Name == "home"
	}
	joins := func(e ast.Expr) (*ast.CallExpr, bool) {
		call, ok := e.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return nil, false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		return call, ok && sel.Sel.Name == "Join"
	}
	// holders are the variables that a join ending in the state directory was put
	// in, with the function that did it.
	holders := map[string]bool{}
	key := func(in ast.Decl, id *ast.Ident) string { return fset.Position(in.Pos()).String() + " " + id.Name }
	decls := []ast.Decl{}
	for _, f := range files {
		decls = append(decls, f.Decls...)
	}
	for _, in := range decls {
		ast.Inspect(in, func(n ast.Node) bool {
			if set, ok := n.(*ast.AssignStmt); ok && len(set.Lhs) == len(set.Rhs) {
				for i, v := range set.Rhs {
					to, named := set.Lhs[i].(*ast.Ident)
					if call, ok := joins(v); ok && named && !inHome(call) && isStateDir(call.Args[len(call.Args)-1]) {
						holders[key(in, to)] = true
					}
				}
			}
			return true
		})
	}
	for _, in := range decls {
		ast.Inspect(in, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "Join" {
				return true
			}
			for i, arg := range call.Args[:max(len(call.Args)-1, 0)] {
				id, isIdent := arg.(*ast.Ident)
				held := isIdent && holders[key(in, id)]
				if inHome(call) || !held && !isStateDir(arg) {
					continue
				}
				uses = append(uses, use{name(call.Args[i+1]), fset.Position(call.Pos()).String()})
			}
			return true
		})
	}
	require.Greater(t, len(uses), 12, "the scan reads the code")
	for _, known := range seen {
		require.True(t, slices.ContainsFunc(uses, func(u use) bool { return u.name == known }), "the scan sees %s", known)
	}
	for _, u := range uses {
		_, other := notBelieved[u.name]
		require.True(t, other || isOwnState(u.name), "%s writes %q, which is in neither list", u.at, u.name)
	}
}

func TestOpen_AProjectBelowTheTopIsAskedAboutItsOwnFolder(t *testing.T) {
	root, _ := project(t)
	write(t, filepath.Join(root, "one", DirName, "state.db"))
	git(t, root, "add", "-Af")
	refusal(t, filepath.Join(root, "one", DirName), "it is part of the repository")
	db, err := Open(context.Background(), filepath.Join(root, "two", DirName))
	require.NoError(t, err, "another project's folder is not this one")
	require.NoError(t, db.Close())
}

// Git takes a folder that holds HEAD, objects and refs for a repository, and
// those three can be committed. Asked in that folder, git answers about a
// repository with nothing in it.
func TestOpen_ACommittedBareRepositoryDoesNotAnswerForTheProject(t *testing.T) {
	root, _ := project(t)
	app := filepath.Join(root, "app")
	git(t, root, "init", "-q", "--bare", app)
	// With a work tree of its own, it answers a question about files too.
	require.NoError(t, os.WriteFile(filepath.Join(app, "config"),
		[]byte("[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n"), 0o600))
	write(t, filepath.Join(app, "objects", "keep"))
	write(t, filepath.Join(app, "refs", "keep"))
	write(t, filepath.Join(app, DirName, FileName))
	git(t, root, "add", "-Af")
	git(t, root, "commit", "-qm", "x")

	// The premise: asked in the project's folder, git lists nothing.
	out, err := exec.Command("git", "-C", app, "-c", "safe.bareRepository=all", "ls-files", "--cached").CombinedOutput()
	require.NoError(t, err, string(out))
	require.Empty(t, string(out))

	next := refusal(t, filepath.Join(app, DirName), "because it is part of the repository")
	require.Contains(t, next, "git rm -r -f -- 'app/.antifailure/state.db'")
}

// A repository chooses the names of its folders, and git reads some names as an
// instruction about what to list.
func TestOpen_AFolderNameIsNotAnInstructionToGit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a name cannot hold a colon there")
	}
	root, _ := project(t)
	dir := filepath.Join(root, ":(top)app", DirName)
	write(t, filepath.Join(dir, FileName))
	git(t, root, "add", "-Af")
	refusal(t, dir, "because it is part of the repository")
}

// Another af process makes a file after the folder was read and before the file
// is looked for.
func TestCheckOwn_AFileMadeMeanwhileIsNotTakenForAnotherSpelling(t *testing.T) {
	_, dir := project(t)
	require.NoError(t, os.MkdirAll(dir, 0o750))
	real := lstat
	t.Cleanup(func() { lstat = real })
	lstat = func(path string) (os.FileInfo, error) {
		if filepath.Base(path) == FileName {
			write(t, path)
		}
		return real(path)
	}
	require.NoError(t, CheckOwn(context.Background(), dir))
	require.FileExists(t, filepath.Join(dir, FileName))
}

// Windows answers "Access is denied" for a file that another process is
// removing. It stopped two commands that ran at once.
func TestCheckOwn_AFileBeingRemovedIsNotUnreadable(t *testing.T) {
	for _, tt := range []struct {
		name    string
		refuses func(asked int) bool
		says    string
	}{
		{"gone a moment later", func(asked int) bool { return asked <= 3 }, ""},
		{"refuses for good", func(int) bool { return true }, "it could not be read"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, dir := project(t)
			lock := filepath.Join(dir, "generated.env.lock")
			write(t, lock)
			real := lstat
			t.Cleanup(func() { lstat = real })
			asked := 0
			lstat = func(path string) (os.FileInfo, error) {
				if filepath.Base(path) != filepath.Base(lock) {
					return real(path)
				}
				asked++
				if tt.refuses(asked) {
					return nil, &os.PathError{Op: "CreateFile", Path: path, Err: os.ErrPermission}
				}
				_ = os.Remove(path)
				return real(path)
			}
			err := CheckOwn(context.Background(), dir)
			require.Greater(t, asked, 1, "the refusal was not arranged, so this checks nothing")
			if tt.says == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.says)
		})
	}
}

// Its name left the listing first, and the file itself a moment later.
func TestSpelledAs_AFileBeingRemovedIsNotAnotherSpelling(t *testing.T) {
	path := filepath.Join(t.TempDir(), "generated.env.lock")
	real := lstat
	t.Cleanup(func() { lstat = real })
	asked := 0
	lstat = func(path string) (os.FileInfo, error) {
		if asked++; asked <= 8 {
			return nil, &os.PathError{Op: "CreateFile", Path: path, Err: os.ErrPermission}
		}
		return real(path)
	}
	require.True(t, spelledAs(context.Background(), path, nil))
}

// A repository chooses its file names, and a terminal obeys some characters.
func TestOpen_ANameThatATerminalWouldObeyIsNotPrinted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a name cannot hold a control character there")
	}
	for _, name := range []string{".antifailure/a\x1b[2J.lock", ".antifailure/a\u202eb.lock", "a\x1b]0;x\a/.antifailure/state.db"} {
		root, _ := project(t)
		write(t, filepath.Join(root, filepath.FromSlash(name)))
		git(t, root, "add", "-Af")
		dir := filepath.Dir(filepath.Join(root, filepath.FromSlash(name)))
		next := refusal(t, dir, "because it is part of the repository")
		require.Contains(t, next, " run: git rm -r -f -- .antifailure")
		var coded *aferrors.Error
		require.ErrorAs(t, CheckOwn(context.Background(), dir), &coded)
		require.Equal(t, strconv.Quote(filepath.Join(mustReal(t, root), filepath.FromSlash(name))), coded.Fields["path"])
		require.True(t, printable(coded.Error()+coded.NextStep()), "%q", coded.Error()+coded.NextStep())
	}
	// The reason can hold a path as well, here the folder git did not answer for.
	root, _ := project(t)
	app := filepath.Join(root, "a\x1b[2J")
	write(t, filepath.Join(app, DirName, FileName))
	require.NoError(t, os.MkdirAll(filepath.Join(app, ".git"), 0o750))
	err := CheckOwn(context.Background(), filepath.Join(app, DirName))
	require.ErrorContains(t, err, "it answers for ")
	require.True(t, printable(err.Error()), "%q", err.Error())
}

func mustReal(t *testing.T, dir string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	return real
}

// A .git that is no repository leaves git to look further up, where the answer
// is about another folder.
func TestOpen_AnAnswerAboutAnotherFolderIsNotTaken(t *testing.T) {
	root, _ := project(t)
	app := filepath.Join(root, "app")
	write(t, filepath.Join(app, DirName, FileName))
	require.NoError(t, os.MkdirAll(filepath.Join(app, ".git"), 0o750))
	refusal(t, filepath.Join(app, DirName), "it answers for ")
}

// The .git itself is no repository, and the folder around it looks like one.
func TestOpen_ABareRepositoryAroundABrokenOneDoesNotAnswer(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "--bare", dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config"),
		[]byte("[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o750))
	write(t, filepath.Join(dir, DirName, FileName))
	refusal(t, filepath.Join(dir, DirName), "git could not say")
}

func TestOpen_AWorktreeWhereGitIsAFile(t *testing.T) {
	for name, bare := range map[string]bool{"of a checkout": false, "of a bare repository": true} {
		t.Run(name, func(t *testing.T) {
			main, _ := project(t)
			write(t, filepath.Join(main, "app.js"))
			git(t, main, "add", "-A")
			git(t, main, "commit", "-qm", "x")
			if bare {
				clone := filepath.Join(t.TempDir(), "bare.git")
				git(t, main, "clone", "-q", "--bare", main, clone)
				main = clone
			}
			tree := filepath.Join(t.TempDir(), "tree")
			git(t, main, "worktree", "add", "-q", "--detach", tree)
			info, err := os.Lstat(filepath.Join(tree, ".git"))
			require.NoError(t, err)
			require.True(t, info.Mode().IsRegular())

			dir := filepath.Join(tree, DirName)
			for range 2 {
				accepted.Clear() // each is a command of its own, so git is believed and not this process
				db, err := Open(context.Background(), dir)
				require.NoError(t, err)
				require.NoError(t, db.Close())
			}
			git(t, tree, "add", "-Af")
			refusal(t, dir, "because it is part of the repository")
		})
	}
}

func TestCheckOwn_AFileInThePlaceOfTheFolder(t *testing.T) {
	root, dir := project(t)
	write(t, dir)
	require.NoError(t, CheckOwn(context.Background(), dir), "it holds no state, and making the folder says what is wrong")
	git(t, root, "add", "-Af")
	require.ErrorContains(t, CheckOwn(context.Background(), dir), "it is part of the repository")
}

func TestOpen_ALinkIsRefused(t *testing.T) {
	root, dir := project(t)
	outside := t.TempDir()
	require.NoError(t, os.Chmod(outside, 0o750)) //nolint:gosec // the mode is what is checked
	before, err := os.Stat(outside)
	require.NoError(t, err)
	require.NoError(t, os.Symlink(outside, dir))
	refusal(t, dir, "it is a link")
	info, err := os.Stat(outside)
	require.NoError(t, err)
	require.Equal(t, before.Mode(), info.Mode())

	other := filepath.Join(root, "sub", DirName)
	require.NoError(t, os.MkdirAll(other, 0o750))
	require.NoError(t, os.Symlink(filepath.Join(outside, "x"), filepath.Join(other, FileName)))
	refusal(t, other, "it is a link")
	require.NoFileExists(t, filepath.Join(outside, "x"))
}

func TestOpen_ARepositoryOfItsOwnIsRefused(t *testing.T) {
	_, dir := project(t)
	require.NoError(t, os.MkdirAll(dir, 0o750))
	git(t, dir, "init", "-q")
	refusal(t, dir, "it is a git repository of its own")
}

func TestOpen_ASubmoduleThatIsNotCheckedOutIsRefused(t *testing.T) {
	inner, _ := project(t)
	write(t, filepath.Join(inner, "state.db"))
	git(t, inner, "add", "-A")
	git(t, inner, "commit", "-qm", "x")
	root, dir := project(t)
	git(t, root, "submodule", "add", "-q", inner, DirName)
	git(t, root, "submodule", "deinit", "-q", "-f", DirName)
	refusal(t, dir, "it is part of the repository")
}

func TestOpen_WhenGitCannotAnswerAStoreIsNotBelieved(t *testing.T) {
	_, dir := project(t)
	t.Setenv("PATH", t.TempDir())
	db, err := Open(context.Background(), dir)
	require.NoError(t, err, "there is nothing to believe yet")
	require.NoError(t, db.Close())
	db, err = Open(context.Background(), dir)
	require.NoError(t, err, "this process made it")
	require.NoError(t, db.Close())

	accepted.Clear() // the next command
	refusal(t, dir, "git could not say")
}

func TestOpen_AHooksEnvironmentDoesNotPointGitElsewhere(t *testing.T) {
	root, dir := project(t)
	write(t, filepath.Join(dir, FileName))
	git(t, root, "add", "-Af")
	other, _ := project(t)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_COMMON_DIR", filepath.Join(other, "nowhere"))
	refusal(t, dir, "because it is part of the repository")
}

// The first command makes the store and the second one finds it, in a checkout
// that belongs to another user.
func TestOpen_ACheckoutOfAnotherUserUnderAnOldGit(t *testing.T) {
	root, dir := project(t)
	write(t, filepath.Join(root, "app.js"))
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "x")
	plantedrepo.OldGitAndAnotherOwner(t, root)
	for range 2 {
		accepted.Clear()
		db, err := Open(context.Background(), dir)
		require.NoError(t, err)
		require.NoError(t, db.Close())
	}
}

// A copy of this test program under the name git writes down the environment that
// af gave it and then asks the real one. A script could not do that on Windows. It
// leaves out what is not for git, because a failed test prints it.
func init() {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") != "git" {
		return
	}
	given := slices.DeleteFunc(os.Environ(), func(line string) bool { return !strings.HasPrefix(line, "GIT_") })
	err := os.WriteFile(os.Getenv("AF_TEST_SEEN"), []byte(strings.Join(given, "\n")+"\n"), 0o600)
	if err == nil {
		real := exec.Command(os.Getenv("AF_TEST_GIT"), os.Args[1:]...) //nolint:gosec // a test
		real.Stdin, real.Stdout, real.Stderr = os.Stdin, os.Stdout, os.Stderr
		err = real.Run()
	}
	if err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestOpen_GitIsNotLetNearTheNetwork(t *testing.T) {
	root, dir := project(t)
	write(t, filepath.Join(dir, FileName))
	git(t, root, "add", "-Af")
	real, err := exec.LookPath("git")
	require.NoError(t, err)
	self, err := os.Executable()
	require.NoError(t, err)
	program, err := os.ReadFile(self) //nolint:gosec // this program
	require.NoError(t, err)
	seen, bin := filepath.Join(t.TempDir(), "env"), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"+filepath.Ext(real)), program, 0o700)) //nolint:gosec // it has to run
	t.Setenv("AF_TEST_SEEN", seen)
	t.Setenv("AF_TEST_GIT", real)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_ALLOW_PROTOCOL", "https")
	refusal(t, dir, "it is part of the repository")
	body, err := os.ReadFile(seen)
	require.NoError(t, err)
	for _, line := range []string{"GIT_NO_LAZY_FETCH=1\n", "GIT_TERMINAL_PROMPT=0\n", "GIT_ALLOW_PROTOCOL=\n"} {
		require.Contains(t, string(body), line)
	}
}
