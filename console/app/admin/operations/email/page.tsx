"use client";

/**
 * Email & Notifications.
 *
 * THE ONE FACT THIS PAGE EXISTS FOR: whether this installation can send email
 * at all. It is the thing operators most often get wrong about this product,
 * and no query over the database can answer it. A sign-in request writes its
 * token row whether or not a mailer is configured, so the row that proves a
 * message was COMPOSED looks identical on an installation that sends and one
 * that silently sends nothing. Only the process knows, so the route reads the
 * context and this page leads with the answer.
 *
 * WHAT IS NOT DRAWN, AND WHY. There is no send log, no delivery record, no
 * bounce, no complaint, no open, no click, no template table and no
 * notification preference table anywhere in this schema. So there is no
 * deliverability dashboard here. What exists is the sign-in link ledger, and
 * the page is careful about what that ledger proves: a row means a message was
 * composed, and a consumed row means somebody clicked the link. A link issued
 * and never used before it expired is the only trace a delivery failure leaves
 * in this product, and the page says exactly that rather than calling the
 * column "bounced".
 *
 * DELIVERABILITY IS NOT GUESSED AT EITHER. Whether a receiver accepts a message
 * depends on the domain's SPF, DKIM and DMARC records, which this control plane
 * does not read and this page therefore does not report. What it gives instead
 * is the check an operator can run in ten seconds and what a bad answer looks
 * like. A hardcoded verdict would be right on the day it was written and a lie
 * afterwards.
 */

import { useState } from "react";
import {
  Button,
  Card,
  CardSkeleton,
  Loaded,
  TableSkeleton,
  When,
} from "@/components/ui";
import { More } from "@/components/pagination";
import {
  AdminPage,
  DataTable,
  EmptyList,
  FilterBar,
  MetricRow,
  StatusChip,
  type Column,
} from "@/components/admin/primitives";
import {
  WINDOWS,
  useEmailStatus,
  useSignInLinks,
  type EmailStatus,
  type SignInLink,
} from "@/lib/admin-operations";

export default function OperationsEmailPage() {
  const [hours, setHours] = useState("168");
  const [standing, setStanding] = useState("");
  const [search, setSearch] = useState("");
  const status = useEmailStatus(hours);
  const links = useSignInLinks(hours, standing, search);

  return (
    <AdminPage
      href="/admin/operations/email"
      lede="Whether this installation can send email, and every sign-in link it has issued. Antifailure does not record whether an email was delivered."
      actions={
        <Button
          onClick={() => {
            status.reload();
            links.reload();
          }}
        >
          Refresh
        </Button>
      }
    >
      <div className="space-y-6">
        <Loaded state={status} skeleton={<CardSkeleton count={2} />} framed>
          {(s) => (
            <div className="space-y-6">
              <CanSend status={s} />
              <MetricRow
                metrics={[
                  {
                    label: "Sign-in links issued",
                    value: s.reach.linksIssued,
                    note: "created, but not proof of delivery",
                  },
                  {
                    label: "Used",
                    value: s.reach.linksUsed,
                    note: "somebody clicked the link",
                  },
                  {
                    label: "Expired unused",
                    value: s.reach.linksUnused,
                    note: "the email may not have arrived",
                  },
                  {
                    label: "Still live",
                    value: s.reach.linksLive,
                    note: "issued and not yet expired",
                  },
                ]}
              />
              <MetricRow
                metrics={[
                  { label: "Invitations sent", value: s.reach.invitationsSent },
                  { label: "Accepted", value: s.reach.invitationsAccepted },
                  {
                    label: "Still open",
                    value: s.reach.invitationsOpen,
                    note: "not accepted, not revoked, not expired",
                  },
                  {
                    label: "Billing addresses",
                    value: s.reach.billingContacts,
                    note: "on file, nothing is sent to them",
                  },
                ]}
              />
            </div>
          )}
        </Loaded>

        <Card
          title="Sign-in links"
          note="Each row is a link that was issued. Used means somebody clicked it, which is the only proof that the email arrived."
        >
          <FilterBar
            search={{
              value: search,
              onChange: setSearch,
              label: "Search sign-in links by address",
              placeholder: "Part of an email address",
            }}
            filters={[
              {
                label: "Window",
                value: hours,
                onChange: setHours,
                options: WINDOWS.map((w) => ({ value: w.value, label: w.label })),
              },
              {
                label: "Standing",
                value: standing,
                onChange: setStanding,
                options: [
                  { value: "", label: "Every link" },
                  { value: "used", label: "Used" },
                  { value: "live", label: "Still live" },
                  { value: "unused", label: "Expired unused" },
                ],
              },
            ]}
          />
          <Loaded state={links} skeleton={<TableSkeleton rows={6} cols={5} />}>
            {(rows) => (
              <DataTable
                columns={LINK_COLUMNS}
                rows={rows}
                keyOf={(l) => l.id}
                empty={
                  <EmptyList
                    title={
                      search
                        ? "No link was issued to an address like that"
                        : standing
                          ? "No link is in that state"
                          : "No sign-in link has been issued"
                    }
                    action={
                      search || standing ? (
                        <Button
                          onClick={() => {
                            setSearch("");
                            setStanding("");
                          }}
                        >
                          Clear the filters
                        </Button>
                      ) : undefined
                    }
                  >
                    {search || standing
                      ? "Nothing in the selected window matches. Clear the filters or widen the window."
                      : "Nobody asked for an email link in this window. This is normal if everybody signs in with GitHub."}
                  </EmptyList>
                }
                footer={
                  <More
                    shown={rows.length}
                    noun={{ one: "link", many: "links" }}
                    hasMore={links.hasMore}
                    busy={links.busy}
                    error={links.moreError}
                    onMore={links.more}
                  />
                }
              />
            )}
          </Loaded>
        </Card>

        <Deliverability />
        <WhatIsNotRecorded />
      </div>
    </AdminPage>
  );
}

