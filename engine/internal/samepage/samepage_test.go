package samepage_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/samepage"
)

// orders is a page with a list of n orders, and a total beside it.
func orders(n int, total string) samepage.Read {
	r := samepage.Read{Answer: "met", Status: 200, Landed: "/orders", Text: strings.Repeat("Orders of this shop. ", 20)}
	r.Facts = append(r.Facts, samepage.Fact{Kind: "pair", Place: "Orders", Label: "Revenue", Value: total})
	for i := range n {
		row := fmt.Sprintf("/orders/%d", i+1)
		r.Facts = append(r.Facts,
			samepage.Fact{Kind: "cell", Place: "Orders", Label: "Customer", Row: row, Value: fmt.Sprintf("Customer%c", 'A'+i), Named: true},
			samepage.Fact{Kind: "cell", Place: "Orders", Label: "Total", Row: row, Value: fmt.Sprintf("%d.00", 10+i), Named: true})
		r.Text += fmt.Sprintf(" Customer%c", 'A'+i)
	}
	return r
}

func with(r samepage.Read, edit func(*samepage.Read)) samepage.Read {
	r.Facts = append([]samepage.Fact{}, r.Facts...)
	edit(&r)
	return r
}

func side(rows int64, reads ...samepage.Read) *samepage.Side {
	return &samepage.Side{Visits: []samepage.Visit{{Address: "/orders", Route: "/orders", Reads: reads}}, Rows: map[string]int64{"public.orders": rows}}
}

func twice(rows int64, r samepage.Read) *samepage.Side { return side(rows, r, r) }

func kinds(r samepage.Result) (out []string) {
	for _, p := range r.Problems {
		if p.Undecided {
			p.Kind += "?"
		}
		out = append(out, p.Kind)
	}
	return out
}

func asked(r samepage.Result) (out []string) {
	for _, q := range r.Questions {
		out = append(out, q.Kind)
	}
	return out
}

func TestCompare_TheSamePageSaysNothing(t *testing.T) {
	got := samepage.Compare(twice(6, orders(6, "75.00")), twice(6, orders(6, "75.00")))
	require.Empty(t, got.Problems)
	require.Empty(t, got.Questions)
	require.Equal(t, 1, got.Pages, "a page that nobody compared would say nothing as well")
}

func TestCompare_ANumberIsAQuestionAndNoProblem(t *testing.T) {
	got := samepage.Compare(twice(6, orders(6, "82.50")), twice(6, orders(6, "75.00")))
	require.Empty(t, got.Problems)
	require.Equal(t, []report.PageChange{{Kind: "value", Page: "/orders", Label: "Revenue", Before: "75.00", After: "82.50"}}, got.Questions)
}

func TestCompare_ANumberInRowsIsToldOnce(t *testing.T) {
	off := with(orders(6, "75.00"), func(r *samepage.Read) {
		for i := range r.Facts {
			if r.Facts[i].Label == "Total" {
				r.Facts[i].Value = "1.00"
			}
		}
	})
	got := samepage.Compare(twice(6, off), twice(6, orders(6, "75.00")))
	require.Len(t, got.Questions, 1)
	q := got.Questions[0]
	require.Equal(t, []any{"cells", "Total", 6, 6, "10.00", "1.00"}, []any{q.Kind, q.Label, q.Rows, q.Of, q.Before, q.After})
}

func TestCompare_ADeadPage(t *testing.T) {
	well := orders(6, "75.00")
	broken := samepage.Read{Answer: "met", Status: 500, Landed: "/orders"}
	silent := samepage.Read{Answer: "not_met"}
	blank := samepage.Read{Answer: "met", Status: 200, Landed: "/orders", Text: "Orders"}
	none := samepage.Read{Answer: "none"}
	for name, c := range map[string]struct {
		change, base []samepage.Read
		problems     []string
		unsure       int
		pages        int
	}{
		"an error each time":              {[]samepage.Read{broken, broken}, []samepage.Read{well, well}, []string{"page_lost"}, 0, 1},
		"no answer each time":             {[]samepage.Read{silent, silent}, []samepage.Read{well, well}, []string{"page_lost"}, 0, 1},
		"almost empty each time":          {[]samepage.Read{blank, blank}, []samepage.Read{well, well}, []string{"page_lost"}, 0, 1},
		"an error the first time only":    {[]samepage.Read{broken, well}, []samepage.Read{well, well}, nil, 1, 0},
		"an error the second time only":   {[]samepage.Read{well, broken}, []samepage.Read{well, well}, nil, 1, 0},
		"an error once before the change": {[]samepage.Read{broken, broken}, []samepage.Read{well, broken}, nil, 0, 0},
		"an error before the change":      {[]samepage.Read{broken, broken}, []samepage.Read{broken, broken}, nil, 0, 0},
		"it hangs with the change":        {[]samepage.Read{none, none}, []samepage.Read{well, well}, nil, 1, 0},
		"it hangs one time":               {[]samepage.Read{none, broken}, []samepage.Read{well, well}, nil, 1, 0},
		"it hung before as well":          {[]samepage.Read{none, none}, []samepage.Read{none, none}, nil, 0, 0},
		"it was not well before":          {[]samepage.Read{none, none}, []samepage.Read{broken, broken}, nil, 0, 0},
		"nobody knows about the base":     {[]samepage.Read{broken, broken}, []samepage.Read{well, none}, nil, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			got := samepage.Compare(side(6, c.change...), side(6, c.base...))
			require.Equal(t, c.problems, kinds(got))
			require.Len(t, got.Unsure, c.unsure)
			require.Equal(t, c.pages, got.Pages)
			require.Empty(t, got.Questions)
			if len(got.Unsure) > 0 {
				require.Equal(t, "/orders", got.Unsure[0].Where)
			}
			if c.pages+c.unsure == 0 {
				require.Len(t, got.Skipped, 1, "a page that was not compared has to be counted")
			}
		})
	}
}

