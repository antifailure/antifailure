If `CLAUDE.md` or `PROGRESS.md` lie beside this file, read them first. A fresh clone has neither.

# Antifailure

`af` tests changes on a temporary copy of the app with masked production data.

- `engine/`: Go CLI (`engine/internal/cli/`) and environments (`engine/internal/env/`). See [packages](engine/PACKAGES.md).
- `runner/`: TypeScript drivers for browsers, terminals and apps.
- `schemas/`: contracts shared across languages.
- `web/apps/api/` and `web/packages/db/`: control plane API and database.
- `console/`: web app. Read `console/AGENTS.md` before editing it.
- `docs/src/content/docs/` and `www/`: documentation and marketing site.
- `deploy/` and `infra/`: deployment and infrastructure.
- `ee/`: separately licensed. Nothing outside it may import it.
- `tools/`: checks and generators. `.changes/` is frozen release history.

## Making a change

Read only the relevant section of [TASKS.md](TASKS.md) for checks, reports, errors,
settings, console pages, migrations, docs, egress, MCP tools or runner drivers.
It lists the files to change, tests to run and generated files. Never edit generated
files by hand. Run `just generate` to refresh them.

Add a test that fails without your change. Run `just gate` before pushing.
Keep workflow checks in sync with `justfile` (`just gatecheck`).
Avoid em dashes and double hyphens as punctuation (`just prosecheck`).
Do not credit assistants or link sessions in commits or PRs (`just attribution`).

If the team uses the local task list, claim an open task before starting. See
Sharing tasks in [CONTRIBUTING.md](CONTRIBUTING.md).

See [CONTRIBUTING.md](CONTRIBUTING.md) for setup, sign-off and review.
