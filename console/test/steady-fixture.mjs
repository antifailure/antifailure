// What the control plane answers with on the pages steady.mjs opens, in the
// shapes web/apps/api sends: rows come straight off a query, so names are the
// column names and a count is a string.
//
// Two organizations, because how far a page moves is the difference between the
// height of its placeholder and the height of its answer. `busy` has rows
// everywhere, more than any placeholder shows. `fresh` has a repository and
// nothing else, so most answers are the sentence for an empty list.

import { readFileSync } from "node:fs";

/** One run, with verdicts as long as the runner writes them. */
const detail = JSON.parse(readFileSync(new URL("./layout-fixture.json", import.meta.url), "utf8")).trpc;

const at = (days, hours = 0) => new Date(Date.UTC(2026, 11, 20 - days, 12 - hours)).toISOString();
const times = (n, row) => Array.from({ length: n }, (_, i) => row(i));

export const session = {
  signedIn: true,
  label: "fixture",
  orgId: "org-fixture",
  role: "owner",
  csrfToken: "fixture",
  plan: "team",
  hostedAccess: true,
};

const repository = "acme/storefront";
const repositories = [
  { id: "r1", full_name: "acme/storefront", default_branch: "main", private: true, archived_at: null, created_at: at(90) },
  { id: "r2", full_name: "acme/warehouse", default_branch: "main", private: true, archived_at: null, created_at: at(80) },
];

const states = ["running", "running", "sleeping", "failed", "torn_down", "creating"];
const environment = (i) => ({
  id: `e${i}`,
  env_id: `pr-${1482 - i}-web`,
  branch: `fix/checkout-${i}`,
  pull_request: 1482 - i,
  state: states[i % states.length],
  preview_url: `https://pr-${1482 - i}-web.preview.example.com`,
  runtime: "local",
  golden_version: "v12",
  created_at: at(i, 2),
  updated_at: at(i, 1),
  expires_at: at(-3),
  repository,
});

const runtime = (i) => ({
  id: i < 2 ? `rt${i}` : null,
  name: ["eu-cluster", "us-cluster", "laptop-vir"][i],
  provider: i < 2 ? "kubernetes" : null,
  labels: i === 0 ? ["prod-like", "large"] : null,
  note: null,
  created_at: i < 2 ? at(40) : null,
  removed_at: null,
  registered_by: i < 2 ? "ada" : null,
  registered: i < 2,
  environments: String(7 - i),
});

const run = (i) => ({
  id: `run-${i}`,
  kind: i % 3 === 0 ? "load" : "agents",
  state: i % 4 === 0 ? "failed" : "finished",
  started_at: at(i, 1),
  finished_at: at(i),
  created_at: at(i, 1),
  env_id: `pr-${1482 - i}-web`,
  branch: `fix/checkout-${i}`,
  pull_request: 1482 - i,
  repository,
  verdicts: "4",
  passing: "3",
  failing: i % 4 === 0 ? "1" : "0",
  proved: "4",
});

const checkRun = (i) => ({
  id: `check-run-${i}`, listed: `run-${i}`, branch: "main", commit: "9f2c41aa07be66d1", pullRequest: null,
  trigger: "push", ofBranch: true, state: "complete", reason: null, startedAt: at(i, 1),
});
const problem = (i) => ({ key: `workflow|flow-${i}`, kind: "workflow", name: `flow-${i}`, place: "", title: "" });

const plan = (name, environments, current) => {
  const verdict = { allowed: true, current: 2, limit: environments, reason: "" };
  return { name, current, quota: { environments, goldens: environments, artifactGigabytes: environments * 5 }, environments: verdict, goldens: verdict };
};

const entitlement = (key, value, unit, description) => ({ key, value, planValue: value, unit, description, override: null });
const entitlements = [
  entitlement("environments", 25, null, "How many environments may be up at the same time."),
  entitlement("goldens", 25, null, "How many reusable snapshots may be kept."),
  entitlement("artifactGigabytes", 100, "GiB", "How much evidence from runs is stored."),
  entitlement("perRunHours", 4, "hours", "How long one run may last before it is stopped."),
  entitlement("perDayHours", 48, "hours", "How long all environments together may run in a day."),
  entitlement("seats", 50, null, "How many people may be members."),
  entitlement("sso", false, null, "Signing in through your own identity provider."),
];

