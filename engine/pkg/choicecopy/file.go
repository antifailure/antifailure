// Package choicecopy supports a disposable, single-client local service whose
// entire synthetic state lives in one file. It is not for shared servers,
// background writers, live databases or services with external effects.
package choicecopy

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sync"
)

const prefix = "/.well-known/af/choices/"

var copyID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// File wraps a local service that declares AF_CHOICE_COPIES=local-v1.
// Use a private scratch directory and immutable synthetic seed. The handler
// must finish all writes before returning and use only its supplied file.
// Each copy remains in scratch for inspection. Normal traffic outside an
// attempt uses ordinary, never the seed. Run only one job on this service.
func File(seed []byte, scratch string, ordinary http.Handler, serve func(http.ResponseWriter, *http.Request, string)) http.Handler {
	initial := append([]byte(nil), seed...)
	var mu sync.Mutex
	var active, file string
	var observed bool
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		id := r.Header.Get("AF-Choice-Copy")
		if r.URL.Path != prefix+"open" && r.URL.Path != prefix+"seal" {
			if active == "" {
				ordinary.ServeHTTP(w, r)
				return
			}
			serve(w, r, file)
			observed = true
			return
		}
		if r.Method != http.MethodPost || !copyID.MatchString(id) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path == prefix+"open" {
			if active != "" {
				w.WriteHeader(http.StatusConflict)
				return
			}
			f, err := os.CreateTemp(scratch, "choice-*")
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, err = f.Write(initial)
			if f.Close() != nil || err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			active, file, observed = id, f.Name(), false
		} else {
			if active != id {
				w.WriteHeader(http.StatusConflict)
				return
			}
			active = ""
			if !observed {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
		}
		state, err := os.ReadFile(file)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("AF-Choice-Copy", id)
		w.Header().Set("AF-Choice-Digest", fmt.Sprintf("%x", sha256.Sum256(state)))
		w.WriteHeader(http.StatusNoContent)
	})
}
