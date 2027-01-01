package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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
			h := handler(func(v evidence) error { e = v; return nil })
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ready", nil))
			for _, body := range tc.bodies {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(body)))
				if w.Code != 200 {
					t.Fatal(w.Code)
				}
			}
			if got := [3]bool{e.check("received"), e.check("not-repeated"), e.check("contents")}; got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
