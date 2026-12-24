import type { ReactNode } from "react";
import Link from "next/link";
import LINKS from "@/constants/links";
import { SPOKESPERSON } from "@/components/pages/case-studies/agentrail-facts";
import { Board, Cell, Go, Section, Spec } from "@/components/stack/kit";
import { Explain, Watch } from "@/components/home/bridge/Explain";
import { CopyCommand } from "./CopyCommand";
import { SqlBox } from "./SqlBox";
import { Tools } from "./Tools";
import { Whole } from "./Whole";
import { Shot, type ShotName } from "./Shot";
import { INSTALL } from "./run.js";
import "./sql-box.css";
import "./stack.css";

/*
 * The home page, section by section, as plain HTML from the server. The
 * drawings are images; only the SQL box ([data-box]) needs a script. Every
 * block has to make sense to somebody who reads only that block.
 */

const STEPS: { title: string; text: string; pic?: ShotName }[] = [
  { title: "We copy your app.", text: "Your real data, with made-up names.", pic: "copied" },
  { title: "We close it off.", text: "No real card is charged. No real email is sent.", pic: "closed" },
  { title: "We try your change there.", text: "If something breaks, only the copy breaks.", pic: "tried" },
  { title: "You see what broke.", text: "One message on GitHub, with a way to fix it." },
];

/** A check mark or a cross in a circle, for something that was tried. */
function Tried({ bad }: { bad?: boolean }) {
  return (
    <svg className={bad ? "tried bad" : "tried"} viewBox="0 0 16 16" role="img" aria-label={bad ? "Failed" : "Worked"}>
      <path d={bad ? "M4 4l8 8M12 4l-8 8" : "M3 8.5l3.3 3.3L13 4.8"} />
    </svg>
  );
}

function Result({ bad, children }: { bad?: boolean; children: ReactNode }) {
  return (
    <li>
      <Tried bad={bad} />
      {children}
    </li>
  );
}

export function FirstScreen() {
  return (
    <div className="hm">
      <section className="front" id="top">
        <div className="words">
          <h1>
            <span>Stop your customers</span> from finding your bugs.
          </h1>
          <p className="lead">
            Add one line to GitHub. Every code change is then tried on a private copy of your app, by AI agents and with
            realistic data, before a customer sees it.
          </p>
          <div className="acts">
            <Go to={LINKS.requestDemo}>Book a demo</Go>
            <Watch />
            <Explain
              actions={
                <div className="acts">
                  <Go to={LINKS.requestDemo}>Book a demo</Go>
                </div>
              }
            />
          </div>
          <div className="room">
            <Shot
              name="caught"
              sizes="(max-width: 1099px) 1px, 44vw"
              alt="Three ladybugs crawl toward a group of customers. A green wall with the Antifailure logo stops them."
            />
          </div>
          <div className="proof">
            <img className="who-face" src={SPOKESPERSON.photo} width={720} height={720} alt="" />
            <div>
              <p className="ran">“Without it, we would be shipping about 25% more errors.”</p>
              <p>
                {SPOKESPERSON.name}, {SPOKESPERSON.role}.{" "}
                <Link prefetch={false} href={LINKS.agentrailCaseStudy}>
                  Read how
                </Link>
              </p>
            </div>
            <div className="trust">
              <p>Trusted by</p>
              <img src="/customers/agentrail-wordmark.svg" width={143} height={30} alt="Agentrail" />
              <img src="/customers/heedeo-logo.png" width={124} height={38} alt="Heedeo" />
            </div>
          </div>
        </div>
        <ol className="steps4" aria-label="How it works">
          {STEPS.map(({ title, text, pic }, i) => (
            <li key={title}>
              <h2>
                {i + 1}. {title}
              </h2>
              <p>{text}</p>
              {pic ? (
                <Shot name={pic} first sizes="(max-width: 600px) 90vw, 400px" />
              ) : (
                <div className="note4">
                  <p className="from">
                    <svg viewBox="0 0 18 18" aria-hidden="true">
                      <path d="M1.8 6.4V1.8H6.4M11.6 1.8H16.2V6.4M16.2 11.6V16.2H11.6M6.4 16.2H1.8V11.6" />
                    </svg>
                    <b>Antifailure</b>
                    <span>Example</span>
                  </p>
                  <ul>
                    <Result>Sign in works</Result>
                    <Result bad>Checkout stops</Result>
                    <Result>Orders load</Result>
                  </ul>
                  <p className="fix">
                    <b>Fix:</b> make the change in small steps.
                  </p>
                </div>
              )}
            </li>
          ))}
        </ol>
      </section>
    </div>
  );
}

