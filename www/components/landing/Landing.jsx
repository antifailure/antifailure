"use client";

import { QUOTE, SOURCE_NOTE, STATS } from "@/components/pages/case-studies/agentrail-facts";
import { useEffect, useRef, useState } from "react";
import { Icon, Mark } from "./icons.jsx";
import { LockMatrix, PacketFlow, TwinField, useInView } from "./Dots.jsx";
import heroAurora from "@/assets/hero/hero-aurora.png";
import ctaAtmosphere from "@/assets/hero/cta-atmosphere.png";
import twinStack from "@/assets/hero/twin-stack.png";

const INSTALL = "curl -fsSL https://antifailure.dev/install.sh | sh";

/* ------------------------------------------------------------------ helpers */

function Glyph({ v, size = 16 }) {
  if (v === "pass")
    return (
      <svg width={size} height={size} viewBox="0 0 16 16" fill="none" aria-hidden="true">
        <circle cx="8" cy="8" r="7" fill="currentColor" opacity=".14" />
        <path d="M5 8.2l2 2 4-4.4" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
    );
  if (v === "fail")
    return (
      <svg width={size} height={size} viewBox="0 0 16 16" fill="none" aria-hidden="true">
        <circle cx="8" cy="8" r="7" fill="currentColor" opacity=".14" />
        <path d="M5.6 5.6l4.8 4.8M10.4 5.6l-4.8 4.8" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
      </svg>
    );
  if (v === "warn")
    return (
      <svg width={size} height={size} viewBox="0 0 16 16" fill="none" aria-hidden="true">
        <circle cx="8" cy="8" r="7" fill="currentColor" opacity=".16" />
        <path d="M8 4.6v4.2M8 11.2h.01" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" />
      </svg>
    );
  return (
    <svg width={size} height={size} viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <circle cx="8" cy="8" r="6.2" stroke="currentColor" strokeWidth="1.5" strokeDasharray="2.4 2.2" />
    </svg>
  );
}

function useToast() {
  const [msg, setMsg] = useState(null);
  const timer = useRef(0);
  const show = (m) => {
    setMsg({ m, k: Date.now() });
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setMsg(null), 2200);
  };
  const node = msg ? (
    <div className="toast" role="status" key={msg.k}>
      <Icon name="check" size={14} />
      {msg.m}
    </div>
  ) : null;
  return [show, node];
}

function Install({ dark, onCopy }) {
  return (
    <div className={`install${dark ? " dark" : ""}`}>
      <span className="p">$</span>
      <span className="cmd">{INSTALL}</span>
      <button
        aria-label="Copy the install command"
        onClick={() => {
          try {
            navigator.clipboard.writeText(INSTALL);
          } catch (e) {}
          onCopy("Install command copied");
        }}
      >
        <Icon name="copy" size={15} />
      </button>
    </div>
  );
}

/* ------------------------------------------------------------------ the run (Trigger.dev waterfall in a 0security workspace) */

const SPANS = [
  { id: "journal", name: "Journal resources", start: 0, dur: 1.2, s: "pass", d: 0, info: { What: "Nine resources written to the journal before any was created", Result: "Every one has a compensating teardown" } },
  { id: "golden", name: "Branch golden gv_20261214", start: 1.2, dur: 18.4, s: "pass", d: 0, info: { Provider: "Neon", Golden: "gv_20261214_c41f0a", Attestation: "Clean, 231 columns across 55 tables, 6,111 rows sampled" } },
  { id: "build", name: "Build web, api, worker", start: 1.2, dur: 64.8, s: "pass", d: 0, info: { web: "dockerfile, 58.1 s", api: "buildpack, 41.6 s", worker: "image, 6.2 s" } },
  { id: "seal", name: "Seal the network", start: 66, dur: 2.1, s: "pass", d: 0, info: { Default: "block", Rules: "6 hosts, one mode each", Route: "None out. The sidecar owns the namespace." } },
  { id: "migrate", name: "Rehearse migrations", start: 68.1, dur: 41.7, s: "fail", d: 0, info: { Statements: "3, timed one by one", Sampling: "pg_locks every 250 ms from a second connection" } },
  {
    id: "alter",
    name: "ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint",
    sql: true,
    start: 68.2,
    dur: 31.4,
    s: "fail",
    d: 1,
    info: { Lock: "AccessExclusiveLock on orders", Held: "11.2 s, policy fails at 2 s", Rewrite: "6,012,448 rows, seen by an event trigger", Lint: "LINT-004 alter_column_type" },
    code: "ALTER TABLE orders\n  ALTER COLUMN total_cents TYPE bigint;",
  },
  { id: "rolling", name: "Previous release on the new schema", start: 99.8, dur: 10, s: "pass", d: 1, info: { Release: "ac5f6d8, the merge base", Result: "Every query the old code runs still plans" } },
  { id: "agents", name: "Agents use the app", start: 122.4, dur: 184, s: "pass", d: 0, info: { Workflows: "4 ran in parallel", Verdicts: "4 pass, 0 fail", Evidence: "Video, trace and steps for each" } },
  { id: "load", name: "Load smoke against main", start: 309.5, dur: 31, s: "warn", d: 0, info: { Requests: "152", p95: "412 ms against 318 ms on main", Change: "slower than main, past the warning line in the manifest" } },
  { id: "teardown", name: "Tear down, check for leaks", start: 344.9, dur: 67.1, s: "pass", d: 0, info: { Compensated: "nine of nine", Leaks: "0. The build fails on any." } },
];
const TOTAL = 412;

