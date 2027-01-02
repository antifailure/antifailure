"use client";

import {
  cloneElement,
  isValidElement,
  useEffect,
  useId,
  useRef,
  useState,
  type ReactNode,
} from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { ApiError } from "@/lib/api";
import { ago, when } from "@/lib/format";
import { PATIENCE_MS } from "@/lib/patience";
import { ROW_CONTROLS, rowTakesClick } from "@/lib/row-click";
import { LogoMark } from "@/components/icons";
import { runKindWord, toneFor, wordFor, type Tone } from "@/lib/tone";

// Re-exported rather than moved outright. Sixteen files import `toneFor` and
// `Tone` from here, and the reason it now LIVES in lib/ is that this file is a
// .tsx: `node --test` strips types and cannot parse JSX, so nothing in it can
// be tested, and the console's one shared colour decision was therefore the one
// piece of logic in the design system no test could reach.
export { runKindWord, toneFor, wordFor };
export type { Tone };

/* -------------------------------------------------------------------------
 * Surfaces
 * ---------------------------------------------------------------------- */

export function Page({
  title,
  lede,
  actions,
  children,
}: {
  title: string;
  lede?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="mx-auto w-full max-w-[1120px] px-5 py-8 sm:px-8 lg:px-10">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <h1 className="text-[26px] font-semibold leading-dense tracking-tighter text-ink">
            {title}
          </h1>
          {lede ? (
            <p className="mt-2 max-w-[74ch] text-pretty text-[13.5px] leading-6 text-muted">{lede}</p>
          ) : null}
        </div>
        {actions ? (
            // max-w-full, or an actions block wider than the card, such as a
            // long error message beside a button, is clipped by the
            // overflow-hidden on the section and simply disappears at a phone
            // width. shrink-0 still keeps a short one from being squeezed by
            // the title.
            <div className="flex min-w-0 max-w-full shrink-0 items-center gap-2">{actions}</div>
          ) : null}
      </div>
      <div className="af-sections mt-7">{children}</div>
    </div>
  );
}

/**
 * Around whatever stands in for an answer that can be another height, so that
 * what follows it waits. TableSkeleton and CardSkeleton are inside one already;
 * this is for a wait drawn by hand.
 *
 * Every section of a page fetches for itself, and no placeholder knows how many
 * rows are coming. So each answer that landed was another height than its
 * placeholder and pushed every section below it: half the window on the
 * environments page, under somebody already reading it or reaching for a
 * button. What comes after a placeholder is therefore not shown until that
 * placeholder has its answer, and then it appears where it stays.
 *
 * The rule is in globals.css. It is `visibility`, so a section that is not
 * shown yet keeps its place and cannot be reached by a keyboard or a screen
 * reader either: nobody lands on a control that is about to move. And it holds
 * back only what has not been on screen, so a filter, a retry or a card that
 * opens above a list takes nothing away from somebody who is using it.
 *
 * It holds for PATIENCE_MS. A request that hangs costs the reader that long and
 * no longer.
 */
export function Placeholder({
  className,
  role,
  children,
}: {
  className?: string;
  role?: "status";
  children: ReactNode;
}) {
  const [holds, setHolds] = useState(true);
  useEffect(() => {
    const timer = setTimeout(() => setHolds(false), PATIENCE_MS);
    return () => clearTimeout(timer);
  }, []);
  return (
    <div data-placeholder={holds ? "holds" : "waits"} className={className} role={role}>
      {children}
    </div>
  );
}

/**
 * Every screen that is the whole window rather than a page inside the chrome:
 * sign in, no organization, the control plane did not answer, not found, and
 * the three states of device approval.
 *
 * There were six of these and they had four heading sizes (26, 28, 30) and
 * four different primary buttons (h-9/h-10/h-11, two radii, three type sizes)
 * between them, because each was written on its own. One component means the
 * sign-in screen and the 404 are demonstrably the same product.
 */
export function Standalone({
  title,
  width = 420,
  alert = false,
  children,
}: {
  title: string;
  width?: number;
  alert?: boolean;
  children: ReactNode;
}) {
  return (
    <main className="grid min-h-dvh place-items-center px-5 py-10">
      <div
        className="w-full"
        style={{ maxWidth: `${width}px` }}
        role={alert ? "alert" : undefined}
      >
        <LogoMark className="h-9 w-9" />
        <h1 className="mt-7 text-[28px] font-semibold leading-dense tracking-tighter text-ink">
          {title}
        </h1>
        {children}
      </div>
    </main>
  );
}