const quota = {
  plan: "team",
  plans: [plan("free", 2, false), plan("team", 25, true), plan("enterprise", 200, false)],
  holding: { environments: 2, goldens: 1 },
  entitlements,
  takesPayment: true,
  hostedRequiredPlan: null,
  operatorSetsPlan: false,
};

const billing = {
  plan: "team",
  customer: { email: "billing@example.com" },
  subscription: { id: "sub", plan: "team", status: "active", quantity: 1, currentPeriodEnd: at(-20), cancelAtPeriodEnd: false },
  liveSubscriptions: 1,
  paymentMethod: { brand: "visa", last4: "4242", expMonth: 4, expYear: 2030 },
  configured: true,
  plans: ["team"],
  arrangedPlans: ["enterprise"],
  hostedRequiredPlan: null,
};

const changed = (i) => ({
  id: `c${i}`, repository, number: 1482 - i, headSha: "9f2c41aa07be66d1", title: `Fix the checkout total ${i}`, branch: `fix/checkout-${i}`, author: "ada",
  state: "open", answer: i % 3 ? "ready" : "not_ready", result: i % 3 ? "passed" : "failed", updatedAt: at(i), broke: i % 3 ? 0 : 2, notChecked: 0, failedEarlier: 0,
});

const token = (i) => ({
  id: `t${i}`, name: `laptop ${i}`, prefix: "af_12", kind: "cli", created_at: at(i), last_used_at: at(i), revoked_at: i > 2 ? at(0) : null, expires_at: at(-60),
});

const chain = { ok: true, entries: 4120, head: "9f2c41aa07be66d1", problems: [] };

