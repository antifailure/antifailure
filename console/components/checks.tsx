"use client";

import { useState, type ReactNode } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import { query, useApi } from "@/lib/api";
import {
  cellTitle,
  checkTitle,
  comparedWith,
  decidedIn,
  filterChecks,
  isBad,
  leftOutLine,
  markTone,
  markWord,
  RELATION_WORDS,
  runHref,
  runName,
  sinceLine,
  sortProblems,
  sourceLabel,
  stripRuns,
  stripSummary,
  unconfirmedLine,
  type Changes,
  type CheckFilter,
  type CheckRow,
  type ChecksPage,
  type HistoryRun,
  type Mark,
  type Problem,
} from "@/lib/checkshapes";
import {
  Badge,
  Card,
  CellLink,
  Empty,
  Field,
  Loaded,
  Row,
  Table,
  TableSkeleton,
  TableWrap,
  Td,
  Th,
  When,
  inputClass,
  type Tone,
} from "@/components/ui";
import { POLL_MS, useInterval } from "@/components/load/polling";

/** One of a few choices, drawn as the kind filter on the load page is. */
export function Choices<T extends string>({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: T;
  options: readonly { key: T; label: ReactNode }[];
  onChange: (next: T) => void;
}) {
  return (
    <div className="flex flex-wrap gap-1.5" role="group" aria-label={label}>
      {options.map((o) => (
        <button
          key={o.key}
          type="button"
          aria-pressed={value === o.key}
          onClick={() => onChange(o.key)}
          className={`inline-flex h-11 min-w-11 items-center justify-center rounded-md border px-3 text-[13px] font-medium transition-colors sm:h-9 ${
            value === o.key
              ? "border-ink bg-ink text-white"
              : "border-rule bg-card text-muted hover:border-rule-strong hover:text-ink"
          }`}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

// Height says it as well as colour, so the strip reads the same to somebody who
// cannot tell the red from the green. A gap is a line on the floor.
const BAR: Record<Mark, string> = {
  pass: "h-2 bg-pass",
  warn: "h-3.5 bg-warn",
  flaky: "h-3.5 bg-warn",
  fail: "h-5 bg-fail",
  gap: "h-0.5 bg-[rgba(16,16,16,0.22)]",
  none: "h-0.5 bg-[rgba(16,16,16,0.22)]",
};

function Strip({ strip, runs }: { strip: Mark[]; runs: HistoryRun[] }) {
  const under = stripRuns(runs, strip);
  return (
    <span
      role="img"
      aria-label={stripSummary(strip)}
      className="flex h-5 w-full max-w-[240px] items-end justify-start gap-px lg:gap-0.5"
    >
      {strip.map((mark, i) => (
        <span
          key={under[i]!.id}
          title={cellTitle(mark, under[i]!)}
          className="flex h-5 min-w-0 max-w-1.5 flex-1 items-end"
        >
          <span className={`block w-full rounded-[1px] ${BAR[mark] ?? BAR.gap}`} />
        </span>
      ))}
    </span>
  );
}

function Legend() {
  return (
    <p className="flex flex-wrap items-center gap-x-4 gap-y-1.5 border-rule px-4 py-3 max-sm:border-t text-[12px] leading-5 text-dim">
      {(["pass", "warn", "fail", "gap"] as const).map((mark) => (
        <span key={mark} className="inline-flex items-end gap-1.5">
          <span className="flex h-5 items-end pb-[3px]" aria-hidden="true">
            <span className={`block w-1.5 rounded-[1px] ${BAR[mark]}`} />
          </span>
          {mark === "warn" ? "warning or flaky" : markWord(mark)}
        </span>
      ))}
      <span>One bar for each run, the newest on the right.</span>
    </p>
  );
}

function SinceCell({ row, runs }: { row: CheckRow; runs: HistoryRun[] }) {
  const { text, run } = sinceLine(row, runs);
  if (run === null) return <span className="block text-dim sm:min-w-[140px]">{text}</span>;
  const href = runHref(run);
  return (
    <span className="block sm:min-w-[140px]">
      <span className={isBad(row.current) ? "text-ink" : "text-muted"}>
        {text} <When value={run.startedAt} />
      </span>
      <span className="block break-words text-[12px] leading-5 text-dim">
        {href === null ? runName(run) : <CellLink href={href}>in {runName(run)}</CellLink>}
      </span>
    </span>
  );
}

function CheckName({ check }: { check: Problem }) {
  const { title, detail } = checkTitle(check);
  return (
    <span className="block">
      <span className="block break-words font-medium leading-5">{title}</span>
      <span className="block text-[12px] leading-5 text-dim [overflow-wrap:anywhere]">{detail}</span>
    </span>
  );
}

const ALL_BRANCHES = "";

/** Every check of one project of a repository, with a strip of its last runs. */
export function Checks() {
  const params = useSearchParams();
  const router = useRouter();
  const [filter, setFilter] = useState<CheckFilter>("all");
  const repository = params.get("repo");
  const project = params.get("project");
  const branch = params.get("branch");
  const state = useApi<ChecksPage>(
    () =>
      query("runs.checks", {
        ...(repository === null ? {} : { repository }),
        ...(project === null ? {} : { project }),
        ...(branch === null ? {} : { branch }),
      }),
    [repository, project, branch],
  );
  // Only while the newest run is still going: a page of finished runs does not
  // change, and asking for one again is a request nobody needs.
  useInterval(state.data?.runs[0]?.state === "running", POLL_MS, state.reload);

  // The choice is in the address, so that one branch of one repository is a
  // link somebody can send. Another repository has other projects, and another
  // project has other branches.
  const choose = (next: { repo?: string; project?: string; branch?: string }) => {
    const to = new URLSearchParams({ view: "checks" });
    const repo = next.repo ?? state.data?.repository ?? repository;
    if (repo) to.set("repo", repo);
    const of = next.repo === undefined ? (next.project ?? state.data?.project ?? project) : null;
    if (of !== null) to.set("project", of);
    if (next.branch !== undefined) to.set("branch", next.branch);
    router.replace(`/runs?${to.toString()}`);
  };

  return (
    <Card title="Checks" note="What each check said in the last runs, and since when it fails.">
      <Loaded state={state} skeleton={<TableSkeleton rows={6} cols={4} />}>
        {(page) => {
          if (page.repository === null) {
            return (
              <Empty title={page.repositories.length > 0 ? "No such repository" : "No history yet"}>
                {page.repositories.length > 0
                  ? "No run has reported checks for that repository."
                  : "The history starts with the next af ci that reports here. Older versions of af do not send it."}
              </Empty>
            );
          }
          const rows = filterChecks(page.checks, filter);
          const count = (f: CheckFilter) => filterChecks(page.checks, f).length;
          return (
            <>
              <div
                className={`grid gap-3 border-b border-rule px-4 py-4 lg:items-end ${
                  page.projects.length > 1
                    ? "sm:grid-cols-3 2xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_auto]"
                    : "sm:grid-cols-2 xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto]"
                }`}
              >
                <Field label="Repository">
                  <select
                    className={inputClass}
                    value={page.repository}
                    onChange={(e) => choose({ repo: e.target.value })}
                  >
                    {page.repositories.map((r) => (
                      <option key={r} value={r}>
                        {r}
                      </option>
                    ))}
                  </select>
                </Field>
                {page.projects.length > 1 ? (
                  <Field label="Project">
                    <select
                      className={inputClass}
                      value={page.project ?? ""}
                      onChange={(e) => choose({ project: e.target.value })}
                    >
                      {page.projects.map((p) => (
                        <option key={p} value={p}>
                          {p === "" ? "No name" : p}
                        </option>
                      ))}
                    </select>
                  </Field>
                ) : null}
                <Field label="Branch">
                  <select
                    className={inputClass}
                    value={page.branch ?? ALL_BRANCHES}
                    onChange={(e) => choose({ branch: e.target.value })}
                  >
                    <option value={ALL_BRANCHES}>All branches</option>
                    {page.branches.map((b) => (
                      <option key={b} value={b}>
                        {b}
                      </option>
                    ))}
                  </select>
                </Field>
                <div
                  className={
                    page.projects.length > 1 ? "sm:col-span-3 2xl:col-span-1" : "sm:col-span-2 xl:col-span-1"
                  }
                >
                  <Choices<CheckFilter>
                    label="Which checks to show"
                    value={filter}
                    onChange={setFilter}
                    options={[
                      { key: "all", label: <>All <span className="tnum ml-1.5">{count("all")}</span></> },
                      { key: "failed", label: <>Failed <span className="tnum ml-1.5">{count("failed")}</span></> },
                      { key: "warned", label: <>Warning or flaky <span className="tnum ml-1.5">{count("warned")}</span></> },
                      { key: "changed", label: <>Changed <span className="tnum ml-1.5">{count("changed")}</span></> },
                    ]}
                  />
                </div>
              </div>
              {rows.length === 0 ? (
                <Empty title={NOTHING[filter].title}>{NOTHING[filter].text}</Empty>
              ) : (
                <TableWrap>
                  <Table>
                    <thead>
                      <tr>
                        <Th>Check</Th>
                        <Th>Last runs</Th>
                        <Th>Result</Th>
                        <Th>History</Th>
                      </tr>
                    </thead>
                    <tbody>
                      {rows.map((row) => (
                        <Row key={row.key}>
                          <Td className="sm:w-[30%] lg:w-[34%]">
                            <CheckName check={row} />
                          </Td>
                          <Td label="Last runs" className="sm:w-[150px] lg:w-[260px]">
                            <Strip strip={row.strip} runs={page.runs} />
                          </Td>
                          <Td label="Result">
                            {row.absent ? (
                              <Badge>absent</Badge>
                            ) : (
                              <Badge tone={markTone(row.current)}>{markWord(row.current)}</Badge>
                            )}
                          </Td>
                          <Td label="History">
                            <SinceCell row={row} runs={page.runs} />
                          </Td>
                        </Row>
                      ))}
                    </tbody>
                  </Table>
                </TableWrap>
              )}
              <Legend />
              {leftOutLine(page) === null ? null : (
                <p className="border-t border-rule px-4 py-3 text-[12px] leading-5 text-dim">{leftOutLine(page)}</p>
              )}
            </>
          );
        }}
      </Loaded>
    </Card>
  );
}

const NOTHING: Record<CheckFilter, { title: string; text: string }> = {
  all: { title: "No checks yet", text: "None of these runs got as far as a check." },
  failed: { title: "Nothing is failing", text: "No check with an answer failed the last time it ran." },
  warned: { title: "No warnings", text: "No check gave a warning or came and went the last time it ran." },
  changed: {
    title: "Nothing changed",
    text: "No check has a different answer from the time before. A run that did not check something does not count.",
  },
};

/** How a problem changed, and in which run that was last seen. */
function Change({ of, at, tone, word }: { of: Changes; at: string; tone: Tone; word: string }) {
  const seen = decidedIn(of, at);
  return (
    <span className="block">
      <Badge tone={tone}>{word}</Badge>
      {seen === null ? null : (
        <span className="mt-1 block text-[12px] leading-5 text-dim">last answer {seen}</span>
      )}
    </span>
  );
}

/** What one run changed: its new problems first, then what it fixed, then what
 *  was already there. */
export function RunChanges({ of }: { of: { runId: string } | { pr: number; commit: string; environment: string } }) {
  const state = useApi<Changes | null>(async () => {
    const found = await query<Changes | null>("runs.changes", of);
    return found;
  }, [JSON.stringify(of)]);
  // `Loaded` reads null as still loading, and null is an answer here.
  const wrapped = { ...state, data: state.status === "ready" ? { found: state.data } : null };
  return (
    <Card title="What changed" note={state.data ? comparedWith(state.data) : undefined}>
      <Loaded state={wrapped} skeleton={<TableSkeleton rows={3} cols={2} />}>
        {({ found }) => {
          if (found === null) {
            return (
              <Empty title="Not compared">
                This run did not send its checks. Older versions of af do not.
              </Empty>
            );
          }
          const problems = sortProblems(found.problems);
          const after = problems.findIndex((p) => p.relation === "known" || p.relation === "unknown");
          const cut = after === -1 ? problems.length : after;
          const rows = problems.length + found.fixed.length + found.quiet.length;
          const unanswered =
            found.unanswered === 0 ? null : (
              // The table above it ends in a rule of its own, except on a phone.
              <p
                className={`border-rule px-4 py-3 text-[12px] leading-5 text-dim ${
                  rows === 0 ? "border-t" : "max-sm:border-t"
                }`}
              >
                {found.unanswered === 1 ? "1 check has" : `${found.unanswered} checks have`} no answer in this
                run, and {found.unanswered === 1 ? "is" : "are"} not called fixed.
              </p>
            );
          const unconfirmed = unconfirmedLine(found.run);
          const source = (
            <>
              {unconfirmed === null ? null : (
                <p className="border-b border-rule px-4 py-3 text-[12px] leading-5 text-dim">{unconfirmed}</p>
              )}
              {found.results?.length ? (
                <details className="border-b border-rule px-4 py-3">
                  <summary className="cursor-pointer text-sm">Check results ({found.results.length})</summary>
                  <ul className="mt-2 divide-y divide-rule">
                    {found.results.map(({ key, kind, name, result, source }) => (
                      <li key={key} className="flex items-center justify-between gap-3 py-2 text-sm">
                        <span className="min-w-0 break-words">
                          {kind}: {name}
                          {kind === "check" ? (
                            <span className="block text-[12px] text-dim">{sourceLabel(source)}</span>
                          ) : null}
                        </span>
                        <Badge tone={markTone(result)}>{markWord(result)}</Badge>
                      </li>
                    ))}
                  </ul>
                </details>
              ) : null}
            </>
          );
          if (rows === 0) {
            return (
              <>
                {source}
                <Empty title="Nothing new and nothing fixed">
                  {found.run.state === "complete"
                    ? "This run found no problem."
                    : found.run.reason ?? "This run did not reach its end, so it says nothing about most checks."}
                </Empty>
                {unanswered}
              </>
            );
          }
          const line = (p: (typeof problems)[number]) => {
            const { word, tone } = RELATION_WORDS[p.relation] ?? RELATION_WORDS.unknown;
            return (
              <Row key={p.key}>
                <Td><CheckName check={p} /></Td>
                <Td label="Result"><Badge tone={markTone(p.result)}>{markWord(p.result)}</Badge></Td>
                <Td label="Change"><Change of={found} at={p.key} tone={tone} word={word} /></Td>
              </Row>
            );
          };
          return (
            <>
              {source}
              <TableWrap>
                <Table>
                  <thead>
                    <tr>
                      <Th>Check</Th>
                      <Th>Result</Th>
                      <Th>Change</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {problems.slice(0, cut).map(line)}
                    {found.fixed.map((p) => (
                      <Row key={p.key}>
                        <Td><CheckName check={p} /></Td>
                        <Td label="Result"><Badge tone="pass">passed</Badge></Td>
                        <Td label="Change"><Change of={found} at={p.key} tone="pass" word="fixed" /></Td>
                      </Row>
                    ))}
                    {found.quiet.map((p) => (
                      <Row key={p.key}>
                        <Td><CheckName check={p} /></Td>
                        <Td label="Result"><Badge tone="pass">passed</Badge></Td>
                        <Td label="Change"><Change of={found} at={p.key} tone="neutral" word="comes and goes" /></Td>
                      </Row>
                    ))}
                    {problems.slice(cut).map(line)}
                  </tbody>
                </Table>
              </TableWrap>
              {unanswered}
            </>
          );
        }}
      </Loaded>
    </Card>
  );
}
