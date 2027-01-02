"use client";

import { runKindWord, wordFor } from "@/lib/tone";
import { saidWrong } from "@/lib/action-error";
import { Fragment, Suspense, useState } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import { bytes, when } from "@/lib/format";
import { apiHref, mutate, query, useApi, usePages } from "@/lib/api";
import { may } from "@/lib/roles";
import { useSessionContext } from "@/components/session";
import { Recording } from "@/components/run-recording";
import { momentOf, type Moment } from "@/lib/watch-moment";
import { More } from "@/components/pagination";
import {
  Badge,
  Button,
  Card,
  CardSkeleton,
  CellLink,
  Empty,
  Field,
  LinkButton,
  Loaded,
  Machine,
  Page,
  Row,
  RowDetail,
  Table,
  TableSkeleton,
  TableWrap,
  Td,
  Th,
  When,
  inputClass,
  toneFor,
  type Tone,
} from "@/components/ui";
import { POLL_MS, useInterval } from "@/components/load/polling";
import { Checks, Choices, RunChanges } from "@/components/checks";
import { ReportMarkdown } from "@/lib/reportmarkdown";
import {
  agentsRunArgs,
  loadRunArgs,
  nothingWasVerifiedNotice,
  noVerdictsReason,
  recentRunSummary,
  reproductionText,
  runForReport,
  runMayStillArrive,
  runIsInFlight,
} from "@/lib/runshapes";

interface Environment {
  env_id: string;
  branch: string;
  state: string;
  repository: string;
}

interface Run {
  id: string;
  kind: string;
  state: string;
  started_at: string | null;
  finished_at: string | null;
  created_at: string;
  env_id: string;
  branch: string;
  pull_request: number | null;
  repository: string;
  verdicts?: string;
  passing?: string;
  failing?: string;
  proved?: string;
}

// The runs list colours its verdict summary with the same tokens as the rest
// of the console. `neutral` never comes back from `recentRunSummary`, but the
// map is total over `Tone` so it cannot silently miss a case.
const verdictTone: Record<Tone, string> = {
  pass: "text-pass",
  warn: "text-warn",
  fail: "text-fail",
  neutral: "text-dim",
};

interface Verdict {
  workflow: string;
  persona: string | null;
  value: string;
  summary: string | null;
  steps: number | null;
  duration_ms: number | null;
  reproduction: unknown;
}

interface Artifact {
  id: string;
  kind: string;
  step: number | null;
  /** The workflow the file is evidence for, and empty for one recorded before
   *  the runner said which. */
  workflow: string;
  content_type: string | null;
  size_bytes: string | number | null;
  sha256: string | null;
  retained: boolean;
  /** When the retention sweep drops it, and null for one kept until somebody
   *  decides otherwise. */
  expires_at: string | null;
}

/**
 * Where an artifact is opened. Only a kept one with a type has bytes behind it;
 * the control plane answers 410 for the rest, and a link that leads to a
 * refusal is worse than none.
 */
function artifactHref(a: Artifact): string | null {
  if (!a.retained || !a.content_type) return null;
  return apiHref(`/v1/artifacts/${encodeURIComponent(a.id)}`);
}

function seconds(ms: number | null): string {
  if (ms === null || !Number.isFinite(ms)) return "--";
  return ms < 1000 ? `${ms} ms` : `${(ms / 1000).toFixed(1)} s`;
}

/**
 * The banner over a verdict table that judged nothing.
 *
 * Every column in that table can be full and the run can still have proved
 * nothing: five rows reading "unverified" is a run whose personas were never
 * created, and with only pass and fail in a reader's head it draws as a run
 * with no failures. That is the exit code zero over nothing defect this product
 * has already shipped once, and `components/load/results.tsx` guards the load
 * view against exactly it. The runs page, which is the one a customer is shown,
 * did not.
 *
 * role="alert" and not "status": this is the screen contradicting the
 * impression the table beside it gives, which is the case the loud one is for.
 */
