"use client";

import Link from "next/link";
import { useState, type ReactNode } from "react";
import { Badge, Button, Confirm, Field, Page, inputClass } from "@/components/ui";
import { useSessionContext } from "@/components/session";
import { ApiError, apiHref, rest } from "@/lib/api";
import { readError } from "@/lib/wire";
import { answerLine, holdLine, earlierFailures, type ChangeRecord, type Commit } from "@/lib/changeshapes";
import { markTone, markWord } from "@/lib/checkshapes";
import { when } from "@/lib/format";
import { ReportMarkdown } from "@/lib/reportmarkdown";

export function Download({ path, format, disabled = false }: { path: string; format: "CSV" | "JSON"; disabled?: boolean }) {
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  async function download() {
    setBusy(true);
    setNotice("");
    try {
      const res = await fetch(apiHref(path), { credentials: "same-origin", cache: "no-store" });
      if (!res.ok) throw await readError(res);
      const url = URL.createObjectURL(await res.blob());
      const a = document.createElement("a");
      a.href = url;
      a.download = format === "CSV" ? "changes.csv" : `change-${path.split("/")[3]}.json`;
      a.click();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
      if (res.headers.get("X-Antifailure-Truncated") === "true") {
        setNotice("The file contains the newest 10,000 matches. Narrow the filters to export the rest.");
      }
    } catch (error) {
      setNotice(error instanceof ApiError ? error.message : "The download failed. Try again.");
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="flex flex-wrap items-center gap-2">
      <Button busy={busy} disabled={disabled} onClick={download}>{busy ? "Preparing file" : `Export ${format}`}</Button>
      {notice && <p role="status" className="max-w-[42ch] text-sm text-warn">{notice}</p>}
    </div>
  );
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="grid gap-2 border-t border-rule py-5 md:grid-cols-[12rem_1fr] md:gap-6">
      <h2 className="font-semibold tracking-extra-tight text-ink">{title}</h2>
      <div className="min-w-0 space-y-2">{children}</div>
    </section>
  );
}

function Run({ run, earlier = false }: { run: Commit; earlier?: boolean }) {
  const f = run.facts;
  return (
    <>
      {!earlier && f?.cut && <p className="mb-4 font-medium text-warn">Some entries were left out.</p>}
      {f ? (
        <>
          <Section title="What broke">
            {f.broke.length ? f.broke.map((b, i) => (
              <p key={i}><Badge tone={markTone(b.level)}>{markWord(b.level)}</Badge>{" "}
                {b.title}{b.count && b.count > 1 ? ` (${b.count})` : ""}</p>
            )) : <p>No failures or warnings listed.</p>}
          </Section>
          <Section title="What was not checked">
            {f.notChecked.length ? f.notChecked.map((gap, i) => (
              <p key={i}><strong className="font-medium">{gap.what}</strong> · {gap.reason}</p>
            )) : <p>No gaps listed.</p>}
          </Section>
          {f.older.length > 0 && (
            <Section title="Older problems">
              <p className="text-muted">The target branch shows these too, so this change did not cause them.</p>
              {f.older.map((o, i) => <p key={i}>{o.title}{o.count && o.count > 1 ? ` (${o.count})` : ""}</p>)}
            </Section>
          )}
          <Section title="What ran">
            {f.ran.length ? f.ran.map((item, i) => (
              <div key={i} className="flex items-baseline justify-between gap-3">
                <span><span className="text-muted">{item.kind} · </span>{item.name}</span>
                <Badge tone={markTone(item.result)}>{markWord(item.result)}</Badge>
              </div>
            )) : <p>No checks listed.</p>}
            {f.drafted && <p>Antifailure drafted the tasks for this run.</p>}
          </Section>
          <Section title="On what data">
            <p>{f.source} · {f.masking}</p>
            {(f.columns !== null || f.rows !== null) && (
              <p className="tnum text-muted">Columns checked {f.columns ?? "unknown"} · Rows sampled {f.rows?.toLocaleString("en-US") ?? "unknown"}</p>
            )}
            {f.note && <p>{f.note}</p>}
          </Section>
        </>
      ) : run.markdown ? (
        <div className="mb-6 space-y-3">
          <p>This run was made before records had parts.</p>
          <ReportMarkdown source={run.markdown} />
        </div>
      ) : <p className="mb-5">No report has arrived for this commit.</p>}
      <div className="mb-5 space-y-1 text-sm text-muted">
        <p>Commit <code className="text-ink">{run.headSha}</code> · Attempt {run.attempt ?? "unknown"}</p>
        <p>
          {run.queuedAt && `Queued ${when(run.queuedAt)}. `}
          {run.startedAt && `Started ${when(run.startedAt)}. `}
          {run.finishedAt && `Finished ${when(run.finishedAt)}.`}
        </p>
        {run.reportedBy && <p>Reported by {run.reportedBy}</p>}
        {run.detail && <p>{run.detail}</p>}
      </div>
    </>
  );
}

function Approve({ change, reload }: { change: ChangeRecord; reload: () => void }) {
  if (!change.canApprove) {
    if (change.reason) return <p>{change.reason}</p>;
    return change.pr.approvals.length ? null : <p>No approval was recorded.</p>;
  }

  return <ApprovalForm target={change.pr} onSaved={reload} />;
}

