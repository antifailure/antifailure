package masking_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func reviewCodes(n int) []string {
	codes := make([]string, n)
	for i := range codes {
		codes[i] = fmt.Sprintf("ORD-%d", 10023+i)
	}
	return codes
}

func reviewDecision(t *testing.T, column string, values []string, rules ...masking.Rule) masking.Assignment {
	t.Helper()
	return assignIn(t, rules, sampling(values...), []masking.Table{tableOf("public", "items", textCol(column))}, "public", "items", column)
}

func TestReviewIndependentColumns(t *testing.T) {
	invoices := tableOf("public", "invoices", textCol("number"))
	documents := tableOf("public", "identity_documents", textCol("number"))
	numbers := make([]string, 300)
	for i := range numbers {
		numbers[i] = strconv.Itoa(100000001 + i)
	}
	got, plan := planWithSample(t, sampling(numbers...), nil, invoices, documents)
	require.True(t, plan.Runnable())
	a, b := got["invoices.number"], got["identity_documents.number"]
	require.Equal(t, shapeMode, a.Transform)
	require.Equal(t, shapeMode, b.Transform)
	require.NotEqual(t, a.Link, b.Link)
	lookup := map[string]bool{}
	for _, v := range numbers {
		lookup[apply(t, a.Transform, masking.Column{Link: a.Link}, v)] = true
	}
	matches := 0
	for _, v := range numbers {
		if lookup[apply(t, b.Transform, masking.Column{Link: b.Link}, v)] {
			matches++
		}
	}
	require.Zero(t, matches)

	codes := reviewCodes(90)
	visits := append(append([]string(nil), codes...), codes[:30]...)
	disease := tableOf("public", "diseases", textCol("code"))
	visit := tableOf("public", "visits", textCol("disease_code"))
	parent := assignIn(t, nil, sampling(codes...), []masking.Table{disease}, "public", "diseases", "code")
	child := assignIn(t, nil, sampling(visits...), []masking.Table{visit}, "public", "visits", "disease_code")
	require.Equal(t, shapeMode, parent.Transform)
	require.Equal(t, "nullify", child.Transform)
	require.NotEqual(t, parent.Link, child.Link)
	tr, ok := masking.Lookup(child.Transform)
	require.True(t, ok)
	key := testKey(t)
	for _, v := range visits {
		masked, err := tr.Apply(key, masking.Column{Link: child.Link}, &v)
		require.NoError(t, err)
		require.Nil(t, masked)
	}
}

func TestReviewExplicitLink(t *testing.T) {
	rules := []masking.Rule{
		{Column: "code", Transform: shapeMode, Link: "catalog"},
		{Column: "customer_code", Transform: shapeMode, Link: "catalog"},
	}
	tables := []masking.Table{tableOf("public", "customers", textCol("code")), tableOf("public", "orders", textCol("customer_code"))}
	sample := reviewCodes(40)
	got, plan := planWithSample(t, sampling(sample...), rules, tables...)
	require.True(t, plan.Runnable())
	for _, name := range []string{"customers.code", "orders.customer_code"} {
		require.Equal(t, "catalog", got[name].Link)
	}
	sample[39] = strings.ToLower(sample[0])
	got, plan = planWithSample(t, sampling(sample...), rules, tables...)
	require.False(t, plan.Runnable())
	for _, name := range []string{"customers.code", "orders.customer_code"} {
		require.Contains(t, got[name].Problem, "repeated")
		require.Contains(t, got[name].Problem, name)
	}
	_, unknown := planWithSample(t, nil, rules, tables...)
	require.False(t, unknown.Runnable())
	// The same sample is diverse enough for two independent mappings.
	got, plan = planWithSample(t, sampling(sample...), nil, tables...)
	require.True(t, plan.Runnable())
	require.NotEqual(t, got["customers.code"].Link, got["orders.customer_code"].Link)
}