/** What gets past a stack where every tool is green, and why. */
const MISSED: [string, string][] = [
  ["Updates that freeze your app", "Quick on a small test database. Not on yours."],
  ["Pages that get slow", "Fine for one user. Not for everyone at once."],
  ["Data that breaks a page", "Old accounts and odd names are rarely in a test."],
  ["Bugs nobody thought of", "A test checks only what somebody wrote down."],
];

export function WhyNow() {
  return (
    <div className="hm in">
      <Section
        id="why"
        title="Other tools test part of your app. We test it all together."
        lead="Each part can pass alone and still break with the others. Antifailure runs them all at once, the way your customers do, before you ship."
      >
        <Board>
          <Whole />
          <div className="missed">
            <h3>What breaks only when everything runs together</h3>
            <ul>
              {MISSED.map(([name, why]) => (
                <li key={name}>
                  <Tried />
                  <div>
                    <b>{name}</b>
                    <p>{why}</p>
                  </div>
                </li>
              ))}
            </ul>
          </div>
        </Board>
      </Section>
    </div>
  );
}

const PARTS: { name: string; text: string; more: string; href: string; pic: ShotName }[] = [
  {
    name: "Your pages",
    text: "AI agents sign in, click around and buy things, like a customer would. You get a video of what went wrong.",
    more: "How agents test",
    href: LINKS.agents,
    pic: "pages",
  },
  {
    name: "Your code",
    text: "Your own tests run. We also look for leaked keys and for users who can see each other’s data.",
    more: "What we look for",
    href: LINKS.securityChecks,
    pic: "code",
  },
  {
    name: "Your speed",
    text: "We send it the same kind of traffic your real app gets and show you which parts slow down.",
    more: "How speed is tested",
    href: LINKS.load,
    pic: "speed",
  },
  {
    name: "Your data",
    text: "We run your database changes on realistic data, with made-up names. You see which ones would freeze your app.",
    more: "How data changes are tested",
    href: LINKS.insights,
    pic: "data",
  },
];

export function Parts() {
  return (
    <div className="hm in">
      <Section
        id="parts"
        title="Every part of your app gets tested."
        lead="Turn on the checks you need. They run together on every code change, and you get one answer."
      >
        <Board>
          {[PARTS.slice(0, 2), PARTS.slice(2)].map((row) => (
            <div className="two" key={row[0]!.name}>
              {row.map(({ name, text, more, href, pic }) => (
                <article className="cell fit" key={name}>
                  <div>
                    <h3>{name}</h3>
                    <p className="cell-text">{text}</p>
                    <p className="more">
                      <a href={href}>{more}</a>
                    </p>
                  </div>
                  <Shot name={pic} sizes="(max-width: 860px) 88vw, 460px" />
                </article>
              ))}
            </div>
          ))}
        </Board>
      </Section>
    </div>
  );
}

export function OneTool() {
  return (
    <div className="hm">
      <section className="sec tools-one" id="tools">
        <h2>
          All those tools to test your app. <span>Or just one.</span>
        </h2>
        <p>
          Your engineers stop buying, connecting and hosting a separate tool for every kind of test. Antifailure tests
          every code change and gives you one answer: safe to ship, or not yet.
        </p>
        <Tools />
      </section>
    </div>
  );
}

