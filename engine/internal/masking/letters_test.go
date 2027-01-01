package masking_test

import (
	"context"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

// Made-up people, one per script, and what a letter of each must become.
var lettersByScript = []struct {
	name, in string
	stays    []*unicode.RangeTable
}{
	{"latin", "Tilda Quennel", []*unicode.RangeTable{unicode.Latin}},
	{"accents", "Žofie Šťastná ÖÇ", []*unicode.RangeTable{unicode.Latin}},
	{"loose accents", "Jose\u0301 A\u0308nne", []*unicode.RangeTable{unicode.Latin}},
	{"cyrillic", "Тильда Квёнел", []*unicode.RangeTable{unicode.Cyrillic}},
	{"greek", "Θάλεια Ζωγράφου", []*unicode.RangeTable{unicode.Greek}},
	{"hebrew", "תמר כהנוביץ", []*unicode.RangeTable{unicode.Hebrew}},
	{"arabic", "ليلى الخطيب", []*unicode.RangeTable{unicode.Arabic}},
	{"devanagari", "मीरा शर्मा", []*unicode.RangeTable{unicode.Devanagari}},
	{"thai", "สมชาย ใจดี", []*unicode.RangeTable{unicode.Thai}},
	{"hiragana", "さくらこ", []*unicode.RangeTable{unicode.Hiragana}},
	{"katakana", "キャサリーン", []*unicode.RangeTable{unicode.Katakana}},
	{"hangul", "김하늘별", []*unicode.RangeTable{unicode.Hangul}},
	{"han", "欧阳小明华", []*unicode.RangeTable{unicode.Han}},
	{"han outside the basic plane", "𠮷野𠮟𡈽", []*unicode.RangeTable{unicode.Han}},
	// Scripts the table does not name become letters all the same.
	{"tamil", "கயல்விழி", []*unicode.RangeTable{unicode.Latin}},
	{"georgian", "თამთა ქვენელი", []*unicode.RangeTable{unicode.Latin}},
	{"gothic, outside the basic plane", "𐌸𐌹𐌻𐌳𐌰", []*unicode.RangeTable{unicode.Latin}},
	{"mixed", "Tilda Тильда 欧阳 07700 900123", []*unicode.RangeTable{unicode.Latin, unicode.Cyrillic, unicode.Han}},
	{"beside a number", "+44 20 7946 0958 (Tilda, после 18 ч.)", []*unicode.RangeTable{unicode.Latin, unicode.Cyrillic}},
}

// A name in a column with one of these rules stayed whole, because only digits, or
// only digits and the letters a to z, were replaced.
func TestInPlaceTransforms_ReplaceTheLettersOfEveryScript(t *testing.T) {
	t.Parallel()
	for _, transform := range []string{"phone", "string_fpe", "postcode"} {
		for _, tc := range lettersByScript {
			t.Run(transform+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				got := apply(t, transform, col("users", "contact"), tc.in)
				in, out := []rune(tc.in), []rune(got)
				require.Len(t, out, len(in), "a varchar(n) that held the value holds its replacement")
				stood, letters := 0, 0
				for i, r := range in {
					switch {
					case unicode.IsDigit(r):
						require.True(t, unicode.IsDigit(out[i]))
					case unicode.IsLetter(r) || unicode.IsMark(r):
						letters++
						if out[i] == r {
							stood++
						}
						require.True(t, unicode.In(out[i], tc.stays...), "%q at %d became %q, of another script", r, i, out[i])
						if unicode.IsLetter(r) {
							require.Equal(t, unicode.IsUpper(r), unicode.IsUpper(out[i]), "%q at %d changed case", r, i)
						}
					default:
						require.Equal(t, r, out[i], "punctuation at %d", i)
					}
				}
				// One letter in twenty or so draws itself.
				require.LessOrEqual(t, stood*3, letters, "%d of %d letters stand in %q", stood, letters, got)
				for _, word := range strings.Fields(tc.in) {
					if len([]rune(word)) > 3 && !unicode.IsDigit([]rune(word)[1]) {
						require.NotContains(t, got, word)
					}
				}
				require.Equal(t, got, apply(t, transform, col("users", "contact"), tc.in), "the same value has one replacement, or joins break")
			})
		}
	}
}

// What the rules did right they still do, to the byte: these were written by the
// code before letters were replaced, so a copy of plain values does not change.
// The phone rows were written again when a phone number became one nobody can have.
func TestInPlaceTransforms_PlainValuesComeOutAsBefore(t *testing.T) {
	t.Parallel()
	for _, tc := range [][3]string{
		{"phone", "+1 415 555 0132", "+1 000 645 9146"},
		{"phone", "(415) 555-0132", "(000) 469-4424"},
		{"phone", "07700 900123", "00005 335603"},
		{"phone", "415 555 0132 ext. 12", "000 469 4424 ext. 63"},
		{"phone", "tel:+44-20-7946-0958", "tel:+10-00-9673-3414"},
		{"string_fpe", "ORD-2024-00193", "NOL-6716-28570"},
		{"string_fpe", "ab12CD34", "qg36TN39"},
		{"string_fpe", "Tilda Quennel", "Kjgzp Gywinol"},
		{"postcode", "SW1A 1AA", "FR7L 7PW"},
		{"postcode", "94103", "32703"},
		{"postcode", "1010 AB", "8684 CB"},
	} {
		require.Equal(t, tc[2], apply(t, tc[0], col("users", "contact"), tc[1]), "%s of %q", tc[0], tc[1])
	}
}

