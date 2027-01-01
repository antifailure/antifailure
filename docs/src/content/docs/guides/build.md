---
title: Building services
description: How Antifailure builds an image for each of your services, and what to do when a build fails.
sidebar:
  order: 1
---

Antifailure builds a container image for each service in `antifailure.yaml`. It uses your
Dockerfile if you have one. If not, it writes one for you from what it finds, such as
`package.json` or `go.mod`.

```yaml
services:
  - name: web
    kind: web
    command: npm start
    port: 3000
    migrate: npx prisma migrate deploy
    build:
      strategy: auto        # auto, dockerfile, or buildpack
      dockerfile: ./Dockerfile
      context: .
```

Antifailure uses your Dockerfile if there is one, and writes one if not. `dockerfile` and
`buildpack` do not change that today.

`af init` prints what it found and why. If it is wrong, correct `antifailure.yaml`:

```
web   node   package.json and pnpm-lock.yaml put this on Node 22 with pnpm.
```

`af up --only web` builds and starts one service and everything it depends on. Name several
with commas, or repeat the flag. `af up --rebuild` builds every image again.

## Applications without a Dockerfile

For Node, Antifailure reads the package scripts and lockfile. For Python it
looks for the project dependencies and web server. For Go it compiles the
main package. For Ruby it uses the `Gemfile` and the application command.

A PHP checkout with an `index.php` file at the root, a `composer.json` file and
the installed dependencies in `vendor/autoload.php` runs under Apache on
port 80. The image uses PHP 8.3. An application that needs extensions or
a separate document root needs its own Dockerfile.

## Release builds

If Compose refers to an image the repository publishes, `af init` can use
the Dockerfile and target that the publishing workflow names. Check the
file and stage in the summary. Without a publishing target the build
uses the final stage. Antifailure does not insert a frontend build into a
production Dockerfile. When a Makefile passes a numeric Go version
from `GO_VERSION` to the build, the draft can include that argument.

If a Compose command carries a password or a key, the draft leaves the whole
command out and says so. Add it back with the value in a variable.

## Published images

`strategy: image` runs an image from a registry and builds nothing. Use it for
something you do not make, such as a gateway or a mail catcher. Your own
application needs a build: the registry holds your last release, so a run would
test that release.

`af init` looks for this. When a compose file runs an image that this repository
publishes, the manifest builds the service from your code. If only the name
matches, `af init` asks.

A workflow needs something built from your code to pass. When the page it opens
runs a published image, and nothing behind that page is built here, its result
is `unverified`. A Dockerfile that copies nothing from your code counts as a
published image too.

When a published image runs beside your application, the report names it. If this
repository makes the image, or may make it, the report does not say ready to
merge, because a change to it was not checked. Build that service from your code
to fix it. If only the name or the owner matches and the image is not built from
this repository, set `external: true` under its `build`. An image whose name holds a variable with
no value counts as yours, so write the whole name. A mail catcher or a similar
tool needs nothing.

## When a build fails

```
AF-BLD-001 The build for service web failed after 34s.
  Next: Read the build log above. The first error line names the step that
  failed.
```

The full log is printed when a build fails.

### No strategy was found

```
AF-BLD-010 No way to build worker was found.
```

Nothing in the folder says what the service is. Point `build.context` at the right folder, or add
a `Dockerfile` and set `strategy: dockerfile`.

### The build has too many files

```
AF-BLD-003 The build context for web is over 2.0 GiB at data/dump.bin, above the
2.0 GiB limit.
AF-BLD-004 The build context for web has more than 200000 files. The limit was
reached at node_modules/.cache/x.
```

The limits are 2 GiB and 200,000 files. From 256 MiB, the build continues and names the largest
folder, because everything is sent on each build. Add a `.dockerignore`:

```
node_modules
dist
.next
coverage
*.log
```

### The migrate command is missing a program

A generated image has your language and your dependencies. It has no database tools such as
`psql`, Flyway or the Supabase CLI. The `migrate` command runs inside that image, so `af up`
stops with `AF-BLD-013` if it needs one. You can do one of these:

- Write a Dockerfile that installs the program.
- Set `build.strategy: image`, and `build.image` to an image that has it.
- Remove `migrate`, and use the tables in your [masked copy](/docs/concepts/goldens).

If your project lists the `supabase` package as a dependency, `supabase` commands work.

## How a generated image is built

**Commit a lockfile.** With one, the install is exact: `npm ci`, `pnpm install
--frozen-lockfile` or `yarn install --frozen-lockfile`. Without one, it runs `npm install` and
warns you, because the versions may differ from production.

Dependencies are installed before your source is copied, so a source change rebuilds quickly. Do
the same in your own Dockerfile.

### Workspaces

If a service's `path` is a package in a pnpm, yarn, npm or bun workspace, Antifailure copies the
whole repository, installs once at the root, and starts the service from its folder:

```
web   node   apps/web/package.json and the pnpm workspace at the root put this on Node 22, so the whole workspace installs from pnpm-lock.yaml and the service starts from apps/web.
```

| Workspace | Build command |
| --- | --- |
| `turbo.json` and `turbo` in the root `package.json` | `turbo run build --filter=<name>...` |
| pnpm | `pnpm --filter <name>... run build`, with the packages it depends on first |
| npm or yarn | the package's own `build` script |

A source change here installs dependencies again, so rebuilds are slower. A package with its own
lockfile is built alone.

### Files that are left out

A generated image never includes:

- `.git` and every `node_modules`
- `.env` and every file that starts with `.env.`, because they often hold production secrets

Files that end in `.example`, `.sample`, `.template` or `.defaults` are kept. To include another
file, add an exception to `.dockerignore`, such as `!.env.production`. **Only do this for a file
with no secrets.**

Set values the service needs in its `env`. See [secrets](/docs/guides/secrets). Antifailure still
reads `.env` on your machine for that. It also reads the names in it, so a public Supabase variable
such as `NEXT_PUBLIC_SUPABASE_URL` gets the environment's own value in the build.

Your own Dockerfile uses your `.dockerignore`. One exception is a Dockerfile
that copies and starts a missing Go program. If the root module has one
command and its name matches the missing file, Antifailure can build it
from source. If the program embeds web assets, Antifailure builds them
before compiling the program with the Go version in `go.mod`.

Some releases start `.dockerignore` with `*` and list only exceptions,
including the program itself. For that layout, the generated build adds
the Go sources it imports, the module files and the web build inputs.
A separate rule excluding a source file prevents this step.

Every build leaves out git worktrees inside your repository, and says so:

```
web: left 2 git worktrees out of the build, checked out inside this repository: .claude/worktrees/agent-1, .worktrees/fix-login
```

Submodules are kept.

## The Docker builder

Antifailure uses BuildKit when your Docker supports it, then Buildx, then Docker's older builder.
The log says when it falls back. Set `DOCKER_BUILDKIT=0` to use the older builder. An unchanged
service uses its existing image.

Related: [detection](/docs/concepts/detection), [the local runtime](/docs/guides/local-runtime).