const TESTERS: { name: string; text: string; more: string; href: string; shot: ShotName; alt: string }[] = [
  {
    name: "Tell an agent what to do.",
    text: "“Invite a friend.” It does that on every change.",
    more: "How to write a task",
    href: LINKS.agents,
    shot: "task",
    alt: "An agent stands beside a web page with a form and a button.",
  },
  {
    name: "Or let it look around.",
    text: "It shows you where people get stuck.",
    more: "How exploring works",
    href: LINKS.exploration,
    shot: "maze",
    alt: "An agent finds its way through a maze to a green flag.",
  },
  {
    name: "Then send a crowd.",
    text: "Simulated people try it on old phones.",
    more: "What the crowd finds",
    href: LINKS.interface,
    shot: "crowd",
    alt: "A crowd of people with phones in front of a page of your app.",
  },
];

/** One thing the agent did: whether it worked, what it was, and the tool it called. */
function Call({ bad, tool, children }: { bad?: boolean; tool: string; children: ReactNode }) {
  return (
    <li className={bad ? "call bad" : "call"}>
      <Tried bad={bad} />
      <span>{children}</span>
      <code>{tool}</code>
    </li>
  );
}

export function Agents() {
  return (
    <div className="hm in">
      <Section
        id="agents"
        tint
        title="AI writes your code. Let AI test it too."
        lead="Your coding agent can check its own work before it asks you to look. Other agents then use the app and try to break it."
      >
        <Board>
          <div className="two lean">
            <Cell
              title="Your coding agent checks first."
              text="Connect Claude Code, Cursor or Codex once. It finds what broke and fixes it."
            >
              <Shot name="machine" alt="Code changes go into a machine with the Antifailure logo. One is turned away with a cross, the others leave with a check mark." sizes="(max-width: 860px) 88vw, 520px" />
              <p className="more">
                <a href={LINKS.mcp}>Connect your agent</a>
              </p>
            </Cell>
            <figure className="chat">
              <figcaption>
                Example chat
              </figcaption>
              <ol>
                <li className="you">Is this change safe to ship?</li>
                <Call tool="start_environment">Copied your app</Call>
                <Call bad tool="rehearse_migration_safety">
                  Tried the change. <b>Checkout stops.</b>
                </Call>
                <li>Not yet. I’ll do it in small steps, so nobody has to wait.</li>
                <li className="edit">
                  <p>
                    Edited <b>orders.sql</b>
                  </p>
                  <code>
                    <del>ALTER COLUMN total_cents TYPE bigint;</del>
                    <ins>ADD COLUMN total_cents_new bigint;</ins>
                  </code>
                </li>
                <Call tool="rehearse_migration_safety">
                  Tried it again. <b>Safe to ship.</b>
                </Call>
              </ol>
              <div className="type" aria-hidden="true">
                <span>Ask your agent</span>
                <svg viewBox="0 0 32 32">
                  <circle cx="16" cy="16" r="16" />
                  <path d="M16 23V10M10 15.5L16 9.5l6 6" />
                </svg>
              </div>
            </figure>
          </div>
          <div className="three">
            {TESTERS.map(({ name, text, more, href, shot, alt }) => (
              <article className="cell tester" key={name}>
                <div>
                  <h3>{name}</h3>
                  <p className="cell-text">{text}</p>
                  <p className="more">
                    <a href={href}>{more}</a>
                  </p>
                </div>
                <Shot name={shot} alt={alt} sizes="(max-width: 860px) 88vw, 300px" />
              </article>
            ))}
          </div>
        </Board>
      </Section>
    </div>
  );
}

export function TryIt() {
  return (
    <div className="hm">
      <section className="sec try" id="check">
        <div className="head shut">
          <div>
            <h2>Changing your database?</h2>
            <p>
              Some changes shut the door while they run, and every customer in line has to wait. Paste yours to see if it
              is one of them. It stays in your browser.
            </p>
          </div>
          <Shot
            name="queue"
            sizes="(max-width: 860px) 92vw, 720px"
            alt="A long line of customers waiting at a closed door. The orders table is behind it."
          />
        </div>
        <div className="pane">
          <SqlBox />
        </div>
      </section>
    </div>
  );
}