/** Body copy on a standalone screen. One size, one measure, everywhere. */
export function Lede({ children }: { children: ReactNode }) {
  return <p className="mt-3 max-w-[52ch] text-[13.5px] leading-6 text-muted">{children}</p>;
}

/**
 * A link that is the primary action. The same box as `Button` variant
 * "primary", because it does the same job and a person cannot see which of
 * them is an anchor. Beside other controls it is their height, and only the
 * full width one on a screen of its own is larger.
 */
export function LinkButton({
  href,
  children,
  newTab = false,
  full = false,
  variant = "primary",
}: {
  href: string;
  children: ReactNode;
  newTab?: boolean;
  full?: boolean;
  variant?: "primary" | "secondary";
}) {
  const tone =
    variant === "primary"
      ? "bg-ink text-white hover:bg-[#2b2b2b]"
      : "border border-rule bg-card text-ink hover:border-rule-strong";
  return (
    <a
      href={href}
      target={newTab ? "_blank" : undefined}
      rel={newTab ? "noopener noreferrer" : undefined}
      className={`inline-flex h-11 items-center justify-center gap-2.5 rounded-md font-medium transition-colors ${tone} ${
        full ? "w-full px-4 text-[14px]" : "px-3.5 text-[13px] sm:h-9"
      }`}
    >
      {children}
    </a>
  );
}

export function Card({
  title,
  note,
  actions,
  children,
  className = "",
}: {
  title?: string;
  note?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section
      className={`overflow-hidden rounded-lg border border-rule bg-card ${className}`}
    >
      {title ? (
        <header className="flex flex-wrap items-center justify-between gap-3 border-b border-rule px-4 py-3">
          <div className="min-w-0">
            <h2 className="text-[13px] font-semibold tracking-extra-tight text-ink">{title}</h2>
            {note ? <p className="mt-0.5 text-[12px] leading-5 text-dim">{note}</p> : null}
          </div>
          {actions ? (
            // max-w-full, or an actions block wider than the card, such as a
            // long error message beside a button, is clipped by the
            // overflow-hidden on the section and simply disappears at a phone
            // width. shrink-0 still keeps a short one from being squeezed by
            // the title.
            <div className="flex min-w-0 max-w-full shrink-0 items-center gap-2">{actions}</div>
          ) : null}
        </header>
      ) : null}
      {children}
    </section>
  );
}

/* -------------------------------------------------------------------------
 * Tables
 *
 * A wrapper that scrolls on its own rather than letting a wide table push the
 * page sideways, which is the single most common way a console breaks on a
 * phone.
 * ---------------------------------------------------------------------- */

export function TableWrap({ children }: { children: ReactNode }) {
  return <div className="scroll-x w-full">{children}</div>;
}

export function Table({
  children,
  className = "sm:min-w-[520px]",
}: {
  children: ReactNode;
  /**
   * The minimum width, which decides whether the wrapper scrolls or the
   * columns squeeze. 520 suits the four and five column tables it was written
   * for. A wider one has to say so: when the columns' own minimum widths add
   * up to more than this, the browser does not scroll, it overflows the last
   * cell out of the table box, and a button in that cell paints past the last
   * rule and flush against the card edge.
   */
  className?: string;
}) {
  return (
    <table className={`af-table w-full border-collapse text-left text-[13px] ${className}`}>
      {children}
    </table>
  );
}

export function Th({
  children,
  numeric = false,
  action = false,
}: {
  children: ReactNode;
  numeric?: boolean;
  /** The column of buttons at the end of a row, which sits against the right edge. */
  action?: boolean;
}) {
  return (
    <th
      scope="col"
      className={`whitespace-nowrap border-b border-rule px-4 py-2.5 text-[11px] font-medium uppercase tracking-[0.08em] text-dim ${
        numeric || action ? "text-right" : ""
      }`}
    >
      {children}
    </th>
  );
}

export function Td({
  children,
  label,
  numeric = false,
  action = false,
  mono = false,
  className = "",
}: {
  children: ReactNode;
  /** The column this cell is in, repeated beside it once the table stacks on a
   *  phone. Give it the same string as the `Th`. Omit it on the cell that
   *  names the row: that one leads the stacked record on its own. */
  label?: string;
  numeric?: boolean;
  /** Set together with `action` on the `Th`. */
  action?: boolean;
  mono?: boolean;
  className?: string;
}) {
  return (
    <td
      data-label={label}
      className={`border-b border-rule px-4 py-2.5 align-middle text-ink ${
        numeric ? "tnum text-right" : action ? "text-right" : ""
      } ${mono ? "font-mono text-[12px]" : ""} ${className}`}
    >
      {/* One wrapper, so that when the table stacks on a phone the cell is a
          two-item grid, heading then value, however many nodes the value
          is made of. Without it a cell like "branch #1482" put the branch in
          one grid slot and the number in the next row's heading slot. */}
      <span className="af-cell">{children}</span>
    </td>
  );
}

