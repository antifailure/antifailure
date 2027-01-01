package masking_test

import (
	"context"
	"fmt"
	"math/rand"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/verify"
)

func phoneFound(t *testing.T, s string) bool {
	t.Helper()
	for _, d := range verify.Detectors() {
		if d.Name == "phone" {
			return d.Match(s)
		}
	}
	t.Fatal("there is no phone detector")
	return false
}

func onlyDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}

// The form an application stores is what its checks look at, so everything but the
// digits stays, and the first digits say that the number is made up.
func TestPhone_BecomesANumberNobodyCanHaveInTheSameForm(t *testing.T) {
	t.Parallel()
	for in, starts := range map[string]string{
		"+14155550132":        "1000",
		"+447700900123":       "1000",
		"+1 415 555 0132":     "1000",
		"+44 20 7946 0958":    "1000",
		"+61-2-5550-1234":     "1000",
		"+123456789012345":    "1000",
		"+4512345":            "1000",
		"+123":                "1",
		"tel:+14155550132":    "1000",
		"14155550132":         "1000", // Supabase
		"447700900123":        "1000",
		"4155550132":          "000",
		"(415) 555-0132":      "000",
		"1-415-555-0132":      "1000",
		"1 415 555 0132":      "1000",
		"14155550132    ":     "1000", // char(15)
		"07700 900123":        "0000",
		"07700900123":         "0000",
		"000 447700900123":    "0000", // from Kenya
		"00447700900123":      "001000",
		"00 44 7700 900123":   "001000",
		"030/1234567":         "000",
		"581 2345":            "000", // a whole number in Iceland
		"555-0132":            "000",
		"12345":               "000",
		"12345678":            "000",
		"0123":                "0",
		"+٤٤٧٧٠٠٩٠٠١٢٣":       "1000",
		"(415) 555-0132 x204": "000",
	} {
		got := apply(t, "phone", col("users", "phone"), in)
		require.NotEqual(t, in, got)
		require.True(t, strings.HasPrefix(onlyDigits(got), starts), "%q became %q", in, got)
		was, is := []rune(in), []rune(got)
		require.Len(t, is, len(was), "%q became %q", in, got)
		require.LessOrEqual(t, len(got), len(in), "bytes")
		for i := range was {
			if unicode.IsDigit(was[i]) {
				require.True(t, is[i] >= '0' && is[i] <= '9', "%q became %q", in, got)
			} else {
				require.Equal(t, was[i], is[i], "%q became %q", in, got)
			}
		}
		require.Equal(t, got, apply(t, "phone", col("users", "phone"), in), "the same number twice")
	}
}

// A short code or a part of a number has no room for a fixed start. It gets other
// digits, so that a column of them does not become one value.
func TestPhone_AShortNumberOnlyGetsOtherDigits(t *testing.T) {
	t.Parallel()
	got := map[string]bool{}
	for i := 0; i < 100; i++ {
		got[apply(t, "phone", col("users", "phone"), fmt.Sprintf("5%03d", i))] = true
	}
	require.Greater(t, len(got), 50)
}

