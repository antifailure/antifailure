package main

import (
	"strings"
	"testing"
)

func BenchmarkPage(b *testing.B) {
	html := strings.Repeat(`<div class="grid gap-2 text-black">item</div>`, 1000)
	b.ReportAllocs()
	for b.Loop() {
		used := map[string]bool{}
		n, found := scanHTML("app", "index.html", html, used)
		if n != 1000 || len(found) != 0 || len(used) != 3 {
			b.Fatal(n, found, used)
		}
	}
}
