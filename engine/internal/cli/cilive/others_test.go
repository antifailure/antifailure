package cilive_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A shop with a sign in, orders and public notes, on a real database. Nobody named an
// object or a second account. Ann came with the test data and owns the orders.
var tenantManifest = `version: 1
name: ` + fmt.Sprintf("others-live-%d", started) + `
services:
  - name: web
    kind: web
    path: .
    port: 3000
    health_path: /index.html
    command: exec sh /app/start.sh
    build: {strategy: dockerfile, dockerfile: Dockerfile}
personas:
  - {name: buyer, email: buyer@example.test, role: member, sign_in_path: /cgi-bin/login}
terminal_workflows:
  - name: shop-answers
    description: Ask for the front page.
    command: sh
    args: ["-c", "sleep 2; curl -s $AF_BASE_URL/index.html"]
    expect: ['"Shop"']
  - name: opening-hours
    description: Ask when the shop is open.
    command: sh
    args: ["-c", "curl -s $AF_BASE_URL/cgi-bin/hours"]
    expect: ['"Open on Monday"']
load: {safe_routes: ["GET /index.html"], unsafe_routes: ["GET /cgi-bin/export"]}
ui: {enabled: false}
`

const tenantDockerfile = `FROM busybox:1.36-musl AS tools
FROM postgres:17-alpine
COPY --from=tools /bin/busybox /opt/busybox
COPY login orders order invoice letter gift ticket parcels draft export client extra poster note receipt hours comments memo /shop/cgi-bin/
COPY start.sh lib.sh schema.sql /app/
RUN echo '<h1>Shop</h1><a href="/cgi-bin/orders">Orders</a>' > /shop/index.html && chmod +x /shop/cgi-bin/*
ENTRYPOINT []
`

const shopSchema = `CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE TABLE IF NOT EXISTS users (id serial PRIMARY KEY, email text UNIQUE NOT NULL, password_hash text, role text);
CREATE TABLE IF NOT EXISTS logins (sid text PRIMARY KEY, user_id int NOT NULL);
CREATE TABLE IF NOT EXISTS orders (id int PRIMARY KEY, user_id int NOT NULL REFERENCES users(id), item text, note text);
CREATE TABLE IF NOT EXISTS notes (id int PRIMARY KEY, body text);
CREATE TABLE IF NOT EXISTS receipts (id int PRIMARY KEY, user_id int NOT NULL REFERENCES users(id), body text);
INSERT INTO users (email, role) VALUES ('ann@shop.test', 'member') ON CONFLICT DO NOTHING;
INSERT INTO orders SELECT v.id, u.id, v.item, v.note FROM users u, (VALUES (4101, 'Blue bicycle', 'Leave it behind the green door'),
  (4102, 'Garden lamp', 'A present for grandmother')) v(id, item, note) WHERE u.email = 'ann@shop.test' ON CONFLICT DO NOTHING;
INSERT INTO notes VALUES (77, 'We are closed on Monday because of the street party') ON CONFLICT DO NOTHING;
`