// A cell can hold more than one number, and each of them is somebody's.
func TestPhone_MakesUpEachNumberInAValue(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"+14155550132,+14155550199":                       `^\+1000\d{7},\+1000\d{7}$`,
		"+14155550132 +12125550199":                       `^\+1000\d{7} \+1000\d{7}$`,
		"+14155550132+12125550199":                        `^\+1000\d{7}\+1000\d{7}$`,
		"+1 415 555 0132 / +44 7700 900123":               `^\+1 000 \d{3} \d{4} / \+10 00\d{2} \d{6}$`,
		"415-555-0132 / 212-555-0199":                     `^000-\d{3}-\d{4} / 000-\d{3}-\d{4}$`,
		"415-555-0132/0133":                               `^000-\d{3}-\d{4}/0\d{3}$`,
		"415-555-0132; 212-555-0199":                      `^000-\d{3}-\d{4}; 000-\d{3}-\d{4}$`,
		"415-555-0132\n212-555-0199":                      `^000-\d{3}-\d{4}\n000-\d{3}-\d{4}$`,
		"415-555-0132 or 212-555-0199":                    `^000-\d{3}-\d{4} [a-z]{2} 000-\d{3}-\d{4}$`,
		"415 555 0132 212 555 0199":                       `^000 \d{3} \d{4} 000 \d{3} \d{4}$`,
		"4155550132 2125550199 3055550111":                `^000\d{7} 000\d{7} 000\d{7}$`,
		"415-555-0132 - 212-555-0199":                     `^000-\d{3}-\d{4} - 000-\d{3}-\d{4}$`,
		"415-555-0132 \u2013 212-555-0199":                `^000-\d{3}-\d{4} \x{2013} 000-\d{3}-\d{4}$`,
		"415-555-0132 | 212-555-0199":                     `^000-\d{3}-\d{4} \| 000-\d{3}-\d{4}$`,
		"415-555-0132 (212-555-0199)":                     `^000-\d{3}-\d{4} \(000-\d{3}-\d{4}\)$`,
		"555-0132 555-0199":                               `^000-\d{4} 000-\d{4}$`, // seven digits each
		"5550132 - 5550199":                               `^000\d{4} - 000\d{4}$`,
		"555-0132, 555-0199":                              `^000-\d{4}, 000-\d{4}$`,
		"555-0132\n555-0199":                              `^000-\d{4}\n000-\d{4}$`,
		"+2904567+2904568":                                `^\+1000\d{3}\+1000\d{3}$`,
		"44 7700 900 123":                                 `^10 00\d{2} \d{3} \d{3}$`, // one number
		"415-555-0132, 12":                                `^000-\d{3}-\d{4}, \d{2}$`, // each of these alone ends a number
		"415-555-0132\n12":                                `^000-\d{3}-\d{4}\n\d{2}$`,
		"415-555-0132/44":                                 `^000-\d{3}-\d{4}/\d{2}$`,
		"+2904567+4512345678":                             `^\+1000\d{3}\+1000\d{6}$`,
		"0049 151 2345 678":                               `^0010 00\d \d{4} \d{3}$`,
		"55 11 91234 5678":                                `^10 00 \d{5} \d{4}$`,
		"+1 871 777 4292 6994942286":                      `^\+1 000 \d{3} 000\d 000\d{7}$`, // two numbers of different forms
		"tel +1 871 777 4292 6994942286":                  `^tel \+1 000 \d{3} 000\d 000\d{7}$`,
		"tel 1 871 777 4292 6994942286":                   `^tel 0 000 \d{3} 000\d 000\d{7}$`,
		"6994942286 +1 871 777 4292":                      `^000\d{7} \+1 000 \d{3} \d{4}$`,
		"tel 6994942286 1 871 777 4292":                   `^tel 0000\d{6} 0 000 000 000\d$`,
		"1 829 891 2364 711 252 1675":                     `^0 000 \d{3} 000\d 000 000 000\d$`,
		"1 415 555 0132 1 212 555 0199":                   `^1 000 \d{3} \d{4} 1 000 \d{3} \d{4}$`,
		"0044 2318 814948 1354856315":                     `^0010 00\d\d 000\d{3} 000\d{7}$`,
		"1234 5678 415 555 0132":                          `^0000 \d{4} 000 000 000\d$`,
		"1234 5678 8765 4321":                             `^000\d \d{4} 000\d \d{4}$`,
		"12345 4155550132":                                `^0000\d 000\d{7}$`,
		"0049 151 234 567 89":                             `^0010 00\d \d{3} \d{3} \d{2}$`,
		"(415) 555-0132 x204":                             `^\(000\) \d{3}-\d{4} x\d{3}$`,
		"ext 1234567 +14155550132":                        `^ext 000\d{4} \+1000\d{7}$`,
		`{"mobile": "+14155550132", "fax": "4155550132"}`: `^{"mobile": "\+1000\d{7}", "fax": "000\d{7}"}$`,
	} {
		got := apply(t, "phone", col("users", "phone"), in)
		require.Regexp(t, want, got, in)
		require.False(t, phoneFound(t, got), "%q became %q", in, got)
	}
	alone := apply(t, "phone", col("users", "phone"), "+12125550199")
	require.Contains(t, apply(t, "phone", col("users", "phone"), "+14155550132, +12125550199"), alone, "the same number, alone or not")
}

// People write more than a number into a phone column. The name goes, the number
// becomes a made up one, and the words that say what a number is stay.
func TestPhone_ReplacesTheNameAndEveryNumberOfAValue(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Tilda Quennel +447700900123 ext 12":       `^[A-Z][a-z]{4} [A-Z][a-z]{6} \+1000\d{8} ext \d{2}$`,
		"+1 415 555 0132 / +1 212 555 0199 home":   `^\+1 000 \d{3} \d{4} / \+1 000 \d{3} \d{4} [a-z]{4}$`,
		"Tilda 415-555-0132, Quennel 212-555-0199": `^[A-Z][a-z]{4} 000-\d{3}-\d{4}, [A-Z][a-z]{6} 000-\d{3}-\d{4}$`,
		"tel 07700 900123 (Тильда) sms 581 2345":   `^tel 0000\d \d{6} \([А-Я][а-я]{5}\) sms 000 \d{4}$`,
		"欧阳+8613812345678x9":                       `^\p{Han}{2}\+1000\d{9}x\d$`,
	} {
		got := apply(t, "phone", col("users", "phone"), in)
		require.Regexp(t, want, got, in)
		for _, name := range []string{"Tilda", "Quennel", "home", "Тильда", "欧阳"} {
			require.NotContains(t, got, name)
		}
		require.False(t, phoneFound(t, got), "%q became %q", in, got)
		require.Equal(t, got, apply(t, "phone", col("users", "phone"), in), "the same value twice")
	}
	alone := apply(t, "phone", col("users", "phone"), "+447700900123")
	require.Contains(t, apply(t, "phone", col("users", "phone"), "Tilda Quennel +447700900123 ext 12"), alone,
		"the number is the same with a name beside it")
}

