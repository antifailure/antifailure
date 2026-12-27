package advisories

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// databaseURL is where OSV publishes its database, one zip file for each
// ecosystem. It needs no key, and OSV sets no limit on reading it. The records
// come from the GitHub Advisory Database, the Python Packaging Advisory Database
// and the Go vulnerability database, each under CC BY 4.0.
const databaseURL = "https://osv-vulnerabilities.storage.googleapis.com"

const (
	npm    = "npm"
	pypi   = "PyPI"
	golang = "Go"

	// patience is how long a run waits for the database, whatever the connection
	// does. It takes under a second on a build machine. A connection that needs
	// longer gets the answer "could not look", and the run goes on.
	patience = 10 * time.Second

	// blockSize is how much one request asks for.
	blockSize = 4 << 20
	// maxDatabase refuses a file too large to be the database.
	maxDatabase = 4 << 30
	// maxRecord bounds one advisory after it is unpacked.
	maxRecord = 16 << 20
	readers   = 8
	attempts  = 3
)

// wanted reports whether an entry of the zip file is one this check reads.
//
// The records of malicious packages, MAL, are left out: they are most of the npm
// file, 187 of its 225 MB. For Go only the Go team's own records are read,
// because the GitHub record of the same problem often has a wider range.
func wanted(eco, entry string) bool {
	if eco == golang {
		return strings.HasPrefix(entry, "GO-")
	}
	return strings.HasSuffix(entry, ".json") && !strings.HasPrefix(entry, "MAL-")
}

// key names a package in one ecosystem.
type key struct{ ecosystem, name string }

type database struct {
	records map[key][]*record
	// broken are the records that could not be read at all, by name. Which package
	// they are about, nobody can say.
	broken []string
	// unsure are the advisories about a package that do not say in a way this check
	// can read which versions they mean.
	unsure       map[key][]string
	hasEcosystem bool
}

// errChanged is a database that was replaced between two requests.
var errChanged = errors.New("the database kept being replaced while it was read")

// load reads the advisories about the packages in names.
//
// The names stay here. What a request says is which ecosystem it is about.
func load(ctx context.Context, client *http.Client, base, eco string, names map[key]bool) (database, error) {
	var err error
	for range attempts {
		var db database
		if db, err = loadOnce(ctx, client, base+"/"+eco+"/all.zip", eco, names); !errors.Is(err, errChanged) {
			return db, err
		}
	}
	return database{}, err
}

func loadOnce(ctx context.Context, client *http.Client, url, eco string, names map[key]bool) (database, error) {
	file := &remoteFile{ctx: ctx, client: client, url: url, blocks: map[int64]*block{}}
	if err := file.open(); err != nil {
		return database{}, err
	}
	archive, err := zip.NewReader(file, file.size)
	if err != nil {
		return database{}, file.reason(err)
	}
	var entries []*zip.File
	for _, f := range archive.File {
		if wanted(eco, f.Name) {
			entries = append(entries, f)
		}
	}
	if len(entries) == 0 {
		return database{}, fmt.Errorf("the %s vulnerability database held no advisories", eco)
	}
	db, err := readRecords(file, entries, names, eco)
	if err == nil && !db.hasEcosystem && len(db.broken) == 0 {
		return database{}, fmt.Errorf("the %s vulnerability database held no records for that ecosystem", eco)
	}
	return db, err
}

// readRecords gives each worker its own stretch of the file, so that the
// stretches are transferred side by side.
func readRecords(file *remoteFile, entries []*zip.File, names map[key]bool, eco string) (database, error) {
	db := database{records: map[key][]*record{}, unsure: map[key][]string{}}
	var mu sync.Mutex
	stretches := slices.Collect(slices.Chunk(entries, len(entries)/readers+1))
	err := each(readers, stretches, func(stretch []*zip.File) error {
		for _, f := range stretch {
			r, err := readRecord(f)
			if err != nil {
				// The transfer failing is a reason to give up. One bad record is not.
				if failed := file.failure(); failed != nil {
					return failed
				}
				mu.Lock()
				db.broken = append(db.broken, strings.TrimSuffix(f.Name, ".json"))
				mu.Unlock()
				continue
			}
			mu.Lock()
			db.add(r, names, eco)
			mu.Unlock()
		}
		return nil
	})
	return db, err
}

func (db *database) add(r *record, names map[key]bool, eco string) {
	if r.Withdrawn != "" {
		return
	}
	for _, a := range r.Affected {
		k := key{a.Package.Ecosystem, normalName(a.Package.Ecosystem, a.Package.Name)}
		if k.ecosystem == eco && k.name != "" {
			db.hasEcosystem = true
		}
		if !names[k] {
			continue
		}
		listed := slices.ContainsFunc(a.Versions, func(v string) bool { return parseVersion(k.ecosystem, v).ok })
		if !listed && !slices.ContainsFunc(a.Ranges, func(span affectedRange) bool { return span.readable(k.ecosystem) }) {
			db.unsure[k] = union(db.unsure[k], []string{r.ID})
		}
		if !slices.Contains(db.records[k], r) {
			db.records[k] = append(db.records[k], r)
		}
	}
}

