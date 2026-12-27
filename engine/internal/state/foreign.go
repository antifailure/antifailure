package state

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// ownState are the names in the state directory that af believes when it reads
// them, with any name that isOwnState knows by its form.
var ownState = []string{
	FileName, FileName + "-wal", FileName + "-shm", FileName + "-journal",
	"spool", "logs", "replay", "cron.key", "generated.env", "model-verified.json",
	// The enterprise ECS runtime reads this one as proof of its containment.
	"ecs-containment-evidence.json",
}

// notBelieved are the other names af writes there, each with the reason that a
// repository may hold it.
var notBelieved = map[string]string{
	".gitignore":           "it holds no state",
	"README.md":            "af init writes it for a person, and af never reads it",
	"traffic.json":         "antifailure.yaml can name it, and a team shares it",
	"volume.json":          "antifailure.yaml can name it, and a team shares it",
	"recordings":           "af reads it only to write a mock pack that a person reviews",
	"artifacts":            "af writes it for a person to look at",
	"coverage.json":        "af coverage prints it, and it decides nothing",
	"coverage-drafts.yaml": "af writes it and never reads it",
	"cron-fires.json":      "it adds a route to the coverage report, and it decides nothing",
	"secrets.enc":          "nobody can write it without the passphrase",
}

// isOwnState says whether af believes a file of this name. A lock file is held
// for one environment, and minted- files hold its sign in codes.
func isOwnState(name string) bool {
	return slices.Contains(ownState, name) || strings.HasSuffix(name, ".lock") || strings.HasPrefix(name, "minted-")
}

// gitWithin bounds the one question asked of git.
const gitWithin = 20 * time.Second

// lstat is replaced in a test that plays a disk which folds names.
var lstat = os.Lstat

// accepted are the directories this process has already found to be af's own.
// They are asked about only when git cannot answer. Without them, a machine
// with no git could not run a command that uses its own new files twice.
var accepted sync.Map

// shown is s as it may be printed. A repository chooses its file names, and a
// name can hold characters that a terminal obeys or that hide what it says.
func shown(s string) string {
	if printable(s) {
		return s
	}
	return strconv.Quote(s)
}

func printable(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return !strconv.IsPrint(r) })
}

// realDir is dir with every link above it followed. The links decide which
// repository it is in.
func realDir(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(dir))
	return filepath.Join(parent, filepath.Base(dir)), err
}

// CheckOwn refuses a state directory that came with the repository. also names
// more files that the caller is about to read there.
//
// What is in there decides what af removes and which key masks a copy of
// production, so it has to be written by af on this machine. A file that git
// tracks was written by whoever committed it. A link can lead anywhere. And a
// disk that folds names opens one name for another, so a name has to be on the
// disk exactly as af writes it.
//
// It refuses and changes nothing.
func CheckOwn(ctx context.Context, dir string, also ...string) error {
	dir, err := realDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = checkOwn(ctx, dir, also)
		if err == nil {
			accepted.Store(dir, true)
		}
		return err
	}
	return refuseUnread(dir, err)
}

const moveIt = "Move it out of the project, then run the command again. A new one is made."

func refuse(path, why, next string) error {
	return aferrors.Coded(aferrors.AFRUN056, "path", shown(path), "why", shown(why), "next", next)
}

func refuseUnread(path string, err error) error {
	return refuse(path, "it could not be read: "+err.Error(), moveIt)
}

// checkOwn is CheckOwn for a dir with every link above it followed.
func checkOwn(ctx context.Context, dir string, also []string) error {
	const otherName = "its name on disk is not the one af writes"

	info, err := lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return refuseUnread(dir, err)
	}
	beside, err := os.ReadDir(filepath.Dir(dir))
	if err != nil {
		return refuseUnread(filepath.Dir(dir), err)
	}
	if !spelledAs(dir, beside) {
		return refuse(dir, otherName, moveIt)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return refuse(dir, "it is a link", moveIt)
	}

	// A plain file here holds no state. Making the folder fails on it later, and
	// says so. It is refused below when it is part of the repository.
	var own []os.FileInfo
	if info.IsDir() {
		if _, err := lstat(filepath.Join(dir, ".git")); err == nil {
			return refuse(dir, "it is a git repository of its own", moveIt)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return refuseUnread(dir, err)
		}
		names := slices.Concat(ownState, also)
		for _, e := range entries {
			if isOwnState(e.Name()) && !slices.Contains(names, e.Name()) {
				names = append(names, e.Name())
			}
		}
		for _, name := range names {
			path := filepath.Join(dir, name)
			file, err := lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return refuseUnread(path, err)
			}
			if !spelledAs(path, entries) {
				return refuse(path, otherName, moveIt)
			}
			if file.Mode()&os.ModeSymlink != 0 {
				return refuse(path, "it is a link", moveIt)
			}
			own = append(own, file)
		}
	}

	top := repositoryOf(filepath.Dir(dir))
	if top == "" {
		return nil
	}
	tracked, err := trackedUnder(ctx, top, dir, info, own)
	if err != nil {
		// Nothing here to believe yet, or this process made it.
		if _, ours := accepted.Load(dir); ours || len(own) == 0 {
			return nil
		}
		return refuse(dir, "git could not say whether it is part of the repository: "+err.Error(),
			"Install git, or repair the repository, then run the command again.")
	}
	if len(tracked) > 0 {
		in, names := top, make([]string, len(tracked))
		for i, t := range tracked {
			names[i] = "'" + strings.ReplaceAll(t, "'", `'\''`) + "'"
		}
		if slices.ContainsFunc(tracked, func(t string) bool { return !printable(t) }) {
			// A command with such a name in it cannot be printed and still work.
			in, names = filepath.Dir(dir), []string{filepath.Base(dir)}
		}
		return refuse(filepath.Join(top, filepath.FromSlash(tracked[0])), "it is part of the repository",
			"Its content may not be yours, so take it out of git and delete it here. A new one is made. In "+
				shown(in)+" run: git rm -r -f -- "+strings.Join(names, " "))
	}
	return nil
}

