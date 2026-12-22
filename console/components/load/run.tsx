"use client";

import { useState } from "react";
import { may } from "@/lib/roles";
import { useSessionContext } from "@/components/session";
import { Button, Card, CellLink, Empty, When } from "@/components/ui";
import {
  Fact,
  Facts,
  KindMark,
  LatencyLadder,
  StateBadge,
  VerdictBadge,
  VerdictNote,
} from "@/components/load/primitives";
import {
  CancelState,
  ErrorReasons,
  EvidenceList,
  RefusedRoutes,
  ResultSummary,
  Routes,
  Thresholds,
} from "@/components/load/results";
import { Command, LoadError, PartialNotice, RunSkeleton } from "@/components/load/states";
import { POLL_MS, StaleNotice, useInterval, useLive } from "@/components/load/polling";
import {
  COMMAND_FACTS,
  KIND_FACTS,
  STATE_FACTS,
  cancelRun,
  duration,
  hasLatency,
  inspectRun,
  isRunning,
  isTerminal,
  retryRun,
  verdictContradiction,
  whatDecidedIt,
  type Kind,
  type RunDetail,
} from "@/lib/load";


/**
 * Whether this kind of run measures a latency and a set of failure reasons,
 * which decides whether the ladder and the error breakdown are tables that
 * apply or tables of dashes.
 *
 * Typed as Kind rather than as string, and that is the whole fix. It took a
 * string, so nothing made it grow when the enum did: a SQL workload, which
 * measures a transaction latency and counts deadlocks by reason, fell through
 * to false and had both of its tables hidden with no error anywhere. A union
 * makes a new kind a decision somebody has to write down.
 */
function measuresLatency(kind: Kind | null): boolean {
  switch (kind) {
    case "observed_load":
    case "http_scenario":
    // A transaction rather than a request, and the ladder is the same ladder.
    // The percentiles live in the same columns for the same reason.
    case "sql_workload":
      return true;
    case "browser_workflow":
    case "exploration":
    case null:
      return false;
  }
}

/**
 * When each thing happened, and what has not happened yet.
 *
 * The deadline is here rather than hidden, because it is the difference
 * between a run that is late and a run that is over. A run passes it and
 * becomes abandoned, which is not a failure, and somebody watching a slow run
 * is owed the moment that will happen.
 */
function Timeline({ run }: { run: RunDetail["run"] }) {
  return (
    <Facts columns={3}>
      <Fact label="Requested">
        <When value={run.requestedAt} />
      </Fact>
      <Fact label="Sent to GitHub">
        {run.dispatchedAt ? (
          <When value={run.dispatchedAt} />
        ) : (
          <span className="text-muted">GitHub was never asked</span>
        )}
      </Fact>
      <Fact label="Picked up">
        {run.acceptedAt ? (
          <When value={run.acceptedAt} />
        ) : (
          <span className="text-muted">not yet</span>
        )}
      </Fact>
      <Fact label="Started">
        {run.startedAt ? <When value={run.startedAt} /> : <span className="text-muted">not yet</span>}
      </Fact>
      <Fact label="Finished">
        {run.finishedAt ? (
          <When value={run.finishedAt} />
        ) : (
          <span className="text-muted">not yet</span>
        )}
      </Fact>
      {/* Only where it still means something. While a run is going it is the
          moment it stops being late and starts being abandoned, and on an
          abandoned run it is the moment that happened. On a run that reported,
          it is a deadline nothing came near and printing it invites a reader to
          work out whether it mattered. */}
      {isRunning(run.state) || run.state === "abandoned" ? (
        <Fact label={isRunning(run.state) ? "Gives up at" : "The deadline passed"}>
          <When value={run.deadlineAt} />
        </Fact>
      ) : null}
    </Facts>
  );
}

/** Where the run came from and where it ran, which is what makes it
 *  reproducible by anybody other than the person who started it. */
