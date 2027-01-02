If `CLAUDE.md` or `PROGRESS.md` lie beside this file, read them first. A fresh clone has neither.

# A map of this repository

Antifailure runs a change against a temporary copy of an app, with masked production data,
before the change merges. The program is called `af`. A test checks every path and command below.

## The parts

| Path | What it is |
| --- | --- |
| `engine/` | The `af` program, in Go. [engine/PACKAGES.md](engine/PACKAGES.md) has one line for each package. |
| `engine/internal/cli/` | One file or more for each command. `engine/internal/cli/root.go` puts them together. |
| `engine/internal/env/` | Starts an environment, runs things in it, and removes it. |
| `engine/cmd/af-proxy/` | The network proxy inside an environment. |
| `runner/` | Drives a browser, terminal or app for a workflow, in TypeScript. |
| `schemas/` | File formats shared by Go and TypeScript. `schemas/manifest.v1.json` describes `antifailure.yaml`. |
| `web/apps/api/`, `web/packages/db/` | The service that manages teams and runs, and the database it uses. |
| `console/` | The web app where teams manage runs. Read `console/AGENTS.md` before you edit it. |
| `docs/src/content/docs/`, `www/` | The documentation pages, and the marketing site. |
| `ee/` | The enterprise edition, under its own license. Nothing outside `ee/` may import it. |
| `tools/` | The checks and generators. The comment at the top of each main.go says what it does. |
| `deploy/`, `infra/` | How we build, deploy and configure the hosted service. |
| `.changes/` | Old release notes, frozen, for the changelog page. `.ignore` keeps them and the largest generated files out of searches. |

## Ten common jobs
If the team shares a task list, claim a task first: see "Sharing tasks" in [CONTRIBUTING.md](CONTRIBUTING.md). Before editing, say who does what and what they should see. Start with a test that fails without the change.
Write for someone new: explain unfamiliar terms, show the actual result and say what you could not check.

### Add a check to `af ci`
**Expected result:** A developer sees which change failed the check and why. A safe change gets no warning.
- Put the logic in its own package under `engine/internal/`. `engine/internal/uiinspect/` is a small example.
- `engine/internal/cli/ci.go` runs it. `engine/internal/cli/gate.go` turns the result into findings.
- `engine/internal/report/policy.go:Policy` holds the level: fail, warn or ignore. A new level is also a setting, see below.
- Coding agents get the same findings from `engine/internal/mcp/tools_explore.go`, and the levels from
  `engine/internal/mcp/tools_analysis.go`. Change them too.
- A security check implements `engine/internal/security/security.go:Family`. Register it in `engine/internal/cli/ci.go`
  and choose which changed files start it in `engine/internal/change/rules.go`.
- A rule about SQL migrations goes in `engine/internal/insights/lint.go` and `engine/internal/insights/lintcatalog.yaml`.
  Then run `go run ./tools/lintgen` and `just lintcheck`.
- Prove it: `cd engine && go test ./internal/cli -run 'Gate|Finding'`

### Change the report
**Expected result:** A reviewer can tell what broke, what never ran and why, whether they read GitHub or the console.
- `engine/internal/report/report.go` holds the data and the result. `engine/internal/report/render.go` writes the Markdown.
- `engine/internal/report/readiness.go` decides the first line. `engine/internal/report/gaps.go` lists what was not checked.
- `engine/internal/cli/ci.go` fills it in.
- Two other places read or repeat it: `web/apps/api/src/github/render.ts` and `console/lib/reportblocks.ts`.
- Prove it: `cd engine && go test ./internal/report`, then `just test-web` and `just test-console`

### Add an error code
**Expected result:** Someone who hits the error can tell what went wrong and what to try next without looking up the code.
- Add the entry to `engine/internal/errors/catalog.yaml`. Its docs value must name a real page.
- Return the new constant from the code. A code that nothing returns fails the build.
- Generated: run `go run ./tools/errgen`, then `go run ./tools/docsembed`
- Prove it: `just errcheck` and `cd engine && go test ./internal/errors`

### Add a setting to `antifailure.yaml`
**Expected result:** A project owner can see what the setting does. Leaving it out keeps existing projects working.
- `schemas/manifest.v1.json` gets the property and its description. `engine/pkg/schema/manifest.go` gets the field.
- In `engine/internal/manifest/`: `engine/internal/manifest/manifest.go:knownKeys`, then the default in
  `engine/internal/manifest/normalize.go`, the rules in `engine/internal/manifest/validate.go`,
  and the printed form in `engine/internal/manifest/explain.go`.
- Update the count `engine/internal/manifest/schema_constraints_test.go:wantConstraints`, and
  `engine/internal/manifest/schema_constraints_test.go:loadTuning` if the example value it makes is not valid.
- Something must read the field. `just fieldsweep` fails when nothing does.
- Describe it in `docs/src/content/docs/reference/manifest.md`, which is written by hand.
- Generated: the schema copy in the engine, the schema page, the proxy sources and the embedded docs. Run `just generate`
- Prove it: `cd engine && go test ./internal/manifest ./pkg/schema`

### Change a console page
**Expected result:** A customer can find the page, finish the task and see what to do if it fails.
- Customer pages are in `console/app/(app)/`, one folder for each address. Operator pages are in `console/app/admin/`.
- Put logic in `console/lib/`, with its test beside it. Shared parts are in `console/components/`.
- The menus are `console/components/Shell.tsx:NAV` and `console/lib/admin-nav.ts`.
- The data comes from `web/apps/api/src/routers/index.ts`, or `web/apps/api/src/admin/` for operator pages.
- Prove it: `just test-console`, `npm --prefix console run typecheck` and `npm --prefix console run build`

