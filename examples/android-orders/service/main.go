// Each decision run starts one fresh copy for a single buyer.
package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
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

func handler(save func(evidence) error) http.Handler {
	var mu sync.Mutex
	var orders evidence
	mux := http.NewServeMux()
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Example", "android-orders")
	})
	mux.HandleFunc("/orders", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		const expected = "sku=demo-red"
		body, err := io.ReadAll(io.LimitReader(r.Body, int64(len(expected)+1)))
		mu.Lock()
		defer mu.Unlock()
		orders.Count++
		orders.Wrong = orders.Wrong || err != nil || string(body) != expected
		if save(orders) != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})
	return mux
}

func save(e evidence) error {
	// Rename so a check never reads half a count. Invalidate stale evidence on error.
	data := []byte(fmt.Sprintf("%d %t", e.Count, e.Wrong))
	err := os.WriteFile("/orders.tmp", data, 0600)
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
		data, err := os.ReadFile("/orders.state")
		var e evidence
		if err != nil {
			os.Exit(2)
		}
		if _, err = fmt.Sscanf(string(data), "%d %t", &e.Count, &e.Wrong); err != nil {
			os.Exit(2)
		}
		if !e.check(os.Args[1]) {
			os.Exit(1)
		}
		return
	}
	if save(evidence{}) != nil || http.ListenAndServe(":3000", handler(save)) != nil {
		os.Exit(1)
	}
}