const FITS: { name: string; text: string; shot: ShotName; alt: string; with: [string, string][] }[] = [
  {
    name: "Your GitHub",
    text: "Every change passes the gate before it joins your app. Our GitHub App sets it up for you.",
    shot: "github",
    alt: "A line of code changes. A second line leaves it and passes through a gate before it joins again.",
    with: [["GitHub", "github"], ["GitHub Actions", "githubactions"]],
  },
  {
    name: "Your coding agent",
    text: "The one you already use can run the tests itself, and fix what it broke.",
    shot: "agent",
    alt: "An AI agent at a desk, writing code.",
    with: [["Claude Code", "claude"], ["Cursor", "cursor"], ["Gemini", "googlegemini"], ["Codex", "codex"], ["VS Code", "visualstudiocode"]],
  },
  {
    name: "Your database",
    text: "Your real data goes in. A safe copy with made-up names comes out.",
    shot: "database",
    alt: "Data moving from one database into a copy of it, changing color on the way.",
    with: [["Postgres", "postgresql"], ["ClickHouse", "clickhouse"], ["MySQL", "mysql"], ["Supabase", "supabase"], ["Prisma", "prisma"], ["Drizzle", "drizzle"], ["Rails", "rubyonrails"], ["Django", "django"]],
  },
  {
    name: "Your machines",
    text: "It runs on your laptop or your own servers, so your data never has to leave.",
    shot: "machines",
    alt: "A laptop next to a rack of servers.",
    with: [["Docker", "docker"], ["Kubernetes", "kubernetes"], ["macOS", "apple"], ["Linux", "linux"]],
  },
];

export function WorksWith() {
  return (
    <div className="hm in">
      <Section id="fits" title="Works with what you have" lead="Nothing to rip out. It plugs into the tools your team uses today.">
        <Board>
          {[FITS.slice(0, 2), FITS.slice(2)].map((row) => (
            <div className="two" key={row[0]!.name}>
              {row.map(({ name, text, shot, alt, with: tools }) => (
                <article className="cell fit" key={name}>
                  <div>
                    <h3>{name}</h3>
                    <p className="cell-text">{text}</p>
                    <ul>
                      {tools.map(([tool, file]) => (
                        <li key={tool}>
                          <img src={`/home/tools/${file}.svg`} width={18} height={18} alt="" loading="lazy" />
                          {tool}
                        </li>
                      ))}
                    </ul>
                  </div>
                  <Shot name={shot} alt={alt} sizes="(max-width: 860px) 88vw, 460px" />
                </article>
              ))}
            </div>
          ))}
        </Board>
      </Section>
    </div>
  );
}

/*
 * What a company gets on top of the free edition. Two names in ee/engine/feature/catalogue.go are not built (billing,
 * enterprise_dashboard), so neither may be listed. Antifailure tests an app that runs on ECS, Cloud Run or Container
 * Apps on a copy in Docker or Kubernetes and does not start the copy on those three, so the words say where the app is
 * and never where the copy runs. The databases are the providers in ee/engine/db; ClickHouse and MySQL are in every
 * edition.
 */
