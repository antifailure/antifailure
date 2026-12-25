// What this control plane can truthfully say about the MCP server, which is
// almost nothing, and why that is the honest answer rather than a gap.
//
// THE FACT THIS FILE EXISTS TO STATE. `af mcp` is a shipped engine feature and
// the control plane holds no record of it. That is not an oversight waiting for
// a table. The server binds one checkout, speaks JSON-RPC on standard input and
// output, and keeps its runs in the project's own state directory on the
// developer's disk. It opens no connection to this control plane, presents no
// engine token, and emits no event. There is therefore no fleet of MCP servers,
// no connection count, no last seen time and no per tenant adoption figure, and
// any screen showing one would be showing a number nobody measured.
//
// engine/internal/mcp/project.go says the tenancy model outright: one project,
// fixed at startup, chosen by whoever launched the process, and a project id in
// a call is an assertion rather than a selector. A page that listed servers
// would be inventing a second tenancy model with nothing behind it.
//
// SO WHAT IS THE PAGE FOR. One question an operator is actually asked, usually
// by a customer's security reviewer: can an agent use this to make a check
// easier on itself. The answer is no, and it is provable rather than a promise,
// because the refusal is a property of the tool schemas rather than a rule the
// tools ask a model to respect. This file carries that answer with its
// provenance attached, and mcp.test.ts opens each named file and greps it for
// each named symbol, so a claim here cannot outlive the code it describes.
//
// The technique is admin/controls.ts's `enforcedBy`, for the same reason: a
// bare symbol name proves only that some file declares one, and a description
// with no file behind it is a sentence that stops being true silently.

import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

/**
 * The tools the engine serves, as `path/from/engine:symbol`.
 *
 * The path is from the repository root because the engine is Go and this is
 * TypeScript, so there is no import that could go stale instead. `servedBy`
 * names the constructor, and `registeredIn` names the one file that must call
 * it: a constructor nothing registers is a tool no agent can reach, which is
 * exactly the dead capability shape this project keeps deleting.
 */
export interface McpToolFact {
  /** The name an agent calls, exactly as the engine registers it. */
  name: string
  /** What it does, in the words the reference documentation uses. */
  does: string
  /** What an agent cannot ask it for, which is the answer to the question. */
  refuses: string
  /** `path/from/repository/root:symbol` for the constructor. */
  servedBy: string
}

export const MCP_REGISTRATION_FILE = 'engine/internal/mcp/serve.go'

