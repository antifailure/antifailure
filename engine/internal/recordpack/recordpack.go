// Package recordpack keeps what the egress sidecar recorded and turns it into
// a fixture pack inside the repository.
//
// The sidecar has already removed credentials and personal data before a
// recording reaches this package, so everything here handles sanitized
// responses only. The recordings file is kept under .antifailure, which git
// ignores, and the pack is the file a manifest rule names with fixtures:, so
// it is the one that gets committed.
package recordpack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// Options say where the pack goes and what may be replaced.
type Options struct {
	// Out is the pack path, relative to the repository root.
	Out string
	// Force replaces an existing pack at Out.
	Force bool
	// DryRun builds the pack and reports it, and writes nothing.
	DryRun bool
}

// Result describes what Write did, or would do on a dry run.
type Result struct {
	Host string
	// Received is how many recordings the environment held for the host.
	Received int
	// Kept is how many responses the recordings file holds after the merge.
	Kept int
	// Routes is how many routes the pack has.
	Routes int
	// Warnings say what BuildPack kept less of than was recorded.
	Warnings []string
	// Recordings is the recordings file, relative to the root.
	Recordings string
	// Pack is the pack file, relative to the root.
	Pack    string
	Written bool
}

// ErrNoRecordings is returned when the environment held nothing for the host.
// The command explains what to check, so the error only needs to say that.
var ErrNoRecordings = errors.New("the environment holds no recorded responses for this host")

// buildPack turns the merged recordings into a pack. It is a variable only so a
// test can plant a pack the sanitizer would never produce, and check that the
// written file is scanned and removed.
var buildPack = mockpack.BuildPack

// hostPattern is a bare host name in lowercase, with no separator a file name
// could use to leave its directory.
var hostPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// Write merges the recordings for host into the repository's recordings file,
// builds a pack from all of them and writes it to opts.Out under root.
//
// Recordings for other hosts in incoming are ignored. A duplicate of a response
// already in the file, meaning the same method, path and status, keeps the
// earlier copy, so re-recording a route never changes a fixture that was
// already reviewed.
//
// Every file is touched through an os.Root, so nothing is written outside the
// repository, and a path component that is a symbolic link is refused, whether
// it is the output file, the .antifailure directory or the fixtures directory.
func Write(root, host string, incoming []local.Recording, opts Options) (Result, error) {
	host = strings.ToLower(strings.TrimSpace(host))
	if !hostPattern.MatchString(host) || strings.Contains(host, "..") {
		return Result{}, fmt.Errorf("%q is not a host name to record", host)
	}
	out, err := confinedPath(opts.Out)
	if err != nil {
		return Result{}, err
	}
	repo, err := os.OpenRoot(root)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = repo.Close() }()

	var fresh []local.Recording
	for _, rec := range incoming {
		if strings.EqualFold(rec.Host, host) {
			fresh = append(fresh, rec)
		}
	}
	res := Result{Host: host, Received: len(fresh)}
	if len(fresh) == 0 {
		return res, ErrNoRecordings
	}

	recordingsRel := path.Join(".antifailure", "recordings", host+".jsonl")
	if err := refuseLinks(repo, recordingsRel); err != nil {
		return res, err
	}
	existing, err := readRecordings(repo, recordingsRel)
	if err != nil {
		return res, err
	}
	merged := merge(existing, fresh)
	res.Kept = len(merged)
	res.Recordings = recordingsRel

	recs := make([]mockpack.Recording, 0, len(merged))
	for _, rec := range merged {
		recs = append(recs, mockpack.Recording{
			Method: rec.Method, Path: rec.Path, Status: rec.Status,
			ContentType: rec.ContentType, Body: []byte(rec.Body),
			Truncated: rec.Truncated, Omitted: rec.BodyOmitted,
		})
	}
	pack, warnings, err := buildPack(host, recs)
	res.Warnings = warnings
	if err != nil {
		return res, err
	}
	res.Routes = len(pack.Routes)
	res.Pack = out

	if err := refuseLinks(repo, out); err != nil {
		return res, err
	}
	if _, statErr := repo.Lstat(out); statErr == nil && !opts.Force {
		return res, fmt.Errorf("%s already exists; pass --force to replace it, or --out to write somewhere else", out)
	}
	if opts.DryRun {
		return res, nil
	}

	if err := writeRecordings(repo, recordingsRel, merged); err != nil {
		return res, err
	}
	body, err := json.MarshalIndent(pack, "", "  ")
	if err != nil {
		return res, err
	}
	// The pack is written with the mode a committed fixture has, whatever the
	// umask, because that mode is part of what this command promises.
	if err := writeAtomic(repo, out, append(body, '\n'), 0o755, 0o644); err != nil {
		return res, err
	}
	if err := checkWritten(repo, out); err != nil {
		return res, err
	}
	res.Written = true
	return res, nil
}