const PAID: { name: string; text: string; icon: string }[] = [
  { name: "We host the dashboard", text: "Every result from every repository, in one place.", icon: "M4 13.5a4 4 0 0 1 .6-7.9 5.5 5.5 0 0 1 10.6 1.2 3.4 3.4 0 0 1-.5 6.7z" },
  { name: "Your company sign-in", text: "Okta, Microsoft or your own. People who leave are signed out at once.", icon: "M7 13a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM10.5 10.5L18 10.5M15 10.5v3.5" },
  { name: "Works with your cloud", text: "Apps on AWS ECS, Google Cloud Run or Azure Container Apps.", icon: "M3 3h14v5H3zM3 12h14v5H3zM6 5.5h.01M6 14.5h.01" },
  { name: "Works with your data", text: "Aurora, RDS, Cloud SQL, Azure Postgres, ClickHouse and MySQL.", icon: "M4 5c0-1.4 2.7-2.5 6-2.5s6 1.1 6 2.5-2.7 2.5-6 2.5S4 6.4 4 5zM4 5v10c0 1.4 2.7 2.5 6 2.5s6-1.1 6-2.5V5M4 10c0 1.4 2.7 2.5 6 2.5s6-1.1 6-2.5" },
  { name: "Rules every copy must follow", text: "A copy that breaks a company rule never starts.", icon: "M10 2l7 3v5c0 4-3 6.8-7 8-4-1.2-7-4-7-8V5zM7 10l2.2 2.2L13.5 8" },
  { name: "Nothing leaves your network", text: "It runs on your own servers, in your region, without internet access.", icon: "M5 9h10v8H5zM7 9V6.5a3 3 0 0 1 6 0V9M10 12v2" },
  { name: "Proof for your auditors", text: "SOC 2 and HIPAA evidence, from what really ran.", icon: "M5 2.5h7l3 3v12H5zM12 2.5v3h3M7.5 11.5l1.8 1.8 3.2-3.6" },
  { name: "Passwords stay in your vault", text: "HashiCorp Vault or Azure Key Vault.", icon: "M3 4h14v11H3zM5 15v2M15 15v2M10 12.2a2.7 2.7 0 1 0 0-5.4 2.7 2.7 0 0 0 0 5.4zM10 6.8v1.4M10 10.8v1.4" },
];

export function Cost() {
  return (
    <div className="hm">
      <section className="sec cost" id="cost">
        <div className="head">
          <h2>Cheaper than one bad release.</h2>
          <p>Start free on your own machines. Pay when the whole team needs it.</p>
          <Shot
            name="cheaper"
            sizes="(max-width: 860px) 88vw, 400px"
            alt="A small stack of money next to a huge pile of broken blocks."
          />
        </div>
        <div className="pane deal">
          <div className="free">
            <h3>Free</h3>
            <p>$0, for as long as you like.</p>
            <ul>
              {["Open source", "On your machines", "No account", "Works with your coding agent"].map((line) => (
                <li key={line}>{line}</li>
              ))}
            </ul>
            <Go line to={LINKS.quickstart}>
              Start free
            </Go>
          </div>
          <div className="paid">
            <div className="ask">
              <h3>Enterprise</h3>
              <p>From $500 a month, depending on your size and needs.</p>
              <Go to={LINKS.requestDemo}>Book a demo</Go>
            </div>
            <ul>
              {PAID.map(({ name, text, icon }) => (
                <li key={name}>
                  <svg viewBox="0 0 20 20" aria-hidden="true">
                    <path d={icon} />
                  </svg>
                  <div>
                    <b>{name}</b>
                    <p>{text}</p>
                  </div>
                </li>
              ))}
            </ul>
            <p className="terms">
              Also your own roles, and an audit log sent to your security tools. Some of this is in the edition you run
              yourself. <a href="/docs/enterprise/licensing">See what is included</a>
            </p>
          </div>
        </div>
      </section>
    </div>
  );
}

export function NextStep() {
  return (
    <div className="hm">
      <section className="next" id="next">
        <div className="sec">
          <h2>Try it on your next change.</h2>
          <div className="do">
            <div className="acts">
              <Go to={LINKS.requestDemo}>Book a demo</Go>
              <Go line to={LINKS.quickstart}>
                Get started
              </Go>
            </div>
            <p className="cmd lg">
              <code>{INSTALL}</code>
              <CopyCommand command={INSTALL} />
            </p>
            <p className="note lg">
              macOS and Linux. No account. <a href="https://antifailure.dev/install.sh">Read the script</a>
            </p>
          </div>
        </div>
        <div className="strip" aria-hidden="true" />
      </section>
    </div>
  );
}
