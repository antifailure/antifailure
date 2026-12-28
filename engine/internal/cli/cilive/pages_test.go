package cilive_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/cli/cilive"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// A small shop in two real copies with a database each. Every page shows the same orders, and
// a change does something else to each of them, so one run holds many cases.

const shopManifest = `version: 1
name: ` + cilive.Name + `
services:
  - name: web
    kind: web
    path: .
    port: 3000
    health_path: /index.html
    command: exec httpd -f -p 3000 -h /www
    build: {strategy: dockerfile, dockerfile: Dockerfile}
database: {seed: 'docker run --rm -i --network host postgres:17-alpine psql -v ON_ERROR_STOP=1 "$DATABASE_URL" < seed.sql'}
personas:
  - {name: visitor, login: none}
workflows:
  - name: sees-orders
    description: Open the orders of the shop.
    persona: visitor
    start_path: /cgi-bin/orders
    expect: ['"Orders"']
  - name: adds-an-order
    description: Add an order to the shop.
    persona: visitor
    start_path: /cgi-bin/orders
    expect: ['"Order added"']
ui: {duration: 30s}
`

const shopDockerfile = `FROM alpine:3.25
RUN apk add --no-cache postgresql-client busybox-extras
COPY . /src
RUN mkdir -p /www/cgi-bin && cd /src && cp add /www/cgi-bin/ && for p in page-*; do cp $p /www/cgi-bin/${p#page-}; done && (cat ".git/$(sed 's/^ref: //' .git/HEAD)" || cat version) > /commit && test -s /commit
RUN (echo '<!doctype html><html lang="en"><meta name="viewport" content="width=device-width"><title>Shop</title>'; cd /src; for p in page-*; do echo "<p><a href=\"/cgi-bin/${p#page-}\">The ${p#page-} page</a></p>"; done) > /www/index.html && chmod +x /www/cgi-bin/*
`

const shopSeed = `CREATE TABLE orders (id serial PRIMARY KEY, customer text NOT NULL, cents integer NOT NULL, refunded boolean NOT NULL);
INSERT INTO orders (customer, cents, refunded) VALUES ('Harbour Cafe', 1250, false), ('Station Books', 2400, false),
  ('Orchard Farm', 3100, false), ('Meadow School', 4075, false), ('Quarry Sports', 5250, true), ('Willow Clinic', 6000, false);
`

// The time, a key made by chance, a count of its openings and the commit the copy was made
// from stand on the page, because the pages of real applications have them. git writes the
// commit into version for the copy without the change, which has no history. There the count of
// what is unread is one more at the first look, as in an application whose pages were opened
// in another order, and the count of the last seconds as well. Both move later by themselves.
const shopPage = `#!/bin/sh
ask() { psql "$DATABASE_URL" -tAc "$1"; }
sum=$(ask "SELECT to_char(sum(cents) / 100.0, 'FM999990.00') FROM orders WHERE NOT refunded")
rows=$(ask "SELECT '<tr><td>' || customer || '</td><td>' || to_char(cents / 100.0, 'FM999990.00') || '</td></tr>' FROM orders ORDER BY id")
[ -n "$rows" ] || none='<p>No orders yet</p>'
mine=/tmp/$(basename "$0")
echo x >> $mine.seen
[ -e $mine.first ] || date +%s > $mine.first
unread=195 lately=2; [ -e /src/.git ] || unread=196 lately=3
[ $(wc -l < $mine.seen) -le 2 ] || unread=190
[ $(($(date +%s) - $(cat $mine.first))) -lt 4 ] || lately=0
printf 'Content-Type: text/html\r\n\r\n'
cat <<END
<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width"><title>Orders</title></head><body><main><h1>Orders</h1>
<p>Every order of the shop, with what was paid for it and by whom.</p>
<dl><dt>Revenue</dt><dd>$sum</dd><dt>Unread</dt><dd>$unread</dd><dt>In the last seconds</dt><dd>$lately</dd><dt>Runs at</dt><dd>$(cut -c1-8 /commit)</dd></dl>
<table><thead><tr><th>Customer</th><th>Total</th></tr></thead><tbody>$rows</tbody></table>$none
<p>Made at $(date -u +%Y-%m-%dT%H:%M:%SZ) with key $(cat /proc/sys/kernel/random/uuid)</p>
<p>Opened $(wc -l < $mine.seen) times</p></main></body></html>
END
`

