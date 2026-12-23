package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestTheAnswerOfAReportIsKeptAboveTheLastLines(t *testing.T) {
	long := func(word string, n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "%s %d\n", word, i)
		}
		return b.String()
	}
	report := "### Antifailure: Not ready to merge\n1 problem to fix.\n<details><summary>rest</summary>\n"
	got := excerpt(long("before", 5)+report+long("rest", 40), 10)
	want := append([]string{
		"### Antifailure: Not ready to merge", "1 problem to fix.",
		"(31 lines are left out here. The whole report is in the dogfood-report artifact.)",
	}, strings.Split(strings.TrimSpace(long("rest", 40)), "\n")[30:]...)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Nothing is repeated when the last lines already hold the answer.
	short := excerpt(report+long("rest", 3), 10)
	if n := strings.Count(strings.Join(short, "\n"), "### Antifailure"); n != 1 {
		t.Fatalf("the answer is there %d times", n)
	}
	// The same when lines before the answer were cut and the answer was not.
	late := excerpt(long("before", 20)+report+long("rest", 3), 10)
	if n := strings.Count(strings.Join(late, "\n"), "### Antifailure"); n != 1 || len(late) != 10 {
		t.Fatalf("the answer is there %d times in %d lines", n, len(late))
	}
	// A step without a report keeps its last lines, as before.
	if got := excerpt(long("line", 40), 10); len(got) != 10 || got[9] != "line 39" {
		t.Fatalf("got %q", got)
	}
	// An answer with very many problems does not fill the log.
	if got := excerpt("### Antifailure: Not ready to merge\n"+long("problem", 500), 10); len(got) != 21 {
		t.Fatalf("got %d lines", len(got))
	}
}
