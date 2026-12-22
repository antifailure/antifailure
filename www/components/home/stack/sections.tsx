import type { ReactNode } from "react";
import Link from "next/link";
import LINKS from "@/constants/links";
import { SPOKESPERSON } from "@/components/pages/case-studies/agentrail-facts";
import { CopyCommand } from "./CopyCommand";
import { INSTALL } from "./run.js";
import "./sql-box.css";
import "./stack.css";

/*
 * The home page, section by section, as plain HTML from the server. motion.js
 * draws into the empty [data-pic] frames, moves the [data-time] bars and fills
 * the [data-box]. A wide screen shows the board (PullRequest) and a phone the
 * same story as steps (Steps); stack.css decides which.
 */

const RECORDING = "/home/antifailure-demo.mp4";

const FIX = ["Add a new column", "Backfill it in batches", "Switch reads and writes", "Drop the old column"];

/** Where the change held its lock, as a bar over 9.5 seconds. motion.js sets --t. */
function LockTime({ limit = false, end }: { limit?: boolean; end: string }) {
  return (
    <div className="lasts">
      <i className={limit ? "time lim" : "time"} data-time data-cms-skip aria-hidden="true" />
      <p className="scale">
        <span>0 s</span>
        {limit && <span className="at2">Limit 2 s</span>}
        <span>{end}</span>
      </p>
    </div>
  );
}

function Picture({ name, className }: { name: string; className: string }) {
  return <div className={className} data-pic={name} data-cms-skip aria-hidden="true" />;
}

function About() {
  return (
    <div className="about" data-cms-skip>
      <p className="src">
        Timed on our demo app.{" "}
        <a href={RECORDING} target="_blank" rel="noopener">
          Watch the run
        </a>
      </p>
      <button type="button" data-calm-toggle>
        Pause motion
      </button>
    </div>
  );
}

export function FirstScreen() {
  return (
    <div className="hm">
      <section className="first" id="top">
        <div className="top">
          <h1>
            Test every pull request <span>on a copy of production.</span>
          </h1>
          <div className="say">
            <p>See what breaks before you merge.</p>
            <div className="acts">
              <a className="go" data-test="home-signup" href={LINKS.quickstart}>
                Get started
              </a>
              <a className="go line" href="#check">
                Check your migration
              </a>
            </div>
          </div>
        </div>
        <div className="tags">
          <p className="tag">
            <b>Production</b>
            <span>
              Your real app<span className="lg"> keeps running</span>
            </span>
          </p>
          <div className="tag">
            <p>
              <b>The copy</b>
            </p>
            <p data-cms-skip>
              <span id="herosay">Your change runs here</span>
            </p>
            <i className="time" data-time data-cms-skip aria-hidden="true" />
          </div>
          <About />
        </div>
        <Picture className="fig" name="hero" />
        <About />
      </section>
    </div>
  );
}

// The four plates of the app, seen from the side: pages, service, queue, database.
const PLATE = [6, 15, 24, 33].map((y) => `M4 ${y}l14-6 26 5-14 6z`);

const FEATURES: { name: string; text: string; href: string; lit: number[]; extra?: ReactNode }[] = [
  {
    name: "Migrations",
    text: "See what locks and for how long.",
    href: LINKS.sqlWorkloads,
    lit: [],
    extra: <path className="p on" d="M14.4 35l14-6 15.6 3-14 6z" />,
  },
  { name: "Browser agents", text: "They click through your app and record a video.", href: LINKS.agents, lit: [0] },
  { name: "Load tests", text: "Your app runs with traffic shaped like production.", href: LINKS.load, lit: [1] },
  {
    name: "Masked data",
    text: "Names, emails and phones are replaced.",
    href: LINKS.masking,
    lit: [],
    extra: <path className="p on" d="M4 33l14-6 10.4 2-14 6z" />,
  },
  {
    name: "Blocked services",
    text: "No real charges. No real emails.",
    href: LINKS.egress,
    lit: [],
    extra: <path className="p on" d="M48 20l5-2.2 9 1.8-5 2.2z" />,
  },
  { name: "Coding agents", text: "Claude Code and Cursor can run it for you.", href: LINKS.mcp, lit: [1, 2] },
  {
    name: "One report",
    text: "See what failed and how to fix it.",
    href: LINKS.insights,
    lit: [0, 1, 2, 3],
    extra: <path className="f" d="M1.5 6v28.5l29 6L47 33V4.500L18-1.500z" />,
  },
];

