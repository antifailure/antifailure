# security

The sessions of real people could stay in the copy of your database. They were removed only
after your app had started, and in many projects not at all: with no personas, with
`login: none`, or with `auth.adapter: seed`, `clerk`, `auth0`, `workos` or `supabase_api`.
`auth.sessions` was then ignored.

Every copy is now emptied of them before your app starts, and more frameworks are known. If
that fails, the run stops with `AF-DB-052`. A table that may hold sessions and is not known
is named, with the line to add.

Masked copies you already have can hold such sessions, and you can keep them: what is
branched from them is emptied. For an environment that is running now, run `af up` again, or
`af down`.

Tables that refer to a session now keep their rows. Before, they were emptied as well, and
nothing said so.