func TestReviewNameRules(t *testing.T) {
	for _, tc := range []struct{ column, want string }{
		{"firstName", "first_name"}, {"lastName", "last_name"}, {"fullName", "name"},
		{"phoneNumber", "phone"}, {"addressLine1", "address"}, {"emailAddress", "email"},
		{"first_name", "first_name"}, {"last_name", "last_name"},
		{"firstname", "first_name"}, {"lastname", "last_name"}, {"fullname", "name"}, {"surname", "nullify"},
		{"employee_name", "nullify"}, {"patient_name", "nullify"}, {"customerName", "nullify"}, {"contact_name", "nullify"},
		{"dateOfBirth", "nullify"}, {"dob", "nullify"}, {"birth", "nullify"}, {"streetAddress", "nullify"},
		{"project_name", shapeMode}, {"trace", shapeMode}, {"embrace_id", shapeMode}, {"sexagesimal", shapeMode},
	} {
		t.Run(tc.column, func(t *testing.T) {
			a := reviewDecision(t, tc.column, reviewCodes(40))
			require.Equal(t, tc.want, a.Transform)
			require.Empty(t, a.Problem)
		})
	}
	for _, column := range []string{"firstName", "lastName", "fullName"} {
		a := reviewDecision(t, column, reviewCodes(40), masking.Rule{Column: column, Transform: "hash_hex", Link: "custom"})
		require.Equal(t, "hash_hex", a.Transform)
		require.Equal(t, "custom", a.Link)
		require.False(t, a.FromDefault)
	}
	// A user pattern must not start matching the normalized spelling.
	a := reviewDecision(t, "firstName", reviewCodes(40), masking.Rule{Column: "first_name", Transform: "preserve"})
	require.Equal(t, "first_name", a.Transform)
	b := reviewDecision(t, "firstName", reviewCodes(40), masking.Rule{Column: "first_name", Transform: "hash_hex"})
	require.Equal(t, "first_name", b.Transform)
	c := reviewDecision(t, "firstName", reviewCodes(40), masking.Rule{Column: "firstName", Transform: "preserve", Why: "explicit"})
	require.Equal(t, "preserve", c.Transform)
}

func TestShortBuiltinKey(t *testing.T) {
	c := masking.ColumnInfo{Name: "workemail", Type: "character varying", SQLType: "varchar(15)", Unique: true}
	table := tableOf("public", "contacts", c)
	got, plan := planOne(t, nil, table)
	require.True(t, plan.Runnable())
	require.Equal(t, "email", got["contacts.workemail"].Transform)
	got, plan = planOne(t, []masking.Rule{{Column: c.Name, Transform: "hash_hex"}}, table)
	require.True(t, plan.Runnable())
	require.Equal(t, "hash_hex", got["contacts.workemail"].Transform)
}

func TestPrivateJoinedCodes(t *testing.T) {
	codes := reviewCodes(40)
	for _, word := range strings.Fields("cd4count labresult viralload weightkg egfr phq9 hba1cvalue patienthba1c pincode") {
		for _, name := range []string{word, "last" + word + "reading"} {
			require.Equal(t, "nullify", reviewDecision(t, name, codes).Transform, name)
		}
	}
	for _, name := range strings.Fields("accounts discount counter shippingcode original_value trace bloodhound") {
		require.Equal(t, shapeMode, reviewDecision(t, name, codes).Transform, name)
	}
}

func TestReviewSensitiveWords(t *testing.T) {
	for _, column := range strings.Fields(`medicalnotes healthstatus maritalstatus sexualorientation HIVstatus patientHIVStatus medical_notes
 religioncode ethnicgroup diagnosiscode disabilitytype pregnancydate medicationlist allergypanel nationalitycode
 symptoms prescription disease_code dx_code krankheit gehalt santé religión
 maladie enfermedad malattia saúde doença prescrição ziekte gezondheid`) {
		t.Run(column, func(t *testing.T) {
			a := reviewDecision(t, column, reviewCodes(40))
			require.Equal(t, "nullify", a.Transform)
			require.Contains(t, a.Why, "sensitive")
		})
	}
	for _, column := range []string{"archive", "ARCHIVE", "idx_code", "bloodhound", "tracer", "account_id"} {
		require.Equal(t, shapeMode, reviewDecision(t, column, reviewCodes(40)).Transform, column)
	}
}