export function Overview() {
  return (
    <div className="hm">
      <section className="quick" id="quick">
        <div className="qh">
          <h2>What Antifailure does</h2>
        </div>
        <ul>
          {FEATURES.map(({ name, text, href, lit, extra }) => {
            // what lies on the database plate has to be drawn before the plates above it
            const onDatabase = name === "Migrations" || name === "Masked data";
            return (
              <li key={name}>
                <svg viewBox="-1 -3 66 46" width="66" height="46" aria-hidden="true">
                  <path className={lit.includes(3) ? "p on" : "p"} d={PLATE[3]} />
                  {onDatabase && extra}
                  {[2, 1, 0].map((i) => (
                    <path key={i} className={lit.includes(i) ? "p on" : "p"} d={PLATE[i]} />
                  ))}
                  {!onDatabase && extra}
                </svg>
                <b>
                  <a href={href}>{name}</a>
                </b>
                <p>{text}</p>
              </li>
            );
          })}
        </ul>
        <p className="qe">
          <a href="#check">Try it on your SQL</a>
        </p>
      </section>
    </div>
  );
}

function Board() {
  return (
    <section className="whole" id="copy">
      <h2>What happens on every pull request</h2>
      <div className="pane board">
        <div className="line">
          <b>You merge one changed line.</b>
          <code>ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint;</code>
          <p>Your tests ran on 5 orders. Production has 5,999,697.</p>
        </div>
        <div className="two">
          <article className="cell" data-g>
            <p className="mode">Without Antifailure</p>
            <h3>Checkout stops.</h3>
            <p>
              The change locks <code>orders</code>. Everything above it waits.
            </p>
            <LockTime end="at least 9.5 s" />
            <Picture className="fig" name="stop" />
          </article>
          <article className="cell" data-g>
            <p className="mode with">With Antifailure</p>
            <h3>Your change runs on the copy.</h3>
            <p>The copy locks. Production keeps running.</p>
            <LockTime limit end="at least 9.5 s" />
            <Picture className="fig" name="lock" />
          </article>
        </div>
        <div className="four">
          <article className="cell">
            <h3>Antifailure copies your app.</h3>
            <p>Every pull request gets its own copy.</p>
            <ul className="spec">
              <li>
                <b>Pages</b>
                <span>from your pull request</span>
              </li>
              <li>
                <b>Service</b>
                <span>from your pull request</span>
              </li>
              <li>
                <b>Queue</b>
                <span>runs in the copy</span>
              </li>
              <li>
                <b>Postgres</b>
                <span>same rows, made-up names</span>
              </li>
            </ul>
            <p className="more">
              <a href={LINKS.masking}>How masking works</a>
            </p>
          </article>
          <article className="cell" data-g>
            <h3>Nothing real gets touched.</h3>
            <p>Stripe is blocked by default. So is every host you did not list.</p>
            <p className="more">
              <a href={LINKS.egress}>How the firewall works</a>
            </p>
            <Picture className="fig" name="out" />
          </article>
          <article className="cell" data-g>
            <h3>An agent uses your app.</h3>
            <p>You write one sentence. The agent does it in a real browser.</p>
            <p className="more">
              <a href={LINKS.agents}>How agents work</a>
            </p>
            <Picture className="fig" name="agent" />
          </article>
          <article className="cell">
            <h3>You get a report.</h3>
            <p>It says what failed and how to fix it.</p>
            <div className="fix">
              <ol>
                {FIX.map((step) => (
                  <li key={step}>{step}</li>
                ))}
              </ol>
            </div>
            <p className="more">
              <a href={LINKS.insights}>See what a report shows</a>
            </p>
          </article>
        </div>
        <div className="line end">
          <b>The copy is deleted.</b>
          <span>You merge when the check passes.</span>
        </div>
      </div>
    </section>
  );
}

function Steps() {
  return (
    <section className="ps" id="steps">
      <h2>What happens on every pull request</h2>
      <article className="st">
        <h3>Without Antifailure, checkout stops</h3>
        <p>
          You merge one changed line. It locks <code>orders</code> for at least 9.5 seconds, and customers wait.
        </p>
        <Picture className="pic" name="stop" />
      </article>
      <article className="st">
        <h3>Antifailure copies your app</h3>
        <p>Every pull request gets its own copy. Names, emails and phones are replaced.</p>
        <Picture className="pic" name="copy" />
      </article>
      <article className="st">
        <h3>Nothing real gets touched</h3>
        <p>Stripe is blocked by default. So is every host you did not list.</p>
        <Picture className="pic" name="out" />
      </article>
      <article className="st">
        <h3>Your change runs on the copy</h3>
        <p>It locks the database for at least 9.5 seconds. Production keeps running.</p>
        <Picture className="pic" name="lock" />
        <LockTime limit end="9.5 s" />
      </article>
      <article className="st">
        <h3>An agent uses your app</h3>
        <p>You write one sentence. The agent does it in a real browser.</p>
        <Picture className="pic wide" name="agent" />
      </article>
      <article className="st">
        <h3>What the report says</h3>
        <p>It is a comment on the pull request.</p>
        <div className="pane ans">
          <p>
            <b>This change fails.</b> It locks <code>orders</code> for at least 9.5 seconds. The limit is 2.
          </p>
          <h4>How to fix it</h4>
          <ol>
            {FIX.map((step) => (
              <li key={step}>{step}</li>
            ))}
          </ol>
        </div>
      </article>
    </section>
  );
}