export function Row({ children, onClick }: { children: ReactNode; onClick?: () => void }) {
  if (!onClick) return <tr>{children}</tr>;
  return (
    <tr
      onClick={(e) => {
        const onControl = (e.target as Element).closest(ROW_CONTROLS) !== null;
        if (rowTakesClick({
          altKey: e.altKey, ctrlKey: e.ctrlKey, metaKey: e.metaKey, shiftKey: e.shiftKey,
          defaultPrevented: e.defaultPrevented, onControl,
        })) onClick();
      }}
      className="cursor-pointer transition-colors hover:bg-[rgba(16,16,16,0.035)]"
    >
      {children}
    </tr>
  );
}

/**
 * A full width line under the row above it, for the one value in a row that is
 * too long to be a column.
 *
 * The runs page carried a reproduction as the seventh column of its verdicts
 * table. A reproduction is several sentences, so the column asked for the width
 * of its longest line, the table was given a minimum of 860px to hold it, and
 * every window whose content area was narrower than that, which is every laptop
 * width from 640 to 1279 once the 236px rail is taken off, scrolled the table
 * sideways and cut the column off at the card's edge. Above that it fitted and
 * was a 259px box scrolling a 780px sentence, so the reproduction was cut off
 * inside its own box at every width instead. Under the row it has the table's
 * whole width and the columns keep theirs.
 *
 * `span` is the number of columns in the table, so the line covers all of them.
 * The rule that joins it to its row, with no hairline between the two, is in
 * globals.css beside the other table rules, because it is a selector on the row
 * ABOVE this one and no class on this element can reach it.
 */
export function RowDetail({
  span,
  label,
  children,
}: {
  span: number;
  label: string;
  children: ReactNode;
}) {
  return (
    <tr className="af-detail">
      <td colSpan={span} className="border-b border-rule px-4 pb-3.5 pt-0 text-ink">
        <div className="af-cell">
          <p className="text-[11px] font-medium uppercase tracking-[0.08em] text-dim">{label}</p>
          <div className="mt-1.5">{children}</div>
        </div>
      </td>
    </tr>
  );
}

/**
 * The primary cell of a row that opens something.
 *
 * A `<tr onClick>` is invisible to a keyboard: it is not focusable, Enter does
 * nothing, and a screen reader is never told the row goes anywhere. Both list
 * screens shipped that way. Putting a real link in the first cell gives the
 * row one focusable, announced, Enter-activated target, and the row-wide click
 * stays as the mouse convenience it always was.
 */
export function CellLink({ href, children }: { href: string; children: ReactNode }) {
  // NavLink, not Link. This is rendered once per row, so a page of fifty rows
  // was fifty segment prefetches the moment the table appeared, the exact
  // storm NavLink's comment describes for the rail, and the fix had been
  // applied to the rail and not here.
  return (
    <NavLink
      href={href}
      className="-mx-1 -my-2 inline-flex min-h-11 items-center px-1 py-2 underline decoration-transparent underline-offset-4 hover:decoration-[rgba(16,16,16,0.35)] sm:min-h-0"
    >
      {children}
    </NavLink>
  );
}

/* -------------------------------------------------------------------------
 * Signals
 * ---------------------------------------------------------------------- */

/**
 * A moment in time, said twice.
 *
 * Four screens wrote `<span title={when(x)}>{ago(x)}</span>` by hand, which
 * puts the only precise answer in a tooltip, a thing a phone cannot show and
 * a screen reader announces inconsistently. This is a real `<time>`: the
 * machine-readable instant is the attribute, the exact local time is in the
 * accessible name, and "3h ago" is what the eye gets.
 */
export function When({ value }: { value: string | Date | null | undefined }) {
  const exact = when(value);
  if (exact === "--") return <span className="text-dim">--</span>;
  const iso = (value instanceof Date ? value : new Date(value as string)).toISOString();
  return (
    <time dateTime={iso} title={exact} aria-label={exact} className="whitespace-nowrap">
      {ago(value) || exact}
    </time>
  );
}


/**
 * A verdict, a status, a decision. Colour is never the only signal: the word
 * is the signal and the colour agrees with it, so this reads the same to
 * somebody who cannot tell the red from the green.
 */
