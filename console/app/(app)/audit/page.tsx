"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import { mutate, query, useApi, usePages } from "@/lib/api";
import { auditReason, scheduledSupportEnd } from "@/lib/audit-reason";
import { when } from "@/lib/format";
import { debounce } from "@/lib/debounce";
import { useSessionContext } from "@/components/session";
import { More } from "@/components/pagination";
import {
  Badge,
  Bar,
  Button,
  Card,
  Empty,
  Loaded,
  Page,
  Row,
  Table,
  TableSkeleton,
  TableWrap,
  Td,
  Th,
  When,
  inputClass,
} from "@/components/ui";

// Long enough that a typed word is one request rather than one per letter,
// short enough that the table still follows the typing.
const FILTER_WAIT_MS = 250;

interface Entry {
  seq: string;
  actor_label: string;
  action: string;
  target_type: string;
  target_id: string | null;
  origin: string;
  detail: unknown;
  occurred_at: string;
}

interface Chain {
  ok: boolean;
  entries: number;
  head: string | null;
  problems: { seq: number; kind: string; detail: string }[];
}

const MAY_EXPORT = new Set(["owner", "admin"]);

/** One page of the log. The route allows 500 and this asks for a fifth of
 *  that, because the page it fills is read top down and the cost of being
 *  wrong about how many somebody wants is now one button rather than a list
 *  that stops without saying so. */
const AUDIT_PAGE = 100;

/**
 * The chain check.
 *
 * Shown as its own statement rather than a green tick beside the table,
 * because "these entries are in the order they were written and none has been
 * altered" is the only claim the log makes that a database dump cannot.
 */
function Integrity() {
  const state = useApi<Chain>(() => query("audit.verify"), []);
  return (
    <Loaded state={state} line skeleton={<Bar className="h-5 w-56" />}>
      {(chain) => (
        <div className="flex flex-wrap items-center gap-3">
          <Badge tone={chain.ok ? "pass" : "fail"}>{chain.ok ? "No changes detected" : "Log check failed"}</Badge>
          <span className="text-[12.5px] text-muted">
            {chain.entries.toLocaleString()} entries
            {chain.head ? (
              <>
                {" "}
                &middot; latest entry hash <span className="font-mono">{chain.head.slice(0, 12)}</span>
              </>
            ) : null}
          </span>
          {chain.problems.length > 0 ? (
            <span className="text-[12.5px] text-fail">
              {chain.problems[0]!.kind} at {chain.problems[0]!.seq}: {chain.problems[0]!.detail}
            </span>
          ) : null}
        </div>
      )}
    </Loaded>
  );
}

function Exporter() {
  const session = useSessionContext();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const csrf = session.data?.csrfToken ?? "";

  return (
    <div className="flex items-center gap-3">
      {error ? (
        <span role="alert" className="text-[12.5px] text-fail">
          {error}
        </span>
      ) : null}
      <Button
        busy={busy}
        onClick={async () => {
          setBusy(true);
          setError(null);
          try {
            const out = await mutate<{ format: string; entries: number; rows: unknown[] }>(
              "audit.export",
              { format: "json" },
              csrf,
            );
            // Held in memory and handed to the browser, rather than fetched
            // from a URL: an export endpoint that answers a GET is a link
            // somebody can be tricked into following.
            const blob = new Blob([JSON.stringify(out.rows, null, 2)], {
              type: "application/json",
            });
            const url = URL.createObjectURL(blob);
            const a = document.createElement("a");
            a.href = url;
            a.download = `audit-${new Date().toISOString().slice(0, 10)}.json`;
            a.click();
            URL.revokeObjectURL(url);
          } catch (e) {
            setError(e instanceof Error ? e.message : "We couldn’t download the audit log. Try again.");
          } finally {
            setBusy(false);
          }
        }}
      >
        {busy ? "Preparing download" : "Download full log (JSON)"}
      </Button>
    </div>
  );
}