function Studio() {
  const [sel, setSel] = useState("alter");
  const span = SPANS.find((s) => s.id === sel);
  return (
    <div className="studio">
      <div className="studio-bar">
        <div className="lights">
          <i />
          <i />
          <i />
        </div>
        <span className="title">antifailure.dev/runs/run_7f3k2a</span>
        <span style={{ width: 42 }} />
      </div>
      <div className="studio-body">
        <div className="studio-rail" aria-hidden="true">
          <div className="proj">
            <span style={{ width: 24, height: 24, borderRadius: 6, background: "#f7f7f5", display: "grid", placeItems: "center" }}>
              <Mark size={13} />
            </span>
            <span>
              <b>next-orders</b>
              <small>acme/next-orders</small>
            </span>
          </div>
          <div className="it">
            <Icon name="pulls" size={15} />
            Pull requests<span className="n red">2</span>
          </div>
          <div className="it on">
            <Icon name="runs" size={15} />
            Runs
          </div>
          <div className="it">
            <Icon name="env" size={15} />
            Environments<span className="n">5</span>
          </div>
          <div className="lbl">Twin</div>
          <div className="it">
            <Icon name="data" size={15} />
            Goldens
          </div>
          <div className="it">
            <Icon name="network" size={15} />
            Network
          </div>
          <div className="it">
            <Icon name="inbox" size={15} />
            Captured inbox
          </div>
          <div className="lbl">Experiments</div>
          <div className="it">
            <Icon name="migrations" size={15} />
            Migrations
          </div>
          <div className="it">
            <Icon name="agent" size={15} />
            Workflows<span className="n">6</span>
          </div>
          <div className="it">
            <Icon name="load" size={15} />
            Load
          </div>
          <div className="it">
            <Icon name="chaos" size={15} />
            Chaos
          </div>
        </div>
        <div className="studio-ws">
          <div className="ws-top">
            <div style={{ minWidth: 0 }}>
              <div className="t">#482 orders: widen total_cents to bigint for enterprise invoices</div>
              <div className="sub">widen-order-totals at 2199535, 6 min 52 s</div>
            </div>
            <span className="verdict-chip">
              <Glyph v="fail" />
              Fail
            </span>
          </div>
          <div className="ws-split">
            <div className="ws-main">
              <div className="wf" role="listbox" aria-label="Run spans">
                <div className="wf-head">
                  <div>Span</div>
                  <div className="wf-ticks">
                    {[0, 100, 200, 300, 412].map((t) => (
                      <span key={t} style={{ left: `${(t / TOTAL) * 100}%` }}>
                        {t}s
                      </span>
                    ))}
                  </div>
                </div>
                {SPANS.map((s) => (
                  <button key={s.id} role="option" aria-selected={sel === s.id} className={`wf-row${sel === s.id ? " sel" : ""}`} onClick={() => setSel(s.id)}>
                    <span className={`wf-name${s.sql ? " sql" : ""}`} style={{ paddingLeft: 12 + s.d * 18 }}>
                      <span className={`st ${s.s}`}>
                        <Glyph v={s.s} size={14} />
                      </span>
                      <span className="lab">{s.name}</span>
                    </span>
                    <span className="wf-track">
                      <span className={`wf-bar ${s.s === "pass" ? "muted" : s.s}`} style={{ left: `${(s.start / TOTAL) * 100}%`, width: `${(s.dur / TOTAL) * 100}%` }} />
                    </span>
                  </button>
                ))}
              </div>
            </div>
            <aside className="ws-side" aria-live="polite">
              <div className={`st ${span.s}`} style={{ fontSize: 12.5, fontWeight: 540 }}>
                <Glyph v={span.s} size={14} />
                {span.s === "fail" ? "Failed" : span.s === "warn" ? "Warning" : "Passed"}, {span.dur < 1 ? `${Math.round(span.dur * 1000)} ms` : `${span.dur.toFixed(1)} s`}
              </div>
              <div className="side-title" style={{ marginTop: 8 }}>
                {span.sql ? "Statement two of three" : span.name}
              </div>
              {span.code && <div className="side-sql">{span.code}</div>}
              <dl className="side-kv">
                {Object.entries(span.info).map(([k, v]) => (
                  <div key={k} style={{ display: "contents" }}>
                    <dt>{k}</dt>
                    <dd>{v}</dd>
                  </div>
                ))}
              </dl>
            </aside>
          </div>
        </div>
      </div>
    </div>
  );
}

/* ------------------------------------------------------------------ capabilities */

const MASK_ROWS = [
  ["customers.email", "email", "katherine.j@gmail.com", "k8f2q1@example.test"],
  ["customers.full_name", "name", "Dorothy Vaughan", "Mira Castell"],
  ["customers.phone", "phone", "+1 415 867 0192", "+1 202 555 0147"],
  ["orders.shipping_address", "address", "1600 Ames Ave", "48 Larch Row"],
  ["payment_methods.card", "credit_card", "5523 0471 9902 1881", "4000 0566 5566 5556"],
  ["customers.notes", "free_text", "Call Mary at mary@acme.com", "Call Hana about the parcel"],
];

