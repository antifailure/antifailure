package main

import "testing"

func TestExactTieKeepsFirstVerdict(t *testing.T) {
	first := run{Path: ciWorkflow, Event: "push", ID: 1, Status: "completed", Conclusion: "failure"}
	second := first
	second.Conclusion = "success"
	if got, _, _ := decide([]run{first, second}, ciWorkflow); got != refuse {
		t.Fatal("a later duplicate replaced the first verdict")
	}
}

func BenchmarkDecidePage(b *testing.B) {
	runs := make([]run, 100)
	for i := range runs {
		runs[i] = run{ID: int64(i), Path: ciWorkflow, Event: "push", Status: "completed", Conclusion: "success"}
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, _, latest := decide(runs, ciWorkflow); latest.ID != 99 {
			b.Fatal(latest)
		}
	}
}
