package detect_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
)

func newTestRepo(t *testing.T, files map[string]string) *detect.Repo {
	t.Helper()
	fs := fstest.MapFS{}
	for name, body := range files {
		fs[name] = &fstest.MapFile{Data: []byte(body), Mode: 0o644}
	}
	r, err := detect.NewRepo(fs, "test")
	require.NoError(t, err)
	return r
}

func TestSignInRoute_NextAppRouter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		files    map[string]string
		evidence string
		want     string
	}{
		{
			name:     "app/login/page.tsx",
			files:    map[string]string{"app/login/page.tsx": "export default function Login() {}\n"},
			evidence: "app/login/page.tsx",
			want:     "/login",
		},
		{
			name:     "route group app/(auth)/login/page.tsx",
			files:    map[string]string{"app/(auth)/login/page.tsx": "export default function Login() {}\n"},
			evidence: "app/(auth)/login/page.tsx",
			want:     "/login",
		},
		{
			name: "evidence is api route but page exists",
			files: map[string]string{
				"app/api/auth/otp/route.ts": "await supabase.auth.signInWithOtp({ email })\n",
				"app/login/page.tsx":        "export default function Login() {}\n",
			},
			evidence: "app/api/auth/otp/route.ts",
			want:     "/login",
		},
		{
			name:     "dynamic segment excluded",
			files:    map[string]string{"app/login/[id]/page.tsx": "export default function Login() {}\n"},
			evidence: "app/login/[id]/page.tsx",
			want:     "",
		},
		{
			name:     "src/app/login/page.tsx",
			files:    map[string]string{"src/app/login/page.tsx": "export default function Login() {}\n"},
			evidence: "src/app/login/page.tsx",
			want:     "/login",
		},
		{
			name:     "nested route app/auth/signin/page.tsx",
			files:    map[string]string{"app/auth/signin/page.tsx": "export default function Signin() {}\n"},
			evidence: "app/auth/signin/page.tsx",
			want:     "/auth/signin",
		},
		{
			name:     "route group with nested app/(marketing)/login/page.tsx",
			files:    map[string]string{"app/(marketing)/login/page.tsx": "export default function Login() {}\n"},
			evidence: "app/(marketing)/login/page.tsx",
			want:     "/login",
		},
		{
			name:     "root page.tsx is not sign in",
			files:    map[string]string{"app/page.tsx": "export default function Home() {}\n"},
			evidence: "app/page.tsx",
			want:     "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newTestRepo(t, tc.files)
			got := detect.SignInRoute(r, tc.evidence)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSignInRoute_NextPagesRouter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		files    map[string]string
		evidence string
		want     string
	}{
		{
			name:     "pages/signin.tsx",
			files:    map[string]string{"pages/signin.tsx": "export default function Signin() {}\n"},
			evidence: "pages/signin.tsx",
			want:     "/signin",
		},
		{
			name:     "pages/login.tsx",
			files:    map[string]string{"pages/login.tsx": "export default function Login() {}\n"},
			evidence: "pages/login.tsx",
			want:     "/login",
		},
		{
			name:     "pages/auth/sign-in.tsx",
			files:    map[string]string{"pages/auth/sign-in.tsx": "export default function SignIn() {}\n"},
			evidence: "pages/auth/sign-in.tsx",
			want:     "/auth/sign-in",
		},
		{
			name:     "pages/index.tsx -> /",
			files:    map[string]string{"pages/index.tsx": "export default function Home() {}\n"},
			evidence: "pages/index.tsx",
			want:     "",
		},
		{
			name:     "pages/api/auth/login.tsx excluded",
			files:    map[string]string{"pages/api/auth/login.tsx": "export default function API() {}\n"},
			evidence: "pages/api/auth/login.tsx",
			want:     "",
		},
		{
			name:     "dynamic segment excluded",
			files:    map[string]string{"pages/login/[id].tsx": "export default function Login() {}\n"},
			evidence: "pages/login/[id].tsx",
			want:     "",
		},
		{
			name:     "src/pages/signin.tsx",
			files:    map[string]string{"src/pages/signin.tsx": "export default function Signin() {}\n"},
			evidence: "src/pages/signin.tsx",
			want:     "/signin",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newTestRepo(t, tc.files)
			got := detect.SignInRoute(r, tc.evidence)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSignInRoute_SvelteKit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		files    map[string]string
		evidence string
		want     string
	}{
		{
			name:     "src/routes/login/+page.svelte",
			files:    map[string]string{"src/routes/login/+page.svelte": "<script></script>\n<div>Login</div>\n"},
			evidence: "src/routes/login/+page.svelte",
			want:     "/login",
		},
		{
			name:     "route group src/routes/(auth)/signin/+page.svelte",
			files:    map[string]string{"src/routes/(auth)/signin/+page.svelte": "<script></script>\n<div>Signin</div>\n"},
			evidence: "src/routes/(auth)/signin/+page.svelte",
			want:     "/signin",
		},
		{
			name:     "dynamic segment excluded",
			files:    map[string]string{"src/routes/login/[id]/+page.svelte": "<script></script>\n<div>Login</div>\n"},
			evidence: "src/routes/login/[id]/+page.svelte",
			want:     "",
		},
		{
			name:     "nested route src/routes/auth/sign_in/+page.svelte",
			files:    map[string]string{"src/routes/auth/sign_in/+page.svelte": "<script></script>\n<div>Sign In</div>\n"},
			evidence: "src/routes/auth/sign_in/+page.svelte",
			want:     "/auth/sign_in",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newTestRepo(t, tc.files)
			got := detect.SignInRoute(r, tc.evidence)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSignInRoute_ProbeAllPageFiles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "multiple sign in pages, shortest wins",
			files: map[string]string{
				"app/login/page.tsx":          "export default function Login() {}\n",
				"app/auth/signin/page.tsx":    "export default function Signin() {}\n",
				"app/account/log-in/page.tsx": "export default function Login() {}\n",
			},
			want: "/login",
		},
		{
			name: "alphabetical tiebreaker",
			files: map[string]string{
				"app/signin/page.tsx": "export default function Signin() {}\n",
				"app/login/page.tsx":  "export default function Login() {}\n",
			},
			want: "/login",
		},
		{
			name: "node_modules ignored",
			files: map[string]string{
				"node_modules/foo/app/login/page.tsx": "export default function Login() {}\n",
				"app/login/page.tsx":                  "export default function Login() {}\n",
			},
			want: "/login",
		},
		{
			name: "test files ignored",
			files: map[string]string{
				"app/login.test.tsx": "export default function Login() {}\n",
				"app/login/page.tsx": "export default function Login() {}\n",
			},
			want: "/login",
		},
		{
			name: "no sign in pages",
			files: map[string]string{
				"app/page.tsx":       "export default function Home() {}\n",
				"app/about/page.tsx": "export default function About() {}\n",
			},
			want: "",
		},
		{
			name: "pages router signin.tsx",
			files: map[string]string{
				"pages/signin.tsx": "export default function Signin() {}\n",
				"pages/about.tsx":  "export default function About() {}\n",
			},
			want: "/signin",
		},
		{
			name: "sveltekit sign_in",
			files: map[string]string{
				"src/routes/sign_in/+page.svelte": "<script></script>\n<div>Sign In</div>\n",
				"src/routes/+page.svelte":         "<script></script>\n<div>Home</div>\n",
			},
			want: "/sign_in",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newTestRepo(t, tc.files)
			got := detect.SignInRoute(r, "")
			require.Equal(t, tc.want, got)
		})
	}
}