function Provenance({ run }: { run: RunDetail["run"] }) {
  return (
    <Facts columns={3}>
      <Fact label="Environment">
        {run.envId ? <code className="break-all font-mono text-[12.5px]">{run.envId}</code> : "--"}
      </Fact>
      <Fact label="Repository">{run.repository ?? "--"}</Fact>
      <Fact label="Branch">
        {run.gitRef ? <code className="break-all font-mono text-[12.5px]">{run.gitRef}</code> : "--"}
      </Fact>
      <Fact label="Version">{run.version === null ? "--" : `v${run.version}`}</Fact>
      <Fact label="Attempt">
        {run.attempt === null ? "--" : run.attempt === 1 ? "The first" : `Number ${run.attempt}`}
      </Fact>
      <Fact label="Config digest">
        {run.manifestDigest ? (
          <code className="break-all font-mono text-[11.5px]">
            {run.manifestDigest.slice(0, 16)}
          </code>
        ) : (
          <span className="text-muted">not recorded</span>
        )}
      </Fact>
    </Facts>
  );
}

/**
 * Why nothing has reported, when nothing has.
 *
 * Three situations that look identical on the badge and are completely
 * different to act on, told apart by two timestamps the row already carries.
 *
 * NEVER CLAIMED is the one worth writing. `af` does the work with or without a
 * token: an environment comes up, the agents run, the report is written. What
 * the token decides is whether any of it is REPORTED. Unset, the engine claims
 * no hosted run and sends no events, so a run started from this console is
 * dispatched, actually runs, and ends abandoned at its deadline having done
 * everything asked of it. That is a support ticket that answers itself if the
 * screen says so, and it is the commonest way this page will be wrong about a
 * customer's software.
 *
 * CLAIMED THEN SILENT is deliberately vaguer, because the truth is vaguer. An
 * engine that loses its lease stops and says nothing on purpose, rather than
 * ending a run a second engine is now doing and destroying that engine's
 * measurements. So a lost lease and a dead runner are indistinguishable from
 * here, and the console says which two things it cannot tell apart rather than
 * picking one. Only the control plane can separate them, because only it holds
 * the lease.
 *
 * WAITING is the state nobody designed for: dispatched, not yet claimed. It is
 * neither running nor an error, and drawn as neither it reads as a hang. So it
 * says out loud that a minute or two is ordinary and what it means when it is
 * longer.
 */
function WhyNothingYet({ run }: { run: RunDetail["run"] }) {
  const claimed = run.acceptedAt !== null;
  const waiting = run.state === "requested" && run.dispatchedAt !== null;
  const abandoned = run.state === "abandoned";
  if (!waiting && !abandoned) return null;

  const token = (
    <>
      <code className="font-mono text-[12px]">af</code> runs without a token, but reports
      nothing here, so the run shows as abandoned. Create a token with{" "}
      <code className="font-mono text-[12px]">af token create ci</code>. Save it in this
      repository&apos;s secrets as{" "}
      <code className="font-mono text-[12px]">AF_CONTROL_PLANE_TOKEN</code>.
    </>
  );

  if (waiting) {
    return (
      <div className="border-t border-rule px-4 py-3">
        <p className="max-w-[74ch] text-[12.5px] leading-6 text-muted">
          Waiting for GitHub Actions to start. This usually takes a minute or two. If it takes
          much longer, check the token. {token}
        </p>
      </div>
    );
  }

  return (
    <div className="border-t border-rule bg-[rgba(138,90,0,0.07)] px-4 py-3">
      <p role="status" className="max-w-[74ch] text-[12.5px] leading-6 text-warn">
        {claimed ? (
          <>
            This run was picked up and then stopped reporting. Its runner may have died, or
            another runner may have taken over. Check the Actions run for this branch.
          </>
        ) : (
          <>Nothing picked up this run. {token}</>
        )}
      </p>
    </div>
  );
}

