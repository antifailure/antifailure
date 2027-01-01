package secrets

// The values af makes up for an application, kept where the chain can find them.
//
// Some secrets are random and only the application ever checks them: a session
// cookie key, a token a worker and its API share. af setup can make one, but
// the value has to land somewhere the application's own .env reading finds it,
// and the encrypted store needs a passphrase a first run does not have yet.
// This file is that place. It sits in the chain after the project's .env and
// before the encrypted store, so a value a person typed in .env still wins.
//
// Write once. A generated value is never replaced silently, because whatever
// was encrypted or signed with it depends on it staying the same. Removing a
// line by hand is the only way to make a new one.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/lock"
	"github.com/antifailure/antifailure/engine/internal/privatefs"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/state"
)

// generatedEnvFile is the base name. The chain labels its source with it, so
// af explain says generated.env where a value came from.
const generatedEnvFile = "generated.env"

// lockWait is how long a writer waits for each writer that is ahead of it, and for all
// of them. One time for all refused writers while the others were getting done, and told
// them to remove the lock of the one that was writing.
type lockWait struct{ each, atMost time.Duration }

var generatedWait = lockWait{each: 10 * time.Second, atMost: 2 * time.Minute}

var generatedNamePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// GeneratedEnvPath is the file under a repository's state directory.
func GeneratedEnvPath(root string) string {
	return filepath.Join(root, ".antifailure", generatedEnvFile)
}

// ownGenerated refuses a generated file that came with the repository. What is
// in it is known to everybody who can read the repository.
func ownGenerated(path string) error {
	return state.CheckOwn(context.Background(), filepath.Dir(path))
}

// newGeneratedEnvSource reads the generated file when it is af's own.
func newGeneratedEnvSource(path string) *DotEnvSource {
	return &DotEnvSource{Path: path, check: ownGenerated}
}

