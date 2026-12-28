"use client";

import { runKindWord, wordFor } from "@/lib/tone";
import { Suspense } from "react";
import Link from "next/link";
import { useSearchParams } from "next/navigation";
import {
  Badge,
  Card,
  CardSkeleton,
  Empty,
  LinkButton,
  Loaded,
  Page,
  When,
} from "@/components/ui";
import {
  AdminPage,
  DataTable,
  EmptyList,
  Facts,
  StatusChip,
  type Fact,
} from "@/components/admin/primitives";
import { bytes } from "@/lib/format";
import { duration, runStateOf, verdictOf } from "@/lib/loadshapes";
import { RunOutcome } from "@/components/load/primitives";
import { expiryPhrase, stateBeside, toneForStanding, type RunStanding } from "@/lib/productshapes";
import {
  useTwin,
  type TwinDetail,
  type TwinRunSummary,
  type TwinTeardown,
  type TwinWorkloadSummary,
} from "@/lib/admin-product";

/**
 * One twin, and everything hanging off it.
 *
 * A QUERY STRING rather than /admin/product/twins/[id], because the console is
 * a static export and a dynamic segment cannot be exported without knowing
 * every id at build time. next.config.ts says so outright.
 *
 * THE ORDER OF THE PANELS IS THE ORDER THE QUESTIONS ARE ASKED. What is it and
 * whose is it. What data was it built from and was that data ever verified.
 * What has run on it. Has anybody already asked for it to go away. The last one
 * is on the page because an operator who cannot see a pending teardown asks for
 * a second one, and two requests against one environment is how a queue starts
 * fighting itself.
 */
export default function ProductTwinDetailPage() {
  return (
    // useSearchParams needs a boundary in an exported app, and the fallback is
    // the shape of the page rather than a spinner, so the layout does not jump
    // when the id resolves.
    <Suspense
      fallback={
        <Page title="App copy">
          <CardSkeleton count={2} />
        </Page>
      }
    >
      <TwinDetailView />
    </Suspense>
  );
}

function TwinDetailView() {
  const params = useSearchParams();
  const id = params.get("id");
  const state = useTwin(id ?? "");

  if (!id) {
    return (
      <AdminPage title="App copy" lede="One temporary copy of a customer's app, and the runs on it.">
        <Card>
          <Empty
            title="No app copy named"
            action={<LinkButton href="/admin/product/twins">Open the app copy list</LinkButton>}
          >
            This page needs an app copy in its address. Open one from the list.
          </Empty>
        </Card>
      </AdminPage>
    );
  }

  return (
    <Loaded
      state={state}
      framed
      skeleton={
        <Page title="App copy">
          <CardSkeleton count={3} />
        </Page>
      }
    >
      {(twin) => <TwinBody twin={twin} />}
    </Loaded>
  );
}