export const MCP_TOOLS: readonly McpToolFact[] = [
  {
    name: 'inspect_agent_incident',
    does:
      'Reads a recorded AI agent failure from this machine: its status, what is missing and a ' +
      'page of recorded calls, without their content.',
    refuses:
      'It cannot change the recording or read another project. The recording does not restore ' +
      'the database as it was.',
    servedBy: 'engine/internal/mcp/tools_replay.go:newInspectAgentIncidentTool',
  },
  {
    name: 'replay_agent_incident',
    does:
      'Repeats a saved agent failure, then checks whether a code change fixes it on the same ' +
      'masked data. Returns a run id for get_rehearsal_run.',
    refuses:
      'It cannot change what counts as fixed or make live outside calls. Missing evidence or ' +
      'unfinished cleanup is INCONCLUSIVE.',
    servedBy: 'engine/internal/mcp/tools_replay.go:newReplayAgentIncidentTool',
  },
  {
    name: 'recover_agent_replay',
    does:
      'Deletes the two environments left by an interrupted agent replay and reports whether ' +
      'both are gone.',
    refuses:
      'It refuses a replay that is still running, and it never turns an unfinished replay into ' +
      'a PASS.',
    servedBy: 'engine/internal/mcp/tools_replay.go:newRecoverAgentReplayTool',
  },
  {
    name: 'rehearse_migration_safety',
    does:
      'Runs the branch\'s pending migrations on a temporary copy of masked production data. ' +
      'Reports slow statements, rewritten tables, the locks held and for how long, and lint ' +
      'warnings.',
    refuses:
      'It cannot be pointed at a database, and it cannot run only some of the pending ' +
      'migrations.',
    servedBy: 'engine/internal/mcp/tools_migration.go:newRehearseMigrationTool',
  },
  {
    name: 'inspect_egress_firewall',
    does:
      'Reports which outside hosts the environment may reach, which it did reach, and whether a ' +
      'live key was swapped for a sandbox key.',
    refuses:
      'It cannot change the network rules. A live key that was sent out always fails, and no ' +
      'setting turns that off.',
    servedBy: 'engine/internal/mcp/tools_egress.go:newInspectEgressTool',
  },
  {
    name: 'get_rehearsal_run',
    does:
      'Reads the status of a run and, when it has finished, its result. Evidence comes in ' +
      'pages.',
    refuses:
      'It cannot change a result. A run that did not finish is INCONCLUSIVE, which says nothing ' +
      'about the change.',
    servedBy: 'engine/internal/mcp/tools_runs.go:newGetRunTool',
  },
  {
    name: 'cancel_rehearsal_run',
    does:
      'Asks a running test to stop. It stops at the next safe point and deletes the environment ' +
      'it created.',
    refuses:
      'It may not stop at once. A cancelled run is INCONCLUSIVE, never PASS.',
    servedBy: 'engine/internal/mcp/tools_runs.go:newCancelRunTool',
  },
  {
    name: 'apply_data_masking',
    does:
      'IRREVERSIBLE. Overwrites the data in this environment with masked values. The original ' +
      'values in that copy are gone.',
    refuses:
      'It never changes production. It returns counts only and never a value. A plan with ' +
      'unresolved problems is refused.',
    servedBy: 'engine/internal/mcp/tools_mask.go:newApplyMaskingTool',
  },
  {
    name: 'assess_environment_fidelity',
    does:
      'Reports how much of the environment is the real thing and how much is a stand-in, part ' +
      'by part.',
    refuses:
      'It cannot change what the project requires. That comes from fidelity.require in ' +
      'antifailure.yaml, and a project that requires nothing cannot fail here.',
    servedBy: 'engine/internal/mcp/tools_fidelity.go:newFidelityTool',
  },
  {
    name: 'check_data_invariants',
    does:
      'Runs the project\'s invariants against the environment\'s database and reports which fail. ' +
      'An invariant is a SQL query that must return no rows.',
    refuses:
      'Each query runs in a read-only transaction, so it cannot write. The rows are never ' +
      'returned.',
    servedBy: 'engine/internal/mcp/tools_analysis.go:newInvariantsTool',
  },
  {
    name: 'check_prerequisites',
    does:
      'Checks whether this machine can run Antifailure and its browser agents, and says how to ' +
      'fix each problem.',
    refuses:
      'It runs local checks only and changes nothing. A check that could not run is reported as ' +
      'undetermined, never as ready.',
    servedBy: 'engine/internal/mcp/tools_ops.go:newCheckPrerequisitesTool',
  },
  {
    name: 'compare_with_previous_release',
    does:
      'Runs the change next to the version it replaces, on the same masked data, and reports ' +
      'every difference in the responses and the database.',
    refuses:
      'It never returns the two values that differ. The second environment is always deleted, ' +
      'and no argument keeps it running.',
    servedBy: 'engine/internal/mcp/tools_analysis.go:newCompareReleasesTool',
  },
  {
    name: 'describe_control_plane_account',
    does:
      'Reports which control plane account this machine is signed in to, its organization, what ' +
      'it may do and when the sign-in expires.',
    refuses:
      'It never returns a token or a key. It cannot sign in, sign out, store a key or change a ' +
      'spending limit.',
    servedBy: 'engine/internal/mcp/tools_ops.go:newDescribeAccountTool',
  },
  {
    name: 'describe_environment',
    does:
      'Reports whether an environment is running for the checked out branch, which services are ' +
      'healthy, the app\'s URL and whether the network rules are applied.',
    refuses:
      'It starts nothing and changes nothing. If it cannot tell, it says so and does not report ' +
      'that nothing is running.',
    servedBy: 'engine/internal/mcp/tools_lifecycle.go:newDescribeEnvironmentTool',
  },
  {
    name: 'describe_model_key',
    does:
      'Reports whether an AI model key is set for the browser agents, which provider and model ' +
      'it is for, and where the key was found.',
    refuses:
      'It never returns the key, only a fingerprint.',
    servedBy: 'engine/internal/mcp/tools_model.go:newDescribeModelKeyTool',
  },
  {
    name: 'explain_effective_configuration',
    does:
      'Shows the settings the project runs with, including every default.',
    refuses:
      'It only reads antifailure.yaml, and it changes nothing. It never returns a secret.',
    servedBy: 'engine/internal/mcp/tools_analysis.go:newExplainConfigTool',
  },
  {
    name: 'explain_error',
    does:
      'Looks up an Antifailure error code and returns its meaning, the next step, whether a ' +
      'retry could work, and the documentation page.',
    refuses:
      'It reads a fixed list, needs no environment and changes nothing.',
    servedBy: 'engine/internal/mcp/tools_analysis.go:newExplainErrorTool',
  },
  {
    name: 'explore_for_friction',
    does:
      'Gives agents a goal with no steps and reports what made it hard: controls that did ' +
      'nothing, dead ends, slow pages and goals they never reached.',
    refuses:
      'It never fails a build or blocks a merge. An agent cannot write a new goal from here.',
    servedBy: 'engine/internal/mcp/tools_explore.go:newExploreTool',
  },
  {
    name: 'extend_environment_lifetime',
    does:
      'Moves the time one environment expires, so it is not deleted while somebody uses it.',
    refuses:
      'It cannot go past the project\'s maximum lifetime, counted from when the environment was ' +
      'created.',
    servedBy: 'engine/internal/mcp/tools_env.go:newExtendEnvironmentTool',
  },
  {
    name: 'inspect_data_masking',
    does:
      'Shows how personal data is masked: what each column gets, whether the rules work, and ' +
      'whether anything still looks real.',
    refuses:
      'This tool cannot change data, and it never returns a value.',
    servedBy: 'engine/internal/mcp/tools_mask.go:newInspectMaskingTool',
  },
  {
    name: 'inspect_environments',
    does:
      'Shows the services of this branch, every environment on this machine, or the control ' +
      'plane\'s record of one.',
    refuses:
      'It changes nothing. Its arguments cannot name a branch, a URL or a database.',
    servedBy: 'engine/internal/mcp/tools_env.go:newInspectEnvironmentsTool',
  },
  {
    name: 'inspect_goldens',
    does:
      'Lists the masked copies of production, called goldens, that the project can start an ' +
      'environment from.',
    refuses:
      'A golden that failed the personal data scan is listed but can never be used.',
    servedBy: 'engine/internal/mcp/tools_golden.go:newInspectGoldensTool',
  },
  {
    name: 'list_documentation',
    does:
      'Lists the documentation pages by section, or the headings of one page.',
    refuses:
      'It returns no page content.',
    servedBy: 'engine/internal/mcp/tools_docs.go:newListDocsTool',
  },
  {
    name: 'list_webhook_events',
    does:
      'Lists the webhook providers and the exact event names that can be sent.',
    refuses:
      'It needs no key and changes nothing.',
    servedBy: 'engine/internal/mcp/tools_env.go:newListWebhookEventsTool',
  },
  {
    name: 'plan_checks_for_change',
    does:
      'Reads the diff between two git refs and lists which checks cover it, and what nothing ' +
      'will test.',
    refuses:
      'It starts nothing. It gives no PASS or FAIL and never says a change is safe.',
    servedBy: 'engine/internal/mcp/tools_analysis.go:newPlanChecksTool',
  },
  {
    name: 'prepare_golden',
    does:
      'Makes or checks a masked copy of production: pull downloads a published one, refresh ' +
      'makes a new one, and verify scans an existing one again.',
    refuses:
      'It cannot skip the personal data scan or publish a copy that fails it. Only refresh ' +
      'reads production, and it needs the production credential.',
    servedBy: 'engine/internal/mcp/tools_golden.go:newPrepareGoldenTool',
  },
  {
    name: 'read_captured_messages',
    does:
      'Reads the email and messages the app tried to send. They are saved and never delivered.',
    refuses:
      'It always returns, even when no message arrives. The app wrote the content, so agents ' +
      'are told to treat it as data.',
    servedBy: 'engine/internal/mcp/tools_env.go:newReadMessagesTool',
  },
  {
    name: 'read_security_findings',
    does:
      'Reads the security findings of a finished run, by family, level and location, with a fix ' +
      'for each.',
    refuses:
      'It never returns the request body, the response or the database row. It starts no new ' +
      'run.',
    servedBy: 'engine/internal/mcp/tools_security.go:newReadSecurityFindingsTool',
  },
  {
    name: 'review_change',
    does:
      'Has an AI model review the diff and returns the bugs it found in the added lines.',
    refuses:
      'It only reports on lines the change added. With no model key it says it did not run, and ' +
      'does not report a clean review.',
    servedBy: 'engine/internal/mcp/tools_review.go:newReviewChangeTool',
  },
  {
    name: 'upgrade',
    does:
      'Updates the af command line tool and its runner to the newest community release, after ' +
      'checking its SHA256 checksum.',
    refuses:
      'It cannot downgrade or replace an enterprise or package-managed install. A refused ' +
      'update changes nothing. The running server keeps the old version until it restarts.',
    servedBy: 'engine/internal/mcp/tools_upgrade.go:newUpgradeTool',
  },
  {
    name: 'read_documentation_page',
    does:
      'Reads one documentation page, or one section of it.',
    refuses:
      'It stays within the character limit it is given and says what it left out.',
    servedBy: 'engine/internal/mcp/tools_docs.go:newReadDocsPageTool',
  },
  {
    name: 'read_service_logs',
    does:
      'Reads recent log lines from the services in this branch\'s environment.',
    refuses:
      'Known secrets are removed first. It changes nothing and gives no PASS or FAIL.',
    servedBy: 'engine/internal/mcp/tools_lifecycle.go:newReadLogsTool',
  },
  {
    name: 'remove_expired_environments',
    does:
      'DESTROYS environments whose lifetime has ended, with their containers, networks and ' +
      'databases. The first call only lists them.',
    refuses:
      'It deletes only what it listed and the agent named back. It skips an environment that a ' +
      'command is using, and there is no wildcard.',
    servedBy: 'engine/internal/mcp/tools_env.go:newRemoveExpiredEnvironmentsTool',
  },
  {
    name: 'remove_old_goldens',
    does:
      'PERMANENTLY DELETES old masked copies of production and keeps the newest. The first call ' +
      'only lists them.',
    refuses:
      'It never deletes the newest verified copy, one that an environment is using, or another ' +
      'project\'s.',
    servedBy: 'engine/internal/mcp/tools_golden.go:newRemoveOldGoldensTool',
  },
  {
    name: 'run_browser_workflows',
    does:
      'Runs the project\'s workflows in a real browser and gives a result, a video, a trace and ' +
      'steps to repeat each one.',
    refuses:
      'A crashed browser is never counted against the app. If no workflow got a result, the run ' +
      'is INCONCLUSIVE.',
    servedBy: 'engine/internal/mcp/tools_explore.go:newRunWorkflowsTool',
  },
  {
    name: 'run_load_test',
    does:
      'Sends production-like traffic to the environment and reports response times, error rate ' +
      'and which routes crossed a limit.',
    refuses:
      'It cannot send a route that antifailure.yaml does not list as safe, or change a limit.',
    servedBy: 'engine/internal/mcp/tools_load.go:newRunLoadTestTool',
  },
  {
    name: 'run_sql_workload',
    does:
      'Runs many clients at once against the branch\'s database and reports transactions per ' +
      'second, response times, deadlocks and lock waits.',
    refuses:
      'It cannot name a database, a statement or a limit. Writes are refused unless ' +
      'antifailure.yaml allows them.',
    servedBy: 'engine/internal/mcp/tools_sqlload.go:newRunSQLWorkloadTool',
  },
  {
    name: 'inject_declared_faults',
    does:
      'Causes the failures listed under chaos in antifailure.yaml, one at a time, and reports ' +
      'how the environment recovered.',
    refuses:
      'It cannot choose, weaken or skip a failure. Failures only reach containers this ' +
      'environment created, and never the network proxy.',
    servedBy: 'engine/internal/mcp/tools_chaos.go:newInjectFaultsTool',
  },
  {
    name: 'search_documentation',
    does:
      'Searches the documentation and returns the few lines that answer a question, with the ' +
      'page and section they came from.',
    refuses:
      'It never returns a whole page, and it always says which matching pages it left out.',
    servedBy: 'engine/internal/mcp/tools_docs.go:newSearchDocsTool',
  },
  {
    name: 'send_webhook_event',
    does:
      'Sends the app one signed webhook in the running environment. The app handles it, so it ' +
      'can change records in the environment\'s database.',
    refuses:
      'No argument carries a secret. The server signs with the secret the app reads.',
    servedBy: 'engine/internal/mcp/tools_env.go:newSendWebhookEventTool',
  },
  {
    name: 'list_scheduled_routes',
    does:
      'Lists the routes the hosting platform calls on a schedule, with each one\'s schedule, ' +
      'method and path.',
    refuses:
      'It changes nothing and returns no secret.',
    servedBy: 'engine/internal/mcp/tools_cron.go:newListScheduledRoutesTool',
  },
  {
    name: 'fire_scheduled_route',
    does:
      'Calls one scheduled route in the running environment now. The job runs, so it can change ' +
      'the environment\'s database.',
    refuses:
      'No argument carries a secret, and the secret it sends is never the production one.',
    servedBy: 'engine/internal/mcp/tools_cron.go:newFireScheduledRouteTool',
  },
  {
    name: 'start_environment',
    does:
      'Starts a temporary copy of the app for the checked out branch, with a database made from ' +
      'masked data and the project\'s network rules.',
    refuses:
      'It cannot choose another branch.',
    servedBy: 'engine/internal/mcp/tools_lifecycle.go:newStartEnvironmentTool',
  },
  {
    name: 'teardown_environment',
    does:
      'DESTROYS the checked out branch\'s environment and everything it created, including its ' +
      'data. This cannot be undone.',
    refuses:
      'It refuses any other branch, and there is no way to delete every environment.',
    servedBy: 'engine/internal/mcp/tools_lifecycle.go:newTeardownTool',
  },
  {
    name: 'verify_model_key',
    does:
      'Checks that the AI model key works by sending the provider one real request for a single ' +
      'token. It costs a fraction of a cent.',
    refuses:
      'It never returns the key, and its wait has a limit.',
    servedBy: 'engine/internal/mcp/tools_model.go:newVerifyModelKeyTool',
  },
  {
    name: 'check_change',
    does:
      'Checks the change on the open branch from start to end, exactly as af test does, and says ' +
      'whether it may merge, what is wrong, where, and what to do next. Returns a run ID for ' +
      'get_rehearsal_run.',
    refuses:
      'It takes no base commit and no list of checks to skip. A check that did not run makes the ' +
      'answer could_not_tell, and never yes.',
    servedBy: 'engine/internal/mcp/tools_check.go:newCheckChangeTool',
  },
  {
    name: 'set_up_project',
    does: 'Writes antifailure.yaml for a repository that has none, from what the repository says.',
    refuses:
      'It never replaces an antifailure.yaml, runs code from the repository, connects to a database ' +
      'or returns the value of a variable.',
    servedBy: 'engine/internal/mcp/tools_setup.go:newSetUpTool',
  },
  {
    name: 'find_tools',
    does: 'Finds specialist tools from a plain question and adds them to the client\'s tool list.',
    refuses:
      'It opens tools and cannot run one. A tool that deletes something reaches the client under its ' +
      'own name with its own destructive hint, so the client can ask the person.',
    servedBy: 'engine/internal/mcp/catalog.go:newFindToolsTool',
  },
]

