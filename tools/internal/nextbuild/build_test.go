package nextbuild

import (
	"regexp"
	"slices"
	"testing"
)

func TestClassAttrsMatchesPreviousPattern(t *testing.T) {
	pattern := regexp.MustCompile(`class="([^"]*)"`)
	for _, html := range []string{
		`class=""class="one two" data-class="three" class="unfinished`,
		"<p class=\"one\ntwo\"> class='ignored' CLASS=\"ignored\"",
		`<div class="grid"><span class="grid"></span></div>`,
	} {
		var want []string
		for _, match := range pattern.FindAllStringSubmatch(html, -1) {
			want = append(want, match[1])
		}
		if got := slices.Collect(ClassAttrs(html)); !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", html, got, want)
		}
	}
}