function TwinBody({ twin }: { twin: TwinDetail }) {
  const facts: Fact[] = [
    {
      label: "Organization",
      value: (
        <Link
          href={`/admin/customers/users/organization?org=${encodeURIComponent(twin.orgSlug)}`}
          className="inline-flex min-h-11 items-center underline decoration-transparent underline-offset-4 hover:decoration-[rgba(16,16,16,0.35)] sm:min-h-0"
        >
          {twin.orgName} <span className="ml-1.5 font-mono text-[12px] text-muted">{twin.orgSlug}</span>
        </Link>
      ),
    },
    { label: "Repository", value: twin.repository, mono: true },
    {
      label: "Branch",
      value: (
        <span>
          <span className="font-mono text-[12px]">{twin.branch}</span>
          {twin.defaultBranch === twin.branch ? (
            <span className="ml-2 text-[12px] text-muted">the default branch</span>
          ) : null}
        </span>
      ),
    },
    {
      label: "Pull request",
      value: twin.pullRequest === null ? null : `Number ${twin.pullRequest}`,
    },
    {
      label: "State",
      value: (
        <span className="flex flex-wrap items-center gap-1.5">
          <StatusChip value={twin.state} />
          {twin.tornDownAt ? <Badge tone="neutral">deleted</Badge> : null}
        </span>
      ),
    },
    {
      label: "Preview address",
      value: twin.previewUrl ? (
        // rel on an outbound link to a customer's own environment. It is not
        // this console's origin and it is not trusted with a window handle.
        <a
          href={twin.previewUrl}
          rel="noreferrer noopener"
          target="_blank"
          className="inline-flex min-h-11 items-center break-words underline decoration-[rgba(16,16,16,0.25)] underline-offset-4 hover:decoration-ink sm:min-h-0"
        >
          {twin.previewUrl}
        </a>
      ) : null,
    },
    { label: "Runs on", value: twin.runtime, mono: true },
    { label: "App copy id", value: twin.envId, mono: true },
    { label: "Created by", value: twin.createdBy, mono: true },
    { label: "Created", value: <When value={twin.createdAt} /> },
    { label: "Last event applied", value: <When value={twin.updatedAt} /> },
    {
      label: "Expiry",
      value: (
        <span className={twin.tornDownAt === null && isOverdue(twin) ? "text-warn" : undefined}>
          {expiryPhrase(twin.expiresAt)}
          {twin.expiresAt ? (
            <span className="ml-2 text-[12px] text-muted">
              <When value={twin.expiresAt} />
            </span>
          ) : null}
        </span>
      ),
    },
    { label: "Deleted", value: twin.tornDownAt ? <When value={twin.tornDownAt} /> : null },
    {
      label: "Last event number",
      // Tabular, because it is a number somebody compares against the one in a
      // log line. Events arrive out of order and this is what the row last
      // believed.
      value: <span className="tnum">{twin.lastSequence.toLocaleString()}</span>,
    },
  ];

  return (
    <AdminPage
      title={twin.envId}
      lede={`${twin.repository} on ${twin.branch}, owned by ${twin.orgSlug}.`}
      actions={
        // Two links because the question widens. "Why did this one fail" is
        // answered on the twin; "is the whole tenant failing" is the next
        // thing somebody asks and is a different query.
        <span className="flex flex-wrap items-center gap-2">
          <LinkButton
            variant="secondary"
            href={
              `/admin/product/runs?org=${encodeURIComponent(twin.orgId)}` +
              `&slug=${encodeURIComponent(twin.orgSlug)}`
            }
          >
            Every run for {twin.orgSlug}
          </LinkButton>
          <LinkButton href={`/admin/product/runs?environmentId=${encodeURIComponent(twin.id)}`}>
            Every run on this app copy
          </LinkButton>
        </span>
      }
    >
      <div className="space-y-6">
        <Card title="This app copy">
          <Facts facts={facts} />
        </Card>

        <Card
          title="Database copy"
          note="The database copy this app copy started from."
        >
          {twin.goldenVersion === null ? (
            <Empty title="This app copy names no database copy">
              An app copy shows this after its first scan is reported.
            </Empty>
          ) : twin.golden === null ? (
            <Empty title="No record of that version">
              The app copy names <span className="font-mono text-[12px]">{twin.goldenVersion}</span> but no such database copy was reported here. Nothing has failed, and the copy may still have passed its scan.
            </Empty>
          ) : (
            <Facts
              facts={[
                { label: "Version", value: twin.golden.version, mono: true },
                {
                  label: "Scan for personal data",
                  value: twin.golden.verified ? (
                    <Badge tone="pass">passed</Badge>
                  ) : (
                    <span className="flex flex-wrap items-center gap-2">
                      <Badge tone="warn">not passed</Badge>
                      <span className="text-[12.5px] text-muted">
                        No passed scan was reported for this copy.
                      </span>
                    </span>
                  ),
                },
                { label: "Source digest", value: twin.golden.sourceDigest, mono: true },
                { label: "Masking rules digest", value: twin.golden.rulesDigest, mono: true },
                { label: "Size", value: bytes(twin.golden.sizeBytes) },
                { label: "Scanned", value: <When value={twin.golden.createdAt} /> },
              ]}
            />
          )}
        </Card>

        <Card
          title="Agent runs"
          note="The twenty most recent. A finished run may still have failed."
        >
          <DataTable
            columns={AGENT_COLUMNS}
            rows={twin.runs}
            keyOf={(r) => r.id}
            href={(r) => `/admin/product/runs/detail?kind=agent&id=${encodeURIComponent(r.id)}`}
            empty={
              <EmptyList title="No agent run on this app copy">
                Nothing has run on this app copy yet. For a pull request, the first run usually
                appears within a minute.
              </EmptyList>
            }
          />
        </Card>

        <Card title="Load runs" note="The twenty most recent.">
          <DataTable
            columns={LOAD_COLUMNS}
            rows={twin.workloadRuns}
            keyOf={(r) => r.id}
            href={(r) => `/admin/product/runs/detail?kind=load&id=${encodeURIComponent(r.id)}`}
            empty={
              <EmptyList title="No load run on this app copy">
                Load runs start only when somebody asks for one, and they appear here.
              </EmptyList>
            }
          />
        </Card>

        <Card
          title="Deletion requests"
          note="A request is sent first, and confirmed when the app copy is gone."
        >
          <DataTable
            columns={TEARDOWN_COLUMNS}
            rows={twin.teardowns}
            keyOf={(t) => t.id}
            empty={
              <EmptyList title="Nobody has asked to delete this app copy">
                No deletion was requested. If this app copy has expired, automatic cleanup has not
                reached it yet.
              </EmptyList>
            }
          />
        </Card>
      </div>
    </AdminPage>
  );
}

