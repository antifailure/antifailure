# security

A Supabase golden could keep production rows in a platform table the copy had written to, and still be reported verified.

`af mask init` wrote a `preserve` rule for every column of the platform tables the Supabase provider says hold none of production's rows (auth.audit_log_entries, auth.sessions, storage.objects and the rest), reasoning that the branch's own rows are not production data. At refresh time the engine compares those tables before and after the copy, and a table the copy changed is supposed to fall back to the built in rules, such as `empty_json` on the audit log payload. But a rule in `masking.yaml` always outranks a built in one, so the drafted `preserve` won, and the production rows that had arrived stayed in the golden. A trigger on `auth.users` that writes the audit log, which is how a real project gets production rows into a table the copy never carries, was enough to reproduce it, and the golden was verified.

A rule that `af mask init` drafted for such a table is now a placeholder and never outranks the built in rules once the table has changed. It is recognised by its reason text, so the files already written are covered without regenerating them, and `af mask init` no longer writes it. A rule you wrote yourself for a platform table, with your own reason, still wins and is still listed as copied unchanged. If production rows reached a platform table and a column in it has no rule that can mask it, the run now stops and names the table and the columns instead of copying them.

The Supabase golden refresh now has a test that runs the whole path in CI: a fake Management API, a Postgres dressed as a branch with the platform roles, ledgers and triggers, and a source database with production rows to look for in the result.
