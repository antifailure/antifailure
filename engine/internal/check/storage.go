package check

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/lock"
)

// One local recording shares this allowance across all its selections.
// Reserve both 1 MiB inputs (observation and delivery slots) plus room for
// the path, JSON wrapping, call marker and two status records.
const (
	maxRunBytes int64 = 64 << 20
	callReserve int64 = 3 << 20
)

type runStorage struct {
	limit, used int64
	sizes       map[string]int64
}

func (r *Runner) recordingDir(run string) string {
	return filepath.Join(r.CacheDir, "journey-v1", fmt.Sprintf("run-%x", sha256.Sum256([]byte(run))))
}

func (r *Runner) lockRecording(run string) (*lock.Lock, error) {
	dir := r.recordingDir(run)
	if err := ensurePrivateDir(filepath.Dir(dir)); err != nil {
		return nil, err
	}
	return lock.Acquire(dir+".lock", clock.Real{}, "record journey")
}

// Keep an existing flat recording in place. Charge all flat entries
// conservatively and never remove staging files outside the private run.
func (r *Runner) localRecordingDir(run, name string) string {
	dir := r.recordingDir(run)
	flat := filepath.Dir(dir)
	if _, err := os.Lstat(entryPath(flat, name)); !os.IsNotExist(err) {
		return flat
	}
	return dir
}

func (c *checkpoint) account(limit int64, private bool) error {
	if limit <= 0 || limit > maxRunBytes {
		limit = maxRunBytes
	}
	b := &runStorage{limit: limit, sizes: map[string]int64{}}
	files, err := os.ReadDir(c.dir)
	if err != nil {
		return err
	}
	for _, file := range files {
		if !private && file.IsDir() {
			continue
		}
		info, err := file.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unexpected checkpoint file")
		}
		path := filepath.Join(c.dir, file.Name())
		if private && strings.HasPrefix(file.Name(), ".tmp-") {
			// No other writer can be replacing an entry while we hold the lock.
			if err := os.Remove(path); err != nil {
				return err
			}
			continue
		}
		b.used += info.Size()
		b.sizes[path] = info.Size()
	}
	c.storage = b
	return nil
}

func (c *checkpoint) canStart() bool {
	if c == nil || c.storage == nil {
		return true
	}
	b := c.storage
	// The previous checkpoint stays until the replacement is complete.
	return !c.writeFailed && b.limit-b.used >= b.sizes[entryPath(c.dir, c.entry.Name)]+callReserve
}

func (c *checkpoint) write(e cacheEntry) error {
	return storeEntry(c.dir, e, c.key, c.storage)
}
