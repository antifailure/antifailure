// Package samepage compares what the same pages say in two copies of an application:
// the one with the change and the one without it, over the same data and as the same
// people. It opens nothing. The runner reads the pages, and every rule is here.
//
// Two things keep it from blaming a change that did nothing. Each copy is read twice,
// and a place that says something else the second time is not compared. And a problem
// needs both readings of both copies: the page was well twice before the change, and
// is not well twice with it.
//
// Nothing is told before both copies were opened once more, close together and later. The
// two were first read at different times and in another order, so a count of what is unread
// or of the last minutes differs without any change.
package samepage

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/urlshape"
)

// Fact is one thing a page says. See runner/src/pages/facts.ts.
type Fact struct {
	Kind, Place, Label, Row, Value string
	Named                          bool
}

// Read is one opening of a page.
type Read struct {
	// Answer is met, not_met when the server hung up, or none when nobody can say.
	Answer         string
	Status         int
	Landed, Text   string
	Facts          []Fact
	Empty, Failure []string
	// Ms is how long it took until the page stood still.
	Ms int
}

// Visit is one page as one person, opened twice.
type Visit struct {
	Person, Address string
	// Route is the address with a stand in for what names a record.
	Route string
	Reads []Read
	// Enough is the text that a page which was seen without it needs before it is read, and
	// WaitMs how long to wait for that.
	Enough, WaitMs int
}

// Slowed is where the application asked for fewer requests, so nothing more was opened as
// that person. Left are the kinds of page nobody saw, and More the pages of other kinds.
type Slowed struct {
	Page string
	Left []string
	More int
}

// Side is what one copy said.
type Side struct {
	VisitorOnly bool `json:"visitor_only,omitempty"`
	Visits      []Visit
	Absent      map[string]string
	// TooFast are the people with whom the application asked for fewer requests.
	TooFast map[string]Slowed `json:"too_fast"`
	// Left are the kinds of page that were known and never opened. Alike are pages of a
	// kind that was, and LeftPeople who did not sign in, because there is a limit.
	Left       []string
	Alike      int
	LeftPeople []string `json:"left_people"`
	// Rows is how many rows each table held just before, up to MostRows. It is empty when
	// nobody could count them.
	Rows map[string]int64 `json:"-"`
}

// MostRows is where counting a table stops.
const MostRows = 100_000

// MostFacts is where the runner stops reading a page. It is MOST_FACTS in its facts.ts.
const MostFacts = 4_000

// Problem is a page that was well before the change and is not well with it.
type Problem struct {
	// Kind is the last part of the rule, and the word ui.ignore takes.
	Kind, Person, Address, Title, Detail, Quoted string
	// Where is the page as a report says it. Address is for finding it again.
	Where string
	// Undecided is a list that shows nothing now, and showed so many Rows, or a page that is
	// almost empty and says something new. A filter that somebody added, or a page that asks
	// people to sign in, looks the same as one that broke. So it is no problem and no pass.
	Undecided bool
	Rows      int
	// once is that it was so in one look of two, in the words of a page that is left out when
	// it is well in two more. look is how to open it for them.
	once string
	look Visit
}

// Result is what the comparison came to.
type Result struct {
	// Opened maps a visitor's start address to the page seen in all four readings.
	Opened map[string]string `json:"-"`
	// OtherLines is how many lines of such a page say something else. The words stay out,
	// because the report can go to a pull request.
	OtherLines map[string]int `json:"-"`
	Problems   []Problem
	Questions  []report.PageChange
	// Pages were compared.
	Pages int
	// Skipped names the pages of each reason.
	Skipped map[string][]string
	// Unsure are pages that nobody can judge: well only some of the times, or without an
	// answer. Healed were not well at first, and well both times later.
	Unsure, Healed []Problem
	// SameRows is that every table was counted whole, and held as many on both sides.
	SameRows bool
	// Moving are places that say something else at each reading, and Reworded places with
	// other words, that are gone, or that are written in another way. Unseen are differences
	// that nobody could look at once more, so they are not told.
	Moving, Reworded, Unseen int
	// proven is that no table lost a row.
	proven bool
	// asked are the Questions, with the pages that say so.
	asked []question
}

type question struct {
	report.PageChange
	at []where
}