// refuseLinks checks each component of a repository-relative path, from the root
// down, and refuses one that is a symbolic link. A component that does not exist
// yet ends the check, because nothing below it can be a link.
func refuseLinks(repo *os.Root, rel string) error {
	cur := ""
	for _, part := range strings.Split(rel, "/") {
		if cur == "" {
			cur = part
		} else {
			cur += "/" + part
		}
		info, err := repo.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symbolic link; refusing to write through it", cur)
		}
	}
	return nil
}

// writeAtomic writes data to rel under the repository through a temporary file
// in the same directory, then renames it over rel, so a reader never sees a
// half-written file and a symbolic link at rel is never followed.
func writeAtomic(repo *os.Root, rel string, data []byte, dirMode, fileMode fs.FileMode) error {
	dir := path.Dir(rel)
	if dir != "." {
		if err := repo.MkdirAll(dir, dirMode); err != nil {
			return err
		}
	}
	tmp := path.Join(dir, fmt.Sprintf(".%s.%d.tmp", path.Base(rel), time.Now().UnixNano()))
	f, err := repo.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	cerr := f.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = repo.Remove(tmp)
		return err
	}
	if err := repo.Chmod(tmp, fileMode); err != nil {
		_ = repo.Remove(tmp)
		return err
	}
	if err := repo.Rename(tmp, rel); err != nil {
		_ = repo.Remove(tmp)
		return err
	}
	return nil
}

// checkWritten reads the pack back from disk and scans it again. A pack that
// still holds a value to remove is deleted, and the error names only the field
// paths, never the value.
func checkWritten(repo *os.Root, rel string) error {
	f, err := repo.Open(rel)
	if err != nil {
		return err
	}
	written, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		return err
	}
	pack, err := mockpack.Parse(written)
	if err != nil {
		_ = repo.Remove(rel)
		return fmt.Errorf("the written pack %s did not parse, so it was removed", rel)
	}
	if leaked := mockpack.ScanPack(pack); len(leaked) > 0 {
		_ = repo.Remove(rel)
		return fmt.Errorf("the written pack %s still holds a value that must not be kept, at %s; the file was removed",
			rel, strings.Join(leaked, ", "))
	}
	return nil
}

// confinedPath checks that an output path is relative and stays inside the
// repository, the same rule a manifest's fixtures path is held to.
func confinedPath(p string) (string, error) {
	if p == "" {
		return "", errors.New("no output path was given")
	}
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("%s is an absolute path; give a path relative to the repository root", p)
	}
	clean := path.Clean(filepath.ToSlash(p))
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("%s resolves outside the repository", p)
	}
	return clean, nil
}

// merge returns the existing recordings followed by the fresh ones, keeping the
// first response for each method, path and status.
func merge(existing, fresh []local.Recording) []local.Recording {
	type key struct {
		method, path string
		status       int
	}
	seen := map[key]bool{}
	var out []local.Recording
	for _, rec := range append(append([]local.Recording(nil), existing...), fresh...) {
		k := key{method: strings.ToUpper(rec.Method), path: rec.Path, status: rec.Status}
		if seen[k] {
			continue
		}
		seen[k] = true
		rec.Event = "recording"
		out = append(out, rec)
	}
	return out
}

// readRecordings reads the recordings file, or returns nothing when there is
// none yet.
func readRecordings(repo *os.Root, rel string) ([]local.Recording, error) {
	f, err := repo.Open(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	recs, err := local.ParseRecordings(body)
	if err != nil {
		return nil, fmt.Errorf("the recordings file %s is damaged: %w", rel, err)
	}
	return recs, nil
}

// writeRecordings replaces the recordings file, creating its directory
// private to the user. The file holds sanitized responses, but it is still a
// copy of what a third party answered, so nobody else on the machine reads it.
func writeRecordings(repo *os.Root, rel string, recs []local.Recording) error {
	var buf bytes.Buffer
	for _, rec := range recs {
		line, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return writeAtomic(repo, rel, buf.Bytes(), 0o700, 0o600)
}