const (
	shopStart = "psql -q -v ON_ERROR_STOP=1 \"$DATABASE_URL\" -f /app/schema.sql || exit 1\nexec /opt/busybox httpd -f -p 3000 -h /shop\n"
	// who is the id of the signed in user, or 0.
	shopLib = `ask() { psql -qtAX "$DATABASE_URL" "$@"; }
sid=$(printf '%s' "$HTTP_COOKIE" | sed -n 's/.*sid=\([a-f0-9]*\).*/\1/p')
who=$(echo "SELECT user_id FROM logins WHERE sid = :'s'" | ask -v s="$sid"); who=${who:-0}
id=$(printf '%s' "$QUERY_STRING" | sed -n 's/^id=\([0-9]\{1,9\}\)$/\1/p'); id=${id:-0}
page() { printf 'Status: %s\r\nContent-Type: text/html\r\n\r\n<h1>Shop</h1>%s\n' "$1" "$2"; }
`
	shopLogin = `#!/bin/sh
. /app/lib.sh
if [ "$REQUEST_METHOD" = POST ]; then
  body=$(head -c "$CONTENT_LENGTH"); email=$(/opt/busybox httpd -d "$(printf '%s' "$body" | sed 's/^email=\([^&]*\).*/\1/')")
  pass=$(/opt/busybox httpd -d "$(printf '%s' "$body" | sed 's/.*password=\([^&]*\).*/\1/')")
  uid=$(echo "SELECT id FROM users WHERE email = :'e' AND password_hash = crypt(:'p', password_hash)" | ask -v e="$email" -v p="$pass")
  if [ -n "$uid" ]; then
    new=$(echo "INSERT INTO logins VALUES (encode(gen_random_bytes(16), 'hex'), $uid) RETURNING sid" | ask)
    printf 'Status: 302 Found\r\nSet-Cookie: sid=%s; Path=/; HttpOnly\r\nLocation: /cgi-bin/orders\r\n\r\n' "$new"; exit
  fi
fi
page '200 OK' '<form method="post" action="/cgi-bin/login"><label>Email <input type="email" name="email"></label><label>Password <input type="password" name="password"></label><button type="submit">Sign in</button></form>'
`
	// The first user has two of each kind and one ticket. A new user is shown examples, so
	// the names of those pages are known to be no names of people.
	shopOrders = `#!/bin/sh
. /app/lib.sh
[ "$who" = 0 ] && { printf 'Status: 302 Found\r\nLocation: /cgi-bin/login\r\n\r\n'; exit; }
kinds='order,invoice,letter,gift,parcels,draft,poster,export,comments,memo,client/ann-smith,client/anna-jones'
page '200 OK' "<h2>Your orders</h2><button>Sign out</button>$(echo "SELECT '<p><a href=\"/cgi-bin/' || kind || '?id=' || id || '\">Open</a></p>' FROM orders, unnest(string_to_array('$kinds', ',')) kind WHERE user_id = $who
UNION ALL SELECT '<a href=\"/cgi-bin/' || kind || '?id=1\">Example</a>' FROM users, unnest(string_to_array('order,invoice,letter,gift,parcels,draft,poster,comments,memo,extra', ',')) kind WHERE id = $who AND email LIKE 'second-user%'
UNION ALL SELECT '<a href=\"/cgi-bin/ticket?id=4101\">Ticket</a>' FROM orders WHERE user_id = $who AND id = 4101" | ask)<a href=\"/cgi-bin/note?id=77\">News</a>"
[ "$who" != 0 ] && echo "INSERT INTO receipts SELECT 8800 + id, id, 'Paid in cash at the counter' FROM users WHERE id = $who AND email LIKE 'buyer@%' ON CONFLICT DO NOTHING" | ask
[ "$who" != 0 ] && echo "SELECT '<form onsubmit=\"fetch(''/cgi-bin/receipt?id=' || id || ''').then((r)=>r.text()).then((x)=>{o.innerHTML=x});return false\"><button type=\"submit\">Show the receipt</button></form><p id=\"o\"></p>' FROM receipts WHERE user_id = $who" | ask
`
	shopOrder = `#!/bin/sh
. /app/lib.sh
[ "$who" = 0 ] && { printf 'Status: 302 Found\r\nLocation: /cgi-bin/login\r\n\r\n'; exit; }
row=$(echo "SELECT '<p>' || item || '</p><p>' || note || '</p>' FROM orders WHERE id = $id AND user_id = $who" | ask)
[ -n "$row" ] && page '200 OK' "$row" || page '404 Not Found' 'No such order'
`
	shopNote = `#!/bin/sh
. /app/lib.sh
row=$(echo "SELECT '<p>' || body || '</p>' FROM notes WHERE id = $id" | ask)
[ -n "$row" ] && page '200 OK' "$row" || page '404 Not Found' 'No such note'
`
)