func TestCompare_AnEmptiedListNeedsProof(t *testing.T) {
	says := with(orders(0, "75.00"), func(r *samepage.Read) { r.Empty, r.Text = []string{"No orders yet"}, r.Text+"No orders yet" })
	fails := with(orders(0, "75.00"), func(r *samepage.Read) {
		r.Failure, r.Text = []string{"Could not load orders"}, r.Text+"Could not load orders"
	})
	silent := orders(0, "75.00")
	full := orders(6, "75.00")
	cards := with(orders(0, "75.00"), func(r *samepage.Read) { r.Text, r.Empty = full.Text, []string{"No orders yet"} })
	always := with(full, func(r *samepage.Read) { r.Text += "No orders yet" })
	unread := twice(6, says)
	unread.Rows = nil
	unreadBase := twice(6, full)
	unreadBase.Rows = nil
	for name, c := range map[string]struct {
		change, base *samepage.Side
		problems     []string
		questions    []string
	}{
		"it says that there is nothing":      {twice(6, says), twice(6, full), []string{"list_emptied?"}, nil},
		"it says that something failed":      {twice(6, fails), twice(6, full), []string{"list_emptied"}, nil},
		"more rows with the change":          {twice(7, says), twice(6, full), []string{"list_emptied?"}, nil},
		"somebody took the list away":        {twice(6, silent), twice(6, full), nil, []string{"rows_missing"}},
		"the rows are gone from the table":   {twice(5, says), twice(6, full), nil, []string{"rows_missing"}},
		"nobody counted the rows":            {unread, twice(6, full), nil, []string{"rows_missing"}},
		"nobody counted them before":         {twice(6, says), unreadBase, nil, []string{"rows_missing"}},
		"the rows stand elsewhere now":       {twice(6, cards), twice(6, full), nil, nil},
		"it said the same before":            {twice(6, says), twice(6, always), nil, []string{"rows_missing"}},
		"it was empty only once":             {side(6, says, full), twice(6, full), nil, nil},
		"it was not there twice on the base": {twice(6, says), side(6, full, says), nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got := samepage.Compare(c.change, c.base)
			require.Equal(t, c.problems, kinds(got))
			require.Equal(t, c.questions, asked(got))
			for _, p := range got.Problems {
				require.Contains(t, p.Detail, "showed entries (6)")
				require.Equal(t, 6, p.Rows)
				require.NotContains(t, p.Detail+p.Title, "Orders", "a word of the page may stand only in Quoted")
			}
		})
	}
}

func TestCompare_WhatMovesByItselfIsLeftOutAndCounted(t *testing.T) {
	a, b, c := orders(6, "75.00"), orders(6, "76.00"), orders(6, "99.00")
	for name, sides := range map[string][2]*samepage.Side{
		"on the base": {twice(6, c), side(6, a, b)},
		"here":        {side(6, c, b), twice(6, a)},
	} {
		got := samepage.Compare(sides[0], sides[1])
		require.Empty(t, got.Questions, name)
		require.Equal(t, 1, got.Moving, name)
	}
	// Only that place. Another one on the same page is still compared.
	other := with(c, func(r *samepage.Read) { r.Facts[2].Value = "1.00" })
	require.Equal(t, []string{"cells"}, asked(samepage.Compare(twice(6, other), side(6, a, b))))

	// With most of the page moving, nothing is said about the rest of it.
	shaken := with(a, func(r *samepage.Read) {
		for i := range r.Facts {
			r.Facts[i].Value += "0"
		}
	})
	got := samepage.Compare(twice(6, c), side(6, a, shaken))
	require.Empty(t, got.Questions)
	require.Equal(t, 0, got.Pages)
	require.Len(t, got.Skipped, 1)
}