function NothingVerified({ values }: { values: readonly string[] }) {
  const notice = nothingWasVerifiedNotice(values);
  if (notice === null) return null;
  return (
    <p
      role="alert"
      className="border-b border-rule bg-[rgba(138,90,0,0.07)] px-4 py-2.5 text-[12.5px] leading-6 text-warn"
    >
      {notice}
    </p>
  );
}

/**
 * How to reproduce what the runner found, printed only if the runner recorded
 * it. The operator console has rendered this in a labelled column all along
 * (app/admin/product/runs/detail/page.tsx) while the page the customer is shown
 * fetched the column and threw it away.
 */
function Reproduction({ value }: { value: unknown }) {
  const text = reproductionText(value);
  if (text === null) return <span className="text-dim">none recorded</span>;
  return <Machine wrap>{text}</Machine>;
}

/** The verdicts table's columns, which the reproduction line under a row spans. */
const VERDICT_COLUMNS = 6;

function Detail({
  runId,
  changes = true,
  moment = null,
  onClose,
}: {
  runId: string;
  /** Off beside a pull request's report, which shows the same changes. */
  changes?: boolean;
  moment?: Moment | null;
  onClose: () => void;
}) {
  const run = useApi<Run>(() => query("runs.get", { runId }), [runId]);
  const verdicts = useApi<Verdict[]>(() => query("runs.verdicts", { runId }), [runId]);
  const artifacts = useApi<Artifact[]>(() => query("runs.artifacts", { runId }), [runId]);

  // Ask again while the run can still change, and stop the moment it cannot.
  //
  // Nothing on this screen updated at all before this. The only reload in the
  // file hung off the Start card, which is not rendered without `agents.run`,
  // so a member watching a run they had been sent a link to had no way to see
  // it finish short of reloading the browser. The run this product exists to
  // show somebody was the one run in the console that could not be watched.
  //
  // All three reload together because they are one screen and the verdicts are
  // the reason anybody opened it. `useApi` keeps the rows it has across a
  // reload, so a tick does not blank the table it is refreshing. The condition
  // reads the run's own state rather than a timer, so a finished run makes
  // exactly zero further requests on a tab left open.
  const inFlight = runIsInFlight(run.data?.state);
  useInterval(inFlight, POLL_MS, () => {
    run.reload();
    verdicts.reload();
    artifacts.reload();
  });

  return (
    <div className="space-y-6">
      {moment ? (
        <Loaded state={artifacts} skeleton={<CardSkeleton count={1} />} framed>
          {(rows) => {
            const file = rows.find((a) => a.id === moment.file && a.kind === "video");
            return <Recording moment={moment} href={file ? artifactHref(file) : null} workflow={file?.workflow || "This task"} />;
          }}
        </Loaded>
      ) : null}

      <Card
        title="Run"
        note={runId}
        actions={<Button onClick={onClose}>Close</Button>}
      >
        <Loaded state={run} skeleton={<TableSkeleton rows={3} cols={2} />}>
          {(r) => (
            <dl className="grid gap-x-8 gap-y-4 px-4 py-4 sm:grid-cols-2">
              {[
                ["Repository", r.repository],
                ["App copy", r.env_id],
                ["Branch", r.pull_request ? `${r.branch} #${r.pull_request}` : r.branch],
                ["Kind", runKindWord(r.kind)],
                ["Started", r.started_at ? when(r.started_at) : "not started"],
                ["Finished", r.finished_at ? when(r.finished_at) : "not finished"],
              ].map(([k, v]) => (
                <div key={k}>
                  <dt className="text-[11px] uppercase tracking-[0.08em] text-dim">{k}</dt>
                  <dd className="mt-1 text-[13px] text-ink">{v}</dd>
                </div>
              ))}
              <div>
                <dt className="text-[11px] uppercase tracking-[0.08em] text-dim">State</dt>
                <dd className="mt-1">
                  <Badge tone={toneFor(r.state)}>{wordFor(r.state)}</Badge>
                </dd>
              </div>
            </dl>
          )}
        </Loaded>
      </Card>

      <Card title="Results" note="One result for each task in this run.">
        <Loaded state={verdicts} skeleton={<TableSkeleton rows={3} cols={4} />}>
          {(rows) =>
            rows.length === 0 ? (
              <Empty title="No results">{noVerdictsReason(run.data?.state)}</Empty>
            ) : (
              <>
              <NothingVerified values={rows.map((v) => v.value)} />
              <TableWrap>
                <Table>
                  <thead>
                    <tr>
                      <Th>Task</Th>
                      <Th>Test user</Th>
                      <Th>Result</Th>
                      <Th>Summary</Th>
                      <Th numeric>Steps</Th>
                      <Th numeric>Duration</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((v, i) => (
                      <Fragment key={`${v.workflow}-${i}`}>
                        <Row>
                          <Td mono>{v.workflow}</Td>
                          <Td label="Test user">{v.persona ?? "--"}</Td>
                          <Td label="Result">
                            <Badge tone={toneFor(v.value)}>{wordFor(v.value)}</Badge>
                          </Td>
                          <Td label="Summary">{v.summary ?? "--"}</Td>
                          <Td label="Steps" numeric>{v.steps ?? "--"}</Td>
                          <Td label="Duration" numeric>{seconds(v.duration_ms)}</Td>
                        </Row>
                        {/* Under the row rather than beside it: see RowDetail.
                            A pass has nothing to reproduce, and the runner
                            records none for one, so a pass gets no line rather
                            than a line saying so. Anything else without one
                            still says none was recorded, because there it is
                            the absence somebody needs to know about. */}
                        {v.value === "pass" && reproductionText(v.reproduction) === null ? null : (
                          <RowDetail span={VERDICT_COLUMNS} label="How to see it yourself">
                            <Reproduction value={v.reproduction} />
                          </RowDetail>
                        )}
                      </Fragment>
                    ))}
                  </tbody>
                </Table>
              </TableWrap>
              </>
            )
          }
        </Loaded>
      </Card>

      {/* Mounted again when the run ends, because that is when it can be
          compared with anything. */}
      {changes ? <RunChanges key={String(inFlight)} of={{ runId }} /> : null}

      <Card
        title="Recordings" note="The video, trace and screenshots kept for each task. A file that was not kept is marked."
      >
        <Loaded state={artifacts} skeleton={<TableSkeleton rows={3} cols={5} />}>
          {(rows) =>
            rows.length === 0 ? (
              <Empty title="No recordings">
                Nothing was stored for this run. Recordings stay on the machine that ran the test when keeping them is off in Settings, when the space is full, and for a pull request from a fork.
              </Empty>
            ) : (
              <TableWrap>
                <Table>
                  <thead>
                    <tr>
                      <Th>Task</Th>
                      <Th>Kind</Th>
                      <Th numeric>Step</Th>
                      <Th>Type</Th>
                      <Th numeric>Size</Th>
                      <Th>Digest</Th>
                      <Th>Retained</Th>
                      <Th>File</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((a) => {
                      const href = artifactHref(a);
                      return (
                        <Row key={a.id}>
                          <Td className="max-w-[28ch] break-words">
                            {a.workflow || <span className="text-dim">--</span>}
                          </Td>
                          <Td label="Kind">{a.kind}</Td>
                          <Td label="Step" numeric>{a.step ?? "--"}</Td>
                          <Td label="Type" mono>{a.content_type ?? "--"}</Td>
                          <Td label="Size" numeric>{bytes(a.size_bytes)}</Td>
                          <Td label="Digest" mono className="max-w-[18ch] truncate">
                            {a.sha256 ? a.sha256.slice(0, 12) : "--"}
                          </Td>
                          <Td label="Retained">
                            <Badge tone={a.retained ? "pass" : "neutral"}>
                              {a.retained ? "kept" : "dropped"}
                            </Badge>
                            {a.retained && a.expires_at ? (
                              <span className="ml-2 text-[12px] text-dim">
                                expires <When value={a.expires_at} />
                              </span>
                            ) : null}
                          </Td>
                          <Td label="File">
                            {href ? (
                              // A plain link and a new tab: the control plane
                              // decides whether the browser shows the file or
                              // saves it, and a video or a screenshot should
                              // not replace the run it is evidence for.
                              <a
                                href={href}
                                target="_blank"
                                rel="noopener noreferrer"
                                className="-mx-1 -my-2 inline-flex min-h-11 items-center px-1 py-2 underline decoration-[rgba(16,16,16,0.35)] underline-offset-4 hover:decoration-ink sm:min-h-0"
                              >
                                {a.kind === "trace" ? "Download" : "Open"}
                              </a>
                            ) : (
                              <span className="text-dim">--</span>
                            )}
                          </Td>
                        </Row>
                      );
                    })}
                  </tbody>
                </Table>
              </TableWrap>
            )
          }
        </Loaded>
      </Card>
    </div>
  );
}