function MaskVisual() {
  const [masked, setMasked] = useState(false);
  const [ref, inView] = useInView({ threshold: 0.5 });
  useEffect(() => {
    if (!inView) return;
    const t = setTimeout(() => setMasked(true), 900);
    return () => clearTimeout(t);
  }, [inView]);
  return (
    <div ref={ref} className={`visual${masked ? " masked-on" : ""}`}>
      <div className="vis-head">
        <span className="t">Golden gv_20261214_c41f0a</span>
        <span className="r toggle" role="radiogroup" aria-label="Show values">
          <button role="radio" aria-checked={!masked} className={!masked ? "on" : ""} onClick={() => setMasked(false)}>
            Production
          </button>
          <button role="radio" aria-checked={masked} className={masked ? "on" : ""} onClick={() => setMasked(true)}>
            Masked
          </button>
        </span>
      </div>
      <div style={{ overflowX: "auto" }}>
        <table className="mtable">
          <thead>
            <tr>
              <th>Column</th>
              <th className="hide-sm">Transform</th>
              <th>Value</th>
            </tr>
          </thead>
          <tbody>
            {MASK_ROWS.map(([c, t, raw, fake]) => (
              <tr key={c}>
                <td>{c}</td>
                <td className="tf hide-sm">{t}</td>
                <td>
                  <span className="cell-swap">
                    <span className="raw" aria-hidden={masked}>
                      {raw}
                    </span>
                    <span className="fake" aria-hidden={!masked}>
                      {fake}
                    </span>
                  </span>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className="attest">
        <span className="st pass">
          <Glyph v="pass" />
        </span>
        <span>
          <b style={{ fontWeight: 540 }}>Verified.</b> <code>231 columns across 55 tables, 6,111 rows sampled</code>
        </span>
      </div>
    </div>
  );
}

const MODES = [
  ["block", "#d2493f", "Refused, with a decision that names the rule.", ["POST", "email.us-east-1.amazonaws.com /"], ["bad", "refused, AF-NET-013. Nothing in the manifest mentions this host."]],
  ["allow", "#c99a2e", "Passed through untouched. Opaque TLS needs an explicit rule naming the host and port.", ["GET", "registry.npmjs.org /react"], ["amb", "passed, build time only"]],
  ["sandbox", "#4aa564", "Sent to the provider's sandbox, with the sandbox key swapped in on the way out.", ["POST", "api.stripe.com /v1/payment_intents"], ["ok", "200 from the Stripe sandbox. The live key never left the sidecar."]],
  ["capture", "#5b8ac0", "Answered locally and recorded. Nothing leaves, and mail lands in an inbox agents can read.", ["POST", "api.resend.com /emails"], ["ok", "200, captured to owner@example.test with the magic link pulled out."]],
  ["mock", "#4aa564", "Answered from a fixture pack, with no network at all.", ["GET", "api.github.com /repos/acme/next-orders"], ["ok", "200 from fixture github@2026-11, route repos.get"]],
  ["emulate", "#4aa564", "Answered by an emulator inside the environment, at the provider's own hostname.", ["GET", "storage.googleapis.com /invoices/inv_2291.pdf"], ["ok", "200 from the in environment emulator"]],
  ["synth", "#4aa564", "Answered by a model, for an API with no sandbox and no fixture.", ["POST", "api.shippo.com /shipments"], ["amb", "201, synthesized from the provider's OpenAPI description"]],
];

function NetworkVisual() {
  const [i, setI] = useState(2);
  const [name, color, desc, req, res] = MODES[i];
  return (
    <div className="visual dark">
      <div className="vis-head">
        <span className="t">Egress, one mode per host</span>
        <span className="r mono" style={{ fontSize: 12 }}>
          default: block
        </span>
      </div>
      <div className="modes">
        <div className="modes-list" role="tablist" aria-label="Egress modes">
          {MODES.map((m, k) => (
            <button key={m[0]} role="tab" aria-selected={i === k} className={i === k ? "on" : ""} onClick={() => setI(k)}>
              <i style={{ background: m[1] }} />
              {m[0]}
            </button>
          ))}
        </div>
        <div className="modes-detail" role="tabpanel">
          <h4 className="mono" style={{ color }}>
            {name}
          </h4>
          <p>{desc}</p>
          <PacketFlow mode={name} host={req[1].split(" ")[0]} />
          <div className="req">
            <div className="line">
              <span>request</span>
              <span>
                {req[0]} {req[1]}
              </span>
            </div>
            <div className="line">
              <span>decision</span>
              <span className={res[0]}>{res[1]}</span>
            </div>
            <div className="line">
              <span>credential</span>
              <span className={i === 2 ? "ok" : ""} style={i === 2 ? undefined : { color: "var(--night-muted)" }}>
                {i === 2 ? "sk_live refused at the edge, sk_test swapped in" : "A live key on the way out is refused, never redacted."}
              </span>
            </div>
          </div>
        </div>
      </div>
      <div style={{ display: "none" }}>
        <h4>Email captured</h4>
        <p>A POST to api.sendgrid.com is retained in the test inbox. The message can be inspected without sending it to a customer.</p>
        <h4>Production API blocked</h4>
        <p>A POST to the unlisted api.prod.internal host matches no rule. The default block policy refuses it before it can touch the live service.</p>
      </div>
    </div>
  );
}

const STEPS = [
  ["goto", "Opened", "/signin"],
  ["read", "Read", "the page through the accessibility tree, 14 nodes"],
  ["fill", "Filled", "Email address with owner@example.test"],
  ["click", "Pressed", "Send me a link"],
  ["mail", "Received", "Your sign in link, from the captured inbox"],
  ["bad", "Saw", "This link has expired, after 0.7 s"],
  ["retry", "Retried", "with a fresh link, attempt two of two"],
  ["good", "Reached", "/dashboard with the heading Dashboard"],
];
const STEP_ICON = { goto: "external", read: "eye", fill: "cursor", click: "cursor", mail: "mail", bad: "x", retry: "refresh", good: "check" };
const STEP_TIME = ["0.0 s", "0.8 s", "2.1 s", "2.9 s", "7.4 s", "8.6 s", "9.1 s", "16.2 s"];

function AgentVisual() {
  const [ref, inView] = useInView({ threshold: 0.35 });
  const [n, setN] = useState(0);
  useEffect(() => {
    if (!inView) return;
    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) return setN(STEPS.length);
    let k = 0;
    const id = setInterval(() => {
      k += 1;
      setN(k);
      if (k >= STEPS.length) clearInterval(id);
    }, 340);
    return () => clearInterval(id);
  }, [inView]);
  const done = n >= STEPS.length;
  const failed = n >= 6;
  return (
    <div ref={ref} className="visual">
      <div className="vis-head">
        <span className="t">sign-in-with-a-link</span>
        <span className="r">owner, magic_link</span>
      </div>
      <div className="trace">
        <div className="trace-main">
          <div className="ask">
            <small>Workflow, as written in the manifest</small>
            As the owner, request a sign in link, open it from the captured inbox and reach the dashboard signed in.
          </div>
          <div className="steps">
            {STEPS.map(([k, verb, obj], idx) => (
              <div key={idx} className={`step${idx < n ? " in" : ""}${k === "bad" ? " bad" : ""}${k === "good" ? " good" : ""}`}>
                <span className="ic">
                  <Icon name={STEP_ICON[k]} size={12} />
                </span>
                <span>
                  <b>{verb}</b> <span className="o">{obj}</span>
                </span>
                <span className="tm">{STEP_TIME[idx]}</span>
              </div>
            ))}
          </div>
          <div className="verdict-line" style={{ opacity: done ? 1 : 0, transition: "opacity 300ms ease" }}>
            <span className="st warn">
              <Glyph v="warn" />
            </span>
            <span>
              <b style={{ fontWeight: 560 }}>Flaky.</b> <span style={{ color: "var(--muted)" }}>Passed on retry. Two of the last eight runs failed the same way.</span>
            </span>
          </div>
        </div>
        <div className="trace-side">
          <div className="side-cap">Frame at {failed && !done ? "8.6 s" : done ? "16.2 s" : "2.9 s"}</div>
          <div className="frame">
            <div className="frame-bar">
              <i />
              <i />
              <i />
              <span style={{ marginLeft: 4 }}>{done ? "/dashboard" : failed ? "/auth/callback" : "/signin"}</span>
            </div>
            <div className="frame-body">
              {done ? (
                <div className="mini-card">
                  <b>Dashboard</b>
                  <div className="mini-field">Orders this week, 1,204</div>
                  <div className="mini-field">Spend by customer</div>
                </div>
              ) : failed ? (
                <div className="mini-card">
                  <b>Sign in</b>
                  <div style={{ color: "#b3261e", marginTop: 6, fontSize: 9.5 }}>This link has expired.</div>
                  <div className="mini-btn">Send a new link</div>
                </div>
              ) : (
                <div className="mini-card">
                  <b>Sign in</b>
                  <div className="mini-field">owner@example.test</div>
                  <div className="mini-btn">Send me a link</div>
                </div>
              )}
            </div>
          </div>
          <div className="side-cap" style={{ marginTop: 4 }}>
            Evidence
          </div>
          <div className="chips">
            <span className="chip on">video.webm</span>
            <span className="chip on">trace.zip</span>
            <span className="chip">steps.md</span>
          </div>
          <div className="side-cap" style={{ marginTop: 4 }}>
            Verdicts it can give
          </div>
          <div className="chips">
            {["pass", "fail", "flaky", "blocked", "unverified"].map((v) => (
              <span key={v} className={`chip${v === "flaky" && done ? " on" : ""}`}>
                {v}
              </span>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
}

const LOCK_SAMPLES = (() => {
  const out = [];
  for (let t = 0; t <= 32000; t += 250) {
    const held = t >= 21500 && t <= 31000 ? 1 : 0;
    const waiting = t >= 22250 && t <= 31250 ? Math.max(0, Math.min(46, Math.round(((t - 22250) / 9000) * 44 + 2 + Math.sin(t / 900) * 2))) : 0;
    out.push({ t, held, waiting });
  }
  return out;
})();

function MigrationVisual() {
  return (
    <div className="visual">
      <div className="vis-head">
        <span className="t">V2__widen_order_totals.sql</span>
        <span className="r">rehearsed on 6M rows of orders</span>
      </div>
      <div style={{ overflowX: "auto" }}>
        <table className="stmts">
          <thead>
            <tr>
              <th>Statement</th>
              <th className="r">Time</th>
              <th className="r hide-sm">Lock held</th>
              <th className="r">Rewrite</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <td className="sql">SET lock_timeout = '3s'</td>
              <td className="r">0.4 ms</td>
              <td className="r hide-sm">none</td>
              <td className="r">no</td>
            </tr>
            <tr className="hot">
              <td className="sql">ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint</td>
              <td className="r" style={{ color: "var(--fail)" }}>
                31.4 s
              </td>
              <td className="r hide-sm" style={{ color: "var(--fail)" }}>
                11.2 s
              </td>
              <td className="r" style={{ color: "var(--fail)" }}>
                6.0M rows
              </td>
            </tr>
            <tr>
              <td className="sql">ALTER TABLE invoices ADD COLUMN currency text</td>
              <td className="r">38 ms</td>
              <td className="r hide-sm">31 ms</td>
              <td className="r">no</td>
            </tr>
          </tbody>
        </table>
      </div>
      <div className="lockchart">
        <div style={{ fontSize: 12.5, color: "var(--dim)", marginBottom: 10 }}>pg_locks on orders, sampled every 250 ms</div>
        <LockMatrix samples={LOCK_SAMPLES} />
        <div className="legend">
          <span>
            <i style={{ background: "#d2493f", borderRadius: "50%" }} />
            AccessExclusiveLock held
          </span>
          <span>
            <i style={{ background: "#c99a2e", borderRadius: "50%" }} />
            Sessions waiting, up to 46
          </span>
        </div>
      </div>
      <div className="lint">
        <code>LINT-004</code>
        <span>Column type change that rewrites the table. Add a bigint column, backfill it in batches, then swap the columns in a separate deploy.</span>
      </div>
      <div className="lint w">
        <code>LINT-001</code>
        <span>The second file sets no lock_timeout, so a lock wait becomes an outage.</span>
      </div>
      <div style={{ display: "none" }}>
        <h4>Agent's proposed revision</h4>
        <p>Add a new bigint column, backfill in batches, cut over reads and writes, and remove the old column later. This is a proposal, not a passing result. Rehearse the revision before merge.</p>
      </div>
    </div>
  );
}

/* ------------------------------------------------------------------ the four capabilities, stacked */

const PANELS = [
  {
    id: "data",
    tab: "Data",
    title: "A masked copy of production, and the masking is proved.",
    body: "Rules compile to SQL and run in resumable chunks, deterministic, so one customer maps to the same fake customer across every table and every refresh. A scanner reads the result back and signs an attestation.",
    points: ["An unverified golden cannot be branched", "28 transforms, from email to uuid_remap", "Neon, Supabase, DBLab, Docker or any Postgres"],
    Visual: MaskVisual,
  },
  {
    id: "network",
    tab: "Network",
    title: "A network the application cannot get around.",
    body: "Every environment sits on a network with no route out. A sidecar owns the namespace and intercepts by DNS, so even an SDK that bundles its own client has nowhere to send the packet.",
    points: ["Seven modes, chosen per host", "A live credential is refused, never redacted", "Mail and SMS land in an inbox agents can read"],
    Visual: NetworkVisual,
  },
  {
    id: "agents",
    tab: "Agents",
    title: "Agents, not scripts. A workflow is a sentence.",
    body: "The runner drives a real browser through the accessibility tree and signs in the way a person does. A failure caused by the runner is classified as such and never counted against your application.",
    points: ["pass, fail, flaky, blocked or unverified", "A video, a trace and steps to reproduce", "Web, terminal, desktop, iOS and Android"],
    Visual: AgentVisual,
  },
  {
    id: "database",
    tab: "Database",
    title: "Database review the branch makes possible.",
    body: "Pending migrations are rehearsed on a throwaway branch of the golden, every statement timed on its own, with pg_locks sampled every 250 milliseconds from a second connection.",
    points: ["Rewrites seen by an event trigger, not by reading SQL", "22 schema lint rules at production's table sizes", "Query plans diffed against the base branch"],
    Visual: MigrationVisual,
  },
];

function Capabilities() {
  return (
    <section id="product" className="hs" aria-labelledby="capabilities-heading">
      <div className="wrap hs-sticky">
        <div className="hs-head">
          <h2 id="capabilities-heading">
            Four things a twin can tell you. <span className="q">Nothing else can.</span>
          </h2>
        </div>
      </div>
      <div className="hs-viewport">
        <div className="hs-track">
          {PANELS.map(({ id, title, body, points, Visual }) => (
            <article className="hs-panel" key={id} id={`cap-${id}`}>
              <div className="hs-copy">
                <h3>{title}</h3>
                <p>{body}</p>
                <ul>
                  {points.map((pt) => (
                    <li key={pt}>
                      <Icon name="check" size={15} strokeWidth={1.8} />
                      <span>{pt}</span>
                    </li>
                  ))}
                </ul>
              </div>
              <div className="hs-visual">
                <Visual />
              </div>
            </article>
          ))}
        </div>
      </div>
    </section>
  );
}

/* ------------------------------------------------------------------ statement */

function Statement({ children }) {
  return <p className="statement">{children}</p>;
}

/* ------------------------------------------------------------------ MCP */

const CLIENTS = {
  "Claude Code": "claude mcp add antifailure -- af mcp",
  Codex: "codex mcp add antifailure -- af mcp",
  Cursor: '{ "mcpServers": { "antifailure": { "command": "af", "args": ["mcp"] } } }',
};

function McpSection({ onCopy }) {
  const [client, setClient] = useState("Claude Code");
  return (
    <section className="band dark-band center" id="mcp">
      <div className="dark-art" aria-hidden="true">
        <img src={twinStack.src} alt="" loading="lazy" />
      </div>
      <div className="wrap" style={{ position: "relative" }}>
        <div className="center-head">
          <h2 className="display">
            Your coding agent can run it. <span className="q">It cannot weaken it.</span>
          </h2>
          <p>
            af mcp serves the rehearsal tools on local STDIO. No account, no control plane, no model key of its own. The agent chooses the hypothesis. Antifailure chooses the safety controls.
          </p>
        </div>
        <div className="mcp-grid">
          <div className="term">
            <div className="term-head" role="tablist" aria-label="MCP client">
              {Object.keys(CLIENTS).map((c) => (
                <button key={c} role="tab" aria-selected={client === c} className={client === c ? "on" : ""} onClick={() => setClient(c)}>
                  {c}
                </button>
              ))}
              <button
                style={{ marginLeft: "auto" }}
                aria-label="Copy the setup command"
                onClick={() => {
                  try {
                    navigator.clipboard.writeText(CLIENTS[client]);
                  } catch (e) {}
                  onCopy("Setup command copied");
                }}
              >
                <Icon name="copy" size={15} />
              </button>
            </div>
            <pre>
              <span className="c"># in the checkout it should serve</span>
              {"\n"}
              <span className="g">$</span> {CLIENTS[client]}
              {"\n\n"}
              <span className="c"># then, in the agent</span>
              {"\n"}
              <span className="b">rehearse_migration_safety</span>()
              {"\n"}
              {"  "}run_id <span className="a">run_7f3k2a</span>
              {"\n"}
              <span className="b">get_rehearsal_run</span>(<span className="a">"run_7f3k2a"</span>)
              {"\n"}
              {"  "}verdict <span className="r">FAIL</span>
              {"\n"}
              {"  "}orders held AccessExclusiveLock <span className="r">11.2 s</span>
              {"\n"}
              {"  "}rewrite <span className="r">6,012,448 rows</span>
              {"\n"}
              {"  "}lint <span className="a">LINT-004 alter_column_type</span>
            </pre>
          </div>
          <div className="term">
            <ul className="tools">
              <li>
                <code>rehearse_migration_safety</code>
                <span>Applies the pending migrations to a throwaway branch of the masked golden and reports slow statements, rewrites, locks and lint at production's table sizes.</span>
              </li>
              <li>
                <code>inspect_egress_firewall</code>
                <span>What the environment may reach, what it reached, and whether containment held. Read only.</span>
              </li>
              <li>
                <code>get_rehearsal_run</code>
                <span>Status, then the verdict: PASS, FAIL or INCONCLUSIVE. Inconclusive is not a weaker pass.</span>
              </li>
              <li>
                <code>cancel_rehearsal_run</code>
                <span>Stops at the next point it can tear down safely, rather than leaking the environment.</span>
              </li>
            </ul>
          </div>
        </div>
        <div className="guarantee">
          <div className="claim">
            <h3>No argument on any tool can lower a threshold.</h3>
            <p>
              Nothing can disable sanitization, widen the egress policy, name a database or skip the rehearsal, and unknown fields are refused rather than ignored. Thresholds come from your manifest's policy block, and the verdict comes from the same evaluator af ci uses.
            </p>
            <div className="clients">
              {["Claude Code", "Codex", "Gemini CLI", "Cursor", "Windsurf", "VS Code", "Cline", "Zed", "JetBrains"].map((c) => (
                <span key={c}>{c}</span>
              ))}
            </div>
          </div>
          <div className="term">
            <div className="term-head">
              <span className="term-label">An agent tries to make its own change pass</span>
            </div>
            <pre>
              <span className="b">rehearse_migration_safety</span>({"{"} <span className="a">"lock_threshold_ms"</span>: <span className="a">60000</span> {"}"})
              {"\n\n"}
              <span className="r">UNKNOWN_FIELD</span> lock_threshold_ms
              {"\n"}
              <span className="c">Thresholds come from the policy block of</span>
              {"\n"}
              <span className="c">antifailure.yaml. No tool argument can change them.</span>
            </pre>
          </div>
        </div>
      </div>
    </section>
  );
}

/* ------------------------------------------------------------------ quickstart */

const QUICK = [
  ["af start", "Where you are on this machine, and the single next command. It runs nothing and writes nothing."],
  ["af runner install", "The agent runner, which drives a real browser."],
  ["af init", "Reads your repo and writes antifailure.yaml."],
  ["af golden refresh", "Makes the masked copy once, if the manifest names a production database."],
  ["af up", "Database branch from the golden, built services, sealed network."],
  ["af test", "Agents run your workflows and return verdicts with evidence."],
  ["af down", "Every resource it created, gone."],
];

function Manifest() {
  return (
    <pre>
      <span className="k">version</span>: <span className="n">1</span>
      {"\n"}
      <span className="k">name</span>: <span className="s">next-orders</span>
      {"\n\n"}
      <span className="k">services</span>:{"\n"}
      {"  "}- <span className="k">name</span>: <span className="s">web</span>
      {"\n"}
      {"    "}
      <span className="k">kind</span>: <span className="s">web</span>
      {"\n"}
      {"    "}
      <span className="k">port</span>: <span className="n">3000</span>
      {"\n"}
      {"    "}
      <span className="k">health_path</span>: <span className="s">/api/health</span>
      {"\n"}
      {"    "}
      <span className="k">build</span>:{"\n"}
      {"      "}
      <span className="k">strategy</span>: <span className="s">dockerfile</span>
      {"\n\n"}
      <span className="k">database</span>:{"\n"}
      {"  "}
      <span className="k">provider</span>: <span className="s">docker</span>
      {"\n"}
      {"  "}
      <span className="k">version</span>: <span className="n">17</span>
      {"\n"}
      {"  "}
      <span className="k">masking_rules</span>: <span className="s">masking.yaml</span>
      {"\n\n"}
      <span className="k">egress</span>:{"\n"}
      {"  "}
      <span className="k">default</span>: <span className="s">block</span>
      {"\n\n"}
      <span className="k">workflows</span>:{"\n"}
      {"  "}- <span className="k">name</span>: <span className="s">read-the-spend-by-customer</span>
      {"\n"}
      {"    "}
      <span className="k">description</span>: <span className="s">&gt;-</span>
      {"\n"}
      <span className="s">{"      "}As the visitor, open the orders page and check that a</span>
      {"\n"}
      <span className="s">{"      "}customer out of the branch is on it, in a table rather</span>
      {"\n"}
      <span className="s">{"      "}than in the empty state.</span>
      {"\n"}
      {"    "}
      <span className="k">persona</span>: <span className="s">visitor</span>
      {"\n"}
      {"    "}
      <span className="k">start_path</span>: <span className="s">/</span>
      {"\n"}
      {"    "}
      <span className="k">expect</span>:{"\n"}
      {"      "}- <span className="s">"Katherine Johnson"</span>
    </pre>
  );
}

function GithubYaml() {
  return (
    <pre>
      <span className="c"># .github/workflows/antifailure.yml, written by af init</span>
      {"\n"}
      <span className="k">jobs</span>:{"\n"}
      {"  "}
      <span className="k">check</span>:{"\n"}
      {"    "}
      <span className="k">uses</span>: <span className="s">antifailure/antifailure/.github/workflows/check.yml@v1</span>
      {"\n"}
      {"    "}
      <span className="k">secrets</span>: <span className="s">inherit</span>
      {"\n\n"}
      <span className="c"># One job. No secret has to exist before the first check runs.</span>
      {"\n"}
      <span className="c"># It leaves one comment on the pull request and edits it in place.</span>
    </pre>
  );
}

function TrySection({ onCopy }) {
  const [tab, setTab] = useState("manifest");
  return (
    <section className="band" id="try">
      <div className="wrap split-sticky">
        <div className="sticky-col">
          <h2 className="display">
            Docker. No account. <span className="q">Nothing calls home.</span>
          </h2>
          <p className="lead">A production database is optional. With one, every environment holds a masked copy of it. Without one, it holds the schema your migrations create.</p>
          <Install onCopy={onCopy} />
        </div>
        <div className="scroll-col">
          <ol className="cmds">
            {QUICK.map(([c, d], i) => (
              <li key={c}>
                <span className="n num">{String(i + 1).padStart(2, "0")}</span>
                <code>{c}</code>
                <span className="d">{d}</span>
              </li>
            ))}
          </ol>
          <div className="code-card">
            <div className="term-head" role="tablist" aria-label="Example file">
              <button role="tab" aria-selected={tab === "manifest"} className={tab === "manifest" ? "on" : ""} onClick={() => setTab("manifest")}>
                antifailure.yaml
              </button>
              <button role="tab" aria-selected={tab === "github"} className={tab === "github" ? "on" : ""} onClick={() => setTab("github")}>
                GitHub Actions
              </button>
            </div>
            {tab === "manifest" ? <Manifest /> : <GithubYaml />}
            <div className="code-foot">
              <Icon name="file" size={14} />
              {tab === "manifest" ? "The manifest is the whole configuration surface." : "One job. It leaves one comment and edits it in place."}
            </div>
          </div>
        </div>
      </div>
    </section>
  );
}

/* ------------------------------------------------------------------ page */

const WHY = [
  ["Run the suite against a seeded database", <>How long the migration holds a lock at production's row counts. <b>Four seconds on an empty database is ninety on a real one.</b></>],
  ["Click around staging", <>Whether the path that charges a card would have charged one, <b>because staging reaches the vendor too.</b></>],
  ["Read the migration in review", <>Whether that ALTER TABLE rewrites the table. <b>The statement does not say.</b> It depends on the server version and the type it is coming from.</>],
  ["Ship behind a flag and watch", <>Nothing, <b>until customers are already on it.</b></>],
];

const COMPARE = [
  ["Data", "Invented, and shaped like nothing", "Production's, often unmasked", "Empty, or shared with every other branch", "Production's schema and volume, masked, and the masking verified before it can be branched"],
  ["Isolation", "Per test run", "One environment, everyone in it", "Per branch", "Per branch, including the database"],
  ["Third party calls", "Mocked inside your process, so untested paths still reach out", "Reach the vendor", "Reach the vendor", "Contained at the network, with a mode per host and a live key refused"],
  ["Migration cost", "Not measured", "Measured against staging's row counts", "Not measured", "Rehearsed per statement on production's row counts, locks sampled"],
  ["Left behind", "Nothing", "Drift", "Usually cleaned on merge", "Journaled before creation, compensated on teardown, and a leak detector that fails the build"],
];

const PROVIDERS = [
  ["Docker", "proven", "A real daemon and a real Postgres, nothing left behind across repeated runs. Runs in CI."],
  ["Neon", "proven", "The real Neon API. Found three bugs a fake would have agreed with."],
  ["Supabase", "proven", "The real Management API, zero skips. All three bugs it found were orderings, not states."],
  ["DBLab", "proven", "A real Database Lab Engine over a ZFS pool."],
  ["pgurl", "proven", "A real Postgres server, which is the whole of this provider's service. Runs in CI."],
  ["RDS for PostgreSQL", "written", "A fake control plane, plus one live run on AWS: a branch restored in 389 s."],
  ["Azure Database for PostgreSQL", "written", "A fake ARM plane, plus one private run: golden, mask and verify in 420.3 s."],
  ["Aurora", "written", "A fake RDS control plane with a real Postgres behind it. Nobody here has an Aurora account."],
  ["Cloud SQL", "written", "A fake Cloud SQL Admin API with a real Postgres behind it."],
];

export default function Landing() {
  const [toast, toastNode] = useToast();
  const [playing, setPlaying] = useState(false);

  return (
    <div className="lp">
      {/* hero */}
      <section className="hero">
        <div className="hero-art" aria-hidden="true">
          <img src={heroAurora.src} alt="" />
        </div>
        <TwinField className="hero-dots" />
        <div className="wrap hero-copy">
          <h1>Know what happens before you deploy.</h1>
          <p className="lede">A disposable copy of your production stack for every pull request. Masked Postgres, contained third party APIs, and agents that use your app like people.</p>
          <div className="hero-ctas">
            <a className="btn btn-primary" href="/request-demo">
              Request a demo
            </a>
            <Install onCopy={toast} />
          </div>
        </div>
        <div className="wrap hero-studio" id="run">
          <Studio />
        </div>
      </section>

      {/* statement */}
      <section className="band center">
        <div className="wrap">
          <Statement>The usual ways of checking a risky deploy answer a different question. Antifailure builds the thing you were going to deploy to, one copy per branch, and then destroys it.</Statement>
          <div className="gaps">
            {WHY.map(([a, b]) => (
              <div className="gap-item" key={a}>
                <h3>{a}</h3>
                <p>{b}</p>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* capabilities */}
      <Capabilities />

      {/* film */}
      <section className="band center film-band" id="demo">
        <div className="wrap">
          <h2 className="display">
            Watch a 75 second run. <span className="q">One line changed. Six million rows rewritten.</span>
          </h2>
          <div className="film">
            {playing ? (
              <video src="/home/antifailure-demo.mp4" poster="/home/antifailure-demo.jpg" controls autoPlay playsInline />
            ) : (
              <>
                <img src="/home/antifailure-demo.jpg" alt="The first frame of the run: git log shows one commit widening order totals to bigint" loading="lazy" />
                <button className="film-play" onClick={() => setPlaying(true)} aria-label="Play the 75 second run">
                  <span>
                    <Icon name="play" size={16} />
                    Play the run, 1:15
                  </span>
                </button>
              </>
            )}
          </div>
        </div>
      </section>

      <McpSection onCopy={toast} />

      <TrySection onCopy={toast} />

      {/* compare */}
      <section className="band center rule-top" style={{ background: "var(--white)" }}>
        <div className="wrap">
          <h2 className="display">
            How it compares. <span className="q">One column answers all of it.</span>
          </h2>
          <div className="cmp-wrap">
            <table className="cmp">
              <thead>
                <tr>
                  <th />
                  <th>Seeded fixtures</th>
                  <th>Shared staging</th>
                  <th>A preview environment</th>
                  <th className="us">
                    <span style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
                      <Mark size={14} />
                      Antifailure
                    </span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {COMPARE.map((r) => (
                  <tr key={r[0]}>
                    <td>{r[0]}</td>
                    <td>{r[1]}</td>
                    <td>{r[2]}</td>
                    <td>{r[3]}</td>
                    <td className="us">{r[4]}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      {/* proof */}
      <section className="band center" id="proof">
        <div className="wrap">
          <figure className="quote">
            <blockquote>
              &ldquo;{QUOTE}&rdquo;
            </blockquote>
            <figcaption>
              <img src="/customers/sidhant-goyal.jpg" alt="Sidhant Goyal" />
              <span>
                Sidhant Goyal, <span className="dimtext">CEO, Agentrail</span>
              </span>
            </figcaption>
          </figure>
          <div className="stats">
            {STATS.map((stat) => (
              <div key={stat.value}>
                <b className="num">{stat.value}</b>
                <span>{stat.label}</span>
              </div>
            ))}
          </div>
          <p className="source">{SOURCE_NOTE}</p>

          <div className="proven-head">
            <h2 className="display">
              What is proven. <span className="q">And what is only written.</span>
            </h2>
          </div>
          <p className="proven-note">Proven means exercised end to end against the real service. Written means it passes its tests against a fake and has never talked to the real one.</p>
          <div className="proven">
            {PROVIDERS.map(([name, word, note]) => (
              <div className="prov" key={name}>
                <div className="prov-top">
                  <h4>{name}</h4>
                  <span className={`word is-${word}`}>
                    <Glyph v={word === "proven" ? "pass" : "warn"} size={14} />
                    {word}
                  </span>
                </div>
                <p>{note}</p>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* cta */}
      <section className="cta center">
        <div className="cta-art" aria-hidden="true">
          <img src={ctaAtmosphere.src} alt="" loading="lazy" />
        </div>
        <div className="wrap">
          <h2>Rehearse the next deploy on a twin.</h2>
          <p>Install the engine, point it at your repo, and get a verdict on the pull request you are about to merge.</p>
          <div className="row">
            <a className="btn btn-light" href="/docs/getting-started/quickstart">
              Start with the quickstart
            </a>
            <a className="btn btn-ghost-dark" href="/request-demo">
              Request a demo
            </a>
          </div>
        </div>
      </section>

      {toastNode}
    </div>
  );
}