// The list has other rows at each opening, so what is lost or different in it is not told. The
// places of the rows that come and go are counted too: two columns of six rows.
func TestCompare_AListThatMovesIsCounted(t *testing.T) {
	page := func(rows int, note string) samepage.Read {
		return with(orders(rows, "75.00"), func(r *samepage.Read) {
			r.Facts = append(r.Facts, samepage.Fact{Kind: "cell", Place: "Orders", Label: "Pieces", Row: "/orders/1", Value: note})
			for i := range 40 {
				r.Facts = append(r.Facts, samepage.Fact{Kind: "line", Label: fmt.Sprint("part ", i), Value: "1"})
			}
		})
	}
	for name, change := range map[string]*samepage.Side{
		"rows are lost":            side(6, page(4, "1"), page(5, "1")),
		"a row says something new": side(6, page(6, "2"), page(5, "2")),
	} {
		got := samepage.Compare(change, twice(6, page(6, "1")))
		require.Empty(t, got.Questions, name)
		require.Equal(t, []int{1, 12 + 1}, []int{got.Pages, got.Moving}, name)
	}
}

// What comes after the last line that was read is not known, on either side.
func TestCompare_APageThatIsTooLongIsNotCompared(t *testing.T) {
	long := func(facts int, sum string) samepage.Read {
		return with(orders(6, sum), func(r *samepage.Read) {
			for i := len(r.Facts); i < facts; i++ {
				r.Facts = append(r.Facts, samepage.Fact{Kind: "line", Label: fmt.Sprint("part ", i), Value: "1"})
			}
		})
	}
	whole, full := samepage.MostFacts-1, samepage.MostFacts
	for name, c := range map[string]struct{ change, base, pages, asked int }{
		"both are read to the end": {whole, whole, 1, 1},
		"the change is cut":        {full, whole, 0, 0},
		"the base is cut":          {whole, full, 0, 0},
	} {
		got := samepage.Compare(twice(6, long(c.change, "82.50")), twice(6, long(c.base, "75.00")))
		require.Equal(t, []int{c.pages, c.asked}, []int{got.Pages, len(got.Questions)}, name)
		if c.pages == 0 {
			require.Equal(t, map[string][]string{"say more than we read": {"/orders"}}, got.Skipped, name)
		}
	}
	// An error is one, however long the page was.
	broken := samepage.Read{Answer: "met", Status: 500, Landed: "/orders"}
	require.Equal(t, []string{"page_lost"}, kinds(samepage.Compare(twice(6, broken), twice(6, long(full, "75.00")))))

	runner, err := os.ReadFile(filepath.Join("..", "..", "..", "runner", "src", "pages", "facts.ts"))
	require.NoError(t, err)
	require.Contains(t, string(runner), "MOST_FACTS = 4_000;")
	require.Equal(t, 4_000, samepage.MostFacts, "the two have to agree")
}

func TestCompare_Rows(t *testing.T) {
	base := orders(6, "75.00")
	renamed := with(base, func(r *samepage.Read) {
		for i := range r.Facts {
			if r.Facts[i].Row != "" {
				r.Facts[i].Row = "key-" + r.Facts[i].Value + r.Facts[i].Row
			}
		}
		for i := 1; i < len(r.Facts); i += 2 {
			r.Facts[i+1].Row = r.Facts[i].Row
		}
	})
	turned := with(base, func(r *samepage.Read) {
		for i, j := 1, len(r.Facts)-1; i < j; i, j = i+1, j-1 {
			r.Facts[i], r.Facts[j] = r.Facts[j], r.Facts[i]
		}
	})
	for name, c := range map[string]struct {
		change samepage.Read
		want   []string
	}{
		"fewer":            {orders(4, "75.00"), []string{"rows_missing"}},
		"more":             {orders(8, "75.00"), nil},
		"with other keys":  {renamed, nil},
		"in another order": {turned, nil},
	} {
		require.Equal(t, c.want, asked(samepage.Compare(twice(6, c.change), twice(6, base))), name)
	}
	// Beside much that stays, so that the page itself is steady enough.
	large := func(rows int) samepage.Read {
		return with(orders(rows, "75.00"), func(r *samepage.Read) {
			for i := range 40 {
				r.Facts = append(r.Facts, samepage.Fact{Kind: "pair", Label: fmt.Sprint("Part ", i), Value: "1"})
			}
		})
	}
	require.Equal(t, []string{"rows_missing"}, asked(samepage.Compare(twice(6, large(5)), twice(6, large(6)))))
	require.Empty(t, asked(samepage.Compare(side(6, large(5), large(6)), twice(6, large(6)))), "gone one time of two")
	require.Empty(t, asked(samepage.Compare(twice(6, large(5)), side(6, large(6), large(5)))), "there one time of two")
	q := samepage.Compare(twice(6, orders(4, "75.00")), twice(6, base)).Questions[0]
	require.Equal(t, []int{2, 6}, []int{q.Rows, q.Of})
}