export function RunView({
  runId,
  onClose,
  onOpenRun,
  onOpenWorkload,
}: {
  runId: string;
  onClose: () => void;
  onOpenRun: (id: string) => void;
  onOpenWorkload: (slug: string) => void;
}) {
  const session = useSessionContext();
  const csrf = session.data?.csrfToken ?? "";
  const canRun = may(session.data?.role, "workloads.run");

  // useLive rather than useApi: a refresh must not blank a screen that is
  // already showing results, and a failed refresh must not throw them away.
  const state = useLive<RunDetail | null>(() => inspectRun(runId), [runId]);
  const detail = state.data;

  const [acting, setActing] = useState<"cancel" | "retry" | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [note, setNote] = useState<string | null>(null);
  /** Set the moment a stop is requested, so the button reflects it without
   *  waiting a poll interval. Rolled back if the server refuses. */
  const [stopping, setStopping] = useState(false);

  useInterval(detail !== null && isRunning(detail.run.state), POLL_MS, state.reload);

  if (state.status === "error" && state.error) {
    return (
      <LoadError
        error={state.error}
        retry={state.reload}
        back={<Button onClick={onClose}>Back to Load</Button>}
      />
    );
  }
  if (state.status === "loading") return <RunSkeleton />;
  if (detail === null || detail === undefined) {
    return (
      <Empty title="That run is not here" action={<Button onClick={onClose}>Back to Load</Button>}>
        This run does not exist, or it belongs to another organization.
      </Empty>
    );
  }

  const run = detail.run;
  const result = detail.result;
  const contradiction = verdictContradiction(run.verdict, detail.thresholds);
  const decided = whatDecidedIt(run.verdict, detail.thresholds);
  const traffic = measuresLatency(run.kind);
  const sql = run.kind === "sql_workload";
  const stopRequested = run.cancelRequestedAt !== null || stopping;

  return (
    <div className="space-y-6">
      {/* Above the cards, because it changes what every number under it means.
          Only rendered when a refresh has actually failed: a notice that
          appears every six seconds is one people stop reading. */}
      {state.refreshError ? (
        <StaleNotice
          message={state.refreshError}
          updatedAt={state.updatedAt}
          onRetry={state.reload}
          retrying={state.refreshing}
        />
      ) : null}

      <Card
        title={run.workloadSlug ? `Run of ${run.workloadSlug}` : "Run"}
        note={run.id}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {run.workloadSlug ? (
              <Button onClick={() => onOpenWorkload(run.workloadSlug as string)}>
                Open the workload
              </Button>
            ) : null}
            {canRun && isRunning(run.state) ? (
              <Button
                variant="danger"
                busy={acting === "cancel"}
                disabled={stopRequested}
                onClick={async () => {
                  setActing("cancel");
                  setActionError(null);
                  setNote(null);
                  // Optimistic: the button reflects the request immediately
                  // rather than after the next poll, and rolls back on refusal.
                  setStopping(true);
                  try {
                    const stopped = await cancelRun({ runId: run.id }, csrf);
                    setNote(
                      stopped.stopped
                        ? "Nothing had picked up this run, so it is stopped now."
                        : stopped.alreadyRequested
                          ? "This run was already asked to stop. Nothing changed."
                          : "Stop requested. The runner confirms it below when it stops. The request expires if nothing answers.",
                    );
                    state.reload();
                  } catch (e) {
                    setStopping(false);
                    setActionError(e instanceof Error ? e.message : "That did not work.");
                  } finally {
                    setActing(null);
                  }
                }}
              >
                {stopRequested ? "Stopping" : "Stop this run"}
              </Button>
            ) : null}
            {canRun && isTerminal(run.state) && run.supersededBy === null ? (
              <Button
                busy={acting === "retry"}
                onClick={async () => {
                  setActing("retry");
                  setActionError(null);
                  setNote(null);
                  try {
                    const next = await retryRun(run.id, csrf);
                    setNote(
                      next.runId
                        ? `Started again as ${next.runId}. It runs the same version.`
                        : "Started again. It appears in the list once a runner picks it up.",
                    );
                    state.reload();
                  } catch (e) {
                    setActionError(e instanceof Error ? e.message : "That did not work.");
                  } finally {
                    setActing(null);
                  }
                }}
              >
                {acting === "retry" ? "Starting" : "Run it again"}
              </Button>
            ) : null}
            <Button onClick={onClose}>Close</Button>
          </div>
        }
      >
        <div className="border-b border-rule px-4 py-4">
          <div className="flex flex-wrap items-center gap-3">
            <VerdictBadge verdict={run.verdict} />
            <StateBadge state={run.state} />
            {run.kind ? <KindMark kind={run.kind} /> : null}
          </div>

          {/* What happened to THIS run first, then what its state means, and
              the second only when it adds something.

              The control plane records a detail on an abandoned run that says
              the same thing this console's own sentence about `abandoned`
              says, so printing both was a stutter: two paragraphs, one fact.
              The row's detail wins because it is specific, and it can also
              carry something the state cannot, such as a dispatch GitHub
              refused. `succeeded` is the exception and keeps its sentence
              either way, because there the point is that the state is not the
              verdict, which no detail is going to say.

              text-pretty: these sit one under the other at one measure, and
              the last line of the second was a single word. */}
          {run.detail ? (
            <p className="mt-2 max-w-[70ch] text-pretty text-[12.5px] leading-6 text-muted">
              {run.detail}
            </p>
          ) : null}
          {/* The fallback, and only the fallback.
              The engine now names the breach in the manifest's own units, so
              `detail` is the explanation whenever there is one and this must
              not restate it in different words beside it. It is kept because
              the engine's own sentence is written per kind and only the mix
              path was fixed: a run that fails with no detail is still
              reachable, and a red verdict with nothing next to it is the worst
              version of a failure state. The pair is exhaustive by
              construction, so the header cannot be a bare badge. */}
          {run.detail === null && decided ? (
            <p className="mt-2 max-w-[70ch] text-pretty text-[12.5px] leading-6 text-ink">
              {decided}
            </p>
          ) : null}
          {run.detail === null || run.state === "succeeded" ? (
            <p className="mt-2 max-w-[70ch] text-pretty text-[12.5px] leading-6 text-muted">
              {STATE_FACTS[run.state].meaning}
            </p>
          ) : null}
          <VerdictNote verdict={run.verdict} />
          {run.failureCode ? (
            <p className="mt-2 text-[12.5px] leading-6 text-muted">
              Error code{" "}
              <code className="font-mono text-[12px] text-ink">{run.failureCode}</code>, as the runner reported it.
            </p>
          ) : null}

          {run.retryOf || run.supersededBy ? (
            <p className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-1 text-[12.5px] leading-6 text-muted">
              {run.retryOf ? (
                <span>
                  A retry of{" "}
                  <button
                    type="button"
                    onClick={() => onOpenRun(run.retryOf as string)}
                    className="font-mono text-[12px] text-ink underline decoration-[rgba(16,16,16,0.25)] underline-offset-4 hover:decoration-ink"
                  >
                    {run.retryOf}
                  </button>
                </span>
              ) : null}
              {run.supersededBy ? (
                <span>
                  Already retried, as{" "}
                  <button
                    type="button"
                    onClick={() => onOpenRun(run.supersededBy as string)}
                    className="font-mono text-[12px] text-ink underline decoration-[rgba(16,16,16,0.25)] underline-offset-4 hover:decoration-ink"
                  >
                    {run.supersededBy}
                  </button>
                  . To try again, retry that one.
                </span>
              ) : null}
            </p>
          ) : null}

          {isRunning(run.state) ? (
            // Said in words rather than shown as something that moves. A
            // reader who wants it sooner has a button; one who does not is not
            // being waved at.
            <p className="mt-3 text-[12px] text-dim">
              Checking again every {POLL_MS / 1000} seconds.
            </p>
          ) : null}

          {actionError ? (
            <p role="alert" className="mt-3 max-w-[74ch] text-[12.5px] leading-6 text-fail">
              {actionError}
            </p>
          ) : note ? (
            <p role="status" className="mt-3 max-w-[74ch] text-[12.5px] leading-6 text-muted">
              {note}
            </p>
          ) : null}
        </div>
        <Provenance run={run} />
        <div className="border-t border-rule">
          <Timeline run={run} />
        </div>
        <WhyNothingYet run={run} />
      </Card>

      {detail.cancel ? (
        <Card title="The stop request" note="The runner has to confirm a stop.">
          <CancelState
            state={detail.cancel.state}
            outcome={detail.cancel.outcome}
            detail={detail.cancel.detail}
            requestedAt={detail.cancel.requestedAt}
            acknowledgedAt={detail.cancel.acknowledgedAt}
            label={COMMAND_FACTS[detail.cancel.state].label}
            meaning={COMMAND_FACTS[detail.cancel.state].meaning}
          />
        </Card>
      ) : null}

      {result === null ? (
        <Card title="Results">
          <Empty title={isRunning(run.state) ? "Nothing reported yet" : "Nothing was reported"}>
            {isRunning(run.state)
              ? "The results appear here when the run ends."
              : run.state === "abandoned"
                ? "Nothing reported on this run, so there are no results to show."
                : "This run ended without storing any measurements."}
          </Empty>
        </Card>
      ) : (
        <>
          <Card
            title="What it measured"
            note={
              result.source
                ? `${KIND_FACTS[result.kind].measures} The traffic mix came from ${result.source}.`
                : KIND_FACTS[result.kind].measures
            }
          >
            {run.state === "cancelled" || run.state === "timed_out" ? (
              <PartialNotice reason={run.state} />
            ) : null}
            <ResultSummary result={result} />
            <RefusedRoutes routes={result.refusedRoutes} />
          </Card>

          {traffic ? (
            <Card
              title="Latency"
              note={
                sql
                  ? "The time each committed transaction took, without think time."
                  : "Response times across the whole run."
              }
            >
              {hasLatency(result.latency) ? (
                <LatencyLadder latency={result.latency} />
              ) : (
                <Empty title="No latency recorded">
                  This run stored no latency percentiles.
                </Empty>
              )}
            </Card>
          ) : null}

          {traffic ? (
            <Card
              title="Errors"
              note={
                sql
                  ? "Grouped by reason, such as a deadlock or a constraint violation."
                  : "Grouped by reason, such as a timeout or a refused connection."
              }
            >
              <ErrorReasons result={result} />
            </Card>
          ) : null}

          <Card
            title="Thresholds"
            note={
              run.verdict === null
                ? "This run reached no overall result."
                : "The limits set in antifailure.yaml, and whether each one held."
            }
          >
            {/* A contradiction between the verdict and the table under it is
                said out loud rather than left to be noticed. The console cannot
                correct a verdict the control plane recorded, but a nightly
                corpus in this product once reported six passing workflows
                having never reached an agent, and presenting that combination
                quietly is how it survives. */}
            {contradiction ? (
              <p
                role="alert"
                className="border-b border-rule bg-[rgba(138,90,0,0.07)] px-4 py-2.5 text-[12.5px] leading-6 text-warn"
              >
                {contradiction}
              </p>
            ) : null}
            <Thresholds thresholds={detail.thresholds} />
          </Card>

          {traffic || detail.routes.length > 0 ? (
            <Card
              title={sql ? "Statements" : "Routes"}
              note={
                sql
                  ? "Every statement that ran, slowest first, compared with its recorded mean where there is one."
                  : "Compared with production's p95, worst regression first."
              }
            >
              <Routes routes={detail.routes} />
            </Card>
          ) : null}

          <Card title="Evidence" note="Files from this run, and whether you can still open them.">
            <EvidenceList evidence={detail.evidence} />
          </Card>

          <Card
            title="Reproduce this run"
            note={
              result.durationMs === null
                ? undefined
                : `It took ${duration(result.durationMs)} the first time.`
            }
          >
            <Command command={run.reproduceCommand} />
          </Card>
        </>
      )}
    </div>
  );
}