// where is a page with a difference, and the facts that differ: one number, or a column.
type where struct {
	Visit
	facts []key
}

const (
	reasonBase   = "were not well before the change either"
	reasonNoRead = "were not opened, or gave no answer, on one side"
	reasonMoving = "change by themselves too much"
	reasonLong   = "say more than we read"
	// In one look of two, and well in two more.
	reasonDrawn = "were not drawn yet in one of four looks"
	reasonOnce  = "did not open in one of four looks"
	// mostWaitMs is how long a page may take to be drawn, when it took a third of that before.
	mostWaitMs = 15_000
)

// Compare holds the pages with the change to the same pages without it.
func Compare(change, base *Side) Result {
	r := Result{Skipped: map[string][]string{}}
	r.rows(change, base)
	was := map[[2]string]Visit{}
	for _, v := range base.Visits {
		was[[2]string{v.Person, v.Address}] = v
	}
	moving := map[spot]bool{}
	for _, v := range change.Visits {
		learn(moving, v)
	}
	for _, v := range base.Visits {
		learn(moving, v)
	}
	for _, v := range change.Visits {
		b, ok := was[[2]string{v.Person, v.Address}]
		switch {
		case !ok || !answered(b):
			r.skip(reasonNoRead, v)
		case !well(b.Reads[0]) || !well(b.Reads[1]) || b.Reads[0].Landed != b.Reads[1].Landed:
			r.skip(reasonBase, v)
		case !answered(v):
			r.Unsure = append(r.Unsure, Problem{Kind: "page_lost", Person: v.Person, Address: v.Address, Where: v.Shown(),
				Detail: "It gave no answer in time with this change."})
		default:
			r.page(v, b, moving)
		}
	}
	r.asked = merge(r.asked)
	for _, q := range r.asked {
		r.Questions = append(r.Questions, q.PageChange)
	}
	return r
}

func (r *Result) skip(why string, v Visit) { r.Skipped[why] = append(r.Skipped[why], v.Shown()) }

func pathOf(address string) string {
	path, _, _ := strings.Cut(address, "?")
	return path
}

// Again are the pages to open once more before anything is said about them. The copy with
// the change was read first, so it was younger than the other one was, and an index or a
// cache may still have been filling. The same difference on many pages is looked at on few.
func (r *Result) Again() (out []Visit) {
	add := func(v Visit) {
		if !slices.ContainsFunc(out, func(o Visit) bool { return o.Person == v.Person && o.Address == v.Address }) {
			out = append(out, Visit{Person: v.Person, Address: v.Address, Enough: v.Enough, WaitMs: v.WaitMs})
		}
	}
	for _, p := range r.Unsure {
		if p.once != "" {
			add(p.look)
		}
	}
	for _, p := range r.Problems {
		add(Visit{Person: p.Person, Address: p.Address})
	}
	for _, q := range r.asked {
		for _, v := range q.at[:min(fewPages, len(q.at))] {
			add(v.Visit)
		}
	}
	return out
}

const fewPages = 3

// settle keeps the questions that are the same when the second reading of each copy is a
// later one. So the rule for what moves by itself holds for the time between as well.
func (r *Result) settle(change, base, later, laterBase *Side) {
	var still [2]map[report.PageChange]bool
	for i := range still {
		still[i] = map[report.PageChange]bool{}
		got := Compare(afresh(change, base, later, i), afresh(base, change, laterBase, i))
		for _, q := range got.Questions {
			still[i][alike(q)] = true
		}
	}
	seen := func(v Visit) bool { return find(later, v) != nil && find(laterBase, v) != nil }
	r.Questions = nil
	for _, q := range r.asked {
		switch k := alike(q.PageChange); {
		case still[0][k] && still[1][k], movedTogether(q, change, base, later, laterBase):
			r.Questions = append(r.Questions, q.PageChange)
		case slices.ContainsFunc(q.at, func(w where) bool { return seen(w.Visit) }):
			r.Moving++
		default:
			r.Unseen++
		}
	}
}