/* -------------------------------------------------------------------------
 * Can this installation send at all
 * ---------------------------------------------------------------------- */

/**
 * The lead answer, in a sentence, before any number.
 *
 * Three states rather than two, and the third is the one worth the component.
 * A recording mailer accepts every message, reports success, and delivers
 * nothing: from the database, from the logs and from every metric on this page
 * it is indistinguishable from a working installation. It is a test double, and
 * a test double in production is a silent outage.
 */
function CanSend({ status }: { status: EmailStatus }) {
  const broken = !status.canSend || status.recordingOnly;
  return (
    <section
      role="status"
      className={`rounded-lg border border-rule px-4 py-4 ${
        broken ? "bg-[rgba(179,38,30,0.1)]" : "bg-card"
      }`}
    >
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <p className="text-[14px] font-semibold tracking-extra-tight text-ink">
          {!status.canSend
            ? "This installation cannot send email."
            : status.recordingOnly
              ? "Messages are recorded but not sent."
              : "This installation has a mail provider configured."}
        </p>
        <StatusChip
          value={status.canSend ? (status.recordingOnly ? "recording" : "configured") : "not configured"}
          tone={broken ? "fail" : "pass"}
        />
      </div>
      <p className="mt-1.5 max-w-[70ch] text-[13px] leading-6 text-muted">
        {!status.canSend
          ? "No mail provider is set, so nobody receives a sign-in link. Links are still issued and listed below. To send email, set AF_RESEND_API_KEY, AF_MAIL_FROM and a public URL together. If you set only some of them, the server refuses to start."
          : status.recordingOnly
            ? "This server uses the test mailer, which keeps messages in memory and sends nothing. The counts on this page can look healthy while no email goes out."
            : `Messages go out through ${status.provider}. The provider accepts them, but that does not prove they arrive. See the delivery check below.`}
      </p>
    </section>
  );
}

/* -------------------------------------------------------------------------
 * The ledger
 * ---------------------------------------------------------------------- */