const busy = {
  "environments.get": environment(0),
  "environments.list": { environments: times(12, environment), nextCursor: null },
  "environments.readiness": { status: "blocked", cause: "permission", message: "The GitHub App may not start a workflow in this repository. Grant it Actions: write, then try again." },
  "repositories.list": repositories,
  "repositories.setup": [
    { id: "s1", repository, state: "opened", attempts: 1, branch: "antifailure/setup", pull_request_number: 12, pull_request_url: "https://github.com/acme/storefront/pull/12", last_error: null, requested_at: at(2), finished_at: at(2) },
    { id: "s2", repository: "acme/warehouse", state: "needs_permission", attempts: 1, branch: null, pull_request_number: null, pull_request_url: null, last_error: "The App may not write to this repository.", requested_at: at(2), finished_at: at(2) },
  ],
  "runtimes.list": times(3, runtime),
  "runs.recent": { runs: times(14, run), nextCursor: null },
  "runs.get": { ...detail["runs.get"], id: "run-0" },
  "runs.verdicts": detail["runs.verdicts"],
  "runs.artifacts": [],
  "runs.checks": {
    repositories: ["acme/storefront", "acme/warehouse"], repository, projects: ["storefront", "storefront-admin"], project: "storefront", branches: ["main", "fix/checkout-0"], branch: "main",
    defaultBranch: "main", leftOut: [{ trigger: "local", runs: 3 }],
    runs: times(30, checkRun),
    checks: times(14, (i) => ({
      key: `workflow|flow-${i}`, kind: "workflow", name: `flow-${i}`, place: "", title: "",
      current: i < 3 ? "fail" : "pass", strip: times(30, (n) => (n === 7 ? "gap" : i < 3 && n > 20 ? "fail" : "pass")),
      failingSince: i < 3 ? { run: "check-run-8", orEarlier: false, mark: "fail" } : null,
      firstFailed: i < 3 ? { run: "check-run-8", orEarlier: false, mark: "fail" } : null, changed: false, absent: false,
    })),
  },
  "runs.changes": {
    run: checkRun(0), branch: "main", unanswered: 1,
    base: { branch: "main", source: "branch", commit: "9f2c41aa07be66d1", pull_request: null, finished_at: at(1) },
    problems: times(5, (i) => ({ ...problem(i), result: "fail", relation: i < 2 ? "new" : "known" })),
    fixed: times(3, (i) => problem(i + 5)),
    quiet: [problem(8)],
    decided: { "workflow|flow-3": { commit: "51aa07be66d19f2c", pull_request: null } },
  },
  "members.list": {
    members: times(9, (i) => ({ github_login: `person-${i}`, name: i % 2 ? null : `Person ${i}`, avatar_url: null, role: i === 0 ? "owner" : "member", source: "github", created_at: at(60 - i) })),
    nextCursor: null,
  },
  "invitations.list": times(4, (i) => ({ id: `i${i}`, email: `guest-${i}@example.com`, role: "viewer", invitedBy: "person-0", sentAt: at(i), expiresAt: at(i - 14), state: i < 2 ? "open" : "accepted" })),
  "audit.list": times(40, (i) => ({ seq: 4120 - i, actor_label: "person-0", action: "environment.created", target_type: "environment", target_id: `pr-${1482 - i}-web`, origin: "console", detail: {}, occurred_at: at(0, i) })),
  "audit.verify": chain,
  "masking.rules": times(11, (i) => ({ table_name: "customers", column_name: `column_${i}`, transform: "fake_email", link: null, reason: "Looks like a person's address, and appears in three other tables.", confirmed: i % 2 === 0 })),
  "masking.attestations": times(6, (i) => ({ version: `v${12 - i}`, verified: true, attestation: { report: { tables: 40, columns: 312, masked: 28, rows: 90000 } }, created_at: at(i), size_bytes: "734003200" })),
  "network.effective": {
    default: "block",
    rules: times(9, (i) => ({ host: `api-${i}.example.com`, mode: i % 2 ? "allow" : "capture", paths: ["/v1/*"], methods: ["GET", "POST"], note: "Needed by checkout." })),
    hosts: [],
  },
  "network.decisions": times(12, (i) => ({ host: `api-${i}.example.com`, mode: "allow", requests: String(900 - i) })),
  "network.pending": times(3, (i) => ({ id: `n${i}`, host: `new-${i}.example.com`, mode: "allow", paths: null, methods: null, note: null, created_at: at(i), repository, proposed_by: "person-1" })),
  "billing.get": quota,
  "subscriptions.current": billing,
  "subscriptions.invoices": { invoices: times(5, (i) => ({ stripe_invoice_id: `in_${i}`, number: `AF-00${i}`, status: "paid", amount_due: "49900", amount_paid: "49900", currency: "usd", hosted_invoice_url: "https://example.com/invoice", created_at: at(i * 30) })) },
  "workloads.list": times(8, (i) => ({ id: `w${i}`, slug: `workload-${i}`, name: `Checkout mix ${i}`, kind: "observed_load", description: null, repository, archived_at: null, created_at: at(i), latest_version: 2, runs: "12", last_state: "succeeded", last_verdict: "pass", last_run_at: at(i) })),
  "workloads.runs": times(10, (i) => ({ id: `wr${i}`, workload_slug: `workload-${i}`, kind: "observed_load", version: 2, state: "succeeded", verdict: "pass", env_id: `pr-${1482 - i}-web`, repository, requested_at: at(i) })),
  "alerts.get": {
    repository, defaultBranch: "main", canStoreAddress: true, canSendMail: true,
    timer: { time: "02:30", timeZone: "Europe/Berlin", workflows: [], workflowFile: "antifailure.yml", nextAt: at(-1) },
    runs: times(7, (i) => ({ id: `t${i}`, dueAt: at(i), started: i !== 3, state: i === 3 ? "not_started" : "finished", verdict: i === 3 ? null : i % 2 ? "fail" : "pass", detail: i === 3 ? "This organization has no active GitHub App installation, so there is no repository to dispatch a workflow in." : null })),
    channels: times(3, (i) => ({ id: `c${i}`, kind: ["slack", "webhook", "mail"][i], branch: i === 1 ? "release" : null, host: ["hooks.slack.com", "alerts.example.com", null][i], last4: i < 2 ? "a1b2" : null, person: i === 2 ? "Person 1" : null, lastMessage: i === 2 ? null : { state: i ? "waiting" : "sent", error: i ? "alerts.example.com answered 503." : null, at: at(i) } })),
    knownWorkflows: ["sign-up", "checkout"],
  },
  "workloads.get": {
    workload: { id: "w0", slug: "workload-0", name: "Checkout mix 0", kind: "observed_load", description: "What checkout sees on a weekday.", repository, archived_at: null, created_at: at(0), latest_version: 2, runs: "12", last_state: "succeeded", last_verdict: "pass", last_run_at: at(0) },
    versions: times(4, (i) => ({ id: `wv${i}`, version: 4 - i, body: { kind: "observed_load" }, note: null, created_at: at(i), created_by: "ada" })),
    runs: [],
  },
  "runs.report": {
    headSha: "9f2c41aa07be66d1", state: "completed", finishedAt: at(0), envId: "pr-1482-web",
    counts: { passed: 3, failed: 1, flaky: 0, blocked: 0, unverified: 0 },
    environment: "pr-1482-web", url: null, duration: "4m 2s",
    markdown: Array.from({ length: 12 }, (_, i) => `### Finding ${i + 1}\n\nThe checkout page returned a 500 where the base returned a receipt.`).join("\n\n"),
  },
  "org.settings": {
    slug: "acme", name: "Acme", githubLogin: "acme", plan: "team", createdAt: at(90), suspended: false, suspendedReason: null,
    counts: { members: 9, repositories: 2, environments: 3, openInvitations: 2 }, deletion: null, exportRetentionDays: 7,
  },
  "org.artifactStorage": { enabled: true, retentionDays: 14, usedBytes: 900_000_000, kept: 31, quotaBytes: 100_000_000_000, minRetentionDays: 1, maxRetentionDays: 90 },
  "org.billingContact": { contact: { email: "billing@example.com", name: "Accounts", updatedBy: "person-0", updatedAt: at(3) }, onFileWithStripe: "old@example.com", hasCustomer: true },
  "sessions.list": times(9, (i) => ({ id: `s${i}`, person: `person-${i}`, name: null, ip: "192.0.2.1", userAgent: "Mozilla/5.0 (Macintosh)", startedAt: at(i, 2), lastSeenAt: at(i), expiresAt: at(-9), revokedAt: null, expired: false, isYou: i === 0 })),
  "/enterprise/changes": { entitled: true, canExport: true, rows: times(14, changed), next: null, total: 14 },
  "tokens.list": times(6, token),
  "/console/api/providers": {
    sealing: true,
    mayManage: true,
    role: "owner",
    keys: [{ provider: "anthropic", last4: "a1b2", fingerprint: "sha256:9f2c41aa07be66d1", createdAt: at(30), rotatedAt: null }],
    budgets: [{ provider: "anthropic", period: "2026-12", capUsd: 50, spentUsd: 12.5, remainingUsd: 37.5 }],
  },
};