export function Badge({ tone = "neutral", children }: { tone?: Tone; children: ReactNode }) {
  const styles: Record<Tone, string> = {
    pass: "text-pass bg-[rgba(30,122,58,0.1)]",
    fail: "text-fail bg-[rgba(179,38,30,0.1)]",
    warn: "text-warn bg-[rgba(138,90,0,0.12)]",
    neutral: "text-muted bg-[rgba(16,16,16,0.06)]",
  };
  return (
    <span
      className={`inline-flex items-center rounded-sm px-1.5 py-0.5 text-[11px] font-medium uppercase tracking-[0.05em] sm:whitespace-nowrap ${styles[tone]}`}
    >
      {children}
    </span>
  );
}

/**
 * A block of machine text: a command, a digest, a payload.
 *
 * Scrolls inside its own box rather than pushing the page sideways, which is
 * the whole reason a payload gets a component instead of a `<pre>` at each call
 * site.
 *
 * ON A PHONE IT WRAPS INSTEAD, and that is not decoration. Below 639px
 * globals.css sets `.scroll-x { overflow-x: visible }` deliberately, because
 * every table on that breakpoint has stopped being a table and has nothing left
 * to scroll. A `<pre>` does still have something to scroll, so on that
 * breakpoint alone this block would have been the one element on the page
 * ignoring the rule the rest of the console follows, and a reproduction payload
 * of any length would have pushed the whole document sideways. `max-sm` and not
 * a media query of its own so the two thresholds cannot drift apart.
 *
 * `wrap` is for text that is read rather than copied as one line: the steps of
 * a reproduction are sentences, and a box that scrolls a sentence sideways
 * shows the first forty characters of it and hides the rest behind a scroll
 * nobody finds. Wrapped, the whole of it is on screen at every width.
 */
export function Machine({ children, wrap = false }: { children: string; wrap?: boolean }) {
  const flow = wrap
    ? "whitespace-pre-wrap [overflow-wrap:anywhere]"
    : "scroll-x overflow-x-auto max-sm:whitespace-pre-wrap max-sm:break-all";
  return (
    <pre
      className={`max-w-full rounded-md border border-rule bg-paper px-3 py-2.5 font-mono text-[12px] leading-5 text-ink ${flow}`}
    >
      {children}
    </pre>
  );
}


/* -------------------------------------------------------------------------
 * Controls
 * ---------------------------------------------------------------------- */

export function Button({
  children,
  onClick,
  type = "button",
  variant = "secondary",
  disabled = false,
  busy = false,
  full = false,
  pressed,
}: {
  children: ReactNode;
  onClick?: () => void;
  type?: "button" | "submit";
  variant?: "primary" | "secondary" | "danger";
  disabled?: boolean;
  busy?: boolean;
  /** A toggle's state, for a button that stays on once pressed, such as a
   *  setup card's Done. Absent on an ordinary button, so a screen reader is
   *  not told an action has a state it does not have. */
  pressed?: boolean;
  /** Fills its container. `LinkButton` has had this since it was written and
   *  `Button` did not, which is why a sign-in form's submit rendered as a
   *  narrow box in the middle of a full-width field. The two components are
   *  the same box and a person cannot see which is an anchor, so they take
   *  the same props. */
  full?: boolean;
}) {
  // whitespace-nowrap, because a two word label breaking across two lines is
  // the shape a control has when it is in trouble, and it happened as soon as
  // a table put a button in a narrow column at a tablet width. A button that is
  // too wide for its column pushes the table into its own horizontal scroll,
  // which TableWrap already provides and which is the better failure.
  const base =
    "inline-flex h-11 items-center justify-center gap-2 whitespace-nowrap rounded-md px-3.5 text-[13px] font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-55 sm:h-9";
  const variants = {
    primary: "bg-ink text-white hover:bg-[#2b2b2b]",
    secondary: "border border-rule bg-card text-ink hover:border-rule-strong",
    danger: "border border-[rgba(179,38,30,0.35)] bg-card text-fail hover:bg-[rgba(179,38,30,0.06)]",
  };
  return (
    <button
      type={type}
      onClick={onClick}
      disabled={disabled || busy}
      aria-busy={busy || undefined}
      aria-pressed={pressed}
      className={`${base} ${variants[variant]} ${full ? "w-full" : ""}`}
    >
      {children}
    </button>
  );
}

