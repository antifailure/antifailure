# fixed

CHECK constraints were invisible to the plan. The classifier read column types and
uniqueness but not the constraints that limit what a column can hold. A rule
that wrote a value violating a check would pass the plan and fail at execution,
leaving a table half masked.

`af mask init` and the built in rules failed the plan on Supabase projects.
Generated columns like auth.identities.email were assigned transforms instead of
being left alone, and unique columns like auth.users.phone got nullify which
would collide. The rules `af mask init` drafted also nullified auth.users.aud and role, which are the
audience and role that sign in checks against, breaking authentication in the
masked copy.

Arrays were copied unchanged. A text array column whose name matched a built in
rule (like emails matching the email rule) got no transform and no problem, so
the plan silently passed while the array still held real addresses. A text array is now rewritten element by element with `each:<transform>`, `af mask init` drafts it for a matching name, and the plan reports one it leaves unchanged.

The built in rules now include a preset for Supabase's auth, storage and vault schemas, which masks personal data and keeps what sign in and the platform need.