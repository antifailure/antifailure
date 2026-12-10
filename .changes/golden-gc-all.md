# fixed

A full teardown of a project left its newest verified golden on Supabase because
`af golden gc` never removes the newest verified golden by design. Removing it
required hand written API calls: DELETE answered 422, then PATCH to clear
persistence, then DELETE again. There was no sanctioned way to remove everything.

The Supabase provider also used a reactive delete order: DELETE first, then on
422 PATCH to clear persistence, then DELETE again. This meant three API calls
after the initial read.

Now `af golden gc --all --yes` removes every golden of a project, including the
newest verified one. The `--with-environments` flag also removes the databases
of environments still branched from a golden, so those goldens can go. The
provider now clears persistence first, then deletes, making the order the same
everywhere. If Supabase still refuses, it retries the clear once more and
deletes once more, exactly once. No loop.