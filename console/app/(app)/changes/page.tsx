"use client";

import Link from "next/link";
import { Suspense, useState, type FormEvent } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import { useSessionContext } from "@/components/session";
import {
  Badge, Button, Card, Empty, ErrorState, Field, LinkButton, Page, Row, Table,
  TableSkeleton, TableWrap, Td, Th, When, inputClass, selectClass,
} from "@/components/ui";
import { ApiError, rest, useApi } from "@/lib/api";
import { may } from "@/lib/roles";
import { answerLine, holdLine, countWord, earlierFailures, filtersOf, pageOf, results, states, type Change } from "@/lib/changeshapes";
import { Download, RecordView } from "./record-view";

const LEDE = "Pull requests ordered by their latest activity.";
const FILTERS = "mb-5 grid grid-cols-2 items-end gap-3 *:nth-[1]:col-span-2 *:nth-[2]:col-span-2 *:last:col-span-2 sm:*:nth-[1]:col-span-1 sm:*:nth-[2]:col-span-1 xl:*:last:col-span-1 xl:grid-cols-[2fr_1.5fr_1fr_1fr_auto]";

function Filters({ query }: { query: string }) {
  const router = useRouter();
  const params = new URLSearchParams(query);
  function search(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    const next = filtersOf({ get: (key) => String(data.get(key) ?? "") });
    router.push(next ? `/changes?${next}` : "/changes");
  }
  return (
    <form role="search" onSubmit={search} className={FILTERS}>
      <Field label="Search changes">
        <input className={inputClass} type="search" name="q" maxLength={300} defaultValue={params.get("q") ?? ""}
          placeholder="Title, branch, author, commit or #12" />
      </Field>
      <Field label="Repository">
        <input className={inputClass} name="repository" maxLength={300} defaultValue={params.get("repository") ?? ""} placeholder="owner/repository" />
      </Field>
      <Field label="Result">
        <select className={`${selectClass} mt-1.5 w-full`} name="result" defaultValue={params.get("result") ?? ""}>
          <option value="">All results</option>
          {results.map(([value, word]) => <option key={value} value={value}>{word}</option>)}
        </select>
      </Field>
      <Field label="State">
        <select className={`${selectClass} mt-1.5 w-full`} name="state" defaultValue={params.get("state") ?? ""}>
          <option value="">All states</option>
          {states.map(([value, word]) => <option key={value} value={value}>{word}</option>)}
        </select>
      </Field>
      <Button type="submit" variant="primary">Search</Button>
    </form>
  );
}

const HELD = "block h-11 w-full rounded-md border border-rule bg-card sm:h-9";

/** The page while the list loads, for a plan that has the list: the place of the
 *  filters, and rows. A view of its own, because an organization without changes
 *  has no filters, and then "No changes yet" takes the place of all of it. */
function Waiting() {
  return (
    <div>
      <div aria-hidden className={FILTERS}>
        {["Search changes", "Repository", "Result", "State"].map((label) => (
          <div key={label}>
            <span className="block text-[12px] font-medium text-transparent">{label}</span>
            <span className={`mt-1.5 ${HELD}`} />
          </div>
        ))}
        <span className={`${HELD} xl:w-[72px]`} />
      </div>
      <Card><TableSkeleton cols={5} /></Card>
    </div>
  );
}

function NoChanges() {
  return (
    <Empty title="No changes yet" action={<LinkButton href="/environments">Set up checks</LinkButton>}>
      When Antifailure checks a pull request, its results, test data and any gaps will appear here.
    </Empty>
  );
}

function ChangeRow({ row }: { row: Change }) {
  const line = holdLine(row.approvalHold) ?? answerLine(row.answer, row.result, row.notChecked ?? 0);
  return (
    <Row>
      <Td className="[overflow-wrap:anywhere]">
        <Link className="block py-1 hover:underline focus-visible:underline" href={`/changes/record?id=${encodeURIComponent(row.id)}`}>
          <span className="block font-medium">{row.title}</span>
          <span className="text-muted">{row.repository}#{row.number} · {row.author || "Author unknown"} · {row.state}</span>
          {row.approvals.filter((a) => a.scope === "current" && a.counts).map((a) => (
            <span key={`${a.label}:${a.approvedAt}`} className="block text-muted">
              Approved by {a.label}
            </span>
          ))}
          {row.failedEarlier > 0 && <span className="block text-muted">{earlierFailures(row.failedEarlier)}</span>}
          {row.cut && <span className="block text-warn">Some entries were left out.</span>}
        </Link>
      </Td>
      <Td label="Answer"><Badge tone={line.tone}>{line.word}</Badge></Td>
      <Td label="Issues" numeric>{countWord(row.broke, row.result)}</Td>
      <Td label="Not checked" numeric>{countWord(row.notChecked, row.result)}</Td>
      <Td label="Updated">{row.updatedAt ? <When value={row.updatedAt} /> : "Unknown"}</Td>
    </Row>
  );
}

