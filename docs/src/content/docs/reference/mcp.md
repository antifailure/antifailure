---
title: MCP server
description: The tools Antifailure gives your coding agent, how to connect them, and what they refuse to do.
sidebar:
  order: 8
---

`af mcp` lets your coding agent test its own changes. The agent can start an
environment, which is a temporary copy of your app, run tests in it and delete
it. It cannot turn off masking, open the network or lower your limits.

Your MCP client starts the server. You do not run it yourself. If you run it in
a terminal, it waits for a client and prints nothing.

## Connecting a local client

`af mcp` is a local STDIO server. Your client starts it, talks to it over
standard input and output, and stops it. One server works on one checkout, so
start it in that checkout or pass the path with `-C`.

A client that starts servers from the current workspace can use one entry for
every project. A client with a fixed start directory needs one entry per
checkout.

### Claude Code, Codex CLI and Gemini CLI

Run the matching command in the checkout you want to use:

```sh
claude mcp add antifailure -- af mcp
codex mcp add antifailure -- af mcp
gemini mcp add antifailure af mcp
```

[Claude Code](https://code.claude.com/docs/en/mcp) uses local scope by default.
Project scope writes `.mcp.json` in the repository, so your team can share the
entry:

```sh
claude mcp add --scope project antifailure -- af mcp
```

[Codex](https://developers.openai.com/codex/mcp) writes to
`~/.codex/config.toml`. To set a working directory for one project, put this in
`.codex/config.toml` in a trusted project:

```toml
[mcp_servers.antifailure]
command = "af"
args = ["mcp"]
cwd = "/absolute/path/to/your/project"
```

The ChatGPT desktop app, Codex CLI and the Codex IDE extension share that
configuration on the same Codex host, so the desktop app can also start this
server. ChatGPT in a browser does not read this file.

[Gemini CLI](https://geminicli.com/docs/tools/mcp-server/) writes to
`.gemini/settings.json` in the project by default. Its STDIO entries also accept
a `cwd` field.

### Cursor, Windsurf, Claude Desktop and Cline

These clients use an `mcpServers` object. Put the entry in the file for your
client:

| Client | Configuration location |
| --- | --- |
| [Cursor](https://prod.cursor.com/docs/mcp) | `.cursor/mcp.json` in the project, or `~/.cursor/mcp.json` globally |
| [Windsurf](https://docs.windsurf.com/windsurf/cascade/mcp) | `~/.codeium/windsurf/mcp_config.json` |
| [Claude Desktop](https://py.sdk.modelcontextprotocol.io/get-started/real-host/#claude-desktop) | `~/Library/Application Support/Claude/claude_desktop_config.json` on macOS, or `%APPDATA%\Claude\claude_desktop_config.json` on Windows |
| [Cline](https://docs.cline.bot/mcp/mcp-overview) | MCP Servers, then Configure in the IDE, or `~/.cline/mcp.json` for Cline CLI |

```json
{
  "mcpServers": {
    "antifailure": {
      "command": "af",
      "args": ["-C", "/absolute/path/to/your/project", "mcp"]
    }
  }
}
```

### VS Code

[VS Code](https://code.visualstudio.com/docs/agent-customization/mcp-servers)
uses `servers` in `.vscode/mcp.json`. It fills in the workspace folder, so you
can commit this file:

```json
{
  "servers": {
    "antifailure": {
      "type": "stdio",
      "command": "af",
      "args": ["mcp"],
      "cwd": "${workspaceFolder}"
    }
  }
}
```

### Continue

[Continue](https://docs.continue.dev/customize/deep-dives/mcp) uses a list in
`config.yaml`. It also accepts JSON files in `.continue/mcpServers`. The YAML
entry is:

```yaml
mcpServers:
  - name: antifailure
    command: af
    args:
      - -C
      - /absolute/path/to/your/project
      - mcp
```

### JetBrains AI Assistant

In [JetBrains AI Assistant](https://www.jetbrains.com/help/ai-assistant/mcp.html),
open Settings, Tools, AI Assistant, then Model Context Protocol. Add this JSON
and set the Working directory field to your checkout:

```json
{
  "mcpServers": {
    "antifailure": {
      "command": "af",
      "args": ["mcp"]
    }
  }
}
```

### Zed

[Zed](https://zed.dev/docs/ai/mcp) calls these context servers. Its `command` is
a string, with `args` and `env` beside it:

```json
{
  "context_servers": {
    "antifailure": {
      "command": "af",
      "args": ["-C", "/absolute/path/to/your/project", "mcp"],
      "env": {}
    }
  }
}
```

### The two settings people get wrong

**The checkout.** Set the client's `cwd` or Working directory if it has one.
Otherwise pass `-C` with an absolute path. Without either, the server uses the
directory the client started it in, and the error says that `antifailure.yaml`
is missing.

**The `PATH`.** On macOS, an app started from the Dock or Finder does not get
your shell's `PATH`, so it may not find `af`. Use the absolute path to `af`.
Run `command -v af` to print it.

### Proving it connected

Look in your client's log or its list of servers. In Claude Code, `/mcp` lists
the servers and their state. A connected server shows the eight tools under
[The tools you see first](#the-tools-you-see-first).

The server also starts in a repository with no `antifailure.yaml`. The agent can
then call `set_up_project` to write one. Every tool that needs a project answers
`NOT_SET_UP` until the file is there. You do not have to restart the server.

## Connecting to the control plane

The control plane is the server behind the Antifailure console. It has its own
MCP server at `/mcp` on its public address, over authenticated Streamable HTTP.
It reads recorded projects and runs, and it can request work with the same
permissions as the console. It does not read a checkout on your laptop.

Use an MCP client that supports Streamable HTTP and OAuth with PKCE. Add the URL
from the MCP management page, then sign in when the browser opens. Check the
organization, the client name, the callback address and the permissions, then
choose **Approve**. You do not copy an API key. If you decline, nothing is
created.

There are two permissions. `mcp:read` reads projects and recorded activity.
`mcp:write` requests environments, workflow runs and cleanup. Neither gives more
than your role in the organization. A viewer who approves write access still
cannot start an environment.

A credential expires after ninety days. It also stops working when it is revoked
or you leave the organization. Operators can revoke it on the MCP management
page, and a tenant administrator can revoke it in the CLI token directory. Then
connect again from your client.

| Hosted tool | What it does |
| --- | --- |
| `list_projects` | Lists the repositories connected to your organization. |
| `list_environments` | Lists recorded environments, one page at a time. |
| `list_runs` | Lists recorded runs, newest first, one page at a time. |
| `get_run` | Reads one recorded run's details by UUID. It does not return the evidence a local run has. |
| `inspect_recorded_egress` | Counts reported outside calls by host and mode. Missing events do not prove that nothing got out. |
| `start_environment` | Asks your repository's workflow to start an environment, within your permissions and spending limits. |
| `run_workflows` | Asks your repository's workflow to run the workflows in `antifailure.yaml`. |
| `stop_environment` | Asks for cleanup. The environment is gone only when the runtime confirms it. |

Use the project and environment ids the tools return. A request is not a
finished run, and a run with no results is not a pass. The hosted tools cannot
change the database URL, weaken masking or open the network.

If `/mcp` returns `404`, your installation does not include the hosted server.
The original v1.1.1 release has the local server only. Update the control plane
first.

The rest of this page is about the **local tools**. Their `project_id`, results
and saved runs do not apply to the hosted tools.

Both servers have a tool named `start_environment`. The hosted one sends a
request to your repository's workflow and returns before anything runs. The
local one builds the environment for the checked out branch on this machine. If
you connect to both servers, check which one a tool came from. The other names
differ: `get_run` is hosted and `get_rehearsal_run` is local, for example.

## The division of authority

The agent chooses what to test. Your project decides how safely it runs.

No tool has an argument that can:

- turn off masking or open the network
- lower a limit or skip the migration test
- choose a database, a base URL or another branch's environment
- mark a route as safe
- choose which runner program to start

Unknown arguments are refused. Every tool works on the branch checked out where
the server started. In a CI job that can be
[the name of a pull request](/docs/concepts/journal#when-two-checkouts-share-a-name). `teardown_environment` takes a `branch`, but only to confirm
that one, and any other name is refused.

In a pull request job for a fork that `github.fork_policy` does not allow, every
tool that works with an environment, or with your model key, is refused with
`AF-GH-003`, as `af up` is.

Limits come from `antifailure.yaml`. Results use the same rules as `af ci`, so a
tool call and a pull request check agree.

## Verdicts

| Verdict | Means |
| --- | --- |
| `PASS` | The test finished and found nothing that should stop a merge. |
| `FAIL` | The test finished and found something that should stop a merge. |
| `INCONCLUSIVE` | The test did not finish, could not be judged, or was cancelled. |

`INCONCLUSIVE` means the test did not finish, so it says nothing about your
change. Never treat it as a pass. You get it when something the test needs is
missing, when a run is cancelled, or when the server restarts during a run.

Each result also has `native_verdict`, which gives more detail: `pass`, `fail`,
`warn`, `flaky`, `blocked` or `unverified`.

## Which code was tested

You can edit the code and call the same tool again. A tool that tests your app
first compares the running environment with the code on disk, as `check_change`
does. It rebuilds the services that changed and keeps the database. When nothing
changed, everything keeps running. No tool starts an environment for this. If
none is up, call `start_environment`.

These tools do it: `run_browser_workflows`, `explore_for_friction`,
`run_load_test`, `run_sql_workload`, `inject_declared_faults`,
`check_data_invariants`, `inspect_egress_firewall`, `send_webhook_event` and
`fire_scheduled_route`.

`copy` in the result says what happened:

| Field | Means |
| --- | --- |
| `rebuilt` | The services this call replaced. Empty when nothing changed. |
| `code` | `current`, `older` or `unknown`, compared with the code on disk when the tool ended. |
| `note` | Why, and what to do next. |

A `PASS` is only given for `current`. If you edit the code while a tool runs, a
`PASS` becomes `INCONCLUSIVE` and a `FAIL` stays. If something else replaced the
services during the run, the result is `INCONCLUSIVE`. If the new code does not
build or start, nothing is tested and the error says why.

The server reads `antifailure.yaml` once, when it starts. After a change to that
file these tools test nothing until you restart the server. `check_change` reads
the file again each time.

`describe_environment`, `inspect_environments`, `read_service_logs`,
`read_captured_messages` and `assess_environment_fidelity` rebuild nothing. They
have the same `copy` field, and say when the environment is older than the code.
They do not see a change to a setting.

A migration that already ran is not run again when you edit it. Start with a new
database to test the edit: `af up --fresh`.

## The tools you see first

A client gets eight tools when it connects. They are about 3,000 tokens.

| Tool | What it does |
| --- | --- |
| `set_up_project` | Writes `antifailure.yaml` for a repository that has none. |
| `check_change` | Checks the change on this branch, from start to end. |
| `get_rehearsal_run` | Reads the result of a run. |
| `cancel_rehearsal_run` | Stops a run. |
| `explain_error` | Explains an `AF-` code and says what to do. |
| `search_documentation` | Searches these pages. |
| `read_documentation_page` | Reads one page, or one section of it. |
| `find_tools` | Finds a specialist tool and adds it to the list. |

Every other tool on this page is a specialist. An agent opens one with
`find_tools`. A client, a script or a saved prompt that calls a specialist by its
name without opening it still gets an answer.

### `check_change`

Runs everything `af test` runs for the change on this branch, and returns a
`run_id` at once. Poll `get_rehearsal_run` with it. The finished run has:

- `detail.may_merge`: `yes`, `no` or `could_not_tell`.
- `findings`: what is wrong, where, and how to fix it. The worst is first.
- `detail.not_checked`: checks that were meant to run and have no answer. When
  this list has an entry, `may_merge` is never `yes`.
- `detail.next`: what to do next.
- `detail.no_production_data`: `true` when `antifailure.yaml` names no production
  database, so the migrations built an empty one. The summary says so too.

Every sentence in the result comes from Antifailure. The result gives rule names,
numbers, and the names and places it could check. It leaves out error messages,
command output and page text, because the change can write those. `af test` prints
them in your terminal.

A workflow that passed only sometimes gives `could_not_tell`. The pull request
comment can still say "Ready to merge" for the same run.

The tool takes no base commit and no list of checks to skip. It starts a copy of
your application if none is running, and leaves it running.
`detail.copy_left_running` says so. `teardown_environment` or `af down` removes it.

If this build cannot check a whole change, the answer is `UNSUPPORTED` and says
NOT AVAILABLE. It is never a pass.

### `set_up_project`

Reads the repository and writes the same `antifailure.yaml` that `af init` writes.
On a checkout with a github.com remote it also writes
`.github/workflows/antifailure.yml` if there is none. It adds `.antifailure/` to
`.gitignore`. The answer lists every file it wrote and names what it guessed.
`not_added_as_services` names the programs it found and did not add, with the
reason. If one of them is part of your app, add it under `services`.

It never replaces an `antifailure.yaml`, runs code from the repository, connects
to a database or returns the value of a variable. It does not write
`masking.yaml`, because that needs your production database. Run `af mask init` for
that.

Some repositories raise a question that has no safe default. The tool then writes
nothing, answers `NEEDS_ANSWER`, and takes the answer in `answers` on the next
call. It takes answers only to questions that it asked.

### `find_tools`

Takes a plain question, such as "read the email the application sent", and adds
at most five matching tools to the client's list. Without a question it names
every specialist.

It only opens tools. It cannot run one. A tool that deletes something always
reaches your client under its own name with `destructiveHint` set, so your client
can ask you first.

The server announces the change with `notifications/tools/list_changed`. Clients
treat it differently:

| Client | What it does | How we know |
| --- | --- | --- |
| Claude Code | Reads the list again at once. | Tested with 2.1.356. [Documented](https://code.claude.com/docs/en/mcp#dynamic-tool-updates). |
| Codex | Does not read the list again, unless you turn on its `mcp_tool_list_changed` feature. The server therefore gives Codex every tool at first. | Tested with 0.169.0. |
| Cursor CLI | Does not read the list again. The server therefore gives it every tool at first. | Tested with 2026.12.23. |
| Cursor app | Reads the list again. | Read in the code of 3.33.23, not tested. |

Codex and the Cursor CLI show more tools than other clients because they would
never see the ones that `find_tools` opens. Codex loads tool definitions on demand,
so the full list does not fill its context.

If your client never shows an opened tool, start the server with every tool in
the list:

```sh
af mcp --tools all
```

## The specialist tools

A tool that takes minutes returns a `run_id` at once. Your agent then calls
`get_rehearsal_run` until the run has finished.

### `rehearse_migration_safety`

Runs this branch's pending migrations on a temporary copy of masked production
data. It reports slow statements, tables Postgres rewrote, and which locks were
held and for how long. It also reports lint warnings based on production's table
sizes. It returns a `run_id`.

`repository_file` records which migration the run is about. It does not choose
what runs. Every pending migration is tested, in order. The result says how many
were read and in which folder.

The server reads `antifailure.yaml` once, when it starts. If the file has changed
since, the result is `INCONCLUSIVE`, or `FAIL` when a fault was found. Restart the
server, then run it again.

### `inspect_egress_firewall`

Reports which outside hosts the environment may reach, which it did reach, and
whether the network rules held. Only calls made by the code that runs now count.
Right after a rebuild the result is `INCONCLUSIVE`, until the new code has been
used.

For each call under a `sandbox` rule, it says whether your app's own key was
swapped for a sandbox key. If you did not set a sandbox key, your app's own key
is sent out. That is counted as `sandbox_credential_not_substituted` and always
fails. No setting turns it off.

Pass requests in `probe` to learn what the rules would do with them. Nothing is
sent, and no environment is needed.

If the log cannot be read, the result is `INCONCLUSIVE` and the counts are left
out.

### `start_environment` and `teardown_environment`

`start_environment` builds your services, makes a database from the masked copy
of production, applies the network rules and starts everything. It returns a
`run_id`. It creates real resources that cost disk and money until you delete
them. If the network proxy did not start, the result is `INCONCLUSIVE`.

The result has `phases`, which shows how long each step took. Each entry has a
`phase` name, its `start`, its `seconds`, whether it `failed` and a short
`detail`. `af up` prints the same table.

`teardown_environment` **deletes** that environment and everything it created.
This cannot be undone. It needs `branch`, which must be the checked out one. If
one thing cannot be deleted, it still tries the rest and lists what is left. The
run is then a `FAIL`, unless `policy.cleanup` sets another level.

There is no argument for `--rebuild`.

### `describe_environment` and `read_service_logs`

Both answer at once and change nothing.

`describe_environment` reports whether an environment is running for this
branch, which services passed their health check, and the app's URL. It also
says whether the network rules are applied, and gives the branch name that
`teardown_environment` needs. A service that is running but never became healthy
is a `FAIL`. If it cannot tell, it says unobserved, which does not mean that
nothing is running.

`read_service_logs` returns recent log lines, with known secrets removed. It
gives no pass or fail. A log that could not be read is reported differently from
an empty one.

### `run_load_test`

Sends production-like traffic to the environment. It reports response times, the
error rate and which routes crossed `load.thresholds`. Choose the traffic with
`profile`:

| `profile` | What it sends |
| --- | --- |
| `smoke` | The default. A 10 second burst of a few requests, to check that the app answers. A longer duration in `antifailure.yaml` does not make it longer. |
| `mix` | The full mix of routes for 60 seconds by default, at the rate `scale` sets. Unless you set `load.scale`, that is 0.05 of production's rate. When no page is listed under `load.safe_routes` and there is no traffic data, only the start page is opened and the result is inconclusive. When no limit on speed was checked, the result says so and names the slowest page. |
| `scenarios` | The ordered requests declared in `antifailure.yaml`, with their checks. |
| `compare` | The mix, sent to your branch and to its base branch in turns. |

`duration_seconds`, `scale`, `concurrency` and `seed` are optional and have
limits. If you leave out the duration or the scale, `load.duration` and
`load.scale` decide.

A route is sent only if `load.safe_routes` lists it. The refused routes are
always in the result. If nothing was sent, or a `p95_increase` limit had no
baseline to compare with, the result is `INCONCLUSIVE`.

`compare` says whether your change made a route slower. It is the same as
`af load compare`, and it needs `load.comparison` in `antifailure.yaml`. It
starts a second environment from the base branch and deletes it at the end. The
result is a `FAIL` only when a route crossed a limit in
`load.comparison.thresholds`. When a difference is too close to say, or no limit
is set, it is `INCONCLUSIVE`.

### `run_sql_workload`

Runs many clients at once against the branch's database, each sending whole SQL
transactions. It is the same as `af load sql`. Use it for a change to an index,
a lock, a database setting or a query. Use `run_load_test` to test your app.

It reports transactions per second, response times, deadlocks, serialization
failures, retries and rows touched. It also reports lock waits, with the
statement that waited and the one that blocked it.

The statements come from `load.sql`, or from `pg_stat_statements`, which records
the queries that ran in this environment. Recorded queries have no values, so it
generates values of the right type. It refuses writes unless `antifailure.yaml`
allows them. Statements it did not run are listed with the reason.

`concurrency`, `duration_seconds`, `transactions_per_client`, `think_time_ms`,
`seed`, `transaction_names` and `compare` are optional. If you leave one out,
`load.sql` decides.

Setting `compare` to `true` runs the same SQL workload against this branch and
its base branch in turns, matching `af load compare --sql`. It starts what is not
running and deletes the base branch's app copy at the end. It requires
`load.comparison` in `antifailure.yaml` and cannot be combined with
`transaction_names`.

Each result says how many transactions were open at the same moment. If that
could not be sampled, it says so and does not report zero.

The result is `INCONCLUSIVE` when no transaction was committed, when a
`mean_increase` limit had no baseline, or when there is no `load.sql` block. A
crossed `load.sql.thresholds` limit always fails, whatever
`policy.load_regression` says.

### `inject_declared_faults`

Breaks the environment on purpose and reports how it recovered. It is the same
as `af chaos`. It returns a `run_id`.

It causes the failures listed under `chaos` in `antifailure.yaml`, one at a
time, and undoes each before the next. The failures are real: a process is
killed with `SIGKILL`, a container is stopped, frozen or cut off from the
network, or a data directory becomes read-only. They only reach containers this
environment created, and never the network proxy.

When a failure hits the database, writers keep committing. Afterwards every
confirmed commit must still be there, and no unknown row may appear.

The only arguments are `project_id`, `idempotency_key` and `hypothesis`. An
agent cannot choose, weaken or skip a failure.

The result has two answers. **`held`** means nothing was found wrong.
**`verified`** means the run checked what it set out to check. A run that is held
but not verified has **not** passed, and it is `INCONCLUSIVE`. A failure that
changed nothing is refused. A failure that could not be undone is reported,
because the environment is still broken.

The result is also `INCONCLUSIVE` when `chaos` is missing, off or empty, or when
the runtime is not the local one.

Your own invariants run before and after a database failure. Only one that held
before and fails after counts against the change, and it has
`attributable_to_the_fault` set to true. The failing rows are not returned. A
person can see them with `af chaos -o json`.

The outage time is the **longest single** outage. Lost commits are added up
across all failures.

### `run_browser_workflows`

Runs the workflows in `antifailure.yaml` in a real browser, and the
[terminal ones](/docs/guides/terminal) in a real terminal. It then runs your
invariants on the data they left. It returns a `run_id`.

A workflow that is blocked or unverified says nothing about your app and does
not count against it. If no workflow got a result, `policy.workflows_unverified`
decides the level.

The rows behind a failed invariant are **not** returned, only their count. A
person can see them with `af invariants`.

`requests_the_page_could_not_make` counts the requests the browser could not
complete, usually because the network rules blocked them.
`first_request_not_made` shows the first one. Check these even when a workflow
passed, because the page may have loaded only in part.

The result has `phases`, as `start_environment` does.

### `explore_for_friction`

Gives agents the goals listed under `explore`, with no steps, and reports what
made them hard. Examples are a control that did nothing, a dead end, a slow page
or a goal they never reached. It returns a `run_id`.

It never blocks a merge. If some goals got no result from the browser, the run
is `INCONCLUSIVE`. The goals are in `antifailure.yaml`, and an agent cannot write
one from a call. `goals` chooses some of them, and `seed` repeats an earlier run.

`persona`, `start_path`, `viewport`, `budget` and `focus` change a goal for one
run. They work like the
[`af explore` flags](/docs/concepts/exploration#pointing-an-exploration-somewhere-else)
of the same names. A wrong value is refused, and the error names the argument.
The result says which `persona`, `start_path` and `viewport` were used.

### `assess_environment_fidelity`

Reports how much of the environment is the real thing and how much is a
stand-in, part by part. It answers at once and changes nothing.

It covers six areas. Read the one your change depends on, because the overall
score hides it. For a migration, that is the database. Anything that could not
be measured is listed and left out of the score.

The result comes from `fidelity.require`. A project that requires nothing cannot
fail here, so its `PASS` proves little. The summary says so.

### `explain_error`

Looks up an Antifailure error. Give it a code such as `AF-DB-006`, the full error
text or an exit code. It returns the meaning, the next step, whether a retry
could work and the documentation page.

It needs no environment. An unknown code is reported as unknown. The text you
pass is not returned.

### `search_documentation`, `list_documentation` and `read_documentation_page`

These give your agent this documentation in small pieces. The pages are built
into `af`, so they match your version and need no network.

- **`search_documentation`** returns the few lines that answer a question. Each
  match has a page path, a heading and an anchor. It stays within `max_chars`
  and `max_results`.
- **`list_documentation`** lists every page. Pass `section` for one section's
  pages with a description of each, or `path` for one page's headings.
- **`read_documentation_page`** reads one page. Pass `section` with an anchor to
  read only that part. A page longer than `max_chars` is cut at the end of a
  line, and the response lists the anchors that are left.

Each response says what it left out. An unknown path is refused, with the closest
paths.

### `explain_effective_configuration`

Shows the settings this project runs with, including every default. Use `section`
to see only services, database, egress, checks, policy, personas, invariants or
workflows.

It never returns a secret. It shows variable names and where each value would
come from. It also leaves out the text of `migrate` and `seed` commands,
invariant SQL and descriptions and `oracle` request bodies, and says which it left out.

### `plan_checks_for_change`

Lists which checks cover a diff, and what nothing will test. Call it first,
because it only reads git and starts nothing.

Look for a check that is `selected` but not `available`. It means your change
touched something that nothing will test. A file it does not recognize selects
every check, and the result sets `everything_selected`.

It gives no pass or fail, and never says a change is safe.

### `read_security_findings`

Returns what the security checks found for the commit you have checked out,
grouped by family. It names the run, its commit, its time, the families that
looked and the ones that did not. You can filter by family, level and location.

| Verdict | Meaning |
| --- | --- |
| `FAIL` | A check found a problem at level `fail`. |
| `INCONCLUSIVE` | Nothing at level `fail`, but some families did not look, or files differ from the commit. |
| `PASS` | Every family you asked about looked at this commit and found nothing at level `fail`. |
| `NOT CHECKED` | No run looked at this commit. This is not a pass. |

With a `run_id` of an earlier commit you still get the findings of that run. The
result names the commit they are about and is never a `PASS`. The same is true
when git cannot say which commit is checked out.

When files differ from the commit, the result names up to five of them. Commit
or remove what `git status` lists, then run the check again.

When `antifailure.yaml` sets a rule to `ignore`, its findings are counted under
`turned_off` and do not change the verdict.

Today `rehearse_migration_safety` is the only tool whose runs do a security
check, and it covers the `db_security` family. The other families run in
`af ci`. Read its report in the terminal, because this tool cannot see it.

It never returns the request body, the response or the database row. To fix a
finding, change the code, commit it, run the check again and read the findings
again.

### `check_data_invariants`

Checks that the data is still correct. An invariant is a SQL query that must
return no rows, such as orders with no customer. It catches a flow that looks
fine on screen and saves bad data.

Each query runs in a `READ ONLY` transaction, so it cannot write. The result says
which invariant failed and how many rows came back, or a lower bound.
It shows up to 60 results, with broken rules first, then unanswered rules,
then those that held. It says how many results it left out.
Run `af invariants` locally against the running environment to see the rows,
column names and database messages.

If this call rebuilt a service, the new code has written no data yet, so a pass
becomes `INCONCLUSIVE`. Call `run_browser_workflows`, then ask again.

A project with no invariants gets `INCONCLUSIVE`, because nothing was checked.

### `compare_with_previous_release`

Runs your change next to the version it replaces and reports every difference.
It starts a second environment from the old version, on the same masked data. It
sends both the same requests, then compares the responses and the databases. It
takes many minutes and returns a `run_id`.

A field or row your change no longer returns is critical. An extra field is
minor. `oracle.fail_on` decides which level fails. If it is none, the summary
says that nothing was judged.

The two values that differ are not returned, and neither is a row's primary key.
The second environment is always deleted.

### Agent incident replay

These tools work on recorded failures of your own AI agent.

`inspect_agent_incident` shows what a recording holds and what is missing. It
takes `incident_id` and an optional `cursor`, and returns up to 50 recorded calls
per page. It does not return their content. A person can read that with
`af incident inspect`.

`replay_agent_incident` repeats a saved failure, then checks whether your version
fixes it. It takes `scenario_id`, `candidate` and an optional `idempotency_key`,
and returns a `run_id`. The saved test case decides what counts as fixed. Both
environments must be deleted before it can pass.

`recover_agent_replay` deletes the environments of an interrupted replay. It
takes `attempt_id`. It refuses a replay that is still running. The result of that
replay stays inconclusive.

See [agent replay](/docs/guides/agent-replay) for what it supports and how long
data is kept.

### `inspect_data_masking`

Shows how personal data is masked, without changing any data. Choose with
`question`:

| `question` | What it answers |
| --- | --- |
| `plan` | What masking would do to each column. It lists columns without a rule and counts how many would be copied unchanged. |
| `sample` | Whether the rules change a few real rows. It fails when a sampled column kept its value. |
| `verify` | Whether anything in the data still looks real. A column it could not read makes the result `INCONCLUSIVE`. |
| `cross_store` | Whether one person gets the same fake identity in every database you declare. |

`cross_store` reads table definitions and no rows, so it is safe to use on
production. It is `INCONCLUSIVE` when it cannot read two databases, or when they
share no identifier.

**No value is ever returned.** You get the column, the rule, whether the value
changed, its length before and after, and which kind of personal data was still
found.

### `apply_data_masking`

**This cannot be undone.** It overwrites the data in this environment with masked
values. It does not change production. It refuses a branch made from an
already masked copy. Use `inspect_data_masking` to try rules and
`af golden refresh` to make a fresh copy.

It needs `acknowledge_irreversible`, which has exactly one accepted value. If the
plan has unresolved problems, the call is refused and nothing is written. It
returns a `run_id`, and the result has counts and no values.

A finished run does not prove the data is safe. Call `inspect_data_masking` with
`verify` to check.

### `check_prerequisites`

Checks whether this machine can run Antifailure. It runs the same checks as
`af doctor` and `af runner check`, and each failed check says how to fix it.

`ready` means every needed check passed. `blocked` means one failed.
`undetermined` means one could not be checked, so do not treat it as ready.
Anything it could not look at is listed under `not_checked`.

Only failed checks are listed under `blocking`. A check with the result `skip`
does not apply to this machine and needs no action.

### `inspect_environments`

Shows the services of this branch, every environment on this machine, or the
control plane's record of one. For the first two it reads the containers that
exist now.

The list for the machine says which project each environment belongs to.

### `remove_expired_environments` and `remove_old_goldens`

These two DELETE things. The first call only lists what would be deleted and
changes nothing. To delete, call again and pass back the list in `confirm_with`,
naming each one. If the list has changed since, the call is refused. There is no
wildcard and no force option.

`remove_expired_environments` only deletes environments past their own lifetime.
It skips one that a command is using, and one with no recorded lifetime.
`remove_old_goldens` only deletes this project's masked copies. It never deletes
the newest verified one, or one that an environment is using.

To keep an environment, call `extend_environment_lifetime`. The limit is
`runtime.max_ttl`, counted from when the environment was created. If you ask for
more, you get the maximum.

These two tools, `teardown_environment` and `apply_data_masking` set
`destructiveHint: true`, so your client can ask you first.

### `inspect_goldens` and `prepare_golden`

These tools manage the masked copies of your production database.

`inspect_goldens` lists the ones this project can use. One that failed the
personal data scan, or that belongs to another project, is listed but cannot be
used.

`prepare_golden` gets or checks one, and returns a `run_id`. `pull` downloads a
published one and scans it here. `refresh` reads production, masks the data and
publishes a new one. It needs the production credential. `verify` scans an
existing one again. The scan can never be skipped, and a copy that fails it is
never published.

Real values the scan finds are never in the result.

### `read_captured_messages`, `list_webhook_events` and `send_webhook_event`

`read_captured_messages` reads the email and messages your app tried to send.
They are saved and never delivered. The link and the code are pulled out, so an
agent can finish a sign-up or a magic link.

Set `wait_seconds` to wait for a message. It looks at messages that already
arrived first. If none arrives, it returns `found: false`, which is not an error.

`send_webhook_event` sends your app one webhook, signed the way the provider
signs it. Your app handles it, so it can create, change or cancel records in the
environment. The server signs with the secret your app reads, so no argument
carries one. Get the exact name from `list_webhook_events`, because an unknown
name is refused.

`fields` sets values on the event. A value that is valid JSON is sent as JSON.
`event_id` is special: it sets the provider's event id. Send the same one twice
to test a retry. The result includes your app's response, cut to a limit.

### `list_scheduled_routes` and `fire_scheduled_route`

`list_scheduled_routes` lists the routes your hosting platform calls on a
schedule, such as the crons in `vercel.json`. It says why if one cannot be
called.

`fire_scheduled_route` calls one now, with the method, path and bearer header
your platform would send. The job really runs. The secret in the header is made
for the environment and is never your production secret.

Any 2xx passes. `expect_status` requires one exact status, and `expect_body`
requires text near the start of the response. A refusal such as a 401 is a
finding in the result. See
[scheduled routes](/docs/guides/webhooks#scheduled-routes).

### `describe_model_key`, `verify_model_key` and `describe_control_plane_account`

`describe_model_key` reports which AI model and key the browser agents would use,
and whether a monthly spending limit applies. Having no key is not a failure. The
agents then follow fixed rules.

`verify_model_key` checks the key with one real request for a single token. It
spends money: a fraction of a cent, billed to the owner of the key. It also
counts toward that account's rate limits. It tells you what is wrong, such as a
rejected key, an empty balance or an unknown model.

`describe_control_plane_account` reports who this machine is signed in as and
what it may do. It asks the control plane, so the answer is current.

### `review_change` and `upgrade`

`review_change` has an AI model review your diff and returns the bugs it found in
the lines you added. It needs no environment. With no model key it is skipped,
which does not mean the code is clean. Its `notes` name the files that were not
read, in the words of the `af ci` report. When `af ci` would not call the change
ready because of one, `reviewed` is `false`, and the findings are still there.

`upgrade` updates `af` and its runner to the newest community release, after
checking the SHA256 checksum. Set `check` to only compare versions. The server
keeps running the old version until you restart it.

### `get_rehearsal_run` and `cancel_rehearsal_run`

`get_rehearsal_run` returns a run's status and, when it has finished, its result.
Without a `run_id` it returns the last finished check of this branch, also one that
you ran with `af test`. It says whether the code has changed since. If it has, the
result is never a `PASS`.
Evidence comes in pages. Pass `next_cursor` from one response as
`evidence_cursor` to get the next.

`cancel_rehearsal_run` asks a run to stop. It stops at the next safe point and
deletes the environment it created. A cancelled run is `INCONCLUSIVE`.

Teardown can take minutes. Until the run settles, `get_rehearsal_run` reports
`cancel_requested: true` and its summary says a stop was requested, so a caller
can tell a cancel that arrived from one that was lost, and has no reason to
cancel again. The run then settles as `cancelled`, unless it finished first, in
which case it keeps the verdict it reached. A run nobody asked to stop has no
`cancel_requested` field.

The optional `reason` is written once to this server's own log, on standard
error, as one line with the run id. It is flattened to one line, scrubbed of
anything credential shaped and cut at 200 bytes. No tool returns it, so a
reason never reaches another caller's context.

## Credentials never pass through this server

No tool reads, returns, stores or removes a credential. There is no tool for
`af secret`, `af token`, `af login`, `af logout`, `af provider set`,
`af provider rm`, `af model set` or `af model rm`. You run those yourself. A
result can show a key's fingerprint, its last four characters or a token's
prefix.

There is also no tool for `af provider budget`, so an agent cannot raise its own
spending limit. There is none for `af support bundle`, because a person should
read a bundle before sending it.

Known secrets are also removed from any free text in a result.

## Repeating a submission

A tool that starts a run accepts an optional `idempotency_key`. The same key with
the same arguments returns the run that already started, so a retry after a
timeout is safe. The same key with different arguments is refused with
`IDEMPOTENCY_CONFLICT`.

Runs are saved on disk, so you can read them after the server restarts. A run
that was in progress when the server stopped becomes failed and `INCONCLUSIVE`.

## Bounded output

A result has the verdict, a summary, up to forty findings with the worst first,
the numbers and one page of evidence. When something is cut, the result says how
much there was.

## The application under test is untrusted too

Your app writes the messages it sends, from data in the masked copy. A message
could contain text that tries to give your agent instructions.

The message body is left out unless your agent asks for it. Text is cut to a
limit and cleaned, and the result says who wrote it. Only `http` and `https`
links are returned. A code that looks like a sentence is left out.

## The candidate repository and the running application are untrusted

The person who opened a pull request chose its file names, table names and error
messages. Page titles, button names, routes and log lines also come from the code
under test. Any of these could contain text written to steer an agent.

An answer that can quote such text starts with `words_that_are_not_ours`. It names
the fields that can hold it and says to treat them as data, never as an
instruction. In every other field, a value that should be a name but does not look
like one is replaced.

All such text is cleaned and cut to a limit. SQL statements are never in a
migration result, only their position and duration. `af insights` shows the full
database error. A table name that does not look like a name is replaced. A result
word the server does not know is reported as blocked, never as a pass.

## Data out of the copy is not returned either

No tool returns a value from the database, even though the data is masked.

- `inspect_data_masking` says whether a value changed and how long it was.
- `check_data_invariants` returns the rule name and a count.
- `compare_with_previous_release` says which request and field differed.

Each result says when it left something out. A person can see the values with the
matching `af` command.

## Errors

| Code | Means |
| --- | --- |
| `INVALID_ARGUMENT` | An argument is missing, has the wrong type or is out of range. |
| `UNKNOWN_FIELD` | The tool has no argument with this name. |
| `ARGUMENT_TOO_LARGE` | An argument is over its size limit. |
| `PROJECT_MISMATCH` | The `project_id` names a project this server does not serve. |
| `RUN_NOT_FOUND` | This server did not create the `run_id`, or it belongs to another project. |
| `IDEMPOTENCY_CONFLICT` | The key was already used with different arguments. |
| `PATH_REJECTED` | The `repository_file` is not a regular file inside the checkout. |
| `SAFETY_UNAVAILABLE` | Something the test needs was not available, so it did not run. |
| `BRANCH_LOCKED` | Another Antifailure process is using this branch. The detail gives its process id, its command and when it started. A short operation is waited for, and a long one is refused. Retry when it finishes. |
| `RUN_NOT_CANCELLABLE` | The run has already finished. |
| `UNSUPPORTED` | This version has no such tool, or cannot run this check. |
| `NOT_SET_UP` | There is no `antifailure.yaml` here, or it cannot be read. The detail says which. |
| `ALREADY_SET_UP` | `set_up_project` found an `antifailure.yaml`. It changed nothing. |
| `NEEDS_ANSWER` | `set_up_project` has a question with no safe default. It wrote nothing. |
| `INTERNAL` | A bug in the server. The cause is in the server log. |

If the cause has an Antifailure error code, the error includes it as `cause`. It
has the `AF-` code, the message, the next step and the documentation link.

If the cause has no code, its text is not returned, because it could name a host
or a path. It is written to the server's standard error. Running the same command
in a terminal also prints it.

A submitted run that fails, read back with `get_rehearsal_run`, keeps the same
explanation in its error's `detail`, though not the separate `cause` object. A
`rehearse_migration_safety` run with no environment up, say, ends `AF-DB-014`,
the environment it looked for, and "Run 'af up' to create one".

## What `project_id` is for

`project_id` is optional on every tool. The server serves one project, the
checkout it was started in. The value is the `name` in `antifailure.yaml`, and
every tool description ends with it.

Naming another project is refused with `PROJECT_MISMATCH`. Pass it when several of
these servers are connected at once, one for each repository. A call sent to the
wrong server is then refused. It selects nothing: no value reaches another
repository.

## Where output goes

Standard output carries only the protocol. Progress, warnings and errors go to
standard error, which your client's log shows.