type ReportCounts = {
  passed: number;
  failed: number;
  flaky: number;
  blocked: number;
  unverified: number;
};
type PrReport = {
  headSha: string;
  state: string;
  finishedAt: string | null;
  envId: string | null;
  counts: ReportCounts | null;
  environment: string | null;
  url: string | null;
  duration: string | null;
  markdown: string | null;
};

/**
 * The whole report a pull request check reported, rendered.
 *
 * A GitHub check links here as /runs?pr=<n>&commit=<sha>. Everything the run
 * gathered past the counts, the findings and their fixes, the migration
 * statements and locks, the invariants, the access probe, reaches this control
 * plane through the pull request callback rather than the events stream, so it
 * is not in a run row. It lands whole in the generation, and runs.report is the
 * only reader of it. This shows a scannable strip of the counts and then the
 * engine's own report in full, so nothing it measured is dropped on the way to
 * the person who has to act on it. It needs no run row to exist, which is the
 * whole point: the demo repositories report here without ever writing one.
 */
function PullRequestReport({
  pr,
  commit,
  repository,
  listed,
  onClose,
}: {
  pr: number;
  commit: string | null;
  repository: string | null;
  /** The runs list, for the time before the check has named its environment. */
  listed: readonly Run[];
  onClose: () => void;
}) {
  const report = useApi<PrReport | null>(
    () => query("runs.report", { pr, ...(commit ? { commit } : {}), ...(repository ? { repository } : {}) }),
    [pr, commit, repository],
  );
  const pending = report.data?.state === "queued" || report.data?.state === "running";
  useInterval(pending, POLL_MS, report.reload);

  return (
    <Loaded state={report} skeleton={<CardSkeleton count={2} />}>
      {(r) =>
        r === null ? (
          <div className="space-y-6">
            <Card title="Report">
              <Empty title="No report yet">
                No run has reported on pull request #{pr} yet. The report appears here when one
                does.
              </Empty>
            </Card>
            <ReportRun pr={pr} report={null} listed={listed} onClose={onClose} />
          </div>
        ) : (
          <div className="space-y-6">
            <Card title="Report" note={`Commit ${r.headSha.slice(0, 7)}`}>
              <div className="space-y-4 px-4 py-4">
                {r.counts ? (
                  <div className="flex flex-wrap gap-2">
                    <Badge tone="pass">{r.counts.passed} passed</Badge>
                    <Badge tone={r.counts.failed > 0 ? "fail" : "neutral"}>
                      {r.counts.failed} failed
                    </Badge>
                    <Badge tone={r.counts.flaky > 0 ? "warn" : "neutral"}>
                      {r.counts.flaky} flaky
                    </Badge>
                    <Badge tone="neutral">{r.counts.blocked} blocked</Badge>
                    <Badge tone="neutral">{r.counts.unverified} unverified</Badge>
                  </div>
                ) : null}
                <dl className="grid gap-x-8 gap-y-3 sm:grid-cols-3">
                  {[
                    ["App copy", r.environment ?? r.envId ?? "--"],
                    ["Duration", r.duration ?? "--"],
                    ["Finished", r.finishedAt ? when(r.finishedAt) : pending ? "running" : "--"],
                  ].map(([k, v]) => (
                    <div key={k}>
                      <dt className="text-[11px] uppercase tracking-[0.08em] text-dim">{k}</dt>
                      <dd className="mt-1 text-[13px] text-ink">{v}</dd>
                    </div>
                  ))}
                </dl>
              </div>
            </Card>
            {r.environment === null ? null : (
              <RunChanges
                key={r.state}
                of={{ pr, commit: r.headSha, environment: r.environment }}
              />
            )}
            {r.markdown ? (
              <Card title="Full report" note="Everything this run reported.">
                <ReportMarkdown source={r.markdown} />
              </Card>
            ) : (
              <Card title="Full report">
                <Empty title="Nothing to show yet">
                  {pending
                    ? "The run is still going. The report appears here when it arrives."
                    : "This run sent counts but no report."}
                </Empty>
              </Card>
            )}
            <ReportRun
              pr={pr}
              report={{ envId: r.envId, pending, finishedAt: r.finishedAt }}
              listed={listed}
              onClose={onClose}
            />
          </div>
        )
      }
    </Loaded>
  );
}