// movedTogether is whether the workflows moved a number in both copies and left the difference
// as it was. Both copies ran the same ones, so a total that the change broke stays as wrong.
func movedTogether(q question, change, base, later, laterBase *Side) bool {
	looked := false
	for _, at := range q.at[:min(fewPages, len(q.at))] {
		c, b, c1, b1 := find(change, at.Visit), find(base, at.Visit), find(later, at.Visit), find(laterBase, at.Visit)
		if c1 == nil || b1 == nil {
			continue
		}
		for i := range 2 {
			if len(at.facts) == 0 || !sameGap(at.facts[0], b.Reads[0], c.Reads[0], b1.Reads[i], c1.Reads[i]) {
				return false
			}
		}
		looked = true
	}
	return looked
}

// sameGap judges a number, or every row of its column, so that a column that also moves by
// itself is not told.
func sameGap(of key, base, change, laterBase, laterChange Read) bool {
	if !well(laterBase) || !well(laterChange) || laterBase.Landed != base.Landed || laterChange.Landed != change.Landed {
		return false
	}
	b, c, b1, c1 := byKey(base.Facts), byKey(change.Facts), byKey(laterBase.Facts), byKey(laterChange.Facts)
	for k := range b {
		same := k == of || of.row != "" && k.row != "" && k.list() == of.list() && k.label == of.label
		if _, there := c[k]; same && there && !kept(b[k].values, c[k].values, b1[k].values, c1[k].values) {
			return false
		}
	}
	return true
}

// kept is whether both sides of a difference stayed, or both moved and kept their gap or their
// ratio, as exactly as the page shows the numbers.
func kept(b, c, b1, c1 []string) bool {
	if slices.Equal(b, b1) || slices.Equal(c, c1) {
		return slices.Equal(b, b1) && slices.Equal(c, c1)
	}
	var n [4]float64
	unit, decimals := "", 0
	var is [4]amount
	for i, values := range [][]string{b, c, b1, c1} {
		if len(values) != 1 {
			return false
		}
		a, ok := amountOf(values[0])
		if !ok || i > 0 && a.unit != unit {
			return false
		}
		is[i], unit, decimals = a, a.unit, max(decimals, a.decimals)
	}
	for i, a := range is {
		n[i] = a.digits * math.Pow10(decimals-a.decimals)
	}
	if (n[0] == n[1]) != (n[2] == n[3]) {
		return false
	}
	if n[1]-n[0] == n[3]-n[2] {
		return true
	}
	// An amount can be rounded to its last digit, and a count is exact.
	half := 0.5
	if decimals == 0 {
		half = 0
	}
	return min(n[0], n[1], n[2], n[3]) > 0 &&
		(n[1]-half)*(n[2]-half) <= (n[3]+half)*(n[0]+half) && (n[3]-half)*(n[0]-half) <= (n[1]+half)*(n[2]+half)
}

// amount is a number as whole digits, with how many of them stand after the point.
type amount struct {
	unit     string
	digits   float64
	decimals int
}

var oneNumber = regexp.MustCompile(`^(\D*)(\d+(?:[.,'\s\x{a0}\x{202f}]\d+)*)(\D*)$`)

func amountOf(s string) (amount, bool) {
	m := oneNumber.FindStringSubmatch(s)
	if m == nil {
		return amount{}, false
	}
	groups := strings.FieldsFunc(m[2], func(r rune) bool { return r < '0' || r > '9' })
	a := amount{unit: strings.NewReplacer("-", "", "\u2212", "").Replace(m[1]) + "|" + m[3]}
	for i, g := range groups[1:] {
		if i == len(groups)-2 && len(g) < 3 && strings.ContainsAny(m[2][len(m[2])-len(g)-1:], ".,") {
			a.decimals = len(g)
		} else if len(g) != 3 {
			return a, false
		}
	}
	n, err := strconv.ParseFloat(strings.Join(groups, ""), 64)
	if a.digits = n; strings.ContainsAny(m[1], "-\u2212") {
		a.digits = -n
	}
	return a, err == nil
}

// find is a visit that got an answer both times, or nil.
func find(s *Side, v Visit) *Visit {
	for i, o := range s.Visits {
		if o.Person == v.Person && o.Address == v.Address && answered(o) {
			return &s.Visits[i]
		}
	}
	return nil
}

