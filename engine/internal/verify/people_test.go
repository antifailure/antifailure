package verify_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/verify"
)

func judge(table, column string, values ...string) (string, int) {
	var s verify.Shape
	for _, v := range values {
		s.Add(v)
	}
	return s.Judge(table, column)
}

func list(s string) []string { return strings.Split(s, "|") }

// repeat writes each value n times, as a column of states does.
func repeat(n int, values ...string) []string {
	var out []string
	for range n {
		out = append(out, values...)
	}
	return out
}

// Everybody here is made up.
func TestShape_FindsPeople(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		why, table, column, want string
		values                   []string
	}{
		{"the column says so", "users", "display_name", verify.LooksPerson, list("Quorra Venn|Isolde Marrable|Bram Oskarsen")},
		{"the table says so", "patients", "name", verify.LooksPerson, list("Quorra Venn|Isolde Marrable|Bram Oskarsen")},
		{"camel case", "Order", "customerName", verify.LooksPerson, list("Quorra Venn|Isolde Marrable")},
		{"one word", "people", "surname", verify.LooksPerson, list("Venn|Marrable|Oskarsen")},
		{"one person", "users", "full_name", verify.LooksPerson, list("Quorra Venn")},
		{"another language", "kunden", "nachname", verify.LooksPerson, list("Vennhof|Öztürkoglu|Marrable")},
		{"cyrillic", "users", "name", verify.LooksPerson, list("Квёнел Тильда|Марабель Изольда")},
		{"chinese", "users", "name", verify.LooksPerson, list("欧阳小明|司马青云|诸葛月")},
		{"arabic", "users", "name", verify.LooksPerson, list("ليلى الخطيب|سمير النجار")},
		{"only the values say so", "t1", "c7", verify.LooksPerson, list("Maria Quennel|Peter Marrable|Zorro Blip|Anna Venn")},
		{"family name first", "t1", "c7", verify.LooksPerson, list("Quennel, Maria|Marrable, Peter|Venn, Anna")},
		{"capitals", "customer", "last_name", verify.LooksPerson, list("QUENNEL|MARRABLE|VENN")},
		{"with a title", "t1", "c7", verify.LooksPerson, list("Dr. Maria Quennel|Mr Peter Marrable|Mrs. Anna Venn")},
		{"on a card", "payments", "cardholder", verify.LooksPerson, list("Quorra Venn|Isolde Marrable")},
		{"spanish", "t1", "apellido", verify.LooksPerson, list("Venn|Marrable|Oskarsen")},
		{"french", "clients", "nom", verify.LooksPerson, list("Venn|Marrable|Oskarsen")},
		{"streets in a note", "t1", "comment", verify.LooksText, list("12 Marrable Street|7b Quennel Rd, Flat 3")},
		{"names as a note", "t1", "comment", verify.LooksText, list("Maria Quennel|Peter Marrable")},
		{"few people on many rows", "tickets", "assigned_to", verify.LooksPerson, repeat(500, list("Maria Quennel|Peter Marrable|Zorro Blip")...)},
		{"streets", "t1", "c7", verify.LooksAddress, list("12 Marrable Street|7b Quennel Rd, Flat 3|400 North Venn Avenue")},
		{"german streets", "t1", "c7", verify.LooksAddress, list("Quennelstraße 12|Am Vennweg 4|Marrableplatz 1")},
		{"the column says address", "orders", "shipping_address", verify.LooksAddress, list("Plot 9 Quennel Estate|Flat 3, Venn Mansions")},
		{"a name in a note", "tickets", "notes", verify.LooksText, list("Please call Maria Quennel back about the broken lid|Closed after a day, nothing left to do here")},
		{"names in any text", "t1", "c7", verify.LooksText, list("we spoke with Maria Quennel about the lid|the parcel for Peter Marrable came back twice|nothing left to do here at all")},
		{"json", "users", "metadata", verify.LooksPerson, list(`{"name":"Quorra Venn","plan":"pro"}|{"name":"Isolde Marrable","plan":"free"}`)},
		{"json, further in", "events", "payload", verify.LooksPerson, list(`{"customer":{"name":"Quorra Venn"}}|{"customer":{"name":"Isolde Marrable"}}`)},
		{"json, a list", "events", "payload", verify.LooksPerson, list(`{"seen_by":["Maria Quennel","Peter Marrable"]}`)},
		{"json, keyed by name", "users", "extra", verify.LooksPerson, list(`{"Maria Quennel":1}|{"Peter Marrable":2,"lid":3}`)},
		{"json in a list", "t1", "c7", verify.LooksPerson, list(`{"{\"name\": \"Maria Quennel\"}","{\"name\": \"Peter Marrable\"}"}`)},
		{"a list", "t1", "c7", verify.LooksPerson, list(`{"Maria Quennel","Peter Marrable"}|{"Anna Venn",lid}`)},
	} {
		t.Run(tc.why, func(t *testing.T) {
			t.Parallel()
			got, rows := judge(tc.table, tc.column, tc.values...)
			require.Equal(t, tc.want, got)
			require.Positive(t, rows)
		})
	}
}

