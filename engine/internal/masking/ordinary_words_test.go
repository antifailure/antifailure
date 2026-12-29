package masking

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOrdinaryWordList(t *testing.T) {
	words := strings.Fields(ordinaryWordList)
	extra := strings.Fields(categoryWordList)
	require.True(t, slices.IsSorted(words))
	require.True(t, slices.IsSorted(extra))
	require.Len(t, ordinaryWords, len(words), "no duplicates")
	require.Len(t, wordsInCategories, len(words)+len(extra), "no duplicates or overlap")
	require.GreaterOrEqual(t, len(words), 200)
	require.LessOrEqual(t, len(wordsInCategories), 350)
	for _, names := range [][]string{givenNames, familyNames, streetNames, cityNames} {
		for _, name := range names {
			require.NotContains(t, wordsInCategories, strings.ToLower(name))
		}
	}
	for word := range wordsInCategories {
		require.Regexp(t, "^[a-z]+$", word)
		require.False(t, privateSubjects[word] || privateTextName(word), word)
		require.False(t, ordinaryWords[word] && personNames[word], word)
		require.True(t, ordinaryValue(strings.ToUpper(word), wordsInCategories), word)
	}
	for _, word := range strings.Fields(`will may grace frank rich summer chase art dean jack pat sue rob drew
		fired suspended disabled arrested dead married bankrupt delinquent depressed pregnant insured unemployed unpaid overdue`) {
		require.NotContains(t, wordsInCategories, word)
	}
}

func TestOrdinaryCategoryWords(t *testing.T) {
	for _, word := range strings.Fields("card view cash bank mobile free low high guest member owner user page bill mark") {
		require.True(t, ordinaryValue(word, wordsForColumn("kind")), word)
		require.False(t, ordinaryValue(word, wordsForColumn("label")), word)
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
			"partiallyrefunded", "paidAnn", "Ann Smith", "paid.sue", "paid paid paid paid", "paidPaidPaidPaid",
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