function Audit() {
  const session = useSessionContext();
  // Two values, because what the reader types and what the server is asked for
  // are not the same thing: `typed` is the box, `action` is the query. The box
  // keeps every keystroke so it stays responsive, and the query follows once the
  // typing stops, which is what turns seven requests for "billing" into one.
  const [typed, setTyped] = useState("");
  const [action, setAction] = useState("");
  const ask = useMemo(() => debounce((value: string) => setAction(value.trim()), FILTER_WAIT_MS), []);
  useEffect(() => ask.cancel, [ask]);
  const clearFilter = useCallback(() => {
    ask.cancel();
    setTyped("");
    setAction("");
  }, [ask]);
  // `audit.list` is the odd one of the three: it pages by `seq` under the name
  // `before`, wants a number where the row hands back a string, and returns a
  // bare array. So a full page is the only signal that there is another, which
  // is why the cursor is dropped when a page comes back short.
  const state = usePages<Entry>(
    async (cursor) => {
      const rows = await query<Entry[]>("audit.list", {
        limit: AUDIT_PAGE,
        ...(action ? { action } : {}),
        ...(cursor === null ? {} : { before: Number(cursor) }),
      });
      const last = rows[rows.length - 1];
      return {
        rows,
        next: rows.length === AUDIT_PAGE && last ? String(last.seq) : null,
      };
    },
    [action],
  );
  const mayExport = MAY_EXPORT.has(session.data?.role ?? "");

  return (
    <Page
      title="Audit"
      lede="See who did what and when, including when Antifailure support signed in as a member of your organization."
      actions={mayExport ? <Exporter /> : null}
    >
      {mayExport ? <div className="mb-5">{<Integrity />}</div> : null}

      <Card
        title="Entries"
        note="Newest first. Search action names only, not reasons. Type “impersonation” for support sessions. Access can expire without a sign-out entry."
        actions={
          <input
            aria-label="Filter by action"
            placeholder="For example, impersonation"
            value={typed}
            onChange={(e) => {
              setTyped(e.target.value);
              ask(e.target.value);
            }}
            className={`${inputClass} mt-0 w-full sm:w-[190px]`}
          />
        }
      >
        <Loaded state={state} skeleton={<TableSkeleton rows={8} cols={5} />}>
          {(rows) =>
            rows.length === 0 ? (
              <Empty
                title={action ? "No matching actions" : "Nothing recorded yet"}
                // The prose told the reader to clear the filter and left them to
                // find the box themselves. The operator console's identical case
                // hands over the control, so this one does too.
                action={action ? <Button onClick={clearFilter}>Clear the filter</Button> : undefined}
              >
                {action
                  ? "Try a shorter action name or clear the filter."
                  : "Actions by your team and automated tools will appear here."}
              </Empty>
            ) : (
              <>
              <TableWrap>
                <Table>
                  <thead>
                    <tr>
                      <Th numeric>No.</Th>
                      <Th>Action</Th>
                      <Th>Who</Th>
                      <Th>Affected item</Th>
                      <Th>Source</Th>
                      <Th>When</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((e) => {
                      const reason = auditReason(e.detail, e.origin, e.action, e.target_id);
                      const scheduledEnd = scheduledSupportEnd(e);
                      return (
                        <Row key={e.seq}>
                          <Td label="No." numeric mono>{e.seq}</Td>
                          <Td mono className="max-sm:order-first">
                            {e.action}
                            {reason ? (
                              <span className="block max-w-[40ch] break-words whitespace-normal font-sans text-[12.5px] text-muted">{reason}</span>
                            ) : null}
                            {scheduledEnd ? (
                              <span className="block whitespace-normal font-sans text-[12.5px] text-muted">
                                Scheduled end: <time dateTime={scheduledEnd}>{when(scheduledEnd)}</time>
                              </span>
                            ) : null}
                          </Td>
                          <Td label="Who">{e.actor_label}</Td>
                          <Td label="Affected item" className="max-w-[28ch] truncate">
                            {e.target_type}
                            {e.target_id ? (
                              <span className="text-dim"> {e.target_id}</span>
                            ) : null}
                          </Td>
                          <Td label="Source">
                            <Badge>{e.origin}</Badge>
                          </Td>
                          <Td label="When">
                            <When value={e.occurred_at} />
                          </Td>
                        </Row>
                      );
                    })}
                  </tbody>
                </Table>
              </TableWrap>
              <More
                shown={rows.length}
                noun={{ one: "entry", many: "entries" }}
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

export default function AuditPage() {
  return <Audit />;
}