// What must never stop a copy, and must not even be listed.
func TestShape_IsSilentAboutThings(t *testing.T) {
	t.Parallel()
	var ids, slugs, hashes []string
	for i := range 200 {
		ids = append(ids, fmt.Sprintf("ORD-%05d", i*37))
		slugs = append(slugs, fmt.Sprintf("blue-kettle-%d", i))
		hashes = append(hashes, fmt.Sprintf("%040x", i*7919))
	}
	for _, tc := range []struct {
		why, table, column string
		values             []string
	}{
		{"states", "orders", "status", repeat(20, "In Progress", "Not Started", "Done")},
		{"few values on many rows", "t1", "c7", repeat(20, "In Progress", "Not Started", "All Done")},
		{"states with one row each", "ticket_statuses", "name", list("In Progress|Not Started|Waiting For Parts")},
		{"countries", "countries", "name", list("New Zealand|Costa Rica|South Africa|San Marino")},
		{"country codes", "users", "country", list("DE|US|FR|NZ")},
		{"products in french", "produits", "nom", list("Chaise|Lampe|Tapis")},
		{"products", "products", "name", list("Blue Kettle|Garden Hose|Steel Ladder|Oak Table")},
		{"a product on an order", "order_lines", "product_name", list("Blue Kettle|Garden Hose|Steel Ladder")},
		{"product texts", "products", "description", list("A kettle that is blue and holds two litres|A hose for a garden of any size you like")},
		{"groups of users", "user_groups", "name", list("Power Users|Early Birds|Night Owls")},
		{"kinds of customer", "customers", "customer_type", list("Gold Partner|Silver Partner|Walk In")},
		{"ids", "orders", "reference", ids},
		{"slugs", "pages", "slug", slugs},
		{"hashes", "files", "digest", hashes},
		{"versions", "releases", "version", list("1.2.3|1.2.4-rc.1|2.0.0")},
		{"addresses of machines", "wallets", "address", list("0x9f3a11|0x77be20|0x1c4d9e")},
		{"browsers", "sessions", "user_agent", list("Mozilla/5.0 (X11; Linux x86_64)|curl/8.4.0")},
		{"locales", "users", "locale", list("de_DE|en-US|pt-BR")},
		{"zones", "users", "timezone", list("Europe/Berlin|America/New_York|Asia/Tokyo")},
		{"flags in json", "users", "settings", list(`{"theme":"dark","tabs":["home","inbox"],"beta":true}`)},
		{"empty", "users", "name", list("|  ")},
		{"nothing", "users", "name", nil},
	} {
		t.Run(tc.why, func(t *testing.T) {
			t.Parallel()
			got, rows := judge(tc.table, tc.column, tc.values...)
			require.Empty(t, got)
			require.Zero(t, rows)
		})
	}
}

// When it is not clear, the column is named and nothing is refused.
func TestShape_NamesWhatIsNotClear(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		why, table, column string
		values             []string
	}{
		{"few of the staff on many rows", "shifts", "employee", repeat(40, list("Quorra Venn|Isolde Marrable|Bram Oskarsen")...)},
		{"some people among many things", "t1", "c7", append(codes(9300), firstNames(700)...)},
		{"titles of something", "t1", "c7", list("Blue Kettle|Garden Hose|Steel Ladder")},
		{"sentences", "t1", "c7", list("nothing left to do here at all|the lid was replaced on the same day")},
		{"brands named after people", "brands", "name", list("Peter Marrable|Anna Venn|Blue Kettle")},
		{"cities of saints", "offices", "site", list("San Francisco|San Diego|Santa Barbara|San Antonio")},
		{"a place in a sentence", "t1", "c7", list("we open in San Francisco Bay next week|we open in San Diego Harbour next year")},
	} {
		t.Run(tc.why, func(t *testing.T) {
			t.Parallel()
			got, _ := judge(tc.table, tc.column, tc.values...)
			require.Equal(t, verify.LooksUnclear, got)
		})
	}
}

func TestShape_CountsRowsAndNotOnlyDifferentValues(t *testing.T) {
	t.Parallel()
	_, rows := judge("tickets", "assigned_to", repeat(500, "Maria Quennel", "Peter Marrable", "Blue Kettle")...)
	require.Equal(t, 1000, rows)
}

// Whoever writes the data may nest it as deep as they like.
func TestShape_TakesAValueApartToADepth(t *testing.T) {
	t.Parallel()
	nested := func(n int) string {
		return strings.Repeat(`{"a":`, n) + `"Maria Quennel"` + strings.Repeat("}", n)
	}
	in := func(n int) string {
		v := "Maria Quennel"
		for range n {
			b, _ := json.Marshal([]string{v})
			v = string(b)
		}
		return v
	}
	for _, value := range []func(int) string{nested, in} {
		got, _ := judge("t1", "c7", value(3), strings.Replace(value(3), "Maria", "Peter", 1))
		require.Equal(t, verify.LooksPerson, got)
		got, _ = judge("t1", "c7", value(12), strings.Replace(value(12), "Maria", "Peter", 1))
		require.NotEqual(t, verify.LooksPerson, got, "plain text from there on")
	}
	long := `["Maria Quennel","Peter Marrable","` + strings.Repeat("x", 1<<16) + `"]`
	got, _ := judge("t1", "c7", long, long+" ")
	require.NotEqual(t, verify.LooksPerson, got)
}

func codes(n int) (out []string) {
	for i := range n {
		out = append(out, fmt.Sprintf("k%d", i))
	}
	return out
}

// firstNames are n different values that begin with a first name.
func firstNames(n int) (out []string) {
	for i := range n {
		out = append(out, "Maria Quennel"+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	return out
}
