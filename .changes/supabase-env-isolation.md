# fixed

With `database.provider: supabase`, an environment's application read
production's Supabase API address and keys. Each environment is its own
Supabase branch project, but the provider told it only the connection string,
so `NEXT_PUBLIC_SUPABASE_URL`, the anon key and the service role key came from
your secrets, which hold production's. `DATABASE_URL` pointed at the branch
while supabase-js signed users in, stored files and ran REST calls against the
production project, and the `*.supabase.co` allow rule `af init` had written
let it.

The provider now reads the branch project's address and keys and every service
is given them under each conventional name (`SUPABASE_URL`,
`NEXT_PUBLIC_SUPABASE_URL`, `VITE_`, `PUBLIC_` and `EXPO_PUBLIC_` forms, the
anon and publishable key names, `SUPABASE_SERVICE_ROLE_KEY`,
`SUPABASE_SERVICE_KEY` and `SUPABASE_SECRET_KEY`), replacing a value of the
same name from the manifest or your secrets. A name the branch has no key for
is removed from the service and `af up` says so. The other names a connection
string goes by (`POSTGRES_URL`, `POSTGRES_PRISMA_URL`,
`POSTGRES_URL_NON_POOLING`, `SUPABASE_DB_URL`, `DIRECT_URL`) are set to the
branch's, and `POSTGRES_HOST`, `POSTGRES_USER`, `POSTGRES_PASSWORD`,
`POSTGRES_DATABASE` and `SUPABASE_JWT_SECRET` are removed. If the keys cannot be read,
`af up` fails and nothing starts. The previous release a rolling deploy check
starts and the container a migration rehearsal runs in are given their own
branch's values the same way.

A service that reads one of the public names is built with the branch's value
as a build argument, so a Next.js or Vite bundle carries the branch's address.
A generated Node build declares the argument itself. A Dockerfile of your own
receives the ones it declares with `ARG`, and `af up` names any it does not.
Such a service gets one image per environment.

The egress sidecar is told which hosts are the branch's own. Those are allowed
with no rule. Every other host under `supabase.co` or `supabase.in` is refused,
whatever rule or default would have let it out, unless a rule names that host
exactly, and so is every host under `supabase.com`, where the connection
poolers every project shares live. A tunnel opened for one of these hosts is
closed unless its TLS handshake names the same host. This holds on the local
and the Kubernetes runtime. `af net explain`,
`af net policy`, the MCP egress tool and the change analysis apply the same
confinement and name the host of `database.project` as production, where they
used to print allow for a request the sidecar refuses.

`af init` writes no `*.supabase.co` or `*.supabase.in` rule when the database
is Supabase and says why, and fills in `database.project` from
`supabase/.temp/project-ref`, or from `project_id` in `supabase/config.toml`
when it is a twenty letter project reference. A manifest that already carries
the wildcard keeps working and is confined in the same way. With any other
database provider nothing changes, including the Supabase rule and its caution
when Supabase is only a service the application calls.

Not yet run against a real Supabase branch: the tests answer in the shape of
the Management API's published description and of one real project's key
listing.
