# fixed

Every query made as a Supabase persona failed with `role "member" does not exist`.

The persona's `role:` from the manifest was written into `auth.users.role`, which Supabase uses as the Postgres role in the token, so PostgREST ran `SET ROLE member` for each request. `auth.users.role` is now always `authenticated`, on creation and when a persona is reconciled onto an existing masked user, and for both the row adapter and the hosted admin API adapter. The persona's own role is written to `user_metadata.role`, where the application can read it. Other adapters are unchanged: a users table with a role column of its own still receives the manifest's role.