const LINK_COLUMNS: Column<SignInLink>[] = [
  {
    key: "email",
    header: "Address",
    cell: (l) => (
      <>
        <span className="block truncate font-medium text-ink">{l.email}</span>
        {l.ip ? (
          <span className="block truncate font-mono text-[12px] text-muted">{l.ip}</span>
        ) : null}
      </>
    ),
  },
  {
    key: "standing",
    header: "Standing",
    cell: (l) => (
      <StatusChip
        value={
          l.standing === "used"
            ? "used"
            : l.standing === "live"
              ? "still live"
              : "expired unused"
        }
        // Expired unused is a warning rather than a failure. It genuinely can
        // be somebody who asked twice and used the second link, and colouring
        // every one of them red would make a normal page look like an outage.
        tone={l.standing === "used" ? "pass" : l.standing === "live" ? "neutral" : "warn"}
      />
    ),
  },
  { key: "created", header: "Issued", cell: (l) => <When value={l.createdAt} /> },
  {
    key: "consumed",
    header: "Used",
    cell: (l) =>
      l.consumedAt === null ? <span className="text-dim">never</span> : <When value={l.consumedAt} />,
  },
  { key: "expires", header: "Expires", cell: (l) => <When value={l.expiresAt} /> },
];

/* -------------------------------------------------------------------------
 * Deliverability
 * ---------------------------------------------------------------------- */

/**
 * The half of the answer that lives in DNS.
 *
 * A provider accepting a message and a recipient receiving one are different
 * events, and the gap between them is entirely in three DNS records that this
 * control plane does not read. So this does not print a verdict it cannot
 * verify. It prints the check, which stays true, and what a wrong answer looks
 * like, which is what an operator needs at the moment they are wondering why
 * nobody is getting their link.
 */
function Deliverability() {
  return (
    <Card title="Check that your email is accepted">
      <div className="space-y-3 px-4 py-4 text-[13px] leading-6 text-muted">
        <p className="max-w-[70ch]">
          Three DNS records on your sending domain decide whether your email is accepted.
          Antifailure does not read DNS, so check them yourself for the domain in your From
          address.
        </p>
        <pre className="scroll-x rounded-md border border-rule bg-paper px-3 py-2.5 font-mono text-[12px] leading-6 text-ink">
{`dig +short TXT example.com
dig +short TXT resend._domainkey.example.com
dig +short TXT _dmarc.example.com`}
        </pre>
        <ul className="max-w-[70ch] list-disc space-y-1.5 pl-5">
          <li>
            An SPF record of <code className="font-mono text-[12px]">v=spf1 -all</code> tells receivers to reject all email from the domain. Use it only on a domain that
            sends nothing.
          </li>
          <li>
            A DKIM record whose <code className="font-mono text-[12px]">p=</code> tag is empty is a revoked key. Receivers treat every signature made with it as
            invalid.
          </li>
          <li>
            A DMARC policy of <code className="font-mono text-[12px]">p=reject</code> with{" "}
            <code className="font-mono text-[12px]">adkim=s</code> means the signing domain must match the From domain exactly. If you verify a
            subdomain and send from the main domain, every message fails with no error.
          </li>
          <li>
            Without an MX record, the domain cannot receive email, so nobody can write to its
            addresses.
          </li>
        </ul>
        <p className="max-w-[70ch] text-dim">
          None of these problems shows an error here, because Antifailure does not record
          bounces. The only sign is sign-in links above that were issued and never used.
        </p>
      </div>
    </Card>
  );
}

function WhatIsNotRecorded() {
  return (
    <Card title="What this page cannot show you">
      <div className="space-y-3 px-4 py-4 text-[13px] leading-6 text-muted">
        <p className="max-w-[70ch]">
          Antifailure keeps no record of sends, deliveries, bounces, complaints, opens or
          clicks. It also has no email templates or notification preferences. Nothing above is a
          delivery statistic.
        </p>
        <p className="max-w-[70ch]">
          Antifailure sends two emails: the sign-in link, and an invitation from a member to
          join an organization. No other notification is an email.
        </p>
        <p className="max-w-[70ch] text-dim">
          <span className="font-medium text-ink">What would change this:</span> A delivery record needs a new table, and a signed webhook that receives the
          provider&apos;s delivery and bounce events.
        </p>
      </div>
    </Card>
  );
}