/**
 * The run a check's report is about, under the report.
 *
 * Asked by the environment the report names, one row, rather than picked out of
 * the runs list by pull request number: that number is only unique within a
 * repository, and the list is only the newest fifty. A check names its
 * environment when it finishes, so until then the list is all there is and the
 * run in it is shown, live, as it always was. The report's own poll brings the
 * envId in, and a new envId is a new query.
 */
function ReportRun({
  pr,
  report,
  listed,
  onClose,
}: {
  pr: number;
  report: { envId: string | null; pending: boolean; finishedAt: string | null } | null;
  listed: readonly Run[];
  onClose: () => void;
}) {
  const envId = report?.envId ?? null;
  const latest = useApi<{ runs: Run[] }>(
    () =>
      envId === null
        ? Promise.resolve({ runs: [] })
        : query<{ runs: Run[] }>("runs.recent", { envId, limit: 1 }),
    [envId],
  );
  // The report can arrive a moment before the run's own events have been
  // written into a row, so a run that is missing right after the check finished
  // is asked for again.
  useInterval(
    latest.data?.runs.length === 0 && runMayStillArrive(report, Date.now()),
    POLL_MS,
    latest.reload,
  );
  return (
    <Loaded state={latest} skeleton={<CardSkeleton count={1} />}>
      {(page) => {
        const choice = runForReport(report, page.runs, listed, pr);
        return choice.kind === "run" ? (
          <Detail runId={choice.runId} changes={report === null} onClose={onClose} />
        ) : report === null ? null : (
          <Card title="Run">
            <Empty title="No run to show">
              {choice.reason}{" "}
              <a className="underline underline-offset-2" href="/runs">
                All runs
              </a>
            </Empty>
          </Card>
        );
      }}
    </Loaded>
  );
}