// A repeated column often gets a number. A fixed list of answers must not
// make a private one look like a category.
func TestReviewANumberInAPrivateName(t *testing.T) {
	assign := func(name string) masking.Assignment {
		check := masking.Check{Name: "answers", Definition: "CHECK ((" + name + " = ANY (ARRAY['a'::text, 'b'::text])))", Columns: []string{name}}
		table := masking.Table{
			Schema: "public", Name: "items", PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{{Name: "id", Type: "integer"}, {Name: name, Type: "text", Nullable: true}},
			Checks:  []masking.Check{check},
		}
		rules, err := masking.NewRuleSet(nil)
		require.NoError(t, err)
		for _, a := range rules.Assign([]masking.Table{table}) {
			if a.Column.Name == name {
				return a
			}
		}
		t.Fatal(name)
		return masking.Assignment{}
	}
	for _, name := range strings.Fields("gender gender2 race1 hiv1_status salary2024 q3_religion sex_1 medical1notes contact2_name bp cd4 weight bmi hba1c HbA1c patientHbA1c HbA1cLevel HbA1C hbA1C patientHbA1C result results lgbt lgbtq refugee mental") {
		require.NotEqual(t, masking.PreserveTransform, assign(name).Transform, name)
		require.Equal(t, "nullify", reviewDecision(t, name, reviewCodes(40)).Transform, name)
	}
	for _, name := range strings.Fields("tier tier2 plan1 status_2 trace1") {
		require.Equal(t, masking.PreserveTransform, assign(name).Transform, name)
	}
}

func TestReviewTextIsNotACode(t *testing.T) {
	for _, value := range []string{"Siobhan Fitzgerald-Hughes", "Mary McDonald", "Yes", "Sore throat", "A short message", "José", "東京", "山田太郎", "これは短い文です", strings.Repeat("文", 361), strings.Repeat("病歴", 180) + "1"} {
		sample := reviewCodes(40)
		for i := range sample {
			sample[i] = value + string(rune('一'+i))
		}
		sample[0] = value
		a := reviewDecision(t, "detail", sample)
		require.Equal(t, "nullify", a.Transform)
		require.NotContains(t, a.Why+a.Problem, value)
		required := tableOf("public", "items", masking.ColumnInfo{Name: "detail", Type: "text"})
		b := assignIn(t, nil, sampling(sample...), []masking.Table{required}, "public", "items", "detail")
		require.Equal(t, "free_text", b.Transform)
		require.False(t, b.KeptFacts().CharacterKinds)
	}
	for _, bad := range []string{"UNKNOWN", "ORD 123", "ORD\t123", "ORD\u3000123"} {
		values := reviewCodes(50)
		values[0] = bad
		require.Equal(t, shapeMode, reviewDecision(t, "external_ref", values).Transform)
		values[1] = bad
		require.Equal(t, "nullify", reviewDecision(t, "external_ref", values).Transform)
	}
}

func TestReviewDistribution(t *testing.T) {
	answers := reviewCodes(320)
	for i := range 160 {
		answers[i] = "None"
		answers[160+i] = fmt.Sprintf("condition%d", i)
	}
	require.Equal(t, "nullify", reviewDecision(t, "allergens", answers).Transform)
	require.Equal(t, "nullify", reviewDecision(t, "allergens", reviewCodes(40)).Transform)
	require.Equal(t, "nullify", reviewDecision(t, "answer", answers).Transform)
	answers = reviewCodes(100)
	for i := range 10 {
		answers[i] = "CODE0"
	}
	require.Equal(t, shapeMode, reviewDecision(t, "answer", answers).Transform)
	answers[10] = "code0"
	require.Equal(t, "nullify", reviewDecision(t, "answer", answers).Transform)
	blood := strings.Fields("A+ A- B+ B- O+ O- AB+ AB- A+ A- B+ B- O+ O-")
	require.Equal(t, "nullify", reviewDecision(t, "bloodtype", blood).Transform)
	require.Equal(t, "nullify", reviewDecision(t, "bloodtype", reviewCodes(40)).Transform)
	for _, n := range []int{14, 29} {
		require.Equal(t, "nullify", reviewDecision(t, "serial", reviewCodes(n)).Transform)
	}
	require.Equal(t, shapeMode, reviewDecision(t, "serial", reviewCodes(30)).Transform)
}