// afresh is what was opened later, with the first reading and one of the later ones. A row
// that neither copy had at first says nothing: the workflows of the check may have written it.
func afresh(first, other, later *Side, at int) *Side {
	out := &Side{Rows: first.Rows}
	for _, v := range later.Visits {
		was := find(first, v)
		if was == nil || find(later, v) == nil {
			continue
		}
		facts, now := was.Reads[0].Facts, v.Reads[at]
		if o := find(other, v); o != nil {
			facts = slices.Concat(facts, o.Reads[0].Facts)
		}
		rows := rowsOf(facts)
		now.Facts = slices.DeleteFunc(slices.Clone(now.Facts), func(f Fact) bool {
			_, there := rows[list{f.Kind, f.Place}][f.Row]
			return f.Row != "" && !there
		})
		one := *was
		one.Reads = []Read{was.Reads[0], now}
		out.Visits = append(out.Visits, one)
	}
	return out
}

// Confirm keeps the problems that are there in both later readings as well. A page that was
// well in both was only slow to begin, and Healed names it. Of any other nobody can say
// anything. A difference is kept when each copy says the same as it did at first.
func (r *Result) Confirm(change, base, later, laterBase *Side) {
	r.settle(change, base, later, laterBase)
	r.Unsure = slices.DeleteFunc(r.Unsure, func(p Problem) bool {
		at := find(later, p.look)
		if p.once == "" || at == nil {
			return false
		}
		for _, read := range at.Reads {
			if _, sound := r.reread(change, base, p, read); !sound {
				return false
			}
		}
		r.Skipped[p.once] = append(r.Skipped[p.once], p.Where)
		return true
	})
	r.Problems = slices.DeleteFunc(r.Problems, func(p Problem) bool {
		is := func(v Visit) bool { return v.Person == p.Person && v.Address == p.Address }
		if r.baseMoved(change, base, laterBase, p) {
			if strings.HasPrefix(p.Kind, "page_") {
				r.Pages--
				r.Skipped[reasonMoving] = append(r.Skipped[reasonMoving], p.Where)
			} else {
				r.Moving++
			}
			return true
		}
		at := slices.IndexFunc(later.Visits, is)
		same, ill := 0, 0
		if at >= 0 && answered(later.Visits[at]) {
			for _, read := range later.Visits[at].Reads {
				again, sound := r.reread(change, base, p, read)
				if again {
					same++
				}
				if !sound {
					ill++
				}
			}
		}
		switch {
		case same == 2:
			return false
		case at < 0 || !answered(later.Visits[at]):
			p.Detail = "Something was wrong with it two times, and it could not be opened again later to be sure."
			r.Unsure = append(r.Unsure, p)
		case ill == 0:
			r.Healed = append(r.Healed, p)
		case ill == 1:
			p.Detail = "Something was wrong with it two times. Opened two more times later, it was well one time of two."
			r.Unsure = append(r.Unsure, p)
		default:
			p.Detail = "Something was wrong with it two times. Opened two more times later, it was not well either, in another way."
			r.Unsure = append(r.Unsure, p)
		}
		if strings.HasPrefix(p.Kind, "page_") {
			r.Pages--
		}
		return true
	})
}

// baseMoved is whether the version before does not say later what it said at first, so that
// p is no longer a difference from it.
func (r *Result) baseMoved(change, base, laterBase *Side, p Problem) bool {
	is := func(v Visit) bool { return v.Person == p.Person && v.Address == p.Address }
	for i := range 2 {
		at := slices.IndexFunc(laterBase.Visits, is)
		if at < 0 || !answered(laterBase.Visits[at]) {
			// Nobody knows, and it was well two times.
			return false
		}
		one := afresh(base, change, &Side{Visits: laterBase.Visits[at : at+1]}, i)
		if !slices.ContainsFunc(Compare(change, one).Problems, func(o Problem) bool { return is(Visit{Person: o.Person, Address: o.Address}) && o.Kind == p.Kind }) {
			return true
		}
	}
	return false
}