/**
 * Starting a run against an environment that is already up.
 *
 * Deliberately not `af ci`, which brings an environment up, runs everything and
 * tears it down again. Somebody pressing this has an environment and wants one
 * more thing run against it, so the dispatch carries the command and the
 * console says which environment it is going to.
 *
 * The environments offered are the ones that are not torn down. Dispatching at
 * a torn down environment is refused by the control plane before GitHub is
 * asked, and offering it here would be a control that exists to be refused.
 */
function Start({ onStarted }: { onStarted: () => void }) {
  const session = useSessionContext();
  const environments = useApi<{ environments: Environment[] }>(
    () => query("environments.list", { limit: 100 }),
    [],
  );
  const csrf = session.data?.csrfToken ?? "";
  const [envId, setEnvId] = useState("");
  const [kind, setKind] = useState<"agents" | "load">("agents");
  const [scope, setScope] = useState("change");
  const [workflows, setWorkflows] = useState("");
  const [seconds, setSeconds] = useState("");
  const [scale, setScale] = useState("");
  const [concurrency, setConcurrency] = useState("");
  const [seed, setSeed] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [asked, setAsked] = useState<string | null>(null);

  return (
    <Card
      title="Start a run"
      note="Starts the GitHub workflow in your repository, on the app copy's branch."
    >
      <Loaded state={environments} skeleton={<TableSkeleton rows={1} cols={3} />}>
        {(data) => {
          const live = data.environments.filter((e) => e.state !== "torn_down");
          if (live.length === 0) {
            return (
              <Empty title="Create an app copy first" action={<LinkButton href="/environments" variant="secondary">Set up an app copy</LinkButton>}>
                A run tests your tasks in an app copy, a temporary copy of your app.
                Create one, then come back here to start a run.
              </Empty>
            );
          }
          const chosen = live.find((e) => e.env_id === envId)?.env_id ?? live[0]!.env_id;
          return (
            <form
              className="px-4 py-4"
              onSubmit={async (e) => {
                e.preventDefault();
                setBusy(true);
                setError(null);
                setAsked(null);
                try {
                  // The field-to-argument rule lives in runshapes so it can be
                  // tested: a blank knob is left out of the call rather than
                  // sent as a zero, so it reaches the command's own default.
                  if (kind === "agents") {
                    await mutate("agents.run", agentsRunArgs(chosen, workflows, scope), csrf);
                  } else {
                    await mutate(
                      "load.run",
                      loadRunArgs(chosen, seconds, scale, concurrency, seed),
                      csrf,
                    );
                  }
                  setAsked(`Asked GitHub to run ${kind} against ${chosen}.`);
                  onStarted();
                } catch (err) {
                  setError(saidWrong(err));
                } finally {
                  setBusy(false);
                }
              }}
            >
              <div className="grid gap-3 sm:grid-cols-4">
                <div className="sm:col-span-3">
                  <Field label="App copy">
                    <select
                      className={inputClass}
                      value={chosen}
                      onChange={(e) => setEnvId(e.target.value)}
                    >
                      {live.map((e) => (
                        <option key={e.env_id} value={e.env_id}>
                          {e.env_id} ({e.branch})
                        </option>
                      ))}
                    </select>
                  </Field>
                </div>
                <Field label="Run">
                  <select
                    className={inputClass}
                    value={kind}
                    onChange={(e) => setKind(e.target.value === "load" ? "load" : "agents")}
                  >
                    <option value="agents">Tasks</option>
                    <option value="load">Load test</option>
                  </select>
                </Field>
              </div>
              {/* The knobs for the chosen run. Every one is optional: left
                  blank it is not sent, so the command falls back to its own
                  default rather than to a zero. */}
              {kind === "agents" ? (
                <div className="mt-3 grid gap-3 sm:grid-cols-4">
                  <Field label="Scope">
                    <select className={inputClass} value={scope} onChange={(e) => {
                      setScope(e.target.value);
                      setWorkflows("");
                    }}>
                      <option value="change">This change</option>
                      <option value="app">Whole app</option>
                      <option value="feature">One feature</option>
                      <option value="names">Named tasks or checks</option>
                    </select>
                  </Field>
                  {(scope === "feature" || scope === "names") && (
                    <div className="sm:col-span-3">
                      <Field label={scope === "feature" ? "Feature" : "Tasks or checks"}>
                        <input
                          className={inputClass}
                          value={workflows}
                          onChange={(e) => setWorkflows(e.target.value)}
                          required
                          placeholder={scope === "feature" ? "profile" : "sign-up, checkout"}
                        />
                      </Field>
                    </div>
                  )}
                </div>
              ) : (
                <div className="mt-3 grid gap-3 sm:grid-cols-4">
                  <Field label="Seconds">
                    <input
                      className={inputClass}
                      inputMode="numeric"
                      value={seconds}
                      onChange={(e) => setSeconds(e.target.value)}
                      placeholder="60"
                    />
                  </Field>
                  <Field label="Scale">
                    <input
                      className={inputClass}
                      inputMode="decimal"
                      value={scale}
                      onChange={(e) => setScale(e.target.value)}
                      placeholder="1"
                    />
                  </Field>
                  <Field label="Concurrency">
                    <input
                      className={inputClass}
                      inputMode="numeric"
                      value={concurrency}
                      onChange={(e) => setConcurrency(e.target.value)}
                      placeholder="auto"
                    />
                  </Field>
                  <Field label="Seed">
                    <input
                      className={inputClass}
                      inputMode="numeric"
                      value={seed}
                      onChange={(e) => setSeed(e.target.value)}
                      placeholder="any number"
                    />
                  </Field>
                </div>
              )}
              <div className="mt-4">
                <Button type="submit" variant="primary" busy={busy}>
                  {busy ? "Asking" : "Start"}
                </Button>
              </div>
              {/* Under the row rather than in a Field: a hint inside one grid
                  cell makes it taller, and items-end then lifts that input
                  clear of the ones beside it. */}
              {error ? (
                <p role="alert" className="mt-2.5 text-[12px] leading-5 text-fail">
                  {error}
                </p>
              ) : (
                <p role={asked ? "status" : undefined} className="mt-2.5 text-[12px] leading-5 text-dim">
                  {asked ??
                    (kind === "agents"
                      ? "If the change cannot be determined, Tasks tests the whole app. A feature such as profile includes profile-save. Separate individual names with commas."
                      : "Every field is optional. A run lasts one minute by default. Scale multiplies production's rate, and concurrency caps requests in flight. The same seed sends the same sequence.")}
                </p>
              )}
            </form>
          );
        }}
      </Loaded>
    </Card>
  );
}

