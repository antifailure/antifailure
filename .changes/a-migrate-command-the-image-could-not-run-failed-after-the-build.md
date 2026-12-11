# fixed

A `migrate` command that names a program the service's image does not contain
failed inside a container, after everything was built.

`af init` on a Supabase project wrote `migrate: supabase db push`, and on a
directory of numbered SQL files a `psql` line. The image `af up` generates for a
Node or Python service holds neither the Supabase CLI nor `psql`, so the run
built every image, branched a database, and then stopped with "command not
found" in a container log. `af up` and `af doctor` now read the command before
anything is built and refuse one that names such a program, with `AF-BLD-013`,
naming the program and the three ways out. `af init` no longer writes a command
the generated image cannot run, and says why in a comment above `services:`:
environments branch from a golden that already carries the schema, so nothing is
lost until a migration newer than the golden exists, and `af golden refresh`
brings those in. A Dockerfile that installs the program, or a `supabase`
dependency in `package.json`, keeps the command.