const fresh = {
  ...busy,
  "environments.list": { environments: [], nextCursor: null },
  "environments.readiness": { status: "ready" },
  "repositories.list": repositories.slice(0, 1),
  "repositories.setup": [],
  "runtimes.list": [],
  "runs.recent": { runs: [], nextCursor: null },
  "runs.verdicts": [],
  "runs.checks": { repositories: [], repository: null, projects: [], project: null, branches: [], branch: null, defaultBranch: null, leftOut: [], runs: [], checks: [] },
  "runs.changes": null,
  "members.list": { members: busy["members.list"].members.slice(0, 1), nextCursor: null },
  "invitations.list": [],
  "audit.list": busy["audit.list"].slice(0, 2),
  "audit.verify": { ...chain, entries: 2 },
  "masking.rules": [],
  "masking.attestations": [],
  "network.effective": { default: "block", rules: [], hosts: [] },
  "network.decisions": [],
  "network.pending": [],
  "billing.get": { ...quota, plan: "free", plans: [plan("free", 2, true), plan("team", 25, false), plan("enterprise", 200, false)], holding: { environments: 0, goldens: 0 } },
  "subscriptions.current": { ...billing, plan: "free", customer: null, subscription: null, liveSubscriptions: 0, paymentMethod: null },
  "subscriptions.invoices": { invoices: [] },
  "workloads.list": [],
  "alerts.get": { ...busy["alerts.get"], timer: null, runs: [], channels: [], knownWorkflows: [] },
  "workloads.runs": [],
  "runs.report": { ...busy["runs.report"], counts: null, markdown: null },
  "org.artifactStorage": { ...busy["org.artifactStorage"], enabled: false, usedBytes: 0, kept: 0 },
  "org.billingContact": { contact: null, onFileWithStripe: null, hasCustomer: false },
  "sessions.list": busy["sessions.list"].slice(0, 1),
  "/enterprise/changes": { entitled: true, canExport: true, rows: [], next: null, total: 0 },
  "tokens.list": [],
  "/console/api/providers": { sealing: true, mayManage: true, role: "owner", keys: [], budgets: [] },
};

export const organizations = { busy, fresh };