export function Field({
  label,
  hint,
  error,
  children,
}: {
  label: string;
  hint?: ReactNode;
  error?: string | null;
  children: ReactNode;
}) {
  // The hint and the error sit outside the label, and that is load bearing
  // rather than tidy. A wrapping label computes ONE accessible name out of
  // everything inside it, so the sign-in field was named "Email address We
  // send a link that signs you in. No password." to every screen reader, and
  // to the agents that drive this console the same way. Six Dogfood workflows
  // came back blocked on it. A hint describes a field; it is not its name.
  const id = useId();
  const describedBy = error ? `${id}-error` : hint ? `${id}-hint` : undefined;
  const control =
    describedBy && isValidElement<{ "aria-describedby"?: string }>(children)
      ? cloneElement(children, { "aria-describedby": describedBy })
      : children;

  return (
    <div className="block">
      <label className="block">
        <span className="block text-[12px] font-medium text-muted">{label}</span>
        {control}
      </label>
      {error ? (
        <span id={`${id}-error`} role="alert" className="mt-1.5 block text-[12px] text-fail">
          {error}
        </span>
      ) : hint ? (
        <span id={`${id}-hint`} className="mt-1.5 block text-[12px] leading-5 text-dim">
          {hint}
        </span>
      ) : null}
    </div>
  );
}

/**
 * A select, styled as the input it sits beside.
 *
 * There were three of these: one on the repository picker, one on the members
 * table and one built out of `inputClass` on the network form, at two heights
 * and two paddings. The native arrow is kept: a custom one is a chevron to
 * maintain and a control that stops looking like the platform's.
 */
export const selectClass =
  "h-11 max-w-full rounded-md border border-rule bg-card px-2.5 text-[13px] text-ink outline-none focus:border-rule-strong disabled:cursor-not-allowed disabled:opacity-60 sm:h-9";

export const inputClass =
  "mt-1.5 h-11 w-full rounded-md border border-rule bg-card px-2.5 text-[13px] text-ink outline-none placeholder:text-dim focus:border-rule-strong sm:h-9";

/**
 * Puts a string on the clipboard and says so.
 *
 * Three screens had written this by hand: the same two second timer, the same
 * cleanup on unmount that two of them remembered, and the same swallowed
 * rejection. The swallow is the part worth keeping and worth explaining, so it
 * lives in one place: `navigator.clipboard` needs a secure origin, and a
 * control plane reached over plain http on a LAN is a real way this console is
 * used. Failing quietly there is correct, because the text beside the button
 * is selectable either way and a red error about a convenience is worse than
 * the convenience not happening.
 */
export function CopyButton({
  value,
  label = "Copy",
  said,
}: {
  value: string;
  /** What the button says at rest. It always says "Copied" afterwards. */
  label?: string;
  /** The whole sentence announced to a screen reader, since somebody who
   *  cannot see the button change is otherwise told nothing at all. */
  said?: string;
}) {
  const [copied, setCopied] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(
    () => () => {
      if (timer.current) clearTimeout(timer.current);
    },
    [],
  );
  return (
    <>
      <Button
        onClick={() => {
          void navigator.clipboard
            ?.writeText(value)
            .then(() => {
              setCopied(true);
              if (timer.current) clearTimeout(timer.current);
              timer.current = setTimeout(() => setCopied(false), 2000);
            })
            .catch(() => undefined);
        }}
      >
        {copied ? "Copied" : label}
      </Button>
      {/* aria-live rather than a tooltip, so the confirmation reaches somebody
          who is not looking at the button they just pressed. */}
      <span aria-live="polite" className="sr-only">
        {copied ? (said ?? "Copied to the clipboard") : ""}
      </span>
    </>
  );
}

/**
 * A command to run somewhere else, with the button that copies it.
 *
 * overflow-x-auto by hand, NOT the shared `.scroll-x` helper. That class turns
 * itself off below 640px, because the tables it was written for stop scrolling
 * and stack instead at that width. A command does not stack, so borrowing the
 * class clipped a long one dead at the card edge on a phone: no scrollbar, no
 * ellipsis, just a sentence that stopped.
 */
export function CommandBlock({
  command,
  said,
  label,
}: {
  command: string;
  said?: string;
  label?: string;
}) {
  return (
    <div className="flex flex-wrap items-start justify-between gap-3">
      <pre tabIndex={0} className="min-w-0 flex-1 overflow-x-auto rounded-md border border-rule bg-[rgba(16,16,16,0.03)] px-3 py-[9px] font-mono text-[12.5px] leading-6 sm:py-[5px] text-ink focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ink">
        <code>{command}</code>
      </pre>
      <CopyButton
        value={command}
        label={label}
        said={said ?? "Command copied to the clipboard"}
      />
    </div>
  );
}

/* -------------------------------------------------------------------------
 * The three states a screen is usually missing
 * ---------------------------------------------------------------------- */