/**
 * The one sentence that decides whether the tools can be talked into anything,
 * and where it is enforced.
 *
 * Unknown members are refused rather than ignored, which is what makes the
 * published contract and the validator the same contract. Without it an
 * argument the server does not know is an argument the server silently drops,
 * and "there is no field that disables sanitization" becomes "there is no field
 * we implemented", which is a different and much weaker claim.
 */
export const MCP_UNKNOWN_FIELD_REFUSAL = 'engine/internal/mcp/schema.go:FaultUnknownField'

/** Where an operator goes next, because this console is not where MCP is run. */
export const MCP_ELSEWHERE = {
  command: 'af mcp',
  commandDeclaredIn: 'engine/internal/cli/mcp.go:newMCPCommand',
  documentation: '/reference/mcp/',
} as const

/**
 * Resolves a repository path for the test that checks these claims.
 *
 * Exported from here rather than written in the test so that the catalog and
 * the checker agree about what a path in this file means. Five levels up from
 * `web/apps/api/src/admin` is the repository root: src, api, apps, web, root.
 */
export function repositoryPath(relative: string): string {
  const here = path.dirname(fileURLToPath(import.meta.url))
  return path.resolve(here, '..', '..', '..', '..', '..', relative)
}

/** Reads a file named by a `path:symbol` pair and reports whether the symbol is
 *  declared in it. Used by the test, and by nothing at runtime: the page shows
 *  the strings, and the test is what keeps them true. */
export async function declares(reference: string): Promise<boolean> {
  const [file, symbol] = reference.split(':')
  if (!file || !symbol) return false
  const source = await readFile(repositoryPath(file), 'utf8')
  return new RegExp(`\\b${symbol}\\b`).test(source)
}