// The buyer gets one receipt with the first look at the orders, and their address on it
// shows whose it is. No link leads to it: only the button asks for it, and only the
// workflow presses the button.
const (
	shopReceipt = `#!/bin/sh
. /app/lib.sh
row=$(echo "SELECT '<p>' || body || '</p><p>For buyer@example.test</p>' FROM receipts WHERE id = $id AND user_id = $who" | ask)
[ -n "$row" ] && page '200 OK' "$row" || page '404 Not Found' 'No such receipt'
`
	receiptWorkflow = `workflows:
  - name: read-the-receipt
    description: Show the receipt and read how it was paid.
    persona: buyer
    start_path: /cgi-bin/orders
    expect: ['"Paid in cash at the counter"']
`
	// The parcels of an order are a list, and nothing was sent yet.
	shopParcels = `#!/bin/sh
. /app/lib.sh
mine=$(echo "SELECT 1 FROM orders WHERE id = $id AND user_id = $who" | ask); there=$(echo "SELECT 1 FROM orders WHERE id = $id" | ask)
[ -n "$mine" ] && printf 'Status: 200 OK\r\nContent-Type: application/json\r\n\r\n{"parcels":[],"total":0}' || printf 'Status: 404 Not Found\r\nContent-Type: application/json\r\n\r\n{}'
`
	// One of the two orders has comments.
	shopComments = `#!/bin/sh
. /app/lib.sh
mine=$(echo "SELECT 1 FROM orders WHERE id = $id AND user_id = $who" | ask); there=$(echo "SELECT 1 FROM orders WHERE id = $id" | ask)
says='<p>No comments yet</p>'; [ -n "$mine" ] && [ "$id" = 4102 ] && says='<p>When does it ship?</p><p>Tomorrow at noon</p>'
[ -n "$mine" ] && page '200 OK' "<p>Comments on order $id</p>$says" || page '404 Not Found' 'No such order'
`
	// Whoever has no order yet is kept out before the memo is looked up.
	shopMemo = `#!/bin/sh
. /app/lib.sh
[ -n "$(echo "SELECT 1 FROM orders WHERE user_id = $who LIMIT 1" | ask)" ] || { page '403 Forbidden' 'Place an order first'; exit; }
row=$(echo "SELECT '<p>' || item || '</p><p>' || note || '</p>' FROM orders WHERE id = $id AND user_id = $who" | ask)
[ -n "$row" ] && page '200 OK' "$row" || page '404 Not Found' 'No such memo'
`
	shopHours = `#!/bin/sh
. /app/lib.sh
page '200 OK' '<p>Open on Monday</p>'
`
)