async function fetchPage(query: string, cursor?: string) {
  const params = new URLSearchParams(query);
  if (cursor) params.set("cursor", cursor);
  const page = pageOf(await rest(`/enterprise/changes?${params}`, { cache: "no-store" }));
  if (!page) throw new ApiError("The list of changes is incomplete.", 502, "INVALID_LIST");
  return page;
}

function List({ query }: { query: string }) {
  const state = useApi(() => fetchPage(query), [query]);
  const me = useSessionContext().data;
  const [more, setMore] = useState<Awaited<ReturnType<typeof fetchPage>> | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | null>(null);
  const page = more ?? state.data;
  async function load() {
    if (!page?.entitled || !page.next || busy) return;
    setBusy(true);
    setError(null);
    try {
      const next = await fetchPage(query, page.next);
      if (!next.entitled) setMore(next);
      else {
        const seen = new Set(page.rows.map((r) => r.id));
        setMore({ ...next, rows: [...page.rows, ...next.rows.filter((r) => !seen.has(r.id))] });
      }
    } catch (e) {
      setError(e instanceof ApiError ? e : new ApiError("Could not load more changes.", 0, "NETWORK"));
    } finally {
      setBusy(false);
    }
  }
  if (state.error?.status === 404) {
    return <Page title="Changes" lede={LEDE}><Empty title="Change records are part of the hosted service and the enterprise edition." /></Page>;
  }
  if (page?.entitled === false) {
    if (!page.latest) return <Page title="Changes" lede={LEDE}><NoChanges /></Page>;
    const preview = page.total === null ? "Latest change." : `${page.total} ${page.total === 1 ? "change" : "changes"} checked.`;
    return <RecordView change={page.latest} preview={preview} />;
  }
  const empty = page && !page.rows.length && !query;
  // The free plan gets one change to look at, and no filters and no exports. The
  // others get both with their list, so both have their place before it comes.
  const listed = me?.plan !== "free";
  const mayExport = page ? page.canExport : listed && may(me?.role, "data.export");
  return (
    <Page title="Changes" lede={LEDE}
      actions={mayExport && !empty && <Download format="CSV" path={`/enterprise/changes/export.csv?${query}`} disabled={!page?.rows.length} />}>
      {!page && !state.error && !query && listed ? <Waiting /> : <>
        {!empty && (page || query || listed) && <Filters query={query} />}
        {query && <Link href="/changes" className="mb-4 inline-block text-sm underline">Clear filters</Link>}
        <Card>
          {state.error ? <ErrorState error={state.error} retry={state.reload} /> :
            !page ? <TableSkeleton cols={5} /> : empty ? <NoChanges /> : !page.rows.length ? (
              <Empty title="No matching changes">Try a shorter search or clear the filters.</Empty>
            ) : (
              <>
                <TableWrap>
                  <Table>
                    <thead><tr><Th>Change</Th><Th>Answer</Th><Th numeric>Issues</Th><Th numeric>Not checked</Th><Th>Updated</Th></tr></thead>
                    <tbody>{page.rows.map((row) => <ChangeRow key={row.id} row={row} />)}</tbody>
                  </Table>
                </TableWrap>
                <div className="flex flex-wrap items-center gap-3 px-4 py-3 text-sm text-muted">
                  {page.next && <Button busy={busy} onClick={load}>{busy ? "Loading" : "Load more"}</Button>}
                  <span role="status">{page.rows.length} {page.rows.length === 1 ? "change" : "changes"} shown</span>
                  {error && <ErrorState line error={error} retry={load} />}
                </div>
              </>
            )}
        </Card>
      </>}
    </Page>
  );
}

function Changes() {
  const query = filtersOf(useSearchParams());
  const org = useSessionContext().data?.orgId;
  return <List key={`${org}:${query}`} query={query} />;
}

export default function ChangesPage() {
  return <Suspense fallback={<TableSkeleton cols={5} />}><Changes /></Suspense>;
}