// reread judges one later reading of the page of p: whether the same is wrong with it, and
// whether nothing is.
func (r *Result) reread(change, base *Side, p Problem, read Read) (again, sound bool) {
	now := *change
	now.Visits = slices.Clone(change.Visits)
	is := func(v Visit) bool { return v.Person == p.Person && v.Address == p.Address }
	now.Visits[slices.IndexFunc(now.Visits, is)].Reads = []Read{read, read}
	got := Compare(&now, base)
	sound = well(read) && read.Landed == base.Visits[slices.IndexFunc(base.Visits, is)].Reads[0].Landed
	for _, o := range got.Problems {
		if o.Person == p.Person && o.Address == p.Address {
			again, sound = again || o.Kind == p.Kind, false
		}
	}
	// A list that is still gone, without a word about it, did not come back.
	for _, q := range got.Questions {
		if p.Kind == "list_emptied" && q.Kind == "rows_missing" && q.Rows == q.Of && q.Page == p.Where && q.Person == p.Person {
			sound = false
		}
	}
	return again, sound
}

func (r *Result) rows(change, base *Side) {
	if len(change.Rows) == 0 || len(base.Rows) == 0 {
		return
	}
	r.proven, r.SameRows = true, maps.Equal(change.Rows, base.Rows)
	for table, n := range base.Rows {
		// Counting stopped there, so there can be more on one side.
		r.SameRows = r.SameRows && n < MostRows
		if change.Rows[table] < n {
			r.proven = false
		}
	}
}

func answered(v Visit) bool {
	return len(v.Reads) == 2 && v.Reads[0].Answer != "none" && v.Reads[1].Answer != "none"
}

func well(r Read) bool { return r.Answer == "met" && r.Status >= 200 && r.Status < 400 }

// enoughText is the least a page has to say before losing it means anything.
const enoughText = 100

// page judges one page that was well twice before the change.
func (r *Result) page(v, b Visit, moving map[spot]bool) {
	c0, c1 := v.Reads[0], v.Reads[1]
	before := min(len(b.Reads[0].Text), len(b.Reads[1].Text))
	// lost says what is wrong with one reading, in the same words when it is the same.
	lost := func(c Read) (kind, title, detail string) {
		switch {
		case c.Answer == "not_met":
			return "page_lost", "A page that opened before this change does not open", "The server closed the connection without an answer."
		case c.Status >= 500:
			return "page_lost", "A page that opened before this change does not open", fmt.Sprintf("It answers with error %d.", c.Status)
		case well(c) && c.Landed == b.Reads[0].Landed && before >= enoughText && len(c.Text)*10 < before:
			return "page_lost", "A page is almost empty with this change", "Almost all of its text is gone."
		}
		return "", "", ""
	}
	// A short page that says something new can be one that asks people to sign in.
	undecided, quoted := false, ""
	if short := func(c Read) bool { return well(c) && len(c.Text)*10 < before }; short(c0) && short(c1) {
		lines := func(r Read) []string { return strings.Split(r.Text, "\n") }
		failure := onlyWithTheChange(v, b, func(r Read) []string { return r.Failure })
		if quoted = cmp.Or(failure, onlyWithTheChange(v, b, lines)); quoted != "" {
			undecided, quoted = failure == "", "It says: "+quoted
		}
	}
	kind, title, detail := lost(c0)
	again, _, detailAgain := lost(c1)
	at := Problem{Kind: kind, Person: v.Person, Address: v.Address, Where: v.Shown(), Title: title, Quoted: quoted, Undecided: undecided}
	switch {
	case kind != "" && again != "":
		at.Detail = detail + " Before this change the same page opened, for the same person."
		r.Problems = append(r.Problems, at)
		r.Pages++
		return
	case kind != "" || again != "":
		at.Kind, at.Detail = cmp.Or(kind, again), cmp.Or(detail, detailAgain)+" That was one time out of two."
		at.once, at.look = reasonOnce, v
		if well(c0) && well(c1) {
			at.once = reasonDrawn
			at.look.Enough, at.look.WaitMs = before/10+1, min(mostWaitMs, 3*max(b.Reads[0].Ms, b.Reads[1].Ms))
		}
		r.Unsure = append(r.Unsure, at)
		return
	}
	r.Pages++
	ask := func(what string) {
		r.asked = append(r.asked, question{report.PageChange{Kind: "page", Page: v.Shown(), Person: v.Person, What: what}, []where{{Visit: v}}})
	}
	switch {
	case c0.Status != c1.Status || c0.Landed != c1.Landed:
		r.Pages--
		r.skip(reasonMoving, v)
		return
	case c0.Status >= 400:
		ask(fmt.Sprintf("answers with %d, and opened before", c0.Status))
		return
	case c0.Landed != b.Reads[0].Landed:
		ask("leads to another page now")
		return
	case slices.ContainsFunc(slices.Concat(v.Reads, b.Reads), func(r Read) bool { return len(r.Facts) >= MostFacts }):
		// A new line pushes another one out, and nobody saw what comes after the last.
		r.Pages--
		r.skip(reasonLong, v)
		return
	}
	r.say(v, b, moving)
	if v.Person == "" && sameOpening(c0, c1, b.Reads[0], b.Reads[1]) {
		if r.Opened == nil {
			r.Opened = make(map[string]string)
		}
		r.Opened[v.Address] = c0.Landed
		if n, _, _ := otherLines(c0.Text, b.Reads[0].Text); n > 0 {
			if r.OtherLines == nil {
				r.OtherLines = make(map[string]int)
			}
			r.OtherLines[v.Address] = n
		}
	}
}