// RandomSecret returns 32 random bytes as 64 hex characters.
//
// Hex rather than base64 because the characters are safe in every dotenv
// reader and in a URL, and 256 bits is more than any application checks.
func RandomSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("reading random bytes: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// WriteGenerated appends NAME=value to the generated file.
//
// Every error names the variable and never the value. A value that would not
// read back unchanged from the dotenv format is refused, because a value that
// is silently altered on the way in is a secret the application cannot check.
//
// One writer at a time, through a lock file beside the generated file. One that a
// crash left behind is taken over, and so is one without an owner, which is what
// earlier versions wrote. Without the lock, two writers reading the file before either renames would
// each write back only their own line and one name would be lost.
//
// An error that is a LockLeftError comes after the value was written.
func WriteGenerated(root, name, value string) (err error) {
	if !generatedNamePattern.MatchString(name) {
		return fmt.Errorf("%q is not a variable name: use capitals, digits and underscores, starting with a letter", name)
	}
	if err := checkGeneratedValue(name, value); err != nil {
		return err
	}
	path := GeneratedEnvPath(root)
	if err := ownGenerated(path); err != nil {
		return err
	}
	if err := privatefs.MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	// Before the lock, because it starts git. That can take half a second on a busy
	// machine, and everybody who waits for the lock would wait for that as well.
	if err := refuseTracked(root, path); err != nil {
		return err
	}
	unlock, err := lockGenerated(path, clock.New(), generatedWait)
	if err != nil {
		return err
	}
	defer func() {
		if left := unlock(); left != nil && err == nil {
			err = &LockLeftError{Name: name, File: path + ".lock", Err: left}
		}
	}()
	// Before any value is written: a repository that never ran af init has no
	// .gitignore entry for .antifailure, and git add -A would commit the secrets.
	// Under the lock, because the first writer renames a new .gitignore into
	// place: on Windows a rename over a file another writer has open for reading
	// fails that reader with a sharing violation, so concurrent writers outside
	// the lock failed writes that should have succeeded.
	if err := ensureDirIgnored(filepath.Dir(path)); err != nil {
		return err
	}
	existing, err := readGeneratedFile(path)
	if err != nil {
		return err
	}
	for _, have := range generatedNamesIn(existing) {
		if have == name {
			return fmt.Errorf("%s is already in %s; a generated value is never replaced, so remove that line by hand if a new one is really meant", name, generatedEnvFile)
		}
	}
	body := append([]byte{}, existing...)
	if len(body) > 0 && body[len(body)-1] != '\n' {
		body = append(body, '\n')
	}
	body = append(body, []byte(name+"="+value+"\n")...)
	return writeGeneratedFile(path, body)
}

// LockLeftError says that a value was written and that the lock beside the file could
// not be let go of afterwards. It is a warning and no failure.
type LockLeftError struct {
	Name, File string
	Err        error
}

func (e *LockLeftError) Error() string {
	return fmt.Sprintf("%s was written to %s, but the lock file %s could not be removed, so another write can fail until this command has ended (%v)",
		e.Name, generatedEnvFile, e.File, e.Err)
}

func (e *LockLeftError) Unwrap() error { return e.Err }

// GeneratedNames returns the sorted variable names in the file. Values are
// never returned. A missing file is nil with no error: nothing has been
// generated yet, which is an ordinary state.
func GeneratedNames(root string) ([]string, error) {
	path := GeneratedEnvPath(root)
	if err := ownGenerated(path); err != nil {
		return nil, err
	}
	body, err := readGeneratedFile(path)
	if err != nil {
		return nil, err
	}
	// A hand edit can repeat a name; the caller asked for names, so each once.
	seen := map[string]bool{}
	var names []string
	for _, name := range generatedNamesIn(body) {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	sort.Strings(names)
	return names, nil
}

// checkGeneratedValue refuses a value the dotenv reader would not return as it
// was given. The reader's own error text can quote part of the line it failed
// on, which is the value, so this returns its own sentence and drops that text.
func checkGeneratedValue(name, value string) error {
	bad := fmt.Errorf("the value for %s cannot be stored in %s unchanged; use one line with no leading or trailing space, no quotes around the whole value and no \" #\" in it", name, generatedEnvFile)
	if value == "" {
		return bad
	}
	got, err := ParseDotEnv(strings.NewReader(name + "=" + value + "\n"))
	if err != nil || len(got) != 1 || got[name] != value {
		return bad
	}
	return nil
}

// lockGenerated takes the lock beside the generated file and returns the release.
func lockGenerated(path string, c clock.Clock, wait lockWait) (func() error, error) {
	file := path + ".lock"
	held, err := lock.AcquireInTurn(context.Background(), file, c, "af generated secret", wait.each, wait.atMost)
	if errors.Is(err, lock.ErrStillPassedOn) {
		// Nothing about removing the file: somebody is writing.
		return nil, fmt.Errorf("%s was in use for %s, by one af process after another, so nothing was written; run this again when they are done",
			generatedEnvFile, wait.atMost)
	}
	if lock.IsHeld(err) {
		// The catalog's sentence is about the lock of a branch.
		var coded *aferrors.Error
		errors.As(err, &coded)
		// How long is what tells work that goes on from a lock that was left behind.
		since, _ := time.Parse(time.RFC3339, coded.Fields["since"])
		return nil, fmt.Errorf("%s is locked by another af process (process %s, which has had it for %s); if none is running, remove %s",
			generatedEnvFile, coded.Fields["pid"], c.Since(since).Round(time.Second), file)
	}
	if err != nil {
		return nil, err
	}
	return func() error { return release(held) }, nil
}

// release is replaced by a test, because a lock is only left behind where something
// else keeps its file.
var release = (*lock.Lock).Release

// readGeneratedFile returns the bytes, or nil when the file does not exist.
func readGeneratedFile(path string) ([]byte, error) {
	body, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return body, err
}

// writeGeneratedFile writes a temporary file beside the target, syncs it, and
// renames it over the target. A crash leaves the old file or the new one, never
// a half written one, and the temporary file is private from the moment it is
// created.
func writeGeneratedFile(path string, body []byte) error {
	tmp := path + ".tmp"
	// The lock is held, so a temporary file here is one a crash left behind.
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := privatefs.CreateExclusive(tmp)
	if err != nil {
		return err
	}
	if _, err := f.Write(body); err != nil {
		return discardTemp(f, tmp, err)
	}
	if err := f.Sync(); err != nil {
		return discardTemp(f, tmp, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := privatefs.Replace(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func discardTemp(f *os.File, tmp string, cause error) error {
	_ = f.Close()
	_ = os.Remove(tmp)
	return cause
}

// generatedNamesIn reads the names from a dotenv body without reading any
// value. It mirrors the dotenv rules for lines: comments, blank lines and an
// export prefix are skipped, and a line that is not a name is ignored.
func generatedNamesIn(body []byte) []string {
	var out []string
	for _, line := range strings.Split(string(body), "\n") {
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		text = strings.TrimPrefix(text, "export ")
		eq := strings.IndexByte(text, '=')
		if eq <= 0 {
			continue
		}
		if name := strings.TrimSpace(text[:eq]); validName(name) {
			out = append(out, name)
		}
	}
	return out
}

// ensureDirIgnored makes sure the directory ignores itself with a .gitignore
// holding a line that is just "*", the same file the state directory writes.
// Unlike the state package's best effort helper it fails: a generated secret
// must never be written where git could pick it up.
func ensureDirIgnored(dir string) error {
	path := filepath.Join(dir, ".gitignore")
	body, err := os.ReadFile(path) //nolint:gosec // af's own directory
	switch {
	case err == nil:
		for _, line := range strings.Split(string(body), "\n") {
			if strings.TrimSpace(line) == "*" {
				return nil
			}
		}
		return fmt.Errorf("%s does not ignore everything in its directory, so a generated secret would not be safe from git; add a line with just * to it", path)
	case !os.IsNotExist(err):
		return fmt.Errorf("reading %s: %w", path, err)
	}
	// Written whole under a unique name and renamed into place, so a concurrent
	// writer never reads a half written file and mistakes it for a bad one.
	tmp, err := os.CreateTemp(dir, ".gitignore.tmp-*") // mode 0600
	if err != nil {
		return fmt.Errorf("the generated secrets cannot be written until %s exists: %w", path, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.WriteString("# Antifailure local state. Never committed.\n*\n"); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := privatefs.Replace(tmp.Name(), path); err != nil {
		return fmt.Errorf("the generated secrets cannot be written until %s exists: %w", path, err)
	}
	return nil
}

// refuseTracked stops a secret from being written into a file that git holds. An
// ignore rule does nothing for a file that was committed before.
//
// Only git's own answer counts as "not tracked", or a folder that is in no
// repository. When git cannot be asked, because it is missing or does not trust
// the folder, nobody knows, and nothing is written.
func refuseTracked(root, file string) error {
	if !inRepository(root) {
		return nil
	}
	name, err := filepath.Rel(root, file)
	if err == nil {
		_, err = projectgit.Output(context.Background(), root, "--literal-pathspecs", "ls-files", "--error-unmatch", "--", name)
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
		return fmt.Errorf("git tracks %s, so a secret made there would be committed: run git rm --cached on it, commit that, and run this again", file)
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return nil
	case errors.Is(err, projectgit.ErrNoRepository) && os.Getenv("GIT_DIR") != "":
		// git status works there, so it would not show what is wrong.
		return fmt.Errorf("GIT_DIR is set, and af does not follow it: there is no .git in %s or above it, so af cannot tell whether %s is tracked, and no secret was written there. If the repository in GIT_DIR does not track that file, unset GIT_DIR for this command", root, file)
	}
	return fmt.Errorf("git could not say whether it tracks %s, so no secret was written there: run git status in %s and fix what it says (%w)", file, root, err)
}

// inRepository reports whether the folder or one above it holds a repository.
// The way up is the one git goes, which is not the way through a link.
func inRepository(dir string) bool {
	if os.Getenv("GIT_DIR") != "" {
		return true
	}
	dir, err := filepath.Abs(dir)
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err != nil {
		return true
	}
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil || !os.IsNotExist(err) {
			return true
		}
		above := filepath.Dir(dir)
		if above == dir {
			return false
		}
		dir = above
	}
}
