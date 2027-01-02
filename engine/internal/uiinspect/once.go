package uiinspect

import (
	"fmt"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/report"
)

// once joins the findings that are one error on several pages. It is done last, when every
// page has its own level and its own answer from the target branch, so an error that is new
// on one page stays new, however many pages had it before.
//
// The one that weighs most speaks for all and names every page, with what is known of each.
// first is, for each finding, the one that speaks for it, which is itself when it is alone.
func once(r *Report, kept []Finding, each []report.Finding) (first []int) {
	first = make([]int, len(kept))
	groups, order := map[string][]int{}, []string{}
	for i, f := range kept {
		first[i] = i
		if f.Same == "" || each[i].Level == report.LevelIgnore {
			continue
		}
		// A page that did not get what it asked for has a question, and not the same defect.
		key := f.Same + "\n" + withheld(r, f)
		if len(groups[key]) == 0 {
			order = append(order, key)
		}
		groups[key] = append(groups[key], i)
	}
	for _, key := range order {
		group := groups[key]
		if len(group) == 1 {
			continue
		}
		lead := slices.MinFunc(group, func(a, b int) int { return weight(each[a]) - weight(each[b]) })
		others := map[string]bool{}
		for _, i := range group {
			first[i] = lead
			if kept[i].URL != kept[lead].URL {
				others[kept[i].URL] = true
			}
		}
		switch n := len(others); {
		case n == 1:
			each[lead].Title += " and 1 other page"
		case n > 1:
			each[lead].Title += fmt.Sprintf(" and %d other pages", n)
		default:
			continue
		}
		// Keep the page list separate from the comment's limit on error text.
		each[lead].Detail = pagesOf(kept, each, group) + "\n" + each[lead].Detail
	}
	return first
}

// weight puts what stops the change first, then what nobody could tell, then what is older.
func weight(f report.Finding) int {
	switch {
	case f.Level == report.LevelFail && !f.NotChecked:
		return 0
	case f.Level == report.LevelFail:
		return 1
	case f.NotChecked:
		return 2
	case !f.Older:
		return 3
	}
	return 4
}

// pagesOf names every page of one error, with what the target branch said of each.
func pagesOf(kept []Finding, each []report.Finding, group []int) string {
	const isNew, unknown, older, rest = "It is new on ", "Nobody could tell whether it is new on ", "It was there before this change on ", "It is also on "
	pages, named := map[string][]string{}, map[string]bool{}
	// A page that shows it twice is named once, with the answer that weighs most.
	group = slices.SortedStableFunc(slices.Values(group), func(a, b int) int { return weight(each[a]) - weight(each[b]) })
	for _, i := range group {
		if named[kept[i].URL] {
			continue
		}
		named[kept[i].URL] = true
		said := rest
		switch a := kept[i].Before; {
		case a != nil && a.Before == BeforeNotSeen:
			said = isNew
		case each[i].Older:
			said = older
		case a != nil:
			said = unknown
		}
		pages[said] = append(pages[said], kept[i].URL)
	}
	var out []string
	for _, said := range []string{isNew, unknown, older, rest} {
		if list := pages[said]; len(list) > 0 {
			if len(pages) == 1 {
				said = "The same error is on "
			}
			out = append(out, said+strings.Join(list, ", ")+".")
		}
	}
	return strings.Join(out, " ")
}