// sameOpening reports that a page opens as it did. A few of its words may differ, because
// words are not judged here. Its parts, the number of its lines and what it says went wrong
// may not, or an error page could take its place.
func sameOpening(c0, c1, b0, b1 Read) bool {
	for _, r := range []Read{c0, c1, b0, b1} {
		if !well(r) || len(r.Failure) > 0 || r.Status != b0.Status || r.Landed != b0.Landed ||
			!strings.HasPrefix(r.Landed, "/") || strings.TrimSpace(r.Text) == "" {
			return false
		}
	}
	if c0.Text != c1.Text || b0.Text != b1.Text || !slices.Equal(c0.Facts, c1.Facts) || !slices.Equal(b0.Facts, b1.Facts) {
		return false
	}
	return slices.Equal(c0.Empty, b0.Empty) && fewOther(c0.Text, b0.Text) &&
		slices.EqualFunc(c0.Facts, b0.Facts, func(a, b Fact) bool { return a.Kind == b.Kind && a.Place == b.Place })
}

// mostOther is how many lines of a page may say something else.
const mostOther = 3

// otherLines counts the lines that differ, and those that say anything. It is false when a
// line is new or gone.
func otherLines(now, before string) (other, lines int, ok bool) {
	a, b := strings.Split(now, "\n"), strings.Split(before, "\n")
	if len(a) != len(b) {
		return 0, 0, false
	}
	for i := range a {
		if a[i] != b[i] {
			other++
		}
		if strings.TrimSpace(a[i]) != "" {
			lines++
		}
	}
	return other, lines, true
}

// fewOther reports that less than half of the lines say something else.
func fewOther(now, before string) bool {
	other, lines, ok := otherLines(now, before)
	return ok && other <= mostOther && (other == 0 || other*2 < lines)
}

type spot struct{ route, kind, place, label string }

type key struct{ kind, place, label, row string }

func (k key) list() list { return list{k.kind, k.place} }

type list struct{ kind, place string }

func (v Visit) spot(k key) spot { return spot{v.kind(), k.kind, k.place, k.label} }

// learn marks each place where one copy says something else the second time. The place
// counts on every page of the same kind, or an advert that was the same twice by
// accident would be told.
func learn(moving map[spot]bool, v Visit) {
	if !answered(v) || !well(v.Reads[0]) || !well(v.Reads[1]) {
		return
	}
	a, b := byKey(v.Reads[0].Facts), byKey(v.Reads[1].Facts)
	for _, one := range [][2]map[key]said{{a, b}, {b, a}} {
		for k, is := range one[0] {
			if !slices.Equal(is.values, one[1][k].values) {
				moving[v.spot(k)] = true
			}
		}
	}
}

type said struct {
	values []string
	named  bool
}

func byKey(facts []Fact) map[key]said {
	out := map[key]said{}
	for _, f := range facts {
		k := key{f.Kind, f.Place, f.Label, f.Row}
		s := out[k]
		s.values, s.named = append(s.values, f.Value), f.Named
		out[k] = s
	}
	return out
}

// rowsOf is each list with what each of its rows says.
func rowsOf(facts []Fact) map[list]map[string]string {
	out := map[list]map[string]string{}
	for _, f := range facts {
		if f.Row == "" {
			continue
		}
		l := list{f.Kind, f.Place}
		if out[l] == nil {
			out[l] = map[string]string{}
		}
		out[l][f.Row] += f.Label + "\x00" + f.Value + "\x01"
	}
	return out
}

