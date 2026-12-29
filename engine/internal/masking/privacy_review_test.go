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
		{"firstname", "nullify"}, {"lastname", "nullify"}, {"fullname", "nullify"}, {"surname", "nullify"},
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
	for _, name := range strings.Fields("gender gender2 race1 hiv1_status salary2024 q3_religion sex_1 medical1notes contact2_name") {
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
				values[i] = fmt.Sprintf("SKU-%04d-X", i+1)
			case "integer_text":
				values[i] = fmt.Sprintf("%+06d", i+1)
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
