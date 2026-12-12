# fixed

`af init` left a Supabase project's emailed code personas incomplete, and a non interactive run refused a question without saying what it accepts.

For a project with a `supabase/` directory whose source calls `signInWithOtp`, the personas are drafted `login: session` (with `session_storage` read from the project's dependencies), because a branch's own mailer cannot send the code the page asks for. For a project without one, the draft stays `login: email_code` and now carries `sign_in_path`, read from the project's sign in page (Next.js app and pages routers, SvelteKit); when it cannot be read, the init output says so. And `af init --non-interactive` refusing a question with AF-DET-004 now lists the answers it accepts, for example the services that can run `supabase db push`.