/**
 * A single placeholder bar, the shape of the thing that is coming.
 *
 * Static, deliberately. Two screens reached for `animate-pulse` and a
 * skeleton that throbs is the loudest thing on a page that is, by definition,
 * showing nothing yet. The shape and the position are the signal; the
 * throbbing was decoration on top of a wait.
 */
export function Bar({ className = "h-3 w-full" }: { className?: string }) {
  return <span className={`block rounded-sm bg-[rgba(16,16,16,0.07)] ${className}`} />;
}

/** A skeleton shaped like the table it stands in for. How many rows are coming
 *  is not known, so what is below it waits: see Placeholder. */
export function TableSkeleton({ rows = 5, cols = 4 }: { rows?: number; cols?: number }) {
  return (
    <Placeholder className="scroll-x w-full">
      <Table>
        <tbody>
          {Array.from({ length: rows }).map((_, r) => (
            <tr key={r}>
              {Array.from({ length: cols }).map((_, c) => (
                <Td key={c}>
                  <Bar
                    className={`h-3 ${c === 0 ? "w-[58%]" : c === cols - 1 ? "w-[34%]" : "w-[46%]"}`}
                  />
                </Td>
              ))}
            </tr>
          ))}
        </tbody>
      </Table>
      <span className="sr-only" role="status">
        Loading
      </span>
    </Placeholder>
  );
}

/** A card-shaped wait, for screens whose content is cards rather than rows. */
export function CardSkeleton({ count = 2 }: { count?: number }) {
  return (
    <Placeholder className="space-y-6" role="status">
      {Array.from({ length: count }).map((_, i) => (
        <div key={i} className="rounded-lg border border-rule bg-card">
          <div className="border-b border-rule px-4 py-3">
            <Bar className="h-3.5 w-32" />
            <Bar className="mt-2 h-2.5 w-56" />
          </div>
          <div className="space-y-3 px-4 py-4">
            <Bar className="h-2.5 w-24" />
            <Bar className="h-1.5 w-full max-w-[420px]" />
            <Bar className="h-9 w-full max-w-[320px]" />
          </div>
        </div>
      ))}
      <span className="sr-only">Loading</span>
    </Placeholder>
  );
}

export function Empty({
  title,
  children,
  action,
}: {
  title: string;
  children?: ReactNode;
  action?: ReactNode;
}) {
  return (
    <div className="px-6 py-12 text-center">
      <p className="text-[14px] font-medium text-ink">{title}</p>
      {children ? (
        <p className="mx-auto mt-2 max-w-[46ch] text-balance text-[13px] leading-6 text-muted">{children}</p>
      ) : null}
      {action ? <div className="mt-5 flex justify-center">{action}</div> : null}
    </div>
  );
}

/**
 * What went wrong, in words, and the one thing to do about it. Never a raw
 * status code on its own and never a silent blank.
 *
 * `line` is for an answer that is one line above other things. The block below
 * is eight times the height of such a line, so a failure pushed everything
 * under it down to say one sentence.
 */
export function ErrorState({
  error,
  retry,
  line = false,
}: {
  error: ApiError;
  retry?: () => void;
  line?: boolean;
}) {
  const forbidden = error.status === 403 || error.code === "FORBIDDEN";
  if (line) {
    return (
      <div role="alert" className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <p className="min-w-0 max-w-[80ch] text-[12.5px] leading-5 text-muted">
          <span className="font-medium text-ink">
            {forbidden ? "Your role cannot see this." : "That did not load."}
          </span>{" "}
          {error.message}
          {error.requestId ? (
            <>
              {" "}
              Reference: <span className="select-all font-mono">{error.requestId}</span>
            </>
          ) : null}
        </p>
        {retry && !forbidden ? <Button onClick={retry}>Try again</Button> : null}
      </div>
    );
  }
  return (
    <div className="px-6 py-12 text-center" role="alert">
      <p className="text-[14px] font-medium text-ink">
        {forbidden ? "Your role cannot see this" : "That did not load"}
      </p>
      <p className="mx-auto mt-2 max-w-[52ch] text-[13px] leading-6 text-muted">{error.message}</p>
      <Reference id={error.requestId} />
      {retry && !forbidden ? (
        <div className="mt-5 flex justify-center">
          <Button onClick={retry}>Try again</Button>
        </div>
      ) : null}
    </div>
  );
}