func TestCompare_WhereAPageLeads(t *testing.T) {
	base := twice(6, orders(6, "75.00"))
	missing := twice(6, samepage.Read{Answer: "met", Status: 404, Landed: "/orders"})
	require.Equal(t, []string{"page"}, asked(samepage.Compare(missing, base)))
	refused := samepage.Compare(twice(6, samepage.Read{Answer: "met", Status: 403, Landed: "/orders"}), base)
	require.Empty(t, refused.Problems)
	require.Contains(t, refused.Questions[0].What, "answers with 403")
	away := orders(6, "80.00")
	away.Landed = "/sign-in"
	require.Equal(t, []string{"page"}, asked(samepage.Compare(twice(6, away), base)))
	// The page it leads to is short, and that is no lost page.
	short := samepage.Read{Answer: "met", Status: 200, Landed: "/sign-in", Text: "Sign in"}
	got := samepage.Compare(twice(6, short), base)
	require.Empty(t, got.Problems)
	require.Equal(t, "leads to another page now", got.Questions[0].What)
	// On the same page a new line can be a page that asks people to sign in. Without one, or
	// with one about a failure, it broke.
	short.Landed = "/orders"
	got = samepage.Compare(twice(6, short), base)
	require.Equal(t, []string{"page_lost?"}, kinds(got))
	require.Equal(t, "It says: Sign in", got.Problems[0].Quoted)
	failed := with(short, func(r *samepage.Read) { r.Text, r.Failure = "Something went wrong", []string{"Something went wrong"} })
	require.Equal(t, []string{"page_lost"}, kinds(samepage.Compare(twice(6, failed), base)))
	short.Text = "Orders\n \u00a0\n"
	require.Equal(t, []string{"page_lost"}, kinds(samepage.Compare(twice(6, short), base)))
	// Another page one time of two is a page that nobody can compare.
	got = samepage.Compare(side(6, away, orders(6, "75.00")), base)
	require.Empty(t, got.Questions)
	require.Equal(t, []any{0, 1}, []any{got.Pages, len(got.Skipped)})
}

func fails(r *samepage.Read) { r.Status = 500 }

// A page that was wrong in one look of two is opened two more times. What was not drawn yet gets
// three times as long as it took before the change, and is named when it is well both times.
func TestConfirm_APageThatWasWrongInOneLookOfTwo(t *testing.T) {
	took := func(ms int) samepage.Read {
		return with(orders(6, "75.00"), func(r *samepage.Read) { r.Ms = ms })
	}
	well, blank := took(900), samepage.Read{Answer: "met", Status: 200, Landed: "/orders", Text: "Orders"}
	broken, silent := with(well, fails), samepage.Read{Answer: "not_met"}
	const drawn, opened = "were not drawn yet in one of four looks", "did not open in one of four looks"
	enough := len(well.Text)/10 + 1
	for name, c := range map[string]struct {
		change, later *samepage.Side
		wait          int
		left, detail  string
	}{
		"drawn late in the first look":  {side(6, blank, well), twice(0, well), 2700, drawn, ""},
		"drawn late in the second look": {side(6, well, blank), twice(0, well), 2700, drawn, ""},
		"an error once":                 {side(6, broken, well), twice(0, well), 0, opened, ""},
		"the line was cut once":         {side(6, well, silent), twice(0, well), 0, opened, ""},
		"empty every second time":       {side(6, blank, well), side(0, blank, well), 2700, "", "Almost all of its text is gone. That was one time out of two."},
		"empty in the last look":        {side(6, blank, well), side(0, well, blank), 2700, "", "Almost all of its text is gone. That was one time out of two."},
		"empty in the second look":      {side(6, well, blank), twice(0, blank), 2700, "", "Almost all of its text is gone. That was one time out of two."},
		"an error in the last look":     {side(6, broken, well), side(0, well, broken), 0, "", "It answers with error 500. That was one time out of two."},
		"nobody could look again":       {side(6, blank, well), &samepage.Side{}, 2700, "", "Almost all of its text is gone. That was one time out of two."},
	} {
		base := side(6, took(400), well)
		got := samepage.Compare(c.change, base)
		want := samepage.Visit{Address: "/orders"}
		if c.wait > 0 {
			want.Enough, want.WaitMs = enough, c.wait
		}
		require.Equal(t, []samepage.Visit{want}, got.Again(), name)
		got.Confirm(c.change, base, c.later, base)
		require.Empty(t, got.Problems, name)
		require.Empty(t, got.Questions, name)
		require.Zero(t, got.Pages, name)
		if c.left != "" {
			require.Empty(t, got.Unsure, name)
			require.Equal(t, map[string][]string{c.left: {"/orders"}}, got.Skipped, name)
			continue
		}
		require.Empty(t, got.Skipped, name)
		require.Len(t, got.Unsure, 1, name)
		require.Equal(t, []string{"page_lost", c.detail}, []string{got.Unsure[0].Kind, got.Unsure[0].Detail}, name)
	}
	slow := samepage.Compare(side(6, blank, well), twice(6, took(9_000)))
	require.Equal(t, 15_000, slow.Again()[0].WaitMs, "nobody waits longer")
}

