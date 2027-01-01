package coverage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/antifailure/antifailure/engine/internal/privatefs"
)

// This file keeps a Report on disk between the run that produced it and the
// step that comments on it. The report is written whole and atomically, so a
// reader never sees a half-written file, and a run that is interrupted leaves
// the previous report in place rather than a truncated one.

// Permissions for the report. The directory is private to the owner's group,
// and the file is readable only by its owner, because a report names the routes
// and the production traffic of an application.
const (
	storeDirMode  os.FileMode = 0o750
	storeFileMode os.FileMode = 0o600
)

// Save writes the report to path as indented JSON. The directory is created when
// it is missing. The JSON is written to a temporary file in that directory and
// renamed over path, so the rename is the only moment the new report appears.
// On any failure the temporary file is removed and the previous report, if any,
// is left as it was.
func Save(path string, r Report) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, storeDirMode); err != nil {
		return fmt.Errorf("create coverage report directory %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("encode coverage report: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".coverage-*.json")
	if err != nil {
		return fmt.Errorf("create temporary coverage report in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(storeFileMode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set permissions on %s: %w", tmpName, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write coverage report %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close coverage report %s: %w", tmpName, err)
	}
	if err := privatefs.Replace(tmpName, path); err != nil {
		return fmt.Errorf("move coverage report into place at %s: %w", path, err)
	}
	committed = true
	return nil
}

// Load reads a report written by Save. When the file does not exist the error
// wraps os.ErrNotExist, so a caller can tell a report that was never produced
// from one that is damaged, which is reported as a decoding error.
func Load(path string) (Report, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Report{}, fmt.Errorf("read coverage report %s: %w", path, err)
	}
	var r Report
	if err := json.Unmarshal(data, &r); err != nil {
		return Report{}, fmt.Errorf("decode coverage report %s: %w", path, err)
	}
	return r, nil
}
