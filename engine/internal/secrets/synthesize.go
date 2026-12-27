package secrets

// Which variables af may make up for an application.
//
// A random value is only safe to generate when nothing outside the application
// has to agree with it. A session key the app signs cookies with is one. A
// Stripe key, a Resend key or a GitHub token is not: a provider issued it, and
// a made up one is refused by the provider or, worse, accepted by a different
// account. So the rule is two checks. A name with a third party word anywhere
// in it is never made up. Otherwise the name must end in a suffix that is
// conventionally an app's own secret, or be one of a short list of exact names.
//
// The third party check is on every token, not only the start, because names
// like STRIPE_WEBHOOK_SECRET put the vendor in the middle.

import "strings"

// thirdPartyTokens are words that name a vendor, a service or a credential
// shape someone outside the application issues. A name containing any of them
// is never generated.
var thirdPartyTokens = map[string]bool{
	"STRIPE": true, "RESEND": true, "SENDGRID": true, "MAILGUN": true, "POSTMARK": true,
	"TWILIO": true, "OPENAI": true, "ANTHROPIC": true, "GOOGLE": true, "GITHUB": true,
	"GITLAB": true, "TIKTOK": true, "INSTAGRAM": true, "FACEBOOK": true, "META": true,
	"LINKEDIN": true, "TWITTER": true, "X": true, "AWS": true, "AZURE": true,
	"GCP": true, "GCLOUD": true, "SUPABASE": true, "VERCEL": true, "NETLIFY": true,
	"POSTHOG": true, "SENTRY": true, "CLERK": true, "AUTH0": true, "OKTA": true,
	"SLACK": true, "DISCORD": true, "PAYPAL": true, "SHOPIFY": true, "MONGO": true,
	"MONGODB": true, "REDIS": true, "DATABASE": true, "DB": true, "POSTGRES": true,
	"MYSQL": true, "SMTP": true, "S3": true, "R2": true, "CLOUDFLARE": true,
	"FIREBASE": true, "EXPO": true, "APPLE": true, "PLAID": true, "TWITCH": true,
	"YOUTUBE": true, "UPLOAD": true, "OAUTH": true, "CLIENT": true, "API": true,
	"ACCESS": true, "PRIVATE": true, "PUBLIC": true, "PASSWORD": true, "PASSWD": true,
	"URL": true, "URI": true, "DSN": true, "HOST": true, "USER": true, "USERNAME": true,
	"EMAIL": true, "ID": true, "WEBHOOK": true,
	// AI coding tools whose keys are issued by a vendor, like the model APIs above.
	"CLAUDE": true, "CURSOR": true, "CODEX": true,
}

// generatedSuffixes are endings that name a secret an application makes for
// itself. A token such as _TOKEN is included because an application's own
// tokens are the common case; the third party check above keeps the vendor
// ones out.
var generatedSuffixes = []string{
	"_SECRET", "_SEAL_KEY", "_SIGNING_KEY", "_ENCRYPTION_KEY", "_COOKIE_KEY",
	"_SESSION_KEY", "_HMAC_KEY", "_SALT", "_TOKEN",
}

// generatedExact are names that are an application secret on their own, with
// no prefix to say whose. Kept to the conventional spellings so that a name
// not on the list is not guessed at.
var generatedExact = map[string]bool{
	"SECRET": true, "SESSION_SECRET": true, "COOKIE_SECRET": true, "JWT_SECRET": true,
	"AUTH_SECRET": true, "NEXTAUTH_SECRET": true, "SECRET_KEY_BASE": true,
	"TOKEN_SEAL_KEY": true, "ENCRYPTION_KEY": true, "WORKER_TOKEN": true,
	"CRON_SECRET": true, "SECRET_KEY": true,
}

// Synthesizable reports whether af may generate a random value for the name.
//
// Upper case names only. Anything else is a name af did not expect and it is
// refused rather than guessed at.
func Synthesizable(name string) bool {
	if !generatedNamePattern.MatchString(name) {
		return false
	}
	for _, token := range strings.Split(name, "_") {
		if thirdPartyTokens[token] {
			return false
		}
	}
	if generatedExact[name] {
		return true
	}
	for _, suffix := range generatedSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}