func TestConfirm_OnlyWhatIsStillThereIsAProblem(t *testing.T) {
	well, broken := orders(6, "75.00"), with(orders(6, "75.00"), fails)
	says := with(orders(0, "75.00"), func(r *samepage.Read) { r.Empty, r.Text = []string{"No orders yet"}, r.Text+"No orders yet" })
	refused, away := with(well, func(r *samepage.Read) { r.Status = 403 }), with(well, func(r *samepage.Read) { r.Landed = "/sign-in" })
	base := twice(6, well)
	const twoTimes = "Something was wrong with it two times"
	for name, c := range map[string]struct {
		change, later *samepage.Side
		problems      []string
		healed        int
		unsure        string
		pages         int
	}{
		"still broken":            {twice(6, broken), twice(0, broken), []string{"page_lost"}, 0, "", 1},
		"well now":                {twice(6, broken), twice(0, well), nil, 1, "", 0},
		"well the second time":    {twice(6, broken), side(0, broken, well), nil, 0, "well one time of two", 0},
		"well the first time":     {twice(6, broken), side(0, well, broken), nil, 0, "well one time of two", 0},
		"it is refused now":       {twice(6, broken), twice(0, refused), nil, 0, "in another way", 0},
		"it leads elsewhere now":  {twice(6, broken), twice(0, away), nil, 0, "in another way", 0},
		"its list is empty now":   {twice(6, broken), twice(0, says), nil, 0, "in another way", 0},
		"it could not be opened":  {twice(6, broken), &samepage.Side{}, nil, 0, "could not be opened again", 0},
		"it gave no answer":       {twice(6, broken), twice(0, samepage.Read{Answer: "none"}), nil, 0, "could not be opened again", 0},
		"the list is still empty": {twice(6, says), twice(0, says), []string{"list_emptied?"}, 0, "", 1},
		"the list was only slow":  {twice(6, says), twice(0, orders(9, "99.00")), nil, 1, "", 1},
		"the list is gone now":    {twice(6, says), twice(0, orders(0, "75.00")), nil, 0, "in another way", 1},
	} {
		got := samepage.Compare(c.change, base)
		require.Equal(t, []samepage.Visit{{Address: "/orders"}}, got.Again(), name)
		got.Confirm(c.change, base, c.later, base)
		require.Equal(t, c.problems, kinds(got), name)
		require.Equal(t, c.pages, got.Pages, name)
		require.Len(t, got.Healed, c.healed, name)
		if c.unsure == "" {
			require.Empty(t, got.Unsure, name)
			continue
		}
		require.Len(t, got.Unsure, 1, name)
		require.Contains(t, got.Unsure[0].Detail, twoTimes, name)
		require.Contains(t, got.Unsure[0].Detail, c.unsure, name)
	}
	// Of two problem pages only the one that is well now is dropped.
	two := func(other samepage.Read) *samepage.Side {
		s := twice(6, other)
		s.Visits = append(s.Visits, samepage.Visit{Address: "/stock", Route: "/stock", Reads: []samepage.Read{broken, broken}})
		return s
	}
	both := two(well)
	both.Visits[1].Reads = []samepage.Read{well, well}
	got := samepage.Compare(two(broken), both)
	require.Len(t, got.Again(), 2)
	got.Confirm(two(broken), both, two(well), both)
	require.Len(t, got.Problems, 1)
	require.Equal(t, "/stock", got.Problems[0].Address)
	require.Equal(t, "/orders", got.Healed[0].Address)
	same := samepage.Compare(base, base)
	require.Empty(t, same.Again())
	require.Equal(t, 500, twice(6, broken).Visits[0].Reads[0].Status)
}

func TestCompare_TheSameDataIsOnlySaidWhenItWasCounted(t *testing.T) {
	r := orders(6, "75.00")
	none := twice(6, r)
	none.Rows = nil
	for name, c := range map[string]struct {
		change, base *samepage.Side
		same         bool
	}{
		"as many":         {twice(6, r), twice(6, r), true},
		"more":            {twice(7, r), twice(6, r), false},
		"fewer":           {twice(5, r), twice(6, r), false},
		"counted in part": {twice(samepage.MostRows, r), twice(samepage.MostRows, r), false},
		"nobody counted":  {none, none, false},
	} {
		require.Equal(t, c.same, samepage.Compare(c.change, c.base).SameRows, name)
	}
}