// A workflow adds an order of 10.00, in both copies.
const shopAdd = `#!/bin/sh
psql "$DATABASE_URL" -qc "INSERT INTO orders (customer, cents, refunded) VALUES ('New Bakery', 1000, false)"
printf 'Content-Type: text/html\r\n\r\n<!doctype html><html lang="en"><meta name="viewport" content="width=device-width"><title>Added</title><main><h1>Order added</h1><a href="/cgi-bin/orders">Orders</a></main></html>'
`

const shopSignIn = `<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width"><title>Orders</title></head><body><main><h1>Orders</h1><p>Sign in</p></main></body></html>
`

// shopHidden stands before a page and hides its text.
const shopHidden = `<style>main{display:none}</style>`

// edit is what a change does to one page: the first is replaced by the second.
type edit [2]string

// onPages is the whole of af ci about a change that does this to each page of the shop. compared
// is how many pages were, with the front page, so that a silent page is one that was looked at.
func onPages(t *testing.T, name string, compared int, change map[string]edit) result {
	t.Helper()
	base, edits := files{
		"antifailure.yaml": strings.Replace(shopManifest, cilive.Name, fmt.Sprintf("%s-%d", name, started), 1), "Dockerfile": shopDockerfile,
		"seed.sql": shopSeed, "add": shopAdd, "version": "$Format:%H$\n", ".gitattributes": "version export-subst\n",
	}, files{}
	for page, e := range change {
		was := shopPage
		if page == "orders" {
			was = strings.Replace(was, "</main></body>", `<form method="post" action="/cgi-bin/add"><button>Add order</button></form></main></body>`, 1)
		}
		require.Equal(t, 1, strings.Count(was, e[0]), page)
		base["page-"+page], edits["page-"+page] = was, strings.Replace(was, e[0], e[1], 1)
	}
	r := onChange(t, base, edits)
	require.Len(t, r.Workflows, 2, r.out)
	require.Equal(t, "pass", r.Workflows[1].Verdict, "without a new order nothing is proven: %s", r.out)
	note := ""
	for _, n := range r.Notes {
		if strings.HasPrefix(n, "Pages compared") {
			note = n
		}
	}
	t.Log(note)
	require.Contains(t, note, fmt.Sprintf("over the same data: %d.", compared), r.out)
	return r
}

// Two pages broke, and each is said once. To the others the change does nothing, or writes other
// words on purpose, and nothing is said about them: the workflow moves the total in both copies,
// and two counts are one less with the change because they were read later.
func TestCI_PagesThatBrokeAndPagesThatSayTheSame(t *testing.T) {
	r := onPages(t, "pages-same-live", 6, map[string]edit{
		"orders":  {"#!/bin/sh\n", "#!/bin/sh\n# nothing\n"},
		"nothing": {"#!/bin/sh\n", "#!/bin/sh\n# nothing again\n"},
		"words":   {"Every order of the shop, with what was paid for it and by whom.", "All that people bought from us, and the price of each one."},
		"load": {"FROM orders ORDER BY id\")\n[ -n \"$rows\" ] || none='<p>No orders yet</p>'",
			"FROM orders WHERE cents < 0 ORDER BY id\")\n[ -n \"$rows\" ] || none='<p>Could not load the orders</p>'"},
		"broken": {"printf 'Content", "printf 'Status: 500 Broken\\r\\nContent"},
	})
	require.Empty(t, r.PageChanges, r.out)
	require.Equal(t, []string{"fail /cgi-bin/load"}, r.found("ui.list_emptied"), r.out)
	require.Contains(t, r.out, "Could not load the orders")
	// The inspection of the interface can have found it as well, and then only that is told.
	require.Subset(t, []string{"fail /cgi-bin/broken"}, r.found("ui.page_lost"), r.out)
	require.LessOrEqual(t, len(r.found("ui.page_lost")), 1, r.out)
	require.True(t, slices.ContainsFunc(r.Findings, func(f cilive.Finding) bool {
		return strings.HasPrefix(f.Rule, "ui.") && f.Level == "fail" && f.Where == "/cgi-bin/broken"
	}), r.out)
	require.Contains(t, r.out, "Not ready to merge")
}