/**
 * The standing, with the run's own state word beside it only when they differ.
 *
 * When they agree there is nothing to reconcile, and "FAILED failed" or
 * "PASSED complete" said the same thing twice in two type sizes.
 */
function Outcome({ standing, state }: { standing: RunStanding; state: string }) {
  const word = stateBeside(standing, state, wordFor(state));
  return (
    <span className="flex flex-wrap items-center gap-1.5">
      <Badge tone={toneForStanding(standing)}>{standing}</Badge>
      {word === null ? null : <span className="text-[12px] text-muted">{word}</span>}
    </span>
  );
}

function isOverdue(twin: TwinDetail): boolean {
  if (twin.expiresAt === null) return false;
  return new Date(twin.expiresAt).getTime() < Date.now();
}

const AGENT_COLUMNS = [
  {
    key: "kind",
    header: "Run",
    cell: (r: TwinRunSummary) => (
      <span className="block min-w-0">
        <span className="block truncate font-medium text-ink">{runKindWord(r.kind)}</span>
        <span className="block truncate font-mono text-[12px] text-muted">{r.id.slice(0, 8)}</span>
      </span>
    ),
  },
  {
    key: "standing",
    header: "Outcome",
    cell: (r: TwinRunSummary) => <Outcome standing={r.standing} state={r.state} />,
  },
  {
    key: "verdicts",
    header: "Results",
    numeric: true,
    cell: (r: TwinRunSummary) =>
      r.verdicts === 0 ? (
        // Zero verdicts on a finished run is the answer, not a blank. A run
        // that reported nothing is exactly the exit-code-zero-over-nothing
        // case, so it is said in words rather than as a 0 beside a green chip.
        <span className="text-dim">none reported</span>
      ) : (
        // The passes, not everything that did not fail. A blocked or
        // unverified verdict did not pass, and `verdicts - failing` counted it
        // as if it had, so a run of five unverified verdicts read "5 of 5".
        `${r.passing} of ${r.verdicts}`
      ),
  },
  {
    key: "duration",
    header: "Took",
    numeric: true,
    cell: (r: TwinRunSummary) =>
      duration(
        r.startedAt && r.finishedAt
          ? new Date(r.finishedAt).getTime() - new Date(r.startedAt).getTime()
          : null,
      ),
  },
  {
    key: "when",
    header: "Started",
    cell: (r: TwinRunSummary) => <When value={r.startedAt ?? r.createdAt} />,
  },
];

const LOAD_COLUMNS = [
  {
    key: "workload",
    header: "Saved test",
    cell: (r: TwinWorkloadSummary) => (
      <span className="block truncate font-medium text-ink">{r.workload}</span>
    ),
  },
  {
    key: "verdict",
    header: "Result",
    cell: (r: TwinWorkloadSummary) => (
      <RunOutcome verdict={verdictOf(r.verdict)} state={runStateOf(r.state)} />
    ),
  },
  {
    key: "failure",
    header: "Failure",
    cell: (r: TwinWorkloadSummary) =>
      r.failureCode ? (
        <span className="font-mono text-[12px] text-fail">{r.failureCode}</span>
      ) : (
        <span className="text-dim">--</span>
      ),
  },
  {
    key: "when",
    header: "Requested",
    cell: (r: TwinWorkloadSummary) => <When value={r.requestedAt} />,
  },
];

const TEARDOWN_COLUMNS = [
  {
    key: "state",
    header: "Standing",
    cell: (t: TwinTeardown) => <StatusChip value={t.state} />,
  },
  { key: "reason", header: "Reason", cell: (t: TwinTeardown) => t.reason },
  {
    key: "attempts",
    header: "Attempts",
    numeric: true,
    cell: (t: TwinTeardown) => t.attempts.toLocaleString(),
  },
  {
    key: "error",
    header: "Last error",
    cell: (t: TwinTeardown) =>
      t.lastError ? (
        <span className="break-words text-[12.5px] text-fail">{t.lastError}</span>
      ) : (
        <span className="text-dim">--</span>
      ),
  },
  {
    key: "requested",
    header: "Asked",
    cell: (t: TwinTeardown) => <When value={t.requestedAt} />,
  },
  {
    key: "acknowledged",
    header: "Confirmed",
    cell: (t: TwinTeardown) =>
      t.acknowledgedAt ? (
        <When value={t.acknowledgedAt} />
      ) : (
        // Not a blank. A teardown that was recorded and never confirmed is a
        // real and common state, and it is the one worth seeing.
        <span className="text-muted">not yet</span>
      ),
  },
];