func TestPhone_KeepsTheWordsThatArePartOfANumber(t *testing.T) {
	t.Parallel()
	for in, word := range map[string]string{
		"415 555 0132 ext. 12": "ext.", "tel:+14155550132": "tel:", "4155550132x99": "x",
		"whatsapp:+14155550132": "whatsapp:", "415 555 0132 EXT 7": "EXT",
		"fax 415 555 0132": "fax ", "Mobile: 415 555 0132": "Mobile: ", "sip:4155550132@4.5.6.7": "sip:",
		"rcs:+14155550132": "rcs:", "client:4155550132": "client:", "messenger:4155550132": "messenger:",
		"unknown": "unknown", "Anonymous": "Anonymous",
	} {
		require.Contains(t, apply(t, "phone", col("users", "phone"), in), word)
	}
	// A word before a colon is not one of them for standing there.
	for _, in := range []string{"Tilda: 0770", "faxe 0770", "unknown Tilda"} {
		got := apply(t, "phone", col("users", "phone"), in)
		require.NotContains(t, got, "Tilda")
		require.NotContains(t, got, "faxe")
	}
}

func TestInPlaceTransforms_NullAndEmptyStay(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"phone", "string_fpe", "postcode"} {
		tr, _ := masking.Lookup(name)
		out, err := tr.Apply(testKey(t), col("users", "contact"), nil)
		require.NoError(t, err)
		require.Nil(t, out)
		require.Empty(t, apply(t, name, col("users", "contact"), ""))
	}
}

// The same on a real server: the lengths and CHECKs hold, two columns that share a
// link still join, and no name is left.
func TestApply_ReplacesNamesInPhoneAndCodeColumns(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE letters_people (
  id integer PRIMARY KEY,
  phone varchar(24),
  passport varchar(12) CHECK (passport ~ '^[А-Я]{2}[0-9]{4}$'),
  zip char(9) NOT NULL,
  ref text
);
CREATE TABLE letters_orders (id integer PRIMARY KEY, person_ref text);
INSERT INTO letters_people VALUES
  (1, 'Tilda Quennel 0770090012', 'КМ1234', 'Квёнел', 'Тильда-1'),
  (2, '欧阳小明', 'ДЛ5678', 'SW1A 1AA', '欧阳小明'),
  (3, '+44 20 7946 0958', NULL, '94103', 'ORD-7'),
  (4, '', NULL, '', '');
INSERT INTO letters_orders SELECT id, ref FROM letters_people;`)
	defer done()
	ctx := context.Background()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	rules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "letters_people", Column: "phone", Transform: "phone", Why: "a number"},
		{Table: "letters_people", Column: "passport", Transform: "string_fpe", SatisfiesChecks: true, Why: "a number"},
		{Table: "letters_people", Column: "zip", Transform: "postcode", Why: "a place"},
		{Table: "letters_people", Column: "ref", Transform: "string_fpe", Link: "ref", Why: "a reference"},
		{Table: "letters_orders", Column: "person_ref", Transform: "string_fpe", Link: "ref", Why: "a reference"},
	})
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rules.Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)

	var all string
	var joined, empty int
	require.NoError(t, conn.QueryRow(ctx, `SELECT string_agg(p::text, E'\n') FROM letters_people p`).Scan(&all))
	for _, gone := range []string{"Tilda", "Quennel", "欧阳", "小明", "Тильда", "Квёнел", "КМ"} {
		require.NotContains(t, all, gone)
	}
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM letters_people p JOIN letters_orders o ON o.id = p.id AND o.person_ref = p.ref`).Scan(&joined))
	require.Equal(t, 4, joined, "a reference still finds its row")
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM letters_people WHERE id = 4 AND phone = '' AND ref = '' AND passport IS NULL`).Scan(&empty))
	require.Equal(t, 1, empty)
}

// A database in an older encoding refuses a character it does not have, so whatever a
// letter becomes has to exist in every encoding that can hold the letter's script.
func TestLetterSets_ExistInTheOlderEncodings(t *testing.T) {
	conn, done := openLiveDatabase(t, "")
	defer done()
	sets := masking.LetterSets()
	for script, encodings := range map[*unicode.RangeTable][]string{
		unicode.Cyrillic: {"KOI8R", "KOI8U", "WIN1251", "ISO_8859_5", "EUC_KR", "EUC_CN", "EUC_JP", "SJIS"},
		unicode.Greek:    {"WIN1253", "ISO_8859_7", "EUC_KR", "EUC_CN", "EUC_JP", "SJIS", "BIG5"},
		unicode.Hebrew:   {"WIN1255", "ISO_8859_8"},
		unicode.Arabic:   {"WIN1256", "ISO_8859_6"},
		unicode.Thai:     {"WIN874"},
		unicode.Hiragana: {"EUC_JP", "SJIS", "EUC_KR", "EUC_CN"},
		unicode.Katakana: {"EUC_JP", "SJIS", "EUC_KR", "EUC_CN"},
		unicode.Hangul:   {"EUC_KR", "UHC", "JOHAB"},
		unicode.Han:      {"EUC_CN", "GBK", "BIG5", "EUC_TW", "EUC_JP", "SJIS", "EUC_KR", "UHC", "JOHAB"},
	} {
		require.NotEmpty(t, sets[script])
		for _, encoding := range encodings {
			var n int
			err := conn.QueryRow(context.Background(), "SELECT length(convert_to($1, $2))", sets[script], encoding).Scan(&n)
			require.NoError(t, err, "a letter does not exist in %s", encoding)
		}
	}
	require.GreaterOrEqual(t, len([]rune(sets[unicode.Han])), 200, "with few characters a name often draws itself")
	require.GreaterOrEqual(t, len([]rune(sets[unicode.Hangul])), 200)
}