func TestReviewCodesKeepTheirFacts(t *testing.T) {
	for _, name := range []string{"order_number", "sku", "integer_text"} {
		values := reviewCodes(100)
		for i := range values {
			switch name {
			case "sku":
				values[i] = fmt.Sprintf("SKU-%04d-2", i+1)
			case "integer_text":
				values[i] = fmt.Sprintf("%06d", i+1)
			}
		}
		a := reviewDecision(t, name, values)
		require.Equal(t, shapeMode, a.Transform)
		seen := map[string]bool{}
		for _, v := range values {
			got := apply(t, a.Transform, masking.Column{Link: a.Link}, v)
			checkPlainShape(t, v, got)
			require.False(t, seen[got])
			seen[got] = true
			if name == "integer_text" {
				_, err := strconv.Atoi(got)
				require.NoError(t, err)
			}
		}
	}
}

func TestReviewUUIDCase(t *testing.T) {
	c := col("items", "value")
	v := "abcdef01-1234-4567-89ab-cdef01234567"
	require.Equal(t, apply(t, "uuid_remap", c, v), apply(t, "uuid_remap", c, " aB"+v[2:]+" "))
	for _, typ := range []string{"text", "character varying", "uuid"} {
		f := masking.Assignment{Column: masking.ColumnInfo{Type: typ}, Transform: "uuid_remap"}.KeptFacts()
		require.Equal(t, typ != "uuid", f.CaseFolded)
		require.True(t, f.Different)
		require.Equal(t, typ == "uuid", f.Length)
	}
}

func TestReviewOnlyPlainNumberedCodes(t *testing.T) {
	for _, tc := range []struct{ kind, value string }{
		{"uuid", "abcdef01-1234-4567-89ab-cdef01234567"},
		{"mac", "02:00:5e:10:00:01"},
		{"ipv6", "2001:db8::17"},
		{"ipv4", "192.0.2.17"},
		{"vin", "1M8GDM9AXKP042788"},
		{"version", "v1.2.3"},
		{"file", "report17.pdf"},
		{"username", "Jean.Sato15"},
		{"surname", "fatima-garcia-30"},
		{"long prefix", "ingridwu2006"},
		{"json", `{"id":17}`},
		{"prose", "患者高周吴，45岁"},
		{"ssn", "123-45-6789"},
		{"mixed", "Inv-0042"},
		{"plus", "+1234"},
		{"suffix", "SKU-0042-X"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			values := reviewCodes(40)
			values[0] = tc.value
			a := reviewDecision(t, "serial", values)
			require.Equal(t, "nullify", a.Transform)
			require.NotContains(t, a.Why+a.Problem, tc.value)
			// The very same value can occur outside the sample.
			checkHiddenShape(t, tc.value, apply(t, shapeMode, col("items", "serial"), tc.value))
		})
	}
	for _, code := range []string{"100234", "INV-0042", "2024/0017", "ord_991-2"} {
		values := reviewCodes(30)
		values[0] = code
		a := reviewDecision(t, "serial", values)
		require.Equal(t, shapeMode, a.Transform)
		checkPlainShape(t, code, apply(t, a.Transform, masking.Column{Link: a.Link}, code))
	}
}

func TestReviewCodePrefixes(t *testing.T) {
	values := reviewCodes(100)
	for i := range values {
		values[i] = []string{"", "ORD", "ord", "inv"}[i%4] + strconv.Itoa(1000+i)
	}
	require.Equal(t, shapeMode, reviewDecision(t, "serial", values).Transform)
	// Same pattern, but the empty prefix already counts as one of three.
	values[3] = "xyz1003"
	require.Equal(t, "nullify", reviewDecision(t, "serial", values).Transform)
	for i := range values {
		values[i] = []string{"ann", "bob", "sam", "kim"}[i%4] + strconv.Itoa(1984+i)
	}
	require.Equal(t, "nullify", reviewDecision(t, "serial", values).Transform)
}