export function ApprovalForm({ target, onSaved }: {
  target: Pick<ChangeRecord["pr"], "id" | "headSha" | "baseRef" | "attempt">;
  onSaved: () => void;
}) {
  const csrf = useSessionContext().data?.csrfToken;
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState("");
  const [error, setError] = useState("");
  const { id, headSha, baseRef, attempt } = target;

  async function approve() {
    if (!csrf || busy) return;
    setBusy(true);
    setError("");
    try {
      await rest(`/enterprise/changes/${encodeURIComponent(id)}/approve`, {
        method: "POST", csrf, body: { headSha, baseRef, attempt, note: note.trim() || null },
      });
      setOpen(false);
      onSaved();
    } catch (e) {
      setError(e instanceof ApiError ? e.message : "Could not save approval. Try again.");
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="print:hidden">
      <Button variant="primary" disabled={!csrf} onClick={() => setOpen(true)}>Approve</Button>
      <Confirm open={open} title="Approve this commit?" confirmLabel="Approve" cancelLabel="Cancel"
        tone="primary" busy={busy} error={error} onConfirm={approve} onCancel={() => setOpen(false)}>
        <p>Approve attempt {attempt} of <code className="break-all">{headSha}</code> for merge
          into <code className="break-all">{baseRef}</code>?</p>
        <Field label="Note (optional)">
          <textarea className={inputClass} rows={3} maxLength={500} value={note}
            onChange={(event) => setNote(event.target.value)} />
        </Field>
      </Confirm>
    </div>
  );
}

export function RecordView({ change, preview, reload }: {
  change: ChangeRecord; preview?: string; reload?: () => void;
}) {
  const { pr, current, earlier, approvedBy, approvedAt, approvedSha } = change;
  const answer = holdLine(pr.approvalHold) ?? answerLine(
    current?.facts?.answer || pr.answer, current?.state || pr.result,
    current?.facts?.notChecked.length ?? pr.notChecked ?? 0,
  );
  return (
    <div className="change-record [overflow-wrap:anywhere]">
      <div className="mx-auto max-w-[1120px] px-5 pt-6 text-sm sm:px-8 lg:px-10 print:hidden">
        {preview ? (
          <p>{preview} Team keeps every record, with search and export. <Link className="underline" href="/plan">View plans</Link></p>
        ) : <Link className="underline underline-offset-4" href="/changes">All changes</Link>}
      </div>
      <Page title={`${pr.repository}#${pr.number} · ${pr.title}`}>
        <div className="text-[15px] leading-6 text-ink">
          <div className="mb-3 flex flex-wrap items-center gap-3">
            <Badge tone={answer.tone}>{answer.word}</Badge>
            <span className="text-muted">{pr.state} · {pr.branch} · {pr.author || "Author unknown"}</span>
          </div>
          {pr.failedEarlier > 0 && <p className="mb-4">{earlierFailures(pr.failedEarlier)}. See Earlier commits below.</p>}
          {current ? <Run run={current} /> : <p className="mb-5">No run recorded for <code>{pr.headSha}</code>.</p>}
          <Section title="Approved by">
            {pr.state === "merged" && pr.approvals.length > 0 && !pr.approvals.some((a) => a.scope === "current") && (
              <p className="font-medium text-warn">Nobody approved the version that was merged.</p>
            )}
            {pr.approvals.map((a) => (
              <div key={`${a.headSha}:${a.attempt}:${a.baseRef}:${a.label}:${a.approvedAt}`}>
                <p><strong>{a.label}</strong> approved{" "}
                  {a.scope === "current" ? "this version" : a.scope === "target" ? "this run"
                    : a.scope === "attempt" ? "an earlier run of this commit"
                    : <>an earlier commit, <code>{a.headSha.slice(0, 12)}</code></>}
                  {a.baseRef !== pr.baseRef && <> for merge into <code>{a.baseRef}</code></>}
                  {a.approvedAt && ` · ${when(a.approvedAt)}`}</p>
                {a.scope === "current" && !a.counts && (
                  <p className="text-warn">This approval no longer counts. The rule now asks for a higher role, or this person cannot approve any more.</p>
                )}
                {a.note && <p className="whitespace-pre-wrap text-muted">{a.note}</p>}
              </div>
            ))}
            {reload && <Approve change={change} reload={reload} />}
            {preview && !pr.approvals.length && <p>No approval was recorded.</p>}
            {approvedSha ? (
              <p>{approvedBy || "Unknown reviewer"} approved running commit <code>{approvedSha}</code>
                {approvedAt && ` on ${when(approvedAt)}`}.</p>
            ) : pr.fromFork && <p>No current approval to run this fork.</p>}
            {(pr.state === "merged" || pr.mergedAt || pr.mergedBy) && (
              <p>Merged {pr.mergedBy ? `by ${pr.mergedBy}` : "by an unknown user"}{pr.mergedAt && ` on ${when(pr.mergedAt)}`}.</p>
            )}
          </Section>
          {earlier.length > 0 && (
            <section className="border-t border-rule py-5">
              <h2 className="mb-2 font-semibold">Earlier commits</h2>
              {earlier.map((run) => {
                const line = answerLine(run.facts?.answer ?? "", run.state, run.facts?.notChecked.length);
                return (
                  <details key={run.headSha} className="border-b border-rule">
                    <summary className="cursor-pointer py-3 text-sm">
                      {run.facts?.cut && <span className="text-warn">Some entries were left out. </span>}
                      <code>{run.headSha.slice(0, 12)}</code> · {line.word}{run.queuedAt && ` · ${when(run.queuedAt)}`}
                    </summary>
                    <Run run={run} earlier />
                  </details>
                );
              })}
            </section>
          )}
          <div className="mt-3 flex flex-wrap gap-2 print:hidden">
            {!preview && change.canExport && <Download format="JSON" path={`/enterprise/changes/${encodeURIComponent(pr.id)}/export`} />}
            <Button onClick={() => window.print()}>Print</Button>
          </div>
        </div>
      </Page>
    </div>
  );
}