function Runs() {
  const session = useSessionContext();
  const params = useSearchParams();
  const router = useRouter();
  const selected = params.get("run");
  // The Details link on a GitHub check arrives as
  // ?pr=<number>&commit=<sha>&repository=<owner/name>.
  // The report for that commit names its environment, and the run shown under
  // it is that environment's, found by PullRequestReport. Not the list below:
  // it is only the newest fifty runs, and a pull request number is only unique
  // inside one repository.
  const prParam = params.get("pr");
  const prNumber = prParam !== null && /^\d+$/.test(prParam) ? Number(prParam) : null;
  const commit = params.get("commit");
  const repository = params.get("repository");
  // `runs.recent` names its cursor `before` and returns `nextCursor`, which is
  // not the pair `environments.list` uses, so the adapter is here rather than
  // in the hook.
  const state = usePages<Run>(
    async (cursor) => {
      const page = await query<{ runs: Run[]; nextCursor: string | null }>("runs.recent", {
        limit: 50,
        ...(cursor === null ? {} : { before: cursor }),
      });
      return { rows: page.runs, next: page.nextCursor };
    },
    [],
  );
  const rows = state.data ?? [];

  // The same rule as the detail, over the list: ask again only while a row on
  // it can still change. A list of finished runs is a list that will not move,
  // and polling one is a request every six seconds forever on a tab somebody
  // left open. Hooks run before the two early returns below because they have
  // to, so the condition carries the "is this list even on screen" part.
  const view = params.get("view") === "checks" ? "checks" : "runs";
  useInterval(
    selected === null && prNumber === null && view === "runs" && rows.some((r) => runIsInFlight(r.state)),
    POLL_MS,
    state.reload,
  );

  if (selected) {
    return (
      <Page title="Run" lede="The results and files from this run.">
        <Detail runId={selected} moment={momentOf(params)} onClose={() => router.push("/runs")} />
      </Page>
    );
  }

  if (prNumber !== null) {
    return (
      <Page title="Run" lede={`The results for pull request #${prNumber}.`}>
        <div className="space-y-6">
          <PullRequestReport
            pr={prNumber}
            commit={commit}
            repository={repository}
            listed={rows}
            onClose={() => router.push("/runs")}
          />
        </div>
      </Page>
    );
  }

  // Two ways to read the same runs, on one page: each run, or each check.
  const views = (
    <div className="mb-6">
      <Choices<"runs" | "checks">
        label="What to list"
        value={view}
        options={[
          { key: "runs", label: "By run" },
          { key: "checks", label: "By check" },
        ]}
        onChange={(next) => router.push(next === "checks" ? "/runs?view=checks" : "/runs")}
      />
    </div>
  );

  if (view === "checks") {
    return (
      <Page title="Runs" lede="Every check across the last runs: what fails, and since when.">
        {views}
        <Checks />
      </Page>
    );
  }

  return (
    <Page
      title="Runs"
      lede="Every time Antifailure tested an app copy, newest first. A run with a failed result found a problem."
    >
      {views}
      {may(session.data?.role, "agents.run") ? (
        <div className="mb-6">
          <Start onStarted={state.reload} />
        </div>
      ) : null}

      <Card title="Recent runs">
        <Loaded state={state} skeleton={<TableSkeleton rows={6} cols={5} />}>
          {(data) =>
            data.length === 0 ? (
              <Empty title="No runs yet" action={<LinkButton href="/cli#first-run" variant="secondary">Run your first task</LinkButton>}>
                Run the tasks in antifailure.yaml, and the results appear here.
              </Empty>
            ) : (
              <>
              <TableWrap>
                <Table>
                  <thead>
                    <tr>
                      <Th>Kind</Th>
                      <Th>Repository</Th>
                      <Th>App copy</Th>
                      <Th>State</Th>
                      <Th numeric>Results</Th>
                      <Th>Started</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.map((r) => {
                      const summary = recentRunSummary({
                        total: Number(r.verdicts ?? 0),
                        passing: Number(r.passing ?? 0),
                        failing: Number(r.failing ?? 0),
                        proved: Number(r.proved ?? 0),
                      });
                      return (
                        <Row key={r.id} onClick={() => router.push(`/runs?run=${r.id}`)}>
                          <Td>
                            <CellLink href={`/runs?run=${r.id}`}>{runKindWord(r.kind)}</CellLink>
                          </Td>
                          <Td label="Repository">{r.repository}</Td>
                          <Td label="App copy" mono>{r.env_id}</Td>
                          <Td label="State">
                            <Badge tone={toneFor(r.state)}>{wordFor(r.state)}</Badge>
                          </Td>
                          <Td label="Results" numeric>
                            {summary === null ? (
                              <span className="text-dim">--</span>
                            ) : (
                              <span className={verdictTone[summary.tone]}>{summary.text}</span>
                            )}
                          </Td>
                          <Td label="Started">
                            <When value={r.started_at ?? r.created_at} />
                          </Td>
                        </Row>
                      );
                    })}
                  </tbody>
                </Table>
              </TableWrap>
              <More
                shown={data.length}
                noun={{ one: "run", many: "runs" }}
                hasMore={state.hasMore}
                busy={state.busy}
                error={state.moreError}
                onMore={state.more}
              />
              </>
            )
          }
        </Loaded>
      </Card>
    </Page>
  );
}

export default function RunsPage() {
  return (
    <Suspense
      fallback={
        <Page title="Runs">
          <Card title="Recent runs">
            <TableSkeleton rows={6} cols={5} />
          </Card>
        </Page>
      }
    >
      <Runs />
    </Suspense>
  );
}