func TestReviewRareCodePatterns(t *testing.T) {
	for _, tc := range []struct {
		rows, rare, outliers int
		want                 string
	}{
		{30, 0, 1, "nullify"}, {30, 6, 0, shapeMode}, {30, 7, 0, "nullify"},
		{99, 8, 0, shapeMode}, {100, 5, 0, shapeMode}, {100, 6, 0, "nullify"},
		{100, 5, 1, "nullify"}, // The denominator is 99 codes.
		{100, 4, 2, shapeMode}, {100, 4, 3, "nullify"},
	} {
		values := reviewCodes(tc.rows)
		for i := range tc.rare {
			// Each separator pattern has fewer than five members.
			values[i] = fmt.Sprintf("ORD%s%04d", []string{"-", "/", "_", "#"}[i%4], i)
		}
		for i := range tc.outliers {
			values[len(values)-1-i] = "draft"
		}
		require.Equal(t, tc.want, reviewDecision(t, "serial", values).Transform, tc)
	}
	values := reviewCodes(100)
	for i := range 10 {
		values[i] = fmt.Sprintf("ORD%s%04d", []string{"#", "/"}[i%2], i)
	}
	require.Equal(t, shapeMode, reviewDecision(t, "serial", values).Transform, "five members suffice")
	values[0] = "ORD-0000"
	values[1] = "ORD-0001"
	require.Equal(t, "nullify", reviewDecision(t, "serial", values).Transform, "four members do not")
}

func TestReviewNumberedCodeOutliers(t *testing.T) {
	for _, value := range []string{"Ann Smith", "🦉", "PO-17-draft"} {
		sample := reviewCodes(60)
		sample[29] = value
		a := reviewDecision(t, "serial", sample)
		require.Equal(t, shapeMode, a.Transform)
		require.False(t, a.KeptFacts().Length)
		require.False(t, a.KeptFacts().CharacterKinds)
		c := masking.Column{Link: a.Link}
		got := apply(t, a.Transform, c, value)
		checkHiddenShape(t, value, got)
		require.Equal(t, apply(t, "string_remap", c, value), got)
		require.NotEqual(t, len([]rune(value)), len([]rune(got)))
		checkPlainShape(t, sample[0], apply(t, a.Transform, c, sample[0]))
	}
	for _, unsafe := range []string{"test@example.test", "411111111111-1111", "+14155550123"} {
		sample := reviewCodes(60)
		sample[29] = unsafe
		require.Equal(t, "nullify", reviewDecision(t, "serial", sample).Transform)
		checkHiddenShape(t, unsafe, apply(t, shapeMode, col("items", "serial"), unsafe))
	}
}

func TestReviewUniqueCodesWithLateEmails(t *testing.T) {
	table := tableOf("public", "items", masking.ColumnInfo{Name: "serial", Type: "text", Unique: true})
	a := assignIn(t, nil, variedSample(), []masking.Table{table}, "public", "items", "serial")
	require.Equal(t, shapeMode, a.Transform)
	tr, ok := masking.Lookup(a.Transform)
	require.True(t, ok)
	key, c := testKey(t), masking.Column{Link: a.Link}
	seen := make(map[string]bool, 200200)
	// Exercise the transform directly, independent of the executor's
	// 200,000-row memory guard. The live swap test covers the writer.
	check := func(v string, code bool) {
		out, err := tr.Apply(key, c, &v)
		if err != nil || out == nil || *out == v || seen[*out] {
			t.Fatal("missing, unchanged or duplicate replacement")
		}
		if code {
			if _, err := strconv.Atoi(*out); err != nil || len(*out) != len(v) {
				t.Fatal("lost numeric shape")
			}
		} else {
			checkHiddenShape(t, v, *out)
		}
		seen[*out] = true
	}
	for i := 1; i <= 200000; i++ {
		check(strconv.Itoa(i), true)
		if i%1000 == 500 {
			check(fmt.Sprintf("test-%d@example.test", i), false)
		}
	}
	require.Len(t, seen, 200200)
}

func TestReviewCompactBuiltins(t *testing.T) {
	for _, tc := range []struct{ name, transform string }{
		{"phonenumber", "phone"}, {"homephone", "phone"}, {"workemail", "email"},
		{"emailaddress", "email"}, {"addressline1", "address"}, {"addressline2", "address"},
		{"phoneNumber", "phone"}, {"phone_number", "phone"}, {"userName", "username"},
	} {
		a := reviewDecision(t, tc.name, reviewCodes(40))
		require.Equal(t, tc.transform, a.Transform, tc.name)
		require.True(t, a.FromDefault)
		override := reviewDecision(t, tc.name, reviewCodes(40), masking.Rule{Column: tc.name, Transform: "nullify"})
		require.Equal(t, "nullify", override.Transform, tc.name)
		require.False(t, override.FromDefault)
	}
	a := reviewDecision(t, "phonenumber", reviewCodes(40), masking.Rule{Column: "phone_number", Transform: "preserve"})
	require.Equal(t, "phone", a.Transform)
}