func TestCompare_OneChangeOnManyPagesIsOneQuestion(t *testing.T) {
	page := func(address, total string) samepage.Visit {
		r := orders(6, total)
		r.Landed = address
		return samepage.Visit{Address: address, Route: address, Reads: []samepage.Read{r, r}}
	}
	base := &samepage.Side{Visits: []samepage.Visit{page("/orders", "75.00"), page("/home", "75.00"), page("/stock", "75.00")}}
	change := &samepage.Side{Visits: []samepage.Visit{page("/orders", "80.00"), page("/home", "80.00"), page("/stock", "80.00")}}
	got := samepage.Compare(change, base)
	require.Len(t, got.Questions, 1)
	require.Equal(t, 2, got.Questions[0].More)
}

func TestCompare_NumbersComeFirst(t *testing.T) {
	got := samepage.Compare(twice(6, orders(4, "80.00")), twice(6, orders(6, "75.00")))
	require.Equal(t, []string{"value", "rows_missing"}, asked(got))
}

// Words are counted and not asked about. A number that turned into words is asked about.
func TestCompare_OnlyNumbersAreAskedAbout(t *testing.T) {
	page := func(kind, label, value string) samepage.Read {
		return with(orders(6, "75.00"), func(r *samepage.Read) {
			r.Facts = append(r.Facts, samepage.Fact{Kind: kind, Place: "A", Label: label, Value: value})
		})
	}
	for name, c := range map[string]struct {
		before, now samepage.Read
		asked       []string
		reworded    int
	}{
		"a text":                  {page("line", "Good morning", "-"), page("line", "Welcome back", "-"), nil, 1},
		"a word":                  {page("pair", "State", "Open"), page("pair", "State", "Closed"), nil, 1},
		"another label":           {page("pair", "Sum", "3"), page("pair", "Total", "3"), nil, 1},
		"a number that is a word": {page("pair", "Sum", "3"), page("pair", "Sum", "NaN"), []string{"value"}, 0},
		"a number in a text":      {page("line", "Page # of #", "1 3"), page("line", "Page # of #", "1 2"), []string{"value"}, 0},
		"a time that was taken":   {page("pair", "Took", "4m 30s"), page("pair", "Took", "5m 30s"), []string{"value"}, 0},
	} {
		got := samepage.Compare(twice(6, c.now), twice(6, c.before))
		require.Equal(t, c.asked, asked(got), name)
		require.Equal(t, c.reworded, got.Reworded, name)
	}
}

func TestCompare_WhatIsShownHoldsNoNameAndNoValue(t *testing.T) {
	for route, want := range map[string]string{
		"/people/anna@example.com": "/people/:token", "/people/Anna%20Smith": "/people/:token",
		"/people/:id": "/people/:id", "/orders?customer=Anna&page=2": "/orders?customer=&page=",
	} {
		of := func(status int, total string) *samepage.Side {
			s := twice(6, with(orders(6, total), func(r *samepage.Read) { r.Status = status }))
			s.Visits[0].Route = route
			return s
		}
		require.Equal(t, want, samepage.Compare(of(500, "1"), of(200, "1")).Problems[0].Where)
		require.Equal(t, want, samepage.Compare(of(403, "1"), of(200, "1")).Questions[0].Page)
		require.Equal(t, want, samepage.Compare(of(200, "2"), of(200, "1")).Questions[0].Page)
	}
}

// The runner takes out the moments that belong to a copy. A date that is left is a fact.
func TestCompare_ADateThatIsAnotherIsAsked(t *testing.T) {
	on := func(day string) samepage.Read {
		return with(orders(3, "75.00"), func(r *samepage.Read) {
			r.Facts = append(r.Facts, samepage.Fact{Kind: "cell", Label: "Released", Row: "Released", Value: day},
				samepage.Fact{Kind: "pair", Label: "Commit", Value: "(key)"})
		})
	}
	got := samepage.Compare(twice(3, on("2019-04-02")), twice(3, on("2019-04-01")))
	require.Len(t, got.Questions, 1)
	require.Equal(t, []string{"Released", "2019-04-01", "2019-04-02"}, []string{got.Questions[0].Label, got.Questions[0].Before, got.Questions[0].After})
}

