"use client";

import { useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { usePathname } from "next/navigation";
import Link from "next/link";
import {
  GitHubMark,
  IconAudit,
  IconEnvironments,
  IconKeys,
  IconLoad,
  IconAlerts,
  IconAnalytics,
  IconMasking,
  IconMembers,
  IconNetwork,
  IconPlan,
  IconPullRequest,
  IconRuns,
  IconSettings,
  IconSignOut,
  IconTerminal,
  LogoMark,
} from "@/components/icons";
import { organizationDestination, organizationLabel } from "@/lib/organizations";
import { ApiError, rest, type Session } from "@/lib/api";
import { sendFailure } from "@/lib/signin-errors";
import { useSessionContext } from "@/components/session";
import { PATIENCE_MS } from "@/lib/patience";
import { may, mayReadAnalytics } from "@/lib/roles";
import { Button, Field, Lede, LinkButton, Standalone, inputClass, selectClass, NavLink } from "@/components/ui";

/**
 * Where to come back to after signing in.
 *
 * A link in a pull request comment points at one page: the environment for
 * that commit, the run, the evidence. Somebody following it who is not signed
 * in used to get the sign-in screen and then the dashboard, with no way back
 * to the thing they clicked, which makes every deep link this product publishes
 * a link to the front door. /device already did this correctly and the rest of
 * the console did not.
 *
 * Read off window rather than from usePathname, because the query string is
 * half the address here: /environments?env=af-1234 and /environments are
 * different pages to the person who followed the link. Guarded, because this
 * console is a static export and window does not exist while it is prerendered.
 */
function returnTo(): string | null {
  if (typeof window === "undefined") return null;
  return organizationDestination(window.location, true);
}

const NAV = [
  { href: "/changes", label: "Changes", Icon: IconPullRequest },
  { href: "/environments", label: "App copies", Icon: IconEnvironments },
  { href: "/runs", label: "Runs", Icon: IconRuns },
  { href: "/load", label: "Saved tests", Icon: IconLoad },
  { href: "/alerts", label: "Alerts", Icon: IconAlerts },
  { href: "/masking", label: "Masking", Icon: IconMasking },
  { href: "/network", label: "Network", Icon: IconNetwork },
  { href: "/audit", label: "Audit", Icon: IconAudit },
  { href: "/members", label: "Members", Icon: IconMembers },
  { href: "/plan", label: "Plan", Icon: IconPlan },
  { href: "/keys", label: "AI provider keys", Icon: IconKeys },
  { href: "/cli", label: "Command line", Icon: IconTerminal },
  { href: "/settings", label: "Settings", Icon: IconSettings },
];

/**
 * Analytics is not a customer's page and was in every customer's sidebar.
 *
 * The dashboard behind it covers the WHOLE installation: where people came
 * from, where they landed, how far they got. `routers/analytics.ts` refuses
 * anybody outside the organization named by AF_ANALYTICS_OPERATOR_ORG, so
 * every tenant who clicked it got an error, and on an installation with that
 * variable unset, so did the operator. A navigation entry that always leads to
 * a refusal is worse than no entry.
 *
 * `analyticsOperator` identifies the right organization, then analytics.read
 * keeps members and viewers of that organization out. The same helper asks
 * both questions here and on the page.
 */
const OPERATOR_NAV = [
  { href: "/analytics", label: "Analytics", Icon: IconAnalytics },
];

/**
 * The pages that stay reachable when the hosted plan has lapsed.
 *
 * This list is the console half of HOSTED_GATE_EXEMPT in
 * web/apps/api/src/hosted.ts, and it exists for the reason written there: a
 * plan gate may restrict what the product DOES for a customer, and may never
 * restrict their ability to leave, to retrieve what is theirs, or to secure
 * their account. That server-side exemption made billing.manage, data.export,
 * organization.delete, account.close and sessions.manage answer over the API
 * while every screen that reaches them was still refused here, which is a
 * right that exists in the code and not in the product.
 *
 * /plan is the path that RESOLVES the refusal. /exits is the four that do not
 * depend on resolving it.
 *
 * Both render inside the reduced shell below rather than as their own
 * standalone screens, so there is ONE lapsed state with a real header and a
 * way between the two pages, rather than a dead end per route.
 */
const LAPSED_NAV = [
  { href: "/plan", label: "Plan and billing" },
  { href: "/exits", label: "Your data and account" },
];
const LAPSED_PATHS = LAPSED_NAV.map((n) => n.href);

/* -------------------------------------------------------------------------
 * Signed out
 * ---------------------------------------------------------------------- */

/**
 * Signing in with a link.
 *
 * Rendered only when the API says this deployment has mail configured, which
 * it reports on the session endpoint. That is the whole reason the field
 * exists: this console is one static export served by every installation, so
 * it cannot know at build time, and a sign-in method offered where it cannot
 * work is worse than one not offered at all.
 *
 * It is the way in that works where github.com is not reachable, which is
 * every preview environment by design and every isolated network by
 * circumstance.
 *
 * The answer is the same for an address with an account, an address without
 * one, and something that is not an address. That is deliberate: three
 * different answers would turn this field into a way to ask whether somebody
 * works here.
 */
function EmailSignIn({ signupsOpen }: { signupsOpen: boolean }) {
  const [email, setEmail] = useState("");
  const [busy, setBusy] = useState(false);
  const [sent, setSent] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Seconds Send stays disabled after the control plane said to wait. A rate
  // limit answered with an immediate second press only keeps the limit closed.
  const [wait, setWait] = useState(0);
  const field = useRef<HTMLInputElement>(null);
  const refocus = useRef(false);

  useEffect(() => {
    if (wait <= 0) return;
    const timer = setTimeout(() => {
      setWait(0);
      setError(null);
    }, wait * 1000);
    return () => clearTimeout(timer);
  }, [wait]);

  // Back from "Check your mail" with the address still in the field, so a
  // typo is one correction away rather than a page reload.
  useEffect(() => {
    if (sent || !refocus.current) return;
    refocus.current = false;
    field.current?.focus();
  }, [sent]);

  async function send(event: FormEvent) {
    event.preventDefault();
    setError(null);
    setBusy(true);
    try {
      const back = returnTo();
      await rest("/auth/email", {
        method: "POST",
        body: back ? { email, redirect_to: back } : { email },
      });
      setSent(true);
    } catch (e) {
      // lib/signin-errors.ts says which of three sentences, and none of them
      // says anything about the address.
      const failure = sendFailure(e);
      setError(failure.message);
      setWait(failure.waitSeconds);
    } finally {
      setBusy(false);
    }
  }

  if (sent) {
    return (
      <div className="mt-6">
        <p
          role="status"
          className="rounded-lg border border-rule bg-card px-3.5 py-3 text-[13px] leading-6 text-muted"
        >
          Check your mail. If {email} has an account here, a sign-in link is on its way. It works
          for fifteen minutes. If nothing arrives, ask an administrator of your organization.
        </p>
        <div className="mt-4">
          <Button
            onClick={() => {
              refocus.current = true;
              setSent(false);
            }}
          >
            Use a different address
          </Button>
        </div>
      </div>
    );
  }

  return (
    <>
      <div className="mt-6 flex items-center gap-3" aria-hidden="true">
        <span className="h-px flex-1 bg-rule" />
        <span className="text-[11.5px] uppercase tracking-wide text-muted">or</span>
        <span className="h-px flex-1 bg-rule" />
      </div>
      <form className="mt-5" onSubmit={send}>
        <Field
          label="Email address"
          error={error}
          // The link only reaches an address that was invited into an
          // organization. A brand new address gets the same "check your mail"
          // sentence as an invited one, deliberately, so this field cannot be
          // used to ask whether somebody works here, which also means it
          // cannot tell a newcomer that no mail is coming. The hint says it
          // up front instead, before they wait on a link that was never sent.
          hint={
            signupsOpen
              ? "We email you a link that signs you in, with no password. It works for addresses already invited to an organization. New accounts start with GitHub."
              : "We email you a link that signs you in, with no password. It works for addresses already invited to an organization."
          }
        >
          <input
            className={inputClass}
            type="email"
            name="email"
            required
            autoComplete="email"
            placeholder="you@example.com"
            ref={field}
            value={email}
            onChange={(e) => setEmail(e.target.value)}
          />
        </Field>
        <div className="mt-4">
          <Button type="submit" variant="secondary" busy={busy} disabled={email.trim() === "" || wait > 0}>
            {busy ? "Sending a link" : "Send a sign-in link"}
          </Button>
        </div>
      </form>
    </>
  );
}

function SignIn({ session }: { session: Session }) {
  // A control plane that predates the methods field answers without one, and
  // GitHub is the way in that has always existed. Read as "GitHub only"
  // rather than as "none", so an older API is a page with one button on it
  // instead of a page with none.
  const methods = session.methods ?? ["github"];
  const back = returnTo();
  const githubSignInHref = back
    ? `/auth/github?redirect_to=${encodeURIComponent(back)}`
    : "/auth/github";
  return (
    <Standalone title="Sign in" width={400}>
      <Lede>
        {session.signupsOpen
          ? "Sign in with GitHub. On your first visit, you connect your organization and repositories."
          : "This installation is invitation only. Sign in with the GitHub account that was invited."}
      </Lede>
      <div className="mt-6">
        <LinkButton href={githubSignInHref} full>
          <GitHubMark />
          Continue with GitHub
        </LinkButton>
      </div>
      {methods.includes("email") ? <EmailSignIn signupsOpen={session.signupsOpen === true} /> : null}
      <p className="mt-6 text-[12.5px] leading-6 text-muted">
          Antifailure is open source and also runs on your own machine. The{" "}
          <a
            className="text-ink underline decoration-[rgba(16,16,16,0.25)] underline-offset-4 hover:decoration-ink"
            href="https://antifailure.dev/docs/getting-started/quickstart"
          >
            quickstart
          </a>{" "}
        works without an account.
      </p>
    </Standalone>
  );
}

/**
 * Signed in, and in no organization.
 *
 * Not an error and not an empty dashboard. Being let through the door is not
 * being given a tenant, and saying so is the difference between a product that
 * is waiting and one that looks broken.
 *
 * THREE DIFFERENT SCREENS, and the session decides which. Two of the three were
 * added within a week of each other and they answer different questions, so the
 * copy is chosen by both facts rather than by whichever was checked last.
 *
 * With self serve signup ON, arriving here means the provisioning step did not
 * produce an organization. That is rare and is worth REPORTING rather than
 * dressing up as a normal wait: the commonest cause is a slug another account
 * already holds, which the signup deliberately will not adopt. Telling somebody
 * to install an App when the plane was supposed to have handed them a tenant is
 * telling them to fix something that is not their problem.
 *
 * With it OFF, this is the ordinary state: membership arrives when the GitHub
 * App reports an installation or when somebody sends an invitation.
 *
 * And the install address is optional, and BOTH ACTIONS USED TO BE HIDDEN WITH
 * IT. That is how this screen became a dead end on two control planes at once:
 * the copy told somebody to install the App and then recheck their membership,
 * and the only button under it was Sign out. Checking membership is
 * `/auth/github`, which never needed the install address for anything, so it is
 * offered either way and becomes the primary action when there is nothing to
 * install from. The copy changes with it, because prose that names an action
 * the page cannot offer is the failure rather than a symptom of it.
 */
function NoOrganization({ session }: { session: Session }) {
  const shouldHaveOne = session.selfServeSignup === true;
  return (
    <Standalone title="No organization yet" width={440}>
      <Lede>
        You are signed in as {session.label}. Your account is not in an organization here, so there is nothing to show yet.
      </Lede>
      <Lede>
        {shouldHaveOne
          ? "Signing up normally creates one for you, but its name is already in use. Install the GitHub App on an organization to join it, or ask somebody to invite you."
          : session.githubAppInstallUrl
            ? "Install the GitHub App on the organization you want to connect, then check your membership again below. An invitation from a member also works."
            : "You join through the GitHub App or an invitation. If your organization is already connected, check again below. If not, ask whoever runs this installation for the address to install its GitHub App."}
      </Lede>
      <div className="mt-6 space-y-3">
        {session.githubAppInstallUrl ? (
          <LinkButton href={session.githubAppInstallUrl} full>
            <GitHubMark />
            Install the GitHub App
          </LinkButton>
        ) : null}
        <LinkButton
          href="/auth/github"
          full
          variant={session.githubAppInstallUrl ? "secondary" : "primary"}
        >
          Check my GitHub membership
        </LinkButton>
      </div>
      <div className="mt-6">
        <SignOutButton />
      </div>
    </Standalone>
  );
}

function useSignOut() {
  const [busy, setBusy] = useState(false);
  const signOut = async () => {
    setBusy(true);
    try {
      await rest("/auth/signout", { method: "POST" });
    } finally {
      window.location.href = "/";
    }
  };
  return { busy, signOut };
}

/** Sign out on a light surface: the no-organization screen. */
function SignOutButton() {
  const { busy, signOut } = useSignOut();
  return (
    <Button busy={busy} onClick={signOut}>
      <IconSignOut className="h-4 w-4" />
      Sign out
    </Button>
  );
}

/**
 * Sign out on the black chrome: the same row the operator portal's rail ends
 * in, at the rail's own text tone, rather than a white bordered button that
 * would be the brightest thing on the rail. `full` for the rail, where it
 * spans the column; without it for the lapsed header, where it sits beside
 * the wordmark.
 */
function RailSignOut({ full = false }: { full?: boolean }) {
  const { busy, signOut } = useSignOut();
  return (
    <button
      type="button"
      onClick={signOut}
      disabled={busy}
      aria-busy={busy || undefined}
      className={`flex min-h-11 items-center gap-2.5 rounded-md px-2.5 text-[13.5px] leading-5 text-[rgba(255,255,255,0.72)] transition-colors hover:bg-[rgba(255,255,255,0.07)] hover:text-white disabled:cursor-not-allowed disabled:opacity-55 lg:min-h-9 ${
        full ? "w-full" : ""
      }`}
    >
      <IconSignOut className="h-4 w-4 shrink-0" />
      Sign out
    </button>
  );
}

/* -------------------------------------------------------------------------
 * Signed in
 * ---------------------------------------------------------------------- */

/**
 * The rail is black, and it is the operator portal's black.
 *
 * The two consoles are one product served from one origin, and until now
 * they had two rails: the portal's near-black one with white text, written
 * so an operator could tell the two windows apart across a desk, and this
 * one, off-white with grey text, written first and never brought back into
 * line. Side by side the customer console read as the older of the two.
 * These are the portal's tokens, by value: the same bg-ink, the same 0.72
 * white at rest and white on the current entry, the same 0.12 white pill
 * behind it and 0.07 on hover, and the same inverted focus ring, which
 * globals.css draws in white on any surface marked data-surface="inverted".
 * What is kept from this side is the row height: 36 pixels in the desktop
 * rail, which is the console's density decision, and 44 in the drawer,
 * where a thumb is the pointer.
 *
 * Measured on #101010: white is 18.4:1, the 0.72 white is 10.0:1, the 0.6
 * white under the name is 7.2:1, and white on the 0.12 pill is 14.1:1.
 */
function railLinkClass(active: boolean): string {
  return `flex min-h-11 items-center gap-2.5 rounded-md px-2.5 text-[13.5px] leading-5 tracking-snug transition-colors lg:min-h-9 ${
    active
      ? "bg-[rgba(255,255,255,0.12)] font-medium text-white"
      : "text-[rgba(255,255,255,0.72)] hover:bg-[rgba(255,255,255,0.07)] hover:text-white"
  }`;
}

/** The wordmark on the black chrome. The mark keeps its green; the name is
 *  white, the same weight and tracking as the portal's OPERATOR. */
function Wordmark({ href, className = "" }: { href: string; className?: string }) {
  return (
    <Link href={href} className={`flex items-center gap-2 rounded-md px-2.5 ${className}`}>
      <LogoMark className="h-[18px] w-[18px]" />
      <span className="text-[13px] font-semibold uppercase tracking-[0.12em] text-white">
        Antifailure
      </span>
    </Link>
  );
}

function NavList({ onNavigate }: { onNavigate?: () => void }) {
  const pathname = usePathname();
  const session = useSessionContext();
  // Appended rather than merged into NAV, so the operator's one extra entry
  // sits at the end and the order every customer sees never moves.
  const items = mayReadAnalytics(session.data) ? [...NAV, ...OPERATOR_NAV] : NAV;
  return (
    <ul className="space-y-0.5">
      {items.map(({ href, label, Icon }) => {
        const active = pathname === href || (href === "/changes" && pathname === "/changes/record");
        return (
          <li key={href}>
            <NavLink
              href={href}
              onClick={onNavigate}
              aria-current={active ? "page" : undefined}
              className={railLinkClass(active)}
            >
              <Icon className="h-4 w-4 shrink-0" />
              {label}
            </NavLink>
          </li>
        );
      })}
    </ul>
  );
}

function OrganizationChoice({ session, inverted = false }: { session: Session; inverted?: boolean }) {
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const choices = session.organizations ?? [];
  const current = choices.find((org) => org.current);
  const choosing = !session.orgId;

  async function open(orgId: string) {
    setBusy(orgId);
    setError(null);
    try {
      const result = await rest<{ orgId: string; csrfToken: string }>("/auth/organization", {
        method: "POST",
        csrf: session.csrfToken,
        body: { orgId },
      });
      if (result?.orgId !== orgId || !result.csrfToken) throw new Error();
      // Drop every mounted query and the previous organization's navigation state.
      window.location.replace(organizationDestination(window.location, choosing));
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not open the organization. Try again.");
      setBusy(null);
    }
  }

  const notice = error ? (
    <p role="alert" className={`mt-2 text-[13px] leading-5 ${inverted ? "text-white" : "text-fail"}`}>
      {error}
    </p>
  ) : null;
  if (choosing) {
    return (
      <Standalone title="Choose an organization" width={460}>
        <Lede>Signed in as {session.label}</Lede>
        <ul className="mt-6 divide-y divide-rule border-y border-rule">
          {choices.map((org) => (
            <li key={org.id}>
              <button
                type="button"
                disabled={busy !== null}
                onClick={() => open(org.id)}
                className="flex min-h-11 w-full items-center justify-between gap-3 rounded-md px-2.5 py-3 text-left text-ink hover:bg-card focus-visible:outline-2 disabled:cursor-wait"
              >
                <span className="min-w-0 [overflow-wrap:anywhere]">
                  <span className="block text-[15px] font-medium">{org.name}</span>
                  {org.slug !== org.name && <span className="block text-[13px] text-muted">{org.slug}</span>}
                </span>
                <span className="shrink-0 text-[13px] text-muted">
                  {busy === org.id ? "Opening…" : org.role}
                </span>
              </button>
            </li>
          ))}
        </ul>
        {notice}
        <div className="mt-6"><SignOutButton /></div>
      </Standalone>
    );
  }

  const name = current?.name ?? session.orgSlug;
  if (!choices.length || (choices.length === 1 && current)) {
    return name ? <p className="truncate px-2.5 text-[14px] font-medium" title={name}>{name}</p> : null;
  }
  return (
    <div className="min-w-0">
      <select
        aria-label="Change organization"
        className={`${selectClass} w-full font-medium focus-visible:ring-2 focus-visible:ring-current ${
          inverted ? "border-[rgba(255,255,255,0.22)] bg-transparent text-white focus:border-white [&>option]:bg-card [&>option]:text-ink" : ""}`}
        disabled={busy !== null}
        value={current?.id ?? ""}
        onChange={(event) => open(event.target.value)}
      >
        {!current ? <option value="" disabled>{name ?? "Choose an organization"}</option> : null}
        {choices.map((org) => (
          <option key={org.id} value={org.id}>{organizationLabel(org, choices)}</option>
        ))}
      </select>
      {busy ? <p role="status" className="mt-2 text-[13px]">Opening organization…</p> : null}
      {notice}
    </div>
  );
}

function Who({ session }: { session: Session }) {
  return (
    <div className="mt-4 border-t border-[rgba(255,255,255,0.14)] pt-3">
      <p className="truncate px-2.5 text-[12.5px] font-medium text-white" title={session.label}>
        {session.label}
      </p>
      <p className="mt-0.5 truncate px-2.5 text-[11.5px] uppercase tracking-[0.1em] text-[rgba(255,255,255,0.6)]">
        {session.role ?? "no role"}
      </p>
      <div className="mt-2">
        <RailSignOut full />
      </div>
    </div>
  );
}

function SessionRefreshNotice({ page = false }: { page?: boolean }) {
  const session = useSessionContext();
  if (!session.refreshError) return null;
  const notice = (
    <div
      role="status"
      className="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border border-rule bg-[rgba(138,90,0,0.12)] px-4 py-3"
    >
      <p className="text-[12.5px] leading-5 text-ink">
        Could not refresh your session. Controls may be out of date.
      </p>
      <Button onClick={session.reload}>Try again</Button>
    </div>
  );
  return page ? (
    <div className="mx-auto w-full max-w-[1120px] px-5 pt-5 sm:px-8 lg:px-10">
      {notice}
    </div>
  ) : notice;
}

/**
 * The navigation, on a phone.
 *
 * A native `dialog` opened with `showModal`, the same choice the operator
 * portal's NavDrawer and `Confirm` make. It brings focus containment, Escape,
 * an inert background and `aria-modal` with it, and it restores focus to the
 * button that opened it on close. This drawer used to be a hand rolled overlay
 * that had Escape and the focus moves but none of the rest: Tab walked out of
 * it into the page hidden behind the scrim, a screen reader read that page as
 * if the menu were not there, and the scrim itself was a second "Close the
 * menu" button, an invisible full screen control first in the tab order.
 *
 * The element does not keep the page still underneath, so the body is locked
 * here and unlocked in the same effect's teardown, which an unmount while open
 * also runs.
 *
 * A window that widens past the phone layout while the menu is open closes it.
 * The drawer is `lg:hidden`, and a modal dialog that is hidden still makes the
 * whole page inert, so a tablet turned to landscape with the menu open would
 * otherwise be left with a page nothing on it can be clicked.
 */
function MenuDrawer({
  open,
  session,
  onClose,
}: {
  open: boolean;
  session: Session;
  onClose: () => void;
}) {
  const ref = useRef<HTMLDialogElement>(null);

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    if (open && !el.open) el.showModal();
    if (!open && el.open) el.close();
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const previous = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    // 64rem is Tailwind's lg, the width the desktop rail takes over at.
    const wide = window.matchMedia("(min-width: 64rem)");
    const onWide = () => {
      if (wide.matches) onClose();
    };
    wide.addEventListener("change", onWide);
    return () => {
      document.body.style.overflow = previous;
      wide.removeEventListener("change", onWide);
    };
  }, [open, onClose]);

  return (
    <dialog
      ref={ref}
      data-surface="inverted"
      aria-label="Menu"
      // Escape fires cancel. Closing through the parent's state keeps the
      // element and `menu` agreeing about whether the drawer is open.
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
      // A close the browser makes on its own, such as a close request Chrome
      // sends as a cancel that cannot be prevented, still has to reach the
      // parent. Otherwise `menu` stays true with the drawer shut, and the menu
      // button, which only ever opens it, stops doing anything. `open` is
      // false when this effect closed it, so that close is not echoed back.
      onClose={() => {
        if (open) onClose();
      }}
      onClick={(e) => {
        // The backdrop is this element's own pseudo element, so a click on it
        // targets the dialog. Anything inside the panel stops before here.
        if (e.target === ref.current) onClose();
      }}
      // m-0 with ml-auto puts it against the right edge, where the menu button
      // is, instead of the middle where the user agent would centre it.
      className="m-0 ml-auto h-dvh max-h-dvh w-[min(300px,86vw)] max-w-full overflow-y-auto border-l border-rule bg-ink p-0 backdrop:bg-[rgba(16,16,16,0.55)] lg:hidden"
    >
      <div className="flex min-h-dvh flex-col px-3 py-4">
        <div className="flex items-center justify-between px-2.5">
          <span className="text-[13px] font-semibold uppercase tracking-[0.12em] text-white">
            Menu
          </span>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close the menu"
            className="-mr-1 grid h-11 w-11 place-items-center rounded-md text-white hover:bg-[rgba(255,255,255,0.1)]"
          >
            <svg viewBox="0 0 20 20" className="h-4 w-4" fill="none" aria-hidden>
              <path d="M5 5l10 10M15 5L5 15" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
            </svg>
          </button>
        </div>
        <div className="mt-4 text-white"><OrganizationChoice session={session} inverted /></div>
        <nav aria-label="Dashboard" className="mt-5 flex-1">
          <NavList onNavigate={onClose} />
        </nav>
        <Who session={session} />
      </div>
    </dialog>
  );
}