// An unmatched number or uuid is kept as it is, so the spelling of a
// secret must not decide whether anything looks at it.
func TestStructuralColumnsMatchInEverySpelling(t *testing.T) {
	for _, tc := range []struct{ snake, other, kind string }{
		{"reset_token", "resetToken", "uuid"}, {"client_secret", "clientSecret", "uuid"},
		{"api_key", "apiKey", "uuid"}, {"api_key", "apikey", "uuid"}, {"session_token", "sessionToken", "uuid"},
		{"card_number", "cardNumber", "bigint"}, {"card_number", "cardnumber", "bigint"}, {"zip_code", "zipCode", "integer"},
		{"reset_token", "resettoken", "uuid"}, {"session_token", "sessiontoken", "uuid"}, {"client_secret", "clientsecret", "uuid"},
		{"zip_code", "zipcode", "integer"}, {"postal_code", "postalcode", "integer"},
		{"postcode", "Postcode", "integer"}, {"postcode", "postCode", "integer"},
	} {
		for _, nullable := range []bool{true, false} {
			c := masking.ColumnInfo{Name: tc.snake, Type: tc.kind, SQLType: tc.kind, Nullable: nullable}
			d := c
			d.Name = tc.other
			got, _ := planWithSample(t, variedSample(), nil, tableOf("public", "tiles", c), tableOf("public", "bricks", d))
			want, a := got["tiles."+tc.snake], got["bricks."+tc.other]
			require.NotEqual(t, masking.PreserveTransform, want.Transform, tc.snake)
			require.True(t, a.Matched, tc.other)
			require.Equal(t, want.Transform, a.Transform, tc.other)
			require.Equal(t, want.Problem == "", a.Problem == "", tc.other)
		}
	}
	c := masking.ColumnInfo{Name: "tokenCount", Type: "bigint", SQLType: "bigint"}
	got, _ := planWithSample(t, variedSample(), nil, tableOf("public", "tiles", c))
	require.False(t, got["tiles.tokenCount"].Matched)
}

// These names are from public schemas. A rule that writes text into such a
// column stops the whole copy.
func TestFlagsAndDatesNamedLikePersonalDataStay(t *testing.T) {
	for _, tc := range [][2]string{
		{"hideOrganizerEmail", "boolean"}, {"isSecret", "boolean"}, {"hasPhone", "boolean"}, {"phoneNumber", "boolean"},
		{"emailAddress", "date"}, {"lastEmail", "timestamp with time zone"}, {"userName", "numeric"}, {"firstName", "integer"}, {"lastEmail", "bigint"},
	} {
		c := masking.ColumnInfo{Name: tc[0], Type: tc[1], SQLType: tc[1]}
		got, plan := planWithSample(t, variedSample(), nil, tableOf("public", "tiles", c))
		require.True(t, plan.Runnable(), tc[0])
		require.False(t, got["tiles."+tc[0]].Matched, tc[0])
		require.Empty(t, got["tiles."+tc[0]].Transform, tc[0])
	}
}

