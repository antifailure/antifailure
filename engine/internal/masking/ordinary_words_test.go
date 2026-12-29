package masking

import (
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestOrdinaryWordList(t *testing.T) {
	words := strings.Fields(ordinaryWordList)
	extra := strings.Fields(categoryWordList)
	require.True(t, slices.IsSorted(words))
	require.True(t, slices.IsSorted(extra))
	require.Len(t, ordinaryWords, len(words), "no duplicates")
	require.Len(t, wordsInCategories, len(words)+len(extra), "no duplicates or overlap")
	require.Len(t, wordsInPriorities, len(wordsInCategories)+5)
	require.GreaterOrEqual(t, len(words), 200)
	require.LessOrEqual(t, len(wordsInPriorities), 350)
	for _, names := range [][]string{givenNames, familyNames, streetNames, cityNames} {
		for _, name := range names {
			require.NotContains(t, wordsInPriorities, strings.ToLower(name))
		}
	}
	for word := range wordsInPriorities {
		require.Regexp(t, "^[a-z]+$", word)
		require.False(t, privateSubjects[word] || privateTextName(word), word)
		require.False(t, ordinaryWords[word] && personNames[word], word)
		require.True(t, ordinaryValue(strings.ToUpper(word), wordsInPriorities), word)
	}
	for _, word := range strings.Fields(`will may grace frank rich summer chase art dean jack pat sue rob drew
		fired rejected denied blocked banned suspended disabled arrested dead married bankrupt delinquent depressed pregnant insured unemployed unpaid overdue`) {
		require.NotContains(t, wordsInPriorities, word)
	}
}

func TestOrdinaryCategoryWords(t *testing.T) {
	for _, word := range strings.Fields("card view cash bank mobile free guest member owner user page bill mark") {
		require.True(t, ordinaryValue(word, wordsForColumn("kind")), word)
		require.False(t, ordinaryValue(word, wordsForColumn("label")), word)
	}
	for _, value := range strings.Fields("low lowest high highest medium HIGH mediumPriority priority_low") {
		for _, column := range strings.Fields("priority ticket_priority ticketPriority") {
			require.True(t, ordinaryValue(value, wordsForColumn(column)), "%s in %s", value, column)
		}
		for _, column := range strings.Fields("tier status category priority_status priority2 kind label") {
			require.False(t, ordinaryValue(value, wordsForColumn(column)), "%s in %s", value, column)
		}
	}
	for _, tc := range []struct {
		category bool
		columns  string
	}{
		{true, `status type kind method category channel priority plan tier role mode stage action event format interval frequency
			payment_method paymentMethod HTTPStatus EVENT_KIND`},
		{false, `state shipping_state unit source referralSource provider careProvider nickname last_name label
			method_label kindred prototype subtype paymentmethod kind2 status_2`},
	} {
		for _, column := range strings.Fields(tc.columns) {
			words := wordsForColumn(column)
			require.True(t, ordinaryValue("paid", words), column)
			for _, value := range []string{"Card", "credit_card", "cardPayment", "page.view", "mobileBankTransfer"} {
				require.Equal(t, tc.category, ordinaryValue(value, words), "%s in %s", value, column)
			}
		}
	}
}

func TestOrdinaryWords(t *testing.T) {
	for _, tc := range []struct {
		ok     bool
		values []string
	}{
		{true, []string{"", "paid", "pending", "REFUNDED", "pAiD", "partiallyRefunded", "APIRequest",
			"Partially Refunded", "payment_pending", "PAYMENT-FAILED", "payment.refund.pending",
			"paymentPartiallyRefunded", "payment_partiallyRefunded", "authentication.authorization.information"}},
		{false, []string{" ", " paid", "paid ", "paid..pending", "paid_-pending", "paid\tpending", "paid\n",
			"paid/pending", "paid+pending", "paid1", "１paid", "päid", "pa\u0301id", "locKed",
			"partiallyrefunded", "paidAnn", "Ann Smith", "paid.sue", "paid paid paid paid", "paidPaidPaidPaid", "pаid", "santé",
			"paid.paidPaid-paid", "authentication.authorization.subscription", "disabled", "overdue", "unpaid",
			"invoiceOverdue", "payment_unpaid", "card1", "view..page", "pageViewPageView", "Ann Card"}},
	} {
		for _, value := range tc.values {
			require.Equal(t, tc.ok, ordinaryValue(value, ordinaryWords), "%q", value)
			require.Equal(t, tc.ok, ordinaryValue(value, wordsInCategories), "%q in a category", value)
		}
	}
}

func TestOrdinaryWordColumn(t *testing.T) {
	for _, tc := range []struct {
		table, column string
		ok            bool
	}{
		{"orders", "status", true}, {"events", "arbitrary", false}, {"events", "diabetes_status", false}, {"payments", "method", true},
		{"diagnoses", "status", false}, {"patients", "type", false}, {"clinicPatients2", "type", false},
		{"loans", "status", false}, {"employees", "status", true}, {"collections", "status", true}, {"items", "gender2", false},
		{"items", "patient_type", false}, {"patientvisits", "status", false}, {"loanapplications", "status", false}, {"checkins", "depression_level", false}, {"cancerscreenings", "status", false}, {"checkins", "alcohol_status", false}, {"customerNames", "kind", false},
		{"customers", "credit_tier", false}, {"customers", "creditTier", false}, {"vitals", "status", false},
		{"lab_tests", "status", false}, {"screenings", "category", false},
		{"visas", "status", false}, {"background_checks", "status", false}, {"diabetes_program", "status", false},
		{"offenders", "release_type", false}, {"患者", "status", false}, {"visits", "status", false},
		{"tickets", "priority", true}, {"OrganizationBilling", "status", true}, {"BookingReference", "type", true},
		{"organizationbilling", "status", true}, {"orders", "stаtus", false},
	} {
		tb := shapeTable(tc.table, tc.column)
		c := tb.Columns[0]
		require.Equal(t, tc.ok, ordinaryColumn(tb, c, c), tc)
	}
	for _, engine := range []string{"mysql", "clickhouse"} {
		tb := shapeTable("orders", "status")
		tb.Engine = engine
		require.False(t, ordinaryColumn(tb, tb.Columns[0], tb.Columns[0]))
	}
}

func TestVocabularyTableNames(t *testing.T) {
	for _, table := range strings.Fields(`credit_reports credit_checks evictions garnishments mortgages borrowers welfare
		food_stamps unemployment insurance_claims deportations work_permits inmates warrants victims
		disciplinary_actions sick_leaves rehab sobriety overdoses self_harm dialysis oncology ivf epilepsy
		autism hepatitis pacientes malades schulden santé оrders visit visits claims cases checks screenings
		programs releases records contracts patients doctor spouse`) {
		tb := shapeTable(table, "status")
		require.True(t, privateVocabulary(tb, tb.Columns[0]), table)
		require.True(t, privateVocabulary(tb, ColumnInfo{Name: "code"}), table)
	}
	for _, table := range strings.Fields(`organization billing booking audit event trace collection workspace project
		team order invoice payment shipment delivery ticket task job product item cart checkout subscription plan
		webhook notification import export report build deployment run queue message campaign refund return warehouse
		inventory stock supplier purchase quote document file session customer user employee`) {
		plural := table + "s"
		if strings.HasSuffix(table, "y") {
			plural = strings.TrimSuffix(table, "y") + "ies"
		}
		for _, name := range []string{table, plural} {
			tb := shapeTable(name, "status")
			require.True(t, ordinaryColumn(tb, tb.Columns[0], tb.Columns[0]), name)
		}
	}
}

func TestVocabularySchemaNames(t *testing.T) {
	tb := shapeTable("orders", "status")
	for _, schema := range strings.Fields("visas patients santé 患者 billing_visas оrders") {
		tb.Schema = schema
		require.True(t, privateVocabulary(tb, tb.Columns[0]), schema)
	}
	for _, schema := range strings.Fields("public billing customers organization_billing") {
		tb.Schema = schema
		require.False(t, privateVocabulary(tb, tb.Columns[0]), schema)
	}
}

func TestVocabularyCredit(t *testing.T) {
	for _, column := range strings.Fields("credit_status creditTier creditstatus order_credit_status currentCredit ordercredit credit_code") {
		tb := shapeTable("customers", column)
		require.True(t, privateVocabulary(tb, tb.Columns[0]), column)
	}
	require.True(t, ordinaryValue("creditCard", wordsForColumn("payment_method")))
}

func TestVocabularyFoldedNames(t *testing.T) {
	for _, tc := range []struct {
		table, column string
		keep          bool
	}{
		{"members", "prostate_status", false}, {"prostate_tasks", "status", false},
		{"members", "procreate", false}, {"members", "procreation", false},
		{"members", "orderpro", false}, {"subworker", "status", false},
		{"subeditor", "status", false}, {"orders", "subcategory", true},
		{"orders", "paymentmethod", true},
	} {
		tb := shapeTable(tc.table, tc.column)
		c := tb.Columns[0]
		require.Equal(t, tc.keep, ordinaryColumn(tb, c, c), tc)
	}
}

func TestVocabularyTypeNames(t *testing.T) {
	rs, err := NewRuleSet(nil)
	require.NoError(t, err)
	for _, tc := range []struct {
		typ           string
		enum, private bool
	}{
		{"hiv_status", false, true}, {"visa_status", false, true}, {"visa_status", true, false},
		{`public."TumorStage"`, true, true}, {"tumor_stage", true, true},
		{"order_status", false, false}, {"order_stage", true, false},
		{"MembershipRole", true, false}, {"enum_orders_role", true, false}, {"MembershipRole", false, true},
	} {
		tb := shapeTable("documents", "status")
		c := ColumnInfo{Name: "stage", Type: "text", SQLType: tc.typ, Domain: !tc.enum, Enum: tc.enum, Nullable: true}
		if c.Enum {
			c.Type = "USER-DEFINED"
		}
		tb.Columns = append(tb.Columns, c)
		require.Equal(t, tc.private, privateVocabulary(tb, tb.Columns[0]), tc)
		if tc.private {
			require.False(t, ordinaryColumn(tb, c, c), tc)
		}
		// An app cannot start without a value of its enum, so the list itself stays.
		stage := rs.Assign([]Table{tb})[1]
		require.Equal(t, tc.enum, stage.Transform == PreserveTransform, tc)
		require.Empty(t, stage.Problem, tc)
	}
}

func TestVocabularyUndeclaredKeys(t *testing.T) {
	for _, tc := range []struct {
		table, key, parent string
		private            bool
	}{
		{"documents", "visa_id", "", true}, {"requests", "inmate_id", "", true},
		{"sessions", "therapist_id", "", true}, {"orders", "user_id", "users", true},
		{"orders", "user_id", "user", true}, {"orders", "user_id", "", false},
	} {
		tb := shapeTable(tc.table, "status")
		tb.Columns = append(tb.Columns, ColumnInfo{Name: tc.key, Type: "integer"}, ColumnInfo{Name: "account_id", Type: "integer"})
		tb.References = []Reference{{Parent: "public.accounts", ChildColumns: []string{"account_id"}}}
		tables := []Table{tb}
		if tc.parent != "" {
			tables = append(tables, shapeTable(tc.parent, "diagnosis_code"))
		}
		require.Equal(t, tc.private, tableSubject(tb, vocabularySubjects(tables)).private, tc)
	}
}

func TestVocabularyMaskedDetails(t *testing.T) {
	for _, tc := range []struct {
		parent, fields string
		private        bool
	}{
		{"users", "first_name address password_hash api_token email", false},
		{"patients", "first_name", true}, {"users", "address diagnosis_code", true},
		{"users", "patient_id email", true}, {"users", "patient_token", true},
	} {
		parent := Table{Schema: "public", Name: tc.parent, PrimaryKey: []string{"id"}, Columns: []ColumnInfo{{Name: "id", Type: "integer"}}}
		for _, name := range strings.Fields(tc.fields) {
			parent.Columns = append(parent.Columns, ColumnInfo{Name: name, Type: "text", Nullable: true})
		}
		tb := shapeTable("orders", "status")
		tb.Columns = append(tb.Columns, ColumnInfo{Name: "shipping_address", Type: "text", Nullable: true},
			ColumnInfo{Name: "user_id", Type: "integer", ForeignKey: parent.String() + ".id"})
		tables := []Table{parent, tb}
		a := dpFind(t, dpAssign(t, tables, nil, false), "public.orders.status")
		require.Equal(t, !tc.private, ordinaryColumn(a.Table, a.Column, a.Column), tc)
		if !tc.private {
			rules := []Rule{dpRule("users", "address", PreserveTransform, "")}
			a = dpFind(t, dpAssign(t, tables, rules, false), "public.orders.status")
			require.True(t, privateVocabulary(a.Table, a.Column))
		}
	}
}

func TestVocabularyPeopleAtWork(t *testing.T) {
	for _, tc := range []struct {
		table string
		keep  bool
	}{
		{"guest_workers", false}, {"guestWorkers", false}, {"guestworkers", false},
		{"worker_members", false}, {"customer_orders", true}, {"team_members", true},
	} {
		tb := shapeTable(tc.table, "status")
		require.Equal(t, tc.keep, ordinaryColumn(tb, tb.Columns[0], tb.Columns[0]), tc.table)
	}
}

func TestVocabularyFailedPayment(t *testing.T) {
	users := shapeTable("users", "id")
	for _, tc := range []struct {
		table, column, value, key string
		keep                      bool
	}{
		{"customers", "payment_status", "failed", "", false},
		{"people", "paymentStatus", "FAILED", "", false},
		{"employees", "paymentstatus", "failed", "", false},
		{"teamMembers", "status", "paymentFailed", "", false},
		{"customer_payments", "status", "failed", "", false},
		{"customerpayment", "status", "failed", "", false},
		{"contactless_payments", "status", "failed", "", true},
		{"users", "status", "failed_payment", "", false},
		{"customers", "payment_status", "pending", "", true},
		{"customers", "status", "failed", "", false},
		{"applicants", "status", "failed", "", false},
		{"candidates", "status", "FAILED", "", false},
		{"members", "status", "loginFailed", "", false},
		{"applicants", "status", "pending", "", true},
		{"payments", "status", "failed", "primary", false},
		{"orders", "payment_status", "failed", "unique", false},
		{"orders", "payment_status", "failed", "foreign", true},
		{"payments", "status", "failed", "foreign", true},
		{"orders", "status", "PAYMENT-FAILED", "", true},
		{"requests", "status", "failed", "own last_name", false},
		{"requests", "status", "failed", "own firstName", false},
		{"requests", "status", "pending", "own last_name", true},
		{"requests", "status", "failed", "own title", true},
	} {
		tb := shapeTable(tc.table, tc.column)
		if own, ok := strings.CutPrefix(tc.key, "own "); ok {
			tb.Columns = append(tb.Columns, ColumnInfo{Name: own, Type: "text"})
		} else if tc.key != "" {
			tb.Columns = append(tb.Columns, ColumnInfo{Name: "user_id", ForeignKey: users.String() + ".id", Unique: tc.key == "unique"})
			if tc.key == "primary" {
				tb.PrimaryKey = []string{"user_id"}
			}
		}
		s := tableSubject(tb, vocabularySubjects([]Table{users, tb}))
		require.False(t, s.private, tc)
		require.Equal(t, tc.keep, ordinaryForRow(s, tc.value, wordsForColumn(tc.column)), tc)
	}
}

func TestVocabularyPrivateColumns(t *testing.T) {
	for _, name := range strings.Fields("patient_id diagnosis_code patientId diagnosisCode santé") {
		tb := shapeTable("sessions", "status")
		tb.Columns = append(tb.Columns, ColumnInfo{Name: name, Type: "integer"})
		require.False(t, ordinaryColumn(tb, tb.Columns[0], tb.Columns[0]), name)
		require.True(t, privateVocabulary(tb, ColumnInfo{Name: "code"}), name)
	}
}

func TestVocabularyReferencedTables(t *testing.T) {
	rs, err := NewRuleSet(nil)
	require.NoError(t, err)
	for _, tc := range []struct {
		parent, column string
		private        bool
	}{
		{"patients", "id", true}, {"visas", "id", true}, {"events", "diagnosis_code", true},
		{"accounts", "patient_id", true}, {"customers", "id", false}, {"users", "id", false},
	} {
		parent := Table{Schema: "public", Name: tc.parent, PrimaryKey: []string{"id"},
			Columns: []ColumnInfo{{Name: "id", Type: "integer"}}}
		if tc.column != "id" {
			parent.Columns = append(parent.Columns, ColumnInfo{Name: tc.column, Type: "integer"})
		}
		child := shapeTable("sessions", "status")
		child.Columns = append(child.Columns, ColumnInfo{Name: "ref_id", Type: "integer"})
		child.References = []Reference{{Parent: parent.String(), Child: child.String(),
			ChildColumns: []string{"ref_id"}, ParentColumns: []string{"id"}}}
		for _, tables := range [][]Table{{parent, child}, {child, parent}} {
			a := dpFind(t, rs.Probing(shapeTestProbe{}).Assign(tables), "public.sessions.status")
			require.Equal(t, tc.private, privateVocabulary(a.Table, a.Column), tc)
			require.Equal(t, tc.private, privateVocabulary(a.Table, ColumnInfo{Name: "code"}), tc)
		}
	}
}

// steps are the tables from the one with the status up to the one behind the keys.
func TestVocabularyBehindSeveralKeys(t *testing.T) {
	for _, tc := range []struct {
		steps   string
		private bool
	}{
		{"events sessions patients", true}, {"traces events sessions orders patients", true},
		{"events sessions customers", false},
		// Nobody knows what an avatar is, and that says nothing about an order.
		{"orders users avatars", false}, {"users avatars", true},
	} {
		names := strings.Fields(tc.steps)
		var tables []Table
		for i, name := range names {
			tb := Table{Schema: "public", Name: name, PrimaryKey: []string{"id"}, Columns: []ColumnInfo{{Name: "id", Type: "integer"}}}
			if i == 0 {
				tb = shapeTable(name, "status")
			}
			if i+1 < len(names) {
				tb.Columns = append(tb.Columns, ColumnInfo{Name: "ref_id", Type: "integer"})
				tb.References = []Reference{{Parent: "public." + names[i+1], Child: tb.String(), ChildColumns: []string{"ref_id"}, ParentColumns: []string{"id"}}}
			}
			tables = append(tables, tb)
		}
		backwards := slices.Clone(tables)
		slices.Reverse(backwards)
		for _, list := range [][]Table{tables, backwards} {
			require.Equal(t, tc.private, tableSubject(tables[0], vocabularySubjects(list)).private, tc.steps)
		}
	}
	// Two tables that point at each other, one of them at a patient.
	a, b, c := shapeTable("orders", "status"), shapeTable("sessions", "status"), shapeTable("patients", "status")
	a.References = []Reference{{Parent: b.String()}}
	b.References = []Reference{{Parent: a.String()}, {Parent: c.String()}}
	require.True(t, tableSubject(a, vocabularySubjects([]Table{a, b, c})).private)
}

func TestVocabularyReadTimeout(t *testing.T) {
	tb := shapeTable("orders", "status")
	timeout := &pgconn.PgError{Code: "57014", Message: "private detail"}
	for _, err := range []error{timeout, wrapPgError(timeout, "sample")} {
		a := Assignment{Table: tb, Column: tb.Columns[0], Transform: "nullify"}
		require.True(t, a.readFailed(err))
		out := []Assignment{a}
		finishShapes(out)
		said := BuildPlan([]Table{tb}, out, "").Explain()
		require.Contains(t, said, "status")
		require.Contains(t, said, "The full column check timed out.")
		require.NotContains(t, said, "private detail")
		a.Problem = "No rule fits."
		out = []Assignment{a}
		finishShapes(out)
		require.Contains(t, DescribeProblems(Problems(out)), "The full column check timed out.")
	}
	a := Assignment{}
	require.True(t, a.readFailed(&pgconn.PgError{Code: "42501"}))
	require.False(t, a.readTimedOut)
}

func TestPrivateNamesWithoutSeparators(t *testing.T) {
	for _, name := range strings.Fields(`loanstatus LoanStatus arreststatus drugtestresult immigrationstatus patientvisits
		customerdebts public.wagetypes app_wagetypes basesalarytype wagetype racekind bankruptcies incomeverification genderoptions`) {
		require.True(t, privateVocabularyName(name), name)
	}
	for _, name := range strings.Fields(`orders order_items payments invoices events jobs subscriptions shipments tickets users
		accounts messages notifications projects tasks deployments products transactions trips employees collections
		sessions webhooks imports exports traces campaigns workspaces teams plans refunds deliveries status kind type method
		payment_method paymentmethod orderstatus eventtype`) {
		require.False(t, privateVocabularyName(name), name)
	}
}

func TestKnownColumnNames(t *testing.T) {
	for _, name := range strings.Fields(`status kind payment_method paymentMethod paymentmethod order_status
		OrderStatus event_type delivery_state status2 sync_mode job_priority`) {
		require.True(t, knownColumnName(name), name)
	}
	for _, name := range strings.Fields(`diabetes_status visa_status kyc_status background_check_result diabetesstatus
		zodiac_kind _ 12`) {
		require.False(t, knownColumnName(name), name)
	}
	for _, name := range strings.Fields(`smtp_password passwd user_pwd smtppassword dbpasswd api_token security_answer`) {
		require.True(t, privateVocabularyName(name), name)
	}
}