export function Shell({ children }: { children: ReactNode }) {
  const session = useSessionContext();
  // Counted again each time somebody asks again.
  const [slow, setSlow] = useState(false);
  const [asked, setAsked] = useState(0);
  const waiting = session.status === "loading";
  useEffect(() => {
    if (!waiting) {
      setSlow(false);
      return undefined;
    }
    const timer = setTimeout(() => setSlow(true), PATIENCE_MS);
    return () => clearTimeout(timer);
  }, [waiting, asked]);
  const pathname = usePathname();
  const [menu, setMenu] = useState(false);
  // Stable, because the drawer's effect depends on it and a new function on
  // every render would unlock and relock the page each time.
  const closeMenu = useCallback(() => setMenu(false), []);

  // A server that accepts the connection and never answers leaves the request
  // open for minutes, and the mark on its own says nothing about that.
  if (session.status === "loading" && slow) {
    return (
      <Standalone title="This is taking longer than usual" width={400} alert>
        <Lede>Antifailure has not answered yet. Wait a little longer, or try again.</Lede>
        <div className="mt-6">
          <Button
            onClick={() => {
              setSlow(false);
              setAsked((n) => n + 1);
              session.reload();
            }}
          >
            Try again
          </Button>
        </div>
      </Standalone>
    );
  }

  if (session.status === "loading") {
    return (
      <div className="grid min-h-dvh place-items-center" role="status">
        <LogoMark className="h-8 w-8 opacity-40" />
        <span className="sr-only">Loading</span>
      </div>
    );
  }

  // A session endpoint that cannot be reached is not the same as being signed
  // out, and offering "Continue with GitHub" to somebody whose network is down
  // sends them through an OAuth round trip to land back here.
  if (session.status === "error") {
    return (
      <Standalone title="Antifailure did not answer" width={400} alert>
        <Lede>{session.error?.message}</Lede>
        <div className="mt-6">
          <Button onClick={session.reload}>Try again</Button>
        </div>
      </Standalone>
    );
  }

  const me = session.data as Session;
  if (!me.signedIn) return <SignIn session={me} />;
  if (!me.orgId) {
    return me.organizations?.length ? <OrganizationChoice session={me} /> : <NoOrganization session={me} />;
  }

  // The first sign-in walk is the whole window, the way the sign-in screen it
  // follows is the whole window: a cover pane and a column of steps, with no
  // rail beside it. It still needs everything above this line, because a
  // person who is signed out or in no organization has nothing to set up yet,
  // and it stays inside this group so the session is fetched once and read
  // from context rather than a second time. The lapsed plan screens below
  // still win: an organization whose access has closed is not being asked
  // where it will use the product.
  const needsPlan = me.hostedRequiredPlan && me.hostedAccess === false;
  if (pathname === "/start" && !needsPlan) {
    return (
      <div className="min-h-dvh">
        {session.refreshError ? (
          <div className="px-5 pt-5 sm:px-8">
            <SessionRefreshNotice />
          </div>
        ) : null}
        {children}
      </div>
    );
  }

  // The billing page answers under billing.manage, which only an owner holds.
  // An admin, member or viewer sent to /plan gets a refusal, so this screen
  // used to offer everybody exactly one action and offer three of the four
  // roles an action that could not work.
  const mayBill = may(me.role, "billing.manage");
  const lapsedNav = LAPSED_NAV.filter((item) => item.href !== "/plan" || mayBill);
  if (needsPlan && !LAPSED_PATHS.includes(pathname)) {
    return (
      <Standalone title="Enterprise access required" width={460}>
        <Lede>
          This installation is for organizations on the enterprise plan. App copies, runs,
          masking, network rules and the audit log are closed until you subscribe.
        </Lede>
        <Lede>
          You can still take a copy of everything, sign sessions out, delete the organization
          and close your account.
        </Lede>
        {session.refreshError ? (
          <div className="mt-5">
            <SessionRefreshNotice />
          </div>
        ) : null}
        <div className="mt-6 space-y-3">
          <OrganizationChoice session={me} />
          {mayBill ? (
            <LinkButton href="/plan" full>
              Open plan and billing
            </LinkButton>
          ) : null}
          <LinkButton href="/exits" full variant={mayBill ? "secondary" : "primary"}>
            Your data and account
          </LinkButton>
          {mayBill ? null : (
            <p className="text-[12.5px] leading-6 text-muted">
              Only an owner can subscribe, and your role is{" "}
              {me.role ?? "unknown"}. Ask an owner to open plan and billing.
            </p>
          )}
          <div className="flex justify-center pt-1">
            <SignOutButton />
          </div>
        </div>
      </Standalone>
    );
  }

  if (needsPlan) {
    return (
      <div className="min-h-dvh">
        <header data-surface="inverted" className="border-b border-rule bg-ink">
          <div className="mx-auto flex min-h-14 w-full max-w-[1120px] items-center justify-between gap-4 px-5 sm:px-8 lg:px-10">
            <Wordmark href={mayBill ? "/plan" : "/exits"} className="-ml-2.5 min-h-11" />
            <RailSignOut />
          </div>
          <div className="mx-auto w-full max-w-[1120px] px-5 pb-2 text-white sm:px-8 lg:px-10">
            <OrganizationChoice session={me} inverted />
          </div>
          {/* The second row carries the label and the two links.

              The label was on the top row and hidden below sm, which is a
              problem on a screen that asks you to type it back: closing an
              account confirms against it. Putting it back on the top row at
              320 truncated it to two characters, which is worse than absent. It
              gets its own line instead, where it fits whole at every width.

              The links are hidden when only one survives the filter, which is
              what a member, an admin or a viewer sees: a single tab, always
              active, pointing at the page you are already on, is chrome that
              carries no information. */}
          <div className="mx-auto flex w-full max-w-[1120px] flex-wrap items-center justify-between gap-x-4 gap-y-1 px-5 pb-2 sm:px-8 lg:px-10">
            {lapsedNav.length > 1 ? (
              <nav aria-label="Available on a lapsed plan">
                <ul className="flex flex-wrap gap-1">
                  {lapsedNav.map((item) => {
                    const active = pathname === item.href;
                    return (
                      <li key={item.href}>
                        <NavLink
                          href={item.href}
                          aria-current={active ? "page" : undefined}
                          className={railLinkClass(active)}
                        >
                          {item.label}
                        </NavLink>
                      </li>
                    );
                  })}
                </ul>
              </nav>
            ) : (
              <span />
            )}
            <span className="min-w-0 truncate py-1 text-[12.5px] text-[rgba(255,255,255,0.72)]">
              Signed in as {me.label}
            </span>
          </div>
        </header>
        <main>
          <SessionRefreshNotice page />
          {children}
        </main>
      </div>
    );
  }

  return (
    <div className="min-h-dvh lg:grid lg:grid-cols-[236px_1fr]">
      {/* Desktop rail. It scrolls on its own rather than with the page, so a
          short viewport reaches Sign out without taking the content with it. */}
      <aside
        data-surface="inverted"
        className="sticky top-0 hidden h-dvh flex-col overflow-y-auto border-r border-rule bg-ink px-3 py-4 lg:flex"
      >
        <Wordmark href="/environments" />
        <div className="mt-6 text-white"><OrganizationChoice session={me} inverted /></div>
        <nav aria-label="Dashboard" className="mt-4 flex-1">
          <NavList />
        </nav>
        <Who session={me} />
      </aside>

      {/* Mobile bar */}
      <header
        data-surface="inverted"
        className="sticky top-0 z-30 flex h-14 items-center justify-between border-b border-rule bg-ink px-4 lg:hidden"
      >
        <Wordmark href="/environments" className="-ml-2.5 min-h-11" />
        <button
          type="button"
          onClick={() => setMenu(true)}
          aria-expanded={menu}
          aria-label="Open the menu"
          className="-mr-1 grid h-11 w-11 place-items-center rounded-md text-white hover:bg-[rgba(255,255,255,0.1)]"
        >
          <svg viewBox="0 0 20 20" className="h-5 w-5" fill="none" aria-hidden>
            <path d="M3 6h14M3 10h14M3 14h14" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
          </svg>
        </button>
      </header>

      <MenuDrawer open={menu} session={me} onClose={closeMenu} />

      <main className="min-w-0">
        <SessionRefreshNotice page />
        {children}
      </main>
    </div>
  );
}
