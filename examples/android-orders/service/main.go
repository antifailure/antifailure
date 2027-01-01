// Each checkout has a separate count, even when the shop stays up.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"sync"
)

type evidence struct {
	Count int
	Wrong bool
}

func (e evidence) check(name string) bool {
	switch name {
	case "received":
		return e.Count > 0
	case "not-repeated":
		return e.Count <= 1
	case "contents":
		return !e.Wrong
	}
	return false
}

type ledger map[string]evidence

func fingerprint(id string) string {
	digest := sha256.Sum256([]byte(id))
	return hex.EncodeToString(digest[:])
}

var checkKey = regexp.MustCompile(`^[a-f0-9]{64}$`)
var runID = regexp.MustCompile(`^[a-f0-9]{32}$`)

func handler(save func(ledger) error) http.Handler {
	var mu sync.Mutex
	runs := ledger{}
	mux := http.NewServeMux()
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Example", "android-orders")
	})
	mux.HandleFunc("/orders", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		id := r.Header.Get("X-Checkout-Run")
		if !runID.MatchString(id) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		const expected = "sku=demo-red"
		body, err := io.ReadAll(io.LimitReader(r.Body, int64(len(expected)+1)))
		mu.Lock()
		defer mu.Unlock()
		key := fingerprint(id)
		orders := runs[key]
		orders.Count++
		orders.Wrong = orders.Wrong || err != nil || string(body) != expected
		runs[key] = orders
		if save(runs) != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})
	return mux
}

func save(runs ledger) error {
	// Rename so a check never reads half a count. Invalidate stale evidence on error.
	data, err := json.Marshal(runs)
	if err != nil {
		return err
	}
	err = os.WriteFile("/orders.tmp", data, 0600)
	if err == nil {
		err = os.Rename("/orders.tmp", "/orders.state")
	}
	if err != nil {
		os.Remove("/orders.state")
	}
	return err
}

func main() {
	if len(os.Args) > 1 {
		if len(os.Args) != 3 || !checkKey.MatchString(os.Args[2]) {
			os.Exit(2)
		}
		data, err := os.ReadFile("/orders.state")
		var runs ledger
		if err != nil || json.Unmarshal(data, &runs) != nil || runs == nil {
			os.Exit(2)
		}
		if !runs[os.Args[2]].check(os.Args[1]) {
			os.Exit(1)
		}
		return
	}
	if save(ledger{}) != nil || http.ListenAndServe(":3000", handler(save)) != nil {
		os.Exit(1)
	}
}