// lostRows are the rows of a that b has neither by name nor by what they say. A copy
// can give a record another key, and then only its name differs.
func lostRows(a, b map[string]string) (names []string) {
	spare := map[string]int{}
	for name, says := range b {
		if _, both := a[name]; !both {
			spare[says]++
		}
	}
	for name, says := range a {
		if _, there := b[name]; there {
			continue
		}
		if spare[says] > 0 {
			spare[says]--
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func sameRows(a, b map[string]string) bool {
	return len(a) == len(b) && len(lostRows(a, b)) == 0
}

// A page with more than one in tooMuch of its places moving says too little.
const (
	tooMuch     = 3
	fewestFacts = 12
)

// say compares what a page says that opened well on both sides.
func (r *Result) say(v, b Visit, moving map[spot]bool) {
	was, is := byKey(b.Reads[0].Facts), byKey(v.Reads[0].Facts)
	loud := 0
	for k := range was {
		if moving[v.spot(k)] {
			loud++
		}
	}
	r.Moving += loud
	if len(was) >= fewestFacts && loud*tooMuch > len(was) {
		r.Pages--
		r.skip(reasonMoving, v)
		return
	}
	var asked []question
	tell := func(c report.PageChange, facts ...key) {
		c.Page, c.Person = v.Shown(), v.Person
		asked = append(asked, question{c, []where{{v, facts}}})
	}

	lists, now := rowsOf(b.Reads[0].Facts), rowsOf(v.Reads[0].Facts)
	twice, nowTwice := rowsOf(b.Reads[1].Facts), rowsOf(v.Reads[1].Facts)
	steady := func(l list) bool { return sameRows(lists[l], twice[l]) && sameRows(now[l], nowTwice[l]) }
	for l, rows := range lists {
		lost := lostRows(rows, now[l])
		if len(lost) == 0 {
			continue
		}
		if !steady(l) {
			r.Moving++
			continue
		}
		if len(now[l]) == 0 {
			if movedElsewhere(b.Reads[0].Facts, l, v.Reads) {
				r.Reworded++
				continue
			}
			if p := r.emptied(v, b, l, len(rows)); p != nil {
				r.Problems = append(r.Problems, *p)
				if !p.Undecided {
					return
				}
				continue
			}
		}
		tell(report.PageChange{Kind: "rows_missing", Rows: len(lost), Of: len(rows), Words: strings.Join(lost[:min(3, len(lost))], ", ")})
	}

	type column struct{ kind, place, label string }
	cells := map[column]*report.PageChange{}
	first := map[column]key{}
	for _, k := range sorted(was) {
		before, after := was[k], is[k]
		if moving[v.spot(k)] || slices.Equal(before.values, after.values) {
			continue
		}
		if k.row != "" {
			if _, there := now[k.list()][k.row]; !there {
				continue
			}
			if !steady(k.list()) {
				r.Moving++
				continue
			}
		}
		one := report.PageChange{Kind: "value", Label: k.label, Before: strings.Join(before.values, " "), After: strings.Join(after.values, " "),
			Named: before.named && !strings.HasPrefix(k.label, "#")}
		// Other words are no number, and a part that is gone or renamed is only counted.
		if len(after.values) == 0 || !numbers.MatchString(one.Before) {
			r.Reworded++
			continue
		}
		if k.kind == "line" || k.kind == "item" {
			// The words around the number are the text of the page, and no label.
			one.Label, one.Words = "", k.label
		}
		if k.row == "" {
			tell(one, k)
			continue
		}
		c := column{k.kind, k.place, k.label}
		if cells[c] == nil {
			one.Kind, one.Of = "cells", len(lists[k.list()])
			one.Words = cmp.Or(one.Words, k.row)
			cells[c], first[c] = &one, k
		}
		cells[c].Rows++
	}
	for at, c := range cells {
		tell(*c, first[at])
	}
	r.asked = append(r.asked, asked...)
}

// movedElsewhere is whether what the rows of a list said still stands on the page. Then
// the list is written in another way, and it did not lose anything.
func movedElsewhere(was []Fact, l list, now []Read) bool {
	found, all := 0, 0
	for _, f := range was {
		if f.Kind != l.kind || f.Place != l.place || f.Row == "" {
			continue
		}
		text := f.Value
		if f.Kind == "item" {
			text = strings.TrimSpace(strings.Trim(f.Label, "#"))
		}
		// A number can stand anywhere, so only words count.
		if len(text) < 3 || !hasLetter.MatchString(text) || strings.Contains(text, "#") {
			continue
		}
		all++
		if strings.Contains(now[0].Text, text) || strings.Contains(now[1].Text, text) {
			found++
		}
	}
	return found*2 > all
}

// emptied is a list that showed rows twice before the change and shows none twice with
// it, while no table lost a row. The page has to say so itself: that there is nothing,
// or that something failed. Anything less is a list somebody took away, which is a question.
// Only a page that says that something failed is a problem: a new filter looks like the other.
func (r *Result) emptied(v, b Visit, l list, rows int) *Problem {
	if !r.proven {
		return nil
	}
	p := Problem{Kind: "list_emptied", Person: v.Person, Address: v.Address, Where: v.Shown(), Title: "A list failed to load with this change", Rows: rows}
	p.Detail = fmt.Sprintf("Before this change a list on the page showed entries (%d), for the same person. Now it shows none. "+
		"No table in the database was found with fewer rows than before.", rows)
	failure := onlyWithTheChange(v, b, func(r Read) []string { return r.Failure })
	empty := onlyWithTheChange(v, b, func(r Read) []string { return r.Empty })
	switch {
	case failure != "":
		p.Detail += " The page says that something failed."
		p.Quoted = "It says: " + failure
	case empty != "":
		p.Undecided, p.Quoted = true, "It says: "+empty
	default:
		return nil
	}
	if l.place != "" {
		p.Quoted = strings.TrimSpace(p.Quoted + " The list stands under: " + l.place)
	}
	return &p
}

// onlyWithTheChange is a line that both readings with the change have and neither
// before it.
func onlyWithTheChange(v, b Visit, of func(Read) []string) string {
	for _, l := range of(v.Reads[0]) {
		if strings.TrimSpace(l) != "" && slices.Contains(of(v.Reads[1]), l) && !strings.Contains(b.Reads[0].Text, l) && !strings.Contains(b.Reads[1].Text, l) {
			return l
		}
	}
	return ""
}

func sorted(m map[key]said) []key {
	out := make([]key, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b key) int {
		return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.place, b.place), cmp.Compare(a.label, b.label), cmp.Compare(a.row, b.row))
	})
	return out
}