// spelledAs says whether path is in its folder under exactly its own name.
// entries was read before path was found, and another af process may have made
// or removed the file since, so the folder is read again before the answer is no.
func spelledAs(path string, entries []os.DirEntry) bool {
	for range 5 {
		if hasName(entries, filepath.Base(path)) {
			return true
		}
		if _, err := lstat(path); errors.Is(err, os.ErrNotExist) {
			return true // it is gone, so nothing is read from it
		}
		var err error
		if entries, err = os.ReadDir(filepath.Dir(path)); err != nil {
			return false
		}
	}
	return hasName(entries, filepath.Base(path))
}

func hasName(entries []os.DirEntry, name string) bool {
	return slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == name })
}

// repositoryOf is the nearest folder at or above dir that holds a .git, or
// nothing. In a worktree and in a submodule .git is a file.
func repositoryOf(dir string) string {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		dir = up
	}
}

// foldsNames says whether the disk opens dir under another spelling.
func foldsNames(dir string, info os.FileInfo) bool {
	other, err := lstat(filepath.Join(filepath.Dir(dir), strings.ToUpper(filepath.Base(dir))))
	return err == nil && os.SameFile(info, other)
}

// trackedUnder lists what git tracks of af's own state in dir, relative to top,
// the folder that holds .git. A submodule, a link or a file in the place of dir
// is listed as dir itself.
//
// Git is asked in top and never in the project's folder. Git takes a folder
// with HEAD, objects and refs in it for a repository, and anybody can commit
// those three. Asked there, git would answer about that repository, which
// tracks nothing.
//
// On a disk that folds names, git can track one spelling while the disk shows
// another, because a checkout writes into a file that is already there. So every
// tracked path is asked about there, and the disk says which are the same file.
func trackedUnder(ctx context.Context, top, dir string, info os.FileInfo, own []os.FileInfo) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitWithin)
	defer cancel()
	inTop, err := filepath.Rel(top, dir)
	if err != nil {
		return nil, err
	}
	folder := filepath.ToSlash(inTop)
	if err := answersFor(ctx, top); err != nil {
		return nil, err
	}
	folds := foldsNames(dir, info)
	args := []string{"ls-files", "-z", "--cached"}
	if !folds {
		args = append(args, "--", folder)
	}
	out, err := gitIn(ctx, top, args...)
	if err != nil {
		return nil, err
	}

	same := func(path string, files ...os.FileInfo) bool {
		found, err := lstat(filepath.Join(top, filepath.FromSlash(path)))
		return folds && err == nil && slices.ContainsFunc(files, func(f os.FileInfo) bool { return os.SameFile(f, found) })
	}
	var found []string
	asked := map[string]bool{}
	ask := func(path string, is func() bool) bool {
		answer, known := asked[path]
		if !known {
			answer = is()
			asked[path] = answer
		}
		return answer
	}
	depth := strings.Count(folder, "/") + 1
	for _, path := range strings.Split(out, "\x00") {
		parts := strings.SplitN(path, "/", depth+2)
		if len(parts) < depth {
			continue
		}
		entry := strings.Join(parts[:depth], "/")
		if !ask(entry, func() bool { return entry == folder || same(entry, info) }) {
			continue
		}
		if len(parts) > depth {
			first := parts[depth]
			entry += "/" + first
			if !ask(entry, func() bool { return isOwnState(first) || same(entry, own...) }) {
				continue
			}
		}
		if !slices.Contains(found, entry) {
			found = append(found, entry)
		}
	}
	return found, nil
}

// answersFor is an error unless git, asked in top, answers about the repository
// whose files are in top.
func answersFor(ctx context.Context, top string) error {
	out, err := gitIn(ctx, top, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	answered := filepath.FromSlash(strings.TrimRight(out, "\r\n"))
	want, err := os.Stat(top)
	if err != nil {
		return err
	}
	got, err := os.Stat(answered)
	if err != nil {
		return err
	}
	if !os.SameFile(want, got) {
		return errors.New("it answers for " + answered + " and not for " + top)
	}
	return nil
}

// gitIn asks git one question in dir.
func gitIn(ctx context.Context, dir string, args ...string) (string, error) {
	// safe.directory, because a checkout owned by another user is usual in a
	// container and this only reads names. fsmonitor off, because that setting
	// makes git run a program. A repository without a .git is not looked for.
	cmd := exec.CommandContext(ctx, "git", append([]string{"--literal-pathspecs", "-c", "safe.directory=*",
		"-c", "safe.bareRepository=explicit", "-c", "core.fsmonitor=false", "-C", dir}, args...)...)
	// A hook runs with the first four set, and they would point git somewhere
	// else. The others keep git from reaching the network or asking a person.
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(v string) bool {
		key, _, _ := strings.Cut(v, "=")
		return slices.Contains([]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR"}, key)
	}), "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=")
	out, err := cmd.Output()
	return string(out), err
}
