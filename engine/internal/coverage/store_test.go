package coverage

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// TestSaveLoadRoundTrip writes a real report into a directory that does not
// exist yet, reads it back and requires the same value. It also checks the file
// mode, and that the directory holds only the report afterwards, so no temporary
// file is left behind.
func TestSaveLoadRoundTrip(t *testing.T) {
	inv := fixtureInventory()
	inv.Notes = []string{"one note"}
	visits := []Visit{
		{Source: "workflow:a", Method: "GET", Path: "/about", Observed: false},
		{Source: "load", Method: "POST", Path: "/api/posts", Observed: true},
		{Source: "load", Method: "GET", Path: "/api/unknown", Observed: true},
	}
	opts := Options{Profile: []ProfileRoute{{Method: "GET", Path: "/posts/7", Requests: 12}}, MinRatio: 0.5}
	want := Compute(inv, visits, opts)

	dir := filepath.Join(t.TempDir(), "nested", "coverage")
	path := filepath.Join(dir, "report.json")
	if err := Save(path, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat saved report: %v", err)
	}
	// Windows has no POSIX permission bits: Go reports 0666 for any file
	// that is not read only, so the mode says nothing there.
	if got := info.Mode().Perm(); runtime.GOOS != "windows" && got != 0o600 {
		t.Errorf("report mode %o, want 600", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "report.json" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("directory holds %q, want only report.json", names)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip changed the report:\n got: %+v\nwant: %+v", got, want)
	}
}

// TestSaveReplacesPreviousReport checks that a second Save fully replaces the
// first, rather than appending or leaving stale fields behind.
func TestSaveReplacesPreviousReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	first := Compute(fixtureInventory(), nil, Options{})
	if err := Save(path, first); err != nil {
		t.Fatalf("first Save: %v", err)
	}
	second := Compute(Inventory{Notes: []string{"empty now"}}, nil, Options{})
	if err := Save(path, second); err != nil {
		t.Fatalf("second Save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Total != 0 || !reflect.DeepEqual(got.Notes, second.Notes) {
		t.Errorf("after second Save: total %d notes %q, want the second report", got.Total, got.Notes)
	}
}

// TestLoadMissingFile requires the error to wrap os.ErrNotExist so a caller can
// tell an absent report from a damaged one.
func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "absent.json"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Load of a missing file: %v, want an error wrapping os.ErrNotExist", err)
	}
}

// TestLoadDamagedFile requires a decoding error that is not mistaken for a
// missing file.
func TestLoadDamagedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, err := Load(path)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		t.Errorf("Load of a damaged file: %v, want a decoding error", err)
	}
}

// TestSaveUsesSnakeCaseKeys checks the saved file's keys. Route fields stay flat
// beside the status, and the top level carries the counts under lowercase names,
// so a reader outside Go can parse the report. The file must still load back to
// the same report.
func TestSaveUsesSnakeCaseKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	want := Compute(fixtureInventory(), []Visit{
		{Source: "workflow:home", Method: "GET", Path: "/", Observed: true},
	}, Options{})
	if err := Save(path, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved report: %v", err)
	}
	for _, key := range []string{`"pattern":`, `"exercised":`, `"by_kind":`, `"status": "exercised"`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("saved report lacks %s", key)
		}
	}
	for _, key := range []string{`"Pattern":`, `"Exercised":`} {
		if strings.Contains(string(data), key) {
			t.Errorf("saved report carries Go field name %s", key)
		}
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip changed the report:\n got: %+v\nwant: %+v", got, want)
	}
}