// alike is what two questions have in common when they are one.
func alike(c report.PageChange) report.PageChange {
	if c.Kind != "page" && c.Label != "" {
		c.Page, c.Words = "", ""
	}
	c.Person, c.More = "", 0
	return c
}

// merge makes one question of the same change on several pages, and puts what matters
// first: the numbers.
func merge(in []question) []question {
	var out []question
	at := map[report.PageChange]int{}
	for _, c := range in {
		k := alike(c.PageChange)
		if i, ok := at[k]; ok {
			out[i].at = append(out[i].at, c.at...)
			if out[i].Page != c.Page {
				out[i].More++
			}
			continue
		}
		at[k] = len(out)
		out = append(out, c)
	}
	rank := func(c question) int {
		if c.Kind == "value" || c.Kind == "cells" {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(out, func(a, b question) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.Page, b.Page), cmp.Compare(a.Label, b.Label), cmp.Compare(a.Before, b.Before))
	})
	return out
}

var (
	hasLetter = regexp.MustCompile(`\p{L}`)
	// numbers is one or more of them, with sign and unit. It is value in the runner's facts.ts.
	numbers = regexp.MustCompile(`^[^\p{L}\d]{0,3}\d[\d.,:/'%+-]*[\p{L}%€$£¥]{0,3}(?:\s(?:[^\p{L}\d]{0,3}\d[\d.,:/'%+-]*[\p{L}%€$£¥]{0,3}|[\p{L}%€$£¥]{1,4}))*$`)
)

// Shown is the page as a report says it. Two records of one kind are one page.
func (v Visit) Shown() string { return urlshape.Reduce(v.Route) }

// kind is the page without its query.
func (v Visit) kind() string { return pathOf(v.Route) }
