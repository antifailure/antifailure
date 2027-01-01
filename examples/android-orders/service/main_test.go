package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const first = "0123456789abcdef0123456789abcdef"

func submit(h http.Handler, id, body string) int {
	r := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(body))
	r.Header.Set("X-Checkout-Run", id)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func TestSeparateCheckouts(t *testing.T) {
	const second = "fedcba9876543210fedcba9876543210"
	const red = "sku=demo-red"
	var runs ledger
	h := handler(func(v ledger) error { runs = v; return nil })
	if submit(h, first, red) != 200 || runs[fingerprint(second)].check("received") {
		t.Fatal("old order satisfied a new checkout")
	}
	if _, raw := runs[first]; raw || len(runs) != 1 || !runs[fingerprint(first)].check("received") {
		t.Fatal("expected only the checkout fingerprint")
	}
	if submit(h, second, red) != 200 || submit(h, first, "sku=demo-blue") != 200 {
		t.Fatal("could not record interleaved submissions")
	}
	if runs[fingerprint(first)] != (evidence{Count: 2, Wrong: true}) || runs[fingerprint(second)] != (evidence{Count: 1}) {
		t.Fatal("late duplicate affected a different checkout")
	}
	for _, id := range []string{"", "invalid"} {
		if submit(h, id, red) != 400 || len(runs) != 2 {
			t.Fatal("unscoped order was accepted")
		}
	}
}

func TestConcurrentCheckouts(t *testing.T) {
	const second = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	var runs ledger
	h := handler(func(v ledger) error { runs = v; return nil })
	start := make(chan struct{})
	done := make(chan int, 2)
	for id, body := range map[string]string{first: "sku=demo-red", second: "sku=demo-blue"} {
		go func() {
			<-start
			done <- submit(h, id, body)
		}()
	}
	close(start)
	for range 2 {
		if code := <-done; code != 200 {
			t.Errorf("submission status %d", code)
		}
	}
	if runs[fingerprint(first)] != (evidence{Count: 1}) || runs[fingerprint(second)] != (evidence{Count: 1, Wrong: true}) {
		t.Fatal("concurrent checkouts shared evidence")
	}
}

func TestOrderChecks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bodies []string
		want   [3]bool
	}{
		{"missing", nil, [3]bool{false, true, true}},
		{"one", []string{"sku=demo-red"}, [3]bool{true, true, true}},
		{"duplicate", []string{"sku=demo-red", "sku=demo-red"}, [3]bool{true, false, true}},
		{"wrong", []string{"sku=demo-red-extra"}, [3]bool{true, true, false}},
		{"wrong first", []string{"sku=demo-blue", "sku=demo-red"}, [3]bool{true, false, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var e evidence
			h := handler(func(v ledger) error { e = v[fingerprint(first)]; return nil })
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ready", nil))
			for _, body := range tc.bodies {
				if code := submit(h, first, body); code != 200 {
					t.Fatal(code)
				}
			}
			if got := [3]bool{e.check("received"), e.check("not-repeated"), e.check("contents")}; got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEvidenceArguments(t *testing.T) {
	const flag = "--af-evidence-v1"
	args := []string{"/orders", "received", "checkout"}
	if !checkArgs(args) || !checkArgs(append(args, flag)) {
		t.Fatal("valid check rejected")
	}
	for _, invalid := range [][]string{args[:2], append(args, "unexpected"), append(args, flag, "extra")} {
		if checkArgs(invalid) {
			t.Fatal("unexpected arguments accepted")
		}
	}
}

func TestCurrentOrderEvidence(t *testing.T) {
	const prior = `{"previous":{"Count":1,"Wrong":false}`
	missing, readable := readOrder([]byte(prior+"}"), "checkout")
	if !readable || missing.check("received") {
		t.Fatal("an older order concealed a missing order")
	}
	current := prior + `,"checkout":`
	for _, invalid := range []string{"", "null", "{", current + "null}", current + `{"Count":1}}`, current + `{"Wrong":false}}`} {
		if _, ok := readOrder([]byte(invalid), "checkout"); ok {
			t.Fatal("unreadable evidence accepted")
		}
	}
	for range 2 {
		got, ok := readOrder([]byte(current+`{"Count":1,"Wrong":false}}`), "checkout")
		if !ok || got != (evidence{Count: 1}) {
			t.Fatal("correct order unavailable")
		}
	}
}