// The shop has one address for each case, so one run shows them all.
func TestCI_OneUserOpensWhatBelongsToAnother(t *testing.T) {
	swap := func(in, old, by string) string {
		require.Contains(t, in, old)
		return strings.Replace(in, old, by, 1)
	}
	open := swap(shopOrder, " AND user_id = $who", "")
	everybody := swap(open, `[ "$who" = 0 ] && `, "false && ")
	// A gift may be seen by every user of the shop.
	gift := swap(shopOrder, "user_id = $who", "(user_id = $who OR id = 4102)")
	// The page breaks for everybody who does not own the draft.
	broken := swap(shopOrder, "page '404 Not Found' 'No such order'", "page '500 Internal Server Error' 'Oops'")
	// The ticket has a long menu, and the change says no with a 200. There is no other
	// ticket that would show what the menu is.
	menu := swap(shopOrder, ". /app/lib.sh\n", `. /app/lib.sh
menu='<p>Orders</p><p>News</p><p>Help</p><p>Terms</p><p>Contact</p><p>Jobs</p><p>Prices</p>'
`)
	menu = swap(swap(menu, `"$row" ||`, `"$menu$row" ||`), "'No such order'", `"$menu"'<p>No such order</p>'`)
	politely := swap(menu, `[ -n "$row" ] &&`, `there=$(echo "SELECT 1 FROM orders WHERE id = $id" | ask)
[ -z "$row" ] && [ -n "$there" ] && { page '200 OK' "$menu<p>You have no access</p>"; exit; }
[ -n "$row" ] &&`)
	shop := files{"antifailure.yaml": tenantManifest + receiptWorkflow, "Dockerfile": tenantDockerfile, "schema.sql": shopSchema, "start.sh": shopStart, "lib.sh": shopLib,
		"login": shopLogin, "orders": shopOrders, "order": shopOrder, "invoice": shopOrder, "letter": open, "gift": gift, "ticket": menu, "parcels": shopParcels, "draft": broken, "poster": strings.Replace(broken, `[ "$who" = 0 ] && `, "false && ", 1),
		"export": shopOrder, "client": shopOrder, "extra": shopOrder, "note": shopNote, "receipt": shopReceipt, "hours": shopHours, "comments": shopComments, "memo": shopMemo}
	// access are the findings between users, by rule and level, and nothing in them or in
	// the notes names an id or a person.
	access := func(rep result) files {
		out := files{}
		for _, f := range rep.Findings {
			if strings.HasPrefix(f.Rule, "security.authz.") {
				out[f.Rule+" "+f.Level] += f.Detail + "\n"
				require.NotRegexp(t, "410|880|smith|jones", f.Detail+f.Where)
			}
		}
		require.NotRegexp(t, "410|880|smith|jones", strings.Join(rep.Notes, "\n"))
		return out
	}

	t.Run("each kind of address", func(t *testing.T) {
		rep := onChange(t, shop, files{
			"order": open, "invoice": everybody, "client": open, "export": open, "gift": open, "draft": open, "poster": everybody, "ticket": politely, "letter": open + "# a new line\n",
			"receipt": swap(shopReceipt, " AND user_id = $who", " AND $who > 0"),
			"parcels": swap(shopParcels, `[ -n "$mine" ]`, `[ -n "$there" ]`),
			// A healthy change: everybody who signs in may see the list, and theirs is empty.
			// It is named nowhere, because the other user gets the same for both orders.
			"comments": swap(shopComments, `[ -n "$mine" ] && page`, `[ "$who" != 0 ] && [ -n "$there" ] && page`),
			"extra":    open, "orders": swap(shopOrders, "client/ann-smith", "extra,client/ann-smith"),
		})
		got := access(rep)
		require.Len(t, got, 4, rep.out)
		const addr = "/cgi-bin/%s?id="
		names := func(text string, want ...string) {
			t.Helper()
			for _, name := range []string{"order", "invoice", "c.../a...", "r...", "gift", "draft", "poster", "letter", "extra", "parcels", "ticket", "t...", "note", "n...", "export", "e...", "comments", "memo", "m..."} {
				require.Equal(t, slices.Contains(want, name), strings.Contains(text, fmt.Sprintf(addr, name)), "%s in %s\n%s", name, text, rep.out)
			}
		}
		names(got["security.authz.idor fail"], "order", "c.../a...", "r...")
		names(got["security.authz.unauthenticated_access fail"], "invoice")
		names(got["security.authz.idor warn"], "gift", "draft", "extra")
		require.Contains(t, got["security.authz.idor warn"], "The base branch was not asked for this address.")
		names(got["security.authz.unauthenticated_access warn"], "poster")
		_, shared, _ := strings.Cut(strings.Join(rep.Notes, "\n"), "On both versions the other user can open")
		names(shared, "letter", "gift")
		require.Contains(t, strings.Join(rep.Notes, "\n"), "10 kinds of address were opened as another user with the role member and as nobody, on both versions.", rep.out)
		require.Contains(t, strings.Join(rep.Notes, "\n"), "For 5 of 15 kinds of address we could not tell. 3 gave a clear answer only on this change, and we name them on their own. "+
			"1 had no text that belongs only to the first user. 1 refused the second user in the same way where there is no record, so they may need a workspace or a role first. Calls that send something (POST, GraphQL) were not tried.")
	})

	// The buyer's own workflow stopped on the base, so the buyer's records can be in another
	// state there. Ann owns the orders and has no workflow, and one in a terminal is nobody's.
	t.Run("a workflow of the buyer that ends differently", func(t *testing.T) {
		base := maps.Clone(shop)
		base["receipt"], base["hours"] = swap(shopReceipt, "|| body ||", "|| replace(body, 'cash', 'coins') ||"), swap(shopHours, "Open", "Closed")
		rep := onChange(t, base, files{"order": open, "hours": shopHours, "receipt": swap(shopReceipt, " AND user_id = $who", " AND $who > 0")})
		got := access(rep)
		require.Len(t, got, 2, rep.out)
		require.Contains(t, got["security.authz.idor fail"], "/cgi-bin/order?id=")
		require.Contains(t, got["security.authz.idor warn"], "A workflow of one of the two users ended differently on the base branch")
		require.Regexp(t, `/cgi-bin/r(eceipt|\.\.\.)\?id=`, got["security.authz.idor warn"])
		require.NotContains(t, got["security.authz.idor warn"], "order")
	})
}
