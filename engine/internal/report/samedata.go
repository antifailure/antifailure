package report

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/urlshape"
)

// PageChange is one thing that a page says differently with the change, for the same
// person. It is a question and never a problem: a total that was put right looks exactly
// like one that was put wrong.
type PageChange struct {
	// Kind is value, cells, rows_missing, page, PageListEmpty or PageAlmostEmpty.
	Kind   string `json:"kind"`
	Page   string `json:"page"`
	Person string `json:"person,omitempty"`
	// Label is what stands beside the value, or the head of its column. Named says that
	// the page wrote it as a label and that it stands in the project's own files, so that it
	// is not somebody's name. Only then is it shared.
	Label string `json:"label,omitempty"`
	Named bool   `json:"named,omitempty"`
	// Before and After are what was read.
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	// Rows is how many entries it is about, and Of how many there were.
	Rows int `json:"rows,omitempty"`
	Of   int `json:"of,omitempty"`
	// More is how many other pages say the same.
	More int `json:"more,omitempty"`
	// What is a whole statement in our own words, for the kind page.
	What string `json:"what,omitempty"`
	// Words are the application's own, such as the name of a row.
	Words string `json:"words,omitempty"`
}

// These two questions keep a run from being ready, because what broke looks the same as what
// somebody meant. PageListEmpty is a list with no rows left, while no table was found with
// fewer rows. PageAlmostEmpty is a page with almost no text left, and a new line in it.
const (
	PageListEmpty   = "list_empty"
	PageAlmostEmpty = "page_empty"
)

// number is a count, an amount or a share as people write one. Digits that are parted
// in another way, or that begin with a zero, are as likely a telephone or a card.
// Three letters after a number are only a currency when they are in the list: 12 MAR is a date.
var number = regexp.MustCompile(`^[$€£¥]?\s?-?[$€£¥]?(?:0|[1-9]\d{0,2}(?:[,']\d{3})+|[1-9]\d{0,6})(?:[.,]\d{1,2})?\s?(?:%|[$€£¥]|USD|EUR|GBP|CHF|JPY|CNY|INR|CAD|AUD|SEK|NOK|DKK|PLN)?$`)

// plain is what else says nothing about a person: a part of a whole, a time of the day, how
// long something took and how large it is. A date stays out, because it can be a birthday.
// Without a space on both sides of its slash a part can be a date as well.
var plain = regexp.MustCompile(strings.ReplaceAll(`^(?:#\s/\s#|(?:[01]?\d|2[0-3]):[0-5]\d(?::[0-5]\d)?(?:\s?[AaPp][Mm])?|(?:#\s?(?:ms|s|secs?|seconds?|m|mins?|minutes?|h|hrs?|hours?|d|days?|weeks?)(?:\s|$))+(?:ago)?|#\s?(?:[kKMGT]i?B?|B))$`, "#", `(?:0|[1-9]\d{0,2}(?:[,']\d{3})+|[1-9]\d{0,4})(?:[.,]\d{1,2})?`))

// ForSharing keeps numbers, the names of columns and counts. Every other word on a page
// can be about somebody.
func (c PageChange) ForSharing() PageChange {
	c.Words, c.Page = "", urlshape.Public(c.Page)
	if !c.Named {
		c.Label = ""
	}
	open := func(s string) bool { return number.MatchString(s) || plain.MatchString(s) }
	if !open(c.Before) || !open(c.After) {
		c.Before, c.After = "", ""
	}
	return c
}

// Says is the change as one sentence. What may not be shared is already gone from a
// report that is shared.
func (c PageChange) Says() string {
	page := codeSpan(c.Page)
	who := ""
	if c.Person != "" {
		who = " for " + prose(c.Person)
	}
	what := "A number"
	if c.Kind == "cells" {
		what = "A column"
	}
	if c.Label != "" {
		what = "**" + prose(c.Label) + "**"
	}
	const hidden = "The two values can be about somebody, so only `af ci` on your own computer shows them"
	from := "it says something else now. " + hidden
	if c.Before != "" {
		from = fmt.Sprintf("**%s** before, **%s** now", prose(c.Before), prose(c.After))
	}
	var s string
	switch c.Kind {
	case "cells":
		s = fmt.Sprintf("%s on %s%s is different in %d of %s", what, page, who, c.Rows, plural(c.Of, "row", "rows"))
		if c.Before != "" {
			s += ". One of them: " + from
		} else {
			s += ". " + hidden
		}
	case "rows_missing":
		s = fmt.Sprintf("%d of %s in a list on %s%s are gone", c.Rows, plural(c.Of, "row", "rows"), page, who)
	case PageListEmpty:
		s = fmt.Sprintf("%s%s has a list that is empty now and had %s before. No table in the database was found with fewer rows", page, who, plural(c.Of, "row", "rows"))
	case PageAlmostEmpty:
		s = fmt.Sprintf("%s%s has almost no text now, and a line that it did not have before", page, who)
	case "page":
		s = fmt.Sprintf("%s%s %s", page, who, c.What)
	default:
		s = fmt.Sprintf("%s on %s%s: %s", what, page, who, from)
	}
	if c.Words != "" {
		s += " (" + prose(c.Words) + ")"
	}
	if c.More > 0 {
		s += ", and the same on " + plural(c.More, "more page", "more pages")
	}
	accept := ""
	switch c.Kind {
	case PageListEmpty:
		s += ". A new filter looks the same as a list that broke"
		accept = "list_emptied"
	case PageAlmostEmpty:
		s += ". A page that asks people to sign in looks the same as a page that broke"
		accept = "page_lost"
	}
	if accept != "" {
		s += ", so somebody has to look. If it is meant, add kind " + accept + ", path " + page + " and a reason under ui.ignore in antifailure.yaml"
	}
	return s + "."
}

// mostQuestions is how many are asked above the fold. Nobody reads a long list, and the
// numbers come first.
const mostQuestions = 5

// questionSection stands directly under the answer, because the answer can be "ready".
func (r Run) questionSection() string {
	if len(r.PageChanges) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("**The pages say something else than before this change. Did you mean to?**\n\n")
	for _, c := range r.PageChanges[:min(mostQuestions, len(r.PageChanges))] {
		b.WriteString("- " + c.Says() + "\n")
	}
	if n := len(r.PageChanges) - mostQuestions; n > 0 {
		fmt.Fprintf(&b, "- And %d more, listed below.\n", n)
	}
	return b.String() + "\n"
}

// moreQuestions are the rest of them, under the fold.
func (r Run) moreQuestions() string {
	if len(r.PageChanges) <= mostQuestions {
		return ""
	}
	var b strings.Builder
	b.WriteString("**More that the pages say differently**\n\n")
	for _, c := range r.PageChanges[mostQuestions:] {
		b.WriteString("- " + c.Says() + "\n")
	}
	return b.String() + "\n"
}

// toRead is what the sentence under the answer adds, so that "ready" cannot hide a
// question. The answer itself keeps its words, because other programs know them.
func (r Run) toRead() string {
	if len(r.PageChanges) == 0 {
		return ""
	}
	return " " + plural(len(r.PageChanges), "change", "changes") + " to read."
}

func sharedPageChanges(in []PageChange) []PageChange {
	var out []PageChange
	for _, c := range in {
		// Two that differ only in words that are not shared read as one said twice.
		if c = c.ForSharing(); !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}
