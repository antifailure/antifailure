# security

With `database.provider: supabase`, the provider could take a project's own
default branch, which is production, as the branch it had just created. On a
project that had never had a branch, Supabase answered the first create with
the default branch, carrying the name that was asked for, and created no
preview branch. `af golden refresh` accepted that row as its golden candidate,
tried to connect to production's database to load, mask and verify it, and
when that failed sent a delete for the row. On the project where this was
found the connection did not open and Supabase kept the row, so nothing in
production changed.

A branch that is the project's default, or whose `project_ref` is the
configured project, is now never used as a candidate, a golden or an
environment, whatever its name, and is never connected to, renamed, filled,
masked, swept or deleted:

- A create that is answered with the default branch fails with `AF-DB-047`
  before anything else is sent. Run the command again. The provider does not
  retry by itself: Supabase's published API description does not say that a
  second request makes the preview branch.
- A request to read the connection details of, rename, or delete a branch
  that turns out to be the default one is refused with `AF-DB-048` before it
  is sent. That covers an environment or golden recorded by an earlier
  version.
- Listings, `af golden gc`, the candidate sweep, the inventory the leak check
  reads and the branch limit all leave such a row out.

Deleting a branch now reads it first, one more request per delete.

After `AF-DB-047` the default branch keeps the name the create asked for. You
can rename it back on the Branches page of the Supabase dashboard.

Not run against a real Supabase project: the tests answer the way the real
project did on 2026-12-10, from the recorded responses.