// A letter that became x would make the number behind it an extension.
func TestPhone_AReplacedWordNeverSaysWhatANumberIs(t *testing.T) {
	t.Parallel()
	for i := 0; i < 2000; i++ {
		in := fmt.Sprintf("m 555%04d", i)
		got := apply(t, "phone", col("users", "phone"), in)
		require.Regexp(t, `^[a-wyz] 000\d{4}$`, got, in)
	}
}

// Two databases of one project share the key and the link of the column.
func TestPhone_IsTheSameNumberInEveryDatabaseAndForm(t *testing.T) {
	t.Parallel()
	phone, ok := masking.Lookup("phone")
	require.True(t, ok)
	in := func(k *masking.Key, c masking.Column, s string) string {
		out, err := phone.Apply(k, c, &s)
		require.NoError(t, err)
		return *out
	}
	users := masking.Column{Schema: "auth", Table: "users", Name: "phone", Link: "phone"}
	orders := masking.Column{Schema: "public", Table: "orders", Name: "contact_phone", Link: "phone"}
	first := in(testKey(t), users, "+14155550132")
	require.Equal(t, first, in(testKey(t), orders, "+14155550132"))
	require.Equal(t, first, "+"+in(testKey(t), orders, "14155550132"), "without the plus")
	for _, same := range []string{"+1 (415) 555-0132", "1 415 555 0132", "14155550132   ", " +14155550132"} {
		require.Equal(t, onlyDigits(first), onlyDigits(in(testKey(t), orders, same)), same)
	}
	require.Equal(t, "00"+onlyDigits(first), in(testKey(t), orders, "0014155550132"), "dialled from abroad")
	// The longest numbers are still one number, in whatever groups they are written.
	for grouped, plain := range map[string]string{
		"0049 151 234 567 89": "004915123456789", "+49 15123 45678901": "+491512345678901", "55 11 91234 5678": "+5511912345678",
	} {
		want := strings.TrimPrefix(in(testKey(t), orders, plain), "+")
		require.Equal(t, want, onlyDigits(in(testKey(t), orders, grouped)), grouped)
	}
	require.NotEqual(t, first, in(testKey(t), users, "+14155550133"))
}

// The scan and the transform keep the range apart from each other on purpose, so
// this is what holds them together.
func TestPhone_NoMadeUpNumberIsFoundByTheScan(t *testing.T) {
	t.Parallel()
	draw := rand.New(rand.NewSource(1))
	shapes := []string{
		"+###########", "+############", "+###############", "+########", "+1 (###) ###-####", "+## ## #### ####",
		"###########", "############", "##########", "(###) ###-####", "###-###-####", "###.###.####", "0#### ######",
		"0### ### ####", "tel: ### ### ####", "phone 0### ### ####", "mobile +## ### ### ####", "### ### #### mobile",
		"+######## and +############", "tel:+###########", "+###########, +###########", "###-###-#### / ###-###-####", "###-###-#### - ###-###-####", "### ### #### ### ### ####",
		"+1 ### ### #### ##########", "tel 1 ### ### #### ### ### ####", "1 ### ### #### 1 ### ### ####", "tel 0044 #### ###### ##########",
		"mobile #### #### ### ### ####", "+49 #### #### ### ### ### ####", "##### ### ### ####", "fax ### ### #### ### ####", "tel ###-###-#### ########",
		"mobile +### ### ####", "phone ### ### #### ### ### ####", "cell ### ###-####", "00 ## ### ### ####", "tel ### ####",
	}
	for i := 0; i < 20000; i++ {
		in := regexp.MustCompile("#").ReplaceAllStringFunc(shapes[i%len(shapes)], func(string) string {
			return fmt.Sprint(1 + draw.Intn(9))
		})
		got := apply(t, "phone", col("users", "phone"), in)
		require.False(t, phoneFound(t, got), "%q became %q", in, got)
		require.False(t, looksAmerican.MatchString(got), "%q became %q", in, got)
	}
}

// looksAmerican finds a national number that can be real, which the scan does not.
var looksAmerican = regexp.MustCompile(`(^|[^\d+])(?:1[ .-])?\(?[2-9]\d{2}\)?[ .-]?[2-9]\d{2}[ .-]?\d{4}(\D|$)`)

