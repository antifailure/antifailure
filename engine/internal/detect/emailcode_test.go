package detect_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The fifth Posthouse proof's application signs in only by a code Supabase Auth
// mails, and its personas were drafted as passwords, so the runner looked for a
// field the page does not have.
func TestPersonasSignInByEmailedCodeWhenThatIsTheOnlyWayIn(t *testing.T) {
	t.Parallel()
	next := map[string]string{
		"package.json": `{"name":"web","dependencies":{"next":"15.0.0","@supabase/supabase-js":"2.0.0"},"scripts":{"start":"next start"}}`,
		"app/page.tsx": "export default function Page() { return <main/> }\n",
	}
	for _, tc := range []struct {
		name  string
		extra map[string]string
		want  schema.LoginStrategy
	}{
		{
			name: "only a mailed code",
			extra: map[string]string{
				"app/api/auth/otp/route.ts": "const { error } = await supabase.auth.signInWithOtp({ email, options: { shouldCreateUser: false } })\n",
			},
			want: schema.LoginEmailCode,
		},
		{
			// Both exist, as in Posthouse: the emailed code is drafted, because
			// it needs no password to guess and is what such a sign in leads
			// with. This used to draft a password (sixth Posthouse proof).
			name: "a mailed code and a password form",
			extra: map[string]string{
				"app/api/auth/otp/route.ts":      "await supabase.auth.signInWithOtp({ email })\n",
				"app/api/auth/password/route.ts": "await supabase.auth.signInWithPassword({ email, password })\n",
			},
			want: schema.LoginEmailCode,
		},
		{
			name: "a code sent by sms is not a mailed one",
			extra: map[string]string{
				"app/api/auth/sms/route.ts": "await supabase.auth.signInWithOtp({ phone })\n",
			},
			want: schema.LoginPassword,
		},
		{
			name: "the call in a test file does not count",
			extra: map[string]string{
				"app/otp.test.ts": "await supabase.auth.signInWithOtp({ email })\n",
			},
			want: schema.LoginPassword,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := run(t, "repo", withFiles(next, tc.extra))
			require.NotEmpty(t, res.Draft.Personas)
			for _, p := range ownerAndMember(t, res.Draft) {
				require.Equal(t, tc.want, p.Login, "persona %q", p.Name)
			}
			if tc.want == schema.LoginEmailCode {
				f := detect.OfKind(res.Findings, detect.KindEmailCodeSignIn)
				require.NotEmpty(t, f)
				require.Equal(t, "app/api/auth/otp/route.ts", f[0].Evidence)
			}
		})
	}
}