/**
 * The control plane's id for the request that failed, for the person to quote.
 *
 * For an internal failure the message above it is a fixed sentence by design:
 * whatever threw wrote the real one, and the real one has carried a whole SQL
 * statement. That sentence says the reason is in the logs, and this is what
 * finds it there. Before it was shown, a person who hit an error had a
 * sentence to paste and nothing to search a log by.
 *
 * The same word and the same muted monospace line as the render boundary in
 * app/error.tsx, so a failed request and a failed render read as one thing.
 * Nothing else: no badge, no colour, no button. The line is selectable and
 * that is the copy affordance; a second button beside Try again would make a
 * quiet reference compete with the one thing to do.
 */
export function Reference({ id }: { id: string | null }) {
  if (!id) return null;
  return (
    <p className="mt-2 select-all font-mono text-[12px] text-muted">Reference: {id}</p>
  );
}

/* -------------------------------------------------------------------------
 * Confirming something that does not come back
 * ---------------------------------------------------------------------- */

/**
 * A confirmation that names what will be destroyed and makes you type it.
 *
 * The native `dialog` element, deliberately, rather than a div with a
 * backdrop. `showModal` gives focus containment, Escape, the inert background
 * and `aria-modal` for nothing, and every hand-rolled version of those in
 * every console gets at least one of them wrong. What is added on top is the
 * part a dialog cannot know: the exact word that has to be typed.
 *
 * `phrase` is the name of the thing, not the word "delete". Typing "delete"
 * proves you can read a label; typing the organization's own slug proves you
 * know which one you are looking at, which is the mistake that actually
 * happens.
 */
export function Confirm({
  open,
  title,
  phrase,
  confirmLabel,
  tone = "danger",
  cancelLabel = "Keep it",
  busy = false,
  error,
  onConfirm,
  onCancel,
  children,
}: {
  open: boolean;
  title: string;
  /** The exact string that has to be typed. Omit for a confirmation that is
   *  serious but reversible, which gets a button and no field. */
  phrase?: string;
  confirmLabel: string;
  /**
   * The weight of the confirm button.
   *
   * Danger by default, because everything this component was written for
   * destroys or withdraws something. `primary` exists for the one shape that is
   * neither: an action that GIVES access back, where a red button says the
   * opposite of what the action does. Restoring a suspended operator is the
   * case that found it, rendered in red beside a cancel button reading "Keep
   * it", which together read as a deletion dialog.
   */
  tone?: "danger" | "primary";
  /** What declining says. "Keep it" is right for destroying something and
   *  wrong for undoing a suspension, where the thing being kept is the
   *  suspension rather than the account. */
  cancelLabel?: string;
  busy?: boolean;
  error?: string | null;
  onConfirm: () => void;
  onCancel: () => void;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const [typed, setTyped] = useState("");
  const id = useId();

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    if (open && !el.open) {
      setTyped("");
      el.showModal();
    }
    if (!open && el.open) el.close();
  }, [open]);

  const ready = phrase === undefined || typed.trim() === phrase;

  return (
    <dialog
      ref={ref}
      aria-labelledby={`${id}-title`}
      // Escape fires cancel rather than closing behind the component's back,
      // so the parent's state and the element's state cannot disagree about
      // whether the dialog is open.
      onCancel={(e) => {
        e.preventDefault();
        if (!busy) onCancel();
      }}
      // m-auto is not decoration. A modal dialog is centred by the user agent
      // with `margin: auto` on a box that fills the viewport, and Tailwind's
      // preflight sets `margin: 0` on everything, so without this the dialog
      // opens hard against the top left corner. It looked like a rendering bug
      // and it is a reset doing exactly what it says.
      className="m-auto max-h-[min(90dvh,640px)] w-[min(100vw-2rem,460px)] overflow-y-auto rounded-lg border border-rule bg-card p-0 text-ink backdrop:bg-[rgba(16,16,16,0.5)]"
    >
      <form
        method="dialog"
        onSubmit={(e) => {
          e.preventDefault();
          if (ready && !busy) onConfirm();
        }}
      >
        <div className="border-b border-rule px-5 py-3.5">
          <h2 id={`${id}-title`} className="text-[14px] font-semibold tracking-extra-tight">
            {title}
          </h2>
        </div>
        <div className="space-y-4 px-5 py-4 text-[13px] leading-6 text-muted">
          {children}
          {phrase !== undefined ? (
            <Field label={`Type ${phrase} to confirm`}>
              <input
                autoFocus
                value={typed}
                onChange={(e) => setTyped(e.target.value)}
                className={inputClass}
                autoComplete="off"
                spellCheck={false}
              />
            </Field>
          ) : null}
          {error ? (
            <p role="alert" className="text-[12px] leading-5 text-fail">
              {error}
            </p>
          ) : null}
        </div>
        <div className="flex flex-wrap justify-end gap-2 border-t border-rule px-5 py-3.5">
          <Button onClick={onCancel} disabled={busy}>
            {cancelLabel}
          </Button>
          <Button type="submit" variant={tone} disabled={!ready} busy={busy}>
            {confirmLabel}
          </Button>
        </div>
      </form>
    </dialog>
  );
}