### Add a database migration
**Expected result:** Existing records survive the update. Each team can still read its own records and no other team's.
- Add the next number in `web/packages/db/migrations/`. Numbers have no gaps. Never edit one that has merged.
- Describe the same table in `web/packages/db/src/schema.ts`. One that belongs to an organization is also listed in
  `web/packages/db/src/schema.ts:tenantScopedTables`, and `web/packages/db/test/harness.ts:seedTenant` gets a row for it.
- That table needs an org_id column, row-level security and a policy. Any other table is listed with a reason in
  `web/packages/db/test/tenancy.test.ts`.
- Our own masked copy of this database empties every text column that `masking.yaml` does not name.
- Something outside tests must write the table. `web/packages/db/test/writers.test.ts` checks that.
- Prove it with a Postgres from `just db`: `npm --prefix web test --workspace packages/db`

### Add or change a docs page
**Expected result:** A first-time reader can follow the example as written and compare their result with the one shown.
- Pages are Markdown in `docs/src/content/docs/`. The folder is the menu group.
- The header needs a title, a description and a sidebar order. No two pages in a folder share an order.
- Pages in the Reference and Self-hosting groups are also listed by hand in `docs/astro.config.mjs`.
- Links to other pages start with /docs/. New words go in `tools/docs/dictionary.txt`.
- Generated: run `go run ./tools/docsembed` after every edit. The program carries the pages.
- Prove it: `just sidebarcheck`, `just claimcheck`, `just docexamples`, `just prosecheck`, `just spell` and `just vale`

### Change which services an app can contact (egress rules)
**Expected result:** A developer can tell which services the app can contact. The preview and the running app agree.
- The default for a known service is in `engine/internal/detect/thirdparty.go:thirdParties`.
  Its canned answers are in `engine/internal/mockpack/packs/`.
- How rules decide is in `engine/internal/policy/policy.go`, and again in `web/packages/policy/src/index.ts`. Change both.
  Add a case to `engine/internal/policy/vectors_test.go`, which writes the answers both must give.
  A change to how a host matches also goes in `ee/engine/policyenforce/policyenforce.go`.
- What a rule may say is in `engine/internal/manifest/validate.go`. The proxy that applies it is `engine/cmd/af-proxy/`.
- Describe it in `docs/src/content/docs/concepts/egress.md`.
- Generated: `cd engine && go test ./internal/policy -update-vectors`, then `go run ./tools/proxysrc`
- Prove it: `cd engine && go test ./internal/policy ./internal/detect ./cmd/af-proxy` and `npm --prefix web test --workspace packages/policy`

### Give coding assistants a new command (an MCP tool)
**Expected result:** Someone using a coding assistant gets the same answer as someone running the command directly.
- Write it in `engine/internal/mcp/`, like `engine/internal/mcp/tools_cron.go`. Register it in `engine/internal/mcp/serve.go`.
- List it in `web/apps/api/src/admin/mcp.ts:MCP_TOOLS` and `docs/src/content/docs/reference/mcp.md`.
- The hosted server in `web/apps/api/src/mcp.ts` is a different one. The two may not share a tool name.
- An engine capability needs a tool and a command, or a reason in `tools/docs/surface-exemptions.tsv`.
- Prove it: `just paritycheck`, `cd engine && go test ./internal/mcp` and `cd web/apps/api && node --test test/admin-platform.test.ts`

### Let tests control a new kind of app (a runner driver)
**Expected result:** A tester can repeat a task and tell a missing app or device from a failure in the app.
- Write it in `runner/src/drivers/`. Set `runner/src/drivers/driver.ts:available`, and call it from `runner/src/main.ts`.
- Add the surface to `engine/pkg/schema/manifest.go:DriveableSurfaces`, then run `go run ./tools/proxysrc`
- A new kind also goes in `runner/src/live.ts:Surface`, `schemas/manifest.v1.json`, `engine/internal/manifest/validate.go`
  and `engine/internal/env/test.go`. The live view has its own lists in `engine/internal/live/render.go` and
  `console/lib/live.ts:Surface`. After the schema change, run `just generate`
- Prove it: `cd runner && node --test test/drivers.test.ts test/main.test.ts` and `cd engine && go test ./internal/manifest -run 'Surface|Registry'`
- `just test-runner` runs all of it. On a Mac, plain npm test in `runner/` opens real apps on your screen.

## Generated files

Never edit these by hand. `just generate` makes all of them and needs Node. The full list is `tools/gendrift/main.go:ledger`.

| File | Made by |
| --- | --- |
| `engine/internal/docs/pages.gen.go` | `go run ./tools/docsembed`, always last |
| `docs/src/content/docs/reference/cli.md` | `cd engine && go test ./internal/cli -run TestCommandReferenceMatchesTheCommandTree -update-reference` |
| `docs/src/content/docs/reference/schemas/` | `go run ./tools/schemadoc .` |
| `engine/internal/proxyimage/sources.gen.go` | `go run ./tools/proxysrc`, after a change to a file in `tools/proxysrc/main.go:sources` |
| `www/public/openapi.json` | `npm --prefix web run openapi --workspace apps/api` |
| `engine/PACKAGES.md` | `go run ./tools/repomap` |

## What fails a pull request

- `just gate` runs what blocks a merge. `just gate-full` adds the nightly checks, and some need Docker or a browser.
- A generated file that is out of date, or an install that does not match its lockfile.
- A commit message or description that credits an assistant or links to its session. `just attribution` finds them.
- An em dash, or a double hyphen used as punctuation, in prose. `just prosecheck` finds most of them.
- A check added to `.github/workflows/` without its recipe in `justfile`. `just gatecheck` compares them.

[CONTRIBUTING.md](CONTRIBUTING.md) has the setup, the pull request template and how to merge.
