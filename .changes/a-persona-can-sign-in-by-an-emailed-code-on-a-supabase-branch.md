# fixed

Personas could not sign in on a Supabase branch: GoTrue broke on null string columns, and the emailed code never arrived.

Two causes. The Supabase preset nullified `email_change` and `phone_change`, and the persona adapter inserted nulls in the same columns, and GoTrue reads eight `auth.users` string columns into a Go string, so every lookup answered "Database error finding user" and the hosted user list answered 500. The preset now writes empty strings (the new `empty_string` transform) for all eight, and the adapter writes them when the table has them. Then the code: a branch's own mailer cannot send, so `af inbox list` and `af inbox wait` now make the code through the branch's auth admin API for personas that sign in by `email_code` or `magic_link`, and `af init` drafts `login: email_code` for an application that only signs in by `signInWithOtp`. Tested against a fake GoTrue; a real branch run is not yet proven.