// The two copies are first read at different times and in another order. So a difference is
// told only when each copy says later what it said at first.
func TestConfirm_ADifferenceIsToldWhenNeitherCopyMovedMeanwhile(t *testing.T) {
	right, wrong := orders(6, "75.00"), orders(6, "82.50")
	none := &samepage.Side{}
	counter := func(r samepage.Read, n string) samepage.Read {
		return with(r, func(r *samepage.Read) {
			r.Facts = append(r.Facts, samepage.Fact{Kind: "pair", Label: "Opened", Value: n})
		})
	}
	silent := samepage.Read{Answer: "none"}
	away := with(right, func(r *samepage.Read) { r.Landed = "/other" })
	for name, c := range map[string]struct {
		change, base, later, laterBase *samepage.Side
		want                           []string
		moving, unseen                 int
	}{
		"a wrong number":            {twice(6, wrong), twice(6, right), twice(0, wrong), twice(0, right), []string{"value"}, 0, 0},
		"a lost row":                {twice(6, orders(5, "75.00")), twice(6, right), twice(0, orders(5, "75.00")), twice(0, right), []string{"rows_missing"}, 0, 0},
		"it leads elsewhere":        {twice(6, away), twice(6, right), twice(0, away), twice(0, right), []string{"page"}, 0, 0},
		"beside a count of visits":  {twice(6, counter(wrong, "2")), twice(6, counter(right, "1")), twice(0, counter(wrong, "9")), twice(0, counter(right, "7")), []string{"value"}, 1, 0},
		"beside rows that are new":  {twice(6, wrong), twice(6, right), twice(0, orders(8, "82.50")), twice(0, orders(7, "75.00")), []string{"value"}, 0, 0},
		"both say the same now":     {twice(6, wrong), twice(6, right), twice(0, orders(6, "70.00")), twice(0, orders(6, "70.00")), nil, 1, 0},
		"the change moved":          {twice(6, wrong), twice(6, right), twice(0, right), twice(0, right), nil, 1, 0},
		"the base moved":            {twice(6, wrong), twice(6, right), twice(0, wrong), twice(0, wrong), nil, 1, 0},
		"the change moved one time": {twice(6, wrong), twice(6, right), side(0, wrong, right), twice(0, right), nil, 1, 0},
		"the base moved at once":    {twice(6, wrong), twice(6, right), twice(0, wrong), side(0, wrong, right), nil, 1, 0},
		"a row came back":           {twice(6, orders(5, "75.00")), twice(6, right), twice(0, right), twice(0, right), nil, 1, 0},
		"a row left the base":       {twice(6, orders(5, "75.00")), twice(6, right), twice(0, orders(5, "75.00")), twice(0, orders(5, "75.00")), nil, 1, 0},
		"the base is gone":          {twice(6, wrong), twice(6, right), twice(0, wrong), none, nil, 0, 1},
		"the change is silent":      {twice(6, wrong), twice(6, right), side(0, silent, silent), twice(0, right), nil, 0, 1},
	} {
		got := samepage.Compare(c.change, c.base)
		require.NotEmpty(t, got.Questions, name)
		require.Equal(t, []samepage.Visit{{Address: "/orders"}}, got.Again(), name)
		got.Confirm(c.change, c.base, c.later, c.laterBase)
		require.Equal(t, c.want, asked(got), name)
		require.Equal(t, []int{c.moving, c.unseen, 1}, []int{got.Moving, got.Unseen, got.Pages}, name)
	}
}

// Nobody waits for hundreds of pages because one number in the frame of all of them differs.
func TestConfirm_TheSameDifferenceOnManyPagesIsLookedAtOnFew(t *testing.T) {
	many := func(total string) *samepage.Side {
		s := &samepage.Side{}
		for i := range 9 {
			r, at := orders(1, total), fmt.Sprintf("/p%c", 'a'+i)
			r.Landed = at
			s.Visits = append(s.Visits, samepage.Visit{Address: at, Route: at, Reads: []samepage.Read{r, r}})
		}
		return s
	}
	change, base := many("82.50"), many("75.00")
	got := samepage.Compare(change, base)
	require.Len(t, got.Again(), 3)
	few := func(s *samepage.Side) *samepage.Side { return &samepage.Side{Visits: s.Visits[:3]} }
	got.Confirm(change, base, few(change), few(base))
	require.Len(t, got.Questions, 1)
	require.Equal(t, 8, got.Questions[0].More)
}

// A problem is measured against the version before, so that one has to stay as it was.
func TestConfirm_AProblemNeedsABaseThatStaysAsItWas(t *testing.T) {
	well, broken := orders(6, "75.00"), with(orders(6, "75.00"), fails)
	says := with(orders(0, "75.00"), func(r *samepage.Read) { r.Empty, r.Text = []string{"No orders yet"}, r.Text+"No orders yet" })
	for name, c := range map[string]struct {
		change, laterBase *samepage.Side
		problems          []string
		pages, moving     int
	}{
		"the list is empty there as well": {twice(6, says), twice(0, says), nil, 1, 1},
		"it was empty there one time":     {twice(6, says), side(0, well, says), nil, 1, 1},
		"it broke there as well":          {twice(6, broken), twice(0, broken), nil, 0, 0},
		"the base is as it was":           {twice(6, broken), twice(0, well), []string{"page_lost"}, 1, 0},
		"nobody could look":               {twice(6, broken), &samepage.Side{}, []string{"page_lost"}, 1, 0},
	} {
		base := twice(6, well)
		got := samepage.Compare(c.change, base)
		got.Confirm(c.change, base, c.change, c.laterBase)
		require.Equal(t, c.problems, kinds(got), name)
		require.Equal(t, []int{c.pages, c.moving}, []int{got.Pages, got.Moving}, name)
		require.Empty(t, got.Healed, name)
		require.Empty(t, got.Unsure, name)
		require.Len(t, got.Skipped, 1-c.pages, name)
	}
}