export function PullRequest() {
  return (
    <div className="hm">
      <Steps />
      <Board />
    </div>
  );
}

export function TryIt() {
  return (
    <div className="hm">
      <section className="sec try" id="check">
        <div className="head">
          <h2>Try it on your SQL.</h2>
          <p>It is read in your browser. Nothing is sent.</p>
        </div>
        <div className="pane">
          {/* ph-no-capture keeps the reader's own SQL out of session recordings; see lib/posthog.ts */}
          <div className="ph-no-capture" data-box data-cms-skip data-label="Paste yours, or edit this one" />
        </div>
      </section>
    </div>
  );
}

const FITS = [
  ["Your product", "Fintech, marketplaces, developer tools, SaaS. Anything built on Postgres."],
  ["Your database", "Postgres 14 to 18, hosted anywhere. A read-only connection is enough."],
  ["Your migrations", "Prisma, Supabase, Drizzle, Flyway, Rails, Django, Alembic, Knex and plain SQL."],
  ["Your machines", "The copy runs in Docker, on your laptop or your own CI runner."],
];

export function WorksWith() {
  return (
    <div className="hm">
      <section className="sec ask" id="fits">
        <h2>Works with what you have</h2>
        <dl>
          {FITS.map(([term, text]) => (
            <div key={term}>
              <dt>{term}</dt>
              <dd>{text}</dd>
            </div>
          ))}
        </dl>
      </section>
    </div>
  );
}

export function Customers() {
  return (
    <div className="hm">
      <section className="sec said" id="customers">
        <div className="pane face">
          <span>
            <img src={SPOKESPERSON.photo} width={720} height={720} alt={SPOKESPERSON.name} loading="lazy" />
          </span>
        </div>
        <div>
          <figure>
            <blockquote>“Without it, we would be shipping about 25% more errors.”</blockquote>
            <figcaption>
              {SPOKESPERSON.name}, {SPOKESPERSON.role}. The 25% is their own estimate.
            </figcaption>
          </figure>
          <div className="who">
            <p>
              Antifailure ran on about 7,000 Agentrail commits in four weeks.{" "}
              <Link prefetch={false} href={LINKS.agentrailCaseStudy}>
                Read the case study
              </Link>
            </p>
            <div>
              <p>Trusted by</p>
              <p className="logos">
                <img src="/customers/agentrail-wordmark.svg" width={143} height={30} alt="Agentrail" />
                <img src="/customers/heedeo-logo.png" width={124} height={38} alt="Heedeo" />
              </p>
            </div>
          </div>
        </div>
      </section>
    </div>
  );
}

const PLANS: { name: string; price: string; unit?: string; note: string }[] = [
  { name: "Community", price: "$0", note: "No account needed." },
  { name: "Team", price: "$500", unit: "a month", note: "Per organization, plus usage." },
  { name: "Enterprise", price: "From $2,000", unit: "a month", note: "Indicative. Adds SSO and SCIM." },
];

export function Cost() {
  return (
    <div className="hm">
      <section className="sec cost" id="cost">
        <div className="head">
          <h2>Free on your machines.</h2>
          <p>Open source, MIT licensed. Your data stays with you.</p>
          <p className="more">
            <Link prefetch={false} href={LINKS.pricing}>
              Compare the plans
            </Link>
          </p>
        </div>
        <dl className="pane">
          {PLANS.map(({ name, price, unit, note }) => (
            <div key={name}>
              <dt>{name}</dt>
              <dd className="price">
                {price}
                {unit && <small> {unit}</small>}
              </dd>
              <dd>{note}</dd>
            </div>
          ))}
        </dl>
      </section>
    </div>
  );
}

export function NextStep() {
  return (
    <div className="hm">
      <section className="next" id="next">
        <div className="sec">
          <h2>Test your next pull request.</h2>
          <div className="do">
            <p className="cmd lg">
              <code>{INSTALL}</code>
              <CopyCommand command={INSTALL} />
            </p>
            <p className="note lg">
              macOS and Linux. No account. <a href="https://antifailure.dev/install.sh">Read the script</a>
            </p>
            <div className="acts">
              <a className="go" href={LINKS.quickstart}>
                Get started
              </a>
              <Link className="go line" prefetch={false} href={LINKS.requestDemo}>
                Request a demo
              </Link>
            </div>
          </div>
        </div>
        <div className="strip" aria-hidden="true" />
      </section>
    </div>
  );
}
