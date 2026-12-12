package secrets_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

func TestSynthesizable_OnlyAnApplicationsOwnSecrets(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		want bool
		why  string
	}{
		{"TOKEN_SEAL_KEY", true, "an app's own seal key, no vendor word"},
		{"WORKER_TOKEN", true, "a token a worker and its API share"},
		{"SESSION_SECRET", true, "exact name for a session secret"},
		{"NEXTAUTH_SECRET", true, "exact name, the vendor word is the framework, not a provider"},
		{"APP_SIGNING_KEY", true, "suffix _SIGNING_KEY with no vendor word"},
		{"INTERNAL_TOKEN", true, "suffix _TOKEN with no vendor word"},
		{"CRON_SECRET", true, "exact name for a cron secret"},
		{"STRIPE_SECRET_KEY", false, "Stripe issues it"},
		{"STRIPE_SECRET", false, "a vendor word is the only token and the suffix would otherwise pass"},
		{"STRIPE_SIGNING_KEY", false, "the only vendor word is STRIPE and the suffix would otherwise pass"},
		{"STRIPE_TOKEN", false, "the only vendor word is STRIPE and the suffix would otherwise pass"},
		{"STRIPE_WEBHOOK_SECRET", false, "vendor word in the middle"},
		{"RESEND_API_KEY", false, "Resend issues it"},
		{"GITHUB_TOKEN", false, "GitHub issues it"},
		{"SUPABASE_SERVICE_ROLE_KEY", false, "Supabase issues it"},
		{"DATABASE_URL", false, "a connection string, not a generated secret"},
		{"CLIENT_SECRET", false, "an OAuth client secret is issued by the provider"},
		{"GOOGLE_CLIENT_SECRET", false, "Google issues it"},
		{"AWS_SECRET_ACCESS_KEY", false, "AWS issues it"},
		{"OPENAI_API_KEY", false, "OpenAI issues it"},
		{"SLACK_BOT_TOKEN", false, "Slack issues it"},
		{"NEXT_PUBLIC_ANYTHING", false, "a public variable, and PUBLIC is on the list"},
		{"tiktok_token", false, "lower case is never generated"},
		{"TOKEN", false, "a bare token has no app prefix to name its owner"},
		{"KEY", false, "too short to be a named secret"},
		{"PASSWORD", false, "a password is a human's to choose"},
		{"", false, "empty name"},
		{"1SESSION_SECRET", false, "must start with a letter"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, c.want, secrets.Synthesizable(c.name), c.why)
		})
	}
}