// Both copies ran the same workflows. A number they moved on both sides is told when the
// difference is still what it was, as an amount or as a factor.
func TestConfirm_ANumberThatMovedInBothCopies(t *testing.T) {
	for _, c := range []struct {
		name                 string
		base, change, b1, c1 string
		asked                bool
	}{
		{"the same amount", "168.25", "220.75", "178.25", "230.75", true},
		{"the same factor", "100", "200", "110", "220", true},
		{"a rounded factor", "$10.00", "$10.83", "$1,100.00", "$1,190.75", true},
		{"neither", "100", "200", "110", "215", false},
		{"nearly the same count", "196", "195", "250", "248", false},
		{"both say the same now", "196", "195", "190", "190", false},
		{"a count that keeps its gap by chance", "196", "195", "191", "190", true},
		{"a cent apart, and no longer", "10.00", "10.01", "11.00", "11.00", false},
		{"only the change moved", "100", "200", "100", "210", false},
		{"only the base moved", "100", "200", "110", "200", false},
		{"another unit", "100 kg", "200 kg", "110 t", "210 t", false},
		{"below nothing", "-5", "5", "-15", "-5", true},
		{"below nothing, no factor", "-5", "-10", "-6", "-12", false},
		{"written with a comma", "1.168,25", "1.220,75", "1.178,25", "1.230,75", true},
		{"thousands and none", "990", "1,990", "1,000", "2,000", true},
		{"two numbers", "3 / 10", "4 / 10", "4 / 10", "5 / 10", false},
		{"a day", "12.05.2026", "13.05.2026", "14.05.2026", "15.05.2026", false},
	} {
		got := samepage.Compare(twice(6, orders(6, c.change)), twice(6, orders(6, c.base)))
		require.Equal(t, []string{"value"}, asked(got), c.name)
		got.Confirm(twice(6, orders(6, c.change)), twice(6, orders(6, c.base)), twice(0, orders(7, c.c1)), twice(0, orders(7, c.b1)))
		require.Equal(t, c.asked, len(got.Questions) == 1, c.name)
		require.Equal(t, c.asked, got.Moving == 0, c.name)
	}
	// Each later reading has to say so, and on the same page.
	change, base := twice(6, orders(6, "220.75")), twice(6, orders(6, "168.25"))
	good, bad := orders(6, "230.75"), orders(6, "231.75")
	away, dead := with(good, func(r *samepage.Read) { r.Landed = "/other" }), with(good, fails)
	for name, later := range map[string]*samepage.Side{"first": side(0, bad, good), "second": side(0, good, bad), "elsewhere": twice(0, away), "an error": twice(0, dead)} {
		got := samepage.Compare(change, base)
		got.Confirm(change, base, later, twice(0, orders(6, "178.25")))
		require.Empty(t, got.Questions, name)
	}
}

// In a column each row counts, also one that was the same in both copies at first.
func TestConfirm_AColumnThatMovedInBothCopies(t *testing.T) {
	stock := func(values ...string) samepage.Read {
		r := orders(0, "1.00")
		for i, v := range values {
			r.Facts = append(r.Facts, samepage.Fact{Kind: "cell", Label: "Stock", Row: fmt.Sprint("part ", i), Value: v})
		}
		return r
	}
	for name, c := range map[string]struct {
		later, laterBase samepage.Read
		asked            bool
	}{
		"one row moved in both":            {stock("18", "5", "7"), stock("8", "5", "7"), true},
		"a row that was the same did too":  {stock("20", "4", "7"), stock("10", "4", "7"), true},
		"a row that was the same did once": {stock("18", "4", "7"), stock("8", "5", "7"), false},
		"the row moved in one":             {stock("18", "5", "7"), stock("10", "5", "7"), false},
	} {
		change, base := twice(6, stock("20", "5", "7")), twice(6, stock("10", "5", "7"))
		got := samepage.Compare(change, base)
		require.Equal(t, []string{"cells"}, asked(got), name)
		got.Confirm(change, base, twice(0, c.later), twice(0, c.laterBase))
		require.Equal(t, c.asked, len(got.Questions) == 1, name)
	}
}