func TestBuiltinPatternsRequireTheirSeparators(t *testing.T) {
	for _, tc := range []struct{ pattern, want, others string }{
		{"tile_url", "url", "url tileurl tileUrl tileURL curl"},
		{"tile_key", "hash_hex", "key tilekey tileKey monkey hockey whiskey"},
		{"api_key", "hash_hex", "apikey apiKey"},
		{"tile_token", "hash_hex", "token tiletoken tileToken resettoken"},
		{"session_token", "nullify", "sessiontoken sessionToken"},
		{"tile_secret", "hash_hex", "secret tilesecret tileSecret"},
		{"password_hash", "hash_hex", "hash passwordhash passwordHash"},
		{"card_number", "credit_card", "cardnumber cardNumber"},
		{"tile_phone", "phone", "microphone"},
		{"tile_email", "email", "voicemail"},
		{"postal_code", "postcode", "postalcode postalCode"},
		{"zip_code", "postcode", "zipcode zipCode"},
		{"company_name", "company", "companyname companyName"},
		{"ip_address", "ip", "ipaddress ipAddress"},
		{"last_ip", "ip", "lastip lastIP"},
	} {
		t.Run(tc.pattern, func(t *testing.T) {
			values := []string{"ink", "ochre", "tile 702"}
			a := reviewDecision(t, tc.pattern, values)
			require.True(t, a.Matched)
			require.Equal(t, tc.want, a.Transform)
			for _, name := range strings.Fields(tc.others) {
				for _, nullable := range []bool{true, false} {
					c := textCol(name)
					c.Nullable = nullable
					got, plan := planWithSample(t, sampling(values...), nil, tableOf("public", "tiles", c))
					require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
					a := got["tiles."+name]
					require.False(t, a.Matched, name)
					want := "free_text"
					if nullable {
						want = "nullify"
					}
					require.Equal(t, want, a.Transform, name)
					tr, ok := masking.Lookup(a.Transform)
					require.True(t, ok)
					for _, v := range values {
						out, err := tr.Apply(testKey(t), masking.Column{Link: a.Link}, &v)
						require.NoError(t, err, name)
						if nullable {
							require.Nil(t, out, name)
						} else {
							require.NotNil(t, out, name)
							require.NotEqual(t, v, *out, name)
						}
					}
				}
			}
		})
	}
}

func TestBuiltinArraySpellings(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"firstNames", "each:first_name"}, {"phonenumbers", "each:phone"}, {"emailAddress", "each:email"},
		{"tile_urls", "each:url"}, {"tileUrls", "each:free_text"},
		{"cardnumbers", "each:free_text"}, {"cardNumbers", "each:free_text"},
		{"tileKeys", "each:free_text"}, {"microphones", "each:free_text"},
	} {
		c := masking.ColumnInfo{Name: tc.name, Type: "ARRAY", SQLType: "text[]", Nullable: true}
		a := assignIn(t, nil, nil, []masking.Table{tableOf("public", "tiles", c)}, "public", "tiles", tc.name)
		require.Empty(t, a.Problem, tc.name)
		require.Equal(t, tc.want, a.Transform, tc.name)
	}
}

func TestReviewPrivateWordBoundaries(t *testing.T) {
	for _, word := range strings.Fields("pin passcode pay wage wages viral covid covid19 std orientation gay lesbian transgender abortion asylum felon felony smoker smoking suicidal suicide geschlecht konfession familienstand") {
		for _, name := range []string{word, "record_" + word + "_code"} {
			require.Equal(t, "nullify", reviewDecision(t, name, reviewCodes(40)).Transform, name)
		}
	}
	for _, name := range strings.Fields("bp cd4 weight bmi hba1c result results lgbt lgbtq refugee mental CD4 HbA1c HBA1C") {
		require.Equal(t, "nullify", reviewDecision(t, "tile_"+name+"_code", reviewCodes(40)).Transform, name)
	}
	// A long private word counts inside another one too. A wrong hit only
	// hides the format.
	for _, name := range strings.Fields("cd40 cd4x hba1code resultsheet refugees instrumental") {
		require.Equal(t, "nullify", reviewDecision(t, name, reviewCodes(40)).Transform, name)
	}
	for _, name := range strings.Fields("spinner payload payment_method payment pinned standard bps bmix lgbtree") {
		require.Equal(t, shapeMode, reviewDecision(t, name, reviewCodes(40)).Transform, name)
	}
}

func TestPrivateWordsLeaveNumericCountsAlone(t *testing.T) {
	table := tableOf("public", "tiles", masking.ColumnInfo{Name: "result_count", Type: "integer"})
	table.Checks = []masking.Check{{Name: "counts", Definition: "CHECK ((result_count = ANY (ARRAY[1,2])))", Columns: []string{"result_count"}}}
	a := assignIn(t, nil, nil, []masking.Table{table}, "public", "tiles", "result_count")
	require.Empty(t, a.Problem)
	require.False(t, a.Rewrites())
}