/* -------------------------------------------------------------------------
 * The three states a screen is usually missing (continued)
 * ---------------------------------------------------------------------- */

/**
 * The three branches in one place, so no screen renders a blank on an error
 * it forgot to handle.
 */
export function Loaded<T>({
  state,
  skeleton,
  framed = false,
  line = false,
  children,
}: {
  state: {
    status: "loading" | "ready" | "error";
    data: T | null;
    error: ApiError | null;
    /** Set when a reload over data already on screen failed. Optional so a
     *  caller holding its own state can still use this. */
    refreshError?: ApiError | null;
    reload: () => void;
  };
  skeleton?: ReactNode;
  /** Set on the screens whose loaded content is cards rather than rows, so the
   *  wait and the failure get a surface too. Without it the provider keys page
   *  put its "your role cannot see this" on the bare page background, which
   *  read as a screen that had half rendered rather than as an answer. */
  framed?: boolean;
  /** Set where the loaded content is one line, so the failure is one too. */
  line?: boolean;
  children: (data: T) => ReactNode;
}) {
  if (state.status === "error" && state.error) {
    const failed = <ErrorState error={state.error} retry={state.reload} line={line} />;
    return framed ? (
      <div className="rounded-lg border border-rule bg-card">{failed}</div>
    ) : (
      failed
    );
  }
  // "ready with no data" is not a state a page should have to handle, and it
  // is reachable: a hook whose deps have changed still reports the previous
  // result for one render. Handing null to children here crashed the network
  // page to a white screen the first time anybody used it, so this treats it
  // as still loading rather than passing it on.
  if (state.status === "loading" || state.data === null || state.data === undefined) {
    return <>{skeleton ?? <TableSkeleton />}</>;
  }
  // A reload that failed over data already on screen. It is NOT `state.error`,
  // because that branch replaces the page, and replacing a correct table with
  // a full page failure loses what the reader had. The rows stay, this says
  // they are the older answer, and Try again is the same reload.
  //
  // Announced with role="status" rather than role="alert": the reader did not
  // lose anything and is not being interrupted, and an assertive announcement
  // over a table somebody is reading is its own defect.
  const stale = state.refreshError ? (
    <div
      role="status"
      // A surface of its own, with the page's own radius and rule, rather than
      // a bleed strip above the first card: `children` is a different shape on
      // every screen, so anything that tries to attach to what follows attaches
      // correctly on one page and floats on the rest.
      //
      // The warn tint is Badge's, by value, rather than a second one.
      className="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border border-rule bg-[rgba(138,90,0,0.12)] px-4 py-3"
    >
      <p className="text-[12.5px] leading-5 text-ink">
        Could not refresh. This may be out of date. {state.refreshError.message}
      </p>
      <Button onClick={state.reload}>Try again</Button>
    </div>
  ) : null;

  return (
    <>
      {stale}
      {children(state.data)}
    </>
  );
}

/**
 * A sidebar link that is fetched when somebody reaches for it, not when the
 * page renders.
 *
 * Next prefetches every Link in the viewport as soon as it appears. The rail
 * holds a dozen of them, so every page load fired a dozen requests for
 * segment payloads named like `/load/__next.!KGFwcCk.load.__PAGE__.txt`, each
 * carrying the encoded route group in its path, before the person had done
 * anything. Somebody reading the network panel on the Plan page saw those
 * and asked, reasonably, what they were doing there.
 *
 * `prefetch={false}` in the App Router disables the fetch on viewport AND on
 * hover, so this puts the hover half back by hand: the router is asked for
 * the segment when the pointer or the keyboard focus reaches the link, which
 * is long enough before the click that navigation still feels instant, and
 * only for the one link the person is about to use.
 */
export function NavLink({
  href,
  onClick,
  className,
  children,
  ...rest
}: React.ComponentProps<typeof Link>) {
  const router = useRouter();
  const target = typeof href === "string" ? href : href.pathname ?? null;
  const warm = () => {
    if (target) router.prefetch(target);
  };
  return (
    <Link
      href={href}
      prefetch={false}
      onMouseEnter={warm}
      onFocus={warm}
      onTouchStart={warm}
      onClick={onClick}
      className={className}
      {...rest}
    >
      {children}
    </Link>
  );
}