// None of these is known to be wrong, so each is a question.
func TestCI_PagesThatAskAQuestion(t *testing.T) {
	r := onPages(t, "pages-ask-live", 7, map[string]edit{
		"orders":  {" WHERE NOT refunded", ""},
		"double":  {"sum(cents) / 100.0", "sum(cents) / 50.0"},
		"fewer":   {"FROM orders ORDER BY id", "FROM orders WHERE id <> 3 ORDER BY id"},
		"none":    {"FROM orders ORDER BY id", "FROM orders WHERE cents < 0 ORDER BY id"},
		"members": {"cat <<END\n", "cat <<END\n" + shopSignIn + "END\nexit\ncat <<END\n"},
		"away":    {"printf 'Content", "printf 'Status: 302 Found\\r\\nLocation: /index.html\\r\\nContent"},
		// It is only broken while the app is young.
		"young": {"printf 'Content", "[ $(wc -l < $mine.seen) -gt 2 ] || printf 'Status: 500 Broken\\r\\n'\nprintf 'Content"},
		// Its text is drawn late in the first look only.
		"late": {"cat <<END\n", "[ $(wc -l < $mine.seen) -gt 1 ] || echo \"" + shopHidden + "<script>setTimeout(() => document.querySelector('style').remove(), 3000)</script>\"\ncat <<END\n"},
		// And this one is empty every second time.
		"blinks": {"cat <<END\n", "[ $(($(wc -l < $mine.seen) % 2)) = 0 ] || echo \"" + shopHidden + "\"\ncat <<END\n"},
	})
	require.Empty(t, append(r.found("ui.list_emptied"), r.found("ui.page_lost")...), r.out)
	asked := map[string]report.PageChange{}
	for _, c := range r.PageChanges {
		asked[strings.TrimPrefix(c.Page, "/cgi-bin/")] = c
	}
	kinds := map[string]string{}
	for page, c := range asked {
		kinds[page] = c.Kind
	}
	require.Equal(t, map[string]string{"orders": "value", "double": "value", "fewer": "rows_missing", "none": report.PageListEmpty,
		"members": report.PageAlmostEmpty, "away": "page"}, kinds, r.out)
	require.Len(t, r.PageChanges, len(kinds), "each is asked once: %s", r.out)
	// The word beside a number can be a person's name, so only this machine sees it.
	require.Equal(t, []string{"", "168.25", "220.75"}, []string{asked["orders"].Label, asked["orders"].Before, asked["orders"].After})
	require.Equal(t, []string{"", "168.25", "336.50"}, []string{asked["double"].Label, asked["double"].Before, asked["double"].After})
	for _, says := range []string{"Revenue", "No orders yet", "It says: Sign in", "Did you mean to?", "well both times later: 1 (/cgi-bin/young)",
		"were not drawn yet in one of four looks: 1 (/cgi-bin/late)", "The page /cgi-bin/blinks could not be judged",
		"Could not tell if this is ready to merge"} {
		require.True(t, strings.Contains(r.out, says), "%s\nIt does not say: %s", r.out, says)
	}
}