func readRecord(f *zip.File) (*record, error) {
	body, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(body, maxRecord))
	if err != nil {
		return nil, err
	}
	var r record
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	if r.ID == "" {
		return nil, errors.New("the record has no id")
	}
	if r.Withdrawn == "" && len(r.Affected) == 0 {
		return nil, errors.New("the record names no affected packages")
	}
	return &r, nil
}

// each runs fn over items with a bounded number of workers and returns the
// first error.
func each[T any](workers int, items []T, fn func(T) error) error {
	var (
		wg    sync.WaitGroup
		once  sync.Once
		first error
		work  = make(chan T)
		stop  = make(chan struct{})
	)
	for range min(workers, len(items)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range work {
				if err := fn(item); err != nil {
					once.Do(func() { first = err; close(stop) })
				}
			}
		}()
	}
send:
	for _, item := range items {
		select {
		case work <- item:
		case <-stop:
			break send
		}
	}
	close(work)
	wg.Wait()
	return first
}

// remoteFile reads a file over HTTP a block at a time, so that the part of the
// database nobody needs is never transferred. Every request after the first
// asks for the same version of the file, because OSV replaces it every hour and
// two halves of different files would unpack into nonsense.
type remoteFile struct {
	ctx    context.Context //nolint:containedctx // io.ReaderAt, which the zip reader calls, takes none.
	client *http.Client
	url    string
	size   int64
	etag   string

	mu     sync.Mutex
	blocks map[int64]*block
	err    error
}

// open reads the last blocks of the file, where a zip file keeps its index.
func (r *remoteFile) open() error {
	resp, err := r.get("bytes=0-0")
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	_, total, _ := strings.Cut(resp.Header.Get("Content-Range"), "/")
	size, err := strconv.ParseInt(total, 10, 64)
	if err != nil || size <= 0 || size > maxDatabase {
		return fmt.Errorf("%s did not say how large it is", r.url)
	}
	r.size, r.etag = size, resp.Header.Get("ETag")
	last := (size - 1) / blockSize
	return each(2, []int64{max(last-1, 0), last}, func(n int64) error {
		_, err := r.block(n)
		return err
	})
}

// block is one block of the file, read once however many readers want it.
type block struct {
	once sync.Once
	body []byte
	err  error
}

func (r *remoteFile) block(n int64) ([]byte, error) {
	r.mu.Lock()
	b := r.blocks[n]
	if b == nil {
		b = &block{}
		r.blocks[n] = b
	}
	r.mu.Unlock()
	b.once.Do(func() {
		b.body, b.err = r.read(n*blockSize, min((n+1)*blockSize, r.size))
		if b.err != nil {
			r.mu.Lock()
			r.err = b.err
			r.mu.Unlock()
		}
	})
	return b.body, b.err
}

// read asks for one range, and again when the answer was cut short.
func (r *remoteFile) read(start, end int64) (body []byte, err error) {
	for try := range attempts {
		if try > 0 {
			select {
			case <-r.ctx.Done():
				return nil, unreachable(r.ctx.Err())
			case <-time.After(time.Duration(try) * 200 * time.Millisecond):
			}
		}
		var resp *http.Response
		resp, err = r.get(fmt.Sprintf("bytes=%d-%d", start, end-1))
		if errors.Is(err, errChanged) || errors.Is(err, airgap.ErrSealed) {
			return nil, err
		}
		if err != nil {
			continue
		}
		body, err = io.ReadAll(io.LimitReader(resp.Body, end-start+1))
		_ = resp.Body.Close()
		if err == nil && int64(len(body)) == end-start {
			return body, nil
		}
		err = unreachable(errors.New("the answer was cut short"))
	}
	return nil, err
}

func (r *remoteFile) get(span string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", span)
	if r.etag != "" {
		req.Header.Set("If-Match", r.etag)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, unreachable(airgap.NoAnswer(err))
	}
	if resp.StatusCode == http.StatusPartialContent {
		return resp, nil
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusPreconditionFailed {
		return nil, errChanged
	}
	return nil, unreachable(fmt.Errorf("it answered %d", resp.StatusCode))
}

func unreachable(err error) error {
	return fmt.Errorf("the vulnerability database could not be reached: %w", err)
}

// ReadAt serves the zip reader from the blocks.
func (r *remoteFile) ReadAt(p []byte, off int64) (int, error) {
	done := 0
	for done < len(p) {
		if off >= r.size {
			return done, io.EOF
		}
		body, err := r.block(off / blockSize)
		if err != nil {
			return done, err
		}
		n := copy(p[done:], body[off%blockSize:])
		done, off = done+n, off+int64(n)
	}
	return done, nil
}

func (r *remoteFile) failure() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

// reason prefers why the transfer failed over what the zip reader made of it.
func (r *remoteFile) reason(err error) error {
	if failed := r.failure(); failed != nil {
		return failed
	}
	return fmt.Errorf("the vulnerability database could not be read: %w", err)
}