// Distinct numbers can become the same one, so a unique column must not get this
// transform: a built in rule moves on to hash_hex, and a rule somebody wrote is
// refused before anything is changed.
func TestPhone_IsNotPutOnAUniqueColumn(t *testing.T) {
	t.Parallel()
	phone, _ := masking.Lookup("phone")
	require.False(t, phone.PreservesUniqueness())
	table := masking.Table{Schema: "public", Name: "t", PrimaryKey: []string{"id"}, Columns: []masking.ColumnInfo{
		{Name: "id", Type: "integer"}, {Name: "phone", Type: "text", Unique: true},
	}}
	built, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	require.Equal(t, "hash_hex", built.Assign([]masking.Table{table})[1].Transform)
	written, err := masking.NewRuleSet([]masking.Rule{{Table: "t", Column: "phone", Transform: "phone"}})
	require.NoError(t, err)
	require.Contains(t, written.Assign([]masking.Table{table})[1].Problem, "uniqueness")
}

// Real constraints and widths, and the choice of the built in rules, answered by a
// real server.
func TestPhone_FitsTheColumnsItIsWrittenTo(t *testing.T) {
	conn, _ := openLiveDatabase(t, `
CREATE TABLE people (
  id int PRIMARY KEY,
  a_phone varchar(15) NOT NULL CHECK (a_phone ~ '^\+[1-9]\d{1,14}$'),
  b_phone varchar(16) NOT NULL CHECK (b_phone ~ '^\+[1-9][0-9]{6,14}$'),
  c_phone varchar(15) NOT NULL CHECK (c_phone ~ '^[1-9]\d{1,14}$'),
  d_phone varchar(12) NOT NULL CHECK (d_phone ~ '^\+1\d{10}$'),
  e_phone char(12) NOT NULL,
  f_phone text NOT NULL CHECK (f_phone ~ '^\+44\d{10}$'),
  g_phone text CHECK (g_phone ~ '^\+[1-9]\d{1,14}$'),
  h_phone text CHECK (h_phone ~ '^\+[1-9]\d{1,14}$'),
  i_phone char(15) NOT NULL
);
INSERT INTO people SELECT i, '+1415555' || lpad(i::text, 4, '0'), '+447700' || lpad(i::text, 9, '0'),
  '1415555' || lpad(i::text, 4, '0'), '+1212555' || lpad(i::text, 4, '0'), '+1415555' || lpad(i::text, 4, '0'),
  '+447700' || lpad(i::text, 6, '0'), '+1415555' || lpad(i::text, 4, '0'), '+1415555' || lpad(i::text, 4, '0'),
  '1415555' || lpad(i::text, 4, '0') FROM generate_series(1, 200) i;`)
	ctx := context.Background()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	built, err := masking.NewRuleSet([]masking.Rule{{Table: "people", Column: "g_phone", Transform: "phone"}})
	require.NoError(t, err)
	chosen := built.Probing(masking.NewPostgresProber(conn)).Assign(tables)
	plan := masking.BuildPlan(tables, chosen, "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	for _, a := range chosen {
		if a.Column.Name == "id" {
			continue
		}
		want := "phone"
		switch a.Column.Name {
		case "f_phone": // no made up number has a country, so the plan writes any number that fits
			want = `matches:^\+44\d{10}$`
		case "h_phone": // it can be empty, and no rule of the project names it as g_phone has
			want = "nullify"
		}
		require.Equal(t, want, a.Transform, "%s.%s: %s", a.Table, a.Column.Name, a.Why)
	}
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t)})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	var got [8]int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*),
	  count(*) FILTER (WHERE a_phone ~ '^\+1000\d{7}$'), count(*) FILTER (WHERE b_phone ~ '^\+1000\d{11}$'),
	  count(*) FILTER (WHERE c_phone ~ '^1000\d{7}$'), count(*) FILTER (WHERE d_phone ~ '^\+1000\d{7}$'),
	  count(*) FILTER (WHERE a_phone = e_phone AND a_phone = '+' || c_phone),
	  count(*) FILTER (WHERE a_phone = g_phone AND h_phone IS NULL),
	  count(*) FILTER (WHERE i_phone = c_phone) FROM people`).
		Scan(&got[0], &got[1], &got[2], &got[3], &got[4], &got[5], &got[6], &got[7]))
	require.Equal(t, [8]int{200, 200, 200, 200, 200, 200, 200, 200}, got)
	var oneCountry string
	require.NoError(t, conn.QueryRow(ctx, `SELECT f_phone FROM people LIMIT 1`).Scan(&oneCountry))
	require.True(t, phoneFound(t, oneCountry), "%q can be somebody's number, so the scan still refuses it", oneCountry)
}
